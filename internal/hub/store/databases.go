package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// Managed databases, the storage targets their dumps are written to, the
// schedules that take them and the backups themselves. Two secrets live here
// and both are sealed rather than hashed -- a database's password is handed
// back in a connection URL, and a target's secret access key signs a request
// -- so each has exactly one read that returns it, named so the call site
// says what it is doing.

const databaseColumns = `id, org_id, project_id, environment_id, host_id, name, engine, version,
	public_port, status, created_at`

const storageTargetColumns = `id, org_id, name, endpoint, region, bucket, access_key_id, path_style, created_at`

const backupScheduleColumns = `id, org_id, database_id, every_hours, at_minute, keep, target_id, last_run`

const backupColumns = `id, org_id, database_id, target_id, key, size_bytes, status, log,
	started_at, finished_at, actor`

// The COUNT queries freeID rolls against, constants of this package for the
// same reason the ones in projects.go are.
const (
	countDatabase       = `SELECT COUNT(*) FROM databases WHERE id = $1`
	countStorageTarget  = `SELECT COUNT(*) FROM storage_targets WHERE id = $1`
	countBackupSchedule = `SELECT COUNT(*) FROM backup_schedules WHERE id = $1`
	countBackup         = `SELECT COUNT(*) FROM backups WHERE id = $1`
)

// AddDatabase records a managed database and seals the password it was
// created with. The row starts `creating`: nothing has been brought up on the
// host yet, and the deploy the hub queues next is what moves it on.
func (o *OrgStore) AddDatabase(ctx context.Context, d model.Database, password string) (model.Database, error) {
	if !d.Engine.Valid() {
		return model.Database{}, model.Refused(fmt.Errorf("store: %q is not a database engine", d.Engine))
	}
	if !model.ValidDatabaseName(d.Name) {
		return model.Database{}, model.Refused(fmt.Errorf("store: %q is not a database name", d.Name))
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, password)
	if err != nil {
		return model.Database{}, err
	}
	id, err := o.freeID(ctx, countDatabase)
	if err != nil {
		return model.Database{}, err
	}
	d.ID = id
	d.OrgID = o.orgID
	d.Status = model.DatabaseCreating
	d.CreatedAt = o.st.now()

	const q = `INSERT INTO databases
		(id, org_id, project_id, environment_id, host_id, name, engine, version,
		 credentials_ciphertext, public_port, status, created_at, stack_revision)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING ` + databaseColumns
	var stored model.Database
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		stored, err = scanDatabase(tx.QueryRow(ctx, q, d.ID, d.OrgID, d.ProjectID, d.EnvironmentID, d.HostID,
			d.Name, string(d.Engine), d.Version, sealed, nullPort(d.PublicPort), string(d.Status), d.CreatedAt,
			model.StackRevisionEnvFile))
		return err
	})
	if err != nil {
		return model.Database{}, fmt.Errorf("store: add database %q: %w", d.Name,
			nameTaken(err, "database %q already exists in this environment", d.Name))
	}
	return stored, nil
}

// ListDatabases returns the organization's databases, sorted by name. An
// empty environmentID is every environment's.
func (o *OrgStore) ListDatabases(ctx context.Context, environmentID string) ([]model.Database, error) {
	databases := make([]model.Database, 0)
	const q = `SELECT ` + databaseColumns + ` FROM databases
		WHERE org_id = $1 AND ($2 = '' OR environment_id = $2) ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, environmentID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDatabase(rows)
			if err != nil {
				return err
			}
			databases = append(databases, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list databases: %w", err)
	}
	return databases, nil
}

// DatabasesOnHost returns the organization's managed databases running on
// one host, sorted by name. It is the database equivalent of
// [OrgStore.ApplicationsOnHost]: host_id is a plain column here rather than
// an array, so this is a narrower WHERE and not a join either.
func (o *OrgStore) DatabasesOnHost(ctx context.Context, hostID string) ([]model.Database, error) {
	databases := make([]model.Database, 0)
	const q = `SELECT ` + databaseColumns + ` FROM databases WHERE org_id = $1 AND host_id = $2 ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDatabase(rows)
			if err != nil {
				return err
			}
			databases = append(databases, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: databases on host %q: %w", hostID, err)
	}
	return databases, nil
}

