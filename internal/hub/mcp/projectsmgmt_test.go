package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// TestProjectEnvironmentAndApplicationTools drives the tools that read and
// manage projects, environments and applications.
func TestProjectEnvironmentAndApplicationTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	host := f.seed(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.Name})

	neighbour := f.otherOrgPrincipal(t)
	otherProject := f.addProject(t, neighbour, "theirs")
	otherEnvs, err := f.svc.ListEnvironments(ctx, neighbour, otherProject.ID)
	if err != nil || len(otherEnvs) == 0 {
		t.Fatalf("ListEnvironments (other org) = %+v, %v", otherEnvs, err)
	}
	otherApp := f.addApplication(t, neighbour, otherProject.ID, nil)
	cs := f.actorServer(t)

	appArgs := func(extra map[string]any) map[string]any {
		args := map[string]any{"project": "shop", "environment": "production", "application": app.ID}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	var qaID any
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "get_project", tool: "get_project", args: map[string]any{"project": "shop"},
			check: func(t *testing.T, res *mcp.CallToolResult) { f.sameAsRoute(t, res, "/api/projects/"+project.ID) },
		},
		{
			name: "get_project of another organization's project", tool: "get_project",
			args: map[string]any{"project": otherProject.ID}, wantErr: "not found: project",
		},
		{
			name: "update_project", tool: "update_project", events: 1,
			args: map[string]any{"project": "shop", "name": "store", "description": "the shop"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Project
				decode(t, res, &got)
				if got.Name != "store" || got.Description != "the shop" || got.ID != project.ID {
					t.Errorf("project = %+v", got)
				}
				f.sameAsRoute(t, res, "/api/projects/"+project.ID)
			},
		},
		{
			name: "update_project refuses a blank name", tool: "update_project",
			args: map[string]any{"project": "store", "name": ""}, wantErr: "name",
		},
		{
			name: "update_project of another organization's project", tool: "update_project",
			args: map[string]any{"project": otherProject.ID, "name": "mine"}, wantErr: "not found: project",
		},
		{
			name: "list_environments", tool: "list_environments", args: map[string]any{"project": "store"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 2 {
					t.Errorf("environments = %d, want production and staging", n)
				}
				f.sameAsRoute(t, res, "/api/projects/"+project.ID+"/environments")
			},
		},
		{
			name: "list_environments of another organization's project", tool: "list_environments",
			args: map[string]any{"project": otherProject.ID}, wantErr: "not found: project",
		},
		{
			name: "get_environment", tool: "get_environment",
			args: map[string]any{"project": "store", "environment": "staging"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				f.sameAsRoute(t, res, "/api/projects/"+project.ID+"/environments/staging")
			},
		},
		{
			name: "get_environment of another organization's environment", tool: "get_environment",
			args:    map[string]any{"project": "store", "environment": otherEnvs[0].ID},
			wantErr: "not found: environment",
		},
		{
			name: "create_environment", tool: "create_environment", events: 1,
			args: map[string]any{"project": "store", "name": "qa"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				qaID = idOf(t, res)
				f.sameAsRoute(t, res, "/api/projects/"+project.ID+"/environments/qa")
			},
		},
		{
			name: "create_environment refuses a name already taken", tool: "create_environment",
			args: map[string]any{"project": "store", "name": "qa"}, wantErr: "qa",
		},
		{
			name: "update_environment", tool: "update_environment", events: 1,
			args: map[string]any{"project": "store", "environment": "qa", "name": "preview"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Environment
				decode(t, res, &got)
				if got.Name != "preview" || got.ID != qaID {
					t.Errorf("environment = %+v, want qa renamed in place", got)
				}
			},
		},
		{
			name: "update_environment refuses a name already taken", tool: "update_environment",
			args:    map[string]any{"project": "store", "environment": "preview", "name": "production"},
			wantErr: `environment "production" already exists in this project`,
		},
		{
			name: "delete_environment of another organization's environment", tool: "delete_environment",
			args:    map[string]any{"project": "store", "environment": otherEnvs[0].ID},
			wantErr: "not found: environment",
		},
		{
			name: "delete_environment", tool: "delete_environment", events: 1,
			args: map[string]any{"project": "store", "environment": "preview"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				envs, err := f.svc.ListEnvironments(ctx, actor, project.ID)
				if err != nil || len(envs) != 2 {
					t.Errorf("environments = %+v, %v, want production and staging", envs, err)
				}
			},
		},
		{
			name: "get_application", tool: "get_application", args: appArgs(map[string]any{"project": "store"}),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				f.sameAsRoute(t, res, "/api/projects/"+project.ID+"/environments/production/applications/"+app.ID)
			},
		},
		{
			name: "get_application of another organization's application", tool: "get_application",
			args:    appArgs(map[string]any{"project": "store", "application": otherApp.ID}),
			wantErr: "not found: application",
		},
		{
			name: "update_application replaces the application whole", tool: "update_application", events: 1,
			args: appArgs(map[string]any{"project": "store", "name": "web", "kind": "image",
				"source_ref": "nginx:1.27"}),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Application
				decode(t, res, &got)
				if got.Kind != model.KindImage || got.ID != app.ID || len(got.Hosts) != 0 {
					t.Errorf("application = %+v, want the same row as an image with no hosts", got)
				}
				if got.Source["ref"] != "nginx:1.27" {
					t.Errorf("source = %v, want the image given", got.Source)
				}
				f.sameAsRoute(t, res, "/api/projects/"+project.ID+"/environments/production/applications/"+app.ID)
			},
		},
		{
			name: "update_application refuses a kind that does not exist", tool: "update_application",
			args:    appArgs(map[string]any{"project": "store", "name": "web", "kind": "spaceship"}),
			wantErr: "spaceship",
		},
		{
			name: "update_application of another organization's application", tool: "update_application",
			args: appArgs(map[string]any{"project": "store", "application": otherApp.ID,
				"name": "web", "kind": "image", "source_ref": "nginx"}),
			wantErr: "not found: application",
		},
		{
			name: "delete_application of another organization's application", tool: "delete_application",
			args:    appArgs(map[string]any{"project": "store", "application": otherApp.ID}),
			wantErr: "not found: application",
		},
		{
			name: "delete_application", tool: "delete_application", events: 1,
			args: appArgs(map[string]any{"project": "store"}),
			check: func(t *testing.T, res *mcp.CallToolResult) {
				apps, err := f.svc.ListApplications(ctx, actor, store.ApplicationFilter{ProjectID: project.ID})
				if err != nil || len(apps) != 0 {
					t.Errorf("applications = %+v, %v, want none", apps, err)
				}
			},
		},
	})

	t.Run("delete_project takes everything under it", func(t *testing.T) {
		doomed := f.addProject(t, actor, "doomed")
		f.addApplication(t, actor, doomed.ID, nil)
		if err := f.svc.SetTag(ctx, actor, model.TagProject, doomed.ID, "legacy"); err != nil {
			t.Fatalf("SetTag: %v", err)
		}
		if _, err := f.svc.SetVariable(ctx, actor, model.Variable{
			Scope: model.ProjectScope, ScopeID: doomed.ID, Name: "REGION", Value: "eu",
		}); err != nil {
			t.Fatalf("SetVariable: %v", err)
		}
		f.runToolCases(t, cs, "actor", []toolCase{
			{name: "of another organization's project", tool: "delete_project",
				args: map[string]any{"project": otherProject.ID}, wantErr: "not found: project"},
			{name: "delete_project", tool: "delete_project", events: 1,
				args: map[string]any{"project": "doomed"}},
		})
		envs, _ := f.svc.ListEnvironments(ctx, actor, doomed.ID)
		apps, _ := f.svc.ListApplications(ctx, actor, store.ApplicationFilter{ProjectID: doomed.ID})
		tags, _ := f.svc.Tags(ctx, actor, store.TagFilter{TargetID: doomed.ID})
		vars, _ := f.svc.Variables(ctx, actor, store.VariableFilter{Scope: model.ProjectScope, ScopeID: doomed.ID})
		if len(envs)+len(apps)+len(tags)+len(vars) != 0 {
			t.Errorf("left behind: %d environments, %d applications, %d tags, %d variables",
				len(envs), len(apps), len(tags), len(vars))
		}
	})
}
