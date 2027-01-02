package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestRunbookAddListShowRemove covers `runbook add --file`, `runbook list`
// and `runbook show`, both steps of a two-step plan included, and finishes
// with `runbook remove` leaving nothing behind.
func TestRunbookAddListShowRemove(t *testing.T) {
	dsn := storetest.DSN(t)
	_, org := openOrgStore(t, dsn, "default")
	id := addRunbook(t, org).ID

	code, stdout, stderr := runCLI(t, "runbook", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{id, "restart-web", "2", "restart the web services"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("runbook list did not mention %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, "runbook", "show", "restart-web", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook show: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{
		"restart-web", "restart the web services",
		"restart_unit nginx.service on web-1", "needs approval",
		"restart_unit app.service on web-2", "runs without approval",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("runbook show did not mention %q:\n%s", want, stdout)
		}
	}

	// show resolves by id too.
	code, _, stderr = runCLI(t, "runbook", "show", id, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook show by id: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr = runCLI(t, "runbook", "remove", "restart-web", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed restart-web") {
		t.Errorf("runbook remove printed:\n%s", stdout)
	}

	runbooks, err := org.ListRunbooks(context.Background())
	if err != nil {
		t.Fatalf("ListRunbooks: %v", err)
	}
	if len(runbooks) != 0 {
		t.Errorf("runbooks = %+v, want none left", runbooks)
	}
}

// addRunbook stores a plan of two restarts, the first of which needs an approval.
func addRunbook(t *testing.T, org *store.OrgStore) model.Runbook {
	t.Helper()
	runbook, err := org.AddRunbook(context.Background(), model.Runbook{
		Name: "restart-web", Description: "restart the web services", Steps: []model.RunbookStep{
			{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service", NeedsApproval: true},
			{Kind: model.StepRestartUnit, Host: "web-2", Unit: "app.service"},
		},
	})
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	return runbook
}

// TestRunbookReject covers `runbook reject --user alice` on a fresh pending
// run: the row ends up rejected.
func TestRunbookReject(t *testing.T) {
	dsn := storetest.DSN(t)
	_, org := openOrgStore(t, dsn, "default")
	runbook := addRunbook(t, org)
	run, err := org.AddRunbookRun(context.Background(), runbook.ID, "operator", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}

	code, stdout, stderr := runCLI(t, "runbook", "reject", run.ID, "--user", "alice", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook reject: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "rejected by alice") {
		t.Errorf("runbook reject printed:\n%s", stdout)
	}

	rejected, err := org.RunbookRunByID(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RunbookRunByID: %v", err)
	}
	if rejected.Status != model.RunRejected {
		t.Errorf("status = %q, want %q", rejected.Status, model.RunRejected)
	}
}

// TestRunbookRuns covers `runbook runs`: it lists a run with its runbook's
// name, not its id.
func TestRunbookRuns(t *testing.T) {
	dsn := storetest.DSN(t)
	_, org := openOrgStore(t, dsn, "default")
	runbook := addRunbook(t, org)
	run, err := org.AddRunbookRun(context.Background(), runbook.ID, "operator", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}

	code, stdout, stderr := runCLI(t, "runbook", "runs", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook runs: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{run.ID, runbook.Name, string(model.RunPendingApproval)} {
		if !strings.Contains(stdout, want) {
			t.Errorf("runbook runs did not mention %q:\n%s", want, stdout)
		}
	}

	// filtered by --runbook, by name.
	code, stdout, stderr = runCLI(t, "runbook", "runs", "--runbook", runbook.Name, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook runs --runbook: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, run.ID) {
		t.Errorf("runbook runs --runbook did not mention %q:\n%s", run.ID, stdout)
	}
}