// DatabaseByID returns one managed database.
func (o *OrgStore) DatabaseByID(ctx context.Context, id string) (model.Database, error) {
	var d model.Database
	const q = `SELECT ` + databaseColumns + ` FROM databases WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDatabase(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Database{}, fmt.Errorf("store: database %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Database{}, fmt.Errorf("store: database %q: %w", id, err)
	}
	return d, nil
}

// DatabaseByName returns the database of that name inside one environment.
// A name is unique per environment, which is why both are the question.
func (o *OrgStore) DatabaseByName(ctx context.Context, environmentID, name string) (model.Database, error) {
	var d model.Database
	const q = `SELECT ` + databaseColumns + ` FROM databases
		WHERE org_id = $1 AND environment_id = $2 AND name = $3`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDatabase(tx.QueryRow(ctx, q, o.orgID, environmentID, name))
		return err
	})
	if notFound(err) {
		return model.Database{}, fmt.Errorf("store: database %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.Database{}, fmt.Errorf("store: database %q: %w", name, err)
	}
	return d, nil
}

// SetDatabaseStatus records where a database has got to.
func (o *OrgStore) SetDatabaseStatus(ctx context.Context, id string, status model.DatabaseStatus) error {
	if !status.Valid() {
		return fmt.Errorf("store: %q is not a database status", status)
	}
	subject := fmt.Sprintf("store: set status of database %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE databases SET status = $3 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, string(status))
		return tag.RowsAffected(), err
	})
}

// DatabasePassword returns one database's password in clear. It, HookSecret,
// StorageTargetSecret and ResolveVariables are the only reads in this package
// that return a secret: a connection URL is the password, and a hash of it
// would connect to nothing.
func (o *OrgStore) DatabasePassword(ctx context.Context, id string) (string, error) {
	var sealed []byte
	const q = `SELECT credentials_ciphertext FROM databases WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&sealed)
	})
	if notFound(err) {
		return "", fmt.Errorf("store: password for database %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("store: password for database %q: %w", id, err)
	}
	value, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return "", fmt.Errorf("store: password for database %q: %w", id, err)
	}
	return value, nil
}

// DeleteDatabase removes a managed database, its schedule and the record of
// its backups. It does not touch the host: what is running there is brought
// down by whoever runs the host.
func (o *OrgStore) DeleteDatabase(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete database %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM databases WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// AddStorageTarget records an S3-compatible bucket and seals the secret
// access key that signs requests to it.
func (o *OrgStore) AddStorageTarget(ctx context.Context, t model.StorageTarget, secret string) (model.StorageTarget, error) {
	name, err := requiredName(t.Name, "storage target name")
	if err != nil {
		return model.StorageTarget{}, err
	}
	t.Name = name
	sealed, err := sealValue(o.st.secretsKey, o.orgID, secret)
	if err != nil {
		return model.StorageTarget{}, err
	}
	id, err := o.freeID(ctx, countStorageTarget)
	if err != nil {
		return model.StorageTarget{}, err
	}
	t.ID = id
	t.OrgID = o.orgID
	t.CreatedAt = o.st.now()

	const q = `INSERT INTO storage_targets
		(id, org_id, name, endpoint, region, bucket, access_key_id, secret_ciphertext, path_style, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING ` + storageTargetColumns
	var stored model.StorageTarget
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		stored, err = scanStorageTarget(tx.QueryRow(ctx, q, t.ID, t.OrgID, t.Name, t.Endpoint, t.Region,
			t.Bucket, t.AccessKeyID, sealed, t.PathStyle, t.CreatedAt))
		return err
	})
	if err != nil {
		return model.StorageTarget{}, fmt.Errorf("store: add storage target %q: %w", t.Name,
			nameTaken(err, "storage target %q already exists", t.Name))
	}
	return stored, nil
}

