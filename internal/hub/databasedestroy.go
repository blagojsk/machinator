package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The three sentences a failed destroy's closing event ends in. None carries a word the host said: those go to the
// hub's log.
const (
	destroyNoAnswer = "the host did not answer"
	destroyOlder    = "the host's agent is older than this release, nothing was removed"
	destroyFailed   = "the host could not remove it"
)

// DestroyDatabase takes a managed database's container, volume and directory off its host, and then its record. It
// answers when the host has been asked; the closing action event says how it went. A destroy that does not end ok
// changes no row and no alert, and may be asked for again. The objects in the bucket stay.
func (s *Service) DestroyDatabase(ctx context.Context, p model.Principal, db model.Database) error {
	if err := mayOperate(p, db.ProjectID); err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	org := s.org(p)
	row, err := org.DatabaseByID(ctx, db.ID)
	if err != nil {
		return err
	}
	if row.Status == model.DatabaseCreating && s.now().Sub(row.CreatedAt) < s.deployTimeout+deployGrace {
		return fmt.Errorf("database %s: %w", row.Name, ErrDatabaseCreating)
	}
	host, err := org.HostByID(ctx, row.HostID)
	if err != nil {
		return fmt.Errorf("host %q: %w", row.HostID, err)
	}
	if !host.Online {
		return fmt.Errorf("%w: %s is not reporting", ErrHostUnreachable, host.Name)
	}
	cmd, err := s.newCommand(model.RemoveDatabase, model.DatabaseContainer(row.ID), 0, "", "")
	if err != nil {
		return err
	}
	if err := s.beginRemoval(row.ID); err != nil {
		return fmt.Errorf("database %s: %w", row.Name, err)
	}
	s.action(ctx, p, row.Name, fmt.Sprintf("database %s: removal of its container and volume from %s requested by %s",
		row.Name, host.Name, p.Actor()))

	actor := p.Actor()
	s.detach(ctx, func(ctx context.Context) {
		res, err := s.runCommand(ctx, host, cmd, s.deployTimeout)
		s.finishDestroy(ctx, row, host, actor, res, err)
	})
	return nil
}

// finishDestroy records how a destroy ended and frees the database.
func (s *Service) finishDestroy(ctx context.Context, db model.Database, host model.Host, actor string,
	res model.CommandResult, runErr error) {
	defer s.endRemoval(db.ID)
	prefix := fmt.Sprintf("database %s: removal from %s failed: ", db.Name, host.Name)
	fail := func(sentence string) {
		s.emit(ctx, db.OrgID, model.Event{
			HostID: db.HostID, Kind: model.EventAction, Subject: db.Name, Message: prefix + sentence,
			Severity: model.Warning, Actor: actor,
		})
	}
	switch {
	case runErr != nil:
		s.log.Error("hub: destroy database", "database", db.ID, "error", runErr)
		fail(destroyNoAnswer)
		return
	case !res.OK && model.IsUnknownKindRefusal(res.Error):
		fail(destroyOlder)
		return
	case !res.OK:
		s.log.Error("hub: destroy database", "database", db.ID, "error", res.Error)
		fail(destroyFailed)
		return
	}

	if err := s.deleteDestroyed(ctx, db); err != nil {
		s.log.Error("hub: destroy database: record", "database", db.ID, "error", err)
		fail(destroyFailed)
		return
	}
	s.emit(ctx, db.OrgID, model.Event{
		HostID: db.HostID, Kind: model.EventAction, Subject: db.Name, Severity: model.Info, Actor: actor,
		Message: fmt.Sprintf("database %s, its container and its volume removed from %s; its backups stay under "+
			"machinator/%s/%s/", db.Name, host.Name, db.OrgID, db.ID),
	})
	s.publishWork(db.OrgID, WorkDatabase, db.ID, "removed", true)
}

// deleteDestroyed deletes the record and resolves the alerts the container's going opened, as one step under
// removalEndMu, and records the finish: either ingest has written them and they are resolved here, or ingest finds
// the record and writes nothing.
func (s *Service) deleteDestroyed(ctx context.Context, db model.Database) error {
	if s.beforeRemovalEnd != nil {
		s.beforeRemovalEnd("destroy")
	}
	s.removalEndMu.Lock()
	defer s.removalEndMu.Unlock()
	org := s.st.Org(db.OrgID)
	if err := org.DeleteDatabase(ctx, db.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	s.recordFinishedRemoval(finishedKey{kind: finishedDatabase, org: db.OrgID, host: db.HostID, subject: db.ID})
	alerts, err := org.OpenAlerts(ctx)
	if err != nil {
		return err
	}
	container := model.DatabaseContainer(db.ID)
	for _, a := range alerts {
		if a.HostID != db.HostID {
			continue
		}
		switch {
		case a.Kind == model.EventContainerExited && a.Subject == container:
			s.emit(ctx, db.OrgID, model.Event{
				HostID: db.HostID, Kind: model.EventContainerRecovered, Subject: container,
				Message: container + " was removed with its database", Severity: model.Info,
			})
		case a.Kind == model.EventStackDegraded && strings.HasSuffix(a.Subject, "-db-"+db.ID):
			s.emit(ctx, db.OrgID, model.Event{
				HostID: db.HostID, Kind: model.EventStackRecovered, Subject: a.Subject,
				Message: "stack " + a.Subject + " was removed with its database", Severity: model.Info,
			})
		}
	}
	return nil
}

// beginRemoval claims a database for a destroy, or says why it cannot be: a restore in flight, a re-apply of its
// stack in flight, or a destroy in flight, in that order. It holds restoreMu and then reapplyMu, with no I/O inside,
// so that no claim of the other two can pass between the checks and this one.
func (s *Service) beginRemoval(databaseID string) error {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	s.reapplyMu.Lock()
	defer s.reapplyMu.Unlock()
	switch {
	case hasKey(s.restoring, databaseID):
		return ErrRestoreInFlight
	case s.reapplying[StackKey(model.StackDatabase, databaseID)]:
		return ErrStackReapplying
	case hasKey(s.removing, databaseID):
		return ErrDatabaseRemoving
	}
	if s.removing == nil {
		s.removing = map[string]struct{}{}
	}
	s.removing[databaseID] = struct{}{}
	return nil
}

// endRemoval releases what beginRemoval took.
func (s *Service) endRemoval(databaseID string) {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	s.reapplyMu.Lock()
	defer s.reapplyMu.Unlock()
	delete(s.removing, databaseID)
}

func hasKey(m map[string]struct{}, key string) bool {
	_, ok := m[key]
	return ok
}
