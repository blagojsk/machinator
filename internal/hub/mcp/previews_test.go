package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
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
	cs := f.actorServer(t)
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
	t.Run("a create before enabling is a tool error with the sentence", func(t *testing.T) {
		res := callTool(t, cs, "create_preview", args(map[string]any{"branch": "feature", "label": "feature"}))
		if !res.IsError || !strings.Contains(contentText(t, res), "previews") {
			t.Errorf("IsError = %v, content = %v", res.IsError, res.Content)
		}
	})
	t.Run("enabling is written under the token's name", func(t *testing.T) {
		before := len(f.actionEvents(t))
		res := callTool(t, cs, "set_preview_settings", args(map[string]any{"enabled": true, "host": host.Name, "max_count": 1}))
		if res.IsError {
			t.Fatalf("IsError: %v", res.Content)
		}
		var got model.PreviewSettings
		decode(t, res, &got)
		if !got.Enabled || got.HostID != host.ID || got.MaxCount != 1 {
			t.Errorf("settings = %+v", got)
		}
		events := f.actionEvents(t)
		if len(events) <= before {
			t.Fatalf("no action event was written")
		}
		for _, e := range events {
			if e.Actor != "actor" && e.Actor != "auditor" {
				t.Errorf("an event names %q: %+v", e.Actor, e)
			}
		}
	})
	var created model.Preview
	t.Run("create names the token and the list equals the route", func(t *testing.T) {
		before := len(f.actionEvents(t))
		res := callTool(t, cs, "create_preview", args(map[string]any{"branch": "feature", "label": "feature"}))
		if res.IsError {
			t.Fatalf("IsError: %v", res.Content)
		}
		decode(t, res, &created)
		if created.Kind != model.PreviewBranch || created.Status != model.PreviewActive {
			t.Errorf("preview = %+v", created)
		}
		if len(f.actionEvents(t)) <= before {
			t.Errorf("create_preview wrote no action event")
		}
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
	t.Run("the cap is a tool error", func(t *testing.T) {
		res := callTool(t, cs, "create_preview", args(map[string]any{"branch": "other", "label": "other"}))
		if !res.IsError || !strings.Contains(contentText(t, res), "maximum number of previews") {
			t.Errorf("IsError = %v, content = %v", res.IsError, res.Content)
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
	t.Run("remove marks the row removing and names the token", func(t *testing.T) {
		before := len(f.actionEvents(t))
		res := callTool(t, cs, "remove_preview", map[string]any{"preview": created.ID})
		if res.IsError {
			t.Fatalf("IsError: %v", res.Content)
		}
		var got model.Preview
		decode(t, res, &got)
		if got.Status != model.PreviewRemoving {
			t.Errorf("preview = %+v", got)
		}
		if len(f.actionEvents(t)) <= before {
			t.Errorf("remove_preview wrote no action event")
		}
	})
}

func TestPreviewDeployThatCannotBeQueuedIsAToolError(t *testing.T) {
	f, app, host := previewFixture(t)
	cs := f.actorServer(t)
	in := deployArgs(app)
	in["enabled"], in["host"], in["max_count"] = true, host.Name, 1
	if res := callTool(t, cs, "set_preview_settings", in); res.IsError {
		t.Fatalf("IsError: %v", res.Content)
	}
	storetest.Exec(t, f.st, `CREATE FUNCTION refuse_deploy() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'deploy refused'; END $$;
		CREATE TRIGGER refuse_deploy BEFORE INSERT ON deployments FOR EACH ROW EXECUTE FUNCTION refuse_deploy()`)
	in = deployArgs(app)
	in["branch"], in["label"] = "feature", "feature"
	res := callTool(t, cs, "create_preview", in)
	if !res.IsError || !strings.Contains(contentText(t, res), "the preview's deploy could not be queued; try again") {
		t.Errorf("IsError = %v, content = %v, want a tool error with the sentence", res.IsError, res.Content)
	}
}
