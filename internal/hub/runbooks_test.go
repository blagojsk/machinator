package hub

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// runbookAgent answers every command a run sends and keeps what it was sent,
// so a test can assert both the order the steps reached the host in and that
// a step after a failure never did.
type runbookAgent struct {
	mu     sync.Mutex
	sent   []model.Command
	failOn string // the target that comes back failed; everything else succeeds
}

func (a *runbookAgent) reply(cmd model.Command) model.CommandResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sent = append(a.sent, cmd)
	if a.failOn != "" && cmd.Target == a.failOn {
		return model.CommandResult{ID: cmd.ID, Error: "unit not found", Output: "systemctl said no"}
	}
	return model.CommandResult{ID: cmd.ID, OK: true, Output: "done"}
}

// targets is what the host was asked to act on, in the order it was asked.
func (a *runbookAgent) targets() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.sent))
	for _, cmd := range a.sent {
		out = append(out, cmd.Target)
	}
	return out
}

// runbookFixture is the fixture in hub_test.go with one online host and a
// fake agent already answering for it: every step below acts on that host.
type runbookFixture struct {
	*fixture
	host  model.Host
	agent *runbookAgent
}

func newRunbookFixture(t *testing.T) *runbookFixture {
	t.Helper()
	f := newFixture(t, func(c *Config) { c.CommandTimeout = 2 * time.Second })
	host := f.online(t, "web-1")
	agent := &runbookAgent{}
	fakeAgent(t, f, host.ID, agent.reply)
	return &runbookFixture{fixture: f, host: host, agent: agent}
}

// person is a signed-in viewer as the rest of the service takes one: the
// dashboard's half of a principal, which is the only half that may approve.
func (f *runbookFixture) person(email string, role model.Role) model.Principal {
	return model.Principal{OrgID: f.orgID, User: &model.User{Email: email}, Role: role, Reach: model.ReachAll()}
}

// restartStep and cleanupStep are the two steps every test below is built
// from: both act on the fixture's own host, and both need approval unless a
// test says otherwise.
func (f *runbookFixture) restartStep(unit string) model.RunbookStep {
	return model.RunbookStep{
		Kind: model.StepRestartUnit, Host: f.host.Name, Unit: unit, NeedsApproval: true,
	}
}

func (f *runbookFixture) cleanupStep() model.RunbookStep {
	return model.RunbookStep{
		Kind: model.StepRunCleanup, Host: f.host.Name,
		Kinds: []model.PruneKind{model.PruneImages}, NeedsApproval: true,
	}
}

// addRunbook stores a plan as an AI operator would: through the act token,
// which is the only kind of caller that ever writes one over MCP.
func (f *runbookFixture) addRunbook(t *testing.T, name string, steps ...model.RunbookStep) model.Runbook {
	t.Helper()
	runbook, err := f.CreateRunbook(context.Background(), f.principal("claude"), model.Runbook{
		Name: name, Description: "what to do when the site is down", Steps: steps,
	})
	if err != nil {
		t.Fatalf("CreateRunbook(%q): %v", name, err)
	}
	f.events.take()
	return runbook
}

