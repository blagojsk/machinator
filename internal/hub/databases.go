package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/backup"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Managed databases. A database is one container on one host, brought up
// through the same deploy path an application is -- the hub writes the
// compose file, the agent brings it up -- and dumped to S3-compatible storage
// on a schedule. Nothing here waits on a host: a create, a backup, a verify
// and a restore all answer with the row and let the work run on.

// The errors a caller distinguishes.
var (
	// ErrNotRestorable is returned for a backup that never finished, or that
	// failed: there is no object behind it to restore or to verify.
	ErrNotRestorable = errors.New("the backup has nothing to restore")
	// ErrNoStorageTarget is returned when a backup is asked for and no
	// storage target was named or configured to fall back to.
	ErrNoStorageTarget = errors.New("no storage target")
	// ErrRestoreInFlight is returned for a restore of a database while another restore of the same database has not
	// ended: two restores writing one database are unsafe, and neither could be told apart in the log.
	ErrRestoreInFlight = errors.New("a restore of this database is already in flight")
	// ErrDatabaseRemoving is returned for a destroy, a restore or a re-apply of a database while a destroy of it has
	// not ended.
	ErrDatabaseRemoving = errors.New("the database is already being removed")
	// ErrDatabaseCreating is returned for a destroy of a database whose deploy is still in its time.
	ErrDatabaseCreating = errors.New("the database is still being created")
)

// ScheduleActor is the actor a backup taken by the ticker records. It is not
// a token and not a user: nobody asked for this one, the schedule came round.
const ScheduleActor = "schedule"

// passwordVariable is what the generated compose file interpolates the
// database's password from. It reaches the host in the deploy's variables and
// lands in the .env beside the compose file at mode 0600 -- rather than in
// the compose file itself, which is written 0644 like every other one.
const passwordVariable = "MACHINATOR_DATABASE_PASSWORD"

// databaseVolumeKey is what the volume is called inside the generated compose
// file. The name it is given under it -- model.DatabaseVolume -- is what
// Docker actually calls the volume, so the volume survives the stack being
// renamed and an operator can find it by the id it carries.
const databaseVolumeKey = "data"

// backupInterval is how often the hub looks for a schedule that has come
// round. A minute, because a schedule names the minute it should land on and
// a coarser tick could not honour it.
const backupInterval = time.Minute

// pruneTimeout bounds one DELETE against a storage target. A prune runs from
// a ticker with nobody waiting on it, so the bound is there to keep a target
// that has stopped answering from holding the sweep, not to be generous.
const pruneTimeout = time.Minute

// NewDatabase is what creating a managed database takes: where it goes, what
// it runs, and whether it is published on a port of the host.
type NewDatabase struct {
	Project     model.Project
	Environment model.Environment
	Host        model.Host
	Name        string
	Engine      model.DatabaseEngine
	Version     string
	PublicPort  int
}

// CreateDatabase generates a password, records the database and queues the
// deploy that brings it up. It returns the row -- still `creating` -- and the
// connection URL, which is shown here and then only to a caller that asks for
// it again with the act scope.
func (s *Service) CreateDatabase(ctx context.Context, p model.Principal, in NewDatabase) (model.Database, string, error) {
	if err := mayOperate(p, in.Project.ID); err != nil {
		return model.Database{}, "", err
	}
	if err := refuseAct(); err != nil {
		return model.Database{}, "", err
	}
	if !in.Engine.Valid() {
		return model.Database{}, "", model.Refused(fmt.Errorf("%q is not a database engine: use %s",
			in.Engine, engineList()))
	}
	if !model.ValidDatabaseName(in.Name) {
		return model.Database{}, "", model.Refused(fmt.Errorf("%q is not a database name: "+
			"use lower-case letters, digits and _, starting with a letter", in.Name))
	}
	if in.Version == "" {
		in.Version = in.Engine.DefaultVersion()
	}
	if !model.ValidDatabaseVersion(in.Version) {
		return model.Database{}, "", model.Refused(fmt.Errorf("%q is not an image tag", in.Version))
	}
	if in.PublicPort < 0 || in.PublicPort > 65535 {
		return model.Database{}, "", model.Refused(fmt.Errorf("%d is not a port", in.PublicPort))
	}
	// The compose project name is checked before the row exists rather than
	// after the deploy has failed on the host: a project and an environment
	// whose names are too long together is something to say now.
	if _, err := model.ComposeProject(in.Project.Name, in.Environment.Name, model.DatabaseService, "00000000"); err != nil {
		return model.Database{}, "", err
	}

	if _, err := databaseCompose(model.Database{ID: "00000000", Name: in.Name, Engine: in.Engine}); err != nil {
		return model.Database{}, "", err
	}

	password, err := randomSecret()
	if err != nil {
		return model.Database{}, "", err
	}
	db, err := s.org(p).AddDatabase(ctx, model.Database{
		ProjectID:     in.Project.ID,
		EnvironmentID: in.Environment.ID,
		HostID:        in.Host.ID,
		Name:          in.Name,
		Engine:        in.Engine,
		Version:       in.Version,
		PublicPort:    in.PublicPort,
	}, password)
	if err != nil {
		return model.Database{}, "", err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("%s database %s added to %s/%s on %s by %s",
		db.Engine, db.Name, in.Project.Name, in.Environment.Name, in.Host.Name, p.Actor()))

	s.startDatabase(ctx, db, in.Project.Name, in.Environment.Name, in.Host, password)
	return db, model.DatabaseURL(db.Engine, db.Name, password, hostAddress(in.Host), db.PublicPort), nil
}

