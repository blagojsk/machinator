package hub

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeAgent stands in for the agent: it polls in a loop, answers every command
// it is handed, and stops when the test cancels it.
//
// The loop is the part that matters. A poll comes back empty whenever it woke
// alongside another or its wait ran out before the caller queued anything, and
// the real poller goes straight back into the next request; one that stopped
// there would leave every later command sitting in the queue until the caller
// gave up on it, which reads as a hub that lost the command rather than as a
// test that stopped listening.
func fakeAgent(t *testing.T, f *fixture, hostID string, reply func(model.Command) model.CommandResult) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			cmds, err := f.WaitCommands(ctx, hostID, 2*time.Second)
			if err != nil {
				// Cancellation is how the test stops this loop, not a failure.
				if ctx.Err() == nil {
					t.Errorf("WaitCommands: %v", err)
				}
				return
			}
			for _, cmd := range cmds {
				if err := f.CompleteCommand(ctx, hostID, reply(cmd)); err != nil {
					t.Errorf("CompleteCommand: %v", err)
				}
			}
		}
	}()
}

// takeOnce parks one poll for the host, as an agent's does, and delivers what it was handed; it never answers.
func takeOnce(t *testing.T, f *fixture, hostID string) <-chan []model.Command {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	out := make(chan []model.Command, 1)
	go func() {
		for ctx.Err() == nil {
			cmds, err := f.WaitCommands(ctx, hostID, 2*time.Second)
			if err != nil || len(cmds) > 0 {
				out <- cmds
				return
			}
		}
	}()
	return out
}

// queueOne puts a command on a host's queue without waiting for its result,
// which is what lets a test assert on the queue rather than on a round trip.
func queueOne(t *testing.T, f *fixture, hostID, target string) model.Command {
	t.Helper()
	cmd, err := f.newCommand(model.RestartUnit, target, 0, "", "")
	if err != nil {
		t.Fatalf("newCommand: %v", err)
	}
	f.enqueue(hostID, cmd)
	return cmd
}

func TestWaitCommands(t *testing.T) {
	ctx := context.Background()

	t.Run("a queued command comes back at once", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")
		cmd := queueOne(t, f, host.ID, "nginx.service")

		got, err := f.WaitCommands(ctx, host.ID, 0)
		if err != nil {
			t.Fatalf("WaitCommands: %v", err)
		}
		if len(got) != 1 || got[0].ID != cmd.ID || got[0].Target != "nginx.service" {
			t.Fatalf("got %+v, want the queued command", got)
		}
		// Drained: the same command is never handed out twice.
		again, err := f.WaitCommands(ctx, host.ID, 0)
		if err != nil {
			t.Fatalf("WaitCommands: %v", err)
		}
		if len(again) != 0 {
			t.Errorf("got %+v on the second poll, want nothing", again)
		}
	})

	t.Run("a poll parks on the channel the next command closes", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")

		// drainOrWake is everything WaitCommands does before it parks. Taking
		// the empty queue and the channel together is the whole guarantee: a
		// command queued after this call has to reach a poller parked on the
		// channel this call handed out, because there was no moment between
		// the two for enqueue to have closed and replaced a different one.
		cmds, wake := f.drainOrWake(host.ID)
		if len(cmds) != 0 {
			t.Fatalf("got %+v on a fresh queue, want nothing", cmds)
		}
		select {
		case <-wake:
			t.Fatal("the channel to park on was already closed")
		default:
		}

		cmd := queueOne(t, f, host.ID, "nginx.service")
		select {
		case <-wake:
		default:
			t.Fatal("queueing a command left the parked poller's channel open")
		}
		got, _ := f.drainOrWake(host.ID)
		if len(got) != 1 || got[0].ID != cmd.ID {
			t.Fatalf("got %+v, want the command the close announced", got)
		}
	})

	t.Run("a poll parks until a command is queued", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")
		queued := make(chan struct{})
		t.Cleanup(func() { <-queued })
		go func() {
			defer close(queued)
			time.Sleep(20 * time.Millisecond)
			queueOne(t, f, host.ID, "nginx.service")
		}()

		start := time.Now()
		got, err := f.WaitCommands(ctx, host.ID, 5*time.Second)
		if err != nil {
			t.Fatalf("WaitCommands: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("got %+v, want one command", got)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("the poll took %v, so it timed out rather than woke", elapsed)
		}
	})

	t.Run("a poll that times out returns an empty list", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")

		got, err := f.WaitCommands(ctx, host.ID, 50*time.Millisecond)
		if err != nil {
			t.Fatalf("WaitCommands: %v", err)
		}
		// Empty and not nil: this is encoded straight into the agent's
		// response, where an empty list is [] and never null.
		if got == nil || len(got) != 0 {
			t.Errorf("got %#v, want an empty non-nil slice", got)
		}
	})

	t.Run("every parked poller wakes", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")

		type poll struct {
			cmds []model.Command
			err  error
		}
		polls := make(chan poll, 2)
		for range 2 {
			go func() {
				cmds, err := f.WaitCommands(ctx, host.ID, 5*time.Second)
				polls <- poll{cmds, err}
			}()
		}
		time.Sleep(50 * time.Millisecond)
		queueOne(t, f, host.ID, "nginx.service")

		delivered := 0
		for range 2 {
			select {
			case p := <-polls:
				if p.err != nil {
					t.Fatalf("WaitCommands: %v", p.err)
				}
				delivered += len(p.cmds)
			// Well inside the five seconds the polls asked for, so returning
			// at all means the close of the wake channel reached both.
			case <-time.After(2 * time.Second):
				t.Fatal("a parked poller did not wake")
			}
		}
		if delivered != 1 {
			t.Errorf("the command was delivered %d times, want once", delivered)
		}
	})
}

