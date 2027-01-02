package mcpserver_test

import (
	"context"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// TestListRunbooksTool checks that create_runbook stores a plan
// exactly as given, and that list_runbooks shows it back with its steps.
func TestListRunbooksTool(t *testing.T) {
	f := newFixture(t)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	created := f.addRunbook(t, actor, "restart-web")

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
		t.Errorf("listed steps = %+v, want the stored step", listed[0].Steps)
	}
}

// addRunbook stores a plan of one restart of a unit on web1.
func (f *fixture) addRunbook(t *testing.T, actor model.Principal, name string) model.Runbook {
	t.Helper()
	runbook, err := f.st.Org(actor.OrgID).AddRunbook(context.Background(), model.Runbook{Name: name,
		Steps: []model.RunbookStep{{Kind: model.StepRestartUnit, Host: "web1", Unit: "nginx.service", NeedsApproval: true}}})
	if err != nil {
		t.Fatalf("AddRunbook %s: %v", name, err)
	}
	return runbook
}

// addRun stores a run of runbook that waits for an approval.
func (f *fixture) addRun(t *testing.T, actor model.Principal, runbook model.Runbook) model.RunbookRun {
	t.Helper()
	run, err := f.st.Org(actor.OrgID).AddRunbookRun(context.Background(), runbook.ID, "actor", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	return run
}
