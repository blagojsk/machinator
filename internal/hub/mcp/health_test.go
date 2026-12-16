package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

func TestCreateCheckBoundToApplication(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.addApplication(t, actor, f.addProject(t, actor, "shop").ID, nil)
	neighbour := f.otherOrgPrincipal(t)
	theirs := f.addApplication(t, neighbour, f.addProject(t, neighbour, "theirs").ID, nil)
	cs := f.actorServer(t)

	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "create_check bound to an application answers what the route lists", tool: "create_check", events: 1,
			args: map[string]any{"name": "api", "url": "https://api.example.com/health", "application": app.ID},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Check
				decode(t, res, &got)
				if got.ApplicationID != app.ID {
					t.Errorf("application_id = %q, want %q", got.ApplicationID, app.ID)
				}
				f.rowIn(t, res, "/api/checks")
			},
		},
		{
			name: "create_check bound to nothing carries the key empty", tool: "create_check", events: 1,
			args: map[string]any{"name": "plain", "url": "https://plain.example.com"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if raw, _ := res.StructuredContent.(map[string]any); raw["application_id"] != "" {
					t.Errorf("application_id = %v, want the empty string", raw["application_id"])
				}
			},
		},
		{
			name: "create_check naming another organization's application", tool: "create_check",
			args:    map[string]any{"name": "stolen", "url": "https://x.example.com", "application": theirs.ID},
			wantErr: "not found: application",
		},
		{
			name: "create_check naming an application that does not exist", tool: "create_check",
			args:    map[string]any{"name": "ghost", "url": "https://x.example.com", "application": "deadbeef"},
			wantErr: "not found: application",
		},
	})

	t.Run("list_checks carries application_id", func(t *testing.T) {
		res := callTool(t, cs, "list_checks", nil)
		var got []struct {
			Name          string `json:"name"`
			ApplicationID string `json:"application_id"`
		}
		decode(t, res, &got)
		by := map[string]string{}
		for _, c := range got {
			by[c.Name] = c.ApplicationID
		}
		if len(got) != 2 || by["api"] != app.ID || by["plain"] != "" {
			t.Errorf("list_checks = %v, want api bound and plain empty", by)
		}
		f.sameAsRoute(t, res, "/api/checks")
	})
}

// TestHealthReads: every tool that reads an application, a discovered application or a container answers the
// values the route answers for the same fixture.
func TestHealthReads(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host := f.onlineHost(t, "web-9")
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.ID})

	owned := model.Container{ID: "o1", Name: "shop-web", State: "running", Labels: map[string]string{
		"com.docker.compose.project": "shop-production-web-" + app.ID,
	}}
	sick := model.Container{ID: "o2", Name: "shop-worker", State: "running", Health: model.HealthUnhealthy,
		Labels: map[string]string{"com.docker.compose.project": "shop-production-web-" + app.ID}}
	foreign := model.Container{ID: "f1", Name: "foreign-web", State: "running", Health: model.HealthUnhealthy,
		Labels: map[string]string{"com.docker.compose.project": "foreign"}}
	report := model.Report{
		Host: model.HostInfo{Hostname: "web-9"}, Docker: true,
		Containers: []model.Container{owned, sick, foreign},
	}
	if _, err := f.svc.Ingest(context.Background(), host, report); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	appPath := "/api/projects/" + project.ID + "/environments/production/applications"

	tests := []struct {
		name  string
		tool  string
		args  map[string]any
		route string
		want  string // a fragment the answer carries
	}{
		{"list_applications", "list_applications", nil, "/api/applications", `"health":"degraded"`},
		{"get_application", "get_application",
			map[string]any{"project": project.Name, "environment": "production", "application": app.ID},
			appPath + "/" + app.ID, `"health":"degraded"`},
		{"list_discovered_applications", "list_discovered_applications", map[string]any{"host": host.Name},
			"/api/hosts/web-9/discovered", `"health":"degraded"`},
		{"list_containers", "list_containers", map[string]any{"host": host.Name},
			"/api/hosts/web-9/containers", `"health":"unhealthy"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			if !strings.Contains(contentText(t, res), tt.want) {
				t.Errorf("answer = %s, want it to carry %s", contentText(t, res), tt.want)
			}
			f.sameAsRoute(t, res, tt.route)
		})
	}

	t.Run("incident_summary carries the host's applications", func(t *testing.T) {
		var got hub.IncidentSummary
		decode(t, callTool(t, cs, "incident_summary", map[string]any{"host": host.Name}), &got)
		if got.Applications == nil || len(*got.Applications) != 2 {
			t.Fatalf("applications = %v, want the application and the discovered one", got.Applications)
		}
		for _, a := range *got.Applications {
			if a.Health != model.ApplicationDegraded {
				t.Errorf("application %+v, want degraded", a)
			}
		}
	})
	t.Run("get_host carries the discovered application's health", func(t *testing.T) {
		var got struct {
			Discovered []model.DiscoveredApplication `json:"discovered_applications"`
		}
		decode(t, callTool(t, cs, "get_host", map[string]any{"host": host.Name}), &got)
		if len(got.Discovered) != 1 || got.Discovered[0].Health != model.ApplicationDegraded {
			t.Errorf("discovered_applications = %+v, want one degraded", got.Discovered)
		}
	})
	t.Run("the host resource carries it", func(t *testing.T) {
		res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "machinator://hosts/" + host.Name})
		if err != nil {
			t.Fatalf("ReadResource: %v", err)
		}
		if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, `"health":"degraded"`) {
			t.Errorf("resource = %+v, want a degraded health", res.Contents)
		}
	})
}