// Databases returns one environment's managed databases; an empty
// environmentID is every environment's, which is what the dashboard reads
// once for a whole page.
func (s *Service) Databases(ctx context.Context, p model.Principal, environmentID string) ([]model.Database, error) {
	dbs, err := s.org(p).ListDatabases(ctx, environmentID)
	if err != nil || p.Reach.All() {
		return dbs, err
	}
	kept := make([]model.Database, 0, len(dbs))
	for _, db := range dbs {
		if p.Reach.Reaches(db.ProjectID) {
			kept = append(kept, db)
		}
	}
	return kept, nil
}

// Database returns one managed database by id, without the environment its
// path would otherwise have to name -- what a page or an endpoint holding a
// backup uses.
func (s *Service) Database(ctx context.Context, p model.Principal, id string) (model.Database, error) {
	db, err := s.org(p).DatabaseByID(ctx, id)
	if err != nil {
		return model.Database{}, err
	}
	if err := reaches(p, db.ProjectID); err != nil {
		return model.Database{}, err
	}
	return db, nil
}

// ResolveDatabase finds a database inside one environment, by id or by name,
// the way every other resolver in the hub does.
func (s *Service) ResolveDatabase(ctx context.Context, p model.Principal, environmentID, idOrName string) (model.Database, error) {
	db, err := s.org(p).DatabaseByID(ctx, idOrName)
	if err == nil {
		if db.EnvironmentID != environmentID {
			return model.Database{}, fmt.Errorf("database %q: %w", idOrName, store.ErrNotFound)
		}
	} else {
		if !errors.Is(err, store.ErrNotFound) {
			return model.Database{}, err
		}
		db, err = s.org(p).DatabaseByName(ctx, environmentID, idOrName)
		if err != nil {
			return model.Database{}, fmt.Errorf("database %q: %w", idOrName, err)
		}
	}
	if err := reaches(p, db.ProjectID); err != nil {
		return model.Database{}, fmt.Errorf("database %q: %w", idOrName, err)
	}
	return db, nil
}

// DatabaseURL returns one database's connection URL, password and all. It is
// the one read in this file that hands a secret back, so it records an action
// event naming who asked -- the caller checks the authority first, exactly as
// every other act does.
func (s *Service) DatabaseURL(ctx context.Context, p model.Principal, db model.Database) (string, error) {
	if err := mayOperate(p, db.ProjectID); err != nil {
		return "", err
	}
	url, err := s.databaseURL(ctx, s.org(p), db)
	if err != nil {
		return "", err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("connection url for database %s revealed to %s", db.Name, p.Actor()))
	return url, nil
}

// DeleteDatabase removes the hub's record of a database, its schedule and the
// record of its backups. It does not bring anything down on the host and does
// not delete a single object at the target: what a decommission leaves behind
// is visible and recoverable, which the alternative is not.
func (s *Service) DeleteDatabase(ctx context.Context, p model.Principal, db model.Database) error {
	if err := mayOperate(p, db.ProjectID); err != nil {
		return err
	}
	if err := s.org(p).DeleteDatabase(ctx, db.ID); err != nil {
		return err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("database %s removed by %s", db.Name, p.Actor()))
	return nil
}

// StorageTargets returns the organization's storage targets. No secret is in
// what comes back.
func (s *Service) StorageTargets(ctx context.Context, p model.Principal) ([]model.StorageTarget, error) {
	return s.org(p).ListStorageTargets(ctx)
}

// ResolveStorageTarget finds a storage target by id or by name.
func (s *Service) ResolveStorageTarget(ctx context.Context, p model.Principal, idOrName string) (model.StorageTarget, error) {
	target, err := s.org(p).StorageTargetByID(ctx, idOrName)
	if err == nil {
		return target, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.StorageTarget{}, err
	}
	target, err = s.org(p).StorageTargetByName(ctx, idOrName)
	if err != nil {
		return model.StorageTarget{}, fmt.Errorf("storage target %q: %w", idOrName, err)
	}
	return target, nil
}

// AddStorageTarget records a bucket to write backups to and seals the secret
// access key that signs requests to it.
func (s *Service) AddStorageTarget(ctx context.Context, p model.Principal, t model.StorageTarget, secret string) (model.StorageTarget, error) {
	if err := requireEveryProject(p); err != nil {
		return model.StorageTarget{}, err
	}
	if strings.TrimSpace(secret) == "" {
		return model.StorageTarget{}, model.Refused(errors.New("a storage target needs a secret access key"))
	}
	if !strings.HasPrefix(t.Endpoint, "https://") && !strings.HasPrefix(t.Endpoint, "http://") {
		return model.StorageTarget{}, model.Refused(fmt.Errorf("storage endpoint %q is not http or https", t.Endpoint))
	}
	if strings.TrimSpace(t.Bucket) == "" {
		return model.StorageTarget{}, model.Refused(errors.New("a storage target needs a bucket"))
	}
	created, err := s.org(p).AddStorageTarget(ctx, t, secret)
	if err != nil {
		return model.StorageTarget{}, err
	}
	s.action(ctx, p, created.Name, fmt.Sprintf("storage target %s added by %s", created.Name, p.Actor()))
	return created, nil
}

