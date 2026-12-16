package mcpserver_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// installSecretsKey gives st a master key, which every variable read and
// write needs -- without one, store.ErrNoSecretsKey turns into a tool error
// no test in this file wants to see.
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

// addProject creates a project through Service -- the same path
// create_project takes -- with the two environments every project starts
// with.
func (f *fixture) addProject(t *testing.T, actor model.Principal, name string) model.Project {
	t.Helper()
	project, err := f.svc.AddProject(context.Background(), actor, name, "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return project
}

// addApplication creates one application named "web" in a project's
// production environment, on hosts, through Service -- the same path
// create_application takes.
func (f *fixture) addApplication(t *testing.T, actor model.Principal, projectID string, hosts []string) model.Application {
	t.Helper()
	ctx := context.Background()
	envs, err := f.svc.ListEnvironments(ctx, actor, projectID)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	var production model.Environment
	for _, e := range envs {
		if e.Name == "production" {
			production = e
		}
	}
	app, err := f.svc.AddApplication(ctx, actor, model.Application{
		ProjectID: projectID, EnvironmentID: production.ID, Name: "web",
		Kind: model.KindCompose, Source: model.SourceOf(model.KindCompose, "github.com/x/y"), Hosts: hosts,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return app
}

// TestListProjectsTool checks that list_projects reports a project together
// with the two environments it started with and the tags attached to it --
// the one call a client makes instead of one per project to see all three.
func TestListProjectsTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project := f.addProject(t, actor, "shop")
	if err := f.svc.SetTag(context.Background(), actor, model.TagProject, project.ID, "payments"); err != nil {
		t.Fatalf("SetTag: %v", err)
	}

	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "list_projects", nil)
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	// projectDetail itself is unexported; this is its shape, not its type.
	var got []struct {
		Project      model.Project       `json:"project"`
		Environments []model.Environment `json:"environments"`
		Tags         []string            `json:"tags"`
	}
	decode(t, res, &got)
	if len(got) != 1 {
		t.Fatalf("list_projects = %+v, want 1 project", got)
	}
	if got[0].Project.Name != "shop" {
		t.Errorf("project = %+v, want name %q", got[0].Project, "shop")
	}
	if len(got[0].Environments) != 2 {
		t.Errorf("environments = %+v, want 2", got[0].Environments)
	}
	if len(got[0].Tags) != 1 || got[0].Tags[0] != "payments" {
		t.Errorf("tags = %+v, want [payments]", got[0].Tags)
	}
}

// TestCreateProjectTool checks that create_project requires the act scope,
// refusing with errForbidden's exact text otherwise, and that an act
// principal's call creates what it asked for.
func TestCreateProjectTool(t *testing.T) {
	f := newFixture(t)
	server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "create_project", map[string]any{"name": "shop", "description": "the storefront"})
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var got model.Project
	decode(t, res, &got)
	if got.Name != "shop" || got.Description != "the storefront" {
		t.Errorf("create_project = %+v", got)
	}

	readOnly := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	readCS := connect(t, readOnly)
	forbidden := callTool(t, readCS, "create_project", map[string]any{"name": "denied"})
	if !forbidden.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, forbidden); text != "forbidden: token lacks act scope" {
		t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
	}
}

// TestCreateApplicationAndListApplicationsTools drives create_application
// once -- checking that the host name it was given comes back as the host's
// id -- and then list_applications with every filter it takes, each of
// which must still find the one application that exists.
func TestCreateApplicationAndListApplicationsTools(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	f.addProject(t, actor, "shop")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "create_application", map[string]any{
		"project": "shop", "environment": "production", "name": "web",
		"kind": "compose", "source_ref": "github.com/x/y", "hosts": []string{"web-1"},
	})
	if res.IsError {
		t.Fatalf("create_application: IsError, content = %v", res.Content)
	}
	var app model.Application
	decode(t, res, &app)
	if len(app.Hosts) != 1 || app.Hosts[0] != host.ID {
		t.Fatalf("app.Hosts = %+v, want [%q]", app.Hosts, host.ID)
	}

	tests := []struct {
		name string
		args map[string]any
	}{
		{"no filter", nil},
		{"by project", map[string]any{"project": "shop"}},
		{"by project and environment", map[string]any{"project": "shop", "environment": "production"}},
		{"by host", map[string]any{"host": "web-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, "list_applications", tt.args)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var got []model.Application
			decode(t, res, &got)
			if len(got) != 1 || got[0].ID != app.ID {
				t.Errorf("list_applications = %+v, want [%q]", got, app.ID)
			}
		})
	}
}

