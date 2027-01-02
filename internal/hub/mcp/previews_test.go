package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// previewFixture is a deploy fixture whose one application sits on a host with a wildcard domain and the proxy on.
func previewFixture(t *testing.T) (*fixture, model.Application, model.Host) {
	t.Helper()
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")
	host, err := f.org.HostByID(context.Background(), app.Hosts[0])
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if err := f.org.SetHostWildcard(context.Background(), host.ID, "preview.example.test"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	if err := f.org.SetHostProxy(context.Background(), host.ID, true, "ops@example.test"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}
	return f, app, host
}

func TestPreviewTools(t *testing.T) {
	f, app, host := previewFixture(t)
	reader := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	args := func(extra map[string]any) map[string]any {
		out := deployArgs(app)
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	settingsPath := "/api/projects/" + app.ProjectID + "/environments/" + app.EnvironmentID + "/applications/" +
		app.ID + "/previews/settings"

	t.Run("the settings read as defaults, as the route answers", func(t *testing.T) {
		res := callTool(t, reader, "get_preview_settings", deployArgs(app))
		if res.IsError {
			t.Fatalf("IsError: %v", res.Content)
		}
		f.sameAsRoute(t, res, settingsPath)
	})
	t.Run("a read-only token cannot write", func(t *testing.T) {
		for tool, in := range map[string]map[string]any{
			"set_preview_settings": args(map[string]any{"enabled": true}),
			"create_preview":       args(map[string]any{"branch": "b", "label": "b"}),
			"remove_preview":       {"preview": "nope"},
		} {
			res := callTool(t, reader, tool, in)
			if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
				t.Errorf("%s = %v, want the act refusal", tool, res.Content)
			}
		}
	})
	created, _, err := f.org.CreatePreview(context.Background(), store.NewPreview{
		Application: model.Application{ProjectID: app.ProjectID, EnvironmentID: app.EnvironmentID, Name: "web-feature",
			Kind: app.Kind, Source: app.Source, Hosts: []string{host.ID}},
		BaseApplicationID: app.ID, Kind: model.PreviewBranch, Label: "feature", Ref: "feature", MaxCount: 5,
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	t.Run("the list equals the route", func(t *testing.T) {
		list := callTool(t, reader, "list_previews", map[string]any{})
		f.sameAsRoute(t, list, "/api/previews")
		if n := listLen(t, list); n != 1 {
			t.Errorf("list_previews holds %d, want 1", n)
		}
	})
	t.Run("the filter needs its parents", func(t *testing.T) {
		const sentence = "an application needs its project and environment, and an environment its project"
		for _, in := range []map[string]any{
			{"application": "web"},
			{"project": app.ProjectID, "application": "web"},
			{"environment": "production"},
		} {
			res := callTool(t, reader, "list_previews", in)
			if !res.IsError || contentText(t, res) != sentence {
				t.Errorf("%v = %v, want %q", in, res.Content, sentence)
			}
		}
		for _, in := range []map[string]any{
			{"project": app.ProjectID},
			{"project": app.ProjectID, "environment": app.EnvironmentID},
			deployArgs(app),
		} {
			if res := callTool(t, reader, "list_previews", in); res.IsError {
				t.Errorf("%v: %v", in, res.Content)
			}
		}
	})
	t.Run("a token restricted to another project finds nothing", func(t *testing.T) {
		restricted := model.Principal{OrgID: f.orgID, Token: &model.Token{
			Name: "restricted", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct},
		}, Reach: model.ReachProjects(map[string]model.Role{"elsewhere": model.RoleOperator})}
		rcs := connect(t, mcpserver.NewServer(f.svc, restricted, "v-test", nil))
		if res := callTool(t, rcs, "list_previews", map[string]any{}); res.IsError || listLen(t, res) != 0 {
			t.Errorf("list = %v", res.Content)
		}
		res := callTool(t, rcs, "remove_preview", map[string]any{"preview": created.ID})
		if !res.IsError || !strings.HasPrefix(contentText(t, res), "not found") {
			t.Errorf("remove = %v, want not found", res.Content)
		}
	})

}