// DeleteStorageTarget removes a storage target no backup and no schedule
// still names.
func (s *Service) DeleteStorageTarget(ctx context.Context, p model.Principal, id string) error {
	if err := requireEveryProject(p); err != nil {
		return err
	}
	target, err := s.org(p).StorageTargetByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteStorageTarget(ctx, id); err != nil {
		return err
	}
	s.action(ctx, p, target.Name, fmt.Sprintf("storage target %s removed by %s", target.Name, p.Actor()))
	return nil
}

// BackupSchedule returns one database's schedule.
func (s *Service) BackupSchedule(ctx context.Context, p model.Principal, databaseID string) (model.BackupSchedule, error) {
	if _, err := s.Database(ctx, p, databaseID); err != nil {
		return model.BackupSchedule{}, err
	}
	return s.org(p).BackupScheduleFor(ctx, databaseID)
}

// SetBackupSchedule writes one database's schedule, replacing whatever it
// had. A database has one schedule, so setting it again is a change and never
// a second one.
func (s *Service) SetBackupSchedule(ctx context.Context, p model.Principal, db model.Database, sched model.BackupSchedule) (model.BackupSchedule, error) {
	if err := mayOperate(p, db.ProjectID); err != nil {
		return model.BackupSchedule{}, err
	}
	if err := refuseAct(); err != nil {
		return model.BackupSchedule{}, err
	}
	target, err := s.ResolveStorageTarget(ctx, p, sched.TargetID)
	if err != nil {
		return model.BackupSchedule{}, err
	}
	sched.DatabaseID = db.ID
	sched.TargetID = target.ID
	stored, err := s.org(p).SetBackupSchedule(ctx, sched)
	if err != nil {
		return model.BackupSchedule{}, err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("database %s backed up to %s every %dh, keeping %d, by %s",
		db.Name, target.Name, stored.EveryHours, stored.Keep, p.Actor()))
	return stored, nil
}

// DeleteBackupSchedule stops a database being backed up on a schedule. The
// backups it already took stay where they are.
func (s *Service) DeleteBackupSchedule(ctx context.Context, p model.Principal, db model.Database) error {
	if err := mayOperate(p, db.ProjectID); err != nil {
		return err
	}
	if err := s.org(p).DeleteBackupSchedule(ctx, db.ID); err != nil {
		return err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("backup schedule for database %s removed by %s", db.Name, p.Actor()))
	return nil
}

// Backups returns one database's backups, newest first; an empty databaseID
// is every database's.
func (s *Service) Backups(ctx context.Context, p model.Principal, databaseID string, limit int) ([]model.Backup, error) {
	if databaseID != "" {
		if _, err := s.Database(ctx, p, databaseID); err != nil {
			return nil, err
		}
	}
	backups, err := s.org(p).ListBackups(ctx, databaseID, limit)
	if err != nil || p.Reach.All() || databaseID != "" {
		return backups, err
	}
	dbs, err := s.Databases(ctx, p, "")
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool, len(dbs))
	for _, db := range dbs {
		visible[db.ID] = true
	}
	kept := make([]model.Backup, 0, len(backups))
	for _, b := range backups {
		if visible[b.DatabaseID] {
			kept = append(kept, b)
		}
	}
	return kept, nil
}

// Backup returns one backup by id.
func (s *Service) Backup(ctx context.Context, p model.Principal, id string) (model.Backup, error) {
	b, err := s.org(p).BackupByID(ctx, id)
	if err != nil {
		return model.Backup{}, err
	}
	if _, err := s.Database(ctx, p, b.DatabaseID); err != nil {
		return model.Backup{}, err
	}
	return b, nil
}

