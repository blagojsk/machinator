package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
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
	cmd, err := f.newCommand(model.UnitLogs, target, 0, "", "")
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

		_, err := f.ContainerLogs(ctx, f.principal("claude"), host, "api", LogQuery{})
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

		_, err := f.UnitLogs(ctx, host, "nginx.service; rm -rf /", LogQuery{})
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
		f := newFixture(t, func(c *Config) { c.LogsTimeout = 50 * time.Millisecond })
		host := f.online(t, "web-1")

		_, err := f.UnitLogs(ctx, host, "nginx.service", LogQuery{})
		if !errors.Is(err, ErrCommandTimeout) || !errors.Is(err, errWithdrawn) {
			t.Fatalf("err = %v, want ErrCommandTimeout and withdrawn", err)
		}
		if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
			t.Errorf("queue = %+v (err %v), want the timed-out command withdrawn", cmds, err)
		}
	})

	t.Run("a caller that leaves takes its command back", func(t *testing.T) {
		f := newFixture(t)
		host := f.online(t, "web-1")
		left, leave := context.WithCancel(ctx)
		leave()
		if _, err := f.UnitLogs(left, host, "nginx.service", LogQuery{}); !errors.Is(err, context.Canceled) ||
			!errors.Is(err, errWithdrawn) {
			t.Fatalf("err = %v, want context.Canceled and withdrawn", err)
		}
		if cmds, err := f.WaitCommands(ctx, host.ID, 0); err != nil || len(cmds) != 0 {
			t.Errorf("queue = %+v (err %v), want the command withdrawn", cmds, err)
		}
	})

	t.Run("a result that arrives after the timeout is dropped", func(t *testing.T) {
		f := newFixture(t, func(c *Config) { c.LogsTimeout = 50 * time.Millisecond })
		host := f.online(t, "web-1")

		taken := takeOnce(t, f, host.ID)
		if _, err := f.UnitLogs(ctx, host, "nginx.service", LogQuery{}); !errors.Is(err, ErrCommandTimeout) {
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
