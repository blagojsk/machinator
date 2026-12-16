package hub

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// person is a signed-in principal in the fixture's own organization. A
// terminal is the one capability that reads the principal's kind and not only
// its organization, so a test of it cannot use fixture.principal, which is a
// token.
func (f *fixture) person(role model.Role) model.Principal {
	user := model.User{ID: "u1", Email: "operator@example.test"}
	return model.Principal{OrgID: f.orgID, User: &user, Role: role, Reach: model.ReachAll()}
}

// openTerminal opens one session on host and fails the test if it could not.
func (f *fixture) openTerminal(t *testing.T, host model.Host, container string) Terminal {
	t.Helper()
	term, err := f.OpenTerminal(context.Background(), f.person(model.RoleOperator), host, container)
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	return term
}

// safeBuffer is an io.Writer a test reads while the service writes into it.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitFor polls until cond holds, which is how a test waits on the goroutine
// relaying keystrokes without a sleep long enough to slow the suite down.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestOpenTerminalIsAPersons covers the gate that makes the whole capability
// what it is: a token is refused whatever its scopes, because there is no
// scope that would grant a shell, and a signed-in person who may only read is
// refused the same way the dashboard's other writes refuse them.
func TestOpenTerminalIsAPersons(t *testing.T) {
	tests := []struct {
		name string
		who  func(f *fixture) model.Principal
		want error
	}{
		{
			name: "a read token",
			who:  func(f *fixture) model.Principal { return f.principal("claude") },
			want: ErrTerminalIsAPersons,
		},
		{
			name: "a token with every scope",
			who: func(f *fixture) model.Principal {
				return model.Principal{OrgID: f.orgID, Token: &model.Token{
					Name: "claude", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct},
				}, Reach: model.ReachAll()}
			},
			want: ErrTerminalIsAPersons,
		},
		{
			name: "a person who may only read",
			who:  func(f *fixture) model.Principal { return f.person(model.RoleViewer) },
			want: ErrTerminalNeedsOperator,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.onlineHost(t, "web-1")

			if _, err := f.OpenTerminal(context.Background(), tt.who(f), host, ""); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			// Both refusals wrap ErrForbidden, which is what lets a caller
			// answer either with 403 without a second list to keep in step.
			if _, err := f.OpenTerminal(context.Background(), tt.who(f), host, ""); !errors.Is(err, ErrForbidden) {
				t.Errorf("err = %v, want it to wrap ErrForbidden", err)
			}
			if cmds, _ := f.WaitCommands(context.Background(), host.ID, 0); len(cmds) != 0 {
				t.Errorf("queued %d commands for a refused terminal, want 0", len(cmds))
			}
			if kinds := f.events.takeKinds(); len(kinds) != 0 {
				t.Errorf("events = %v, want none: nothing was opened", kinds)
			}
		})
	}
}

