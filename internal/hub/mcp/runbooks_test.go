package mcpserver_test

import (
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// restartUnitStep is the one step every test in this file plans with: a kind
// that needs no host to exist for create_runbook or list_runbooks to accept
// it -- a host is only resolved once a run actually executes, which the
// approval gate stops before it does since needs_approval is true here.
//
// needs_approval is spelled out explicitly rather than left for
// [model.RunbookStep.UnmarshalJSON] to default: the tool's generated input
// schema, reflected from that struct's own JSON tags, marks the field
// required, so a call through this package's tools must give it.
func restartUnitStep(host, unit string) map[string]any {
	return map[string]any{"kind": "restart_unit", "host": host, "unit": unit, "needs_approval": true}
}

// createRunbookArgs is create_runbook's argument for a plan named name, with
// one restart_unit step.
func createRunbookArgs(name string) map[string]any {
	return map[string]any{
		"name":        name,
		"description": "restart the web unit",
		"steps":       []map[string]any{restartUnitStep("web1", "nginx.service")},
	}
}

// TestCreateAndListRunbooksTools checks that create_runbook stores a plan
// exactly as given, and that list_runbooks shows it back with its steps.
func TestCreateAndListRunbooksTools(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	createRes := callTool(t, cs, "create_runbook", createRunbookArgs("restart-web"))
	if createRes.IsError {
		t.Fatalf("create_runbook: IsError, content = %v", createRes.Content)
	}
	var created model.Runbook
	decode(t, createRes, &created)
	if created.Name != "restart-web" || len(created.Steps) != 1 {
		t.Fatalf("created = %+v, want one step named restart-web", created)
	}
	if created.Steps[0].Kind != model.StepRestartUnit || created.Steps[0].Unit != "nginx.service" {
		t.Errorf("step = %+v, want a restart_unit step of nginx.service", created.Steps[0])
	}

	listRes := callTool(t, cs, "list_runbooks", nil)
	if listRes.IsError {
		t.Fatalf("list_runbooks: IsError, content = %v", listRes.Content)
	}
	var listed []model.Runbook
	decode(t, listRes, &listed)
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("list_runbooks = %+v, want just %+v", listed, created)
	}
	if len(listed[0].Steps) != 1 || listed[0].Steps[0].Host != "web1" {
		t.Errorf("listed steps = %+v, want the step create_runbook stored", listed[0].Steps)
	}
}

// TestRunbookToolsActScope checks the runbook tools' half of the act wall:
// a read-only token is refused on create_runbook and start_runbook with the
// same text every other act tool refuses with, while list_runbooks -- a
// read, not an act -- still works for it.
func TestRunbookToolsActScope(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	createRes := callTool(t, cs, "create_runbook", createRunbookArgs("restart-web"))
	if createRes.IsError {
		t.Fatalf("create_runbook: IsError, content = %v", createRes.Content)
	}
	var created model.Runbook
	decode(t, createRes, &created)

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	readerCS := connect(t, reader)

	t.Run("create_runbook forbidden", func(t *testing.T) {
		res := callTool(t, readerCS, "create_runbook", createRunbookArgs("another"))
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	t.Run("start_runbook forbidden", func(t *testing.T) {
		res := callTool(t, readerCS, "start_runbook", map[string]any{"runbook": created.ID})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	t.Run("list_runbooks still works", func(t *testing.T) {
		res := callTool(t, readerCS, "list_runbooks", nil)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
	})
}

// TestCreateRunbookInvalidStepKind checks that a step naming an operation
// outside the vocabulary is refused naming the problem, rather than the
// store discovering it as a protocol failure a model can't introspect.
func TestCreateRunbookInvalidStepKind(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	args := map[string]any{
		"name":  "bad-plan",
		"steps": []map[string]any{{"kind": "delete_everything", "needs_approval": true}},
	}
	res := callTool(t, cs, "create_runbook", args)
	if !res.IsError {
		t.Fatalf("IsError = false, want true")
	}
	text := contentText(t, res)
	if !strings.Contains(text, model.ErrInvalidRunbook.Error()) || !strings.Contains(text, "delete_everything") {
		t.Errorf("content = %q, want it to name the invalid kind", text)
	}
}

// TestStartRunbookTool checks that start_runbook answers with a run waiting
// for a person when a step needs approval -- the default every step here
// leaves unchanged -- and that get_runbook_run reads the same run back.
func TestStartRunbookTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	createRes := callTool(t, cs, "create_runbook", createRunbookArgs("restart-web"))
	if createRes.IsError {
		t.Fatalf("create_runbook: IsError, content = %v", createRes.Content)
	}
	var created model.Runbook
	decode(t, createRes, &created)

	startRes := callTool(t, cs, "start_runbook", map[string]any{"runbook": created.ID})
	if startRes.IsError {
		t.Fatalf("start_runbook: IsError, content = %v", startRes.Content)
	}
	var run model.RunbookRun
	decode(t, startRes, &run)
	if run.Status != model.RunPendingApproval {
		t.Fatalf("status = %q, want %q", run.Status, model.RunPendingApproval)
	}

	getRes := callTool(t, cs, "get_runbook_run", map[string]any{"run": run.ID})
	if getRes.IsError {
		t.Fatalf("get_runbook_run: IsError, content = %v", getRes.Content)
	}
	var got model.RunbookRun
	decode(t, getRes, &got)
	if got.ID != run.ID || got.Status != model.RunPendingApproval {
		t.Errorf("get_runbook_run = %+v, want the run start_runbook just returned", got)
	}
}
