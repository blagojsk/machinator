package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// Managed databases, the storage targets their backups go to, and the two
// acts on a backup: verify it, or put it back. Every handler here is thin
// over Service exactly as the deploy handlers are, and none of them waits for
// a host -- a create, a backup, a verification and a restore all answer with
// the row and let the work run on.

// databaseRequest is the body a database is created with. Version and
// PublicPort may be left out: the engine's own default tag, and no published
// port at all.
type databaseRequest struct {
	Name       string `json:"name" api:"required"`
	Engine     string `json:"engine" api:"required"`
	Version    string `json:"version"`
	Host       string `json:"host" api:"required"`
	PublicPort int    `json:"public_port"`
}

// databaseResponse is one database as a single-row endpoint answers with it:
// the record, and the connection URL when the caller both asked for it and
// carries the scope to be given it. ConnectionURL is "" everywhere else --
// the key is always there, and a list never carries it at all.
type databaseResponse struct {
	model.Database
	ConnectionURL string `json:"connection_url"`
}

// storageTargetRequest is the body a storage target is created with. The
// secret access key is written here and never read back.
type storageTargetRequest struct {
	Name            string `json:"name" api:"required"`
	Endpoint        string `json:"endpoint" api:"required"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket" api:"required"`
	AccessKeyID     string `json:"access_key_id" api:"required"`
	SecretAccessKey string `json:"secret_access_key" api:"required"`
	PathStyle       bool   `json:"path_style"`
}

// backupRequest is the optional body of a backup: which storage target to
// write to. Left out, the hub uses the database's schedule's target, or the
// organization's if it has exactly one.
type backupRequest struct {
	Target string `json:"target"`
}

// scheduleRequest is the body a backup schedule is written with.
type scheduleRequest struct {
	EveryHours int    `json:"every_hours" api:"required"`
	AtMinute   int    `json:"at_minute"`
	Keep       int    `json:"keep" api:"required"`
	Target     string `json:"target" api:"required"`
}

// listDatabases handles GET
// /api/projects/{project}/environments/{env}/databases.
func (a *api) listDatabases(w http.ResponseWriter, r *http.Request) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	databases, err := a.svc.Databases(r.Context(), principalFrom(r.Context()), env.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, databases)
}

// createDatabase handles POST
// /api/projects/{project}/environments/{env}/databases. It answers 201 with
// the row still `creating` and the connection URL, which is the one moment
// the URL is handed over without being asked for again.
func (a *api) createDatabase(w http.ResponseWriter, r *http.Request) {
	project, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return
	}
	var req databaseRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	host, err := a.svc.ResolveHost(r.Context(), principalFrom(r.Context()), req.Host)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	db, url, err := a.svc.CreateDatabase(r.Context(), principalFrom(r.Context()), hub.NewDatabase{
		Project:     project,
		Environment: env,
		Host:        host,
		Name:        req.Name,
		Engine:      model.DatabaseEngine(req.Engine),
		Version:     req.Version,
		PublicPort:  req.PublicPort,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, databaseResponse{Database: db, ConnectionURL: url})
}

// getDatabase handles GET
// /api/projects/{project}/environments/{env}/databases/{db}. `reveal=true`
// adds the connection URL, and takes the act scope to do it: the URL is the
// password, and reading it is an act that leaves an event naming who did.
func (a *api) getDatabase(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	out := databaseResponse{Database: db}
	if reveal, err := hub.ParseBool(r.URL.Query().Get("reveal"), false); err != nil {
		writeError(w, http.StatusBadRequest, "reveal: "+err.Error())
		return
	} else if reveal {
		principal := principalFrom(r.Context())
		if !principal.Has(model.ScopeAct) {
			writeError(w, http.StatusForbidden, "the act scope is required to reveal a connection url")
			return
		}
		url, err := a.svc.DatabaseURL(r.Context(), principal, db)
		if err != nil {
			a.writeServiceError(w, err)
			return
		}
		out.ConnectionURL = url
	}
	writeJSON(w, http.StatusOK, out)
}

// deleteDatabase handles DELETE
// /api/projects/{project}/environments/{env}/databases/{db}.
func (a *api) deleteDatabase(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	if err := a.svc.DeleteDatabase(r.Context(), principalFrom(r.Context()), db); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// destroyDatabase handles POST
// /api/projects/{project}/environments/{env}/databases/{db}/destroy. It answers 202 with the row, which still
// exists: the host is asked to remove the container and the volume, and the record goes when it has.
func (a *api) destroyDatabase(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	if err := a.svc.DestroyDatabase(r.Context(), principalFrom(r.Context()), db); err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, databaseResponse{Database: db})
}

