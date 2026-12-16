package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// installSecretsKey gives st a master key, which every variable read and
// write needs -- without one, store.ErrNoSecretsKey turns into a 500 no test
// in this file wants to see.
func installSecretsKey(t *testing.T, st *store.Store) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	if err := st.UseSecretsKey(base64.StdEncoding.EncodeToString(key)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
}

// doRaw sends a request with a raw text body instead of do's JSON encoding,
// for the one endpoint that reads its body as a .env file rather than a
// JSON value.
func (h *testHub) doRaw(method, path, bearer, rawBody string) *http.Response {
	h.t.Helper()
	req, err := http.NewRequest(method, h.server.URL+path, strings.NewReader(rawBody))
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// createApp drives POST /api/projects and .../applications with h.actToken,
// against the project's production environment, and returns all three: the
// one path every fixture below that needs an application goes through,
// since it is also what proves hosts are accepted by name and returned as
// ids.
func (h *testHub) createApp(t *testing.T, projectName string, hosts []string) (model.Project, model.Environment, model.Application) {
	t.Helper()
	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": projectName}))
	env := decode[model.Environment](t, h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))
	resp := h.do("POST", "/api/projects/"+project.ID+"/environments/"+env.ID+"/applications", h.actToken, map[string]any{
		"name":   "web",
		"kind":   "compose",
		"source": map[string]string{"kind": "compose", "ref": "github.com/x/y"},
		"hosts":  hosts,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create application: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	return project, env, decode[model.Application](t, resp)
}

// TestProjectLifecycle drives a project from creation through rename to
// deletion, and checks that both an id and the name it was created with
// resolve it along the way.
func TestProjectLifecycle(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "shop", "description": "the storefront"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.Project](t, resp)
	if created.Name != "shop" || created.Description != "the storefront" {
		t.Fatalf("created = %+v", created)
	}

	list := decode[[]model.Project](t, h.do("GET", "/api/projects", h.actToken, nil))
	if len(list) != 1 || list[0].Name != "shop" {
		t.Fatalf("list = %+v, want one project named shop", list)
	}

	byName := decode[model.Project](t, h.do("GET", "/api/projects/shop", h.actToken, nil))
	if byName.ID != created.ID {
		t.Fatalf("get by name = %+v, want id %q", byName, created.ID)
	}
	byID := decode[model.Project](t, h.do("GET", "/api/projects/"+created.ID, h.actToken, nil))
	if byID.ID != created.ID {
		t.Fatalf("get by id = %+v, want id %q", byID, created.ID)
	}

	envs := decode[[]model.Environment](t, h.do("GET", "/api/projects/shop/environments", h.actToken, nil))
	if len(envs) != 2 {
		t.Fatalf("environments = %+v, want 2", envs)
	}
	names := map[string]bool{}
	for _, e := range envs {
		names[e.Name] = true
	}
	if !names["production"] || !names["staging"] {
		t.Fatalf("environments = %+v, want production and staging", envs)
	}

	renameResp := h.do("PUT", "/api/projects/shop", h.actToken, map[string]string{"name": "storefront", "description": "renamed"})
	if renameResp.StatusCode != http.StatusOK {
		t.Fatalf("rename: status = %d, want %d, body = %s", renameResp.StatusCode, http.StatusOK, body(t, renameResp))
	}
	renamed := decode[model.Project](t, renameResp)
	if renamed.Name != "storefront" || renamed.Description != "renamed" {
		t.Fatalf("renamed = %+v", renamed)
	}

	// The id, not the old name "shop": UpdateProject changed what the row is
	// called, and by-name is exact.
	delResp := h.do("DELETE", "/api/projects/"+created.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()

	delAgain := h.do("DELETE", "/api/projects/"+created.ID, h.actToken, nil)
	if delAgain.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", delAgain.StatusCode, http.StatusNotFound)
	}
	delAgain.Body.Close()
}

// TestEnvironmentsAndApplications drives an environment and an application
// through every verb their endpoints answer, and checks the one thing an
// application's write path does that nothing else in the API does: turning
// a host name into the id the row actually holds.
func TestEnvironmentsAndApplications(t *testing.T) {
	h := newTestHub(t)
	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "acme"}))

	envResp := h.do("POST", "/api/projects/"+project.ID+"/environments", h.actToken, map[string]string{"name": "qa"})
	if envResp.StatusCode != http.StatusCreated {
		t.Fatalf("create environment: status = %d, want %d, body = %s", envResp.StatusCode, http.StatusCreated, body(t, envResp))
	}
	qa := decode[model.Environment](t, envResp)
	if qa.Name != "qa" {
		t.Fatalf("qa = %+v", qa)
	}

	appResp := h.do("POST", "/api/projects/acme/environments/production/applications", h.actToken, map[string]any{
		"name":   "web",
		"kind":   "compose",
		"source": map[string]string{"kind": "compose", "ref": "github.com/x/y"},
		"hosts":  []string{"web-1"},
	})
	if appResp.StatusCode != http.StatusCreated {
		t.Fatalf("create application: status = %d, want %d, body = %s", appResp.StatusCode, http.StatusCreated, body(t, appResp))
	}
	app := decode[model.Application](t, appResp)
	if len(app.Hosts) != 1 || app.Hosts[0] != h.host.ID {
		t.Fatalf("app.Hosts = %+v, want [%q]", app.Hosts, h.host.ID)
	}

	getResp := h.do("GET", "/api/projects/acme/environments/production/applications/web", h.actToken, nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("get: status = %d, want %d, body = %s", getResp.StatusCode, http.StatusOK, body(t, getResp))
	}
	if got := decode[model.Application](t, getResp); got.ID != app.ID {
		t.Fatalf("get = %+v, want id %q", got, app.ID)
	}

	putResp := h.do("PUT", "/api/projects/acme/environments/production/applications/web", h.actToken, map[string]any{
		"name":   "web",
		"kind":   "compose",
		"source": map[string]string{"kind": "compose", "ref": "github.com/x/z"},
		"hosts":  []string{h.host.ID},
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("update: status = %d, want %d, body = %s", putResp.StatusCode, http.StatusOK, body(t, putResp))
	}
	updated := decode[model.Application](t, putResp)
	if updated.Source["ref"] != "github.com/x/z" {
		t.Fatalf("updated.Source = %+v", updated.Source)
	}
	if len(updated.Hosts) != 1 || updated.Hosts[0] != h.host.ID {
		t.Fatalf("updated.Hosts = %+v, want [%q]", updated.Hosts, h.host.ID)
	}

	byHost := decode[[]model.Application](t, h.do("GET", "/api/applications?host=web-1", h.actToken, nil))
	if len(byHost) != 1 || byHost[0].ID != app.ID {
		t.Fatalf("list by host = %+v, want [%q]", byHost, app.ID)
	}

	delResp := h.do("DELETE", "/api/projects/acme/environments/production/applications/web", h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()

	gone := h.do("GET", "/api/projects/acme/environments/production/applications/web", h.actToken, nil)
	if gone.StatusCode != http.StatusNotFound {
		t.Fatalf("get after delete: status = %d, want %d", gone.StatusCode, http.StatusNotFound)
	}
	gone.Body.Close()
}

// scopeState threads the ids TestScopeRequiresAct's steps create into the
// ones that act on them next: an environment cannot be renamed before it
// exists, and every step after the first names something an earlier one
// made.
type scopeState struct {
	projectID string
	envID     string
	appID     string
	varID     string
}

// TestScopeRequiresAct is every write the new endpoints add, run in the
// order that keeps each step's target alive for the next: read-only always
// answers 403 without touching anything, and the act token always succeeds
// and produces what the following row names.
func TestScopeRequiresAct(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	s := &scopeState{}

	steps := []struct {
		name       string
		method     string
		path       func() string
		body       func() any
		wantStatus int
		// capture runs only against the act-token response, the one call
		// that succeeds and produces the id a later row needs.
		capture func(t *testing.T, resp *http.Response)
	}{
		{
			name: "create project", method: "POST", wantStatus: http.StatusCreated,
			path: func() string { return "/api/projects" },
			body: func() any { return map[string]string{"name": "scopeproj"} },
			capture: func(t *testing.T, resp *http.Response) {
				s.projectID = decode[model.Project](t, resp).ID
			},
		},
		{
			name: "create environment", method: "POST", wantStatus: http.StatusCreated,
			path: func() string { return "/api/projects/" + s.projectID + "/environments" },
			body: func() any { return map[string]string{"name": "stage2"} },
			capture: func(t *testing.T, resp *http.Response) {
				s.envID = decode[model.Environment](t, resp).ID
			},
		},
		{
			name: "rename environment", method: "PUT", wantStatus: http.StatusOK,
			path: func() string { return "/api/projects/" + s.projectID + "/environments/" + s.envID },
			body: func() any { return map[string]string{"name": "stage2b"} },
		},
		{
			name: "create application", method: "POST", wantStatus: http.StatusCreated,
			path: func() string {
				return "/api/projects/" + s.projectID + "/environments/" + s.envID + "/applications"
			},
			body: func() any {
				return map[string]any{"name": "svc", "kind": "compose", "source": map[string]string{"kind": "compose", "ref": "x"}}
			},
			capture: func(t *testing.T, resp *http.Response) {
				s.appID = decode[model.Application](t, resp).ID
			},
		},
		{
			name: "update application", method: "PUT", wantStatus: http.StatusOK,
			path: func() string {
				return "/api/projects/" + s.projectID + "/environments/" + s.envID + "/applications/" + s.appID
			},
			body: func() any {
				return map[string]any{"name": "svc", "kind": "compose", "source": map[string]string{"kind": "compose", "ref": "y"}}
			},
		},
		{
			name: "set tag", method: "PUT", wantStatus: http.StatusNoContent,
			path: func() string { return "/api/tags/project/" + s.projectID + "/scopetag" },
		},
		{
			name: "unset tag", method: "DELETE", wantStatus: http.StatusNoContent,
			path: func() string { return "/api/tags/project/" + s.projectID + "/scopetag" },
		},
		{
			name: "set variable", method: "PUT", wantStatus: http.StatusOK,
			path: func() string { return "/api/variables" },
			body: func() any {
				return map[string]any{"scope": "organization", "name": "SCOPE_VAR", "value": "x"}
			},
			capture: func(t *testing.T, resp *http.Response) {
				s.varID = decode[model.Variable](t, resp).ID
			},
		},
		{
			name: "delete variable", method: "DELETE", wantStatus: http.StatusNoContent,
			path: func() string { return "/api/variables/" + s.varID },
		},
		{
			name: "resolved variables", method: "GET", wantStatus: http.StatusOK,
			path: func() string {
				return "/api/projects/" + s.projectID + "/environments/" + s.envID + "/applications/" + s.appID + "/variables/resolved"
			},
		},
		{
			name: "delete application", method: "DELETE", wantStatus: http.StatusNoContent,
			path: func() string {
				return "/api/projects/" + s.projectID + "/environments/" + s.envID + "/applications/" + s.appID
			},
		},
		{
			name: "delete environment", method: "DELETE", wantStatus: http.StatusNoContent,
			path: func() string { return "/api/projects/" + s.projectID + "/environments/" + s.envID },
		},
	}

	for _, tt := range steps {
		t.Run(tt.name, func(t *testing.T) {
			var reqBody any
			if tt.body != nil {
				reqBody = tt.body()
			}
			forbidden := h.do(tt.method, tt.path(), h.readToken, reqBody)
			msg := errorMessage(t, forbidden) // reads and closes the body
			if forbidden.StatusCode != http.StatusForbidden {
				t.Fatalf("read token: status = %d, want %d, message = %q", forbidden.StatusCode, http.StatusForbidden, msg)
			}
			if msg != "forbidden: act scope required" {
				t.Errorf("read token: error = %q, want %q", msg, "forbidden: act scope required")
			}

			resp := h.do(tt.method, tt.path(), h.actToken, reqBody)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("act token: status = %d, want %d, body = %s", resp.StatusCode, tt.wantStatus, body(t, resp))
			}
			if tt.capture != nil {
				tt.capture(t, resp)
			} else {
				resp.Body.Close()
			}
		})
	}

	t.Run("import variables", func(t *testing.T) {
		forbidden := h.doRaw("POST", "/api/variables/import?scope=organization", h.readToken, "IMPORTED=1\n")
		if forbidden.StatusCode != http.StatusForbidden {
			t.Fatalf("read token: status = %d, want %d, body = %s", forbidden.StatusCode, http.StatusForbidden, body(t, forbidden))
		} else {
			forbidden.Body.Close()
		}

		resp := h.doRaw("POST", "/api/variables/import?scope=organization", h.actToken, "IMPORTED=1\n")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("act token: status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
		}
		resp.Body.Close()
	})
}

