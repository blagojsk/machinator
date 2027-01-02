package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// mustRun runs a command that has to succeed and returns what it printed.
func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	code, stdout, stderr := runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("%q: exit %d, stderr: %s", args, code, stderr)
	}
	return stdout
}

func TestHostAddCheck(t *testing.T) {
	dsn := storetest.DSN(t)
	t.Setenv("MACHINATOR_HUB_HOSTED", "1")
	db := []string{"--database-url", dsn}
	mustRun(t, append([]string{"org", "add", "acme"}, db...)...)
	mustRun(t, append([]string{"org", "add", "full"}, db...)...)
	mustRun(t, append([]string{"host", "add", "web-1", "--org", "acme"}, db...)...)
	mustRun(t, append([]string{"host", "add", "web-1", "--org", "full"}, db...)...)
	mustRun(t, append([]string{"host", "add", "web-2", "--org", "full"}, db...)...)

	_, _, addTaken := runCLI(t, append([]string{"host", "add", "web-1", "--org", "acme"}, db...)...)
	_, _, addFull := runCLI(t, append([]string{"host", "add", "web-3", "--org", "full"}, db...)...)
	if !strings.Contains(addFull, "plan limit reached") {
		t.Fatalf("the plan is not full: %s", addFull)
	}

	tests := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"a free name", []string{"web-3", "--org", "acme"}, exitOK, "host web-3 can be added to acme\n", ""},
		{"a taken name", []string{"web-1", "--org", "acme"}, exitError, "", `host "web-1" already exists`},
		{"a taken name, as host add says it", []string{"web-1", "--org", "acme"}, exitError, "", addTaken},
		{"a full plan", []string{"web-3", "--org", "full"}, exitError, "", addFull},
		{"an organization that is not there", []string{"web-3", "--org", "nobody"}, exitError, "", "nobody"},
		{"with --ssh", []string{"web-3", "--org", "acme", "--ssh", "a@b", "--key", "k"}, exitUsage, "", "--check"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := mustRun(t, append([]string{"host", "list"}, db...)...)
			args := append([]string{"host", "add", "--check"}, tt.args...)
			code, stdout, stderr := runCLI(t, append(args, db...)...)
			if code != tt.code || stdout != tt.stdout || !strings.Contains(stderr, tt.stderr) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			if strings.Contains(stdout+stderr, "token:") {
				t.Errorf("a token was printed: %s", stdout)
			}
			if after := mustRun(t, append([]string{"host", "list"}, db...)...); after != before {
				t.Errorf("host list changed:\n%s\n%s", before, after)
			}
		})
	}
}

func TestHostRotate(t *testing.T) {
	dsn := storetest.DSN(t)
	t.Setenv("USER", "owner")
	db := []string{"--database-url", dsn}
	mustRun(t, append([]string{"org", "add", "acme"}, db...)...)
	mustRun(t, append([]string{"org", "add", "other"}, db...)...)
	old := secretOf(t, mustRun(t, append([]string{"host", "add", "web-1", "--org", "acme"}, db...)...))
	mustRun(t, append([]string{"host", "add", "theirs", "--org", "other"}, db...)...)
	key := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(key, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, append([]string{"host", "add", "gw-1", "--org", "acme", "--ssh", "a@192.0.2.1", "--key", key}, db...)...)

	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() }) //nolint:errcheck // the test is over
	before, err := st.HostByToken(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	actions := func(org string) []string {
		t.Helper()
		out := mustRun(t, append([]string{"events", "export", "--org", org, "--format", "csv"}, db...)...)
		var rows []string
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "rotated the token") {
				rows = append(rows, line)
			}
		}
		return rows
	}

	refusals := []struct {
		name, host, want string
	}{
		{"an unknown host", "nope", `host "nope" not found`},
		{"another organization's host", "theirs", `host "theirs" not found`},
		{"an SSH host", "gw-1", `host "gw-1" is reached over SSH and has no token`},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, append([]string{"host", "rotate", tt.host, "--org", "acme"}, db...)...)
			if code != exitError || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			if rows := append(actions("acme"), actions("other")...); len(rows) != 0 {
				t.Errorf("a refused rotation left an event: %q", rows)
			}
			if _, err := st.HostByToken(context.Background(), old); err != nil {
				t.Errorf("the token stopped working: %v", err)
			}
		})
	}

	t.Run("rotates", func(t *testing.T) {
		stdout := mustRun(t, append([]string{"host", "rotate", "web-1", "--org", "acme"}, db...)...)
		if !strings.HasPrefix(stdout, "host web-1 rotated in acme (id "+before.ID+")\ntoken: ") ||
			strings.Count(stdout, "token: ") != 1 {
			t.Fatalf("printed %q", stdout)
		}
		secret := secretOf(t, stdout)
		if secret == old {
			t.Fatal("the token did not change")
		}
		if _, err := st.HostByToken(context.Background(), old); err == nil {
			t.Error("the old token still works")
		}
		after, err := st.HostByToken(context.Background(), secret)
		if err != nil || after.ID != before.ID {
			t.Errorf("the new token answers %q, %v; want host %s", after.ID, err, before.ID)
		}
		rows := actions("acme")
		if len(rows) != 1 || !strings.Contains(rows[0], Program+" (owner)") ||
			!strings.Contains(rows[0], "rotated the token of host web-1") {
			t.Fatalf("events = %q", rows)
		}
		all := mustRun(t, append([]string{"events", "export", "--org", "acme", "--format", "jsonl"}, db...)...)
		for _, token := range []string{secret, old} {
			sum := sha256.Sum256([]byte(token))
			if strings.Contains(all, token) || strings.Contains(all, hex.EncodeToString(sum[:])) {
				t.Error("an event holds a token or its hash")
			}
		}
		if !strings.Contains(all, before.ID) {
			t.Errorf("the event is not on the host:\n%s", all)
		}
	})
}
