package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// fieldOf reads one whitespace-separated column of the row whose first field
// is name, from a table a tabwriter rendered. It only suits a column before
// the first one that may itself hold a space -- project list's DESCRIPTION is
// such a column, which is why callers ask for an index rather than the last
// field.
func fieldOf(t *testing.T, table, name string, index int) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) > index && fields[0] == name {
			return fields[index]
		}
	}
	t.Fatalf("no row for %q in:\n%s", name, table)
	return ""
}

// randomKey returns base64 of 32 random bytes: the shape UseSecretsKey wants
// and what `openssl rand -base64 32` prints for MACHINATOR_SECRETS_KEY.
func randomKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// TestProjectAndEnvCommands covers listing and removing the hierarchy's top two levels as an earlier release left
// them: an environment resolves by name only inside its project.
func TestProjectAndEnvCommands(t *testing.T) {
	db := earlierDSN(t)
	tests := []struct {
		name     string
		args     []string
		wantCode int
		want     []string
		wantNot  []string
	}{
		{"projects", []string{"project", "list"}, exitOK, []string{"shop", "ledger"}, nil},
		{"environments", []string{"env", "list", "--project", "shop"}, exitOK,
			[]string{"production", "preview"}, []string{"ledger"}},
		{"an environment of no project", []string{"env", "remove", "preview", "--project", "ledger"}, exitError,
			[]string{`no environment "preview" in this project`}, nil},
		{"remove an environment", []string{"env", "remove", "preview", "--project", "shop"}, exitOK,
			[]string{"removed preview"}, nil},
		{"it is gone", []string{"env", "list", "--project", "shop"}, exitOK, []string{"production"}, []string{"preview"}},
		{"remove a project", []string{"project", "remove", "shop"}, exitOK, []string{"removed shop"}, nil},
		{"and it is gone", []string{"project", "list"}, exitOK, []string{"ledger"}, []string{"shop"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, append(tt.args, "--database-url", db)...)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tt.wantCode, stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout+stderr, want) {
					t.Errorf("missing %q:\n%s%s", want, stdout, stderr)
				}
			}
			for _, not := range tt.wantNot {
				if strings.Contains(stdout, not) {
					t.Errorf("%q is listed:\n%s", not, stdout)
				}
			}
		})
	}
	_, stdout, _ := runCLI(t, "project", "list", "--database-url", db)
	if got := fieldOf(t, stdout, "ledger", 2); got != "2" {
		t.Errorf("project list ENVIRONMENTS column = %q, want 2:\n%s", got, stdout)
	}
}

// TestAppCommands covers the applications an earlier release left: app list takes its filters by name, and resolves
// the host ids it stored back to the names an operator typed.
func TestAppCommands(t *testing.T) {
	db := earlierDSN(t)
	tests := []struct {
		name     string
		args     []string
		wantCode int
		want     []string
		wantNot  []string
	}{
		{"all of them", []string{"app", "list"}, exitOK,
			[]string{"storefront", "shop", "production", "web-1", "ledger"}, nil},
		{"by host", []string{"app", "list", "--host", "web-1"}, exitOK, []string{"storefront", "api"}, nil},
		{"by project and environment", []string{"app", "list", "--project", "ledger", "--env", "production"}, exitOK,
			[]string{"api"}, []string{"storefront"}},
		{"a host that is not there", []string{"app", "list", "--host", "nope"}, exitError, []string{`no host "nope"`}, nil},
		{"remove one", []string{"app", "remove", "storefront", "--project", "shop", "--env", "production"}, exitOK,
			[]string{"removed storefront"}, nil},
		{"remove it again", []string{"app", "remove", "storefront", "--project", "shop", "--env", "production"}, exitError,
			[]string{`no application "storefront"`}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, append(tt.args, "--database-url", db)...)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tt.wantCode, stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout+stderr, want) {
					t.Errorf("missing %q:\n%s%s", want, stdout, stderr)
				}
			}
			for _, not := range tt.wantNot {
				if strings.Contains(stdout, not) {
					t.Errorf("%q is listed:\n%s", not, stdout)
				}
			}
		})
	}
}

