package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The dashboard's managed databases: the projects page shows each
// environment's databases alongside its applications, with the latest backup
// and its verification state, and three buttons an operator can act on --
// through exactly the Service calls the API's own handlers use, so a
// database or a backup in another organization is 404 here as it is
// everywhere else, and the action event each write leaves is the one Service
// already writes rather than a second one.

// databaseRow is one managed database as the projects page shows it, its host
// id already resolved to a name and its latest backup already picked out --
// the template only places what this struct decided.
type databaseRow struct {
	ID         string
	Name       string
	Engine     model.DatabaseEngine
	Version    string
	Status     model.DatabaseStatus
	Host       string // resolved to the host's name, id as the fallback
	PublicPort int
	Backup     *backupRow // the latest backup, nil when there is none
}

// backupRow is one backup as a card shows it: when it landed, how big it was,
// and whether it is the one status that means a restore can be trusted.
type backupRow struct {
	ID     string
	Status model.BackupStatus
	// Size is unsigned where the record's own is not: the column is a BIGINT
	// and a negative one would mean the store had gone wrong, which a page
	// showing "-2 GB" would say worse than showing nothing.
	Size     uint64
	At       time.Time // FinishedAt, or StartedAt while it is still running
	Verified bool      // Status == model.BackupVerified
}

// databaseRows is one environment's databases, host ids already resolved to
// the names the page read once for the whole fleet and each one's latest
// backup already picked out of the grouped read -- deploymentRows in this
// shape for an application's deployments.
func databaseRows(databases []model.Database, latestBackups map[string]model.Backup,
	hostNames map[string]string) []databaseRow {
	rows := make([]databaseRow, 0, len(databases))
	for _, db := range databases {
		host := hostNames[db.HostID]
		if host == "" {
			host = db.HostID
		}
		row := databaseRow{
			ID:         db.ID,
			Name:       db.Name,
			Engine:     db.Engine,
			Version:    db.Version,
			Status:     db.Status,
			Host:       host,
			PublicPort: db.PublicPort,
		}
		if b, ok := latestBackups[db.ID]; ok {
			backup := newBackupRow(b)
			row.Backup = &backup
		}
		rows = append(rows, row)
	}
	return rows
}

// newBackupRow turns one backup into the row a database's card shows.
func newBackupRow(b model.Backup) backupRow {
	at := b.FinishedAt
	if at.IsZero() {
		at = b.StartedAt
	}
	size := b.SizeBytes
	if size < 0 {
		size = 0
	}
	return backupRow{
		ID:       b.ID,
		Status:   b.Status,
		Size:     uint64(size),
		At:       at,
		Verified: b.Status == model.BackupVerified,
	}
}

// handleBackupDatabase serves POST "/databases/{id}/backup": queues a dump of
// the database named in the path to its schedule's target, or the
// organization's own target when it has exactly one configured.
func (s *server) handleBackupDatabase(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	db, err := s.svc.Database(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "database")
			return
		}
		s.serverError(w, err)
		return
	}
	_, err = s.svc.BackupDatabase(ctx, principal, db, "", "")
	switch {
	case err == nil:
	case errors.Is(err, hub.ErrNoStorageTarget):
		// Not a failure of the hub: nothing here names which target to write
		// to, and Service's own sentence is the whole of what the operator
		// needs in order to fix that.
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	default:
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// handleVerifyBackup serves POST "/backups/{id}/verify": restores the backup
// named in the path into a scratch container and marks it verified if it
// answered. The real database is never touched.
func (s *server) handleVerifyBackup(w http.ResponseWriter, r *http.Request) {
	s.queueRestoreFromForm(w, r, true)
}

// handleRestoreBackup serves POST "/backups/{id}/restore": puts the backup
// named in the path back into the database it came from, after the same
// scratch check a verification does.
func (s *server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	s.queueRestoreFromForm(w, r, false)
}

// queueRestoreFromForm is both buttons on a backup: the same command with one
// flag between a verification and a restore, the way queueFromForm is one
// function behind a deploy and a rollback. Neither waits for anything: a
// restore is minutes of work on a host, so the page it redirects to is where
// its outcome shows up as an event.
func (s *server) queueRestoreFromForm(w http.ResponseWriter, r *http.Request, verify bool) {
	ctx := r.Context()
	principal := viewerFrom(ctx).Principal()
	b, err := s.svc.Backup(ctx, principal, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "backup")
			return
		}
		s.serverError(w, err)
		return
	}
	if verify {
		_, err = s.svc.VerifyBackup(ctx, principal, b)
	} else {
		_, _, err = s.svc.RestoreBackup(ctx, principal, b)
	}
	switch {
	case err == nil:
	case errors.Is(err, hub.ErrNotRestorable):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.Is(err, hub.ErrRestoreInFlight), errors.Is(err, hub.ErrDatabaseRemoving):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	default:
		s.serverError(w, err)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}