func TestRestartUnitRoundTrip(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "restarted", FinishedAt: base}
	})

	res, err := f.RestartUnit(ctx, f.principal("claude"), host, "nginx.service")
	if err != nil {
		t.Fatalf("RestartUnit: %v", err)
	}
	if !res.OK || res.Output != "restarted" {
		t.Errorf("result = %+v, want the agent's answer", res)
	}
	if ran.Kind != model.RestartUnit || ran.Target != "nginx.service" || !ran.IssuedAt.Equal(base) {
		t.Errorf("the agent was handed %+v, want a restart of nginx.service stamped at %v", ran, base)
	}

	events := f.events.take()
	if len(events) != 1 {
		t.Fatalf("emitted %+v, want one action event", events)
	}
	e := events[0]
	if e.Kind != model.EventAction || e.Actor != "claude" || e.Subject != "nginx.service" {
		t.Errorf("event = %+v, want an action on nginx.service by claude", e)
	}
	if want := "restart of nginx.service requested by claude: ok"; e.Message != want {
		t.Errorf("message = %q, want %q", e.Message, want)
	}
}

func TestRestartUnitReportsTheToolsFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: false, Error: "unit not found"}
	})

	// A tool that refused is not an error of the hub's: the plumbing worked,
	// and what systemctl had to say is in the result.
	res, err := f.RestartUnit(ctx, f.principal("claude"), host, "ghost.service")
	if err != nil {
		t.Fatalf("RestartUnit: %v", err)
	}
	if res.OK {
		t.Errorf("result = %+v, want a failure", res)
	}
	events := f.events.take()
	if len(events) != 1 || !strings.Contains(events[0].Message, "failed: unit not found") {
		t.Errorf("emitted %+v, want an action event naming the failure", events)
	}
}