// BackupDatabase queues a dump of one database to one storage target and
// returns the row still running: a dump is minutes of work on a host and no
// request waits for it. An empty targetID means the database's own schedule's
// target, and failing that the organization's one target if it has exactly
// one -- so `mach db backup` needs no flag on the ordinary hub.
func (s *Service) BackupDatabase(ctx context.Context, p model.Principal, db model.Database, targetID, actor string) (model.Backup, error) {
	if err := mayOperate(p, db.ProjectID); err != nil {
		return model.Backup{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Backup{}, err
	}
	target, err := s.backupTarget(ctx, p, db, targetID)
	if err != nil {
		return model.Backup{}, err
	}
	actor = orActor(actor, p)
	row, err := s.org(p).AddBackup(ctx, model.Backup{
		DatabaseID: db.ID,
		TargetID:   target.ID,
		Key:        model.BackupKey(p.OrgID, db.ID, s.now()),
		Actor:      actor,
	})
	if err != nil {
		return model.Backup{}, err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("backup of database %s to %s requested by %s", db.Name, target.Name, actor))
	s.startBackup(ctx, p.OrgID, db, row)
	return row, nil
}

// VerifyBackup restores a backup into a scratch container of the same engine
// and version, asks it whether it answers, and marks the backup verified if
// it did. The real database is never touched. Like a deploy it answers with
// the row and lets the work run on; the row's status is where the outcome
// lands.
func (s *Service) VerifyBackup(ctx context.Context, p model.Principal, b model.Backup) (model.Backup, error) {
	row, _, err := s.queueRestore(ctx, p, b, true)
	return row, err
}

// RestoreBackup puts a backup back into the database it came from. The dump
// is restored into a scratch container and checked first, exactly as
// VerifyBackup does, and the real restore happens only if that copy answered. The time it answers is the hub's clock
// read after the restore took its database: it is the since to give RestoreOutcomeSince, and no earlier restore's end
// event can be later than it.
func (s *Service) RestoreBackup(ctx context.Context, p model.Principal,
	b model.Backup) (model.Backup, time.Time, error) {
	return s.queueRestore(ctx, p, b, false)
}

// queueRestore is both of them: the same command with one flag between a
// verification and a restore.
func (s *Service) queueRestore(ctx context.Context, p model.Principal, b model.Backup,
	verify bool) (model.Backup, time.Time, error) {
	db, err := s.org(p).DatabaseByID(ctx, b.DatabaseID)
	if err == nil {
		err = mayOperate(p, db.ProjectID)
	}
	if err != nil {
		return model.Backup{}, time.Time{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Backup{}, time.Time{}, err
	}
	if !b.Status.Restorable() {
		return model.Backup{}, time.Time{}, fmt.Errorf("backup %s is %s: %w", b.ID, b.Status, ErrNotRestorable)
	}
	if !verify {
		if err := s.beginRestore(db.ID); err != nil {
			return model.Backup{}, time.Time{}, fmt.Errorf("database %s: %w", db.Name, err)
		}
	}
	accepted := s.now()
	host, cmd, err := s.backupCommand(ctx, s.org(p), db, b, model.RestoreDatabase, verify)
	if err != nil {
		if !verify {
			s.endRestore(db.ID)
		}
		return model.Backup{}, time.Time{}, err
	}
	s.action(ctx, p, db.Name, fmt.Sprintf("%s database %s from backup %s requested by %s",
		restoreVerb(verify), db.Name, b.ID, p.Actor()))

	orgID, actor := p.OrgID, p.Actor()
	s.detach(ctx, func(ctx context.Context) {
		res, err := s.runCommand(ctx, host, cmd, s.deployTimeout)
		s.finishRestore(ctx, orgID, db, b, verify, actor, accepted, res, err)
	})
	return b, accepted, nil
}

// backupTarget is which storage target a backup goes to: the one named, the
// database's schedule's, or the organization's if it has exactly one.
func (s *Service) backupTarget(ctx context.Context, p model.Principal, db model.Database, targetID string) (model.StorageTarget, error) {
	if targetID != "" {
		return s.ResolveStorageTarget(ctx, p, targetID)
	}
	if sched, err := s.org(p).BackupScheduleFor(ctx, db.ID); err == nil {
		return s.org(p).StorageTargetByID(ctx, sched.TargetID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.StorageTarget{}, err
	}
	targets, err := s.org(p).ListStorageTargets(ctx)
	if err != nil {
		return model.StorageTarget{}, err
	}
	if len(targets) != 1 {
		return model.StorageTarget{}, fmt.Errorf("%w: name one of the %d configured", ErrNoStorageTarget, len(targets))
	}
	return targets[0], nil
}

// startDatabase queues the deploy that brings a new database up and records
// what came home. It is a command and not a deployments row: a deployment
// belongs to an application, and inventing one for a database would put a row
// in that table pointing at something that is not one.
func (s *Service) startDatabase(ctx context.Context, db model.Database, project, environment string, host model.Host, password string) {
	cmd, err := s.databaseDeployCommand(db, project, environment, password)
	if err != nil {
		s.failDatabase(ctx, db, s.storedText(err, "the database", "database", db.ID))
		return
	}
	s.detach(ctx, func(ctx context.Context) {
		res, err := s.runCommand(ctx, host, cmd, s.deployTimeout)
		switch {
		case err != nil:
			s.failDatabase(ctx, db, s.storedText(err, "the database", "database", db.ID))
		case !res.OK:
			s.failDatabase(ctx, db, res.Error)
		default:
			if err := s.st.Org(db.OrgID).SetDatabaseStatus(ctx, db.ID, model.DatabaseRunning); err != nil {
				s.log.Error("hub: database running", "database", db.ID, "error", err)
				return
			}
			s.emit(ctx, db.OrgID, model.Event{
				HostID:   db.HostID,
				Kind:     model.EventAction,
				Subject:  db.Name,
				Message:  fmt.Sprintf("%s database %s is running", db.Engine, db.Name),
				Severity: model.Info,
			})
			s.publishWork(db.OrgID, WorkDatabase, db.ID, string(model.DatabaseRunning), true)
		}
	})
}

// databaseDeployCommand is the deploy_application command that brings a database's stack up, or recreates it from
// the compose file this release writes: the same command whether the database is new or re-applied.
func (s *Service) databaseDeployCommand(db model.Database, project, environment, password string) (model.Command, error) {
	cmd, err := s.newCommand(model.DeployApplication, model.DatabaseContainer(db.ID), 0, "", "")
	if err != nil {
		return model.Command{}, err
	}
	compose, err := databaseCompose(db)
	if err != nil {
		return model.Command{}, err
	}
	cmd.Deploy = &model.DeploySpec{
		ApplicationID:   db.ID,
		ApplicationName: model.DatabaseService,
		Project:         project,
		Environment:     environment,
		Variables:       map[string]string{passwordVariable: password},
		Compose:         compose,
	}
	return cmd, nil
}

// failDatabase records that a database could not be brought up, with the
// reason as the event's message: nothing else on the row says why.
func (s *Service) failDatabase(ctx context.Context, db model.Database, reason string) {
	if err := s.st.Org(db.OrgID).SetDatabaseStatus(ctx, db.ID, model.DatabaseFailed); err != nil {
		s.log.Error("hub: database failed", "database", db.ID, "error", err)
	}
	s.emit(ctx, db.OrgID, model.Event{
		HostID:   db.HostID,
		Kind:     model.EventAction,
		Subject:  db.Name,
		Message:  fmt.Sprintf("%s database %s could not be brought up: %s", db.Engine, db.Name, reason),
		Severity: model.Warning,
	})
	s.publishWork(db.OrgID, WorkDatabase, db.ID, string(model.DatabaseFailed), true)
}

// startBackup runs one recorded backup on a goroutine of its own and writes
// back what came home.
func (s *Service) startBackup(ctx context.Context, orgID string, db model.Database, row model.Backup) {
	org := s.st.Org(orgID)
	host, cmd, err := s.backupCommand(ctx, org, db, row, model.BackupDatabase, false)
	if err != nil {
		s.finishBackup(ctx, orgID, db, row, model.BackupFailed,
			s.storedText(err, "the backup", "backup", row.ID), 0)
		return
	}
	s.detach(ctx, func(ctx context.Context) {
		res, err := s.runCommand(ctx, host, cmd, s.deployTimeout)
		switch {
		case err != nil:
			s.finishBackup(ctx, orgID, db, row, model.BackupFailed, err.Error(), 0)
		case !res.OK:
			s.finishBackup(ctx, orgID, db, row, model.BackupFailed,
				strings.TrimRight(res.Output, "\n")+"\n\n"+res.Error+"\n", 0)
		default:
			s.finishBackup(ctx, orgID, db, row, model.BackupSucceeded, res.Output, res.SizeBytes)
		}
	})
}

// finishBackup records how a backup ended and says so as an event.
func (s *Service) finishBackup(ctx context.Context, orgID string, db model.Database, row model.Backup,
	status model.BackupStatus, log string, size int64) {
	done, err := s.st.Org(orgID).FinishBackup(ctx, row.ID, status, log, size)
	if errors.Is(err, store.ErrNotFound) {
		return // somebody finished it first
	}
	if err != nil {
		s.log.Error("hub: finish backup", "backup", row.ID, "error", err)
		return
	}
	kind, severity, message := model.EventBackupSucceeded, model.Info,
		fmt.Sprintf("backup of %s wrote %s (%d bytes)", db.Name, done.Key, done.SizeBytes)
	if status == model.BackupFailed {
		kind, severity, message = model.EventBackupFailed, model.Warning,
			fmt.Sprintf("backup of %s failed", db.Name)
	}
	s.emit(ctx, orgID, model.Event{
		HostID:   db.HostID,
		Kind:     kind,
		Subject:  db.Name,
		Message:  message,
		Severity: severity,
		Actor:    done.Actor,
	})
	s.publishWork(orgID, WorkBackup, row.ID, string(status), true)
}

// The two words a restore's end event carries after the backup it names.
const (
	restoreSucceeded = "succeeded"
	restoreFailed    = "failed"
)

// restoreVerb is how a verification or a restore names itself in the event log.
func restoreVerb(verify bool) string {
	if verify {
		return "verification of"
	}
	return "restore of"
}

// restorePrefix is what every end event of one verification or restore of one backup starts with. Both
// finishRestore and RestoreOutcomeSince build it, so the message is defined once.
func restorePrefix(verify bool, dbName, backupID string) string {
	return fmt.Sprintf("%s %s from backup %s ", restoreVerb(verify), dbName, backupID)
}

// RestoreOutcomeSince answers how the restore of a backup that was accepted at since ended: "succeeded" or "failed"
// with done true, or done false while the log holds no end event of that restore strictly after since. Strictly,
// because an earlier restore of the same database stamps its end event no later than the instant the next restore is
// accepted, and that event is not this restore's. Restores of one database never overlap, so the oldest such event is
// this restore's own and a later one is another restore's. A restore changes no row, so the one line it leaves in
// the event log is the only thing to read; a verification of the same backup is not a restore and is never answered
// here.
func (s *Service) RestoreOutcomeSince(ctx context.Context, p model.Principal, backupID string,
	since time.Time) (outcome string, done bool, err error) {
	b, err := s.org(p).BackupByID(ctx, backupID)
	if err != nil {
		return "", false, err
	}
	db, err := s.org(p).DatabaseByID(ctx, b.DatabaseID)
	if err != nil {
		return "", false, err
	}
	events, err := s.org(p).EventsForIncident(ctx,
		store.EventFilter{HostID: db.HostID, Subject: db.Name, Since: since})
	if err != nil {
		return "", false, err
	}
	prefix := restorePrefix(false, db.Name, b.ID)
	since = since.Truncate(time.Microsecond)
	for i := len(events) - 1; i >= 0; i-- { // the store answers newest first
		e := events[i]
		if e.Kind != model.EventAction || !e.At.After(since) {
			continue
		}
		rest, ok := strings.CutPrefix(e.Message, prefix)
		if !ok {
			continue
		}
		for _, word := range []string{restoreSucceeded, restoreFailed} {
			if strings.HasPrefix(rest, word) {
				return word, true, nil
			}
		}
	}
	return "", false, nil
}

// finishRestore records how a verification or a restore ended. A verification
// that worked is the one thing that moves a backup to `verified`; everything
// else here is the event log saying what happened, since a restore changes
// the database and not the backup.
//
// A restore stamps its end event, then frees the database, and only then writes the event and publishes the notice.
// So an end event or a notice means the database accepts a new restore, and a restore accepted after the release
// takes its since from a clock that already reads at least the stamp: RestoreOutcomeSince, which counts only events
// strictly after since, can never hand it this restore's outcome. The notice carries accepted, the time this restore
// was accepted, so a call that waits on it knows the notice is its own even when the end event's write failed.
func (s *Service) finishRestore(ctx context.Context, orgID string, db model.Database, row model.Backup,
	verify bool, actor string, accepted time.Time, res model.CommandResult, runErr error) {
	prefix := restorePrefix(verify, db.Name, row.ID)
	outcome := restoreFailed
	severity := model.Warning
	var message string
	switch {
	case runErr != nil:
		message = prefix + restoreFailed
		s.logRestoreError(ctx, orgID, row, runErr.Error())
	case !res.OK:
		message = prefix + restoreFailed
		s.logRestoreError(ctx, orgID, row, res.Error)
	default:
		if verify {
			if err := s.st.Org(orgID).SetBackupStatus(ctx, row.ID, model.BackupVerified); err != nil {
				s.log.Error("hub: verify backup", "backup", row.ID, "error", err)
				return
			}
		}
		message, severity, outcome = prefix+restoreSucceeded, model.Info, restoreSucceeded
	}
	at := s.now()
	if verify {
		s.restoreEvent(ctx, orgID, db, severity, at, message, actor)
		return
	}
	s.endRestore(db.ID)
	s.restoreEvent(ctx, orgID, db, severity, at, message, actor)
	s.publishRestoreEnd(orgID, row.ID, outcome, accepted)
}

// logRestoreError keeps what a host or the plumbing said about a failed restore in the backup's own log, and out of
// the event, which is copied to every channel.
func (s *Service) logRestoreError(ctx context.Context, orgID string, row model.Backup, said string) {
	if err := s.st.Org(orgID).AppendBackupLog(ctx, row.ID, "restore failed: "+said); err != nil {
		s.log.Error("hub: backup log", "backup", row.ID, "error", err)
	}
}

// beginRestore marks a database as being restored and says why it could not: ErrRestoreInFlight while another restore
// of it has not ended, ErrDatabaseRemoving while a destroy of it has not. A verification restores into a scratch
// container and never writes the database, so only a real restore enters here.
func (s *Service) beginRestore(databaseID string) error {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	if _, busy := s.restoring[databaseID]; busy {
		return ErrRestoreInFlight
	}
	if _, removing := s.removing[databaseID]; removing {
		return ErrDatabaseRemoving
	}
	if s.restoring == nil {
		s.restoring = map[string]struct{}{}
	}
	s.restoring[databaseID] = struct{}{}
	return nil
}

// endRestore releases what beginRestore took.
func (s *Service) endRestore(databaseID string) {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	delete(s.restoring, databaseID)
}

// restoreEvent is the one line a verification or a restore leaves in the log.
// It is an action rather than a kind of its own: a restore is something
// somebody did, and the actor who asked is the point of the record.
func (s *Service) restoreEvent(ctx context.Context, orgID string, db model.Database, severity model.Severity,
	at time.Time, message, actor string) {
	s.emit(ctx, orgID, model.Event{
		At:       at,
		HostID:   db.HostID,
		Kind:     model.EventAction,
		Subject:  db.Name,
		Message:  message,
		Severity: severity,
		Actor:    actor,
	})
}

// backupCommand builds what one backup or restore asks of its host: the
// container to dump, the credential to do it with, and the target's own
// credential in clear.
func (s *Service) backupCommand(ctx context.Context, org *store.OrgStore, db model.Database, row model.Backup,
	kind model.CommandKind, verify bool) (model.Host, model.Command, error) {
	host, err := org.HostByID(ctx, db.HostID)
	if err != nil {
		return model.Host{}, model.Command{}, fmt.Errorf("host %q: %w", db.HostID, err)
	}
	password, err := org.DatabasePassword(ctx, db.ID)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	storage, err := s.backupStorage(ctx, org, row.TargetID)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	cmd, err := s.newCommand(kind, model.DatabaseContainer(db.ID), 0, "", "")
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	cmd.Backup = &model.BackupSpec{
		DatabaseID: db.ID,
		Engine:     db.Engine,
		Version:    db.Version,
		Container:  model.DatabaseContainer(db.ID),
		Name:       db.Name,
		Password:   password,
		Key:        row.Key,
		Verify:     verify,
		Storage:    storage,
	}
	return host, cmd, nil
}

// backupStorage reads one target and its secret access key, which is the one
// place in the hub that puts a target's credential into a command.
func (s *Service) backupStorage(ctx context.Context, org *store.OrgStore, targetID string) (model.BackupStorage, error) {
	target, err := org.StorageTargetByID(ctx, targetID)
	if err != nil {
		return model.BackupStorage{}, err
	}
	secret, err := org.StorageTargetSecret(ctx, targetID)
	if err != nil {
		return model.BackupStorage{}, err
	}
	return model.BackupStorage{
		Endpoint:        target.Endpoint,
		Region:          target.Region,
		Bucket:          target.Bucket,
		AccessKeyID:     target.AccessKeyID,
		SecretAccessKey: secret,
		PathStyle:       target.PathStyle,
	}, nil
}

// runDueBackups is the ticker: it queues the schedules that have come round
// and prunes what is beyond each one's keep. It is the only thing in the hub
// that deletes a backup, at the target and in the table alike -- the same rule
// retention follows, and for the same reason.
func (s *Service) runDueBackups(ctx context.Context) {
	now := s.now()
	schedules, err := s.st.Across().BackupSchedulesAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list backup schedules", "error", err)
		return
	}
	for _, sched := range schedules {
		org := s.st.Org(sched.OrgID)
		db, err := org.DatabaseByID(ctx, sched.DatabaseID)
		if err != nil {
			s.log.Error("hub: backup schedule database", "schedule", sched.ID, "error", err)
			continue
		}
		if sched.Due(now) {
			// The mark is taken before the backup is queued and only if
			// last_run is still what was read: two hubs sweeping the same
			// minute take one backup between them, not two.
			if err := org.MarkBackupScheduleRun(ctx, sched.ID, sched.LastRun, now); err != nil {
				if !errors.Is(err, store.ErrNotFound) {
					s.log.Error("hub: mark backup schedule", "schedule", sched.ID, "error", err)
				}
				continue
			}
			s.queueScheduledBackup(ctx, sched, db)
		}
		s.pruneBackups(ctx, org, sched, db)
	}
}

// queueScheduledBackup records and starts one schedule's backup. It does not
// go through BackupDatabase: there is no principal here, and the actor is the
// schedule itself.
func (s *Service) queueScheduledBackup(ctx context.Context, sched model.BackupSchedule, db model.Database) {
	row, err := s.st.Org(sched.OrgID).AddBackup(ctx, model.Backup{
		DatabaseID: db.ID,
		TargetID:   sched.TargetID,
		Key:        model.BackupKey(sched.OrgID, db.ID, s.now()),
		Actor:      ScheduleActor,
	})
	if err != nil {
		s.log.Error("hub: add scheduled backup", "database", db.ID, "error", err)
		return
	}
	s.startBackup(ctx, sched.OrgID, db, row)
}

// pruneBackups deletes what is past a schedule's keep: the object first, then
// the row, so a delete that fails at the target leaves the row that still
// names it rather than an object nothing remembers.
func (s *Service) pruneBackups(ctx context.Context, org *store.OrgStore, sched model.BackupSchedule, db model.Database) {
	old, err := org.PrunableBackups(ctx, db.ID, sched.Keep)
	if err != nil {
		s.log.Error("hub: prunable backups", "database", db.ID, "error", err)
		return
	}
	if len(old) == 0 {
		return
	}
	// One client for the sweep, and a minute rather than the upload budget
	// backup.NewClient defaults to: a DELETE that has not answered in that
	// long is not going to.
	client := backup.NewClient(&http.Client{Timeout: pruneTimeout}, s.now)
	for _, b := range old {
		if b.Status.Restorable() {
			storage, err := s.backupStorage(ctx, org, b.TargetID)
			if err != nil {
				s.log.Error("hub: prune backup storage", "backup", b.ID, "error", err)
				continue
			}
			if err := client.Delete(ctx, storage, b.Key); err != nil {
				s.log.Error("hub: prune backup object", "backup", b.ID, "key", b.Key, "error", err)
				continue
			}
		}
		if err := org.DeleteBackup(ctx, b.ID); err != nil {
			s.log.Error("hub: prune backup", "backup", b.ID, "error", err)
		}
	}
}

// databaseURL reads the password and the host and builds the connection URL.
func (s *Service) databaseURL(ctx context.Context, org *store.OrgStore, db model.Database) (string, error) {
	password, err := org.DatabasePassword(ctx, db.ID)
	if err != nil {
		return "", err
	}
	host, err := org.HostByID(ctx, db.HostID)
	if err != nil {
		return "", fmt.Errorf("host %q: %w", db.HostID, err)
	}
	return model.DatabaseURL(db.Engine, db.Name, password, hostAddress(host), db.PublicPort), nil
}

// databaseVariables is what an application in an environment reads its
// databases from: one DATABASE_URL_<NAME> per database, at the environment
// scope, marked secret so every path that answers a request redacts it.
//
// A variable somebody set by hand under the same name wins: this fills in
// what nobody has said otherwise, and never overrides a deliberate value.
func (s *Service) databaseVariables(ctx context.Context, org *store.OrgStore, environmentID string, taken map[string]bool) []model.ResolvedVariable {
	databases, err := org.ListDatabases(ctx, environmentID)
	if err != nil {
		s.log.Error("hub: list databases for variables", "environment", environmentID, "error", err)
		return nil
	}
	out := make([]model.ResolvedVariable, 0, len(databases))
	for _, db := range databases {
		name := model.DatabaseVariable(db.Name)
		if taken[name] {
			continue
		}
		url, err := s.databaseURL(ctx, org, db)
		if err != nil {
			s.log.Error("hub: database url", "database", db.ID, "error", err)
			continue
		}
		out = append(out, model.ResolvedVariable{
			Name:    name,
			Value:   url,
			Secret:  true,
			Scope:   model.EnvironmentScope,
			ScopeID: environmentID,
		})
	}
	return out
}

// resolveVariables is what a deploy injects and what the resolved endpoint
// answers: the four variable scopes merged, and then the connection URL of
// every database in the application's environment.
//
// **It returns secrets in clear**, the database URLs included. Everything
// that answers a request calls [Redact] on what comes back.
func (s *Service) resolveVariables(ctx context.Context, org *store.OrgStore, app model.Application) ([]model.ResolvedVariable, error) {
	// A preview's secrets are the preview environment's and its own: the organization's and the project's are
	// what a pull request's code, written by anyone who can open one, must not be handed.
	resolve := org.ResolveVariables
	if app.PreviewOf != "" {
		resolve = org.ResolvePreviewVariables
	}
	resolved, err := resolve(ctx, app.ID)
	if err != nil {
		return nil, err
	}
	taken := make(map[string]bool, len(resolved))
	for _, v := range resolved {
		taken[v.Name] = true
	}
	resolved = append(resolved, s.databaseVariables(ctx, org, app.EnvironmentID, taken)...)
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].Name < resolved[j].Name })
	return resolved, nil
}

