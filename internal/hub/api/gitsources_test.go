package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// githubAppKeyPEM is the RSA key testdata/github-app.pem holds: a fixture
// and not a secret, generated once with `openssl genrsa -traditional 2048`
// so parseRSAPrivateKey has something that actually parses.
func githubAppKeyPEM(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile("testdata/github-app.pem")
	if err != nil {
		t.Fatalf("read the app key: %v", err)
	}
	return string(body)
}

// doGithubHook posts rawBody to the GitHub push webhook with signature in
// X-Hub-Signature-256, and no Authorization header at all -- like the
// application hook, the credential is the signature over the body.
func doGithubHook(h *testHub, sourceID, signature string, rawBody []byte) *http.Response {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.server.URL+GitHubHookPath+sourceID, bytes.NewReader(rawBody))
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("POST github hook: %v", err)
	}
	return resp
}

// pushBody is GitHub's push payload with only the keys the hub reads, always
// against acme/shop -- the repository every test below points its
// application's source url at.
func pushBody(ref, after, commits string) string {
	return `{"ref":"` + ref + `","after":"` + after + `","repository":{"full_name":"acme/shop"},"commits":` + commits + `}`
}

// applicationsPath is where an environment's applications are created, given
// a project and an environment id -- the one path every test below that
// creates its own application (rather than going through h.createApp) builds
// on.
func applicationsPath(projectID, envID string) string {
	return "/api/projects/" + projectID + "/environments/" + envID + "/applications"
}

// TestGitSourcesListIsNeverNull checks the same promise every list endpoint
// makes: empty is [], and a created source shows up afterwards.
func TestGitSourcesListIsNeverNull(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	empty := body(t, h.do("GET", "/api/git-sources", h.readToken, nil))
	if strings.TrimSpace(empty) != "[]" {
		t.Fatalf("git sources before any = %s, want []", empty)
	}

	created := decode[model.GitSource](t,
		h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "ci", "kind": "deploy_key"}))

	list := decode[[]model.GitSource](t, h.do("GET", "/api/git-sources", h.readToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want [%q]", list, created.ID)
	}
}

// TestCreateDeployKeySourceViaAPI checks the deploy_key shape: a public line
// that starts an ssh-ed25519 entry, and no private material anywhere in the
// raw response bytes.
func TestCreateDeployKeySourceViaAPI(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	resp := h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "ci", "kind": "deploy_key"})
	raw := body(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, raw)
	}
	var created model.GitSource
	if err := json.Unmarshal([]byte(raw), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !strings.HasPrefix(created.PublicKey, "ssh-ed25519 ") {
		t.Errorf("public key = %q, want an ssh-ed25519 line", created.PublicKey)
	}
	if strings.Contains(raw, "PRIVATE KEY") {
		t.Errorf("the raw response carries the private key: %s", raw)
	}
}

// TestCreateGitHubAppSourceViaAPI checks that a github_app source is
// created from its four fields and that neither the private key nor the
// webhook secret ever appears in the raw response.
func TestCreateGitHubAppSourceViaAPI(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	key := githubAppKeyPEM(t)

	resp := h.do("POST", "/api/git-sources", h.actToken, map[string]string{
		"name": "forge", "kind": "github_app",
		"app_id": "123456", "installation_id": "789",
		"private_key": key, "webhook_secret": "whs3cret",
	})
	raw := body(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, raw)
	}
	var created model.GitSource
	if err := json.Unmarshal([]byte(raw), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created.Kind != model.GitHubAppSource {
		t.Errorf("kind = %q, want %q", created.Kind, model.GitHubAppSource)
	}
	if created.PublicKey != "" {
		t.Errorf("public key = %q, want empty for a github app", created.PublicKey)
	}
	if strings.Contains(raw, "PRIVATE KEY") {
		t.Errorf("the raw response carries the private key: %s", raw)
	}
	if strings.Contains(raw, "whs3cret") {
		t.Errorf("the raw response carries the webhook secret: %s", raw)
	}
}

// TestCreateGitSourceUnknownKind checks that a kind other than deploy_key or
// github_app is refused before anything is stored.
func TestCreateGitSourceUnknownKind(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	resp := h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "x", "kind": "svn"})
	msg := errorMessage(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, message = %q", resp.StatusCode, http.StatusBadRequest, msg)
	}
}