// ListStorageTargets returns the organization's storage targets, sorted by
// name. No secret is in what comes back.
func (o *OrgStore) ListStorageTargets(ctx context.Context) ([]model.StorageTarget, error) {
	targets := make([]model.StorageTarget, 0)
	const q = `SELECT ` + storageTargetColumns + ` FROM storage_targets WHERE org_id = $1 ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanStorageTarget(rows)
			if err != nil {
				return err
			}
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list storage targets: %w", err)
	}
	return targets, nil
}

// StorageTargetByID returns one storage target.
func (o *OrgStore) StorageTargetByID(ctx context.Context, id string) (model.StorageTarget, error) {
	return o.oneStorageTarget(ctx, `id`, id)
}

// StorageTargetByName returns the storage target registered under this name.
// The API and the CLI both accept either, which is why both lookups exist.
func (o *OrgStore) StorageTargetByName(ctx context.Context, name string) (model.StorageTarget, error) {
	return o.oneStorageTarget(ctx, `name`, name)
}

// oneStorageTarget reads a target by whichever unique column names it. column
// is a literal from the two callers above and never anything a caller
// supplied.
func (o *OrgStore) oneStorageTarget(ctx context.Context, column, value string) (model.StorageTarget, error) {
	var t model.StorageTarget
	q := `SELECT ` + storageTargetColumns + ` FROM storage_targets WHERE org_id = $1 AND ` + column + ` = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = scanStorageTarget(tx.QueryRow(ctx, q, o.orgID, value))
		return err
	})
	if notFound(err) {
		return model.StorageTarget{}, fmt.Errorf("store: storage target %q: %w", value, ErrNotFound)
	}
	if err != nil {
		return model.StorageTarget{}, fmt.Errorf("store: storage target %q: %w", value, err)
	}
	return t, nil
}

// StorageTargetSecret returns one target's secret access key in clear. The
// signature over a request to the object store is keyed by it, which no hash
// could produce.
func (o *OrgStore) StorageTargetSecret(ctx context.Context, id string) (string, error) {
	var sealed []byte
	const q = `SELECT secret_ciphertext FROM storage_targets WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&sealed)
	})
	if notFound(err) {
		return "", fmt.Errorf("store: secret for storage target %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("store: secret for storage target %q: %w", id, err)
	}
	value, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return "", fmt.Errorf("store: secret for storage target %q: %w", id, err)
	}
	return value, nil
}

// DeleteStorageTarget removes a storage target. A target a backup or a
// schedule still names is refused: its rows would otherwise point at objects
// nothing could find again, and the objects themselves would stay in the
// bucket with nothing left to prune them.
func (o *OrgStore) DeleteStorageTarget(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete storage target %q", id)
	var used int
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT (SELECT COUNT(*) FROM backups WHERE org_id = $1 AND target_id = $2)
			+ (SELECT COUNT(*) FROM backup_schedules WHERE org_id = $1 AND target_id = $2)`
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&used)
	})
	if err != nil {
		return fmt.Errorf("%s: %w", subject, err)
	}
	if used > 0 {
		return model.Refused(fmt.Errorf("%s: %d backup(s) and schedule(s) still name it", subject, used))
	}
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM storage_targets WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SetBackupSchedule writes the schedule of one database, replacing whatever
// it had: a database has one schedule, so setting it again is an update and
// never a second row. last_run is kept across a replacement -- the schedule
// changed, the history of it running did not.
func (o *OrgStore) SetBackupSchedule(ctx context.Context, s model.BackupSchedule) (model.BackupSchedule, error) {
	if s.EveryHours < 1 {
		return model.BackupSchedule{}, model.Refused(fmt.Errorf("store: a backup schedule runs at least once every hour"))
	}
	if s.AtMinute < 0 || s.AtMinute > 59 {
		return model.BackupSchedule{}, model.Refused(fmt.Errorf("store: %d is not a minute of the hour", s.AtMinute))
	}
	if s.Keep < 1 {
		return model.BackupSchedule{}, model.Refused(fmt.Errorf("store: a backup schedule keeps at least one backup"))
	}
	id, err := o.freeID(ctx, countBackupSchedule)
	if err != nil {
		return model.BackupSchedule{}, err
	}
	const q = `INSERT INTO backup_schedules
		(id, org_id, database_id, every_hours, at_minute, keep, target_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (org_id, database_id) DO UPDATE
		SET every_hours = EXCLUDED.every_hours,
		    at_minute = EXCLUDED.at_minute,
		    keep = EXCLUDED.keep,
		    target_id = EXCLUDED.target_id
		RETURNING ` + backupScheduleColumns
	var stored model.BackupSchedule
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		stored, err = scanBackupSchedule(tx.QueryRow(ctx, q, id, o.orgID, s.DatabaseID,
			s.EveryHours, s.AtMinute, s.Keep, s.TargetID))
		return err
	})
	if err != nil {
		return model.BackupSchedule{}, fmt.Errorf("store: set backup schedule for database %q: %w", s.DatabaseID, err)
	}
	return stored, nil
}

