package collect

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// streamingRunner is a StreamRunner that writes canned chunks, one at a time,
// and then blocks until the context is done — which is what `journalctl -f`
// does and what makes a follow's ending worth testing.
type streamingRunner struct {
	chunks []string

	mu    sync.Mutex
	args  []string
	after func() // run once every chunk has been written, for a test that wants to react
}

func (r *streamingRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("streamingRunner: only Stream is implemented")
}

func (r *streamingRunner) Stream(ctx context.Context, w io.Writer, name string, args ...string) error {
	r.mu.Lock()
	r.args = append([]string{name}, args...)
	r.mu.Unlock()
	for _, c := range r.chunks {
		if _, err := w.Write([]byte(c)); err != nil {
			return err
		}
	}
	if r.after != nil {
		r.after()
	}
	<-ctx.Done()
	return ctx.Err()
}

// arguments returns the command line the follow was run with.
func (r *streamingRunner) arguments() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.args...)
}

// collector gathers what a follow wrote, safely against the goroutine an
// exec or an SSH session would be copying from.
type collector struct {
	mu sync.Mutex
	b  strings.Builder
}

func (c *collector) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b.Write(p)
}

func (c *collector) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b.String()
}

// TestLineFilter covers what a follow reads through: a chunk boundary in the
// middle of a line is not a line, and a match keeps only what contains it.
func TestLineFilter(t *testing.T) {
	tests := []struct {
		name   string
		match  string
		writes []string
		flush  bool
		want   string
	}{
		{
			name:   "whole lines pass straight through",
			writes: []string{"one\n", "two\n"},
			want:   "one\ntwo\n",
		},
		{
			name:   "a line split across two chunks arrives once, whole",
			writes: []string{"half a ", "line\n"},
			want:   "half a line\n",
		},
		{
			name:   "an unterminated line is held back",
			writes: []string{"complete\n", "still going"},
			want:   "complete\n",
		},
		{
			name:   "and released by the flush that ends the stream",
			writes: []string{"complete\n", "still going"},
			flush:  true,
			want:   "complete\nstill going\n",
		},
		{
			name:   "a match keeps only the lines containing it, whatever the case",
			match:  "BOOM",
			writes: []string{"quiet\n", "a boom here\n", "quiet again\n"},
			want:   "a boom here\n",
		},
		{
			// A progress bar redrawing over itself never sends a newline;
			// what has piled up is passed on rather than held forever.
			name:   "a line that never ends is passed on once it is too long to hold",
			writes: []string{strings.Repeat("x", maxPartialLine+1)},
			want:   strings.Repeat("x", maxPartialLine+1) + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got strings.Builder
			f := NewLineFilter(&got, tt.match)
			for _, w := range tt.writes {
				if n, err := f.Write([]byte(w)); err != nil || n != len(w) {
					t.Fatalf("Write(%q) = %d, %v; want %d, nil", w, n, err, len(w))
				}
			}
			if tt.flush {
				if err := f.Flush(); err != nil {
					t.Fatalf("Flush: %v", err)
				}
			}
			if got.String() != tt.want {
				t.Errorf("wrote %q, want %q", got.String(), tt.want)
			}
		})
	}
}

// TestSystemdTail covers the follow: the journalctl command line it builds,
// the lines it writes as they arrive, and its ending when the context does.
func TestSystemdTail(t *testing.T) {
	r := &streamingRunner{chunks: []string{"first line\n", "second line\n"}}
	s := NewSystemd(r)
	out := &collector{}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	r.after = cancel
	go func() { done <- s.Tail(ctx, "nginx.service", 20, LogOptions{Since: "30m"}, out) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Tail: %v, want nil once the context ended it", err)
		}
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("Tail did not return when its context was cancelled")
	}

	if got := out.String(); got != "first line\nsecond line\n" {
		t.Errorf("wrote %q, want both lines", got)
	}
	args := strings.Join(r.arguments(), " ")
	for _, want := range []string{"journalctl", "-u nginx.service", "-f", "--since -30m", "-n 20", "-o short-iso"} {
		if !strings.Contains(args, want) {
			t.Errorf("command line %q is missing %q", args, want)
		}
	}
}