// backupDatabase handles POST
// /api/projects/{project}/environments/{env}/databases/{db}/backup. It
// answers 202 with the row still running: a dump is minutes of work and this
// request will not wait for it.
func (a *api) backupDatabase(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	var req backupRequest
	// The body is optional: none at all means the target the database is
	// already backed up to, which is what asking for a backup usually means.
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "body: "+err.Error())
			return
		}
	}
	row, err := a.svc.BackupDatabase(r.Context(), principalFrom(r.Context()), db, req.Target, "")
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, row)
}

// listBackups handles GET
// /api/projects/{project}/environments/{env}/databases/{db}/backups.
func (a *api) listBackups(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	limit, err := parseIntParam(r, "limit", defaultLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := a.svc.Backups(r.Context(), principalFrom(r.Context()), db.ID, limit)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, rows)
}

// getSchedule handles GET
// /api/projects/{project}/environments/{env}/databases/{db}/schedule.
func (a *api) getSchedule(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	sched, err := a.svc.BackupSchedule(r.Context(), principalFrom(r.Context()), db.ID)
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sched)
}

// setSchedule handles POST
// /api/projects/{project}/environments/{env}/databases/{db}/schedule. A
// database has one schedule, so posting again replaces it.
func (a *api) setSchedule(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	var req scheduleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	stored, err := a.svc.SetBackupSchedule(r.Context(), principalFrom(r.Context()), db, model.BackupSchedule{
		EveryHours: req.EveryHours,
		AtMinute:   req.AtMinute,
		Keep:       req.Keep,
		TargetID:   req.Target,
	})
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, stored)
}

// deleteSchedule handles DELETE
// /api/projects/{project}/environments/{env}/databases/{db}/schedule.
func (a *api) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	db, ok := a.resolveDatabase(w, r)
	if !ok {
		return
	}
	if err := a.svc.DeleteBackupSchedule(r.Context(), principalFrom(r.Context()), db); err != nil {
		a.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// verifyBackup handles POST /api/backups/{id}/verify: the dump is restored
// into a scratch container of the same engine and version and asked whether
// it answers. The real database is never touched.
func (a *api) verifyBackup(w http.ResponseWriter, r *http.Request) {
	b, err := a.svc.Backup(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	row, err := a.svc.VerifyBackup(r.Context(), principalFrom(r.Context()), b)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, row)
}

// restoreBackup handles POST /api/backups/{id}/restore: the same scratch
// container and the same check first, and the real restore only if that copy
// answered.
func (a *api) restoreBackup(w http.ResponseWriter, r *http.Request) {
	b, err := a.svc.Backup(r.Context(), principalFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	row, _, err := a.svc.RestoreBackup(r.Context(), principalFrom(r.Context()), b)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, row)
}

// listStorageTargets handles GET /api/storage-targets. No secret is in what
// comes back: a target's secret access key is written once and never read.
func (a *api) listStorageTargets(w http.ResponseWriter, r *http.Request) {
	targets, err := a.svc.StorageTargets(r.Context(), principalFrom(r.Context()))
	if err != nil {
		a.writeServiceError(w, err)
		return
	}
	writeList(w, http.StatusOK, targets)
}

// createStorageTarget handles POST /api/storage-targets.
func (a *api) createStorageTarget(w http.ResponseWriter, r *http.Request) {
	var req storageTargetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "body: "+err.Error())
		return
	}
	created, err := a.svc.AddStorageTarget(r.Context(), principalFrom(r.Context()), model.StorageTarget{
		Name:        req.Name,
		Endpoint:    req.Endpoint,
		Region:      req.Region,
		Bucket:      req.Bucket,
		AccessKeyID: req.AccessKeyID,
		PathStyle:   req.PathStyle,
	}, req.SecretAccessKey)
	if err != nil {
		a.writeRequestError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// deleteStorageTarget handles DELETE /api/storage-targets/{id}.
func (a *api) deleteStorageTarget(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeleteStorageTarget(r.Context(), principalFrom(r.Context()), r.PathValue("id")); err != nil {
		a.writeRequestError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resolveDatabase turns {project}, {env} and {db} into the database, writing
// the response itself and returning false when it could not. {db} takes an id
// or the name it was created with, like every other resource in a path.
func (a *api) resolveDatabase(w http.ResponseWriter, r *http.Request) (model.Database, bool) {
	_, env, ok := a.resolveEnvironment(w, r)
	if !ok {
		return model.Database{}, false
	}
	db, err := a.svc.ResolveDatabase(r.Context(), principalFrom(r.Context()), env.ID, r.PathValue("db"))
	if err != nil {
		a.writeServiceError(w, err)
		return model.Database{}, false
	}
	return db, true
}
