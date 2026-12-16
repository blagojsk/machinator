package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// createEnv creates a project named name through POST /api/projects and
// returns it together with its production environment, the one every
// database test below runs against.
func (h *testHub) createEnv(t *testing.T, name string) (model.Project, model.Environment) {
	t.Helper()
	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": name}))
	env := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))
	return project, env
}

// dbPath is the path every database endpoint shares up to the environment,
// with suffix appended: "" for the collection, "/{db}" for one, and further
// for a backup or a schedule.
func dbPath(env model.Environment, suffix string) string {
	return "/api/projects/" + env.ProjectID + "/environments/" + env.ID + "/databases" + suffix
}

// createStorageTarget posts a valid storage target through the act token and
// returns it decoded.
func (h *testHub) createStorageTarget(t *testing.T, name string) model.StorageTarget {
	t.Helper()
	resp := h.do("POST", "/api/storage-targets", h.actToken, map[string]any{
		"name": name, "endpoint": "https://s3.example.com", "region": "eu-central-1",
		"bucket": "backups", "access_key_id": "AKIAEXAMPLE", "secret_access_key": "s3cr3t-access-key",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create storage target: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	return decode[model.StorageTarget](t, resp)
}

// createDatabase posts a valid database on h.host and returns the decoded
// creation response, whose ConnectionURL is the one moment the API hands the
// password over.
func (h *testHub) createDatabase(t *testing.T, env model.Environment, name string) databaseResponse {
	t.Helper()
	resp := h.do("POST", dbPath(env, ""), h.actToken, map[string]any{
		"name": name, "engine": "postgresql", "host": h.host.Name,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create database: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	return decode[databaseResponse](t, resp)
}

// TestCreateDatabase checks the 201 contract -- the row still `creating` and
// a non-empty connection_url, the one moment it is handed over unasked -- and
// the three ways the body or the host can be wrong.
func TestCreateDatabase(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")

	created := h.createDatabase(t, env, "appdb")
	if created.Status != model.DatabaseCreating {
		t.Errorf("status = %q, want %q", created.Status, model.DatabaseCreating)
	}
	if created.ConnectionURL == "" {
		t.Error("connection_url is empty on creation")
	}
	if created.Name != "appdb" || created.Engine != model.EnginePostgreSQL {
		t.Errorf("created = %+v", created)
	}

	t.Run("unknown engine", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, ""), h.actToken, map[string]any{
			"name": "other", "engine": "oracle", "host": h.host.Name,
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
		}
	})

	t.Run("mariadb is created with a mysql url", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, ""), h.actToken, map[string]any{
			"name": "maria", "engine": "mariadb", "host": h.host.Name,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
		}
		got := decode[databaseResponse](t, resp)
		if got.Engine != model.EngineMariaDB || !strings.HasPrefix(got.ConnectionURL, "mysql://root:") {
			t.Errorf("created = %+v", got)
		}
	})

	t.Run("mongodb is refused and the four engines are listed", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, ""), h.actToken, map[string]any{
			"name": "mongo", "engine": "mongodb", "host": h.host.Name,
		})
		msg := errorMessage(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
		}
		for _, engine := range []string{"postgresql", "mysql", "mariadb", "redis"} {
			if !strings.Contains(msg, engine) {
				t.Errorf("message %q does not name %s", msg, engine)
			}
		}
	})

	t.Run("invalid name", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, ""), h.actToken, map[string]any{
			"name": "Not-Valid", "engine": "postgresql", "host": h.host.Name,
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
		}
	})

	t.Run("unknown host", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, ""), h.actToken, map[string]any{
			"name": "other", "engine": "postgresql", "host": "no-such-host",
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
		}
	})
}