// TestTags drives one tag through PUT, a filtered GET and DELETE, and checks
// the two failures particular to it: deleting what is no longer there, and
// naming a kind that is not one of the four.
func TestTags(t *testing.T) {
	h := newTestHub(t)
	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "billing"}))

	setResp := h.do("PUT", "/api/tags/project/"+project.ID+"/payments", h.actToken, nil)
	if setResp.StatusCode != http.StatusNoContent {
		t.Fatalf("set tag: status = %d, want %d, body = %s", setResp.StatusCode, http.StatusNoContent, body(t, setResp))
	}
	setResp.Body.Close()

	tags := decode[[]model.Tag](t, h.do("GET", "/api/tags?tag=payments", h.actToken, nil))
	if len(tags) != 1 || tags[0].TargetID != project.ID || tags[0].Kind != model.TagProject {
		t.Fatalf("tags = %+v, want one project tag on %q", tags, project.ID)
	}

	delResp := h.do("DELETE", "/api/tags/project/"+project.ID+"/payments", h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete tag: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()

	delAgain := h.do("DELETE", "/api/tags/project/"+project.ID+"/payments", h.actToken, nil)
	if delAgain.StatusCode != http.StatusNotFound {
		t.Fatalf("delete tag again: status = %d, want %d", delAgain.StatusCode, http.StatusNotFound)
	}
	delAgain.Body.Close()

	badKind := h.do("PUT", "/api/tags/bogus/"+project.ID+"/payments", h.actToken, nil)
	if badKind.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown kind: status = %d, want %d", badKind.StatusCode, http.StatusBadRequest)
	}
	badKind.Body.Close()
}

