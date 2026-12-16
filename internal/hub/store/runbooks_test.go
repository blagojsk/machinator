package store_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// twoStepPlan is the runbook every test below stores: one step that needs a
// person and one that does not, so both halves of the column survive the
// round trip.
func twoStepPlan() model.Runbook {
	return model.Runbook{
		Name:        "restart-web",
		Description: "when the site is down",
		Steps: []model.RunbookStep{
			{Kind: model.StepRestartUnit, Host: "web-1", Unit: "nginx.service", NeedsApproval: true},
			{Kind: model.StepRunCleanup, Host: "web-1", Kinds: []model.PruneKind{model.PruneImages}},
		},
		CreatedBy: "claude",
	}
}

func TestRunbookRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)

	added, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	if len(added.ID) != 8 {
		t.Errorf("id = %q, want eight hex characters", added.ID)
	}
	if !reflect.DeepEqual(added.Steps, twoStepPlan().Steps) {
		t.Errorf("steps = %+v, want what was stored", added.Steps)
	}

	t.Run("by id", func(t *testing.T) {
		got, err := org.RunbookByID(ctx, added.ID)
		if err != nil {
			t.Fatalf("RunbookByID: %v", err)
		}
		if !reflect.DeepEqual(got, added) {
			t.Errorf("RunbookByID = %+v, want %+v", got, added)
		}
	})
	t.Run("by name", func(t *testing.T) {
		got, err := org.RunbookByName(ctx, added.Name)
		if err != nil {
			t.Fatalf("RunbookByName: %v", err)
		}
		if got.ID != added.ID {
			t.Errorf("RunbookByName id = %q, want %q", got.ID, added.ID)
		}
	})
	t.Run("in the listing", func(t *testing.T) {
		list, err := org.ListRunbooks(ctx)
		if err != nil {
			t.Fatalf("ListRunbooks: %v", err)
		}
		if len(list) != 1 || list[0].ID != added.ID {
			t.Errorf("ListRunbooks = %+v, want the one runbook", list)
		}
	})
	t.Run("updated whole", func(t *testing.T) {
		next := added
		next.Description = "and when it is slow"
		next.Steps = []model.RunbookStep{
			{Kind: model.StepRestartContainer, Host: "web-1", Container: "api", NeedsApproval: true},
		}
		updated, err := org.UpdateRunbook(ctx, next)
		if err != nil {
			t.Fatalf("UpdateRunbook: %v", err)
		}
		if len(updated.Steps) != 1 || updated.Steps[0].Container != "api" {
			t.Errorf("steps = %+v, want the one they were replaced with", updated.Steps)
		}
		if updated.CreatedAt != added.CreatedAt {
			t.Errorf("created_at moved to %v, want %v", updated.CreatedAt, added.CreatedAt)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		if err := org.DeleteRunbook(ctx, added.ID); err != nil {
			t.Fatalf("DeleteRunbook: %v", err)
		}
		if _, err := org.RunbookByID(ctx, added.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RunbookByID after delete = %v, want ErrNotFound", err)
		}
	})
}

func TestAddRunbookRefusesAPlanThatCannotRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)

	bad := twoStepPlan()
	bad.Steps = []model.RunbookStep{{Kind: "run_command", Host: "web-1"}}
	if _, err := org.AddRunbook(ctx, bad); !errors.Is(err, model.ErrInvalidRunbook) {
		t.Fatalf("AddRunbook = %v, want ErrInvalidRunbook: the vocabulary is closed at the store too", err)
	}
}

func TestRunbookNameIsUniquePerOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, org := storetest.OrgFixture(t)

	if _, err := org.AddRunbook(ctx, twoStepPlan()); err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	if _, err := org.AddRunbook(ctx, twoStepPlan()); err == nil {
		t.Error("AddRunbook with a name already taken succeeded, want a refusal")
	}
	// The same name in another organization is another runbook.
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := st.Org(other.ID).AddRunbook(ctx, twoStepPlan()); err != nil {
		t.Errorf("AddRunbook in another organization: %v", err)
	}
}

func TestRunbookRunLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}

	run, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	if run.Status != model.RunPendingApproval || run.ApprovedBy != "" {
		t.Fatalf("run = %+v, want one waiting for a person", run)
	}
	if run.Results == nil {
		t.Error("results is nil, want an empty list")
	}
	if n, err := org.CountPendingRunbookRuns(ctx); err != nil || n != 1 {
		t.Errorf("CountPendingRunbookRuns = %d, %v, want 1, nil", n, err)
	}

	// A run cannot be claimed before somebody approves it: that is the gate,
	// held by the row and not only by the service above it.
	if _, err := org.ClaimRunbookRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ClaimRunbookRun before approval = %v, want ErrNotFound", err)
	}

	approved, err := org.ApproveRunbookRun(ctx, run.ID, "alice@example.test")
	if err != nil {
		t.Fatalf("ApproveRunbookRun: %v", err)
	}
	if approved.ApprovedBy != "alice@example.test" || approved.Status != model.RunPendingApproval {
		t.Errorf("run = %+v, want it approved and still waiting to be claimed", approved)
	}
	if _, err := org.ApproveRunbookRun(ctx, run.ID, "bob@example.test"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a second approval = %v, want ErrNotFound: one approval, one run", err)
	}
	if n, err := org.CountPendingRunbookRuns(ctx); err != nil || n != 0 {
		t.Errorf("CountPendingRunbookRuns after approval = %d, %v, want 0, nil", n, err)
	}

	claimed, err := org.ClaimRunbookRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("ClaimRunbookRun: %v", err)
	}
	if claimed.Status != model.RunRunning || claimed.StartedAt.IsZero() {
		t.Errorf("run = %+v, want it running and stamped", claimed)
	}
	if _, err := org.ClaimRunbookRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a second claim = %v, want ErrNotFound: one hub carries out one run", err)
	}

	result := model.RunbookStepResult{Step: runbook.Steps[0], OK: true, Output: "done"}
	after, err := org.AppendRunbookRunResult(ctx, run.ID, result)
	if err != nil {
		t.Fatalf("AppendRunbookRunResult: %v", err)
	}
	if len(after.Results) != 1 || after.CurrentStep != 1 {
		t.Fatalf("run = %+v, want one result and step 1", after)
	}
	if after.Results[0].Step.Unit != "nginx.service" || after.Results[0].Output != "done" {
		t.Errorf("result = %+v, want the step and what it printed", after.Results[0])
	}

	finished, err := org.FinishRunbookRun(ctx, run.ID, model.RunSucceeded)
	if err != nil {
		t.Fatalf("FinishRunbookRun: %v", err)
	}
	if finished.Status != model.RunSucceeded || finished.FinishedAt.IsZero() {
		t.Errorf("run = %+v, want it succeeded and stamped", finished)
	}
	if _, err := org.FinishRunbookRun(ctx, run.ID, model.RunFailed); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("finishing twice = %v, want ErrNotFound: an outcome is written once", err)
	}
}

func TestRejectRunbookRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	run, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}

	rejected, err := org.RejectRunbookRun(ctx, run.ID, "alice@example.test")
	if err != nil {
		t.Fatalf("RejectRunbookRun: %v", err)
	}
	if rejected.Status != model.RunRejected || rejected.FinishedAt.IsZero() {
		t.Fatalf("run = %+v, want it rejected and stamped", rejected)
	}
	if _, err := org.ClaimRunbookRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ClaimRunbookRun on a rejected run = %v, want ErrNotFound", err)
	}
}

func TestRunbookRunSweepsCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	waiting, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	allowed, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "alice@example.test")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}

	approved, err := st.Across().ApprovedRunbookRunsAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("ApprovedRunbookRunsAcrossOrganizations: %v", err)
	}
	// A run nobody has allowed is not work: the dispatcher must not see it.
	if len(approved) != 1 || approved[0].ID != allowed.ID {
		t.Fatalf("approved = %+v, want only the one somebody allowed", approved)
	}

	if _, err := org.ClaimRunbookRun(ctx, allowed.ID); err != nil {
		t.Fatalf("ClaimRunbookRun: %v", err)
	}
	running, err := st.Across().RunningRunbookRunsAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("RunningRunbookRunsAcrossOrganizations: %v", err)
	}
	if len(running) != 1 || running[0].ID != allowed.ID {
		t.Errorf("running = %+v, want the claimed run", running)
	}
	if _, err := org.RunbookRunByID(ctx, waiting.ID); err != nil {
		t.Errorf("RunbookRunByID: %v", err)
	}
}

func TestRunbookRunsAreScopedByOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	run, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	stranger := st.Org(other.ID)

	if _, err := stranger.RunbookByID(ctx, runbook.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunbookByID = %v, want ErrNotFound", err)
	}
	if _, err := stranger.RunbookRunByID(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunbookRunByID = %v, want ErrNotFound", err)
	}
	if _, err := stranger.ApproveRunbookRun(ctx, run.ID, "bob@other.test"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ApproveRunbookRun = %v, want ErrNotFound", err)
	}
	list, err := stranger.ListRunbookRuns(ctx, "", 0)
	if err != nil || len(list) != 0 {
		t.Errorf("ListRunbookRuns = %+v, %v, want none", list, err)
	}
}

// A plan is frozen while a run of it is outstanding: what a person approved
// is what runs, and a run names its plan rather than carrying a copy of it.
func TestARunbookCannotChangeWhileARunIsOutstanding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	run, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}

	changed := runbook
	changed.Steps = []model.RunbookStep{
		{Kind: model.StepRestartUnit, Host: "web-9", Unit: "other.service", NeedsApproval: true},
	}
	t.Run("waiting for a person", func(t *testing.T) {
		if _, err := org.UpdateRunbook(ctx, changed); !errors.Is(err, store.ErrRunbookInFlight) {
			t.Errorf("UpdateRunbook = %v, want ErrRunbookInFlight", err)
		}
		if err := org.DeleteRunbook(ctx, runbook.ID); !errors.Is(err, store.ErrRunbookInFlight) {
			t.Errorf("DeleteRunbook = %v, want ErrRunbookInFlight", err)
		}
	})

	t.Run("being carried out", func(t *testing.T) {
		if _, err := org.ApproveRunbookRun(ctx, run.ID, "alice@example.test"); err != nil {
			t.Fatalf("ApproveRunbookRun: %v", err)
		}
		if _, err := org.ClaimRunbookRun(ctx, run.ID); err != nil {
			t.Fatalf("ClaimRunbookRun: %v", err)
		}
		if _, err := org.UpdateRunbook(ctx, changed); !errors.Is(err, store.ErrRunbookInFlight) {
			t.Errorf("UpdateRunbook = %v, want ErrRunbookInFlight", err)
		}
	})

	t.Run("once the run has ended", func(t *testing.T) {
		if _, err := org.FinishRunbookRun(ctx, run.ID, model.RunSucceeded); err != nil {
			t.Fatalf("FinishRunbookRun: %v", err)
		}
		updated, err := org.UpdateRunbook(ctx, changed)
		if err != nil {
			t.Fatalf("UpdateRunbook: %v", err)
		}
		if len(updated.Steps) != 1 || updated.Steps[0].Unit != "other.service" {
			t.Errorf("steps = %+v, want the ones it was changed to", updated.Steps)
		}
		if err := org.DeleteRunbook(ctx, runbook.ID); err != nil {
			t.Errorf("DeleteRunbook: %v", err)
		}
	})
}

// ListPendingRunbookRuns is the dashboard's own read: only the runs still
// waiting for somebody, whatever else has happened since.
func TestListPendingRunbookRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	waiting, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	decided, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	if _, err := org.ApproveRunbookRun(ctx, decided.ID, "alice@example.test"); err != nil {
		t.Fatalf("ApproveRunbookRun: %v", err)
	}

	pending, err := org.ListPendingRunbookRuns(ctx)
	if err != nil {
		t.Fatalf("ListPendingRunbookRuns: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != waiting.ID {
		t.Errorf("pending = %+v, want only the run nobody has decided", pending)
	}
}

// Deleting a plan takes its decided runs with it: a run is a run of
// something, and a row pointing at a runbook that is gone says nothing
// anyone can read. A run still waiting is what freezes the plan instead --
// see TestARunbookCannotChangeWhileARunIsOutstanding.
func TestDeletingARunbookTakesItsRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	runbook, err := org.AddRunbook(ctx, twoStepPlan())
	if err != nil {
		t.Fatalf("AddRunbook: %v", err)
	}
	run, err := org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
	}
	if _, err := org.RejectRunbookRun(ctx, run.ID, "alice@example.test"); err != nil {
		t.Fatalf("RejectRunbookRun: %v", err)
	}
	if err := org.DeleteRunbook(ctx, runbook.ID); err != nil {
		t.Fatalf("DeleteRunbook: %v", err)
	}
	if _, err := org.RunbookRunByID(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunbookRunByID = %v, want ErrNotFound", err)
	}
}
