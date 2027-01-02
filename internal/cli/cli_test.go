package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/agent"
	"github.com/blagojsk/machinator/v2/internal/collect"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Every command that touches the database gets a real one: the CLI's job is
// wiring, and wiring is exactly what a fake store would stop testing.
//
// The update collector is swapped for one that reports nothing, so no test that starts an agent runs the real
// apt-check or reads and writes the real state directory.
func TestMain(m *testing.M) {
	startOSUpdates = func(context.Context, collect.OSUpdatesOptions) agent.OSUpdatesCollector {
		return fixedOSUpdates{}
	}
	os.Exit(storetest.Main(m))
}

// runCLI drives one command line the way main.go does, with buffers instead of
// the process's streams.
func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(context.Background(), args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

// hex32 is the shape of every secret the store issues: 16 random bytes.
var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// secretOf pulls the one-time secret out of what host add or token create
// printed, and fails the test if it does not look like one.
func secretOf(t *testing.T, stdout string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if rest, ok := strings.CutPrefix(line, "token: "); ok {
			if !hex32.MatchString(rest) {
				t.Fatalf("secret %q is not 32 hex characters", rest)
			}
			return rest
		}
	}
	t.Fatalf("no token line in output:\n%s", stdout)
	return ""
}

func TestVersionAndHelp(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"version", []string{"version"}, "machinator dev"},
		{"version flag", []string{"--version"}, "machinator dev"},
		{"help", []string{"help"}, "Usage:"},
		{"help flag", []string{"-h"}, "Usage:"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, tc.args...)
			if code != exitOK {
				t.Fatalf("exit %d, stderr: %s", code, stderr)
			}
			if !strings.Contains(stdout, tc.want) {
				t.Errorf("stdout %q does not contain %q", stdout, tc.want)
			}
		})
	}
}

func TestUsageNamesTheHostAndProxyCommands(t *testing.T) {
	tests := []struct {
		args []string
		want []string
	}{
		{[]string{"help"}, []string{
			"docker-proxy                 the read-only Docker proxy a watched host's agent reads through",
			"host add NAME --org ORG --check", "host rotate HOST --org ORG",
		}},
		{[]string{"host", "-h"}, []string{"host add NAME --org ORG --check", "host rotate HOST --org ORG"}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			_, stdout, _ := runCLI(t, tt.args...)
			for _, want := range tt.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("usage does not say %q:\n%s", want, stdout)
				}
			}
		})
	}
}

// TestProgramName is what makes the `mach` symlink work: usage and the
// version line follow whatever main set Program to, not a literal
// "machinator" baked into the messages.
func TestProgramName(t *testing.T) {
	old := Program
	Program = "mach"
	defer func() { Program = old }()

	code, stdout, stderr := runCLI(t, "help")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "Usage:") || !strings.Contains(stdout, "mach hub") {
		t.Errorf("usage does not follow Program:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "hub", "-h")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stderr, "Usage: mach hub") {
		t.Errorf("command usage does not follow Program:\n%s", stderr)
	}

	code, stdout, stderr = runCLI(t, "version")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "mach dev") {
		t.Errorf("version does not follow Program: %q", stdout)
	}
}

// Every command answers -h with its own usage and exit 0: asking is not a
// mistake, so it is not exit 2.
func TestCommandHelp(t *testing.T) {
	for _, args := range [][]string{
		{"hub", "-h"},
		{"agent", "-h"},
		{"host", "add", "-h"},
		{"token", "create", "-h"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, _, stderr := runCLI(t, args...)
			if code != exitOK {
				t.Fatalf("exit %d, want 0; stderr: %s", code, stderr)
			}
			if !strings.Contains(stderr, "Usage: machinator") {
				t.Errorf("stderr has no usage:\n%s", stderr)
			}
		})
	}
}

