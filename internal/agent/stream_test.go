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

// tailingSystemd is a SystemdCollector whose Tail writes canned lines and
// then keeps going until its context is cancelled or a write fails — which
// is exactly what `journalctl -f` does, and the whole of what a stream has
// to cope with.
type tailingSystemd struct {
	lines []string

	mu      sync.Mutex
	written int
	err     error
	stopped bool
}

func (t *tailingSystemd) Available(context.Context) bool { return true }

func (t *tailingSystemd) Units(context.Context) ([]model.Unit, error) { return nil, nil }

func (t *tailingSystemd) Restart(context.Context, string) (string, error) { return "", nil }
func (t *tailingSystemd) Start(context.Context, string) (string, error)   { return "", nil }
func (t *tailingSystemd) Stop(context.Context, string) (string, error)    { return "", nil }
func (t *tailingSystemd) Enable(context.Context, string) (string, error)  { return "", nil }
func (t *tailingSystemd) Disable(context.Context, string) (string, error) { return "", nil }

func (t *tailingSystemd) Logs(context.Context, string, int, string, string) (string, error) {
	return "", nil
}

// Tail writes its lines, then blocks on the context the way a real follow
// blocks on the program it is reading. A failed write ends it at once and is
// recorded, since that is how the agent learns the hub closed the stream.
func (t *tailingSystemd) Tail(ctx context.Context, _ string, _ int, _, _ string, w io.Writer) error {
	for _, line := range t.lines {
		if _, err := w.Write([]byte(line)); err != nil {
			t.record(err)
			return err
		}
		t.count()
	}
	for {
		select {
		case <-ctx.Done():
			t.stop()
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
			if _, err := w.Write([]byte("keeping the tail alive\n")); err != nil {
				t.record(err)
				return err
			}
			t.count()
		}
	}
}

func (t *tailingSystemd) count() {
	t.mu.Lock()
	t.written++
	t.mu.Unlock()
}

func (t *tailingSystemd) record(err error) {
	t.mu.Lock()
	t.err = err
	t.stopped = true
	t.mu.Unlock()
}

func (t *tailingSystemd) stop() {
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()
}

// ended reports whether the follow has stopped, and what stopped it.
func (t *tailingSystemd) ended() (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped, t.err
}