// settledRun polls until the run reaches want, since a run is carried out on
// a goroutine of its own and no call waits for it.
func (f *runbookFixture) settledRun(t *testing.T, id string, want model.RunStatus) model.RunbookRun {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last model.RunbookRun
	for time.Now().Before(deadline) {
		run, err := f.RunbookRun(context.Background(), f.principal(""), id)
		if err != nil {
			t.Fatalf("RunbookRun: %v", err)
		}
		last = run
		if run.Status == want {
			return run
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for run %s to be %q; it is %q with %d result(s)",
		id, want, last.Status, len(last.Results))
	return model.RunbookRun{}
}

// waitForEventKind waits for one event of kind and returns everything taken
// while waiting. A run's row reaches its final status just before the event
// that announces it is emitted -- the store write is the truth and the event
// follows it -- so a test that polled the row is not yet owed the event.
func (f *runbookFixture) waitForEventKind(t *testing.T, kind string) []model.Event {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var seen []model.Event
	for time.Now().Before(deadline) {
		seen = append(seen, f.events.take()...)
		for _, e := range seen {
			if e.Kind == kind {
				return seen
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for a %s event; saw %+v", kind, seen)
	return nil
}

func TestStartRunbookWaitsForAPersonAndSaysSo(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))

	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.Name)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	if run.Status != model.RunPendingApproval {
		t.Errorf("status = %q, want %q", run.Status, model.RunPendingApproval)
	}
	if run.ApprovedBy != "" {
		t.Errorf("approved_by = %q, want nobody", run.ApprovedBy)
	}
	if run.RequestedBy != "claude" {
		t.Errorf("requested_by = %q, want the caller", run.RequestedBy)
	}

	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventRunbookPending {
		t.Fatalf("emitted %+v, want one runbook_pending", events)
	}
	if events[0].Severity != model.Warning {
		t.Errorf("severity = %q, want warning: somebody has to act on it", events[0].Severity)
	}
	if events[0].Subject != runbook.Name {
		t.Errorf("subject = %q, want the runbook's name", events[0].Subject)
	}
	// The message is what a route carries to a person, so it has to name who
	// asked and what would happen.
	for _, want := range []string{"claude", "restart_unit nginx.service on " + f.host.Name} {
		if !strings.Contains(events[0].Message, want) {
			t.Errorf("message = %q, want %q in it", events[0].Message, want)
		}
	}

	// Nothing reached the host: that is the whole of what the gate does.
	if got := f.agent.targets(); len(got) != 0 {
		t.Errorf("the host was sent %v, want nothing before a person approved", got)
	}
	if n, err := f.PendingRunbookRunCount(ctx, f.principal("")); err != nil || n != 1 {
		t.Errorf("PendingRunbookRunCount = %d, %v, want 1, nil", n, err)
	}
	// The dashboard reads the waiting runs on their own, not out of the
	// newest few: this is that read.
	waiting, err := f.PendingRunbookRuns(ctx, f.principal(""))
	if err != nil || len(waiting) != 1 || waiting[0].ID != run.ID {
		t.Errorf("PendingRunbookRuns = %+v, %v, want the one waiting run", waiting, err)
	}
}

func TestStartRunbookWithNoStepNeedingApprovalRunsAtOnce(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	step := f.restartStep("nginx.service")
	step.NeedsApproval = false
	runbook := f.addRunbook(t, "restart-web", step)

	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	if run.ApprovedBy != "claude" {
		t.Errorf("approved_by = %q, want the caller: nothing here waits on anyone", run.ApprovedBy)
	}
	done := f.settledRun(t, run.ID, model.RunSucceeded)
	if len(done.Results) != 1 || !done.Results[0].OK {
		t.Fatalf("results = %+v, want one that succeeded", done.Results)
	}
	if got := f.agent.targets(); len(got) != 1 || got[0] != "nginx.service" {
		t.Errorf("the host was sent %v, want the one restart", got)
	}
}

func TestApproveRunIsAPersonsAct(t *testing.T) {
	ctx := context.Background()
	t.Run("a token is refused whatever it carries", func(t *testing.T) {
		f := newRunbookFixture(t)
		runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
		run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
		if err != nil {
			t.Fatalf("StartRunbook: %v", err)
		}
		act := f.principal("claude")
		act.Token.Scopes = []model.Scope{model.ScopeRead, model.ScopeAct}

		_, err = f.ApproveRun(ctx, act, run.ID)
		if !errors.Is(err, ErrApprovalIsAPersons) {
			t.Fatalf("ApproveRun = %v, want ErrApprovalIsAPersons", err)
		}
		// The API answers 403 off ErrForbidden alone, so the refusal has to
		// keep wrapping it.
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("ApproveRun = %v, want it to wrap ErrForbidden", err)
		}
		if _, err := f.RejectRun(ctx, act, run.ID); !errors.Is(err, ErrApprovalIsAPersons) {
			t.Errorf("RejectRun = %v, want ErrApprovalIsAPersons", err)
		}
		still, err := f.RunbookRun(ctx, act, run.ID)
		if err != nil || still.Status != model.RunPendingApproval || still.ApprovedBy != "" {
			t.Errorf("run = %+v (%v), want it still waiting", still, err)
		}
	})

	t.Run("a viewer is refused for their role", func(t *testing.T) {
		f := newRunbookFixture(t)
		runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
		run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
		if err != nil {
			t.Fatalf("StartRunbook: %v", err)
		}
		_, err = f.ApproveRun(ctx, f.person("reader@example.test", model.RoleViewer), run.ID)
		if !errors.Is(err, ErrApprovalNeedsOperator) {
			t.Fatalf("ApproveRun = %v, want ErrApprovalNeedsOperator", err)
		}
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("ApproveRun = %v, want it to wrap ErrForbidden", err)
		}
	})

	t.Run("an operator may, and the run then happens", func(t *testing.T) {
		f := newRunbookFixture(t)
		runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
		run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
		if err != nil {
			t.Fatalf("StartRunbook: %v", err)
		}
		f.events.take()

		approved, err := f.ApproveRun(ctx, f.person("alice@example.test", model.RoleOperator), run.ID)
		if err != nil {
			t.Fatalf("ApproveRun: %v", err)
		}
		if approved.ApprovedBy != "alice@example.test" {
			t.Errorf("approved_by = %q, want the person who allowed it", approved.ApprovedBy)
		}
		done := f.settledRun(t, run.ID, model.RunSucceeded)
		if done.CurrentStep != 1 {
			t.Errorf("current_step = %d, want 1", done.CurrentStep)
		}

		// The decision resolves the alert the pending run opened; the action
		// records who made it; the outcome says how it went.
		events := f.waitForEventKind(t, model.EventRunbookSucceeded)
		for _, want := range []string{model.EventAction, model.EventRunbookDecided} {
			found := false
			for _, e := range events {
				if e.Kind == want {
					found = true
				}
			}
			if !found {
				t.Errorf("emitted %+v, want a %s among them", events, want)
			}
		}
	})
}