func TestUnitLogsDefaultsItsLines(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "the last hundred lines"}
	})

	res, err := f.UnitLogs(ctx, host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("UnitLogs: %v", err)
	}
	if res.Output != "the last hundred lines" {
		t.Errorf("output = %q, want the agent's answer", res.Output)
	}
	if ran.Kind != model.UnitLogs || ran.Lines != defaultLogLines {
		t.Errorf("the agent was handed %+v, want %d lines", ran, defaultLogLines)
	}
	// Reading logs changes nothing, so it leaves nothing in the event log.
	if events := f.events.take(); len(events) != 0 {
		t.Errorf("emitted %+v, want nothing for a log fetch", events)
	}
}

// TestLogsForwardSinceAndMatch checks that UnitLogs and ContainerLogs pass
// Since and Match through to the command an agent receives, unchanged,
// alongside Lines.
func TestLogsForwardSinceAndMatch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "filtered lines"}
	})

	q := LogQuery{Lines: 20, Since: "30m", Match: "error"}
	res, err := f.ContainerLogs(ctx, f.principal("claude"), host, "web", q)
	if err != nil {
		t.Fatalf("ContainerLogs: %v", err)
	}
	if res.Output != "filtered lines" {
		t.Errorf("output = %q, want the agent's answer", res.Output)
	}
	if ran.Kind != model.ContainerLogs || ran.Lines != 20 || ran.Since != "30m" || ran.Match != "error" {
		t.Errorf("the agent was handed %+v, want lines=20 since=30m match=error", ran)
	}
}

// TestLogsRejectsBadSince checks that a Since ParseSince cannot make sense
// of is rejected before anything is queued, with an error wrapping
// ErrInvalidSince, and that reaches the caller with no round trip to an
// agent at all.
func TestLogsRejectsBadSince(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	_, err := f.UnitLogs(ctx, host, "nginx.service", LogQuery{Since: "not a time"})
	if !errors.Is(err, ErrInvalidSince) {
		t.Fatalf("err = %v, want ErrInvalidSince", err)
	}
	// Nothing was queued: a bad since is refused synchronously, never
	// handed to a host that would have no way to answer it either.
	if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
		t.Errorf("queue = %+v (err %v), want it empty", cmds, err)
	}
}

// TestLogsTruncatesLongMatch checks that a Match longer than maxMatchSize is
// truncated before it reaches an agent, rather than rejected the way a bad
// Since is: unlike Since, there is no such thing as a Match that fails to
// parse.
func TestLogsTruncatesLongMatch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	long := strings.Repeat("x", maxMatchSize+50)
	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true}
	})

	if _, err := f.UnitLogs(ctx, host, "nginx.service", LogQuery{Match: long}); err != nil {
		t.Fatalf("UnitLogs: %v", err)
	}
	if len(ran.Match) != maxMatchSize {
		t.Errorf("agent was handed a match of length %d, want %d", len(ran.Match), maxMatchSize)
	}
	if ran.Match != long[:maxMatchSize] {
		t.Errorf("truncated match is not the prefix of what was asked for")
	}
}

func TestCommandFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("a host that is not reporting is unreachable", func(t *testing.T) {
		f := newFixture(t)
		host := f.addHost(t, "web-1") // added, never reported: offline

		_, err := f.RestartContainer(ctx, f.principal("claude"), host, "api")
		if !errors.Is(err, ErrHostUnreachable) {
			t.Fatalf("err = %v, want ErrHostUnreachable", err)
		}
		// Nothing was queued: a command for a host nobody is polling for would
		// run whenever that host came back, long after it was asked for.
		if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
			t.Errorf("queue = %+v (err %v), want it empty", cmds, err)
		}
	})

	t.Run("an unusable name never reaches a host", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")

		_, err := f.RestartUnit(ctx, f.principal("claude"), host, "nginx.service; rm -rf /")
		if !errors.Is(err, model.ErrInvalidName) {
			t.Fatalf("err = %v, want model.ErrInvalidName", err)
		}
		if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
			t.Errorf("queue = %+v (err %v), want it empty", cmds, err)
		}
		if events := f.events.take(); len(events) != 0 {
			t.Errorf("emitted %+v, want nothing for a command that never ran", events)
		}
	})

	t.Run("an agent that never answers times out", func(t *testing.T) {
		f := newFixture(t, func(c *Config) { c.CommandTimeout = 50 * time.Millisecond })
		host := f.online(t, "web-1")

		_, err := f.RestartUnit(ctx, f.principal("claude"), host, "nginx.service")
		if !errors.Is(err, ErrCommandTimeout) {
			t.Fatalf("err = %v, want ErrCommandTimeout", err)
		}
		events := f.events.take()
		want := "restart of nginx.service requested by claude: withdrawn: no agent took it within 50ms"
		if len(events) != 1 || events[0].Message != want || events[0].Actor != "claude" {
			t.Errorf("emitted %+v, want one action event saying %q", events, want)
		}
		if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
			t.Errorf("queue = %+v (err %v), want the timed-out command withdrawn", cmds, err)
		}
	})

	t.Run("a result that arrives after the timeout is dropped", func(t *testing.T) {
		f := newFixture(t, func(c *Config) { c.CommandTimeout = 50 * time.Millisecond })
		host := f.online(t, "web-1")

		taken := takeOnce(t, f, host.ID)
		if _, err := f.RestartUnit(ctx, f.principal("claude"), host, "nginx.service"); !errors.Is(err, ErrCommandTimeout) {
			t.Fatalf("err = %v, want ErrCommandTimeout", err)
		}
		// The agent answers anyway: every command it takes produces exactly
		// one result, however long the caller waited. Nothing is listening
		// for this one any more, and posting it must still return rather
		// than block the agent for good.
		cmds := <-taken
		if len(cmds) != 1 {
			t.Fatalf("taken = %+v, want the command the caller gave up on", cmds)
		}
		posted := make(chan error, 1)
		go func() {
			posted <- f.CompleteCommand(ctx, host.ID, model.CommandResult{ID: cmds[0].ID, OK: true})
		}()
		select {
		case err := <-posted:
			if err != nil {
				t.Errorf("CompleteCommand: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("CompleteCommand blocked on a result nobody is waiting for")
		}
	})

	t.Run("a result nobody is waiting for is ignored", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")

		results := []struct {
			name   string
			hostID string
			id     string
		}{
			{"an unknown command id", host.ID, "0123456789abcdef"},
			{"a host with no queue at all", "nosuchhost", "0123456789abcdef"},
		}
		for _, tt := range results {
			t.Run(tt.name, func(t *testing.T) {
				err := f.CompleteCommand(ctx, tt.hostID, model.CommandResult{ID: tt.id, OK: true})
				if err != nil {
					t.Errorf("CompleteCommand: %v", err)
				}
			})
		}
	})
}

func TestIngestDrainsTheQueue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	first := queueOne(t, f, host.ID, "nginx.service")
	second := queueOne(t, f, host.ID, "redis.service")

	// The report is the other half of the long-poll: whatever was queued while
	// the agent was away rides back on the response to its next report.
	cmds := f.ingest(t, host, report())
	if len(cmds) != 2 || cmds[0].ID != first.ID || cmds[1].ID != second.ID {
		t.Fatalf("Ingest returned %+v, want both commands in the order they were queued", cmds)
	}
	if got, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(got) != 0 {
		t.Errorf("queue = %+v (err %v), want it drained", got, err)
	}
}

func TestUpdateAgentRoundTrip(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "updated from v0.1.0 to v0.3.1; restarting", FinishedAt: base}
	})

	res, err := f.UpdateAgent(ctx, f.principal("claude"), host, "v0.3.1")
	if err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if !res.OK || res.Output != "updated from v0.1.0 to v0.3.1; restarting" {
		t.Errorf("result = %+v, want the agent's answer", res)
	}
	if ran.Kind != model.SelfUpdate || ran.Target != "v0.3.1" {
		t.Errorf("the agent was handed %+v, want a self_update to v0.3.1", ran)
	}

	events := f.events.take()
	if len(events) != 1 {
		t.Fatalf("emitted %+v, want one action event", events)
	}
	e := events[0]
	if e.Kind != model.EventAction || e.Actor != "claude" || e.Subject != "v0.3.1" {
		t.Errorf("event = %+v, want an action on v0.3.1 by claude", e)
	}
	if want := "update of web-1 to v0.3.1 requested by claude: ok"; e.Message != want {
		t.Errorf("message = %q, want %q", e.Message, want)
	}
}

func TestUpdateAgentReportsTheAgentsFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: false, Error: "checksum mismatch"}
	})

	res, err := f.UpdateAgent(ctx, f.principal("claude"), host, "v0.3.1")
	if err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if res.OK {
		t.Errorf("result = %+v, want a failure", res)
	}
	events := f.events.take()
	if len(events) != 1 || !strings.Contains(events[0].Message, "failed: checksum mismatch") {
		t.Errorf("emitted %+v, want an action event naming the failure", events)
	}
}

func TestUpdateAgentRejectsAnInvalidVersion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	_, err := f.UpdateAgent(ctx, f.principal("claude"), host, "nginx.service; rm -rf /")
	if !errors.Is(err, model.ErrInvalidVersion) {
		t.Fatalf("err = %v, want model.ErrInvalidVersion", err)
	}
	if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
		t.Errorf("queue = %+v (err %v), want it empty", cmds, err)
	}
	if events := f.events.take(); len(events) != 0 {
		t.Errorf("emitted %+v, want nothing for a command that never ran", events)
	}
}

func TestUpdateAgentUnreachableHost(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1") // added, never reported: offline

	_, err := f.UpdateAgent(ctx, f.principal("claude"), host, "v0.3.1")
	if !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("err = %v, want ErrHostUnreachable", err)
	}
}

type lifecycleCall func(*Service, context.Context, model.Principal, model.Host, string) (model.CommandResult, error)

var lifecycleCalls = []struct {
	name string
	kind model.CommandKind
	verb string
	call lifecycleCall
	// noun is what the event message puts before the target: "stack " for the three stack verbs.
	noun string
}{
	{"restart_unit", model.RestartUnit, "restart", (*Service).RestartUnit, ""},
	{"start_unit", model.StartUnit, "start", (*Service).StartUnit, ""},
	{"stop_unit", model.StopUnit, "stop", (*Service).StopUnit, ""},
	{"enable_unit", model.EnableUnit, "enable", (*Service).EnableUnit, ""},
	{"disable_unit", model.DisableUnit, "disable", (*Service).DisableUnit, ""},
	{"restart_container", model.RestartContainer, "restart", (*Service).RestartContainer, ""},
	{"start_container", model.StartContainer, "start", (*Service).StartContainer, ""},
	{"stop_container", model.StopContainer, "stop", (*Service).StopContainer, ""},
	{"start_stack", model.StartStack, "start", (*Service).StartStack, "stack "},
	{"stop_stack", model.StopStack, "stop", (*Service).StopStack, "stack "},
	{"restart_stack", model.RestartStack, "restart", (*Service).RestartStack, "stack "},
}

// lifecycleHost is an online host and, for the stack verbs, one whose stored snapshot holds the compose project
// "nginx" the table acts on.
func lifecycleHost(t *testing.T, f *fixture, stack bool) model.Host {
	t.Helper()
	host := f.online(t, "web-1")
	if !stack {
		return host
	}
	r := report()
	r.Containers = []model.Container{{ID: "nginx-1-id", Name: "nginx-1", State: containerRunning,
		Labels: map[string]string{"com.docker.compose.project": "nginx"}}}
	f.ingest(t, host, r)
	f.events.take()
	return host
}

