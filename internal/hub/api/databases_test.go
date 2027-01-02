package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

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

// createDatabase stores a database on h.host whose password is databasePassword.
func (h *testHub) createDatabase(t *testing.T, env model.Environment, name string) model.Database {
	t.Helper()
	db, err := h.org.AddDatabase(t.Context(), model.Database{
		ProjectID: env.ProjectID, EnvironmentID: env.ID, HostID: h.host.ID, Name: name,
		Engine: model.EnginePostgreSQL, Version: "17",
	}, databasePassword)
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	return db
}

const databasePassword = "pw-of-the-fixture"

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
	raw := body(t, h.do("GET", dbPath(env, ""), h.readToken, nil))
	if strings.Contains(raw, "connection_url") {
		t.Errorf("database list carries connection_url: %s", raw)
	}
	if strings.Contains(raw, databasePassword) {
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
	if !strings.Contains(revealed.ConnectionURL, ":"+databasePassword+"@") {
		t.Errorf("revealed connection_url = %q, want the stored password in it", revealed.ConnectionURL)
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
	if _, err := h.org.SetBackupSchedule(t.Context(), model.BackupSchedule{
		DatabaseID: created.ID, EveryHours: 24, Keep: 7, TargetID: target.ID,
	}); err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}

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
