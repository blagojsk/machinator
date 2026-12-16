package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// catTerminal is a TerminalOpener that behaves like `cat` with a prompt: it
// writes a fixed prompt of its own, unprompted, then echoes whatever arrives
// on in until the copy ends or ctx is done. That is the whole of what the
// terminal path needs a shell to do -- print something nobody typed, and
// echo back what somebody did -- so no real pty or shell is needed to test it.
type catTerminal struct {
	prompt string

	mu        sync.Mutex
	opened    bool
	container string
	columns   int
	rows      int
}

func (c *catTerminal) Open(ctx context.Context, container string, columns, rows int, in io.Reader, out io.Writer) error {
	c.mu.Lock()
	c.opened = true
	c.container = container
	c.columns = columns
	c.rows = rows
	c.mu.Unlock()

	if _, err := out.Write([]byte(c.prompt)); err != nil {
		return err
	}

	copyDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, in)
		copyDone <- err
	}()

	select {
	case err := <-copyDone:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// spec reports what Open was last called with, for a test to check the
// terminal command's spec actually reached the shell it opened.
func (c *catTerminal) spec() (container string, columns, rows int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.container, c.columns, c.rows
}

// wasOpened reports whether Open has ever been called, for a refusal case
// that must never get as far as opening a shell.
func (c *catTerminal) wasOpened() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opened
}

// nopTerminalInput is a TerminalInputOpener whose input channel is never
// really read from, for the refusal cases that never get far enough to open
// one.
type nopTerminalInput struct {
	mu     sync.Mutex
	called bool
}

func (n *nopTerminalInput) OpenInput(context.Context, string) (io.ReadCloser, error) {
	n.mu.Lock()
	n.called = true
	n.mu.Unlock()
	return io.NopCloser(strings.NewReader("")), nil
}

func (n *nopTerminalInput) wasCalled() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.called
}

// TestAgentTerminalCarriesBothDirections drives the agent's whole terminal
// path against a real HTTP hub: the shell's own prompt reaches the hub
// through the command's stream, a keystroke the hub writes on the input
// channel is read by the shell and echoes back through that same stream, and
// the hub ending the stream -- exactly as it ends any other -- is what stops
// the session and produces the one result the command owes.
func TestAgentTerminalCarriesBothDirections(t *testing.T) {
	const (
		prompt        = "$ "
		keystrokeLine = "echo hi\n"
	)

	var mu sync.Mutex
	var received strings.Builder

	promptSeen := make(chan struct{})
	var promptOnce sync.Once
	echoSeen := make(chan struct{})
	var echoOnce sync.Once

	closeStream := make(chan struct{})
	var closeStreamOnce sync.Once
	closeStreamFn := func() { closeStreamOnce.Do(func() { close(closeStream) }) }

	endSession := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/agent/streams/"):
			if got := r.URL.Path; got != "/api/agent/streams/stream-1" {
				t.Errorf("stream path = %q, want /api/agent/streams/stream-1", got)
			}
			// Read on a goroutine of its own: once the prompt and its echo
			// are both in, nothing more arrives until the probe's empty
			// writes -- which never surface as a read here -- so a loop that
			// read-then-checked-closeStream in this same goroutine would
			// never notice the signal below.
			go func() {
				buf := make([]byte, 512)
				for {
					n, err := r.Body.Read(buf)
					if n > 0 {
						mu.Lock()
						received.Write(buf[:n])
						got := received.String()
						mu.Unlock()
						if strings.Contains(got, prompt) {
							promptOnce.Do(func() { close(promptSeen) })
						}
						if strings.Contains(got, keystrokeLine) {
							echoOnce.Do(func() { close(echoSeen) })
						}
					}
					if err != nil {
						return
					}
				}
			}()
			<-closeStream
			// Exactly how internal/hub/api ends a stream: it answers and
			// closes the connection, which is what makes the agent's next
			// write to it fail.
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/agent/terminals/"):
			if got := r.URL.Path; got != "/api/agent/terminals/term-1/input" {
				t.Errorf("input path = %q, want /api/agent/terminals/term-1/input", got)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer host-token" {
				t.Errorf("input Authorization = %q, want Bearer host-token", got)
			}
			w.WriteHeader(http.StatusOK)
			// Flushed before a single keystroke is written: OpenInput's own
			// request must return with the body it hands back empty, exactly
			// as a real terminal session opens before anyone has typed
			// anything into it.
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("flush terminal input headers: %v", err)
			}
			if _, err := io.WriteString(w, keystrokeLine); err != nil {
				t.Errorf("write keystrokes: %v", err)
			}
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("flush keystrokes: %v", err)
			}
			<-endSession
		case r.Method == http.MethodPost && r.URL.Path == "/api/agent/results":
			var res model.CommandResult
			if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
				t.Errorf("decode result: %v", err)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request to %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	defer close(endSession)
	defer closeStreamFn()

	hub := &hubClient{
		http:   server.Client(),
		base:   server.URL,
		token:  "host-token",
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	cat := &catTerminal{prompt: prompt}
	collectors := Collectors{
		Terminal:      cat,
		TerminalInput: newHubTerminals(hub),
		Streams:       newHubStreams(hub),
	}

	cmd := model.Command{
		ID:       "cmd-1",
		Kind:     model.OpenTerminal,
		Target:   model.TerminalTarget,
		StreamID: "stream-1",
		Terminal: &model.TerminalSpec{InputID: "term-1", Container: "app", Columns: 80, Rows: 24},
	}
	done := make(chan model.CommandResult, 1)
	go func() { done <- Execute(context.Background(), collectors, cmd, nil) }()

	select {
	case <-promptSeen:
	case <-time.After(10 * time.Second):
		t.Fatal("the shell's prompt never reached the hub: the output half of the terminal did not arrive")
	}

	select {
	case <-echoSeen:
	case <-time.After(10 * time.Second):
		t.Fatal("the keystrokes never came back through the shell's echo: the input half of the terminal did not arrive")
	}

	if container, columns, rows := cat.spec(); container != "app" || columns != 80 || rows != 24 {
		t.Errorf("shell opened with (%q, %d, %d), want (%q, %d, %d)", container, columns, rows, "app", 80, 24)
	}

	closeStreamFn()

	var result model.CommandResult
	select {
	case result = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the command never produced a result after the hub closed the stream")
	}

	if !result.OK {
		t.Errorf("result = %+v, want ok: a stream the hub closed is not a failure", result)
	}
	if !strings.Contains(result.Output, "the hub closed the stream") {
		t.Errorf("result output = %q, want it to say the hub closed the stream", result.Output)
	}

	mu.Lock()
	got := received.String()
	mu.Unlock()
	if !strings.HasPrefix(got, prompt+keystrokeLine) {
		t.Errorf("the hub received %q, want it to start with the prompt followed by the echoed keystrokes", got)
	}
}

