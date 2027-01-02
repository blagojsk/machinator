package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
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
	created := h.addPreview(t, app)
	t.Run("a stored preview is listed", func(t *testing.T) {
		list := decode[[]model.Preview](t, h.do("GET", "/api/previews?project="+project.ID, h.readToken, nil))
		if len(list) != 1 || list[0].ID != created.ID {
			t.Errorf("list = %+v, want the one preview", list)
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

// addPreview stores a branch preview of app.
func (h *testHub) addPreview(t *testing.T, app model.Application) model.Preview {
	t.Helper()
	pv, _, err := h.org.CreatePreview(t.Context(), store.NewPreview{
		Application: model.Application{ProjectID: app.ProjectID, EnvironmentID: app.EnvironmentID, Name: app.Name + "-feature",
			Kind: app.Kind, Source: app.Source, Hosts: app.Hosts},
		BaseApplicationID: app.ID, Kind: model.PreviewBranch, Label: "feature", Ref: "feature", MaxCount: 5,
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	return pv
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
	created := h.addPreview(t, app)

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
