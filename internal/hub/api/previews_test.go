package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// previewHub is a deploy test hub with one application on a host that has a wildcard domain and the proxy on, so
// previews can be enabled for it.
func previewHub(t *testing.T) (*testHub, model.Project, model.Environment, model.Application) {
	t.Helper()
	h := newDeployTestHub(t)
	ctx := context.Background()
	if err := h.org.SetHostWildcard(ctx, h.host.ID, "preview.example.test"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	if err := h.org.SetHostProxy(ctx, h.host.ID, true, "ops@example.test"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}
	project, env, app := h.createApp(t, "acme", []string{h.host.Name})
	return h, project, env, app
}

func TestPreviewRoutes(t *testing.T) {
	h, project, _, app := previewHub(t)
	settings := appPath(app, "/previews/settings")
	enable := map[string]any{"enabled": true, "host": h.host.Name, "max_count": 1}

	t.Run("an empty list is []", func(t *testing.T) {
		resp := h.do("GET", "/api/previews", h.readToken, nil)
		if got := strings.TrimSpace(body(t, resp)); resp.StatusCode != http.StatusOK || got != "[]" {
			t.Errorf("status %d body %q, want 200 []", resp.StatusCode, got)
		}
	})
	t.Run("the settings read as the defaults", func(t *testing.T) {
		got := decode[model.PreviewSettings](t, h.do("GET", settings, h.readToken, nil))
		if got.Enabled || got.ApplicationID != app.ID {
			t.Errorf("settings = %+v, want disabled defaults", got)
		}
	})
	t.Run("a read-only token cannot write", func(t *testing.T) {
		for _, tc := range []struct{ method, path string }{
			{"PUT", settings}, {"POST", appPath(app, "/previews")}, {"DELETE", "/api/previews/nope"},
		} {
			resp := h.do(tc.method, tc.path, h.readToken, map[string]any{"enabled": true})
			if got := body(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(got, "act scope required") {
				t.Errorf("%s %s = %d %s, want 403 act scope required", tc.method, tc.path, resp.StatusCode, got)
			}
		}
	})
	t.Run("a create before enabling is a 409 with the sentence", func(t *testing.T) {
		resp := h.do("POST", appPath(app, "/previews"), h.actToken, map[string]any{"branch": "feature", "label": "feature"})
		if got := body(t, resp); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "previews") {
			t.Errorf("status %d body %s, want 409", resp.StatusCode, got)
		}
	})
	t.Run("enabling writes the settings", func(t *testing.T) {
		resp := h.do("PUT", settings, h.actToken, enable)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT = %d %s", resp.StatusCode, body(t, resp))
		}
		got := decode[model.PreviewSettings](t, resp)
		if !got.Enabled || got.MaxCount != 1 || got.HostID != h.host.ID {
			t.Errorf("settings = %+v", got)
		}
	})
	var created model.Preview
	t.Run("a branch preview is 202 and listed", func(t *testing.T) {
		resp := h.do("POST", appPath(app, "/previews"), h.actToken, map[string]any{"branch": "feature", "label": "feature"})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST = %d %s", resp.StatusCode, body(t, resp))
		}
		created = decode[model.Preview](t, resp)
		if created.Kind != model.PreviewBranch || created.Status != model.PreviewActive {
			t.Errorf("preview = %+v", created)
		}
		list := decode[[]model.Preview](t, h.do("GET", "/api/previews?project="+project.ID, h.readToken, nil))
		if len(list) != 1 || list[0].ID != created.ID {
			t.Errorf("list = %+v", list)
		}
	})
	t.Run("the cap is a 409", func(t *testing.T) {
		resp := h.do("POST", appPath(app, "/previews"), h.actToken, map[string]any{"branch": "other", "label": "other"})
		if got := body(t, resp); resp.StatusCode != http.StatusConflict ||
			!strings.Contains(got, "the application already has its maximum number of previews") ||
			strings.Contains(got, "store:") {
			t.Errorf("status %d body %s", resp.StatusCode, got)
		}
	})
	t.Run("the label again: the same branch is 202, another branch is a 409", func(t *testing.T) {
		resp := h.do("POST", appPath(app, "/previews"), h.actToken, map[string]any{"branch": "feature", "label": "feature"})
		if got := decode[model.Preview](t, resp); resp.StatusCode != http.StatusAccepted || got.ID != created.ID {
			t.Errorf("same branch: status %d preview %+v, want 202 for %s", resp.StatusCode, got, created.ID)
		}
		resp = h.do("POST", appPath(app, "/previews"), h.actToken, map[string]any{"branch": "elsewhere", "label": "feature"})
		if got := body(t, resp); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "label is taken") {
			t.Errorf("another branch: status %d body %s, want 409", resp.StatusCode, got)
		}
	})
	t.Run("both or neither of pull request and branch is a 400", func(t *testing.T) {
		for _, req := range []map[string]any{{}, {"pull_request": 3, "branch": "b", "label": "b"}} {
			resp := h.do("POST", appPath(app, "/previews"), h.actToken, req)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%v = %d %s, want 400", req, resp.StatusCode, body(t, resp))
			}
		}
	})
	t.Run("the filter needs its parents", func(t *testing.T) {
		const sentence = "an application needs its project and environment, and an environment its project"
		for _, q := range []string{"application=web", "project=" + project.ID + "&application=web", "environment=production"} {
			resp := h.do("GET", "/api/previews?"+q, h.readToken, nil)
			var out map[string]string
			if err := json.Unmarshal([]byte(body(t, resp)), &out); err != nil ||
				resp.StatusCode != http.StatusBadRequest || out["error"] != sentence {
				t.Errorf("?%s = %d %v, want 400 %q", q, resp.StatusCode, out, sentence)
			}
		}
	})
	t.Run("a preview application's settings are refused", func(t *testing.T) {
		pvApp := appPath(model.Application{ID: created.ApplicationID, ProjectID: created.ProjectID,
			EnvironmentID: previewEnvironmentID(t, h, created)}, "/settings")
		resp := h.do("PUT", pvApp, h.actToken, model.RuntimeSettings{})
		if got := body(t, resp); resp.StatusCode != http.StatusConflict ||
			!strings.Contains(got, "a preview is changed through its base application") {
			t.Errorf("status %d body %s, want 409 with the sentence", resp.StatusCode, got)
		}
	})
	t.Run("removal is 202 and the row is removing, twice", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			resp := h.do("DELETE", "/api/previews/"+created.ID, h.actToken, nil)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("DELETE = %d %s", resp.StatusCode, body(t, resp))
			}
			if got := decode[model.Preview](t, resp); got.Status != model.PreviewRemoving {
				t.Errorf("preview = %+v, want removing", got)
			}
		}
	})
	t.Run("another organization sees none and cannot remove", func(t *testing.T) {
		other, err := h.st.AddOrganization(context.Background(), "elsewhere")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		_, secret, err := h.st.Org(other.ID).CreateToken(context.Background(), "t",
			[]model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
		if err != nil {
			t.Fatalf("CreateToken: %v", err)
		}
		if got := strings.TrimSpace(body(t, h.do("GET", "/api/previews", secret, nil))); got != "[]" {
			t.Errorf("another organization lists %s, want []", got)
		}
		if resp := h.do("DELETE", "/api/previews/"+created.ID, secret, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("DELETE = %d, want 404", resp.StatusCode)
		}
	})
}