// databaseCompose is the one-service compose file a managed database runs:
// the engine's image, the volume its data lives in, the password as an
// environment variable the .env beside it carries, and the port it is
// published on if it is published at all.
//
// It is written here and not on the host because it is a contract the hub
// keeps: the container's name is what a backup execs into, and the volume's
// name is what survives the stack being brought down.
func databaseCompose(db model.Database) (string, error) {
	container := model.DatabaseContainer(db.ID)
	volume := model.DatabaseVolume(db.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "# Written by machinator: the managed %s database %s.\n", db.Engine, db.Name)
	b.WriteString("services:\n")
	fmt.Fprintf(&b, "  %s:\n", model.DatabaseService)
	fmt.Fprintf(&b, "    image: %s\n", yamlString(db.Engine.Image(db.Version)))
	fmt.Fprintf(&b, "    container_name: %s\n", yamlString(container))
	b.WriteString("    restart: unless-stopped\n")
	switch db.Engine {
	case model.EnginePostgreSQL:
		b.WriteString("    environment:\n")
		fmt.Fprintf(&b, "      POSTGRES_USER: %s\n", yamlString(db.Name))
		fmt.Fprintf(&b, "      POSTGRES_DB: %s\n", yamlString(db.Name))
		fmt.Fprintf(&b, "      POSTGRES_PASSWORD: %s\n", yamlString("${"+passwordVariable+"}"))
	case model.EngineMySQL:
		b.WriteString("    environment:\n")
		fmt.Fprintf(&b, "      MYSQL_DATABASE: %s\n", yamlString(db.Name))
		fmt.Fprintf(&b, "      MYSQL_ROOT_PASSWORD: %s\n", yamlString("${"+passwordVariable+"}"))
	case model.EngineMariaDB:
		b.WriteString("    environment:\n")
		fmt.Fprintf(&b, "      MARIADB_DATABASE: %s\n", yamlString(db.Name))
		fmt.Fprintf(&b, "      MARIADB_ROOT_PASSWORD: %s\n", yamlString("${"+passwordVariable+"}"))
	case model.EngineRedis:
		// The image reads no variable for a password, so a fixed script writes
		// it to a configuration file inside the container. $$ is how compose
		// is told to leave a dollar for the shell.
		b.WriteString("    environment:\n")
		fmt.Fprintf(&b, "      %s: %s\n", model.RedisPasswordVariable, yamlString("${"+passwordVariable+"}"))
		fmt.Fprintf(&b, "    command: [\"sh\", \"-c\", %s]\n", yamlString(strings.ReplaceAll(model.RedisStartScript(), "$", "$$")))
		b.WriteString("    stop_grace_period: 5m\n")
	default:
		return "", fmt.Errorf("hub: no compose file for the engine %q", db.Engine)
	}
	b.WriteString("    volumes:\n")
	fmt.Fprintf(&b, "      - %s\n", yamlString(databaseVolumeKey+":"+db.Engine.DataDir()))
	if db.PublicPort > 0 {
		b.WriteString("    ports:\n")
		fmt.Fprintf(&b, "      - %s\n", yamlString(strconv.Itoa(db.PublicPort)+":"+strconv.Itoa(db.Engine.Port())))
	}
	b.WriteString("volumes:\n")
	fmt.Fprintf(&b, "  %s:\n", databaseVolumeKey)
	fmt.Fprintf(&b, "    name: %s\n", yamlString(volume))
	return b.String(), nil
}