// TestTagCommands covers a tag: it carries no foreign key, so a target that
// is not there is refused rather than stored as a label on nothing.
func TestTagCommands(t *testing.T) {
	dsn := earlierDSN(t)
	_, projects, _ := runCLI(t, "project", "list", "--database-url", dsn)
	projectID := fieldOf(t, projects, "shop", 1)

	code, stdout, stderr := runCLI(t, "tag", "add", "payments", "--kind", "project", "--target", projectID, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("tag add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "tagged project "+projectID+" with payments") {
		t.Errorf("tag add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "tag", "list", "--tag", "payments", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("tag list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "payments") || !strings.Contains(stdout, projectID) {
		t.Errorf("tag list printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "tag", "remove", "payments", "--kind", "project", "--target", projectID, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("tag remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "untagged project "+projectID) {
		t.Errorf("tag remove printed:\n%s", stdout)
	}

	code, stdout, _ = runCLI(t, "tag", "list", "--tag", "payments", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, projectID) {
		t.Errorf("tag list still shows the removed tag:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "tag", "add", "payments", "--kind", "project", "--target", "nope", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("tagging a project that does not exist: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
}

// TestSecretsRotate covers re-encrypting what an earlier release sealed under a new key: the old key opens nothing
// afterward, and the new one opens every value.
func TestSecretsRotate(t *testing.T) {
	dsn := earlierDSN(t)
	newKey, third := randomKey(t), randomKey(t)
	rotate := func(from, to string) (int, string, string) {
		return runCLI(t, "secrets", "rotate", "--new-key", to, "--secrets-key", from, "--database-url", dsn)
	}

	code, stdout, stderr := rotate(storetest.EarlierSecretsKey, newKey)
	if code != exitOK {
		t.Fatalf("secrets rotate: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"ORG", "VARIABLES", "DATABASES", "STORAGE_TARGETS", "ENGINE_TARGETS", "HOOK_SECRETS",
		earlierRotated} {
		if !strings.Contains(stdout, want) {
			t.Errorf("secrets rotate printed no %q:\n%s", want, stdout)
		}
	}
	if code, _, stderr = rotate(storetest.EarlierSecretsKey, third); code != exitError {
		t.Fatalf("rotating from the old key: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if code, stdout, stderr = rotate(newKey, third); code != exitOK || !strings.Contains(stdout, earlierRotated) {
		t.Errorf("rotating from the new key: exit %d, %q, %s", code, stdout, stderr)
	}
}

// earlierRotated is the summary of a pass that re-encrypts everything [storetest.EarlierRelease] sealed.
const earlierRotated = "re-encrypted 7 variables, 1 cloud credentials, 2 git sources, 1 registries, " +
	"2 tunnel credentials, 2 databases, 1 storage targets, 2 engine targets, 1 hook secrets and 0 second factors"

// TestHubRefusesWithoutSecretsKey covers useDirectKey's door check: a
// database holding what an earlier release sealed stops the hub before it ever binds a
// listener, rather than answering every request with a decrypt failure.
func TestHubRefusesWithoutSecretsKey(t *testing.T) {
	dsn := earlierDSN(t)
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	// The fixture's role is a superuser, so without this override
	// CheckRoleSecurity would refuse first and this test would never reach
	// useDirectKey's own door check -- see TestHubStartupRoleCheck.
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	// useDirectKey's refusal happens before net.Listen, so run returns on its
	// own -- unlike startHub's callers, this needs no goroutine to wait on.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb bytes.Buffer
	code := run(ctx, []string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0"}, strings.NewReader(""), &out, &errb)
	if code != exitError {
		t.Fatalf("hub with sealed values and no key: exit %d, want %d; stderr: %s", code, exitError, errb.String())
	}
	if !strings.Contains(errb.String(), "MACHINATOR_SECRETS_KEY") {
		t.Errorf("stderr does not name MACHINATOR_SECRETS_KEY:\n%s", errb.String())
	}
	if strings.Contains(errb.String(), "hub listening") {
		t.Errorf("the hub bound a listener before refusing:\n%s", errb.String())
	}
}

// TestNewCommandGroupsUsage is TestHostTokenGroupUsage for the groups of the hierarchy, tags and secrets: -h, --help
// and help answer on stdout with exit 0, and a bare invocation is a usage error on stderr with exit 2.
func TestNewCommandGroupsUsage(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"project -h", []string{"project", "-h"}, exitOK, "project list", ""},
		{"env -h", []string{"env", "-h"}, exitOK, "env list", ""},
		{"app -h", []string{"app", "-h"}, exitOK, "app list", ""},
		{"tag -h", []string{"tag", "-h"}, exitOK, "tag add", ""},
		{"secrets -h", []string{"secrets", "-h"}, exitOK, "secrets rotate", ""},
		{"project alone", []string{"project"}, exitUsage, "", "Usage: machinator project"},
		{"env alone", []string{"env"}, exitUsage, "", "Usage: machinator env"},
		{"app alone", []string{"app"}, exitUsage, "", "Usage: machinator app"},
		{"tag alone", []string{"tag"}, exitUsage, "", "Usage: machinator tag"},
		{"secrets alone", []string{"secrets"}, exitUsage, "", "Usage: machinator secrets"},
		{"project bogus", []string{"project", "bogus"}, exitUsage, "", "not a project subcommand"},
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

// TestHelpMentionsNewCommands covers printUsage naming project, env, app,
// tag and secrets alongside the commands it already listed.
func TestHelpMentionsNewCommands(t *testing.T) {
	code, stdout, stderr := runCLI(t, "help")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"project", "env", "app", "tag", "secrets"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help does not mention %q:\n%s", want, stdout)
		}
	}
}
