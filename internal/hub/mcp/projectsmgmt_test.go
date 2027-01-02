package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestProjectEnvironmentAndApplicationTools drives the tools that read and
// remove projects, environments and applications.
func TestProjectEnvironmentAndApplicationTools(t *testing.T) {
	f := newFixture(t)
	rows := f.earlier(t, f.seed(t))
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project, app := rows.One.Project, rows.One.Application
	otherProject, otherEnv, otherApp := f.neighbourProject(t, f.otherOrgPrincipal(t).OrgID)
	cs := f.actorServer(t)

	appArgs := func(application string) map[string]any {
		return map[string]any{"project": "shop", "environment": "production", "application": application}
	}
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "get_project", tool: "get_project", args: map[string]any{"project": "shop"},
			check: func(t *testing.T, res *mcp.CallToolResult) { f.sameAsRoute(t, res, "/api/projects/"+project) },
		},
		{
			name: "get_project of another organization's project", tool: "get_project",
			args: map[string]any{"project": otherProject}, wantErr: "not found: project",
		},
		{
			name: "list_environments", tool: "list_environments", args: map[string]any{"project": "shop"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 3 {
					t.Errorf("environments = %d, want production, staging and preview", n)
				}
				f.sameAsRoute(t, res, "/api/projects/"+project+"/environments")
			},
		},
		{
			name: "list_environments of another organization's project", tool: "list_environments",
			args: map[string]any{"project": otherProject}, wantErr: "not found: project",
		},
		{
			name: "get_environment", tool: "get_environment",
			args: map[string]any{"project": "shop", "environment": "staging"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				f.sameAsRoute(t, res, "/api/projects/"+project+"/environments/staging")
			},
		},
		{
			name: "get_environment of another organization's environment", tool: "get_environment",
			args:    map[string]any{"project": "shop", "environment": otherEnv},
			wantErr: "not found: environment",
		},
		{
			name: "delete_environment of another organization's environment", tool: "delete_environment",
			args:    map[string]any{"project": "shop", "environment": otherEnv},
			wantErr: "not found: environment",
		},
		{
			name: "delete_environment", tool: "delete_environment", events: 1,
			args: map[string]any{"project": "shop", "environment": "staging"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				envs, err := f.svc.ListEnvironments(ctx, actor, project)
				if err != nil || len(envs) != 2 {
					t.Errorf("environments = %+v, %v, want production and preview", envs, err)
				}
			},
		},
		{
			name: "get_application", tool: "get_application", args: appArgs(app),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				f.sameAsRoute(t, res, "/api/projects/"+project+"/environments/production/applications/"+app)
			},
		},
		{
			name: "get_application of another organization's application", tool: "get_application",
			args: appArgs(otherApp), wantErr: "not found: application",
		},
		{
			name: "delete_application in another organization's project", tool: "delete_application",
			args:    map[string]any{"project": otherProject, "environment": otherEnv, "application": otherApp},
			wantErr: "not found: project",
		},
		{
			name: "delete_application of another organization's application", tool: "delete_application",
			args: appArgs(otherApp), wantErr: "not found: application",
		},
		{
			name: "delete_application", tool: "delete_application", events: 1, args: appArgs(app),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				apps, err := f.svc.ListApplications(ctx, actor, store.ApplicationFilter{EnvironmentID: rows.One.Environment})
				if err != nil || len(apps) != 0 {
					t.Errorf("applications = %+v, %v, want none", apps, err)
				}
			},
		},
	})

	t.Run("delete_project takes everything under it", func(t *testing.T) {
		doomed := rows.Two.Project
		if err := f.svc.SetTag(ctx, actor, model.TagProject, doomed, "legacy"); err != nil {
			t.Fatalf("SetTag: %v", err)
		}
		f.runToolCases(t, cs, "actor", []toolCase{
			{name: "of another organization's project", tool: "delete_project",
				args: map[string]any{"project": otherProject}, wantErr: "not found: project"},
			{name: "delete_project", tool: "delete_project", events: 1,
				args: map[string]any{"project": rows.Two.ProjectName}},
		})
		envs, _ := f.svc.ListEnvironments(ctx, actor, doomed)
		apps, _ := f.svc.ListApplications(ctx, actor, store.ApplicationFilter{ProjectID: doomed})
		tags, _ := f.svc.Tags(ctx, actor, store.TagFilter{TargetID: doomed})
		if len(envs)+len(apps)+len(tags) != 0 {
			t.Errorf("left behind: %d environments, %d applications, %d tags", len(envs), len(apps), len(tags))
		}
	})
}

// A viewer of a project is refused every change to it, whatever the scopes of the token.
func TestAViewerOfAProjectMayNotChangeIt(t *testing.T) {
	f := newFixture(t)
	shop := f.earlier(t, f.seed(t)).One
	viewer := f.principal("viewer", model.ScopeRead, model.ScopeAct)
	viewer.Reach = model.ReachProjects(map[string]model.Role{shop.Project: model.RoleViewer})
	const refusal = "forbidden: your role in this project does not allow it"
	f.runToolCases(t, connect(t, mcpserver.NewServer(f.svc, viewer, "v-test", nil)), "viewer", []toolCase{
		{name: "delete_project", tool: "delete_project", args: map[string]any{"project": "shop"}, wantErr: refusal},
		{name: "delete_environment", tool: "delete_environment", wantErr: refusal,
			args: map[string]any{"project": "shop", "environment": "production"}},
		{name: "delete_application", tool: "delete_application", wantErr: refusal,
			args: map[string]any{"project": "shop", "environment": "production", "application": "storefront"}},
		{name: "get_project", tool: "get_project", args: map[string]any{"project": "shop"}},
	})
}