// yamlString renders a value as a double-quoted YAML scalar. Everything it is
// given has already been through a pattern, so there is nothing here to
// escape but the two characters a quoted scalar cannot hold unescaped.
func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// hostAddress is what a connection URL names a host by: the hostname the
// agent reports, or the name the host was added with when it has not reported
// one yet. Neither is guaranteed to resolve from wherever the application
// runs -- an address a database can be reached at from another network is the
// proxy's, along with the route that would reach it.
func hostAddress(h model.Host) string {
	if h.Info.Hostname != "" {
		return h.Info.Hostname
	}
	return h.Name
}

// engineList is the engines named in an error, in the order a picker offers
// them.
func engineList() string {
	names := make([]string, len(model.DatabaseEngines))
	for i, e := range model.DatabaseEngines {
		names[i] = string(e)
	}
	return strings.Join(names, ", ")
}

// randomSecret is a generated password: 24 bytes of randomness as hex, which
// is long enough that nothing guesses it and plain enough that no connection
// string has to escape it.
func randomSecret() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("hub: read random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// detach runs fn on a goroutine with a context that keeps the request's
// values and drops its cancellation, bounded by the deploy budget: the
// request is about to be answered and the work has minutes to run.
func (s *Service) detach(ctx context.Context, fn func(context.Context)) {
	runCtx := context.WithoutCancel(ctx)
	go func() {
		one, cancel := context.WithTimeout(runCtx, s.deployTimeout+deployGrace)
		defer cancel()
		fn(one)
	}()
}