func TestLifecycleVerbsWriteOneActionEvent(t *testing.T) {
	ctx := context.Background()
	for _, tt := range lifecycleCalls {
		t.Run(tt.name+" ok", func(t *testing.T) {
			f := newFixture(t)
			host := lifecycleHost(t, f, tt.noun != "")
			var ran model.Command
			fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
				ran = cmd
				return model.CommandResult{ID: cmd.ID, OK: true, Output: "done"}
			})
			res, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx")
			if err != nil || !res.OK {
				t.Fatalf("res, err = %+v, %v, want ok", res, err)
			}
			if ran.Kind != tt.kind || ran.Target != "nginx" {
				t.Errorf("the agent was handed %s %q, want %s nginx", ran.Kind, ran.Target, tt.kind)
			}
			events := f.events.take()
			want := tt.verb + " of " + tt.noun + "nginx requested by claude: ok"
			if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Actor != "claude" ||
				events[0].Subject != "nginx" || events[0].Message != want {
				t.Errorf("emitted %+v, want one action event by claude on nginx saying %q", events, want)
			}
		})
		t.Run(tt.name+" failed", func(t *testing.T) {
			f := newFixture(t)
			host := lifecycleHost(t, f, tt.noun != "")
			fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
				return model.CommandResult{ID: cmd.ID, Error: "refused: the agent's own unit"}
			})
			res, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx")
			if err != nil || res.OK {
				t.Fatalf("res, err = %+v, %v, want a failed result and no error", res, err)
			}
			events := f.events.take()
			want := tt.verb + " of " + tt.noun + "nginx requested by claude: failed: refused: the agent's own unit"
			if len(events) != 1 || events[0].Actor != "claude" || events[0].Message != want {
				t.Errorf("emitted %+v, want one action event saying %q", events, want)
			}
		})
		t.Run(tt.name+" no answer", func(t *testing.T) {
			f := newFixture(t, func(c *Config) { c.CommandTimeout = 50 * time.Millisecond })
			host := lifecycleHost(t, f, tt.noun != "")
			_, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx")
			if !errors.Is(err, ErrCommandTimeout) {
				t.Fatalf("err = %v, want ErrCommandTimeout", err)
			}
			events := f.events.take()
			want := tt.verb + " of " + tt.noun + "nginx requested by claude: withdrawn: no agent took it within 50ms"
			if len(events) != 1 || events[0].Actor != "claude" || events[0].Message != want {
				t.Errorf("emitted %+v, want one action event saying %q", events, want)
			}
			if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
				t.Errorf("queue = %+v (err %v), want nothing left for an agent that comes back", cmds, err)
			}
		})
		t.Run(tt.name+" no answer from an agent that took it", func(t *testing.T) {
			f := newFixture(t, func(c *Config) { c.CommandTimeout = 50 * time.Millisecond })
			host := lifecycleHost(t, f, tt.noun != "")
			taken := takeOnce(t, f, host.ID)
			_, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx")
			if !errors.Is(err, ErrCommandTimeout) || errors.Is(err, errWithdrawn) {
				t.Fatalf("err = %v, want ErrCommandTimeout and not withdrawn", err)
			}
			if cmds := <-taken; len(cmds) != 1 {
				t.Fatalf("taken = %+v, want the command", cmds)
			}
			events := f.events.take()
			want := tt.verb + " of " + tt.noun + "nginx requested by claude: no answer within 50ms; " +
				"the agent may still run it"
			if len(events) != 1 || events[0].Actor != "claude" || events[0].Message != want {
				t.Errorf("emitted %+v, want one action event saying %q", events, want)
			}
		})
		t.Run(tt.name+" unreachable", func(t *testing.T) {
			f := newFixture(t)
			host := lifecycleHost(t, f, tt.noun != "")
			host.Online = false
			if _, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx"); !errors.Is(err, ErrHostUnreachable) {
				t.Fatalf("err = %v, want ErrHostUnreachable", err)
			}
			if events := f.events.take(); len(events) != 0 {
				t.Errorf("emitted %+v, want nothing for a command never delivered", events)
			}
		})
		t.Run(tt.name+" invalid name", func(t *testing.T) {
			f := newFixture(t)
			host := lifecycleHost(t, f, tt.noun != "")
			if _, err := tt.call(f.Service, ctx, f.principal("claude"), host, "--force"); !errors.Is(err, model.ErrInvalidName) {
				t.Fatalf("err = %v, want ErrInvalidName", err)
			}
			if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
				t.Errorf("queue = %+v (err %v), want it empty", cmds, err)
			}
			if events := f.events.take(); len(events) != 0 {
				t.Errorf("emitted %+v, want nothing", events)
			}
		})
	}
}