func TestRunbookStepsRunInOrderAndStopAtTheFirstFailure(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	f.agent.failOn = "api.service"
	runbook := f.addRunbook(t, "restart-both",
		f.restartStep("nginx.service"), f.restartStep("api.service"), f.cleanupStep())

	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	if _, err := f.ApproveRun(ctx, f.person("alice@example.test", model.RoleOperator), run.ID); err != nil {
		t.Fatalf("ApproveRun: %v", err)
	}
	f.events.take()

	done := f.settledRun(t, run.ID, model.RunFailed)
	if len(done.Results) != 2 {
		t.Fatalf("results = %+v, want the two steps that ran", done.Results)
	}
	if done.CurrentStep != 2 {
		t.Errorf("current_step = %d, want 2", done.CurrentStep)
	}
	if !done.Results[0].OK || done.Results[0].Step.Unit != "nginx.service" {
		t.Errorf("first result = %+v, want the first step, succeeded", done.Results[0])
	}
	if done.Results[1].OK || done.Results[1].Step.Unit != "api.service" {
		t.Errorf("second result = %+v, want the second step, failed", done.Results[1])
	}
	if !strings.Contains(done.Results[1].Output, "unit not found") {
		t.Errorf("second result's output = %q, want what the host said", done.Results[1].Output)
	}
	// The cleanup after it never ran: a run stops where it broke.
	if got := f.agent.targets(); len(got) != 2 || got[0] != "nginx.service" || got[1] != "api.service" {
		t.Errorf("the host was sent %v, want the first two steps in order and nothing after", got)
	}

	var failed *model.Event
	for _, e := range f.waitForEventKind(t, model.EventRunbookFailed) {
		if e.Kind == model.EventRunbookFailed {
			event := e
			failed = &event
		}
	}
	if failed == nil {
		t.Fatal("no runbook_failed event")
	}
	if failed.Severity != model.Warning || failed.Subject != runbook.Name {
		t.Errorf("event = %+v, want a warning on the runbook's name", *failed)
	}
	if !strings.Contains(failed.Message, "restart_unit api.service") {
		t.Errorf("message = %q, want the step it stopped at", failed.Message)
	}
}

func TestRejectRunEndsItAndNothingRuns(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	f.events.take()

	rejected, err := f.RejectRun(ctx, f.person("alice@example.test", model.RoleOperator), run.ID)
	if err != nil {
		t.Fatalf("RejectRun: %v", err)
	}
	if rejected.Status != model.RunRejected {
		t.Fatalf("status = %q, want %q", rejected.Status, model.RunRejected)
	}
	if rejected.FinishedAt.IsZero() {
		t.Error("finished_at is zero on a rejected run")
	}
	// The dispatcher must not pick a rejected run up afterwards.
	f.dispatchRunbookRuns(ctx)
	time.Sleep(100 * time.Millisecond)
	if got := f.agent.targets(); len(got) != 0 {
		t.Errorf("the host was sent %v, want nothing", got)
	}
	// Two events, each answering a different question: who decided, and that
	// nobody has to be told about this run any more.
	kinds := f.events.takeKinds()
	if len(kinds) != 2 || kinds[0] != model.EventAction || kinds[1] != model.EventRunbookDecided {
		t.Fatalf("emitted %v, want an action and a runbook_decided", kinds)
	}
}

func TestDispatchRunbookRunsPicksUpAnApprovalFromTheCommandLine(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	// What `mach runbook approve` does: the row, and nothing else. The hub
	// that owns the command channel is a different process.
	if _, err := f.org.ApproveRunbookRun(ctx, run.ID, "blagoj"); err != nil {
		t.Fatalf("ApproveRunbookRun: %v", err)
	}

	f.dispatchRunbookRuns(ctx)
	done := f.settledRun(t, run.ID, model.RunSucceeded)
	if done.ApprovedBy != "blagoj" {
		t.Errorf("approved_by = %q, want the person the command line named", done.ApprovedBy)
	}
	if got := f.agent.targets(); len(got) != 1 {
		t.Errorf("the host was sent %v, want the one restart", got)
	}
}