// TestOpenTerminalQueuesTheCommand covers what opening one does: the host is
// left a command carrying the session's own id and the stream its output will
// arrive on, the caller is answered with both without waiting for the agent,
// and the event log says who opened it.
func TestOpenTerminalQueuesTheCommand(t *testing.T) {
	tests := []struct {
		name      string
		container string
	}{
		{name: "on the host"},
		{name: "in a container", container: "web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.onlineHost(t, "web-1")

			term := f.openTerminal(t, host, tt.container)
			if term.ID == "" || term.StreamID == "" {
				t.Fatalf("terminal = %+v, want an id and a stream", term)
			}
			if term.ID == term.StreamID {
				t.Error("the terminal and its stream share an id; they are two things with two lifetimes")
			}

			cmds, err := f.WaitCommands(context.Background(), host.ID, 0)
			if err != nil {
				t.Fatalf("WaitCommands: %v", err)
			}
			if len(cmds) != 1 {
				t.Fatalf("queued %d commands, want 1", len(cmds))
			}
			cmd := cmds[0]
			if cmd.Kind != model.OpenTerminal {
				t.Errorf("kind = %q, want %q", cmd.Kind, model.OpenTerminal)
			}
			if cmd.Target != model.TerminalTarget {
				t.Errorf("target = %q, want %q", cmd.Target, model.TerminalTarget)
			}
			if cmd.StreamID != term.StreamID {
				t.Errorf("command StreamID = %q, want the answered %q", cmd.StreamID, term.StreamID)
			}
			if cmd.Terminal == nil {
				t.Fatal("the command carries no terminal spec")
			}
			if cmd.Terminal.InputID != term.ID {
				t.Errorf("spec InputID = %q, want the terminal's own %q", cmd.Terminal.InputID, term.ID)
			}
			if cmd.Terminal.Container != tt.container {
				t.Errorf("spec container = %q, want %q", cmd.Terminal.Container, tt.container)
			}
			if cmd.Terminal.Columns != terminalColumns || cmd.Terminal.Rows != terminalRows {
				t.Errorf("spec size = %dx%d, want %dx%d",
					cmd.Terminal.Columns, cmd.Terminal.Rows, terminalColumns, terminalRows)
			}
			if cmd.Deploy != nil || cmd.Task != nil || cmd.Proxy != nil {
				t.Error("the command carries another kind's spec")
			}

			events := f.events.take()
			if len(events) != 1 || events[0].Kind != model.EventTerminalOpened {
				t.Fatalf("events = %+v, want one terminal_opened", events)
			}
			e := events[0]
			if e.Actor != "operator@example.test" {
				t.Errorf("actor = %q, want the person who opened it", e.Actor)
			}
			if e.HostID != host.ID {
				t.Errorf("host = %q, want %q", e.HostID, host.ID)
			}
			if e.Subject != tt.container {
				t.Errorf("subject = %q, want %q", e.Subject, tt.container)
			}
			if e.Severity != model.Info {
				t.Errorf("severity = %q, want info", e.Severity)
			}
			if !strings.Contains(e.Message, host.Name) || !strings.Contains(e.Message, e.Actor) {
				t.Errorf("message = %q, want it to name the host and the person", e.Message)
			}
			if e.At != f.clock.Now() {
				t.Errorf("at = %v, want the service's own clock %v", e.At, f.clock.Now())
			}
		})
	}
}

// TestOpenTerminalRefusesAHostThatCannotCarryOne covers the three refusals
// that happen before anything is queued: a host that is not reporting, one
// reached over SSH and so with no agent to open the two requests a terminal is
// made of, and a container name the hub will not send.
func TestOpenTerminalRefusesAHostThatCannotCarryOne(t *testing.T) {
	tests := []struct {
		name      string
		host      func(f *fixture, t *testing.T) model.Host
		container string
		want      error
	}{
		{
			name: "a host that is not reporting",
			host: func(f *fixture, t *testing.T) model.Host { return f.addHost(t, "web-1") },
			want: ErrHostUnreachable,
		},
		{
			name: "an SSH host",
			host: func(f *fixture, t *testing.T) model.Host {
				host := f.addSSHHost(t, "ssh-1")
				if err := f.org.SetHostOnline(context.Background(), host.ID, true); err != nil {
					t.Fatalf("SetHostOnline: %v", err)
				}
				host.Online = true
				return host
			},
			want: ErrTerminalUnavailable,
		},
		{
			name:      "a container name that is not one",
			host:      func(f *fixture, t *testing.T) model.Host { return f.onlineHost(t, "web-1") },
			container: "../etc/passwd",
			want:      model.ErrInvalidName,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := tt.host(f, t)

			_, err := f.OpenTerminal(context.Background(), f.person(model.RoleOperator), host, tt.container)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if cmds, _ := f.WaitCommands(context.Background(), host.ID, 0); len(cmds) != 0 {
				t.Errorf("queued %d commands, want 0", len(cmds))
			}
		})
	}
}