func TestLifecycleVerbWritesActionEventWhenCallerLeavesAfterQueueing(t *testing.T) {
	for _, tt := range lifecycleCalls {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := lifecycleHost(t, f, tt.noun != "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx")
				done <- err
			}()
			cmds, err := f.WaitCommands(context.Background(), host.ID, 2*time.Second)
			if err != nil || len(cmds) != 1 {
				t.Fatalf("queue = %+v (err %v), want the one command the caller queued", cmds, err)
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			events := f.events.take()
			want := tt.verb + " of " + tt.noun + "nginx requested by claude: caller left before the answer; " +
				"the agent may still run it"
			if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Actor != "claude" ||
				events[0].Subject != "nginx" || events[0].Message != want {
				t.Errorf("emitted %+v, want one action event by claude on nginx saying %q", events, want)
			}
		})
	}
}

func TestLifecycleVerbWithdrawsWhenCallerLeavesBeforeAnyAgentTookIt(t *testing.T) {
	for _, tt := range lifecycleCalls {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := lifecycleHost(t, f, tt.noun != "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := tt.call(f.Service, ctx, f.principal("claude"), host, "nginx")
				done <- err
			}()
			// Waits on the queue rather than sleeping: the command is queued once a poll without a wait can see it.
			for {
				f.mu.Lock()
				queued := len(f.queue(host.ID).pending)
				f.mu.Unlock()
				if queued == 1 {
					break
				}
				runtime.Gosched()
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if cmds, err := f.WaitCommands(context.Background(), host.ID, 0); err != nil || len(cmds) != 0 {
				t.Errorf("queue = %+v (err %v), want the command withdrawn", cmds, err)
			}
			events := f.events.take()
			want := tt.verb + " of " + tt.noun + "nginx requested by claude: caller left before any agent took it: " +
				"withdrawn"
			if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Message != want {
				t.Errorf("emitted %+v, want one action event saying %q", events, want)
			}
		})
	}
}

func TestStopContainerLeavesStateEventsToIngest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "stopped api"}
	})
	running := report()
	running.Containers = []model.Container{container("api", containerRunning)}
	f.ingest(t, host, running)
	f.events.take()

	res, err := f.StopContainer(ctx, f.principal("claude"), host, "api")
	if err != nil || !res.OK {
		t.Fatalf("StopContainer = %+v, %v, want ok", res, err)
	}
	if got := f.events.takeKinds(); !kindsEqual(got, []string{model.EventAction}) {
		t.Errorf("emitted %v, want the action event alone", got)
	}

	f.clock.advance(10 * time.Second)
	stopped := report()
	stopped.Containers = []model.Container{container("api", "exited")}
	f.ingest(t, host, stopped)
	if got := f.events.takeKinds(); !kindsEqual(got, []string{model.EventContainerExited}) {
		t.Errorf("a report showing it stopped emitted %v, want container_exited", got)
	}

	f.clock.advance(10 * time.Second)
	f.ingest(t, host, running)
	if got := f.events.takeKinds(); !kindsEqual(got, []string{model.EventContainerRecovered}) {
		t.Errorf("a report showing it running emitted %v, want container_recovered", got)
	}
}