// TestAgentStreamsUntilTheHubCloses drives the agent's whole streaming path
// against a real HTTP hub: it opens the stream as a request body that stays
// open, the hub reads the lines as they are written, and the hub answering
// is what stops the tail and produces the one result the command owes.
func TestAgentStreamsUntilTheHubCloses(t *testing.T) {
	var mu sync.Mutex
	var received strings.Builder
	// bothLines fires once the hub holds both canned lines, so the hub never
	// closes the stream between two reads of them.
	bothLines := make(chan struct{})
	var closeOnce sync.Once
	// closeStream is the hub deciding the stream is over -- the last watcher
	// went away -- while the agent is still writing.
	closeStream := make(chan struct{})

	results := make(chan model.CommandResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/agent/streams/"):
			if got := r.URL.Path; got != "/api/agent/streams/stream-1" {
				t.Errorf("stream path = %q, want /api/agent/streams/stream-1", got)
			}
			buf := make([]byte, 512)
			for {
				n, err := r.Body.Read(buf)
				if n > 0 {
					mu.Lock()
					received.Write(buf[:n])
					both := strings.HasPrefix(received.String(), "line one\nline two\n")
					mu.Unlock()
					if both {
						closeOnce.Do(func() { close(bothLines) })
					}
				}
				if err != nil {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				select {
				case <-closeStream:
					// The hub ending a stream while the host is still
					// writing: it answers and closes the connection, which
					// is what makes the host's next write fail.
					w.Header().Set("Connection", "close")
					w.WriteHeader(http.StatusNoContent)
					return
				default:
				}
			}
		case r.URL.Path == "/api/agent/results":
			var res model.CommandResult
			if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
				t.Errorf("decode result: %v", err)
			}
			results <- res
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	hub := &hubClient{
		http:   server.Client(),
		base:   server.URL,
		token:  "host-token",
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	systemd := &tailingSystemd{lines: []string{"line one\n", "line two\n"}}
	collectors := Collectors{Systemd: systemd, Streams: newHubStreams(hub)}

	cmd := model.Command{ID: "cmd-1", Kind: model.StreamUnitLogs, Target: "nginx.service", StreamID: "stream-1"}
	done := make(chan model.CommandResult, 1)
	go func() { done <- Execute(context.Background(), collectors, cmd, nil) }()

	select {
	case <-bothLines:
	case <-time.After(10 * time.Second):
		t.Fatal("both lines did not reach the hub; the stream was buffered rather than sent")
	}

	close(closeStream)
	var result model.CommandResult
	select {
	case result = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the tail did not stop when the hub closed the stream")
	}

	if stopped, err := systemd.ended(); !stopped {
		t.Error("the follow was still running after the hub closed the stream")
	} else if err == nil {
		t.Error("the follow ended without a failed write; the hub's close never reached it")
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
	if !strings.HasPrefix(got, "line one\nline two\n") {
		t.Errorf("the hub received %q, want it to start with both canned lines", got)
	}
}

// TestExecuteStreamWithoutAnOpener covers an agent that cannot stream at all:
// the command is refused with a result saying so, never with silence, since
// somebody is waiting on a stream that will now carry nothing.
func TestExecuteStreamWithoutAnOpener(t *testing.T) {
	tests := []struct {
		name string
		cmd  model.Command
		c    Collectors
		want string
	}{
		{
			name: "no stream opener",
			cmd:  model.Command{ID: "c1", Kind: model.StreamUnitLogs, Target: "nginx.service", StreamID: "s1"},
			c:    Collectors{Systemd: &tailingSystemd{}},
			want: "streaming is not available",
		},
		{
			name: "no stream id",
			cmd:  model.Command{ID: "c2", Kind: model.StreamUnitLogs, Target: "nginx.service"},
			c:    Collectors{Systemd: &tailingSystemd{}, Streams: nopOpener{}},
			want: "no stream in the command",
		},
		{
			name: "no systemd",
			cmd:  model.Command{ID: "c3", Kind: model.StreamUnitLogs, Target: "nginx.service", StreamID: "s1"},
			c:    Collectors{Streams: nopOpener{}},
			want: "systemd not available",
		},
		{
			name: "no docker",
			cmd:  model.Command{ID: "c4", Kind: model.StreamContainerLogs, Target: "app", StreamID: "s1"},
			c:    Collectors{Streams: nopOpener{}},
			want: "docker not available",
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
		})
	}
}

// nopOpener is a StreamOpener whose stream swallows everything, for the cases
// above that never get as far as writing to it.
type nopOpener struct{}

func (nopOpener) Open(context.Context, string) (io.WriteCloser, error) {
	return nopWriteCloser{}, nil
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }

// silentSystemd is a SystemdCollector whose Tail writes nothing at all,
// which is what following a quiet unit looks like. It ends only when its
// context does.
type silentSystemd struct {
	tailingSystemd
}

func (s *silentSystemd) Tail(ctx context.Context, _ string, _ int, _, _ string, _ io.Writer) error {
	<-ctx.Done()
	s.stop()
	return ctx.Err()
}

// TestAgentStreamStopsAQuietTail covers the case a write alone cannot: a unit
// with nothing to say gives the follow nothing to fail on, so the agent
// writes nothing at intervals instead, and the hub's answer to that is what
// ends it.
func TestAgentStreamStopsAQuietTail(t *testing.T) {
	closeStream := make(chan struct{})
	var closeOnce sync.Once
	opened := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agent/results" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		closeOnce.Do(func() { close(opened) })
		go func() {
			io.Copy(io.Discard, r.Body) //nolint:errcheck // the body ends with the request
		}()
		<-closeStream
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	hub := &hubClient{
		http:   server.Client(),
		base:   server.URL,
		token:  "host-token",
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	systemd := &silentSystemd{}
	collectors := Collectors{Systemd: systemd, Streams: newHubStreams(hub)}

	cmd := model.Command{ID: "cmd-1", Kind: model.StreamUnitLogs, Target: "quiet.service", StreamID: "stream-1"}
	done := make(chan model.CommandResult, 1)
	go func() { done <- Execute(context.Background(), collectors, cmd, nil) }()

	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent never opened the stream")
	}
	close(closeStream)

	// Longer than one probe interval: the follow has written nothing, so the
	// probe is the only thing that can notice.
	select {
	case result := <-done:
		if !strings.Contains(result.Output, "the hub closed the stream") {
			t.Errorf("result output = %q, want it to say the hub closed the stream", result.Output)
		}
	case <-time.After(streamProbeInterval + 20*time.Second):
		t.Fatal("a tail with nothing to say never noticed the stream had ended")
	}
	if stopped, _ := systemd.ended(); !stopped {
		t.Error("the follow was still running")
	}
}