// BackupScheduleFor returns one database's schedule, or ErrNotFound when it
// has none.
func (o *OrgStore) BackupScheduleFor(ctx context.Context, databaseID string) (model.BackupSchedule, error) {
	var s model.BackupSchedule
	const q = `SELECT ` + backupScheduleColumns + ` FROM backup_schedules WHERE org_id = $1 AND database_id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		s, err = scanBackupSchedule(tx.QueryRow(ctx, q, o.orgID, databaseID))
		return err
	})
	if notFound(err) {
		return model.BackupSchedule{}, fmt.Errorf("store: backup schedule for database %q: %w", databaseID, ErrNotFound)
	}
	if err != nil {
		return model.BackupSchedule{}, fmt.Errorf("store: backup schedule for database %q: %w", databaseID, err)
	}
	return s, nil
}

// ListBackupSchedules returns every schedule in the organization.
func (o *OrgStore) ListBackupSchedules(ctx context.Context) ([]model.BackupSchedule, error) {
	schedules := make([]model.BackupSchedule, 0)
	const q = `SELECT ` + backupScheduleColumns + ` FROM backup_schedules WHERE org_id = $1 ORDER BY database_id`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanBackupSchedule(rows)
			if err != nil {
				return err
			}
			schedules = append(schedules, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list backup schedules: %w", err)
	}
	return schedules, nil
}

// DeleteBackupSchedule removes one database's schedule.
func (o *OrgStore) DeleteBackupSchedule(ctx context.Context, databaseID string) error {
	subject := fmt.Sprintf("store: delete backup schedule for database %q", databaseID)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `DELETE FROM backup_schedules WHERE org_id = $1 AND database_id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, databaseID)
		return tag.RowsAffected(), err
	})
}