func TestFailRunningRunbookRunsAfterARestart(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}
	// A run claimed by a hub that then stopped: nothing is left to finish it.
	if _, err := f.org.ApproveRunbookRun(ctx, run.ID, "alice@example.test"); err != nil {
		t.Fatalf("ApproveRunbookRun: %v", err)
	}
	if _, err := f.org.ClaimRunbookRun(ctx, run.ID); err != nil {
		t.Fatalf("ClaimRunbookRun: %v", err)
	}
	f.events.take()

	f.failRunningRunbookRuns(ctx)

	after, err := f.RunbookRun(ctx, f.principal(""), run.ID)
	if err != nil {
		t.Fatalf("RunbookRun: %v", err)
	}
	if after.Status != model.RunFailed {
		t.Fatalf("status = %q, want %q", after.Status, model.RunFailed)
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventRunbookFailed {
		t.Fatalf("emitted %+v, want one runbook_failed", events)
	}
	if !strings.Contains(events[0].Message, "the hub stopped") {
		t.Errorf("message = %q, want it to say why", events[0].Message)
	}
}

func TestRunbooksAreOneOrganizations(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
	run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
	if err != nil {
		t.Fatalf("StartRunbook: %v", err)
	}

	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	stranger := model.Principal{OrgID: other.ID, Token: &model.Token{Name: "stranger"}, Reach: model.ReachAll()}

	// Not found, never forbidden: another organization's rows do not exist
	// as far as this one is concerned.
	if _, err := f.ResolveRunbook(ctx, stranger, runbook.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ResolveRunbook = %v, want ErrNotFound", err)
	}
	if _, err := f.RunbookRun(ctx, stranger, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RunbookRun = %v, want ErrNotFound", err)
	}
	if _, err := f.StartRunbook(ctx, stranger, runbook.Name); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("StartRunbook = %v, want ErrNotFound", err)
	}
	strangerOperator := model.Principal{
		OrgID: other.ID, User: &model.User{Email: "bob@other.test"}, Role: model.RoleOperator,
		Reach: model.ReachAll(),
	}
	if _, err := f.ApproveRun(ctx, strangerOperator, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ApproveRun = %v, want ErrNotFound", err)
	}
	runs, err := f.RunbookRuns(ctx, stranger, "", 0)
	if err != nil || len(runs) != 0 {
		t.Errorf("RunbookRuns = %v, %v, want none", runs, err)
	}
}

func TestRunbookLifecycleStepsRunInOrderAndStopAtTheFirstFailure(t *testing.T) {
	step := func(kind model.RunbookStepKind, f *runbookFixture, unit string) model.RunbookStep {
		return model.RunbookStep{Kind: kind, Host: f.host.Name, Unit: unit, NeedsApproval: true}
	}
	tests := []struct {
		name     string
		failOn   string
		wantRun  []string
		wantKind []model.CommandKind
		want     model.RunStatus
	}{
		{"both run", "", []string{"api.service", "api.service"},
			[]model.CommandKind{model.StopUnit, model.DisableUnit}, model.RunSucceeded},
		{"a failed stop ends the run before the disable", "api.service", []string{"api.service"},
			[]model.CommandKind{model.StopUnit}, model.RunFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunbookFixture(t)
			ctx := context.Background()
			f.agent.failOn = tt.failOn
			runbook := f.addRunbook(t, "take-down",
				step(model.StepStopUnit, f, "api.service"), step(model.StepDisableUnit, f, "api.service"))
			run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
			if err != nil {
				t.Fatalf("StartRunbook: %v", err)
			}
			if _, err := f.ApproveRun(ctx, f.person("alice@example.test", model.RoleOperator), run.ID); err != nil {
				t.Fatalf("ApproveRun: %v", err)
			}
			done := f.settledRun(t, run.ID, tt.want)
			if len(done.Results) != len(tt.wantKind) {
				t.Fatalf("results = %+v, want %d", done.Results, len(tt.wantKind))
			}
			f.agent.mu.Lock()
			defer f.agent.mu.Unlock()
			if len(f.agent.sent) != len(tt.wantKind) {
				t.Fatalf("the host was sent %+v, want %d commands", f.agent.sent, len(tt.wantKind))
			}
			for i, cmd := range f.agent.sent {
				if cmd.Kind != tt.wantKind[i] || cmd.Target != tt.wantRun[i] {
					t.Errorf("command %d = %s %s, want %s %s", i, cmd.Kind, cmd.Target, tt.wantKind[i], tt.wantRun[i])
				}
			}
		})
	}
}
