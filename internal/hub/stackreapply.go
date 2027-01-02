package hub

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Stacks that were started with a secret on their command line: a Redis database's password and a Cloudflare
// connector's token, before this release. Nothing here runs by itself. The platform operator lists them and
// starts each one again when it suits its owner, since each is a restart of something in production.

// ErrStackReapplying is returned when a stack already has a re-apply in flight.
var ErrStackReapplying = errors.New("the stack is already being re-applied")

// StackRow is one stack to re-apply and whether a re-apply is in flight for it.
type StackRow struct {
	model.StackToReapply
	Reapplying bool
}

// StackKey is what the in-flight set is keyed by.
func StackKey(kind model.StackKind, id string) string { return string(kind) + ":" + id }

func requirePlatformOperator(v Viewer) error {
	if !v.User.IsAdmin {
		return fmt.Errorf("%w: not a platform admin", ErrForbidden)
	}
	return nil
}

// StacksToReapply lists every Redis database and Cloudflare tunnel at revision 1, across organizations. It is
// for the platform operator and nobody else.
func (s *Service) StacksToReapply(ctx context.Context, v Viewer) ([]StackRow, error) {
	if err := requirePlatformOperator(v); err != nil {
		return nil, err
	}
	stacks, err := s.st.Across().StacksToReapplyAcrossOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]StackRow, 0, len(stacks))
	for _, st := range stacks {
		rows = append(rows, StackRow{StackToReapply: st, Reapplying: s.isReapplying(StackKey(st.Kind, st.ID))})
	}
	return rows, nil
}

func (s *Service) isReapplying(key string) bool {
	s.reapplyMu.Lock()
	defer s.reapplyMu.Unlock()
	return s.reapplying[key]
}

// claimReapply marks key in flight and says whether it was free.
func (s *Service) claimReapply(key string) bool {
	s.reapplyMu.Lock()
	defer s.reapplyMu.Unlock()
	if s.reapplying[key] {
		return false
	}
	s.reapplying[key] = true
	return true
}

// claimDatabaseReapply is claimReapply for a database's stack, which a destroy of the database also excludes: the
// removal set is read here under reapplyMu, where a destroy writes it with both locks held.
func (s *Service) claimDatabaseReapply(databaseID string) error {
	s.reapplyMu.Lock()
	defer s.reapplyMu.Unlock()
	if _, removing := s.removing[databaseID]; removing {
		return ErrDatabaseRemoving
	}
	key := StackKey(model.StackDatabase, databaseID)
	if s.reapplying[key] {
		return ErrStackReapplying
	}
	s.reapplying[key] = true
	return nil
}

func (s *Service) releaseReapply(key string) {
	s.reapplyMu.Lock()
	defer s.reapplyMu.Unlock()
	delete(s.reapplying, key)
}

// reapplyEvent writes the action event of one re-apply in the stack's own organization, naming the operator.
func (s *Service) reapplyEvent(ctx context.Context, orgID, hostID, subject, actor, message string, severity model.Severity) {
	s.emit(ctx, orgID, model.Event{
		HostID:   hostID,
		Kind:     model.EventAction,
		Subject:  subject,
		Message:  message,
		Severity: severity,
		Actor:    actor,
	})
}

// ReapplyDatabaseStack saves a Redis database's snapshot, recreates its container from the compose file this
// release writes and records revision 2 when it came up. It answers at once; the work runs on a goroutine of its
// own and ends in an action event. A database the save did not answer ok for is left as it is.
func (s *Service) ReapplyDatabaseStack(ctx context.Context, v Viewer, databaseID string) error {
	if err := requirePlatformOperator(v); err != nil {
		return err
	}
	db, err := s.st.Across().DatabaseAcrossOrganizations(ctx, databaseID)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	org := s.st.Org(db.OrgID)
	revision, err := org.DatabaseStackRevision(ctx, db.ID)
	if err != nil {
		return err
	}
	if db.Engine != model.EngineRedis || revision != model.StackRevisionCommandLine {
		return fmt.Errorf("database %q is not a stack to re-apply: %w", databaseID, store.ErrNotFound)
	}
	host, err := org.HostByID(ctx, db.HostID)
	if err != nil {
		return err
	}
	if !host.Online {
		return fmt.Errorf("%w: %s is not reporting", ErrHostUnreachable, host.Name)
	}
	project, err := org.ProjectByID(ctx, db.ProjectID)
	if err != nil {
		return err
	}
	env, err := org.EnvironmentByID(ctx, db.EnvironmentID)
	if err != nil {
		return err
	}
	password, err := org.DatabasePassword(ctx, db.ID)
	if err != nil {
		return err
	}
	save, err := s.newCommand(model.SaveDatabase, model.DatabaseContainer(db.ID), 0, "", "")
	if err != nil {
		return err
	}
	save.Backup = &model.BackupSpec{
		DatabaseID: db.ID, Engine: db.Engine, Version: db.Version, Container: model.DatabaseContainer(db.ID),
		Name: db.Name, Password: password,
	}
	deploy, err := s.databaseDeployCommand(db, project.Name, env.Name, password)
	if err != nil {
		return err
	}
	key := StackKey(model.StackDatabase, db.ID)
	if err := s.claimDatabaseReapply(db.ID); err != nil {
		return fmt.Errorf("%w: database %s", err, db.Name)
	}
	actor := v.Principal().Actor()
	runCtx := context.WithoutCancel(ctx)
	go func() {
		defer s.releaseReapply(key)
		one, cancel := context.WithTimeout(runCtx, 2*(s.deployTimeout+deployGrace))
		defer cancel()
		s.reapplyDatabase(one, db, host, save, deploy, actor)
	}()
	return nil
}