func TestStackVerbsCheckTheSnapshotFirst(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		project string
		wantErr error
	}{
		{"a project the snapshot does not hold", "blog", store.ErrNotFound},
		{"a flag", "--force", model.ErrInvalidName},
		{"a name with an underscore", "my_app", nil},
	}
	for _, verb := range lifecycleCalls {
		if verb.noun == "" {
			continue
		}
		for _, tt := range tests {
			t.Run(verb.name+" "+tt.name, func(t *testing.T) {
				f := newFixture(t)
				host := f.online(t, "web-1")
				var ran []model.Command
				fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
					ran = append(ran, cmd)
					return model.CommandResult{ID: cmd.ID, OK: true}
				})
				r := report()
				r.Containers = []model.Container{
					{ID: "a", Name: "a", State: containerRunning, Labels: map[string]string{"com.docker.compose.project": "shop"}},
					{ID: "b", Name: "b", State: containerRunning, Labels: map[string]string{"com.docker.compose.project": "my_app"}},
				}
				f.ingest(t, host, r)
				f.events.take()
				_, err := verb.call(f.Service, ctx, f.principal("claude"), host, tt.project)
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				events := f.events.take()
				if tt.wantErr != nil {
					if len(ran) != 0 || len(events) != 0 {
						t.Errorf("queued %+v and emitted %+v, want nothing", ran, events)
					}
					return
				}
				if len(ran) != 1 || ran[0].Kind != verb.kind || ran[0].Target != tt.project || len(events) != 1 {
					t.Errorf("queued %+v and emitted %+v, want one %s of %s and one event", ran, events, verb.kind, tt.project)
				}
			})
		}
	}
}

// TestStackVerbsLeaveTheOwnersRecordAlone acts on the stack of an application and of a managed database and finds
// both rows where they were.
func TestStackVerbsLeaveTheOwnersRecordAlone(t *testing.T) {
	h := newStackHost(t)
	ctx := context.Background()
	host, err := h.f.ResolveHost(ctx, h.f.principal(""), h.host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	// Online only through a report fresh enough to count.
	h.f.ingest(t, host, func() model.Report {
		r := report()
		r.Containers = []model.Container{
			stackContainer("app-web", "running", h.app, "web"), stackContainer("owndb", "running", h.database, "db"),
		}
		return r
	}())
	h.f.events.take()
	host, _ = h.f.ResolveHost(ctx, h.f.principal(""), h.host.ID)
	fakeAgent(t, h.f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "stopped"}
	})
	before, err := h.f.org.DatabasesOnHost(ctx, host.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("DatabasesOnHost = %v, %v, want the one database", before, err)
	}
	for _, project := range []string{h.app, h.database} {
		if res, err := h.f.StopStack(ctx, h.f.principal("claude"), host, project); err != nil || !res.OK {
			t.Fatalf("StopStack(%s) = %+v, %v, want ok", project, res, err)
		}
	}
	after, err := h.f.org.DatabasesOnHost(ctx, host.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Errorf("databases after = %+v, %v, want %+v untouched", after, err, before)
	}
	apps, err := h.f.org.ApplicationsOnHost(ctx, host.ID)
	if err != nil || len(apps) != 1 {
		t.Errorf("applications after = %+v, %v, want the one still there", apps, err)
	}
}

// TestWaitCommandsWhenTheHubStops covers a poll that is parked when the hub is told to stop, and one that comes after.
func TestWaitCommandsWhenTheHubStops(t *testing.T) {
	ctx := context.Background()

	t.Run("a parked poll is answered with an empty list", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")
		time.AfterFunc(50*time.Millisecond, f.Stop)
		start := time.Now()
		got, err := f.WaitCommands(ctx, host.ID, 20*time.Second)
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("WaitCommands = %#v, %v; want an empty list", got, err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("the poll took %s, so the stop did not end it", took)
		}
	})

	t.Run("a queued command is still handed out", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")
		f.Stop()
		f.Stop()
		cmd := queueOne(t, f, host.ID, "nginx.service")
		got, err := f.WaitCommands(ctx, host.ID, 20*time.Second)
		if err != nil || len(got) != 1 || got[0].ID != cmd.ID {
			t.Fatalf("WaitCommands = %+v, %v; want the queued command", got, err)
		}
	})
}