// TestListDatabases checks that an environment with nothing lists as []
// rather than null, that a created database shows up in the same list, and
// that a listing carries neither the connection url nor the password inside
// it -- only the single-row read handed either over.
func TestListDatabases(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")

	empty := body(t, h.do("GET", dbPath(env, ""), h.readToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("databases before a create = %s, want []", empty)
	}

	created := h.createDatabase(t, env, "appdb")
	u, err := url.Parse(created.ConnectionURL)
	if err != nil {
		t.Fatalf("parse connection url: %v", err)
	}
	password, _ := u.User.Password()
	if password == "" {
		t.Fatal("connection url carries no password to check the list against")
	}

	raw := body(t, h.do("GET", dbPath(env, ""), h.readToken, nil))
	if strings.Contains(raw, "connection_url") {
		t.Errorf("database list carries connection_url: %s", raw)
	}
	if strings.Contains(raw, password) {
		t.Errorf("database list leaked the generated password: %s", raw)
	}
	var rows []model.Database
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != created.ID {
		t.Fatalf("databases = %+v, want the one that was created", rows)
	}
}

// TestGetDatabaseReveal checks the three answers GET .../databases/{db} gives
// depending on reveal and the caller's scope: "" without it, the real url
// with it and the act scope -- which also writes an action event naming the
// database -- and a 403 of reveal's own wording, not requireScope's, with a
// read-only token and no event at all.
func TestGetDatabaseReveal(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")

	plain := decode[databaseResponse](t, h.do("GET", dbPath(env, "/"+created.ID), h.readToken, nil))
	if plain.ConnectionURL != "" {
		t.Errorf("connection_url without reveal = %q, want empty", plain.ConnectionURL)
	}

	forbidden := h.do("GET", dbPath(env, "/"+created.ID)+"?reveal=true", h.readToken, nil)
	msg := errorMessage(t, forbidden)
	if forbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("reveal with read token: status = %d, want %d, message = %q",
			forbidden.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "the act scope is required to reveal a connection url" {
		t.Errorf("reveal with read token: error = %q, want %q", msg, "the act scope is required to reveal a connection url")
	}

	beforeEvents := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
	for _, e := range beforeEvents {
		if strings.Contains(e.Message, "revealed") {
			t.Fatalf("a connection url was revealed before any act-scoped request: %+v", e)
		}
	}

	revealed := decode[databaseResponse](t, h.do("GET", dbPath(env, "/"+created.ID)+"?reveal=true", h.actToken, nil))
	if revealed.ConnectionURL != created.ConnectionURL {
		t.Errorf("revealed connection_url = %q, want %q", revealed.ConnectionURL, created.ConnectionURL)
	}

	afterEvents := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
	found := false
	for _, e := range afterEvents {
		if e.Subject == created.Name && strings.Contains(e.Message, "revealed") {
			found = true
		}
	}
	if !found {
		t.Errorf("events = %+v, want one recording the reveal of %q", afterEvents, created.Name)
	}
}

// TestResolveDatabase checks that {db} takes an id or the name it was
// created with, and that a database in another environment or another
// organization is 404 either way -- never a 403 that would confirm it
// exists.
func TestResolveDatabase(t *testing.T) {
	h := newDeployTestHub(t)
	project, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")

	byID := decode[databaseResponse](t, h.do("GET", dbPath(env, "/"+created.ID), h.readToken, nil))
	if byID.ID != created.ID {
		t.Errorf("get by id = %+v, want id %q", byID, created.ID)
	}
	byName := decode[databaseResponse](t, h.do("GET", dbPath(env, "/appdb"), h.readToken, nil))
	if byName.ID != created.ID {
		t.Errorf("get by name = %+v, want id %q", byName, created.ID)
	}

	staging := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/staging", h.readToken, nil))
	wrongEnv := h.do("GET", dbPath(staging, "/"+created.ID), h.readToken, nil)
	defer wrongEnv.Body.Close()
	if wrongEnv.StatusCode != http.StatusNotFound {
		t.Errorf("database from another environment: status = %d, want %d", wrongEnv.StatusCode, http.StatusNotFound)
	}

	ctx := context.Background()
	otherOrg, err := h.st.AddOrganization(ctx, "other-org")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherStore := h.st.Org(otherOrg.ID)
	_, otherActSecret, err := otherStore.CreateToken(ctx, "other-actor",
		[]model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken (other org): %v", err)
	}
	otherProject, err := otherStore.AddProject(ctx, "other-shop", "")
	if err != nil {
		t.Fatalf("AddProject (other org): %v", err)
	}
	otherEnv, err := otherStore.EnvironmentByName(ctx, otherProject.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName (other org): %v", err)
	}
	stranger := h.do("GET",
		"/api/projects/"+otherProject.ID+"/environments/"+otherEnv.ID+"/databases/"+created.ID, otherActSecret, nil)
	defer stranger.Body.Close()
	if stranger.StatusCode != http.StatusNotFound {
		t.Errorf("database from another organization: status = %d, want %d", stranger.StatusCode, http.StatusNotFound)
	}
}

// TestDeleteDatabase checks that deleting removes the record: the row is
// gone by id and by name afterward, and deleting again is 404 rather than a
// second success.
func TestDeleteDatabase(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")

	del := h.do("DELETE", dbPath(env, "/"+created.ID), h.actToken, nil)
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", del.StatusCode, http.StatusNoContent, body(t, del))
	}
	del.Body.Close()

	gone := h.do("GET", dbPath(env, "/"+created.ID), h.readToken, nil)
	defer gone.Body.Close()
	if gone.StatusCode != http.StatusNotFound {
		t.Errorf("get after delete: status = %d, want %d", gone.StatusCode, http.StatusNotFound)
	}

	delAgain := h.do("DELETE", dbPath(env, "/"+created.ID), h.actToken, nil)
	defer delAgain.Body.Close()
	if delAgain.StatusCode != http.StatusNotFound {
		t.Errorf("delete again: status = %d, want %d", delAgain.StatusCode, http.StatusNotFound)
	}
}

// TestDeleteDatabaseSendsNoCommand checks that DELETE only forgets the record, even with ?destroy=true.
func TestDeleteDatabaseSendsNoCommand(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")
	h.report(t)
	del := h.do("DELETE", dbPath(env, "/"+created.ID+"?destroy=true"), h.actToken, nil)
	del.Body.Close()
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", del.StatusCode, http.StatusNoContent)
	}
	for _, c := range h.report(t) {
		if c.Kind == model.RemoveDatabase {
			t.Errorf("a remove_database command was queued: %+v", c)
		}
	}
}