// TestTerminalInputReachesTheHost covers the way back: a keystroke sent by the
// page is written into the request the agent holds open, a second request for
// the same session is refused rather than left to race the first for
// keystrokes, and a terminal in another organization is not found at all.
func TestTerminalInputReachesTheHost(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")

	input, err := f.AttachTerminalInput(host, term.ID)
	if err != nil {
		t.Fatalf("AttachTerminalInput: %v", err)
	}
	if _, err := f.AttachTerminalInput(host, term.ID); !errors.Is(err, ErrTerminalAttached) {
		t.Errorf("a second attach: err = %v, want ErrTerminalAttached", err)
	}

	relayed := &safeBuffer{}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		input.Relay(ctx, relayed)
	}()

	person := f.person(model.RoleOperator)
	if err := f.SendTerminalInput(context.Background(), person, term.ID, "uptime\n"); err != nil {
		t.Fatalf("SendTerminalInput: %v", err)
	}
	waitFor(t, "the keystrokes to reach the host", func() bool { return relayed.String() == "uptime\n" })

	if err := f.SendTerminalInput(context.Background(), f.principal("claude"), term.ID, "rm -rf /\n"); !errors.Is(err, ErrTerminalIsAPersons) {
		t.Errorf("a token sending input: err = %v, want ErrTerminalIsAPersons", err)
	}
	other := model.Principal{OrgID: "other", User: &model.User{Email: "elsewhere@example.test"}, Role: model.RoleOwner, Reach: model.ReachAll()}
	if err := f.SendTerminalInput(context.Background(), other, term.ID, "whoami\n"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another organization sending input: err = %v, want ErrNotFound", err)
	}
	if err := f.SendTerminalInput(context.Background(), person, term.ID, strings.Repeat("x", maxTerminalInput+1)); err == nil {
		t.Error("input longer than the cap was accepted")
	}

	// The relay ends with the session, not with the request: this is what
	// closes the shell's own standard input on the host.
	f.endTerminal(context.Background(), term.ID, terminalClosedByPerson)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay outlived the terminal")
	}
	if err := f.SendTerminalInput(context.Background(), person, term.ID, "still there?\n"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("input to a closed terminal: err = %v, want ErrNotFound", err)
	}
	if _, err := f.AttachTerminalInput(host, term.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("attaching to a closed terminal: err = %v, want ErrNotFound", err)
	}
}