// MarkBackupScheduleRun moves a schedule's last_run forward, and only for a
// schedule whose last_run is still what the ticker read. Two hubs sweeping
// the same minute therefore queue one backup between them, not two: the
// second update matches nothing and its caller stops.
func (o *OrgStore) MarkBackupScheduleRun(ctx context.Context, id string, was, now time.Time) error {
	subject := fmt.Sprintf("store: mark backup schedule %q run", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE backup_schedules SET last_run = $3
			WHERE org_id = $1 AND id = $2 AND last_run IS NOT DISTINCT FROM $4::timestamptz`
		tag, err := tx.Exec(ctx, q, o.orgID, id, stored(now), nullTime(was))
		return tag.RowsAffected(), err
	})
}

// BackupSchedulesAcrossOrganizations returns every schedule on the hub. It is
// how the backup ticker finds what is due, having no organization of its own
// to ask for.
func (a *AcrossStore) BackupSchedulesAcrossOrganizations(ctx context.Context) ([]model.BackupSchedule, error) {
	schedules := make([]model.BackupSchedule, 0)
	const q = `SELECT ` + backupScheduleColumns + ` FROM backup_schedules ORDER BY org_id, database_id`
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanBackupSchedule(rows)
			if err != nil {
				return err
			}
			schedules = append(schedules, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: backup schedules: %w", err)
	}
	return schedules, nil
}

// AddBackup records a backup that is about to run.
func (o *OrgStore) AddBackup(ctx context.Context, b model.Backup) (model.Backup, error) {
	id, err := o.freeID(ctx, countBackup)
	if err != nil {
		return model.Backup{}, err
	}
	b.ID = id
	b.OrgID = o.orgID
	b.Status = model.BackupRunning
	b.StartedAt = o.st.now()

	const q = `INSERT INTO backups (id, org_id, database_id, target_id, key, status, started_at, actor)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING ` + backupColumns
	var stored model.Backup
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		stored, err = scanBackup(tx.QueryRow(ctx, q, b.ID, b.OrgID, b.DatabaseID, b.TargetID,
			b.Key, string(b.Status), b.StartedAt, b.Actor))
		return err
	})
	if err != nil {
		return model.Backup{}, fmt.Errorf("store: add backup for database %q: %w", b.DatabaseID, err)
	}
	return stored, nil
}

// FinishBackup records how a backup ended. status must be succeeded or
// failed; verifying one is [OrgStore.SetBackupStatus], which happens later
// and to a backup that already finished.
func (o *OrgStore) FinishBackup(ctx context.Context, id string, status model.BackupStatus, log string, size int64) (model.Backup, error) {
	if status != model.BackupSucceeded && status != model.BackupFailed {
		return model.Backup{}, fmt.Errorf("store: %q is not how a backup finishes", status)
	}
	var b model.Backup
	const q = `UPDATE backups SET status = $3, log = $4, size_bytes = $5, finished_at = $6
		WHERE org_id = $1 AND id = $2 AND status = 'running' RETURNING ` + backupColumns
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		b, err = scanBackup(tx.QueryRow(ctx, q, o.orgID, id, string(status), log, size, o.st.now()))
		return err
	})
	if notFound(err) {
		return model.Backup{}, fmt.Errorf("store: finish backup %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Backup{}, fmt.Errorf("store: finish backup %q: %w", id, err)
	}
	return b, nil
}

// AppendBackupLog adds a line to a backup's log, which is where what a host said about a failed restore is kept.
func (o *OrgStore) AppendBackupLog(ctx context.Context, id, line string) error {
	return o.within(ctx, func(tx pgx.Tx) error {
		const q = `UPDATE backups SET log = CASE WHEN log = '' THEN $3 ELSE log || E'\n' || $3 END
			WHERE org_id = $1 AND id = $2`
		if _, err := tx.Exec(ctx, q, o.orgID, id, line); err != nil {
			return fmt.Errorf("store: append backup log %q: %w", id, err)
		}
		return nil
	})
}

// SetBackupStatus moves a finished backup to another status: verified, once
// the hub has restored it into a scratch container and watched it answer.
func (o *OrgStore) SetBackupStatus(ctx context.Context, id string, status model.BackupStatus) error {
	if !status.Valid() {
		return fmt.Errorf("store: %q is not a backup status", status)
	}
	subject := fmt.Sprintf("store: set status of backup %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE backups SET status = $3 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, string(status))
		return tag.RowsAffected(), err
	})
}

// ListBackups returns one database's backups, newest first. An empty
// databaseID is every database's, which is what the dashboard reads once for
// a whole page.
func (o *OrgStore) ListBackups(ctx context.Context, databaseID string, limit int) ([]model.Backup, error) {
	switch {
	case limit <= 0:
		limit = 100
	case limit > 500:
		limit = 500
	}
	backups := make([]model.Backup, 0)
	const q = `SELECT ` + backupColumns + ` FROM backups
		WHERE org_id = $1 AND ($2 = '' OR database_id = $2)
		ORDER BY started_at DESC, id LIMIT $3`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, databaseID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b, err := scanBackup(rows)
			if err != nil {
				return err
			}
			backups = append(backups, b)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list backups: %w", err)
	}
	return backups, nil
}

// BackupByID returns one backup.
func (o *OrgStore) BackupByID(ctx context.Context, id string) (model.Backup, error) {
	var b model.Backup
	const q = `SELECT ` + backupColumns + ` FROM backups WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		b, err = scanBackup(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Backup{}, fmt.Errorf("store: backup %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Backup{}, fmt.Errorf("store: backup %q: %w", id, err)
	}
	return b, nil
}

// PrunableBackups returns the backups of one database beyond the newest keep
// -- what the prune deletes, at the target and then here.
func (o *OrgStore) PrunableBackups(ctx context.Context, databaseID string, keep int) ([]model.Backup, error) {
	if keep < 0 {
		keep = 0
	}
	backups := make([]model.Backup, 0)
	// The two statuses are ranked apart, so a burst of failures can never
	// push the last backup that worked out of the window somebody asked to
	// keep -- and a database whose backups all fail still stops growing rows.
	const q = `SELECT ` + backupColumns + ` FROM (
			SELECT ` + backupColumns + `,
				ROW_NUMBER() OVER (
					PARTITION BY (status IN ('succeeded', 'verified'))
					ORDER BY started_at DESC, id) AS rank
			FROM backups WHERE org_id = $1 AND database_id = $2 AND status <> 'running'
		) ranked
		WHERE rank > $3
		ORDER BY started_at`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, databaseID, keep)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			b, err := scanBackup(rows)
			if err != nil {
				return err
			}
			backups = append(backups, b)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: prunable backups for database %q: %w", databaseID, err)
	}
	return backups, nil
}