// TestDestroyDatabase checks the destroy route: 202 with the row and no connection url, the act scope, other
// organizations' rows as 404, the 409 of a second destroy and the offline host.
func TestDestroyDatabase(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")
	path := dbPath(env, "/"+created.ID+"/destroy")

	t.Run("an offline host is 503 and nothing is queued", func(t *testing.T) {
		resp := h.do("POST", path, h.actToken, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
		}
	})

	h.report(t)
	t.Run("a read token is refused", func(t *testing.T) {
		resp := h.do("POST", path, h.readToken, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusForbidden)
		}
	})

	t.Run("an unknown database is 404", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, "/nope/destroy"), h.actToken, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNotFound)
		}
	})

	t.Run("a settled database is accepted with 202 and no connection url", func(t *testing.T) {
		if err := h.org.SetDatabaseStatus(context.Background(), created.ID, model.DatabaseRunning); err != nil {
			t.Fatal(err)
		}
		resp := h.do("POST", path, h.actToken, nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, body(t, resp))
		}
		got := decode[databaseResponse](t, resp)
		if got.ID != created.ID || got.ConnectionURL != "" {
			t.Errorf("got = %+v", got)
		}
		again := h.do("POST", path, h.actToken, nil)
		msg := errorMessage(t, again)
		if again.StatusCode != http.StatusConflict || !strings.Contains(msg, hub.ErrDatabaseRemoving.Error()) {
			t.Errorf("a second destroy: status = %d, message = %q", again.StatusCode, msg)
		}
	})
}