// TestExecuteTerminalRefusals covers open_terminal on an agent, or with a
// command, that cannot carry a session at all: every case is refused with a
// result saying why rather than reaching for a shell or an input channel that
// was never going to work.
func TestExecuteTerminalRefusals(t *testing.T) {
	noInputCat := &catTerminal{prompt: "$ "}
	noSpecCat, noSpecIn := &catTerminal{prompt: "$ "}, &nopTerminalInput{}
	emptyIDCat, emptyIDIn := &catTerminal{prompt: "$ "}, &nopTerminalInput{}
	badContainerCat, badContainerIn := &catTerminal{prompt: "$ "}, &nopTerminalInput{}

	tests := []struct {
		name string
		cmd  model.Command
		c    Collectors
		want string
		cat  *catTerminal
		in   *nopTerminalInput
	}{
		{
			name: "no terminal collector",
			cmd:  model.Command{ID: "c1", Kind: model.OpenTerminal, Target: model.TerminalTarget, StreamID: "s1"},
			c:    Collectors{Streams: nopOpener{}},
			want: "a terminal is not available",
		},
		{
			name: "no terminal input",
			cmd:  model.Command{ID: "c2", Kind: model.OpenTerminal, Target: model.TerminalTarget, StreamID: "s2", Terminal: &model.TerminalSpec{InputID: "in-2"}},
			c:    Collectors{Terminal: noInputCat},
			want: "terminal input is not available",
			cat:  noInputCat,
		},
		{
			name: "no terminal in the command",
			cmd:  model.Command{ID: "c3", Kind: model.OpenTerminal, Target: model.TerminalTarget, StreamID: "s3"},
			c:    Collectors{Terminal: noSpecCat, TerminalInput: noSpecIn},
			want: "no terminal in the command",
			cat:  noSpecCat,
			in:   noSpecIn,
		},
		{
			name: "empty input id",
			cmd:  model.Command{ID: "c4", Kind: model.OpenTerminal, Target: model.TerminalTarget, StreamID: "s4", Terminal: &model.TerminalSpec{InputID: ""}},
			c:    Collectors{Terminal: emptyIDCat, TerminalInput: emptyIDIn},
			want: "no terminal in the command",
			cat:  emptyIDCat,
			in:   emptyIDIn,
		},
		{
			name: "invalid container name",
			cmd:  model.Command{ID: "c5", Kind: model.OpenTerminal, Target: model.TerminalTarget, StreamID: "s5", Terminal: &model.TerminalSpec{InputID: "in-5", Container: "../evil"}},
			c:    Collectors{Terminal: badContainerCat, TerminalInput: badContainerIn},
			// A container name is rejected on the agent as well as on the
			// hub, and rejected rather than sanitised, which is the point of
			// this case.
			want: model.ErrInvalidName.Error(),
			cat:  badContainerCat,
			in:   badContainerIn,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := Execute(context.Background(), tt.c, tt.cmd, nil)
			if res.OK {
				t.Fatalf("result = %+v, want a refusal", res)
			}
			if !strings.Contains(res.Error, tt.want) {
				t.Errorf("error = %q, want it to mention %q", res.Error, tt.want)
			}
			if tt.cat != nil && tt.cat.wasOpened() {
				t.Error("the shell was opened; a refusal must never reach it")
			}
			if tt.in != nil && tt.in.wasCalled() {
				t.Error("the input channel was opened; a refusal must never reach it")
			}
		})
	}
}

// TestOpenTerminalTimeoutOutlastsTheHub pins the promise that the agent's own
// bound on a terminal is a backstop for a hub that went away, not the
// ordinary way a session ends: it must outlast the hub's own two-hour
// maximum, or the agent would cut off somebody still typing before the hub
// ever would.
func TestOpenTerminalTimeoutOutlastsTheHub(t *testing.T) {
	if got := timeoutFor(model.OpenTerminal); got != terminalTimeout {
		t.Errorf("timeoutFor(OpenTerminal) = %v, want terminalTimeout (%v)", got, terminalTimeout)
	}
	if terminalTimeout <= 2*time.Hour {
		t.Errorf("terminalTimeout = %v, want more than 2h", terminalTimeout)
	}
}
