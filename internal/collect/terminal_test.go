package collect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeInteractiveRunner is an InteractiveRunner that records what it was
// called with and copies in to out, so a test can see both that Open never
// hands it a caller-chosen program or argument and that the two ends of the
// pty it opens are actually wired together rather than dropped. Run is
// never exercised here; it exists only so the type also satisfies Runner,
// which is what Terminal.run is declared as and asserts up from.
type fakeInteractiveRunner struct {
	env  []string
	name string
	args []string
}

func (f *fakeInteractiveRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

func (f *fakeInteractiveRunner) Interactive(_ context.Context, env []string, in io.Reader, out io.Writer,
	name string, args ...string) error {
	f.env = env
	f.name = name
	f.args = append([]string(nil), args...)
	io.Copy(out, in) //nolint:errcheck // the fake always reports success; only that the copy happened is checked
	return nil
}

// TestTerminalOpenHostShell pins down the terminal's whole vocabulary for a
// host shell: script and its four arguments are the only thing that ever
// runs, unaffected by the screen size Open was given, and the size only
// ever adds COLUMNS and LINES to the env -- never zero, never negative,
// never anything a caller chose.
func TestTerminalOpenHostShell(t *testing.T) {
	tests := []struct {
		name    string
		columns int
		rows    int
		wantEnv []string
	}{
		{
			name:    "sized screen carries COLUMNS and LINES",
			columns: 120,
			rows:    30,
			wantEnv: []string{"TERM=dumb", "COLUMNS=120", "LINES=30"},
		},
		{
			name:    "zero size carries neither",
			columns: 0,
			rows:    0,
			wantEnv: []string{"TERM=dumb"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeInteractiveRunner{}
			term := NewTerminal(fake, nil)

			in := strings.NewReader("echo hi\n")
			var out bytes.Buffer
			if err := term.Open(context.Background(), "", tt.columns, tt.rows, in, &out); err != nil {
				t.Fatalf("Open() error = %v", err)
			}

			if fake.name != "script" {
				t.Errorf("name = %q, want %q", fake.name, "script")
			}
			wantArgs := []string{"-qfc", "/bin/sh", "/dev/null"}
			if !equalArgs(fake.args, wantArgs) {
				t.Errorf("args = %v, want %v", fake.args, wantArgs)
			}
			if !equalArgs(fake.env, tt.wantEnv) {
				t.Errorf("env = %v, want %v", fake.env, tt.wantEnv)
			}
			if out.String() != "echo hi\n" {
				t.Errorf("out = %q, want the bytes written to in to have reached it", out.String())
			}
		})
	}
}

// nonInteractiveRunner is a Runner that cannot hold a program's input and
// output open at once: it satisfies Runner but not InteractiveRunner, which
// is what Open must tell apart before it ever gets to choosing a program.
type nonInteractiveRunner struct{}

func (nonInteractiveRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

// TestTerminalOpenNoInteractiveRunner checks that a Runner which cannot hold
// both ends of a program open makes Open answer ErrNoTerminal, and that the
// answer is checked by errors.Is rather than a wrapped message a caller
// would have to string-match.
func TestTerminalOpenNoInteractiveRunner(t *testing.T) {
	term := NewTerminal(nonInteractiveRunner{}, nil)
	err := term.Open(context.Background(), "", 0, 0, strings.NewReader(""), &bytes.Buffer{})
	if !errors.Is(err, ErrNoTerminal) {
		t.Fatalf("err = %v, want ErrNoTerminal", err)
	}
}

// TestTerminalOpenContainer covers the two ways a container terminal is
// refused before anything is dialled: no Docker at all on this host, and a
// name model.ValidName rejects. "../evil" and "-flag" must fail exactly as
// any other invalid name does -- rejected, never sanitised -- which is the
// whole point of this case.
func TestTerminalOpenContainer(t *testing.T) {
	tests := []struct {
		name      string
		docker    *Docker
		container string
		wantErr   string // substring the error must contain; empty skips the check
		wantIs    error  // when set, errors.Is must also hold
	}{
		{
			name:      "no docker on this host",
			docker:    nil,
			container: "app",
			wantErr:   "docker",
		},
		{
			name:      "invalid name, path traversal",
			docker:    NewDocker(nil),
			container: "../evil",
			wantIs:    model.ErrInvalidName,
		},
		{
			name:      "invalid name, looks like a flag",
			docker:    NewDocker(nil),
			container: "-flag",
			wantIs:    model.ErrInvalidName,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			term := NewTerminal(nil, tt.docker)
			err := term.Open(context.Background(), tt.container, 0, 0, strings.NewReader(""), &bytes.Buffer{})
			if err == nil {
				t.Fatal("Open() error = nil, want an error")
			}
			if tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to mention %q", err, tt.wantErr)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("err = %v, want errors.Is(err, %v)", err, tt.wantIs)
			}
		})
	}
}