// TestSystemdTailWithoutAStreamingRunner covers the seam's own absence: a
// Runner that cannot follow says so rather than pretending there is nothing
// to see.
func TestSystemdTailWithoutAStreamingRunner(t *testing.T) {
	s := NewSystemd(&fakeRunner{resp: map[string]fakeResp{}})
	err := s.Tail(context.Background(), "nginx.service", 10, LogOptions{}, &collector{})
	if !errors.Is(err, ErrNoStreaming) {
		t.Errorf("err = %v, want ErrNoStreaming", err)
	}
}

// TestSystemdTailInvalidName covers the rule every command target is under:
// a name that fails model.ValidName is refused before anything runs.
func TestSystemdTailInvalidName(t *testing.T) {
	r := &streamingRunner{}
	s := NewSystemd(r)
	if err := s.Tail(context.Background(), "nginx.service; rm -rf /", 10, LogOptions{}, &collector{}); err == nil {
		t.Fatal("Tail accepted a name model.ValidName refuses")
	}
	if len(r.arguments()) != 0 {
		t.Errorf("the runner was reached with %v; nothing should have run", r.arguments())
	}
}

// dockerFrame renders one multiplexed log frame, the shape a container
// without a TTY has its output wrapped in.
func dockerFrame(stream byte, payload string) []byte {
	out := make([]byte, dockerFrameHeader+len(payload))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:8], uint32(len(payload)))
	copy(out[dockerFrameHeader:], payload)
	return out
}

// TestDockerTail covers the container half of the same follow: the query it
// asks Docker for, and the frames it de-multiplexes as they arrive rather
// than after the response is over.
func TestDockerTail(t *testing.T) {
	tests := []struct {
		name  string
		match string
		write func(w http.ResponseWriter)
		want  string
	}{
		{
			name: "a multiplexed stream is de-framed as it arrives",
			write: func(w http.ResponseWriter) {
				w.Write(dockerFrame(1, "out one\n")) //nolint:errcheck // an httptest handler's writes do not fail
				w.(http.Flusher).Flush()
				w.Write(dockerFrame(2, "err two\n")) //nolint:errcheck // as above
				w.(http.Flusher).Flush()
			},
			want: "out one\nerr two\n",
		},
		{
			name: "a TTY container's raw output is passed through",
			write: func(w http.ResponseWriter) {
				w.Write([]byte("raw and unframed\n")) //nolint:errcheck // as above
				w.(http.Flusher).Flush()
			},
			want: "raw and unframed\n",
		},
		{
			name:  "a match keeps only the lines containing it",
			match: "keep",
			write: func(w http.ResponseWriter) {
				w.Write(dockerFrame(1, "drop this\nkeep this\ndrop that\n")) //nolint:errcheck // as above
				w.(http.Flusher).Flush()
			},
			want: "keep this\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var path string
			released := make(chan struct{})
			d := newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.RequestURI()
				tt.write(w)
				<-r.Context().Done() // a follow ends when the caller lets go, never on its own
				close(released)
			})

			out := &collector{}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- d.Tail(ctx, "app", 50, LogOptions{Match: tt.match}, out) }()

			deadline := time.Now().Add(3 * time.Second)
			for out.String() != tt.want && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if got := out.String(); got != tt.want {
				t.Errorf("wrote %q, want %q", got, tt.want)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("Tail did not return when its context was cancelled")
			}
			<-released

			for _, want := range []string{"follow=1", "stdout=1", "stderr=1", "tail=50"} {
				if !strings.Contains(path, want) {
					t.Errorf("request %q is missing %q", path, want)
				}
			}
		})
	}
}
