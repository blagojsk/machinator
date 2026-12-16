package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// twoStepPlan is a valid plan: one step that needs approval (the default) and
// one that says explicitly it does not, so runbook.NeedsApproval() is true of
// the plan as a whole.
const twoStepPlan = `{
	"name": "restart-web",
	"description": "restart the web services",
	"steps": [
		{"kind": "restart_unit", "host": "web-1", "unit": "nginx.service"},
		{"kind": "restart_unit", "host": "web-2", "unit": "app.service", "needs_approval": false}
	]
}`

// unapprovedPlan needs no approval at all: both steps say so.
const unapprovedPlan = `{
	"name": "restart-cache",
	"description": "",
	"steps": [
		{"kind": "restart_unit", "host": "web-1", "unit": "redis.service", "needs_approval": false}
	]
}`

// badKindPlan names a step kind outside the vocabulary.
const badKindPlan = `{
	"name": "launch",
	"description": "",
	"steps": [
		{"kind": "launch_missiles", "host": "web-1"}
	]
}`

// writeRunbookFile writes body to a file under t.TempDir() and returns its
// path.
func writeRunbookFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runbook.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write runbook file: %v", err)
	}
	return path
}

// TestRunbookAddListShowRemove covers `runbook add --file`, `runbook list`
// and `runbook show`, both steps of a two-step plan included, and finishes
// with `runbook remove` leaving nothing behind.
func TestRunbookAddListShowRemove(t *testing.T) {
	dsn := storetest.DSN(t)
	path := writeRunbookFile(t, twoStepPlan)

	code, stdout, stderr := runCLI(t, "runbook", "add", "--file", path, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "runbook restart-web added (id ") {
		t.Errorf("runbook add printed:\n%s", stdout)
	}
	id := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "runbook", "list", "--database-url", dsn)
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

	_, org := openOrgStore(t, dsn, "default")
	runbooks, err := org.ListRunbooks(context.Background())
	if err != nil {
		t.Fatalf("ListRunbooks: %v", err)
	}
	if len(runbooks) != 0 {
		t.Errorf("runbooks = %+v, want none left", runbooks)
	}
}

// TestRunbookAddRefusals covers what `runbook add` refuses: a step whose kind
// is not in the vocabulary is a run-time failure naming the kind, not a usage
// error, and a missing --file is a usage error. Neither stores anything.
func TestRunbookAddRefusals(t *testing.T) {
	tests := []struct {
		name     string
		args     func(t *testing.T) []string
		wantCode int
		wantErr  string
	}{
		{
			name: "unknown step kind",
			args: func(t *testing.T) []string {
				return []string{"--file", writeRunbookFile(t, badKindPlan)}
			},
			wantCode: exitError,
			wantErr:  "launch_missiles",
		},
		{
			name:     "missing --file",
			args:     func(t *testing.T) []string { return nil },
			wantCode: exitUsage,
			wantErr:  "--file is required",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			args := append([]string{"runbook", "add"}, tc.args(t)...)
			args = append(args, "--database-url", dsn)
			code, _, stderr := runCLI(t, args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tc.wantCode, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr %q does not contain %q", stderr, tc.wantErr)
			}

			_, org := openOrgStore(t, dsn, "default")
			runbooks, err := org.ListRunbooks(context.Background())
			if err != nil {
				t.Fatalf("ListRunbooks: %v", err)
			}
			if len(runbooks) != 0 {
				t.Errorf("runbooks = %+v, want none stored", runbooks)
			}
		})
	}
}

// addRunbook stores the plan through the CLI, the way an operator would, and
// returns its name.
func addRunbook(t *testing.T, dsn, body string) string {
	t.Helper()
	path := writeRunbookFile(t, body)
	code, stdout, stderr := runCLI(t, "runbook", "add", "--file", path, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook add: exit %d, stderr: %s", code, stderr)
	}
	for _, line := range strings.Split(stdout, "\n") {
		if rest, ok := strings.CutPrefix(line, "runbook "); ok {
			name, _, ok := strings.Cut(rest, " added (id ")
			if ok {
				return name
			}
		}
	}
	t.Fatalf("no runbook name in output:\n%s", stdout)
	return ""
}