// TestVariables checks that a plain variable's value round-trips, that a
// secret's never does -- neither on the write that set it nor on the list
// that reads it back -- and that a variable can be deleted by id.
func TestVariables(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	plainResp := h.do("PUT", "/api/variables", h.actToken, map[string]any{
		"scope": "organization", "name": "API_URL", "value": "https://x",
	})
	if plainResp.StatusCode != http.StatusOK {
		t.Fatalf("set: status = %d, want %d, body = %s", plainResp.StatusCode, http.StatusOK, body(t, plainResp))
	}
	plain := decode[model.Variable](t, plainResp)
	if plain.Value != "https://x" {
		t.Fatalf("plain.Value = %q, want %q", plain.Value, "https://x")
	}

	secretResp := h.do("PUT", "/api/variables", h.actToken, map[string]any{
		"scope": "organization", "name": "DB_PASSWORD", "value": "s3cret", "secret": true,
	})
	if secretResp.StatusCode != http.StatusOK {
		t.Fatalf("set secret: status = %d, want %d, body = %s", secretResp.StatusCode, http.StatusOK, body(t, secretResp))
	}
	secret := decode[model.Variable](t, secretResp)
	if secret.Value != model.Redacted {
		t.Fatalf("secret.Value = %q, want %q", secret.Value, model.Redacted)
	}

	raw := body(t, h.do("GET", "/api/variables", h.actToken, nil))
	if strings.Contains(raw, "s3cret") {
		t.Fatalf("variable list leaked the secret value: %s", raw)
	}
	var list []model.Variable
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byName := make(map[string]model.Variable, len(list))
	for _, v := range list {
		byName[v.Name] = v
	}
	if byName["API_URL"].Value != "https://x" {
		t.Fatalf("API_URL = %+v, want the plain value", byName["API_URL"])
	}
	if byName["DB_PASSWORD"].Value != model.Redacted {
		t.Fatalf("DB_PASSWORD = %+v, want %q", byName["DB_PASSWORD"], model.Redacted)
	}

	delResp := h.do("DELETE", "/api/variables/"+plain.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", delResp.StatusCode, http.StatusNoContent)
	}
	delResp.Body.Close()
}

