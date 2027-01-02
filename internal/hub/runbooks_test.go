package hub

import (
	"context"
	"errors"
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

// addRunbook stores a plan as an AI operator would: through the act token,
// which is the only kind of caller that ever writes one over MCP.
func (f *runbookFixture) addRunbook(t *testing.T, name string, steps ...model.RunbookStep) model.Runbook {
	t.Helper()
	runbook, err := f.org.AddRunbook(context.Background(), model.Runbook{
		Name: name, Description: "what to do when the site is down", Steps: steps,
	})
	if err != nil {
		t.Fatalf("CreateRunbook(%q): %v", name, err)
	}
	f.events.take()
	return runbook
}

func TestRunbooksAreOneOrganizations(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
	run, err := f.org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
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

func TestRejectRunEndsItAndNothingRuns(t *testing.T) {
	f := newRunbookFixture(t)
	ctx := context.Background()
	runbook := f.addRunbook(t, "restart-web", f.restartStep("nginx.service"))
	run, err := f.org.AddRunbookRun(ctx, runbook.ID, "claude", "")
	if err != nil {
		t.Fatalf("AddRunbookRun: %v", err)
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