// TestGitSourceScopeRequiresAct checks that create and delete both refuse a
// read-only token with the same 403 every act endpoint refuses with.
func TestGitSourceScopeRequiresAct(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	createForbidden := h.do("POST", "/api/git-sources", h.readToken, map[string]string{"name": "ci", "kind": "deploy_key"})
	msg := errorMessage(t, createForbidden)
	if createForbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("create: status = %d, want %d, message = %q", createForbidden.StatusCode, http.StatusForbidden, msg)
	}
	if msg != "forbidden: act scope required" {
		t.Errorf("create: error = %q, want %q", msg, "forbidden: act scope required")
	}

	created := decode[model.GitSource](t,
		h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "ci", "kind": "deploy_key"}))

	deleteForbidden := h.do("DELETE", "/api/git-sources/"+created.ID, h.readToken, nil)
	delMsg := errorMessage(t, deleteForbidden)
	if deleteForbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("delete: status = %d, want %d, message = %q", deleteForbidden.StatusCode, http.StatusForbidden, delMsg)
	}
	if delMsg != "forbidden: act scope required" {
		t.Errorf("delete: error = %q, want %q", delMsg, "forbidden: act scope required")
	}
}

// TestGetGitSource checks that GET resolves both by id and by name, that an
// unknown id is 404, and that another organization's source is 404 too --
// never a peek at it.
func TestGetGitSource(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	created := decode[model.GitSource](t,
		h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "ci", "kind": "deploy_key"}))

	byID := decode[model.GitSource](t, h.do("GET", "/api/git-sources/"+created.ID, h.readToken, nil))
	if byID.ID != created.ID {
		t.Fatalf("by id = %+v, want id %q", byID, created.ID)
	}
	byName := decode[model.GitSource](t, h.do("GET", "/api/git-sources/ci", h.readToken, nil))
	if byName.ID != created.ID {
		t.Fatalf("by name = %+v, want id %q", byName, created.ID)
	}

	missing := h.do("GET", "/api/git-sources/00000000", h.readToken, nil)
	defer missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Errorf("unknown id: status = %d, want %d", missing.StatusCode, http.StatusNotFound)
	}

	stranger := h.do("GET", "/api/git-sources/"+created.ID, h.bReadToken, nil)
	defer stranger.Body.Close()
	if stranger.StatusCode != http.StatusNotFound {
		t.Errorf("another organization: status = %d, want %d", stranger.StatusCode, http.StatusNotFound)
	}
}

// TestDeleteGitSource checks the 204 on an unused source, the 400 while an
// application still clones with it, and 404 for deleting the same source
// twice.
func TestDeleteGitSource(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)

	unused := decode[model.GitSource](t,
		h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "unused", "kind": "deploy_key"}))
	delResp := h.do("DELETE", "/api/git-sources/"+unused.ID, h.actToken, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", delResp.StatusCode, http.StatusNoContent, body(t, delResp))
	}
	delResp.Body.Close()

	deleteAgain := h.do("DELETE", "/api/git-sources/"+unused.ID, h.actToken, nil)
	defer deleteAgain.Body.Close()
	if deleteAgain.StatusCode != http.StatusNotFound {
		t.Errorf("delete again: status = %d, want %d", deleteAgain.StatusCode, http.StatusNotFound)
	}

	t.Run("refused while an application uses it", func(t *testing.T) {
		inUse := decode[model.GitSource](t,
			h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "in-use", "kind": "deploy_key"}))
		project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "shop"}))
		env := decode[model.Environment](t,
			h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))
		appResp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
			"name": "web", "kind": "compose",
			"source":    map[string]string{"kind": "compose", "ref": "github.com/x/y"},
			"source_id": inUse.ID,
		})
		if appResp.StatusCode != http.StatusCreated {
			appBody := body(t, appResp)
			t.Fatalf("create application: status = %d, want %d, body = %s", appResp.StatusCode, http.StatusCreated, appBody)
		}
		appResp.Body.Close()

		blocked := h.do("DELETE", "/api/git-sources/"+inUse.ID, h.actToken, nil)
		msg := errorMessage(t, blocked)
		if blocked.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d, message = %q", blocked.StatusCode, http.StatusBadRequest, msg)
		}
	})
}