// TestSetVariableAndListVariablesTools checks that set_variable requires
// the act scope, and that a secret's value never appears in either tool's
// serialized result -- not the write that set it, and not the list that
// reads it back -- while a plain variable's value round-trips.
func TestSetVariableAndListVariablesTools(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	plainRes := callTool(t, cs, "set_variable", map[string]any{
		"scope": "organization", "name": "API_URL", "value": "https://x",
	})
	if plainRes.IsError {
		t.Fatalf("set_variable: IsError, content = %v", plainRes.Content)
	}

	secretRes := callTool(t, cs, "set_variable", map[string]any{
		"scope": "organization", "name": "DB_PASSWORD", "value": "s3cret", "secret": true,
	})
	if secretRes.IsError {
		t.Fatalf("set_variable (secret): IsError, content = %v", secretRes.Content)
	}
	var storedSecret model.Variable
	decode(t, secretRes, &storedSecret)
	if storedSecret.Value != model.Redacted {
		t.Fatalf("stored secret value = %q, want %q", storedSecret.Value, model.Redacted)
	}
	secretRaw, err := json.Marshal(secretRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if strings.Contains(string(secretRaw), "s3cret") {
		t.Fatalf("set_variable leaked the secret value: %s", secretRaw)
	}

	listRes := callTool(t, cs, "list_variables", nil)
	if listRes.IsError {
		t.Fatalf("list_variables: IsError, content = %v", listRes.Content)
	}
	listRaw, err := json.Marshal(listRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if strings.Contains(string(listRaw), "s3cret") {
		t.Fatalf("list_variables leaked the secret value: %s", listRaw)
	}
	var vars []model.Variable
	if err := json.Unmarshal(listRaw, &vars); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byName := make(map[string]model.Variable, len(vars))
	for _, v := range vars {
		byName[v.Name] = v
	}
	if byName["API_URL"].Value != "https://x" {
		t.Errorf("API_URL = %+v, want the plain value", byName["API_URL"])
	}
	if byName["DB_PASSWORD"].Value != model.Redacted {
		t.Errorf("DB_PASSWORD = %+v, want %q", byName["DB_PASSWORD"], model.Redacted)
	}

	readOnly := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	readCS := connect(t, readOnly)
	forbidden := callTool(t, readCS, "set_variable", map[string]any{"scope": "organization", "name": "X", "value": "y"})
	if !forbidden.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, forbidden); text != "forbidden: token lacks act scope" {
		t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
	}
}

// TestProjectsToolsRespectOrgBoundary is the tenancy wall from the MCP
// side, for the tools this file adds: a principal of a second organization
// sees none of the first organization's projects, applications or
// variables, and naming the first organization's project to
// create_application gets the same "not found" any other unresolved name
// would.
func TestProjectsToolsRespectOrgBoundary(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project := f.addProject(t, actor, "shop")
	f.addApplication(t, actor, project.ID, nil)
	if _, err := f.svc.SetVariable(ctx, actor, model.Variable{
		Scope: model.OrganizationScope, Name: "SHARED", Value: "value",
	}); err != nil {
		t.Fatalf("SetVariable: %v", err)
	}

	otherOrg, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	other := model.Principal{OrgID: otherOrg.ID, Token: &model.Token{Name: "other", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}}, Reach: model.ReachAll()}

	server := mcpserver.NewServer(f.svc, other, "v-test", nil)
	cs := connect(t, server)

	for _, tool := range []string{"list_projects", "list_applications", "list_variables"} {
		t.Run(tool, func(t *testing.T) {
			res := callTool(t, cs, tool, nil)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var got []any
			decode(t, res, &got)
			if len(got) != 0 {
				t.Errorf("%s = %+v, want none visible to the other organization", tool, got)
			}
		})
	}

	t.Run("create_application naming the first organization's project", func(t *testing.T) {
		res := callTool(t, cs, "create_application", map[string]any{
			"project": "shop", "environment": "production", "name": "web", "kind": "compose",
		})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); !strings.Contains(text, "not found") {
			t.Errorf("content = %q, want it to contain %q", text, "not found")
		}
	})
}

// TestProjectsToolsAreRegistered checks that every tool this file exercises
// is on the server's own list -- the same list a connecting client sees,
// since [mcpserver.NewServer] registers every tool regardless of scope.
func TestProjectsToolsAreRegistered(t *testing.T) {
	f := newFixture(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	got := make(map[string]bool, len(res.Tools))
	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		got[tool.Name] = true
		names = append(names, tool.Name)
	}
	sort.Strings(names)

	for _, want := range []string{
		"list_projects", "list_applications", "create_project", "create_application", "list_variables", "set_variable",
	} {
		if !got[want] {
			t.Errorf("tools = %v, missing %q", names, want)
		}
	}
}