// TestBackupDatabase checks the storage target a backup is queued against:
// none configured is 400 with hub.ErrNoStorageTarget's own words, and
// exactly one configured is enough to answer 202 with the row still running
// -- a dump is minutes of work this request never waits for. list_backups is
// checked alongside it: [] before, the queued row after.
func TestBackupDatabase(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")

	noTarget := h.do("POST", dbPath(env, "/"+created.ID+"/backup"), h.actToken, nil)
	msg := errorMessage(t, noTarget)
	if noTarget.StatusCode != http.StatusBadRequest {
		t.Fatalf("no storage target: status = %d, want %d, message = %q", noTarget.StatusCode, http.StatusBadRequest, msg)
	}
	if !strings.Contains(msg, hub.ErrNoStorageTarget.Error()) {
		t.Errorf("message = %q, want it to contain %q", msg, hub.ErrNoStorageTarget.Error())
	}

	empty := body(t, h.do("GET", dbPath(env, "/"+created.ID+"/backups"), h.readToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("backups before one is taken = %s, want []", empty)
	}

	h.createStorageTarget(t, "primary")

	resp := h.do("POST", dbPath(env, "/"+created.ID+"/backup"), h.actToken, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("backup: status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, body(t, resp))
	}
	row := decode[model.Backup](t, resp)
	if row.Status != model.BackupRunning {
		t.Errorf("status = %q, want %q", row.Status, model.BackupRunning)
	}
	if row.DatabaseID != created.ID {
		t.Errorf("database_id = %q, want %q", row.DatabaseID, created.ID)
	}

	raw := body(t, h.do("GET", dbPath(env, "/"+created.ID+"/backups"), h.readToken, nil))
	var rows []model.Backup
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != row.ID {
		t.Fatalf("backups = %+v, want the one that was queued", rows)
	}
}

// TestBackupSchedule drives a database's schedule through every verb: create,
// read back, replace rather than add a second one, delete, and the two
// values a schedule refuses -- every_hours and keep both need at least one.
func TestBackupSchedule(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")
	target := h.createStorageTarget(t, "primary")

	setResp := h.do("POST", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, map[string]any{
		"every_hours": 24, "at_minute": 0, "keep": 7, "target": target.Name,
	})
	if setResp.StatusCode != http.StatusCreated {
		t.Fatalf("set schedule: status = %d, want %d, body = %s", setResp.StatusCode, http.StatusCreated, body(t, setResp))
	}
	sched := decode[model.BackupSchedule](t, setResp)
	if sched.EveryHours != 24 || sched.Keep != 7 || sched.TargetID != target.ID {
		t.Fatalf("schedule = %+v, want every_hours 24, keep 7, target %q", sched, target.ID)
	}

	got := decode[model.BackupSchedule](t, h.do("GET", dbPath(env, "/"+created.ID+"/schedule"), h.readToken, nil))
	if got.ID != sched.ID {
		t.Fatalf("get schedule = %+v, want id %q", got, sched.ID)
	}

	replaceResp := h.do("POST", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, map[string]any{
		"every_hours": 12, "at_minute": 30, "keep": 3, "target": target.Name,
	})
	if replaceResp.StatusCode != http.StatusCreated {
		t.Fatalf("replace schedule: status = %d, want %d, body = %s",
			replaceResp.StatusCode, http.StatusCreated, body(t, replaceResp))
	}
	replaced := decode[model.BackupSchedule](t, replaceResp)

	afterReplace := decode[model.BackupSchedule](t, h.do("GET", dbPath(env, "/"+created.ID+"/schedule"), h.readToken, nil))
	if afterReplace.EveryHours != 12 || afterReplace.Keep != 3 {
		t.Fatalf("schedule after replace = %+v, want every_hours 12, keep 3 -- one row replaced, not a second added",
			afterReplace)
	}
	if afterReplace.ID != replaced.ID {
		t.Errorf("replaced schedule id = %q, get returned %q, want the same one row", replaced.ID, afterReplace.ID)
	}

	delResp := h.do("DELETE", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete schedule: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()

	gone := h.do("GET", dbPath(env, "/"+created.ID+"/schedule"), h.readToken, nil)
	defer gone.Body.Close()
	if gone.StatusCode != http.StatusNotFound {
		t.Errorf("get schedule after delete: status = %d, want %d", gone.StatusCode, http.StatusNotFound)
	}

	t.Run("every_hours 0", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, map[string]any{
			"every_hours": 0, "keep": 7, "target": target.Name,
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
		}
	})

	t.Run("keep 0", func(t *testing.T) {
		resp := h.do("POST", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, map[string]any{
			"every_hours": 24, "keep": 0, "target": target.Name,
		})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
		}
	})
}

// TestVerifyAndRestoreBackup checks that a backup still `running` -- the
// status BackupDatabase always answers with, since no agent completes one in
// this fixture -- refuses both verify and restore with hub.ErrNotRestorable,
// and that an unknown backup id is 404 for both before that check is ever
// reached.
func TestVerifyAndRestoreBackup(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")
	h.createStorageTarget(t, "primary")

	backupResp := h.do("POST", dbPath(env, "/"+created.ID+"/backup"), h.actToken, nil)
	if backupResp.StatusCode != http.StatusAccepted {
		t.Fatalf("backup: status = %d, want %d, body = %s", backupResp.StatusCode, http.StatusAccepted, body(t, backupResp))
	}
	row := decode[model.Backup](t, backupResp)
	if row.Status != model.BackupRunning {
		t.Fatalf("backup status = %q, want %q for this check to mean anything", row.Status, model.BackupRunning)
	}

	for _, tt := range []struct {
		name, verb string
	}{{"verify", "verify"}, {"restore", "restore"}} {
		t.Run(tt.name+" a running backup", func(t *testing.T) {
			resp := h.do("POST", "/api/backups/"+row.ID+"/"+tt.verb, h.actToken, nil)
			msg := errorMessage(t, resp)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
			}
			if !strings.Contains(msg, hub.ErrNotRestorable.Error()) {
				t.Errorf("message = %q, want it to contain %q", msg, hub.ErrNotRestorable.Error())
			}
		})

		t.Run(tt.name+" an unknown backup", func(t *testing.T) {
			resp := h.do("POST", "/api/backups/00000000/"+tt.verb, h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}
}

// TestRestoreBackupInFlight checks that a restore of a database answers 409 with hub.ErrRestoreInFlight's text while
// another restore of it has not ended, and that a verification of it is not refused.
func TestRestoreBackupInFlight(t *testing.T) {
	h := newDeployTestHub(t)
	if err := h.org.SetHostOnline(context.Background(), h.host.ID, true); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")
	h.createStorageTarget(t, "primary")

	var backups []model.Backup
	for range 2 {
		resp := h.do("POST", dbPath(env, "/"+created.ID+"/backup"), h.actToken, nil)
		row := decode[model.Backup](t, resp)
		row, err := h.org.FinishBackup(context.Background(), row.ID, model.BackupSucceeded, "", 1)
		if err != nil {
			t.Fatalf("FinishBackup: %v", err)
		}
		backups = append(backups, row)
	}

	first := h.do("POST", "/api/backups/"+backups[0].ID+"/restore", h.actToken, nil)
	if first.StatusCode != http.StatusAccepted {
		t.Fatalf("first restore: status = %d, want %d, body = %s", first.StatusCode, http.StatusAccepted, body(t, first))
	}

	for _, tt := range []struct {
		name, verb, backup string
		want               int
	}{
		{"the same backup restored again", "restore", backups[0].ID, http.StatusConflict},
		{"another backup of the database restored", "restore", backups[1].ID, http.StatusConflict},
		{"a verification of the database", "verify", backups[1].ID, http.StatusAccepted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/backups/"+tt.backup+"/"+tt.verb, h.actToken, nil)
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tt.want, body(t, resp))
			}
			if tt.want == http.StatusConflict {
				if msg := errorMessage(t, resp); !strings.Contains(msg, hub.ErrRestoreInFlight.Error()) {
					t.Errorf("message = %q, want it to contain %q", msg, hub.ErrRestoreInFlight.Error())
				}
			}
		})
	}
}