// oneRunbookRun reads back the single run of runbookName through the store,
// the way runtimeApp reads an application back: through the store, never
// through what a command printed.
func oneRunbookRun(t *testing.T, dsn, orgName, runbookID string) model.RunbookRun {
	t.Helper()
	_, org := openOrgStore(t, dsn, orgName)
	runs, err := org.ListRunbookRuns(context.Background(), runbookID, 0)
	if err != nil {
		t.Fatalf("ListRunbookRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %+v, want exactly 1", runs)
	}
	return runs[0]
}

func runbookIDOf(t *testing.T, org *store.OrgStore, name string) string {
	t.Helper()
	rb, err := org.RunbookByName(context.Background(), name)
	if err != nil {
		t.Fatalf("RunbookByName: %v", err)
	}
	return rb.ID
}

// TestRunbookRunNeedsApproval covers `runbook run` on a plan with a step that
// needs approval: it prints that the run is waiting, and the row it wrote is
// pending_approval with approved_by empty.
func TestRunbookRunNeedsApproval(t *testing.T) {
	dsn := storetest.DSN(t)
	name := addRunbook(t, dsn, twoStepPlan)

	code, stdout, stderr := runCLI(t, "runbook", "run", name, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook run: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "waiting for approval") {
		t.Errorf("runbook run printed:\n%s", stdout)
	}

	_, org := openOrgStore(t, dsn, "default")
	run := oneRunbookRun(t, dsn, "default", runbookIDOf(t, org, name))
	if run.Status != model.RunPendingApproval {
		t.Errorf("status = %q, want %q", run.Status, model.RunPendingApproval)
	}
	if run.ApprovedBy != "" {
		t.Errorf("approved_by = %q, want empty", run.ApprovedBy)
	}
	if run.RequestedBy != cliActor {
		t.Errorf("requested_by = %q, want %q", run.RequestedBy, cliActor)
	}

	events, err := org.Events(context.Background(), store.EventFilter{Kind: model.EventRunbookPending})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v, want exactly 1 runbook_pending event", events)
	}
	if !strings.Contains(events[0].Message, run.ID) || !strings.Contains(events[0].Message, name) {
		t.Errorf("event message = %q, want it to name the run and the runbook", events[0].Message)
	}
}

// TestRunbookRunNoApprovalNeeded covers `runbook run` on a plan where no step
// needs approval: the row is approved by the CLI itself and an action event,
// not a runbook_pending one, records it.
func TestRunbookRunNoApprovalNeeded(t *testing.T) {
	dsn := storetest.DSN(t)
	name := addRunbook(t, dsn, unapprovedPlan)

	code, stdout, stderr := runCLI(t, "runbook", "run", name, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook run: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "hub starts it within a few seconds") {
		t.Errorf("runbook run printed:\n%s", stdout)
	}

	_, org := openOrgStore(t, dsn, "default")
	run := oneRunbookRun(t, dsn, "default", runbookIDOf(t, org, name))
	if run.Status != model.RunPendingApproval {
		t.Errorf("status = %q, want %q (the hub claims it, not the CLI)", run.Status, model.RunPendingApproval)
	}
	if run.ApprovedBy != cliActor {
		t.Errorf("approved_by = %q, want %q", run.ApprovedBy, cliActor)
	}

	// Two action events: the plan being written down, and the run being
	// started with nobody left to ask.
	events, err := org.Events(context.Background(), store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v, want the add and the run", events)
	}
	if !strings.Contains(events[0].Message, "started by cli") {
		t.Errorf("newest event = %q, want the run", events[0].Message)
	}
	if !strings.Contains(events[1].Message, "added by cli") {
		t.Errorf("older event = %q, want the plan being written down", events[1].Message)
	}
}