// TestImportVariables checks that a well-formed .env body sets everything it
// names in one call, and that a line which is not NAME=value is refused
// before anything is written.
func TestImportVariables(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	envBody := "FOO=bar\n# a comment\n\nBAZ=qux\n"
	resp := h.doRaw("POST", "/api/variables/import?scope=organization", h.actToken, envBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import: status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
	}
	imported := decode[[]model.Variable](t, resp)
	if len(imported) != 2 {
		t.Fatalf("imported = %+v, want 2 variables", imported)
	}

	bad := h.doRaw("POST", "/api/variables/import?scope=organization", h.actToken, "not an assignment")
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed: status = %d, want %d, body = %s", bad.StatusCode, http.StatusBadRequest, body(t, bad))
	}
	bad.Body.Close()
}

// TestResolvedVariables sets the same name at the organization and the
// application scope and checks that the narrower one wins, and that a
// secret among the merged result still reads [model.Redacted].
func TestResolvedVariables(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	_, _, app := h.createApp(t, "storefront", []string{h.host.Name})

	orgResp := h.do("PUT", "/api/variables", h.actToken, map[string]any{
		"scope": "organization", "name": "LEVEL", "value": "org",
	})
	if orgResp.StatusCode != http.StatusOK {
		t.Fatalf("set org variable: status = %d, want %d, body = %s", orgResp.StatusCode, http.StatusOK, body(t, orgResp))
	}
	orgResp.Body.Close()

	appResp := h.do("PUT", "/api/variables", h.actToken, map[string]any{
		"scope": "application", "scope_id": app.ID, "name": "LEVEL", "value": "app",
	})
	if appResp.StatusCode != http.StatusOK {
		t.Fatalf("set application variable: status = %d, want %d, body = %s", appResp.StatusCode, http.StatusOK, body(t, appResp))
	}
	appResp.Body.Close()

	secretResp := h.do("PUT", "/api/variables", h.actToken, map[string]any{
		"scope": "application", "scope_id": app.ID, "name": "TOKEN", "value": "s3cret", "secret": true,
	})
	if secretResp.StatusCode != http.StatusOK {
		t.Fatalf("set secret: status = %d, want %d, body = %s", secretResp.StatusCode, http.StatusOK, body(t, secretResp))
	}
	secretResp.Body.Close()

	raw := body(t, h.do("GET",
		"/api/projects/"+app.ProjectID+"/environments/"+app.EnvironmentID+"/applications/"+app.ID+"/variables/resolved",
		h.actToken, nil))
	if strings.Contains(raw, "s3cret") {
		t.Fatalf("resolved variables leaked the secret: %s", raw)
	}
	var resolved []model.ResolvedVariable
	if err := json.Unmarshal([]byte(raw), &resolved); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byName := make(map[string]model.ResolvedVariable, len(resolved))
	for _, r := range resolved {
		byName[r.Name] = r
	}
	if byName["LEVEL"].Value != "app" || byName["LEVEL"].Scope != model.ApplicationScope {
		t.Fatalf("LEVEL = %+v, want application scope with value %q", byName["LEVEL"], "app")
	}
	if byName["TOKEN"].Value != model.Redacted {
		t.Fatalf("TOKEN = %+v, want %q", byName["TOKEN"], model.Redacted)
	}
}