// reapplyDatabase is the goroutine of ReapplyDatabaseStack: the save, then the deploy, then the revision.
func (s *Service) reapplyDatabase(ctx context.Context, db model.Database, host model.Host,
	save, deploy model.Command, actor string) {
	done := fmt.Sprintf("database %s stack re-applied by %s", db.Name, actor)
	fail := func(reason string) {
		s.reapplyEvent(ctx, db.OrgID, db.HostID, db.Name, actor, done+"; "+reason, model.Warning)
	}

	res, err := s.runCommand(ctx, host, save, s.deployTimeout)
	switch {
	case err != nil:
		s.log.Error("hub: reapply database: save", "database", db.ID, "error", err)
		fail("failed: the snapshot could not be saved, nothing was restarted")
		return
	case !res.OK && model.IsUnknownKindRefusal(res.Error):
		fail("failed: the host's agent is older than this release, nothing was restarted")
		return
	case !res.OK:
		s.log.Error("hub: reapply database: save", "database", db.ID, "error", res.Error)
		fail("failed: the snapshot could not be saved, nothing was restarted")
		return
	}

	res, err = s.runCommand(ctx, host, deploy, s.deployTimeout)
	switch {
	case err != nil:
		s.log.Error("hub: reapply database: deploy", "database", db.ID, "error", err)
	case !res.OK:
		s.log.Error("hub: reapply database: deploy", "database", db.ID, "error", res.Error)
	}
	if err != nil || !res.OK {
		if serr := s.st.Org(db.OrgID).SetDatabaseStatus(ctx, db.ID, model.DatabaseFailed); serr != nil {
			s.log.Error("hub: reapply database: status", "database", db.ID, "error", serr)
		}
		s.publishWork(db.OrgID, WorkDatabase, db.ID, string(model.DatabaseFailed), true)
		fail("failed: the database did not come back up")
		return
	}
	if err := s.st.Org(db.OrgID).SetDatabaseStackRevision(ctx, db.ID, model.StackRevisionEnvFile); err != nil {
		s.log.Error("hub: reapply database: revision", "database", db.ID, "error", err)
		fail("failed: the revision could not be recorded")
		return
	}
	s.reapplyEvent(ctx, db.OrgID, db.HostID, db.Name, actor, done, model.Info)
}

// ReapplyTunnel sends a host's Cloudflare connector again, so that an agent of this release starts it with its
// token in an env-file. It answers at once; the outcome is an action event. A host whose agent reports no
// revision stays on the list, and the event says its agent is older.
func (s *Service) ReapplyTunnel(ctx context.Context, v Viewer, hostID string) error {
	if err := requirePlatformOperator(v); err != nil {
		return err
	}
	host, err := s.st.Across().HostAcrossOrganizations(ctx, hostID)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if host.ID != hostID || host.TunnelID == "" {
		return fmt.Errorf("host %q has no tunnel to re-apply: %w", hostID, store.ErrNotFound)
	}
	org := s.st.Org(host.OrgID)
	cred, err := org.TunnelCredentialByID(ctx, host.TunnelID)
	if err != nil {
		return err
	}
	revision, err := org.HostTunnelStackRevision(ctx, host.ID)
	if err != nil {
		return err
	}
	if cred.Provider != model.CloudflareTunnel || revision != model.StackRevisionCommandLine {
		return fmt.Errorf("host %q has no tunnel to re-apply: %w", hostID, store.ErrNotFound)
	}
	if !host.Online {
		return fmt.Errorf("%w: %s is not reporting", ErrHostUnreachable, host.Name)
	}
	key := StackKey(model.StackTunnel, host.ID)
	if !s.claimReapply(key) {
		return fmt.Errorf("%w: tunnel on %s", ErrStackReapplying, host.Name)
	}
	actor := v.Principal().Actor()
	runCtx := context.WithoutCancel(ctx)
	go func() {
		defer s.releaseReapply(key)
		one, cancel := context.WithTimeout(runCtx, s.proxyTimeout+2*deployGrace+time.Minute)
		defer cancel()
		outcome := s.runTunnelConfiguration(one, host.OrgID, host.ID)
		done := fmt.Sprintf("tunnel on %s re-applied by %s", host.Name, actor)
		switch {
		case outcome.OK && outcome.StackRevision >= model.StackRevisionEnvFile:
			s.reapplyEvent(one, host.OrgID, host.ID, host.Name, actor, done, model.Info)
		case outcome.OK:
			s.reapplyEvent(one, host.OrgID, host.ID, host.Name, actor,
				done+"; agent not updated, token still on its command line", model.Warning)
		default:
			s.reapplyEvent(one, host.OrgID, host.ID, host.Name, actor, done+"; failed", model.Warning)
		}
	}()
	return nil
}