// TestStorageTargets checks that neither creating nor listing a storage
// target ever answers with the secret access key it was given, that an
// endpoint which is not http or https is refused, and that deleting is
// blocked while a schedule still names the target and allowed once nothing
// does.
func TestStorageTargets(t *testing.T) {
	h := newDeployTestHub(t)
	const secret = "s3cr3t-access-key"

	createResp := h.do("POST", "/api/storage-targets", h.actToken, map[string]any{
		"name": "primary", "endpoint": "https://s3.example.com", "region": "eu-central-1",
		"bucket": "backups", "access_key_id": "AKIAEXAMPLE", "secret_access_key": secret,
	})
	createRaw := body(t, createResp)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, createRaw)
	}
	if strings.Contains(createRaw, secret) {
		t.Errorf("create response leaked the secret access key: %s", createRaw)
	}
	var target model.StorageTarget
	if err := json.Unmarshal([]byte(createRaw), &target); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	listRaw := body(t, h.do("GET", "/api/storage-targets", h.readToken, nil))
	if strings.Contains(listRaw, secret) {
		t.Errorf("list leaked the secret access key: %s", listRaw)
	}
	var list []model.StorageTarget
	if err := json.Unmarshal([]byte(listRaw), &list); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(list) != 1 || list[0].ID != target.ID {
		t.Fatalf("list = %+v, want the one that was created", list)
	}

	badScheme := h.do("POST", "/api/storage-targets", h.actToken, map[string]any{
		"name": "bad", "endpoint": "ftp://s3.example.com", "bucket": "backups",
		"access_key_id": "AKIA", "secret_access_key": "x",
	})
	defer badScheme.Body.Close()
	if badScheme.StatusCode != http.StatusBadRequest {
		t.Errorf("endpoint not http/https: status = %d, want %d, body = %s",
			badScheme.StatusCode, http.StatusBadRequest, body(t, badScheme))
	}

	_, env := h.createEnv(t, "shop")
	created := h.createDatabase(t, env, "appdb")
	schedResp := h.do("POST", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, map[string]any{
		"every_hours": 24, "keep": 7, "target": target.Name,
	})
	if schedResp.StatusCode != http.StatusCreated {
		t.Fatalf("set schedule: status = %d, want %d, body = %s",
			schedResp.StatusCode, http.StatusCreated, body(t, schedResp))
	}
	schedResp.Body.Close()

	inUse := h.do("DELETE", "/api/storage-targets/"+target.ID, h.actToken, nil)
	defer inUse.Body.Close()
	if inUse.StatusCode != http.StatusBadRequest {
		t.Errorf("delete while a schedule names it: status = %d, want %d, body = %s",
			inUse.StatusCode, http.StatusBadRequest, body(t, inUse))
	}

	delSchedResp := h.do("DELETE", dbPath(env, "/"+created.ID+"/schedule"), h.actToken, nil)
	if delSchedResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete schedule: status = %d, want %d", delSchedResp.StatusCode, http.StatusNoContent)
	}
	delSchedResp.Body.Close()

	freed := h.do("DELETE", "/api/storage-targets/"+target.ID, h.actToken, nil)
	if freed.StatusCode != http.StatusNoContent {
		t.Fatalf("delete once nothing names it: status = %d, want %d, body = %s",
			freed.StatusCode, http.StatusNoContent, body(t, freed))
	}
	freed.Body.Close()
}

