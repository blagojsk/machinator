package sshmode

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/sshmode/sshtest"
)

func TestShellQuote(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "nginx.service", `'nginx.service'`},
		{"space", "a b", `'a b'`},
		{"quote", "it's", `'it'\''s'`},
		{"substitution", "$(rm -rf /)", `'$(rm -rf /)'`},
		{"semicolon", "a; rm -rf /", `'a; rm -rf /'`},
		{"empty", "", `''`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shellQuote(tt.in); got != tt.want {
				t.Errorf("shellQuote(%q) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

func TestShellCommand(t *testing.T) {
	got := shellCommand("journalctl", "-u", "nginx.service", "--since", "-30m")
	want := `'journalctl' '-u' 'nginx.service' '--since' '-30m'`
	if got != want {
		t.Errorf("shellCommand = %s, want %s", got, want)
	}
}

// TestRunnerArgumentsStaySeparate runs a command whose arguments carry every
// character a shell would otherwise read, and checks the remote end saw them
// as the words they were passed as. An exec request is one string on the
// wire, so this is the only thing standing between a unit name and the
// remote shell.
func TestRunnerArgumentsStaySeparate(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	r := runner{client: connect(t, f, "")}

	args := []string{"a b", "it's", "$(echo no)", "x; echo no", "*"}
	out, err := r.Run(t.Context(), "printf", "[%s]", args[0], args[1], args[2], args[3], args[4])
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "[a b][it's][$(echo no)][x; echo no][*]"
	if string(out) != want {
		t.Errorf("output = %q, want %q", out, want)
	}
}

func TestRunnerReportsFailure(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	r := runner{client: connect(t, f, "")}

	t.Run("a non-zero exit is an error", func(t *testing.T) {
		out, err := r.Run(t.Context(), "sh", "-c", "echo said something >&2; exit 3")
		if err == nil {
			t.Fatal("Run returned no error for an exit status of 3")
		}
		if !strings.Contains(string(out), "said something") {
			t.Errorf("output = %q, want the combined stderr", out)
		}
	})

	t.Run("a cancelled context stops the session", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := r.Run(ctx, "sleep", "30"); err == nil {
			t.Fatal("Run returned no error for a cancelled context")
		}
	})
}

// closerFunc adapts a func to io.Closer, so a test can hand boundedOpen
// something to close without a real session or connection.
type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// TestBoundedOpen is the case a review caught: neither ssh.Client.NewSession
// nor ssh.Client.Dial takes a context, so a peer that never answers a
// channel-open request would otherwise block runSession before its own
// ctx.Done select is ever reached. unblock stands in for the connection
// finally being torn down -- what a caller that gave up on this attempt does
// next -- and is closed once the subtest is done with it either way.
func TestBoundedOpen(t *testing.T) {
	tests := []struct {
		name    string
		hangs   bool
		wantErr bool
	}{
		{"an open that returns quickly succeeds", false, false},
		{"an open that never returns is bounded by ctx", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unblock := make(chan struct{})
			defer close(unblock)
			open := func() (io.Closer, error) {
				if tt.hangs {
					<-unblock
				}
				return closerFunc(func() error { return nil }), nil
			}

			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			started := time.Now()
			_, err := boundedOpen(ctx, open)
			if tt.wantErr && err == nil {
				t.Error("boundedOpen returned no error, want ctx's deadline to have ended it")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("boundedOpen: %v", err)
			}
			if tt.wantErr {
				if elapsed := time.Since(started); elapsed > time.Second {
					t.Errorf("boundedOpen took %v to give up, want it bounded by ctx", elapsed)
				}
			}
		})
	}
}
