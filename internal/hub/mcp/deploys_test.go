package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// newDeployFixture is newFixture with the two timeouts a deploy tool reaches
// tuned short, and a secrets key installed: resolving an application's
// variables is the read every deploy makes, and without a key that turns into
// a tool error no test here wants to see. No agent ever answers in these
// tests -- the tools return the queued rows before a dispatch goroutine sends
// anything -- so a short DeployTimeout only bounds how long that detached
// goroutine runs after the test has already made its assertions.
func newDeployFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, func(c *hub.Config) {
		c.CommandTimeout = 2 * time.Second
		c.DeployTimeout = 2 * time.Second
	})
	installSecretsKey(t, f.st)
	return f
}

// deployApp adds a project and one application named "web" on a host per
// name given, through Service exactly as addApplication does.
func (f *fixture) deployApp(t *testing.T, actor model.Principal, hostNames ...string) model.Application {
	t.Helper()
	ctx := context.Background()
	ids := make([]string, 0, len(hostNames))
	for _, name := range hostNames {
		host, _, err := f.org.AddHost(ctx, name)
		if err != nil {
			t.Fatalf("AddHost(%q): %v", name, err)
		}
		ids = append(ids, host.ID)
	}
	project := f.addProject(t, actor, "shop")
	return f.addApplication(t, actor, project.ID, ids)
}

// deployArgs is the three names every deploy tool takes, read straight off
// an application: its own id resolves the same as the name it was created
// with, and using ids here keeps these tests independent of what addProject
// and addApplication chose to call theirs.
func deployArgs(app model.Application) map[string]any {
	return map[string]any{"project": app.ProjectID, "environment": app.EnvironmentID, "application": app.ID}
}

// TestDeployApplicationTool checks that deploy_application queues one row
// per host sharing a number, before any of them has been claimed.
func TestDeployApplicationTool(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1", "web-2")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "deploy_application", deployArgs(app))
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var rows []model.Deployment
	decode(t, res, &rows)
	if len(rows) != 2 {
		t.Fatalf("deploy_application returned %d rows, want one per host", len(rows))
	}
	for _, d := range rows {
		if d.Status != model.DeploymentQueued {
			t.Errorf("status = %q, want %q", d.Status, model.DeploymentQueued)
		}
		if d.Number != rows[0].Number {
			t.Errorf("numbers = %d and %d, want one shared", rows[0].Number, d.Number)
		}
		if d.ApplicationID != app.ID {
			t.Errorf("application_id = %q, want %q", d.ApplicationID, app.ID)
		}
	}
}

// TestDeployApplicationForbidden checks that a read-only token's call is
// refused with the same text every act tool refuses with, never a hidden
// tool.
func TestDeployApplicationForbidden(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, reader)

	res := callTool(t, cs, "deploy_application", deployArgs(app))
	if !res.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, res); !strings.Contains(text, "forbidden") {
		t.Errorf("content = %q, want it to contain %q", text, "forbidden")
	}
}

// TestRollbackApplicationForbidden is TestDeployApplicationForbidden for
// rollback_application, which requires the same scope.
func TestRollbackApplicationForbidden(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, reader)

	res := callTool(t, cs, "rollback_application", deployArgs(app))
	if !res.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, res); !strings.Contains(text, "forbidden") {
		t.Errorf("content = %q, want it to contain %q", text, "forbidden")
	}
}

// TestRollbackApplicationNothingToRollBackTo drives rollback_application on
// an application that has never deployed. It comes back as a tool result
// with IsError set and the reason in its text, the way "not found" does --
// the call named a real application and asked something of it that cannot be
// done yet, which is a thing a model reads and decides on, not a protocol
// failure it cannot introspect.
func TestRollbackApplicationNothingToRollBackTo(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "rollback_application", Arguments: deployArgs(app),
	})
	if err != nil {
		t.Fatalf("CallTool: %v, want a tool result carrying the refusal", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want the refusal as a tool error")
	}
	if text := contentText(t, res); !strings.Contains(text, "no earlier succeeded deployment") {
		t.Errorf("content = %q, want it to contain %q", text, "no earlier succeeded deployment")
	}
}

// TestListDeploymentsTool checks that an application with nothing queued
// against it lists as [] rather than null, and that a queued deploy shows up
// in the same list a read-only token can read.
func TestListDeploymentsTool(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	readCS := connect(t, reader)

	before := callTool(t, readCS, "list_deployments", deployArgs(app))
	if before.IsError {
		t.Fatalf("IsError, content = %v", before.Content)
	}
	var none []model.Deployment
	decode(t, before, &none)
	if len(none) != 0 {
		t.Fatalf("list_deployments = %+v, want none before a deploy", none)
	}

	actServer := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	actCS := connect(t, actServer)
	if res := callTool(t, actCS, "deploy_application", deployArgs(app)); res.IsError {
		t.Fatalf("deploy_application: IsError, content = %v", res.Content)
	}

	after := callTool(t, readCS, "list_deployments", deployArgs(app))
	if after.IsError {
		t.Fatalf("IsError, content = %v", after.Content)
	}
	var rows []model.Deployment
	decode(t, after, &rows)
	if len(rows) != 1 {
		t.Fatalf("list_deployments = %+v, want 1 row", rows)
	}
}

// TestGetDeploymentTool checks that get_deployment reads back the same
// deployment a deploy queued, and that an unknown id is a tool error naming
// it not found.
//
// It does not assert on the log's content: no agent answers in this fixture,
// so the detached dispatch goroutine started by deploy_application may have
// already found the host not reporting and written that to the very
// deployment this test reads -- the async outcome CLAUDE.md's testing notes
// say not to assert on without polling for it.
func TestGetDeploymentTool(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	deployed := callTool(t, cs, "deploy_application", deployArgs(app))
	if deployed.IsError {
		t.Fatalf("deploy_application: IsError, content = %v", deployed.Content)
	}
	var rows []model.Deployment
	decode(t, deployed, &rows)
	if len(rows) != 1 {
		t.Fatalf("deploy_application returned %+v, want 1 row", rows)
	}

	res := callTool(t, cs, "get_deployment", map[string]any{"deployment": rows[0].ID})
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var got model.Deployment
	decode(t, res, &got)
	if got.ID != rows[0].ID {
		t.Errorf("get_deployment id = %q, want %q", got.ID, rows[0].ID)
	}

	missing := callTool(t, cs, "get_deployment", map[string]any{"deployment": "00000000"})
	if !missing.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, missing); !strings.Contains(text, "not found") {
		t.Errorf("content = %q, want it to contain %q", text, "not found")
	}
}

// TestDeployToolsRespectOrgBoundary is the tenancy wall from the MCP side
// for the deploy tools: a token of a second organization, naming the first
// organization's project, environment and application by id, gets the same
// "not found" any other unresolved name would -- never a peek at what those
// ids belong to.
func TestDeployToolsRespectOrgBoundary(t *testing.T) {
	f := newDeployFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.deployApp(t, actor, "web-1")

	otherOrg, err := f.st.AddOrganization(context.Background(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	other := model.Principal{
		OrgID: otherOrg.ID,
		Token: &model.Token{Name: "other", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}

	server := mcpserver.NewServer(f.svc, other, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "deploy_application", deployArgs(app))
	if !res.IsError {
		t.Fatalf("IsError = false, want true")
	}
	if text := contentText(t, res); !strings.Contains(text, "not found") {
		t.Errorf("content = %q, want it to contain %q", text, "not found")
	}
}
