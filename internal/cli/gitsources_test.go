package cli

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

// genRSAPrivateKeyFile writes a throwaway RSA private key as PKCS#1 PEM --
// the shape GitHub issues an App's own key in -- to a file under t.TempDir
// and returns its path. 2048 bits, so it round-trips through whatever a real
// key's own parsing expects.
func genRSAPrivateKeyFile(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
	path := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// publicKeyOf pulls the "public key: ..." line out of source add's or source
// show's stdout.
func publicKeyOf(t *testing.T, stdout string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if rest, ok := strings.CutPrefix(line, "public key: "); ok {
			return rest
		}
	}
	t.Fatalf("no public key line in output:\n%s", stdout)
	return ""
}

// TestSourceDeployKeyCommands covers a deploy-key source end to end: add
// generates and stores an ed25519 keypair and prints only the public half,
// list and show read it back, and remove is refused while an application
// still clones with it.
func TestSourceDeployKeyCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	code, stdout, stderr := runCLI(t, "source", "add", "ci", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "git source ci added (id ") {
		t.Errorf("source add printed:\n%s", stdout)
	}
	publicLine := publicKeyOf(t, stdout)
	if !strings.HasPrefix(publicLine, "ssh-ed25519 ") {
		t.Fatalf("source add did not print an ed25519 public key: %q", publicLine)
	}

	code, stdout, stderr = runCLI(t, "source", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"ci", "deploy_key", publicLine} {
		if !strings.Contains(stdout, want) {
			t.Errorf("source list did not mention %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, "source", "show", "ci", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source show: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"name: ci", "kind: deploy_key", "id: ", "created: ", publicLine} {
		if !strings.Contains(stdout, want) {
			t.Errorf("source show did not mention %q:\n%s", want, stdout)
		}
	}

	// Link an application to the source: removal has to refuse while it is
	// still in use.
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	code, _, stderr = runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-ref", "main", "--source", "ci", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add --source: exit %d, stderr: %s", code, stderr)
	}

	code, _, stderr = runCLI(t, "source", "remove", "ci", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("removing a git source in use: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "used by") {
		t.Errorf("stderr does not say it is in use:\n%s", stderr)
	}

	if code, _, stderr := runCLI(t, "app", "remove", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn); code != exitOK {
		t.Fatalf("app remove: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr = runCLI(t, "source", "remove", "ci", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed ci") {
		t.Errorf("source remove printed:\n%s", stdout)
	}

	code, stdout, _ = runCLI(t, "source", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "ci") {
		t.Errorf("source list still shows the removed source:\n%s", stdout)
	}
}

// TestSourceGitHubAppCommands covers a github-app source: add stores the
// installation and prints the webhook path, never the private key or the
// webhook secret.
func TestSourceGitHubAppCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	pemPath := genRSAPrivateKeyFile(t)
	pemBody, err := os.ReadFile(pemPath)
	if err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLI(t, "source", "add", "gh", "--kind", "github-app",
		"--app-id", "123", "--installation-id", "456", "--private-key", pemPath,
		"--webhook-secret", "s3cret", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source add --kind github-app: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "git source gh added (id ") {
		t.Errorf("source add printed:\n%s", stdout)
	}
	if !strings.Contains(stdout, "webhook: POST /api/hooks/github/") {
		t.Errorf("source add did not print the webhook path:\n%s", stdout)
	}
	if strings.Contains(stdout, "s3cret") || strings.Contains(stdout, string(pemBody)) {
		t.Errorf("source add printed a secret:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "source", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "gh") || !strings.Contains(stdout, "github_app") {
		t.Errorf("source list printed:\n%s", stdout)
	}
	if got := fieldOf(t, stdout, "gh", 3); got != "-" {
		t.Errorf("source list PUBLIC KEY column for a github app = %q, want \"-\":\n%s", got, stdout)
	}
	if strings.Contains(stdout, "s3cret") || strings.Contains(stdout, string(pemBody)) {
		t.Errorf("source list printed a secret:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "source", "show", "gh", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source show: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "name: gh") || !strings.Contains(stdout, "kind: github_app") {
		t.Errorf("source show printed:\n%s", stdout)
	}
	if strings.Contains(stdout, "public key:") {
		t.Errorf("source show printed a public key for a github app:\n%s", stdout)
	}
	if strings.Contains(stdout, "s3cret") || strings.Contains(stdout, string(pemBody)) {
		t.Errorf("source show printed a secret:\n%s", stdout)
	}
}

// TestSourceAddGitHubAppRefusesAKeyThatWillNotParse covers the same check
// Service.CreateGitHubAppSource makes, made here too even though `source add`
// opens the database directly and never calls it: a key that will not parse
// is a mistake worth hearing about now, as a usage error, rather than at the
// first deploy's JWT signature -- and the source must not be stored at all.
func TestSourceAddGitHubAppRefusesAKeyThatWillNotParse(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	notAKey := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(notAKey, []byte("not a PEM file"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runCLI(t, "source", "add", "gh", "--kind", "github-app",
		"--app-id", "123", "--installation-id", "456", "--private-key", notAKey,
		"--webhook-secret", "s3cret", "--secrets-key", key, "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("source add with a key that will not parse: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "private-key") {
		t.Errorf("stderr does not name --private-key: %s", stderr)
	}

	code, stdout, stderr := runCLI(t, "source", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source list: exit %d, stderr: %s", code, stderr)
	}
	if strings.Contains(stdout, "gh") {
		t.Errorf("source list shows a source that should never have been stored:\n%s", stdout)
	}
}

// TestSourceAddUnknownKind covers --kind refusing anything but deploy-key or
// github-app.
func TestSourceAddUnknownKind(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	code, _, stderr := runCLI(t, "source", "add", "x", "--kind", "bogus", "--secrets-key", key, "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("source add with an unknown kind: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "unknown --kind") {
		t.Errorf("stderr: %s", stderr)
	}
}

// TestSourceGroupUsage covers `source` answering -h, --help, help and a bare
// invocation the way every other command group does.
func TestSourceGroupUsage(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"source -h", []string{"source", "-h"}, exitOK, "source add", ""},
		{"source alone", []string{"source"}, exitUsage, "", "Usage: machinator source"},
		{"source bogus", []string{"source", "bogus"}, exitUsage, "", "not a source subcommand"},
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