// TestHostTokenGroupUsage covers how `host` and `token` answer for
// themselves as a command group, distinct from a leaf command's own -h:
// -h, --help and help print the group's usage on stdout and exit 0, while a
// bare invocation or an unknown subcommand is a usage error on stderr.
func TestHostTokenGroupUsage(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"host -h", []string{"host", "-h"}, exitOK, "host add", ""},
		{"host -h lists ssh-trust", []string{"host", "-h"}, exitOK, "ssh-trust", ""},
		{"host --help", []string{"host", "--help"}, exitOK, "host add", ""},
		{"host help", []string{"host", "help"}, exitOK, "host add", ""},
		{"host help lists ssh-trust", []string{"host", "help"}, exitOK, "ssh-trust", ""},
		{"token --help", []string{"token", "--help"}, exitOK, "token create", ""},
		{"host alone", []string{"host"}, exitUsage, "", "Usage: machinator host"},
		{"host bogus", []string{"host", "bogus"}, exitUsage, "", "not a host subcommand"},
		{"token alone", []string{"token"}, exitUsage, "", "Usage: machinator token"},
		{"status-page --help", []string{"status-page", "--help"}, exitOK, "status-page add", ""},
		{"status-page alone", []string{"status-page"}, exitUsage, "", "Usage: machinator status-page"},
		{"status-page bogus", []string{"status-page", "bogus"}, exitUsage, "", "not a status-page subcommand"},
		{"rule --help", []string{"rule", "--help"}, exitOK, "rule add", ""},
		{"rule alone", []string{"rule"}, exitUsage, "", "Usage: machinator rule"},
		{"rule bogus", []string{"rule", "bogus"}, exitUsage, "", "not a rule subcommand"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stdout: %s stderr: %s", code, tc.wantCode, stdout, stderr)
			}
			if tc.wantStdout != "" && !strings.Contains(stdout, tc.wantStdout) {
				t.Errorf("stdout %q does not contain %q", stdout, tc.wantStdout)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Errorf("stderr %q does not contain %q", stderr, tc.wantStderr)
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	// A variable set in the developer's shell would otherwise answer the flag
	// these cases are meant to be missing.
	t.Setenv("MACHINATOR_DATABASE_URL", "")
	t.Setenv("MACHINATOR_HUB_URL", "")
	t.Setenv("MACHINATOR_AGENT_TOKEN", "")

	tests := []struct {
		name string
		args []string
		want string // a fragment of the message on stderr
	}{
		{"no arguments", nil, "no command given"},
		{"unknown command", []string{"frobnicate"}, "is not a machinator command"},
		{"hub takes a subcommand argument", []string{"hub", "host"}, "hub takes flags only"},
		{"app remove without project", []string{"app", "remove", "x", "--env", "production"},
			"--project and --env are required"},
		{"app remove without env", []string{"app", "remove", "x", "--project", "shop"}, "--project and --env are required"},
		{"env remove without project", []string{"env", "remove", "x"}, "--project is required"},
		{"what follows -- is no flag", []string{"host", "list", "--", "--database-url"},
			`unexpected argument "--database-url"`},
		{"unknown host subcommand", []string{"host", "frobnicate"}, "is not a host subcommand"},
		{"hub without database", []string{"hub"}, "--database-url is required"},
		{"host list without database", []string{"host", "list"}, "--database-url is required"},
		{"host add without name", []string{"host", "add"}, "exactly one host name"},
		{"host add with two names", []string{"host", "add", "a", "b"}, "exactly one host name"},
		{"host add --key without --ssh",
			[]string{"host", "add", "x", "--key", "irrelevant"}, "--key is for an SSH host"},
		{"host add with a bad --ssh target",
			[]string{"host", "add", "x", "--ssh", "notatarget", "--key", "irrelevant"}, "expected user@host"},
		{"token create without name", []string{"token", "create"}, "--name is required"},
		{"token create with a bad scope", []string{"token", "create", "--name", "x", "--scopes", "read,root"}, "unknown scope"},
		{"token revoke with a bad id", []string{"token", "revoke", "seven"}, "is not a token id"},
		{"agent without hub", []string{"agent"}, "--hub is required"},
		{"agent without token", []string{"agent", "--hub", "http://127.0.0.1:8080"}, "--token is required"},
		{"agent with a bad --units glob",
			[]string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t", "--units", "nginx.service,app-["}, "app-["},
		{"agent with a --timers name that is no timer",
			[]string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t", "--timers", "shop-backup=26h"},
			"shop-backup=26h"},
		{"agent with a bad --timers maxage",
			[]string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t", "--timers", "a.timer=soon"}, "a.timer=soon"},
		{"hub with a zero --security-updates-max",
			[]string{"hub", "--database-url", "postgres://x/y", "--security-updates-max", "0s"}, "--security-updates-max: 0s"},
		{"hub with a negative --reboot-max",
			[]string{"hub", "--database-url", "postgres://x/y", "--reboot-max", "-1h"}, "--reboot-max: -1h0m0s"},
		{"a malformed application unit",
			[]string{"hub", "--database-url", "postgres://x/y", "--app-units", "shop-[.service"}, `--app-units: unit glob "shop-[.service"`},
		{"an application unit that is no service",
			[]string{"hub", "--database-url", "postgres://x/y", "--app-units", "shop-*,shop-api"},
			`--app-units: unit glob "shop-api" must end in .service or *`},
		{"hub with a --security-updates-max that is no duration",
			[]string{"hub", "--database-url", "postgres://x/y", "--security-updates-max", "soon"}, "soon"},
		{"agent with a --certs address without a port",
			[]string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t", "--certs", "shop.example.com@127.0.0.1"},
			"shop.example.com@127.0.0.1"},
		{"agent with a --certs name listed twice",
			[]string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t", "--certs", "a.example.net,a.example.net"},
			"listed twice"},
		{"hub with a --cert-warn that is no duration",
			[]string{"hub", "--database-url", "postgres://x/y", "--cert-warn", "soon"}, "cert-warn"},
		{"unknown flag", []string{"hub", "--frobnicate"}, "not defined"},
		{"bad log level", []string{"hub", "--database-url", "postgres://x/y", "--log-level", "loud"}, "unknown log level"},
		{"status-page add without slug", []string{"status-page", "add", "--title", "x"}, "--slug is required"},
		{"status-page add without title", []string{"status-page", "add", "--slug", "x"}, "--title is required"},
		{"status-page add with a bad check id",
			[]string{"status-page", "add", "--slug", "x", "--title", "x", "--checks", "one"}, "is not a check id"},
		{"status-page remove with a bad id", []string{"status-page", "remove", "seven"}, "is not a status page id"},
		{"rule add without name", []string{"rule", "add", "--metric", "cpu_percent", "--op", "gt"}, "--name is required"},
		{"rule add without metric", []string{"rule", "add", "--name", "x", "--op", "gt"}, "--metric is required"},
		{"rule add without op", []string{"rule", "add", "--name", "x", "--metric", "cpu_percent"}, "--op is required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, tc.args...)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d; stdout: %s stderr: %s", code, exitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr does not mention %q:\n%s", tc.want, stderr)
			}
		})
	}
}

func TestHostCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	// A fresh database has exactly one organization, so --org may be left out.
	code, stdout, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "host web-1 added to default (id ") {
		t.Errorf("host add printed:\n%s", stdout)
	}
	secret := secretOf(t, stdout)

	code, stdout, stderr = runCLI(t, "host", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "NAME") || !strings.Contains(stdout, "web-1") {
		t.Errorf("host list printed:\n%s", stdout)
	}
	if !strings.Contains(stdout, "never") {
		t.Errorf("a host that has not reported should read never:\n%s", stdout)
	}
	if strings.Contains(stdout, secret) {
		t.Error("host list printed the secret; it is shown once, at creation")
	}

	// Removal takes what list printed: the name here, and an id would resolve
	// through the same two lookups.
	code, stdout, stderr = runCLI(t, "host", "remove", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host remove: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "removed web-1" {
		t.Errorf("host remove printed %q", got)
	}

	code, stdout, _ = runCLI(t, "host", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "web-1") {
		t.Errorf("host list still shows the removed host:\n%s", stdout)
	}

	// A host that is not there is a failure while running, not a mistake in
	// the invocation.
	code, _, stderr = runCLI(t, "host", "remove", "web-1", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("removing a missing host: exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, `no host "web-1"`) {
		t.Errorf("stderr: %s", stderr)
	}
}

// modeOf reads the MODE column of the host list row whose name is name. The
// columns are NAME, ORG, ID, MODE, ONLINE, LAST SEEN.
func modeOf(t *testing.T, table, name string) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == name {
			return fields[3]
		}
	}
	t.Fatalf("no row for %q in:\n%s", name, table)
	return ""
}

// TestHostAddSSHHost covers `host add --ssh` registering a host with no
// token to print, and the port a target with none of its own gets.
func TestHostAddSSHHost(t *testing.T) {
	dsn := storetest.DSN(t)
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("test key material"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	code, stdout, stderr := runCLI(t, "host", "add", "gw-1", "--ssh", "deploy@10.0.0.5:2222", "--key", keyPath,
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if strings.Contains(stdout, "token:") {
		t.Errorf("host add --ssh printed a token:\n%s", stdout)
	}
	if !strings.Contains(stdout, "gw-1 added to default (id ") {
		t.Errorf("stdout does not name the org and id:\n%s", stdout)
	}
	if !strings.Contains(stdout, "deploy@10.0.0.5:2222") {
		t.Errorf("stdout does not name the target:\n%s", stdout)
	}
	if !strings.Contains(stdout, "pinned") {
		t.Errorf("stdout does not say the host key is pinned on first connection:\n%s", stdout)
	}

	t.Run("a target with no port defaults to 22", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "host", "add", "gw-2", "--ssh", "deploy@10.0.0.6", "--key", keyPath,
			"--database-url", dsn)
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "deploy@10.0.0.6:22") {
			t.Errorf("stdout does not show the default port:\n%s", stdout)
		}
	})
}

// TestHostAddSSHMissingKey covers --key naming a file the hub cannot read: a
// failure while running the command, not a mistake in the invocation.
func TestHostAddSSHMissingKey(t *testing.T) {
	code, _, stderr := runCLI(t, "host", "add", "gw-1", "--ssh", "a@b", "--key", "/no/such/key")
	if code != exitError {
		t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "--key") {
		t.Errorf("stderr does not mention --key:\n%s", stderr)
	}
}