// TestRunbookApprove covers `runbook approve --user alice`: the row carries
// alice as approved_by and is still pending_approval, and an action event
// names her.
func TestRunbookApprove(t *testing.T) {
	dsn := storetest.DSN(t)
	name := addRunbook(t, dsn, twoStepPlan)
	if code, _, stderr := runCLI(t, "runbook", "run", name, "--database-url", dsn); code != exitOK {
		t.Fatalf("runbook run: exit %d, stderr: %s", code, stderr)
	}
	_, org := openOrgStore(t, dsn, "default")
	run := oneRunbookRun(t, dsn, "default", runbookIDOf(t, org, name))

	code, stdout, stderr := runCLI(t, "runbook", "approve", run.ID, "--user", "alice", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook approve: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "approved by alice") {
		t.Errorf("runbook approve printed:\n%s", stdout)
	}

	approved, err := org.RunbookRunByID(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RunbookRunByID: %v", err)
	}
	if approved.ApprovedBy != "alice" {
		t.Errorf("approved_by = %q, want %q", approved.ApprovedBy, "alice")
	}
	if approved.Status != model.RunPendingApproval {
		t.Errorf("status = %q, want %q (the hub claims it, not the CLI)", approved.Status, model.RunPendingApproval)
	}

	events, err := org.Events(context.Background(), store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	found := false
	for _, ev := range events {
		if ev.Actor == "alice" && strings.Contains(ev.Message, "alice") {
			found = true
		}
	}
	if !found {
		t.Errorf("events = %+v, want one naming alice as actor", events)
	}

	// The decision also has to resolve the alert the pending run opened, or
	// a channel goes on being told that somebody has to look at it.
	decided, err := org.Events(context.Background(), store.EventFilter{Kind: model.EventRunbookDecided})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(decided) != 1 || decided[0].Actor != "alice" {
		t.Errorf("runbook_decided events = %+v, want one naming alice", decided)
	}
}

// TestRunbookReject covers `runbook reject --user alice` on a fresh pending
// run: the row ends up rejected.
func TestRunbookReject(t *testing.T) {
	dsn := storetest.DSN(t)
	name := addRunbook(t, dsn, twoStepPlan)
	if code, _, stderr := runCLI(t, "runbook", "run", name, "--database-url", dsn); code != exitOK {
		t.Fatalf("runbook run: exit %d, stderr: %s", code, stderr)
	}
	_, org := openOrgStore(t, dsn, "default")
	run := oneRunbookRun(t, dsn, "default", runbookIDOf(t, org, name))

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

// TestRunbookApproveAlreadyApproved covers approving a run twice: the second
// approve is a clear failure, since the run is no longer waiting.
func TestRunbookApproveAlreadyApproved(t *testing.T) {
	dsn := storetest.DSN(t)
	name := addRunbook(t, dsn, twoStepPlan)
	if code, _, stderr := runCLI(t, "runbook", "run", name, "--database-url", dsn); code != exitOK {
		t.Fatalf("runbook run: exit %d, stderr: %s", code, stderr)
	}
	_, org := openOrgStore(t, dsn, "default")
	run := oneRunbookRun(t, dsn, "default", runbookIDOf(t, org, name))

	if code, _, stderr := runCLI(t, "runbook", "approve", run.ID, "--user", "alice", "--database-url", dsn); code != exitOK {
		t.Fatalf("first approve: exit %d, stderr: %s", code, stderr)
	}

	code, _, stderr := runCLI(t, "runbook", "approve", run.ID, "--user", "bob", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("second approve: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, run.ID) || !strings.Contains(stderr, "not waiting") {
		t.Errorf("stderr = %q, want it to name the run and say it is not waiting", stderr)
	}

	still, err := org.RunbookRunByID(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RunbookRunByID: %v", err)
	}
	if still.ApprovedBy != "alice" {
		t.Errorf("approved_by = %q, want %q (the second approve must not have overwritten it)", still.ApprovedBy, "alice")
	}
}

// TestRunbookRuns covers `runbook runs`: it lists a run with its runbook's
// name, not its id.
func TestRunbookRuns(t *testing.T) {
	dsn := storetest.DSN(t)
	name := addRunbook(t, dsn, twoStepPlan)
	if code, _, stderr := runCLI(t, "runbook", "run", name, "--database-url", dsn); code != exitOK {
		t.Fatalf("runbook run: exit %d, stderr: %s", code, stderr)
	}
	_, org := openOrgStore(t, dsn, "default")
	run := oneRunbookRun(t, dsn, "default", runbookIDOf(t, org, name))

	code, stdout, stderr := runCLI(t, "runbook", "runs", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook runs: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{run.ID, name, string(model.RunPendingApproval)} {
		if !strings.Contains(stdout, want) {
			t.Errorf("runbook runs did not mention %q:\n%s", want, stdout)
		}
	}

	// filtered by --runbook, by name.
	code, stdout, stderr = runCLI(t, "runbook", "runs", "--runbook", name, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("runbook runs --runbook: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, run.ID) {
		t.Errorf("runbook runs --runbook did not mention %q:\n%s", run.ID, stdout)
	}
}