// previewEnvironmentID is the id of the environment a preview's application sits in.
func previewEnvironmentID(t *testing.T, h *testHub, pv model.Preview) string {
	t.Helper()
	app, err := h.org.ApplicationByID(context.Background(), pv.ApplicationID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	return app.EnvironmentID
}

func TestPreviewRoutesReach(t *testing.T) {
	h, project, _, app := previewHub(t)
	ctx := context.Background()
	other, err := h.org.AddProject(ctx, "other", "")
	if err != nil {
		t.Fatal(err)
	}
	both := []model.Scope{model.ScopeRead, model.ScopeAct}
	_, ownSecret, err := h.org.CreateToken(ctx, "own", both, time.Time{}, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, otherSecret, err := h.org.CreateToken(ctx, "elsewhere", both, time.Time{}, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resp := h.do("PUT", appPath(app, "/previews/settings"), h.actToken,
		map[string]any{"enabled": true, "host": h.host.Name}); resp.StatusCode != http.StatusOK {
		t.Fatalf("enable = %d %s", resp.StatusCode, body(t, resp))
	}
	created := decode[model.Preview](t, h.do("POST", appPath(app, "/previews"), h.actToken,
		map[string]any{"branch": "feature", "label": "feature"}))

	t.Run("the settings write needs every project", func(t *testing.T) {
		resp := h.do("PUT", appPath(app, "/previews/settings"), ownSecret, map[string]any{"enabled": false})
		if got := body(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(got, "restricted to a project") {
			t.Errorf("own-project token = %d %s, want 403 restricted", resp.StatusCode, got)
		}
		resp = h.do("PUT", appPath(app, "/previews/settings"), otherSecret, map[string]any{"enabled": false})
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("other-project token = %d, want 404", resp.StatusCode)
		}
	})
	t.Run("a token of another project lists none and removes none", func(t *testing.T) {
		if got := strings.TrimSpace(body(t, h.do("GET", "/api/previews", otherSecret, nil))); got != "[]" {
			t.Errorf("list = %s, want []", got)
		}
		if resp := h.do("DELETE", "/api/previews/"+created.ID, otherSecret, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("DELETE = %d, want 404", resp.StatusCode)
		}
		if resp := h.do("POST", appPath(app, "/previews"), otherSecret,
			map[string]any{"branch": "b", "label": "b"}); resp.StatusCode != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", resp.StatusCode)
		}
	})
	t.Run("the token of the project lists its preview", func(t *testing.T) {
		if list := decode[[]model.Preview](t, h.do("GET", "/api/previews", ownSecret, nil)); len(list) != 1 {
			t.Errorf("list = %+v, want one", list)
		}
	})
}

func TestTunnelIsRefusedOnAPreviewHostThroughTheRoute(t *testing.T) {
	h := newTunnelsTestHub(t)
	ctx := context.Background()
	if err := h.org.SetHostWildcard(ctx, h.host.ID, "preview.example.test"); err != nil {
		t.Fatal(err)
	}
	if err := h.org.SetHostProxy(ctx, h.host.ID, true, "ops@example.test"); err != nil {
		t.Fatal(err)
	}
	_, _, app := h.createApp(t, "acme", []string{h.host.Name})
	if resp := h.do("PUT", appPath(app, "/previews/settings"), h.actToken,
		map[string]any{"enabled": true, "host": h.host.Name}); resp.StatusCode != http.StatusOK {
		t.Fatalf("enable = %d %s", resp.StatusCode, body(t, resp))
	}
	cred := decode[model.TunnelCredential](t, h.do("POST", "/api/tunnel-credentials", h.actToken,
		cloudflareCredentialBody("cf")))
	resp := h.do("POST", "/api/hosts/"+h.host.Name+"/tunnel", h.actToken, map[string]string{"credential": cred.Name})
	if got := body(t, resp); resp.StatusCode != http.StatusConflict || !strings.Contains(got, "the host is a preview host") {
		t.Errorf("status %d body %s, want 409 the host is a preview host", resp.StatusCode, got)
	}
	if c := h.provider.snapshot(); c != (tunnelProviderCalls{}) {
		t.Errorf("the provider was called: %+v", c)
	}
}

func TestGitHubPullRequestHook(t *testing.T) {
	h := newDeployTestHub(t)
	ctx := context.Background()
	if err := h.org.SetHostWildcard(ctx, h.host.ID, "preview.example.test"); err != nil {
		t.Fatal(err)
	}
	if err := h.org.SetHostProxy(ctx, h.host.ID, true, "ops@example.test"); err != nil {
		t.Fatal(err)
	}
	const secret = "s3cret"
	src := decode[model.GitSource](t, h.do("POST", "/api/git-sources", h.actToken, map[string]any{
		"name": "forge", "kind": "github_app", "app_id": "123456", "installation_id": "789",
		"private_key": githubAppKeyPEM(t), "webhook_secret": secret,
	}))
	project := decode[model.Project](t, h.do("POST", "/api/projects", h.actToken, map[string]string{"name": "acme"}))
	env := decode[model.Environment](t,
		h.do("GET", "/api/projects/"+project.ID+"/environments/production", h.actToken, nil))
	resp := h.do("POST", applicationsPath(project.ID, env.ID), h.actToken, map[string]any{
		"name": "web", "kind": "compose",
		"source":    map[string]string{"kind": "compose", "url": "https://github.com/acme/shop.git", "ref": "main"},
		"hosts":     []string{h.host.Name},
		"source_id": src.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create application = %d %s", resp.StatusCode, body(t, resp))
	}
	app := decode[model.Application](t, resp)
	if resp := h.do("PUT", appPath(app, "/previews/settings"), h.actToken,
		map[string]any{"enabled": true, "host": h.host.Name}); resp.StatusCode != http.StatusOK {
		t.Fatalf("enable = %d %s", resp.StatusCode, body(t, resp))
	}

	head := strings.Repeat("e", 40)
	pull := func(action, state string) []byte {
		return []byte(`{"action":"` + action + `","repository":{"full_name":"acme/shop"},"pull_request":{"number":9,` +
			`"state":"` + state + `","head":{"ref":"feature","sha":"` + head + `","repo":{"full_name":"acme/shop"}},` +
			`"base":{"ref":"main","repo":{"full_name":"acme/shop"}}}}`)
	}
	send := func(event, signature string, raw []byte) *http.Response {
		req, err := http.NewRequest(http.MethodPost, h.server.URL+GitHubHookPath+src.ID, strings.NewReader(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		if event != "" {
			req.Header.Set("X-GitHub-Event", event)
		}
		if signature != "" {
			req.Header.Set("X-Hub-Signature-256", signature)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	tests := []struct {
		name, event, action, state string
		signed                     bool
		status, rows               int
	}{
		{"an unsigned pull_request", "pull_request", "opened", "open", false, http.StatusNotFound, 0},
		{"an issues event", "issues", "opened", "open", true, http.StatusAccepted, 0},
		{"a pull_request opened", "pull_request", "opened", "open", true, http.StatusAccepted, 1},
		{"a pull_request closed", "pull_request", "closed", "closed", true, http.StatusAccepted, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := pull(tc.action, tc.state)
			sig := ""
			if tc.signed {
				sig = hookSign(secret, raw)
			}
			resp := send(tc.event, sig, raw)
			got := body(t, resp)
			var rows []model.Deployment
			if resp.StatusCode == http.StatusAccepted {
				if err := json.Unmarshal([]byte(got), &rows); err != nil {
					t.Fatalf("body %s: %v", got, err)
				}
			}
			if resp.StatusCode != tc.status || len(rows) != tc.rows {
				t.Errorf("status %d rows %d body %s, want %d and %d", resp.StatusCode, len(rows), got, tc.status, tc.rows)
			}
		})
	}
	t.Run("the opened pull request left one preview, now removing", func(t *testing.T) {
		list := decode[[]model.Preview](t, h.do("GET", "/api/previews", h.readToken, nil))
		if len(list) != 1 || list[0].Number != 9 || list[0].Status != model.PreviewRemoving {
			t.Errorf("list = %+v", list)
		}
	})
}

func TestPreviewDeployThatCannotBeQueuedIs503(t *testing.T) {
	h, _, _, app := previewHub(t)
	resp := h.do("PUT", appPath(app, "/previews/settings"), h.actToken,
		map[string]any{"enabled": true, "host": h.host.Name, "max_count": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT = %d %s", resp.StatusCode, body(t, resp))
	}
	storetest.Exec(t, h.st, `CREATE FUNCTION refuse_deploy() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'deploy refused'; END $$;
		CREATE TRIGGER refuse_deploy BEFORE INSERT ON deployments FOR EACH ROW EXECUTE FUNCTION refuse_deploy()`)
	resp = h.do("POST", appPath(app, "/previews"), h.actToken, map[string]any{"branch": "feature", "label": "feature"})
	if got := body(t, resp); resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(got, "the preview's deploy could not be queued; try again") {
		t.Errorf("status %d body %s, want 503 with the sentence", resp.StatusCode, got)
	}
}