// TestHostListShowsMode covers host list's MODE column telling an agent host
// from one the hub reaches over SSH.
func TestHostListShowsMode(t *testing.T) {
	dsn := storetest.DSN(t)
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("test key material"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", "gw-1", "--ssh", "deploy@10.0.0.5", "--key", keyPath,
		"--database-url", dsn); code != exitOK {
		t.Fatalf("host add --ssh: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "host", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "MODE") {
		t.Errorf("host list has no MODE column:\n%s", stdout)
	}
	if got := modeOf(t, stdout, "web-1"); got != "agent" {
		t.Errorf("web-1 mode = %q, want %q", got, "agent")
	}
	if got := modeOf(t, stdout, "gw-1"); got != "ssh" {
		t.Errorf("gw-1 mode = %q, want %q", got, "ssh")
	}
}

// TestHostSSHTrust covers `host ssh-trust` clearing a pinned key, refusing an
// agent host, and refusing a name that resolves to nothing.
func TestHostSSHTrust(t *testing.T) {
	dsn := storetest.DSN(t)
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("test key material"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if code, _, stderr := runCLI(t, "host", "add", "gw-1", "--ssh", "deploy@10.0.0.5:2222", "--key", keyPath,
		"--database-url", dsn); code != exitOK {
		t.Fatalf("host add --ssh: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "host", "ssh-trust", "gw-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host ssh-trust: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "gw-1") {
		t.Errorf("host ssh-trust printed:\n%s", stdout)
	}

	t.Run("an agent host is refused", func(t *testing.T) {
		code, _, stderr := runCLI(t, "host", "ssh-trust", "web-1", "--database-url", dsn)
		if code != exitError {
			t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr)
		}
		if !strings.Contains(stderr, "web-1") {
			t.Errorf("stderr: %s", stderr)
		}
	})

	t.Run("an unknown host is refused", func(t *testing.T) {
		code, _, stderr := runCLI(t, "host", "ssh-trust", "nope", "--database-url", dsn)
		if code != exitError {
			t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr)
		}
		if !strings.Contains(stderr, `no host "nope"`) {
			t.Errorf("stderr: %s", stderr)
		}
	})
}

// The database flag may come before or after the positional: parseArgs keeps
// parsing after the first non-flag argument.
func TestFlagsAndPositionalsInterleave(t *testing.T) {
	dsn := storetest.DSN(t)
	code, stdout, stderr := runCLI(t, "host", "add", "--database-url", dsn, "web-2")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "host web-2 added") {
		t.Errorf("stdout:\n%s", stdout)
	}
	code, stdout, stderr = runCLI(t, "host", "remove", "web-2", "--database-url", dsn)
	if code != exitOK || !strings.Contains(stdout, "removed web-2") {
		t.Fatalf("exit %d, stdout: %s stderr: %s", code, stdout, stderr)
	}
}

func TestTokenCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	code, stdout, stderr := runCLI(t, "token", "create", "--name", "claude", "--scopes", "read,act", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "token claude created in default (id ") {
		t.Errorf("token create printed:\n%s", stdout)
	}
	secretOf(t, stdout)

	code, stdout, stderr = runCLI(t, "token", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("token list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "claude") || !strings.Contains(stdout, "read,act") {
		t.Errorf("token list printed:\n%s", stdout)
	}

	id := idOf(t, stdout, "claude")
	code, stdout, stderr = runCLI(t, "token", "revoke", id, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("token revoke: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "revoked "+id {
		t.Errorf("token revoke printed %q", got)
	}

	// Revoking marks the row; it does not delete it. The audit trail keeps
	// the name, and the list keeps the row -- with its REVOKED column filled
	// in rather than "never".
	code, stdout, _ = runCLI(t, "token", "list", "--database-url", dsn)
	if code != exitOK || !strings.Contains(stdout, "claude") {
		t.Errorf("token list no longer shows the revoked token:\n%s", stdout)
	}
	if revokedOf(t, stdout, "claude") == "never" {
		t.Errorf("token list shows \"claude\" as never revoked:\n%s", stdout)
	}
}

func TestTokenExpiryAndRotate(t *testing.T) {
	dsn := storetest.DSN(t)

	t.Run("--expires sets a future EXPIRES rather than never", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "token", "create", "--name", "short-lived", "--expires", "1h", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("token create --expires: exit %d, stderr: %s", code, stderr)
		}
		secretOf(t, stdout)

		code, stdout, _ = runCLI(t, "token", "list", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("token list: exit %d", code)
		}
		if got := expiresOf(t, stdout, "short-lived"); got == "never" {
			t.Errorf("token list shows EXPIRES = %q for a token created with --expires", got)
		}
	})

	t.Run("rotate replaces the secret and revokes the old id", func(t *testing.T) {
		code, _, stderr := runCLI(t, "token", "create", "--name", "rotatable", "--scopes", "read,act", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
		}

		code, stdout, stderr := runCLI(t, "token", "list", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("token list: exit %d, stderr: %s", code, stderr)
		}
		oldID := idOf(t, stdout, "rotatable")

		code, stdout, stderr = runCLI(t, "token", "rotate", oldID, "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("token rotate: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "rotatable") || !strings.Contains(stdout, "old id "+oldID+" revoked") {
			t.Errorf("token rotate printed:\n%s", stdout)
		}
		secretOf(t, stdout)

		code, stdout, _ = runCLI(t, "token", "list", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("token list: exit %d", code)
		}
		if revokedOf(t, stdout, "rotatable") == "never" {
			t.Errorf("the rotated-away id is not shown as revoked:\n%s", stdout)
		}
	})
}

// TestEventsExport is `mach events export`: opening the database directly,
// the way every management command does, and writing one organization's
// event log to stdout in both formats it promises.
func TestEventsExport(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	org, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	if _, err := st.Org(org.ID).AddEvent(ctx, model.Event{
		Kind: model.EventAction, Subject: "nginx.service", Message: "restarted by claude",
		Severity: model.Info, Actor: "claude",
	}); err != nil {
		t.Fatalf("AddEvent: %v", err)
	}

	t.Run("jsonl", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "events", "export", "--format", "jsonl", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("events export: exit %d, stderr: %s", code, stderr)
		}
		var ev model.Event
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &ev); err != nil {
			t.Fatalf("decode line: %v (%s)", err, stdout)
		}
		if ev.Actor != "claude" || ev.Subject != "nginx.service" {
			t.Errorf("event = %+v, want the one AddEvent wrote", ev)
		}
	})

	t.Run("csv", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "events", "export", "--format", "csv", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("events export: exit %d, stderr: %s", code, stderr)
		}
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		if len(lines) != 2 {
			t.Fatalf("csv export has %d lines, want a header and one row:\n%s", len(lines), stdout)
		}
		if lines[0] != "id,at,host_id,kind,subject,message,severity,actor" {
			t.Errorf("csv header = %q", lines[0])
		}
		if !strings.Contains(lines[1], "nginx.service") || !strings.Contains(lines[1], "claude") {
			t.Errorf("csv row = %q", lines[1])
		}
	})

	t.Run("bad format is a usage error", func(t *testing.T) {
		code, _, stderr := runCLI(t, "events", "export", "--format", "xml", "--database-url", dsn)
		if code != exitUsage || !strings.Contains(stderr, "--format") {
			t.Errorf("events export --format xml: exit %d, stderr %q", code, stderr)
		}
	})
}

func TestStatusPageCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	// Checks have no CLI of their own -- the API and MCP manage them -- so
	// the one this test points --checks at is seeded straight through the
	// store, the same way the fixture in every other package would. A fresh
	// database has exactly one organization (`default`), so it is the one
	// AddCheck and every status-page command below act in.
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	org, err := st.OrganizationByName(context.Background(), "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	check, err := st.Org(org.ID).AddCheck(context.Background(), model.Check{
		Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	checkID := strconv.FormatInt(check.ID, 10)

	// A fresh database has exactly one organization, so --org may be left out.
	code, stdout, stderr := runCLI(t, "status-page", "add", "--slug", "acme", "--title", "Acme Status",
		"--checks", checkID, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("status-page add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(strings.TrimSpace(stdout), "status page acme added to default (id ") {
		t.Errorf("status-page add printed %q", stdout)
	}

	code, stdout, stderr = runCLI(t, "status-page", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("status-page list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "acme") || !strings.Contains(stdout, "Acme Status") ||
		!strings.Contains(stdout, "default") || !strings.Contains(stdout, checkID) {
		t.Errorf("status-page list printed:\n%s", stdout)
	}
	id := idOf(t, stdout, "acme")

	code, stdout, stderr = runCLI(t, "status-page", "remove", id, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("status-page remove: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "removed acme" {
		t.Errorf("status-page remove printed %q", got)
	}

	code, stdout, _ = runCLI(t, "status-page", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "acme") {
		t.Errorf("status-page list still shows the removed page:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "status-page", "remove", id, "--database-url", dsn)
	if code != exitError {
		t.Fatalf("removing a missing page: exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "no status page "+id) {
		t.Errorf("stderr: %s", stderr)
	}
}

// TestRuleCommands drives `mach rule add|list|remove` against a real
// database, the same shape TestStatusPageCommands drives status-page in.
func TestRuleCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	// A fresh database has exactly one organization (`default`), which
	// --host below resolves the seeded host in.
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	org, err := st.OrganizationByName(context.Background(), "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	if _, _, err := st.Org(org.ID).AddHost(context.Background(), "web-1"); err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	code, stdout, stderr := runCLI(t, "rule", "add", "--name", "high-cpu", "--host", "web-1",
		"--metric", "cpu_percent", "--op", "gt", "--threshold", "90", "--for", "60", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("rule add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(strings.TrimSpace(stdout), "alert rule high-cpu added to default (id ") {
		t.Errorf("rule add printed %q", stdout)
	}

	code, stdout, stderr = runCLI(t, "rule", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("rule list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "high-cpu") || !strings.Contains(stdout, "web-1") ||
		!strings.Contains(stdout, "default") || !strings.Contains(stdout, "cpu_percent") {
		t.Errorf("rule list printed:\n%s", stdout)
	}
	id := idOf(t, stdout, "high-cpu")

	code, stdout, stderr = runCLI(t, "rule", "remove", id, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("rule remove: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "removed high-cpu" {
		t.Errorf("rule remove printed %q", got)
	}

	code, stdout, _ = runCLI(t, "rule", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "high-cpu") {
		t.Errorf("rule list still shows the removed rule:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "rule", "remove", id, "--database-url", dsn)
	if code != exitError {
		t.Fatalf("removing a missing rule: exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, `no alert rule "`+id+`"`) {
		t.Errorf("stderr: %s", stderr)
	}
}

// TestRuleAddEngineMetrics checks `rule add` refuses an engine metric, which an earlier release took, as it refuses
// an unknown one, and that a rule of that release is still listed and removed.
func TestRuleAddEngineMetrics(t *testing.T) {
	dsn := earlierDSN(t)
	for _, metric := range []string{"postgresql.connections_used_percent", "nginx.waiting", "nginx.requests", "load"} {
		t.Run(metric, func(t *testing.T) {
			code, _, stderr := runCLI(t, "rule", "add", "--name", "r-"+metric, "--metric", metric,
				"--op", "gt", "--threshold", "1", "--database-url", dsn)
			if want := `unknown metric "` + metric + `"`; code != exitError || !strings.Contains(stderr, want) {
				t.Errorf("exit %d, stderr %q; want %d saying %q", code, stderr, exitError, want)
			}
		})
	}
	t.Run("a stored one is listed and removed", func(t *testing.T) {
		id := ""
		code, stdout, stderr := runCLI(t, "rule", "list", "--database-url", dsn)
		if code != exitOK || !strings.Contains(stdout, "postgresql.connections_used_percent") {
			t.Fatalf("rule list: exit %d, %q, %s", code, stdout, stderr)
		}
		for line := range strings.Lines(stdout) {
			if strings.Contains(line, "postgresql.") {
				id = strings.Fields(line)[0]
			}
		}
		if code, _, stderr := runCLI(t, "rule", "remove", id, "--database-url", dsn); code != exitOK {
			t.Errorf("rule remove: exit %d, %s", code, stderr)
		}
	})
}

// TestRuleRemoveClearsFiredAlert checks that removing a rule while it is
// firing resolves the open alert directly: this command opens the database
// whether or not the hub is running, so unlike DELETE /api/alert-rules/{id}
// and delete_alert_rule there is no event pipeline for a rule_cleared to
// resolve it through. alert_rule_state and the open alert are set up here
// exactly as a running hub's own evaluator and notifier would have left
// them by the time the rule is firing.
func TestRuleRemoveClearsFiredAlert(t *testing.T) {
	ctx := context.Background()
	dsn := storetest.DSN(t)

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	org, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	orgStore := st.Org(org.ID)
	host, _, err := orgStore.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	rule, err := orgStore.AddAlertRule(ctx, model.AlertRule{
		Name: "high-cpu", HostID: host.ID, Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, Severity: model.Critical, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}
	if err := orgStore.SetAlertRuleState(ctx, rule.ID, host.ID, time.Now(), true); err != nil {
		t.Fatalf("SetAlertRuleState: %v", err)
	}
	key := model.EventRuleFired + "|" + host.ID + "|" + rule.Name
	if _, err := orgStore.OpenAlert(ctx, store.Alert{Key: key, Kind: model.EventRuleFired, HostID: host.ID, Subject: rule.Name}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	code, _, stderr := runCLI(t, "rule", "remove", rule.ID, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("rule remove: exit %d, stderr: %s", code, stderr)
	}

	st2, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st2.Close()
	open, err := st2.Org(org.ID).OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	for _, a := range open {
		if a.Subject == rule.Name {
			t.Fatalf("alert %+v is still open after rule remove, want it resolved", a)
		}
	}
}

// idOf reads the ID column of the token list row whose name is name. The
// columns are ID, ORG, NAME, SCOPES, CREATED, LAST USED, EXPIRES, REVOKED;
// status-page list's ID, ORG, SLUG, TITLE, ENABLED, CHECKS share the same
// first two, which is what lets this same helper find a status page by
// slug.
func idOf(t *testing.T, table, name string) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == name {
			return fields[0]
		}
	}
	t.Fatalf("no row for %q in:\n%s", name, table)
	return ""
}

// orgOf reads the ORG column of the host list row whose name is name. The
// columns are NAME, ORG, ID, ONLINE, LAST SEEN.
func orgOf(t *testing.T, table, name string) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == name {
			return fields[1]
		}
	}
	t.Fatalf("no row for %q in:\n%s", name, table)
	return ""
}

// columnGap is the gap tabwriter's own padding guarantees between two
// adjacent columns: at least two spaces, always, regardless of how wide either
// column's content is. A value's own text can hold a single embedded space --
// "just now", "5m ago" -- so splitting on every run of whitespace the way
// idOf and orgOf do would cut such a value in two; this splits on the column
// gap instead and leaves a multi-word value whole.
var columnGap = regexp.MustCompile(`\s{2,}`)

// revokedOf reads the REVOKED column -- token list's last -- of the row whose
// name is name.
func revokedOf(t *testing.T, table, name string) string {
	t.Helper()
	return tokenColumn(t, table, name, 1)
}

// expiresOf reads the EXPIRES column -- token list's second to last -- of the
// row whose name is name.
func expiresOf(t *testing.T, table, name string) string {
	t.Helper()
	return tokenColumn(t, table, name, 2)
}

// tokenColumn reads the row of a `token list` table whose NAME is name and
// returns the column fromEnd back from the last one.
func tokenColumn(t *testing.T, table, name string, fromEnd int) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		cols := columnGap.Split(strings.TrimRight(line, " "), -1)
		if len(cols) > 2 && cols[2] == name {
			return cols[len(cols)-fromEnd]
		}
	}
	t.Fatalf("no row for %q in:\n%s", name, table)
	return ""
}

func TestOrgCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	code, stdout, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "organization acme added (id ") {
		t.Errorf("org add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "org", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("org list: exit %d, stderr: %s", code, stderr)
	}
	// Migration 002 creates "default" on every fresh database; "acme" is the
	// one this test just added.
	if !strings.Contains(stdout, "default") || !strings.Contains(stdout, "acme") {
		t.Errorf("org list printed:\n%s", stdout)
	}
}

// TestHostAddWithOrg covers --org putting a host in a chosen organization
// rather than whichever one a bare `host add` would guess.
func TestHostAddWithOrg(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn); code != exitOK {
		t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "host", "add", "web-1", "--org", "acme", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "host web-1 added to acme (id ") {
		t.Errorf("host add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "host", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host list: exit %d, stderr: %s", code, stderr)
	}
	if got := orgOf(t, stdout, "web-1"); got != "acme" {
		t.Errorf("host list ORG column = %q, want %q:\n%s", got, "acme", stdout)
	}
}

// TestOrgFlagRequirement covers --org's one exception: it may be left out
// while the hub has exactly one organization, and is required once there is
// more than one.
func TestOrgFlagRequirement(t *testing.T) {
	t.Run("omitted with exactly one organization succeeds", func(t *testing.T) {
		dsn := storetest.DSN(t)
		code, stdout, stderr := runCLI(t, "host", "add", "solo", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("exit %d, stdout: %s stderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "added to default") {
			t.Errorf("stdout:\n%s", stdout)
		}
	})

	t.Run("omitted with two organizations is a usage error", func(t *testing.T) {
		dsn := storetest.DSN(t)
		if code, _, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn); code != exitOK {
			t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
		}
		code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn)
		if code != exitUsage {
			t.Fatalf("exit %d, want %d; stderr: %s", code, exitUsage, stderr)
		}
		if !strings.Contains(stderr, "--org is required") {
			t.Errorf("stderr: %s", stderr)
		}
	})
}

// TestUserAddCommand covers `user add` printing a generated password once,
// and printing none the second time it is asked for an email the hub
// already knows -- that call only adds a membership in another organization.
func TestUserAddCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "org", "add", "acme", "--database-url", dsn); code != exitOK {
		t.Fatalf("org add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "user", "add",
		"--org", "default", "--email", "a@example.com", "--name", "A", "--role", "admin", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("user add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "password: ") {
		t.Errorf("first user add did not print a password:\n%s", stdout)
	}
	if !strings.Contains(stdout, "a@example.com joined default as admin") {
		t.Errorf("user add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "user", "add",
		"--org", "acme", "--email", "a@example.com", "--name", "A", "--role", "viewer", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("user add: exit %d, stderr: %s", code, stderr)
	}
	if strings.Contains(stdout, "password: ") {
		t.Errorf("user add for an email the hub already knows printed a password:\n%s", stdout)
	}
	if !strings.Contains(stdout, "a@example.com joined acme as viewer") {
		t.Errorf("user add printed:\n%s", stdout)
	}
}

// TestAdminAddCommand covers `admin add` printing a generated password once.
func TestAdminAddCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	code, stdout, stderr := runCLI(t, "admin", "add", "--email", "root@example.com", "--name", "Root", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("admin add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "admin root@example.com added") {
		t.Errorf("admin add printed:\n%s", stdout)
	}
	if !strings.Contains(stdout, "password: ") {
		t.Errorf("admin add did not print a password:\n%s", stdout)
	}
}

// The environment sets a flag's default, so the flag wins when both are given
// and the variable wins over the built-in default.
func TestListenPrecedence(t *testing.T) {
	dsn := storetest.DSN(t)

	t.Run("flag beats the variable", func(t *testing.T) {
		// Port 1 is not bindable by an ordinary user: if the variable won, the
		// hub would fail to listen instead of reporting a different address.
		t.Setenv("MACHINATOR_HUB_LISTEN", "127.0.0.1:1")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
		if strings.HasSuffix(addr, ":1") {
			t.Errorf("listening on %s: the variable won", addr)
		}
		cancel()
		waitExit(t, done)
	})

	t.Run("variable beats the default", func(t *testing.T) {
		t.Setenv("MACHINATOR_HUB_LISTEN", "127.0.0.1:0")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn)
		if !strings.HasPrefix(addr, "127.0.0.1:") || strings.HasSuffix(addr, ":8080") {
			t.Errorf("listening on %s: the built-in default won", addr)
		}
		cancel()
		waitExit(t, done)
	})
}

func TestHubServes(t *testing.T) {
	dsn := storetest.DSN(t)

	// The token the requests below carry is created the way an operator creates
	// one, through the CLI.
	code, stdout, stderr := runCLI(t, "token", "create", "--name", "test", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
	}
	token := secretOf(t, stdout)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
	base := "http://" + addr

	t.Run("dashboard without a session redirects to sign-in", func(t *testing.T) {
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		resp, err := client.Get(base + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("GET /: status %d, want %d", resp.StatusCode, http.StatusSeeOther)
		}
		if loc := resp.Header.Get("Location"); loc != "/login" {
			t.Errorf("Location = %q, want /login", loc)
		}
	})

	t.Run("api answers a bearer token", func(t *testing.T) {
		resp := get(t, base+"/api/status", token)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("GET /api/status: status %d, body %s", resp.StatusCode, body)
		}
		var status model.Status
		if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		if status.Hosts != 0 {
			t.Errorf("hosts = %d on an empty hub", status.Hosts)
		}
	})

	t.Run("mcp refuses an anonymous request", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("POST /mcp: status %d, want 401", resp.StatusCode)
		}
	})

	// A signal cancels the context, and a hub that shut down cleanly exits 0.
	cancel()
	waitExit(t, done)
}

// TestHubStartupRoleCheck is the manual run in CLAUDE.md, automated: the
// fixture's own PostgreSQL role is postgres, a superuser, so a hub pointed at
// it refuses to start until MACHINATOR_HUB_ALLOW_BYPASSRLS=1 says the operator
// means it.
func TestHubStartupRoleCheck(t *testing.T) {
	dsn := storetest.DSN(t)

	t.Run("a superuser role is refused", func(t *testing.T) {
		code, _, stderr := runCLI(t, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
		if code != exitError {
			t.Fatalf("exit %d, want %d; stderr:\n%s", code, exitError, stderr)
		}
		if !strings.Contains(stderr, "MACHINATOR_HUB_ALLOW_BYPASSRLS") {
			t.Errorf("stderr = %q, want it to name the override", stderr)
		}
	})

	t.Run("the override lets it start", func(t *testing.T) {
		t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
		cancel()
		waitExit(t, done)
	})
}

// TestDashboardAllowExemptsStatusPages guards the seam between two
// capabilities that shipped independently: a status page is public and
// unauthenticated by design (the status-pages spec), so the operator's
// own MACHINATOR_HUB_DASHBOARD_ALLOW, which gates everything else behind "/",
// must never catch it too.
func TestDashboardAllowExemptsStatusPages(t *testing.T) {
	dsn := storetest.DSN(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 10.0.0.0/8 excludes the loopback address this test's own client connects
	// from, so every request below arrives from outside the allowlist.
	addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0",
		"--dashboard-allow", "10.0.0.0/8")
	base := "http://" + addr

	t.Run("the dashboard itself is refused", func(t *testing.T) {
		resp := get(t, base+"/", "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET /: status %d, want %d", resp.StatusCode, http.StatusForbidden)
		}
	})

	t.Run("a status page is reachable regardless", func(t *testing.T) {
		resp := get(t, base+"/status/unknown-slug", "")
		defer resp.Body.Close()
		// An unknown slug is a plain 404 from the handler; 403 is the one
		// answer that would mean the allowlist, not the handler, decided this.
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET /status/unknown-slug: status %d, want %d (never %d, the allowlist's own refusal)",
				resp.StatusCode, http.StatusNotFound, http.StatusForbidden)
		}
	})

	cancel()
	waitExit(t, done)
}

func TestAgentReports(t *testing.T) {
	type report struct {
		auth string
		body []byte
	}
	reports := make(chan report, 4)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agent/report":
			body, _ := io.ReadAll(r.Body)
			select {
			case reports <- report{r.Header.Get("Authorization"), body}:
			default: // the test only needs the first one
			}
			io.WriteString(w, `{"commands":[]}`)
		case "/api/agent/commands":
			// Stand in for the hub's long-poll, briefly, so the agent's poller
			// is not a hot loop for the length of the test.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
			io.WriteString(w, `{"commands":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb syncBuffer
	done := make(chan int, 1)
	// The collectors are the real ones: on macOS /proc and systemd report
	// absence, which is a report like any other. Docker is switched off so the
	// test does not depend on a socket being there.
	go func() {
		done <- run(ctx, []string{
			"agent", "--hub", hub.URL, "--token", "t", "--interval", "20ms", "--docker", "",
		}, strings.NewReader(""), &out, &errb)
	}()

	var got report
	select {
	case got = <-reports:
	case <-time.After(10 * time.Second):
		t.Fatalf("no report arrived; agent stderr:\n%s", errb.String())
	}
	if got.auth != "Bearer t" {
		t.Errorf("Authorization = %q, want %q", got.auth, "Bearer t")
	}
	var rep model.Report
	if err := json.Unmarshal(got.body, &rep); err != nil {
		t.Fatalf("decode report: %v (%s)", err, got.body)
	}
	if rep.Host.AgentVersion != version {
		t.Errorf("agent version = %q, want %q", rep.Host.AgentVersion, version)
	}
	if rep.Units == nil || rep.Containers == nil {
		t.Error("units and containers are [] in a report, never null")
	}
	if rep.Docker {
		t.Error("docker reported present with an empty socket")
	}
	if rep.Certificates == nil {
		t.Error("certificates is [] in a report from an agent with no --certs, never null: the collector is not wired")
	}

	time.Sleep(60 * time.Millisecond) // long enough for a second interval to come round
	cancel()
	waitExit(t, done)
}

// fixedOSUpdates is the collector the test swaps in for the real one.
type fixedOSUpdates struct{ state *model.OSUpdates }

func (f fixedOSUpdates) Current() *model.OSUpdates { return f.state }

// TestAgentOSUpdatesIsStubbed checks that the suite never reaches the real collector, which would run the host's
// apt-check and write under /var/lib/machinator.
func TestAgentOSUpdatesIsStubbed(t *testing.T) {
	c := startOSUpdates(context.Background(), collect.OSUpdatesOptions{})
	if _, ok := c.(fixedOSUpdates); !ok {
		t.Errorf("startOSUpdates returned %T, want the stub TestMain installs", c)
	}
}

// TestAgentOSUpdatesPaths checks the defaults and the overrides of --state-dir, --run-root, --proc-root and
// --apt-check, and that what the collector reports reaches the hub in the report.
func TestAgentOSUpdatesPaths(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want collect.OSUpdatesOptions
	}{
		{"defaults", nil, nil, collect.OSUpdatesOptions{
			StateDir: "/var/lib/machinator", RunRoot: "/run", ProcRoot: "/proc", AptCheck: collect.AptCheckPath,
		}},
		{
			"flags", []string{"--state-dir", "/s", "--run-root", "/host/run", "--proc-root", "/p", "--apt-check", "/a"}, nil,
			collect.OSUpdatesOptions{StateDir: "/s", RunRoot: "/host/run", ProcRoot: "/p", AptCheck: "/a"},
		},
		{
			"variables", nil,
			map[string]string{
				"MACHINATOR_AGENT_STATE_DIR": "/v/state", "MACHINATOR_AGENT_RUN_ROOT": "/host/run",
				"MACHINATOR_AGENT_PROC_ROOT": "/v/proc", "MACHINATOR_AGENT_APT_CHECK": "/v/apt",
			},
			collect.OSUpdatesOptions{StateDir: "/v/state", RunRoot: "/host/run", ProcRoot: "/v/proc", AptCheck: "/v/apt"},
		},
		{
			"a flag beats its variable", []string{"--run-root", "/flag"},
			map[string]string{"MACHINATOR_AGENT_RUN_ROOT": "/var"},
			collect.OSUpdatesOptions{
				StateDir: "/var/lib/machinator", RunRoot: "/flag", ProcRoot: "/proc", AptCheck: collect.AptCheckPath,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got collect.OSUpdatesOptions
			old := startOSUpdates
			startOSUpdates = func(_ context.Context, o collect.OSUpdatesOptions) agent.OSUpdatesCollector {
				got = o
				return fixedOSUpdates{&model.OSUpdates{Pending: new(4), Security: new(2), RebootPackages: []string{}}}
			}
			t.Cleanup(func() { startOSUpdates = old })
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			bodies := make(chan []byte, 1)
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/agent/report":
					body, _ := io.ReadAll(r.Body)
					select {
					case bodies <- body:
					default:
					}
					io.WriteString(w, `{"commands":[]}`)
				default:
					select {
					case <-r.Context().Done():
					case <-time.After(50 * time.Millisecond):
					}
					io.WriteString(w, `{"commands":[]}`)
				}
			}))
			defer hub.Close()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var out, errb syncBuffer
			done := make(chan int, 1)
			args := append([]string{"agent", "--hub", hub.URL, "--token", "t", "--interval", "20ms", "--docker", ""}, tt.args...)
			go func() { done <- run(ctx, args, strings.NewReader(""), &out, &errb) }()

			var rep model.Report
			select {
			case body := <-bodies:
				if err := json.Unmarshal(body, &rep); err != nil {
					t.Fatalf("decode report: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("no report arrived; agent stderr:\n%s", errb.String())
			}
			if got.StateDir != tt.want.StateDir || got.RunRoot != tt.want.RunRoot ||
				got.ProcRoot != tt.want.ProcRoot || got.AptCheck != tt.want.AptCheck {
				t.Errorf("collector got %+v, want %+v", got, tt.want)
			}
			if rep.OSUpdates == nil || *rep.OSUpdates.Security != 2 {
				t.Errorf("report os_updates = %+v, want security 2", rep.OSUpdates)
			}
			cancel()
			waitExit(t, done)
		})
	}
}

// TestHubCertWarn drives the warning window from the flag and from the variable through to the alert: a report
// whose certificate has 13 days left raises cert_expiring only under the default window, and one with a day left
// raises it under a window of two days.
func TestHubCertWarn(t *testing.T) {
	tests := []struct {
		name string
		env  string
		args []string
		left time.Duration
		want bool // cert_expiring raised
	}{
		{"default window, 13 days left", "", nil, 13 * 24 * time.Hour, true},
		{"flag of 48h, 13 days left", "", []string{"--cert-warn", "48h"}, 13 * 24 * time.Hour, false},
		{"flag of 48h, a day left", "", []string{"--cert-warn", "48h"}, 24 * time.Hour, true},
		{"variable of 48h, 13 days left", "48h", nil, 13 * 24 * time.Hour, false},
		{"variable of 48h, a day left", "48h", nil, 24 * time.Hour, true},
		{"flag beats the variable", "48h", []string{"--cert-warn", "400h"}, 13 * 24 * time.Hour, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			t.Setenv("MACHINATOR_HUB_CERT_WARN", tt.env)
			code, stdout, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn)
			if code != exitOK {
				t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
			}
			hostToken := secretOf(t, stdout)
			code, stdout, stderr = runCLI(t, "token", "create", "--name", "reader", "--database-url", dsn)
			if code != exitOK {
				t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
			}
			readToken := secretOf(t, stdout)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			args := append([]string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0"}, tt.args...)
			addr, done, _ := startHub(t, ctx, args...)
			base := "http://" + addr

			notAfter := time.Now().Add(tt.left)
			body, err := json.Marshal(model.Report{
				Host:         model.HostInfo{Hostname: "web-1", AgentVersion: "v0.1.0"},
				Certificates: []model.Certificate{{Name: "a.example.net", NotAfter: &notAfter}},
			})
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequest(http.MethodPost, base+"/api/agent/report", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+hostToken)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("POST /api/agent/report: status %d", resp.StatusCode)
			}

			resp = get(t, base+"/api/events?kind="+model.EventCertExpiring, readToken)
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/events: status %d, body %s", resp.StatusCode, raw)
			}
			if got := strings.Contains(string(raw), "a.example.net"); got != tt.want {
				t.Errorf("cert_expiring raised = %v, want %v; events: %s", got, tt.want, raw)
			}
			cancel()
			waitExit(t, done)
		})
	}
}

// startHub runs the hub in a goroutine and returns the address it bound, read
// from its own log line: with a port of 0 the kernel chooses, so the log is the
// only place the answer exists.
//
// The override is set here, once, rather than by every caller: the fixture's
// own PostgreSQL role is a superuser, which the startup role check refuses by
// design, and every test using this helper wants a hub that actually starts.
// TestHubStartupRoleCheck drives the unoverridden refusal directly instead.
func startHub(t *testing.T, ctx context.Context, args ...string) (addr string, done <-chan int, stderr *syncBuffer) {
	t.Helper()
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	var out syncBuffer
	errb := &syncBuffer{}
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, args, strings.NewReader(""), &out, errb) }()

	listening := regexp.MustCompile(`msg="hub listening" addr=(\S+)`)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if m := listening.FindStringSubmatch(errb.String()); m != nil {
			return m[1], exit, errb
		}
		select {
		case code := <-exit:
			t.Fatalf("hub exited with %d before it listened:\n%s", code, errb.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatalf("hub never logged an address:\n%s", errb.String())
	return "", exit, errb
}

// waitExit asserts the command stopped, and stopped cleanly.
func waitExit(t *testing.T, done <-chan int) {
	t.Helper()
	select {
	case code := <-done:
		if code != exitOK {
			t.Errorf("exit %d, want %d", code, exitOK)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the command did not return after its context was cancelled")
	}
}

func get(t *testing.T, url, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// syncBuffer is a buffer a test reads while the command being tested writes to
// it from its own goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestAgentFleetVariables checks that the three fleet-monitoring variables reach the same validation the flags do,
// and that an unusable one refuses to start the agent.
// TestHubUpdateWindowVariables checks that the two window variables are refused when they are no positive duration,
// naming the value, before the hub touches its database.
func TestHubUpdateWindowVariables(t *testing.T) {
	tests := []struct {
		name string
		env  string
		val  string
		want string
	}{
		{"security window that is no duration", "MACHINATOR_HUB_SECURITY_UPDATES_MAX", "soon", "soon"},
		{"reboot window that is no duration", "MACHINATOR_HUB_REBOOT_MAX", "7 days", "7 days"},
		{"security window of zero", "MACHINATOR_HUB_SECURITY_UPDATES_MAX", "0s", "0s"},
		{"reboot window below zero", "MACHINATOR_HUB_REBOOT_MAX", "-5h", "-5h0m0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.env, tt.val)
			code, stdout, stderr := runCLI(t, "hub", "--database-url", "postgres://x/y")
			if code != exitUsage {
				t.Fatalf("exit %d, want %d; stdout: %s stderr: %s", code, exitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr does not name %q:\n%s", tt.want, stderr)
			}
		})
	}
}

func TestAgentFleetVariables(t *testing.T) {
	tests := []struct {
		name string
		env  string
		val  string
		want string
	}{
		{"bad glob", "MACHINATOR_AGENT_UNITS", "app-[", "app-["},
		{"timer without .timer", "MACHINATOR_AGENT_TIMERS", "shop-backup=26h", "shop-backup"},
		{"bad maxage", "MACHINATOR_AGENT_TIMERS", "a.timer=1.5d", "a.timer=1.5d"},
		{"certs with a bad name", "MACHINATOR_AGENT_CERTS", "not_a_name@127.0.0.1:443", "not_a_name"},
		{"certs with a bad port", "MACHINATOR_AGENT_CERTS", "a.example.net@127.0.0.1:https", "a.example.net@127.0.0.1:https"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.env, tt.val)
			code, stdout, stderr := runCLI(t, "agent", "--hub", "http://127.0.0.1:8080", "--token", "t")
			if code != exitUsage {
				t.Fatalf("exit %d, want %d; stdout: %s stderr: %s", code, exitUsage, stdout, stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr does not name %q:\n%s", tt.want, stderr)
			}
		})
	}
}

// TestUserInviteCommand covers `user invite` printing the link once, with its expiry, and refusing a bad request.
func TestUserInviteCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	tests := []struct {
		name string
		args []string
		ok   bool
		says string
	}{
		{"a link is printed", []string{"--email", "new@example.com", "--role", "viewer", "--public-url", "https://hub.example.com/"},
			true, "link: https://hub.example.com/invite/"},
		{"the expiry is printed", []string{"--email", "other@example.com", "--role", "operator"}, true, "the link works until"},
		{"a role that is not one", []string{"--email", "x@example.com", "--role", "boss"}, false, ""},
		{"no email", []string{"--role", "viewer"}, false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"user", "invite", "--database-url", dsn}, tc.args...)
			code, stdout, stderr := runCLI(t, args...)
			if (code == exitOK) != tc.ok {
				t.Fatalf("exit %d, stdout %s stderr %s", code, stdout, stderr)
			}
			if tc.ok && !strings.Contains(stdout, tc.says) {
				t.Errorf("printed:\n%s", stdout)
			}
		})
	}
}

// TestTokenCreateProject covers `token create --project`: the token is restricted, the list says so, and a project
// that is not there is refused.
func TestTokenCreateProject(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	host, _, err := st.Org(org.ID).AddHost(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	project := storetest.EarlierReleaseAt(t, dsn, org.ID, host.ID, host.ID).One.Project
	code, stdout, stderr := runCLI(t, "token", "create", "--name", "ci", "--project", "shop", "--database-url", dsn)
	if code != exitOK || !strings.Contains(stdout, "restricted to project shop") {
		t.Fatalf("exit %d, stdout %s stderr %s", code, stdout, stderr)
	}
	_, list, _ := runCLI(t, "token", "list", "--database-url", dsn)
	if !strings.Contains(list, project) {
		t.Errorf("token list does not name the project:\n%s", list)
	}
	if code, _, _ := runCLI(t, "token", "create", "--name", "x", "--project", "nope", "--database-url", dsn); code == exitOK {
		t.Error("a project that is not there was accepted")
	}
}

// TestTokenRevokeAndRotateRecord covers the action event `token revoke` and `token rotate` write, naming the operator
// the way `user invite` does.
func TestTokenRevokeAndRotateRecord(t *testing.T) {
	tests := []struct {
		name    string
		command string
		message string
	}{
		{"revoke", "revoke", "token claude revoked"},
		{"rotate", "rotate", "token claude rotated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			ctx := context.Background()
			if code, _, stderr := runCLI(t, "token", "create", "--name", "claude", "--database-url", dsn); code != exitOK {
				t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
			}
			_, list, _ := runCLI(t, "token", "list", "--database-url", dsn)
			id := idOf(t, list, "claude")
			if code, _, stderr := runCLI(t, "token", tt.command, id, "--database-url", dsn); code != exitOK {
				t.Fatalf("token %s: exit %d, stderr: %s", tt.command, code, stderr)
			}

			st, err := store.Open(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			org, err := st.OrganizationByName(ctx, "default")
			if err != nil {
				t.Fatal(err)
			}
			events, err := st.Org(org.ID).Events(ctx, store.EventFilter{Kind: model.EventAction})
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 2 || events[0].Actor != operatorActor() || events[0].Subject != "claude" ||
				events[0].Message != tt.message {
				t.Errorf("events = %+v, want %q by %q after the creation", events, tt.message, operatorActor())
			}
		})
	}
}

// TestTokenCreateRecords covers the action event `token create` writes: the operator and the token's name, and never
// its secret.
func TestTokenCreateRecords(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()
	code, stdout, stderr := runCLI(t, "token", "create", "--name", "claude", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
	}
	secret := secretOf(t, stdout)

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	events, err := st.Org(org.ID).Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Actor != operatorActor() || events[0].Subject != "claude" ||
		events[0].Message != "token claude created" {
		t.Fatalf("events = %+v, want one %q by %q", events, "token claude created", operatorActor())
	}
	if strings.Contains(events[0].Subject+events[0].Message+events[0].Actor, secret) {
		t.Error("the event carries the token's secret")
	}
}

// TestTokenCommandsWhenTheEventCannotBeWritten covers a failed event write: the command exits non-zero, says so on
// stderr and prints no secret, since the token change rolled back with the event.
func TestTokenCommandsWhenTheEventCannotBeWritten(t *testing.T) {
	tests := []struct {
		name    string
		command []string
	}{
		{"create", []string{"token", "create", "--name", "fresh"}},
		{"rotate", []string{"token", "rotate", "ID"}},
		{"revoke", []string{"token", "revoke", "ID"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			ctx := context.Background()
			if code, _, stderr := runCLI(t, "token", "create", "--name", "claude", "--database-url", dsn); code != exitOK {
				t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
			}
			_, list, _ := runCLI(t, "token", "list", "--database-url", dsn)
			id := idOf(t, list, "claude")
			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close(ctx) }()
			if _, err := conn.Exec(ctx, `ALTER TABLE events RENAME TO events_gone`); err != nil {
				t.Fatal(err)
			}
			args := append([]string(nil), tt.command...)
			for i, a := range args {
				if a == "ID" {
					args[i] = id
				}
			}
			code, stdout, stderr := runCLI(t, append(args, "--database-url", dsn)...)
			if code == exitOK {
				t.Errorf("exit %d, want non-zero; stderr: %s", code, stderr)
			}
			if !strings.Contains(stderr, "record the event") {
				t.Errorf("stderr does not report the failed event write: %q", stderr)
			}
			if strings.Contains(stdout, "token: ") {
				t.Errorf("stdout = %q, want no secret", stdout)
			}
		})
	}
}

// TestTokenRevokeAndRotateCompleteAfterAFailedEvent covers a rerun: an event write that failed leaves the token as it
// was, so the same command run again succeeds and leaves exactly one event.
func TestTokenRevokeAndRotateCompleteAfterAFailedEvent(t *testing.T) {
	tests := []struct {
		command string
		message string
	}{
		{"revoke", "token claude revoked"},
		{"rotate", "token claude rotated"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			dsn := storetest.DSN(t)
			ctx := context.Background()
			if code, _, stderr := runCLI(t, "token", "create", "--name", "claude", "--database-url", dsn); code != exitOK {
				t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
			}
			_, list, _ := runCLI(t, "token", "list", "--database-url", dsn)
			id := idOf(t, list, "claude")
			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close(ctx) }()
			if _, err := conn.Exec(ctx, `ALTER TABLE events RENAME TO events_gone`); err != nil {
				t.Fatal(err)
			}
			if code, _, _ := runCLI(t, "token", tt.command, id, "--database-url", dsn); code == exitOK {
				t.Fatal("the command succeeded without an event table")
			}
			if _, err := conn.Exec(ctx, `ALTER TABLE events_gone RENAME TO events`); err != nil {
				t.Fatal(err)
			}
			if code, _, stderr := runCLI(t, "token", tt.command, id, "--database-url", dsn); code != exitOK {
				t.Fatalf("the rerun: exit %d, stderr: %s", code, stderr)
			}

			st, err := store.Open(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			org, err := st.OrganizationByName(ctx, "default")
			if err != nil {
				t.Fatal(err)
			}
			events, err := st.Org(org.ID).Events(ctx, store.EventFilter{Kind: model.EventAction})
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, e := range events {
				if e.Message == tt.message && e.Actor == operatorActor() {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%d %q events by the operator, want one: %+v", n, tt.message, events)
			}
		})
	}
}

// TestTokenCreateCompletesAfterAFailedEvent covers a rerun of `token create`: an event write that failed leaves no
// token, so the same name can be created again and leaves exactly one event.
func TestTokenCreateCompletesAfterAFailedEvent(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()
	if code, _, stderr := runCLI(t, "token", "list", "--database-url", dsn); code != exitOK { // migrates
		t.Fatalf("token list: exit %d, stderr: %s", code, stderr)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `ALTER TABLE events RENAME TO events_gone`); err != nil {
		t.Fatal(err)
	}
	if code, stdout, _ := runCLI(t, "token", "create", "--name", "claude", "--database-url", dsn); code == exitOK ||
		strings.Contains(stdout, "token: ") {
		t.Fatalf("exit %d with a secret printed: %q", code, stdout)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE events_gone RENAME TO events`); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI(t, "token", "create", "--name", "claude", "--database-url", dsn); code != exitOK {
		t.Fatalf("the rerun: exit %d, stderr: %s", code, stderr)
	}

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	events, err := st.Org(org.ID).Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Message != "token claude created" || events[0].Actor != operatorActor() {
		t.Errorf("events = %+v, want one %q by %q", events, "token claude created", operatorActor())
	}
}

// openOrgStore opens dsn directly, the way every management command does,
// and returns the handle scoped to the named organization -- what these
// tests read the database back through, rather than through the CLI that
// wrote it.
func openOrgStore(t *testing.T, dsn, orgName string) (*store.Store, *store.OrgStore) {
	t.Helper()
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.OrganizationByName(context.Background(), orgName)
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	return st, st.Org(org.ID)
}