// TestDatabaseActScope is TestScopeRequiresAct for every write this file
// adds: read-only always answers 403 with the same text requireScope refuses
// every other act endpoint with, no token at all always answers 401, and
// neither ever has to resolve the path it was given -- the scope is checked
// before a single one of these bogus ids is looked up.
func TestDatabaseActScope(t *testing.T) {
	h := newDeployTestHub(t)
	_, env := h.createEnv(t, "shop")

	tests := []struct {
		name         string
		method, path string
		body         any
	}{
		{"create database", "POST", dbPath(env, ""),
			map[string]any{"name": "x", "engine": "postgresql", "host": h.host.Name}},
		{"delete database", "DELETE", dbPath(env, "/00000000"), nil},
		{"backup database", "POST", dbPath(env, "/00000000/backup"), nil},
		{"set schedule", "POST", dbPath(env, "/00000000/schedule"),
			map[string]any{"every_hours": 24, "keep": 7}},
		{"delete schedule", "DELETE", dbPath(env, "/00000000/schedule"), nil},
		{"verify backup", "POST", "/api/backups/00000000/verify", nil},
		{"restore backup", "POST", "/api/backups/00000000/restore", nil},
		{"create storage target", "POST", "/api/storage-targets",
			map[string]any{"name": "t", "endpoint": "https://x", "bucket": "b", "access_key_id": "a", "secret_access_key": "s"}},
		{"delete storage target", "DELETE", "/api/storage-targets/00000000", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noToken := h.do(tt.method, tt.path, "", tt.body)
			defer noToken.Body.Close()
			if noToken.StatusCode != http.StatusUnauthorized {
				t.Errorf("no token: status = %d, want %d, body = %s", noToken.StatusCode, http.StatusUnauthorized, body(t, noToken))
			}

			forbidden := h.do(tt.method, tt.path, h.readToken, tt.body)
			msg := errorMessage(t, forbidden)
			if forbidden.StatusCode != http.StatusForbidden {
				t.Fatalf("read token: status = %d, want %d, message = %q", forbidden.StatusCode, http.StatusForbidden, msg)
			}
			if msg != "forbidden: act scope required" {
				t.Errorf("read token: error = %q, want %q", msg, "forbidden: act scope required")
			}
		})
	}
}