// syncBuffer is a bytes.Buffer guarded by a mutex, standing in for a hub's
// stream write below: Exec's own goroutine writes to it while the test
// goroutine reads it back to see what has arrived so far.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// waitFor polls cond until it reports true or deadline passes, failing with
// what -- naming the direction that never arrived -- instead of a bare
// sleep that either races the goroutines under test or wastes time padding
// for them.
func waitFor(t *testing.T, deadline time.Duration, cond func() bool, what string) {
	t.Helper()
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestDockerExecStreamsBothWays drives (*Docker).Exec against an httptest
// server built with newDockerWith, which also fills in the raw dialler
// attachExec needs -- so this exercises the hijacked-connection path
// itself, the one call in this package that never goes through its own
// http.Client, rather than a stub standing in for it. It checks the create
// request's body and that bytes travel both directions over the exec
// stream once the daemon "upgrades" the connection.
func TestDockerExecStreamsBothWays(t *testing.T) {
	var mu sync.Mutex
	var created execCreate
	var gotContentType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/containers/app/exec":
			mu.Lock()
			gotContentType = r.Header.Get("Content-Type")
			if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			mu.Unlock()
			w.Write([]byte(`{"Id":"exec-1"}`)) //nolint:errcheck // a failed write fails the test via the client's own error
		case r.Method == http.MethodPost && r.URL.Path == "/exec/exec-1/start":
			// Go's http.Server may already have buffered this small body into
			// the reader Hijack hands back; draining it through r.Body first
			// -- which accounts for it by Content-Length regardless of where
			// it is buffered -- keeps it from being read as the shell's own
			// input below.
			io.Copy(io.Discard, r.Body) //nolint:errcheck // draining only
			conn, bufrw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			defer conn.Close() //nolint:errcheck // the test ends the session by cancelling the client's context
			// Written by hand: once this reaches the wire there is no request
			// left to answer through w, only a raw stream, which is the one
			// thing attachExec is written to read on this path.
			bufrw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\n" +
				"Connection: Upgrade\r\nUpgrade: tcp\r\n\r\n") //nolint:errcheck // a failed write fails the test via the client's own error
			bufrw.Flush() //nolint:errcheck // as above
			bufrw.WriteString("banner\n")
			bufrw.Flush()
			scanner := bufio.NewScanner(bufrw)
			for scanner.Scan() {
				bufrw.WriteString(scanner.Text() + "\n")
				bufrw.Flush()
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	d := newDockerWith(srv.Client(), srv.URL)

	inR, inW := io.Pipe()
	t.Cleanup(func() { inW.Close() })
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- d.Exec(ctx, "app", 80, 24, inR, out)
	}()

	waitFor(t, 2*time.Second, func() bool {
		return strings.Contains(out.String(), "banner\n")
	}, "the banner the daemon writes before anything is typed (daemon to client)")

	if _, err := inW.Write([]byte("hello\n")); err != nil {
		t.Fatalf("write to in: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool {
		return strings.Contains(out.String(), "hello\n")
	}, "the line written to in, echoed back through out (client to daemon and back)")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Exec() error = %v, want nil once ctx ends the session", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Exec() did not return after ctx was cancelled")
	}

	mu.Lock()
	defer mu.Unlock()
	if gotContentType != "application/json" {
		t.Errorf("create Content-Type = %q, want application/json", gotContentType)
	}
	if !created.Tty || !created.AttachStdin {
		t.Errorf("create body = %+v, want Tty and AttachStdin true", created)
	}
	if !equalArgs(created.Cmd, []string{"/bin/sh"}) {
		t.Errorf("create Cmd = %v, want [/bin/sh]", created.Cmd)
	}
}

// TestDockerExecCreateFails checks that a non-2xx response from the create
// step comes back as an error straight away, rather than Exec going on to
// dial the exec/start endpoint for an id the daemon never created.
func TestDockerExecCreateFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	d := newDockerWith(srv.Client(), srv.URL)

	done := make(chan error, 1)
	go func() {
		done <- d.Exec(context.Background(), "app", 0, 0, strings.NewReader(""), &syncBuffer{})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Exec() error = nil, want an error for a non-2xx create response")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Exec() did not return after the create step answered 404; it hung instead of erroring")
	}
}