// TestAttachTerminalInputRefusesAnotherHost covers the same boundary the
// stream's own does: a host authenticates with its own token and cannot take
// the input of a terminal that is not its.
func TestAttachTerminalInputRefusesAnotherHost(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	other := f.onlineHost(t, "web-2")
	term := f.openTerminal(t, host, "")

	if _, err := f.AttachTerminalInput(other, term.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// TestTerminalOutputIsStrippedOfEscapes covers what the pty writes and the
// page cannot use: the sequences are gone by the time a watcher sees the
// chunk, while a followed log's own stream carries exactly what the host
// wrote.
func TestTerminalOutputIsStrippedOfEscapes(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")

	watch, err := f.WatchStream(f.person(model.RoleOperator), term.StreamID)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	defer watch.Close()

	if err := f.WriteStream(term.StreamID, []byte("\x1b[32m$\x1b[0m uptime\r\n")); err != nil {
		t.Fatalf("WriteStream: %v", err)
	}
	if got := waitChunk(t, watch.Updates(), 5*time.Second); got.Data != "$ uptime\n" {
		t.Errorf("chunk = %q, want the same line without the escapes", got.Data)
	}

	tailID, err := f.TailUnitLogs(context.Background(), f.principal("claude"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("TailUnitLogs: %v", err)
	}
	tailWatch, err := f.WatchStream(f.principal("claude"), tailID)
	if err != nil {
		t.Fatalf("WatchStream(tail): %v", err)
	}
	defer tailWatch.Close()
	if err := f.WriteStream(tailID, []byte("\x1b[32mok\x1b[0m\n")); err != nil {
		t.Fatalf("WriteStream(tail): %v", err)
	}
	if got := waitChunk(t, tailWatch.Updates(), 5*time.Second); got.Data != "\x1b[32mok\x1b[0m\n" {
		t.Errorf("a log's chunk = %q, want it carried unchanged", got.Data)
	}
}

// TestTerminalStreamIsAPersonsToo covers the other half of "people only": the
// output is carried by the same primitive a followed log is, which a token may
// watch, so a terminal's stream refuses one — what was typed into a shell is
// not something a credential reads over somebody's shoulder, and a watcher
// would also hold the session open.
func TestTerminalStreamIsAPersonsToo(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")

	if _, err := f.WatchStream(f.principal("claude"), term.StreamID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a token watching a terminal's stream: err = %v, want ErrNotFound", err)
	}
	tailID, err := f.TailUnitLogs(context.Background(), f.principal("claude"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("TailUnitLogs: %v", err)
	}
	watch, err := f.WatchStream(f.principal("claude"), tailID)
	if err != nil {
		t.Fatalf("a token watching a log's stream: %v", err)
	}
	watch.Close()
}

// TestTerminalPromptWaitsForTheFirstWatcher covers the race a session is opened
// into: the shell prints its prompt within a moment of the command reaching the
// host, which is before the page that asked for it has finished connecting, and
// a terminal that dropped it would open blank. A followed log is the other way
// round -- a line nobody was there for is gone, and the next one is what a
// watcher sees.
func TestTerminalPromptWaitsForTheFirstWatcher(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")

	if err := f.WriteStream(term.StreamID, []byte("web-1 $ ")); err != nil {
		t.Fatalf("WriteStream: %v", err)
	}
	watch, err := f.WatchStream(f.person(model.RoleOperator), term.StreamID)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	defer watch.Close()
	if got := waitChunk(t, watch.Updates(), 5*time.Second); got.Data != "web-1 $ " {
		t.Errorf("the first chunk = %q, want the prompt written before anyone was watching", got.Data)
	}
	if err := f.WriteStream(term.StreamID, []byte("uptime\n")); err != nil {
		t.Fatalf("WriteStream: %v", err)
	}
	if got := waitChunk(t, watch.Updates(), 5*time.Second); got.Data != "uptime\n" {
		t.Errorf("the next chunk = %q, want what was written after the watcher attached", got.Data)
	}

	tailID, err := f.TailUnitLogs(context.Background(), f.principal("claude"), host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatalf("TailUnitLogs: %v", err)
	}
	if err := f.WriteStream(tailID, []byte("nobody read this\n")); err != nil {
		t.Fatalf("WriteStream(tail): %v", err)
	}
	tailWatch, err := f.WatchStream(f.principal("claude"), tailID)
	if err != nil {
		t.Fatalf("WatchStream(tail): %v", err)
	}
	defer tailWatch.Close()
	if err := f.WriteStream(tailID, []byte("this one arrived\n")); err != nil {
		t.Fatalf("WriteStream(tail): %v", err)
	}
	if got := waitChunk(t, tailWatch.Updates(), 5*time.Second); got.Data != "this one arrived\n" {
		t.Errorf("a log's first chunk = %q, want only what was written after the watcher attached", got.Data)
	}
}

// TestTerminalEndsWithItsStream covers how closing the page ends the shell:
// the connection watching the output is the session's own lifetime, so the
// stream ending is what ends the terminal, and the event says a person closed
// it.
func TestTerminalEndsWithItsStream(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")
	f.events.take()

	watch, err := f.WatchStream(f.person(model.RoleOperator), term.StreamID)
	if err != nil {
		t.Fatalf("WatchStream: %v", err)
	}
	watch.Close() // the last watcher going away: the page closed

	waitFor(t, "the terminal to end with its stream", func() bool {
		f.terminalMu.Lock()
		defer f.terminalMu.Unlock()
		return f.terminals[term.ID] == nil
	})
	waitFor(t, "the close event", func() bool { return len(f.events.take()) > 0 })
}

// TestTerminalLimits covers the two the hub keeps on its own clock and the one
// the host decides: no keystroke for the idle limit, the absolute maximum
// however busy it is, and a host that stopped reporting. Each ends the session,
// says why in the event and in the stream's own last frame, and leaves nothing
// behind in the registry.
func TestTerminalLimits(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(f *fixture, t *testing.T, host model.Host, term Terminal)
		want    string
	}{
		{
			name: "idle",
			prepare: func(f *fixture, _ *testing.T, _ model.Host, _ Terminal) {
				f.clock.advance(terminalIdle)
			},
			want: terminalClosedIdle,
		},
		{
			name: "the maximum",
			prepare: func(f *fixture, t *testing.T, _ model.Host, term Terminal) {
				// Typed into all the way up to the maximum, so the idle limit
				// is never what ends it.
				for elapsed := time.Duration(0); elapsed < terminalMax; elapsed += terminalIdle / 2 {
					f.clock.advance(terminalIdle / 2)
					if err := f.SendTerminalInput(context.Background(),
						f.person(model.RoleOperator), term.ID, "\n"); err != nil {
						t.Fatalf("SendTerminalInput: %v", err)
					}
				}
			},
			want: terminalClosedMax,
		},
		{
			name: "a host that stopped reporting",
			prepare: func(f *fixture, t *testing.T, host model.Host, _ Terminal) {
				if err := f.org.SetHostOnline(context.Background(), host.ID, false); err != nil {
					t.Fatalf("SetHostOnline: %v", err)
				}
			},
			want: terminalClosedOffline,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.onlineHost(t, "web-1")
			term := f.openTerminal(t, host, "")
			f.events.take()
			watch, err := f.WatchStream(f.person(model.RoleOperator), term.StreamID)
			if err != nil {
				t.Fatalf("WatchStream: %v", err)
			}
			defer watch.Close()

			tt.prepare(f, t, host, term)
			// A sweep before the limit is reached must leave it alone, which is
			// the half of this that a long-running session depends on.
			f.expireTerminals(context.Background())

			f.terminalMu.Lock()
			gone := f.terminals[term.ID] == nil
			f.terminalMu.Unlock()
			if !gone {
				t.Fatal("the sweep left a terminal past its limit open")
			}

			events := f.events.take()
			if len(events) != 1 || events[0].Kind != model.EventTerminalClosed {
				t.Fatalf("events = %+v, want one terminal_closed", events)
			}
			if !strings.Contains(events[0].Message, tt.want) {
				t.Errorf("message = %q, want it to say %q ended it", events[0].Message, tt.want)
			}
			if events[0].Actor != "operator@example.test" {
				t.Errorf("actor = %q, want the person who opened it", events[0].Actor)
			}
			select {
			case <-watch.Ended():
			case <-time.After(5 * time.Second):
				t.Error("the stream outlived the terminal it belonged to")
			}
		})
	}
}

// TestTerminalSurvivesASweepWhileItIsInUse is the other half of the limits: a
// session opened a moment ago, with the host still reporting, is not what the
// sweep is for.
func TestTerminalSurvivesASweepWhileItIsInUse(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")

	f.clock.advance(terminalIdle - time.Minute)
	f.expireTerminals(context.Background())

	f.terminalMu.Lock()
	open := f.terminals[term.ID] != nil
	f.terminalMu.Unlock()
	if !open {
		t.Fatal("the sweep ended a terminal that was neither idle nor out of time")
	}
}

// TestTerminalEndsWhenTheHostRefusesTheCommand covers the one refusal nobody
// is waiting for: a streaming command's result arrives long after whoever
// asked was answered with a stream id, so a host that would not open the shell
// -- it already has as many streams as it allows -- ends the session here
// instead of leaving a page watching one that was never started.
func TestTerminalEndsWhenTheHostRefusesTheCommand(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")
	f.events.take()
	cmds, err := f.WaitCommands(context.Background(), host.ID, 0)
	if err != nil || len(cmds) != 1 {
		t.Fatalf("WaitCommands: %v, %d commands", err, len(cmds))
	}

	if err := f.CompleteCommand(context.Background(), host.ID, model.CommandResult{
		ID: cmds[0].ID, Error: "this host already has 4 streams open",
	}); err != nil {
		t.Fatalf("CompleteCommand: %v", err)
	}

	f.terminalMu.Lock()
	gone := f.terminals[term.ID] == nil
	f.terminalMu.Unlock()
	if !gone {
		t.Fatal("a refused terminal was left open")
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventTerminalClosed {
		t.Fatalf("events = %+v, want one terminal_closed", events)
	}
	if !strings.Contains(events[0].Message, "4 streams open") {
		t.Errorf("message = %q, want it to quote what the host said", events[0].Message)
	}
}

// TestTerminalRecordsWhatEndedItsStream covers the reason the event carries
// when the host's own side goes first: the words that ended the stream, and not
// the one that says a person closed the page.
func TestTerminalRecordsWhatEndedItsStream(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")
	f.events.take()

	f.EndStream(term.StreamID, "the host finished streaming")

	waitFor(t, "the terminal to end with its stream", func() bool {
		f.terminalMu.Lock()
		defer f.terminalMu.Unlock()
		return f.terminals[term.ID] == nil
	})
	var closed []model.Event
	waitFor(t, "the close event", func() bool {
		closed = append(closed, f.events.take()...)
		return len(closed) > 0
	})
	if !strings.Contains(closed[0].Message, "the host finished streaming") {
		t.Errorf("message = %q, want the words that ended the stream", closed[0].Message)
	}
}

// TestTerminalIdleIgnoresARefusedKeystroke covers what keeps a session alive:
// a keystroke the host took, and not one the hub refused, or a page hammering a
// full queue would hold a shell open to the maximum.
func TestTerminalIdleIgnoresARefusedKeystroke(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")
	person := f.person(model.RoleOperator)

	// Nothing is reading the input, so the queue fills and the next send is
	// refused -- the case this test is about.
	for i := 0; i < terminalInputQueue; i++ {
		if err := f.SendTerminalInput(context.Background(), person, term.ID, "x\n"); err != nil {
			t.Fatalf("filling the queue: %v", err)
		}
	}
	f.clock.advance(terminalIdle)
	if err := f.SendTerminalInput(context.Background(), person, term.ID, "x\n"); !errors.Is(err, ErrTerminalNotReading) {
		t.Fatalf("err = %v, want ErrTerminalNotReading", err)
	}
	f.expireTerminals(context.Background())

	f.terminalMu.Lock()
	gone := f.terminals[term.ID] == nil
	f.terminalMu.Unlock()
	if !gone {
		t.Fatal("a refused keystroke moved the idle deadline")
	}
}

// TestCloseTerminal covers the Close button: the person watching says so, the
// session ends with the words that say a person did, and closing one that has
// already ended is not an error -- a button and a page closing race each other
// and neither is wrong.
func TestCloseTerminal(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	term := f.openTerminal(t, host, "")
	f.events.take()
	person := f.person(model.RoleOperator)

	if err := f.CloseTerminal(context.Background(), person, term.ID); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventTerminalClosed ||
		!strings.Contains(events[0].Message, terminalClosedByPerson) {
		t.Fatalf("events = %+v, want one terminal_closed saying a person closed it", events)
	}
	if err := f.CloseTerminal(context.Background(), person, term.ID); err != nil {
		t.Errorf("closing it twice: err = %v, want nil", err)
	}
	if err := f.CloseTerminal(context.Background(), f.principal("claude"), term.ID); !errors.Is(err, ErrTerminalIsAPersons) {
		t.Errorf("a token closing one: err = %v, want ErrTerminalIsAPersons", err)
	}
}