// TestCrossOrganizationIsNotFound is the tenancy wall for every endpoint
// this file adds: a token of the other organization gets 404 for anything
// naming this organization's project, environment, application or
// variable -- never 403, which would confirm the resource exists, and never
// 200. The listing endpoints answer the other half of the same wall: they
// come back empty rather than mentioning this organization's rows.
func TestCrossOrganizationIsNotFound(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	ctx := context.Background()

	// bReadToken carries only the read scope; the endpoints below that
	// require act need the other organization's own act token instead.
	_, bActSecret, err := h.st.Org(h.bOrgID).CreateToken(ctx, "b-actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken (other org): %v", err)
	}

	project, env, app := h.createApp(t, "shop", []string{h.host.Name})

	tagResp := h.do("PUT", "/api/tags/project/"+project.ID+"/payments", h.actToken, nil)
	if tagResp.StatusCode != http.StatusNoContent {
		t.Fatalf("set tag: status = %d, want %d", tagResp.StatusCode, http.StatusNoContent)
	}
	tagResp.Body.Close()

	varResp := h.do("PUT", "/api/variables", h.actToken, map[string]any{
		"scope": "organization", "name": "SHARED", "value": "value",
	})
	if varResp.StatusCode != http.StatusOK {
		t.Fatalf("set variable: status = %d, want %d, body = %s", varResp.StatusCode, http.StatusOK, body(t, varResp))
	}
	variable := decode[model.Variable](t, varResp)

	tests := []struct {
		name         string
		method, path string
		bearer       string
	}{
		{"get project", "GET", "/api/projects/" + project.ID, h.bReadToken},
		{"get environment", "GET", "/api/projects/" + project.ID + "/environments/" + env.ID, h.bReadToken},
		{"get application", "GET",
			"/api/projects/" + project.ID + "/environments/" + env.ID + "/applications/" + app.ID, h.bReadToken},
		{"delete variable", "DELETE", "/api/variables/" + variable.ID, bActSecret},
		{"resolved variables", "GET",
			"/api/projects/" + project.ID + "/environments/" + env.ID + "/applications/" + app.ID + "/variables/resolved",
			bActSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, tt.bearer, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}

	t.Run("tag list is empty, not the other organization's", func(t *testing.T) {
		tags := decode[[]model.Tag](t, h.do("GET", "/api/tags?tag=payments", h.bReadToken, nil))
		if len(tags) != 0 {
			t.Fatalf("tags = %+v, want none visible to the other organization", tags)
		}
	})

	t.Run("variable list is empty, not the other organization's", func(t *testing.T) {
		vars := decode[[]model.Variable](t, h.do("GET", "/api/variables", h.bReadToken, nil))
		if len(vars) != 0 {
			t.Fatalf("variables = %+v, want none visible to the other organization", vars)
		}
	})

	t.Run("a project of the same name in the other organization succeeds", func(t *testing.T) {
		resp := h.do("POST", "/api/projects", bActSecret, map[string]string{"name": "shop"})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
		}
	})
}

// TestProjectsAndVariablesEmptyListsAreNotNull is TestEmptyListsAreNotNull's
// counterpart for every list endpoint this file adds.
func TestProjectsAndVariablesEmptyListsAreNotNull(t *testing.T) {
	h := newTestHub(t)

	paths := []string{"/api/projects", "/api/applications", "/api/tags", "/api/variables"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			b := body(t, h.do("GET", path, h.readToken, nil))
			if !strings.HasPrefix(strings.TrimSpace(b), "[") {
				t.Fatalf("body = %q, want it to start with [", b)
			}
		})
	}

	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "emptylists"}))
	t.Run("/api/projects/{project}/environments/{env}/applications", func(t *testing.T) {
		b := body(t, h.do("GET", "/api/projects/"+project.ID+"/environments/production/applications", h.readToken, nil))
		if !strings.HasPrefix(strings.TrimSpace(b), "[") {
			t.Fatalf("body = %q, want it to start with [", b)
		}
	})
}