// DeleteBackup removes one backup's row. The object it names is deleted at
// the target first, by the one ticker that prunes; nothing else in the hub
// deletes either.
func (o *OrgStore) DeleteBackup(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete backup %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM backups WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// nullPort encodes a published port that is not published: 0 is SQL NULL, the
// way every other absence in this package is, rather than a port number no
// engine listens on.
func nullPort(port int) any {
	if port <= 0 {
		return nil
	}
	return port
}

// scanDatabase reads one row of databaseColumns.
func scanDatabase(sc scanner) (model.Database, error) {
	var d model.Database
	var engine, status string
	var publicPort *int
	err := sc.Scan(&d.ID, &d.OrgID, &d.ProjectID, &d.EnvironmentID, &d.HostID, &d.Name,
		&engine, &d.Version, &publicPort, &status, &d.CreatedAt)
	if err != nil {
		return model.Database{}, err
	}
	d.Engine = model.DatabaseEngine(engine)
	d.Status = model.DatabaseStatus(status)
	if publicPort != nil {
		d.PublicPort = *publicPort
	}
	return d, nil
}

// scanStorageTarget reads one row of storageTargetColumns.
func scanStorageTarget(sc scanner) (model.StorageTarget, error) {
	var t model.StorageTarget
	err := sc.Scan(&t.ID, &t.OrgID, &t.Name, &t.Endpoint, &t.Region, &t.Bucket,
		&t.AccessKeyID, &t.PathStyle, &t.CreatedAt)
	if err != nil {
		return model.StorageTarget{}, err
	}
	return t, nil
}

// scanBackupSchedule reads one row of backupScheduleColumns.
func scanBackupSchedule(sc scanner) (model.BackupSchedule, error) {
	var s model.BackupSchedule
	var lastRun *time.Time
	err := sc.Scan(&s.ID, &s.OrgID, &s.DatabaseID, &s.EveryHours, &s.AtMinute, &s.Keep, &s.TargetID, &lastRun)
	if err != nil {
		return model.BackupSchedule{}, err
	}
	s.LastRun = timeOf(lastRun)
	return s, nil
}

// scanBackup reads one row of backupColumns.
func scanBackup(sc scanner) (model.Backup, error) {
	var b model.Backup
	var status string
	var finishedAt *time.Time
	err := sc.Scan(&b.ID, &b.OrgID, &b.DatabaseID, &b.TargetID, &b.Key, &b.SizeBytes,
		&status, &b.Log, &b.StartedAt, &finishedAt, &b.Actor)
	if err != nil {
		return model.Backup{}, err
	}
	b.Status = model.BackupStatus(status)
	b.FinishedAt = timeOf(finishedAt)
	return b, nil
}

// DatabaseStackRevision is how the database's stack was started: model.StackRevisionEnvFile for one this release's
// hub created or re-applied, model.StackRevisionCommandLine for one that may hold its password on its command line.
func (o *OrgStore) DatabaseStackRevision(ctx context.Context, id string) (int, error) {
	var revision int
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT stack_revision FROM databases WHERE org_id = $1 AND id = $2`
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&revision)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("store: database %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("store: database %q stack revision: %w", id, err)
	}
	return revision, nil
}

// SetDatabaseStackRevision records how the database's stack was started.
func (o *OrgStore) SetDatabaseStackRevision(ctx context.Context, id string, revision int) error {
	return o.affecting(ctx, fmt.Sprintf("store: set database %q stack revision", id), func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE databases SET stack_revision = $1 WHERE org_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, revision, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// StacksToReapplyAcrossOrganizations returns every Redis database and every Cloudflare tunnel still at
// model.StackRevisionCommandLine, with the organization, the host and what its agent last said, so a platform
// operator can choose when each is started again. A PostgreSQL or MySQL database and a relay are never listed:
// neither held a secret on a command line.
func (a *AcrossStore) StacksToReapplyAcrossOrganizations(ctx context.Context) ([]model.StackToReapply, error) {
	stacks := make([]model.StackToReapply, 0)
	const q = `SELECT 'database', o.id, o.name, d.id, d.name, h.id, h.name, h.agent_version, h.online, h.last_seen
		FROM databases d
		JOIN hosts h ON h.org_id = d.org_id AND h.id = d.host_id
		JOIN organizations o ON o.id = d.org_id
		WHERE d.engine = 'redis' AND d.stack_revision = $1
		UNION ALL
		SELECT 'tunnel', o.id, o.name, h.id, h.name, h.id, h.name, h.agent_version, h.online, h.last_seen
		FROM hosts h
		JOIN tunnel_credentials c ON c.org_id = h.org_id AND c.id = h.tunnel_id
		JOIN organizations o ON o.id = h.org_id
		WHERE c.provider = 'cloudflare' AND h.tunnel_stack_revision = $1
		ORDER BY 1, 3, 5`
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, model.StackRevisionCommandLine)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s model.StackToReapply
			var kind string
			var lastSeen *time.Time
			if err := rows.Scan(&kind, &s.OrgID, &s.OrgName, &s.ID, &s.Name, &s.HostID, &s.HostName,
				&s.AgentVersion, &s.Online, &lastSeen); err != nil {
				return err
			}
			s.Kind = model.StackKind(kind)
			s.LastSeen = timeOf(lastSeen)
			stacks = append(stacks, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: stacks to reapply: %w", err)
	}
	return stacks, nil
}

// DatabaseAcrossOrganizations returns one database by id, whichever organization holds it: how the platform
// operator's page reaches a stack to re-apply.
func (a *AcrossStore) DatabaseAcrossOrganizations(ctx context.Context, id string) (model.Database, error) {
	var d model.Database
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDatabase(tx.QueryRow(ctx, `SELECT `+databaseColumns+` FROM databases WHERE id = $1`, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Database{}, fmt.Errorf("store: database %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Database{}, fmt.Errorf("store: database %q: %w", id, err)
	}
	return d, nil
}