// TestApplicationGitSourceFields checks that source_id, base_dir and
// watch_paths round trip through both create and update.
func TestApplicationGitSourceFields(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	first := decode[model.GitSource](t,
		h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "first", "kind": "deploy_key"}))
	second := decode[model.GitSource](t,
		h.do("POST", "/api/git-sources", h.actToken, map[string]string{"name": "second", "kind": "deploy_key"}))

	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "shop"}))
	env := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))

	createResp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
		"name": "web", "kind": "compose",
		"source":      map[string]string{"kind": "compose", "ref": "github.com/x/y"},
		"source_id":   first.ID,
		"base_dir":    "services/api",
		"watch_paths": []string{"services/api", "shared"},
	})
	if createResp.StatusCode != http.StatusCreated {
		createBody := body(t, createResp)
		t.Fatalf("create: status = %d, want %d, body = %s", createResp.StatusCode, http.StatusCreated, createBody)
	}
	app := decode[model.Application](t, createResp)
	if app.SourceID != first.ID {
		t.Errorf("source_id = %q, want %q", app.SourceID, first.ID)
	}
	if app.BaseDir != "services/api" {
		t.Errorf("base_dir = %q, want %q", app.BaseDir, "services/api")
	}
	if len(app.WatchPaths) != 2 || app.WatchPaths[0] != "services/api" || app.WatchPaths[1] != "shared" {
		t.Errorf("watch_paths = %+v, want [services/api shared]", app.WatchPaths)
	}

	putResp := h.do("PUT", applicationsPath(project.ID, env.ID)+"/"+app.ID, h.actToken, map[string]any{
		"name": "web", "kind": "compose",
		"source":      map[string]string{"kind": "compose", "ref": "github.com/x/y"},
		"source_id":   second.ID,
		"base_dir":    "services/web",
		"watch_paths": []string{"services/web"},
	})
	if putResp.StatusCode != http.StatusOK {
		putBody := body(t, putResp)
		t.Fatalf("update: status = %d, want %d, body = %s", putResp.StatusCode, http.StatusOK, putBody)
	}
	updated := decode[model.Application](t, putResp)
	if updated.SourceID != second.ID {
		t.Errorf("updated source_id = %q, want %q", updated.SourceID, second.ID)
	}
	if updated.BaseDir != "services/web" {
		t.Errorf("updated base_dir = %q, want %q", updated.BaseDir, "services/web")
	}
	if len(updated.WatchPaths) != 1 || updated.WatchPaths[0] != "services/web" {
		t.Errorf("updated watch_paths = %+v, want [services/web]", updated.WatchPaths)
	}
}

// TestGitHubPushWebhook drives POST /api/hooks/github/{source}: a correctly
// signed push is queued and carries the pushed commit as its ref, and every
// way the credential can fail to hold -- the wrong secret, none at all, or
// a source nobody holds -- answers 404, never revealing which of those it
// was.
func TestGitHubPushWebhook(t *testing.T) {
	h := newDeployTestHub(t)
	const secret = "whs3cret"
	key := githubAppKeyPEM(t)

	src := decode[model.GitSource](t, h.do("POST", "/api/git-sources", h.actToken, map[string]string{
		"name": "forge", "kind": "github_app",
		"app_id": "123456", "installation_id": "789",
		"private_key": key, "webhook_secret": secret,
	}))

	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "acme"}))
	env := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))
	appResp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
		"name": "web", "kind": "compose",
		"source":    map[string]string{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"},
		"hosts":     []string{h.host.Name},
		"source_id": src.ID,
	})
	if appResp.StatusCode != http.StatusCreated {
		appBody := body(t, appResp)
		t.Fatalf("create application: status = %d, want %d, body = %s", appResp.StatusCode, http.StatusCreated, appBody)
	}
	appResp.Body.Close()

	head := strings.Repeat("d", 40)
	rawBody := []byte(pushBody("refs/heads/main", head, `[]`))

	t.Run("a correctly signed push is queued", func(t *testing.T) {
		resp := doGithubHook(h, src.ID, hookSign(secret, rawBody), rawBody)
		raw := body(t, resp)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, raw)
		}
		var rows []model.Deployment
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows = %+v, want one queued deployment", rows)
		}
		if rows[0].Ref != head {
			t.Errorf("ref = %q, want the pushed commit %q", rows[0].Ref, head)
		}
		if rows[0].Actor != hub.HookActor {
			t.Errorf("actor = %q, want %q", rows[0].Actor, hub.HookActor)
		}
	})

	tests := []struct {
		name      string
		sourceID  string
		signature string
	}{
		{"a signature under the wrong secret", src.ID, hookSign("another secret", rawBody)},
		{"no signature header at all", src.ID, ""},
		{"a source nobody holds", "deadbeef", hookSign(secret, rawBody)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := doGithubHook(h, tt.sourceID, tt.signature, rawBody)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}
}

// TestDeployApplicationRefBody checks that a deploy's optional body can
// name a commit to bring up -- the queued rows carry it -- and that leaving
// the body out entirely still answers 202, exactly as it always has.
func TestDeployApplicationRefBody(t *testing.T) {
	h := newDeployTestHub(t)
	_, _, app := h.createApp(t, "shop", []string{h.host.Name})

	commit := strings.Repeat("f", 40)
	resp := h.do("POST", appPath(app, "/deploy"), h.actToken, map[string]string{"ref": commit})
	raw := body(t, resp)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, raw)
	}
	var rows []model.Deployment
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("no rows queued")
	}
	for _, row := range rows {
		if row.Ref != commit {
			t.Errorf("ref = %q, want %q", row.Ref, commit)
		}
	}

	t.Run("no body at all still answers 202", func(t *testing.T) {
		resp := h.do("POST", appPath(app, "/deploy"), h.actToken, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Errorf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusAccepted, body(t, resp))
		}
	})
}
