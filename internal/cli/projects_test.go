package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// idInParens matches the "(id XXXXXXXX)" every project, environment and
// application add prints once it creates one -- the same eight hex
// characters a host's or a token's id is.
var idInParens = regexp.MustCompile(`\(id ([0-9a-f]+)\)`)

// parenID pulls that id out of an add command's stdout.
func parenID(t *testing.T, stdout string) string {
	t.Helper()
	m := idInParens.FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("no id in:\n%s", stdout)
	}
	return m[1]
}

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

// lastFieldOf is fieldOf for a table's last column -- var list's ID, which
// never itself holds a space even on the row whose VALUE, earlier in the same
// line, does.
func lastFieldOf(t *testing.T, table, name string) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == name {
			return fields[len(fields)-1]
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

// TestProjectAndEnvCommands covers the hierarchy's top two levels: a project
// starts with production and staging already there, its name is unique per
// organization, and an environment underneath it resolves by name only
// inside that one project.
func TestProjectAndEnvCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	code, stdout, stderr := runCLI(t, "project", "add", "shop", "--description", "the storefront", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "project shop added to default (id ") {
		t.Errorf("project add printed:\n%s", stdout)
	}
	if !strings.Contains(stdout, "environments: production, staging") {
		t.Errorf("project add did not name both environments:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "project", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("project list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "shop") {
		t.Errorf("project list printed:\n%s", stdout)
	}
	if got := fieldOf(t, stdout, "shop", 2); got != "2" {
		t.Errorf("project list ENVIRONMENTS column = %q, want %q:\n%s", got, "2", stdout)
	}

	code, _, stderr = runCLI(t, "project", "add", "shop", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("adding a duplicate project: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "already exists") {
		t.Errorf("stderr: %s", stderr)
	}

	code, stdout, stderr = runCLI(t, "env", "add", "preview", "--project", "shop", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("env add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "environment preview added to shop (id ") {
		t.Errorf("env add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "env", "list", "--project", "shop", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("env list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"production", "staging", "preview"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("env list did not mention %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, "env", "remove", "preview", "--project", "shop", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("env remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed preview") {
		t.Errorf("env remove printed:\n%s", stdout)
	}

	code, stdout, _ = runCLI(t, "env", "list", "--project", "shop", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "preview") {
		t.Errorf("env list still shows the removed environment:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "project", "remove", "shop", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("project remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed shop") {
		t.Errorf("project remove printed:\n%s", stdout)
	}

	code, stdout, _ = runCLI(t, "project", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "shop") {
		t.Errorf("project list still shows the removed project:\n%s", stdout)
	}
}

// TestAppCommands covers an application: it takes a project and an
// environment by name, takes its hosts the same way, and app list resolves
// the ids it stored back to the names an operator typed.
func TestAppCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	// Grab nothing but the fact it exists: the secret it prints belongs to
	// TestHostCommands, not here.
	if code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-ref", "github.com/acme/shop", "--hosts", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "application storefront added to shop/production (id ") {
		t.Errorf("app add printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "app", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app list: exit %d, stderr: %s", code, stderr)
	}
	// Application.Hosts stores ids; app list resolving "web-1" back is the
	// thing worth asserting, not merely that the row exists.
	for _, want := range []string{"storefront", "shop", "production", "web-1"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("app list did not mention %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, "app", "list", "--host", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app list --host: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "storefront") {
		t.Errorf("app list --host web-1 did not find it:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "app", "add", "x",
		"--project", "shop", "--env", "production", "--kind", "helm", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("app add with an unknown kind: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "kind") {
		t.Errorf("stderr does not mention kind:\n%s", stderr)
	}

	code, _, stderr = runCLI(t, "app", "add", "y",
		"--project", "shop", "--env", "production", "--kind", "compose", "--hosts", "nope", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("app add with an unknown host: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}

	code, stdout, stderr = runCLI(t, "app", "remove", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed storefront") {
		t.Errorf("app remove printed:\n%s", stdout)
	}
}

// TestAppAddWithGitSource covers app add's --source, --base-dir and --watch
// flags: --source resolves a git source by name into SourceID, and the other
// two land on the row unchanged. app list prints none of the three, so the
// store is opened directly to check them, the way TestStatusPageCommands
// seeds a check directly to check status-page add's --checks.
func TestAppAddWithGitSource(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, "source", "add", "ci", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("source add: exit %d, stderr: %s", code, stderr)
	}
	sourceID := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-ref", "main", "--source", "ci", "--base-dir", "services/web",
		"--watch", "services/web,libs/shared", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}
	appID := parenID(t, stdout)

	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(context.Background(), "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	app, err := st.Org(org.ID).ApplicationByID(context.Background(), appID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if app.SourceID != sourceID {
		t.Errorf("SourceID = %q, want %q", app.SourceID, sourceID)
	}
	if app.BaseDir != "services/web" {
		t.Errorf("BaseDir = %q, want %q", app.BaseDir, "services/web")
	}
	if want := []string{"services/web", "libs/shared"}; !reflect.DeepEqual(app.WatchPaths, want) {
		t.Errorf("WatchPaths = %v, want %v", app.WatchPaths, want)
	}

	code, _, stderr = runCLI(t, "app", "add", "bad-source",
		"--project", "shop", "--env", "production", "--kind", "compose", "--source", "nope", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("app add with an unknown source: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}

	code, _, stderr = runCLI(t, "app", "add", "bad-basedir",
		"--project", "shop", "--env", "production", "--kind", "compose", "--base-dir", "../escape", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("app add with an invalid base dir: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
}

// TestAppSetChangesOnlyGivenFlags covers app set applying only the flags an
// operator actually gave: UpdateApplication replaces the row whole, so a
// flag left out has to survive the round trip unchanged.
func TestAppSetChangesOnlyGivenFlags(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-ref", "main", "--source-url", "https://github.com/acme/shop.git",
		"--hosts", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}
	appID := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "set", "storefront", "--project", "shop", "--env", "production",
		"--source-ref", "release", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app set: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "application storefront updated in shop/production") {
		t.Errorf("app set printed:\n%s", stdout)
	}

	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(context.Background(), "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	app, err := st.Org(org.ID).ApplicationByID(context.Background(), appID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	if got := app.Source["ref"]; got != "release" {
		t.Errorf("Source[ref] = %v, want %q", got, "release")
	}
	if got := app.Source["url"]; got != "https://github.com/acme/shop.git" {
		t.Errorf("--source-ref alone changed Source[url] to %v", got)
	}
	if app.Name != "storefront" {
		t.Errorf("--source-ref alone changed Name to %q", app.Name)
	}
	if app.Kind != model.KindCompose {
		t.Errorf("--source-ref alone changed Kind to %q", app.Kind)
	}
	if len(app.Hosts) != 1 {
		t.Errorf("--source-ref alone changed Hosts to %v", app.Hosts)
	}
}

// TestAppDeployWithRef covers app deploy --ref overriding the application's
// own source ref on the queued deployment row.
func TestAppDeployWithRef(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-ref", "main", "--hosts", "web-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "app", "deploy", "storefront",
		"--project", "shop", "--env", "production", "--ref", "feature/x", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app deploy --ref: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "queued") {
		t.Errorf("app deploy printed:\n%s", stdout)
	}

	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(context.Background(), "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	apps, err := st.Org(org.ID).ListApplications(context.Background(), store.ApplicationFilter{})
	if err != nil {
		t.Fatalf("ListApplications: %v", err)
	}
	var appID string
	for _, a := range apps {
		if a.Name == "storefront" {
			appID = a.ID
		}
	}
	if appID == "" {
		t.Fatal("storefront not found")
	}
	deployments, err := st.Org(org.ID).ListDeployments(context.Background(), appID, 0)
	if err != nil {
		t.Fatalf("ListDeployments: %v", err)
	}
	if len(deployments) != 1 {
		t.Fatalf("got %d deployments, want 1", len(deployments))
	}
	if deployments[0].Ref != "feature/x" {
		t.Errorf("Ref = %q, want %q", deployments[0].Ref, "feature/x")
	}

	code, _, stderr = runCLI(t, "app", "deploy", "storefront",
		"--project", "shop", "--env", "production", "--ref", "-oops", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("app deploy with an invalid ref: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
}

// TestTagCommands covers a tag: it carries no foreign key, so a target that
// is not there is refused rather than stored as a label on nothing.
func TestTagCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	_, stdout, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn)
	if !strings.Contains(stdout, "project shop added") {
		t.Fatalf("project add: stdout %q stderr %q", stdout, stderr)
	}
	projectID := parenID(t, stdout)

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

// TestVariableCommands covers set, list and unset at a key's hand: every
// value is encrypted, a secret's never leaves the hub once it is set, and
// --secrets-key answers exactly what MACHINATOR_SECRETS_KEY does.
func TestVariableCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	_, stdout, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn)
	if !strings.Contains(stdout, "project shop added") {
		t.Fatalf("project add: stdout %q stderr %q", stdout, stderr)
	}
	projectID := parenID(t, stdout)

	code, stdout, stderr := runCLI(t, "var", "set", "API_URL=https://x", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var set: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "variable API_URL set at organization scope in default (id ") {
		t.Errorf("var set printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "var", "list", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "API_URL") || !strings.Contains(stdout, "https://x") {
		t.Errorf("var list printed:\n%s", stdout)
	}

	// MACHINATOR_SECRETS_KEY is envOr's default for --secrets-key, so leaving
	// the flag off proves the variable answers it the same way the flag does.
	t.Setenv("MACHINATOR_SECRETS_KEY", key)
	code, stdout, stderr = runCLI(t, "var", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var list via MACHINATOR_SECRETS_KEY: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "API_URL") {
		t.Errorf("var list via the environment variable printed:\n%s", stdout)
	}
	t.Setenv("MACHINATOR_SECRETS_KEY", "")

	code, stdout, stderr = runCLI(t, "var", "set", "TOKEN=s3cret", "--secret", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var set --secret: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "secret TOKEN set at organization scope in default (id ") {
		t.Errorf("var set --secret printed:\n%s", stdout)
	}
	if strings.Contains(stdout, "s3cret") {
		t.Errorf("var set --secret echoed the value:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "var", "list", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, model.Redacted) {
		t.Errorf("var list did not redact the secret:\n%s", stdout)
	}
	if strings.Contains(stdout, "s3cret") {
		t.Errorf("var list printed the secret's value:\n%s", stdout)
	}

	code, _, stderr = runCLI(t, "var", "set", "X=1", "--scope", "project", "--id", projectID, "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var set --scope project: exit %d, stderr: %s", code, stderr)
	}

	code, _, stderr = runCLI(t, "var", "set", "X=1", "--scope", "project", "--id", "nope", "--secrets-key", key, "--database-url", dsn)
	if code != exitError {
		t.Fatalf("var set on a project that does not exist: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}

	code, stdout, stderr = runCLI(t, "var", "list", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var list: exit %d, stderr: %s", code, stderr)
	}
	id := lastFieldOf(t, stdout, "TOKEN")

	code, stdout, stderr = runCLI(t, "var", "unset", id, "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var unset: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "unset TOKEN") {
		t.Errorf("var unset printed:\n%s", stdout)
	}

	code, stdout, _ = runCLI(t, "var", "list", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "TOKEN") {
		t.Errorf("var list still shows the unset variable:\n%s", stdout)
	}

	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	code, _, stderr = runCLI(t, "var", "set", "A=1", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("var set with no key at all: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "--secrets-key") {
		t.Errorf("stderr does not name --secrets-key:\n%s", stderr)
	}
}

// TestVariableImport covers reading a .env file: the quoting rules ParseEnv
// applies, and a line that is not NAME=value stopping the whole import rather
// than being skipped.
func TestVariableImport(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	dir := t.TempDir()
	body := "# a comment\n\nA=1\nB=\"two words\"\nC='literal'\nD=4 # trailing\n"
	envFile := filepath.Join(dir, ".env")
	if err := os.WriteFile(envFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLI(t, "var", "import", "--file", envFile, "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var import: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "imported 4 variables") {
		t.Errorf("var import printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "var", "list", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"A", "B", "C", "D", "two words", "literal", "4"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("var list did not show %q:\n%s", want, stdout)
		}
	}

	bad := filepath.Join(dir, "bad.env")
	if err := os.WriteFile(bad, []byte("NOT A LINE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI(t, "var", "import", "--file", bad, "--secrets-key", key, "--database-url", dsn)
	if code != exitError {
		t.Fatalf("importing a line that is not NAME=value: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "NAME=value") {
		t.Errorf("stderr: %s", stderr)
	}
}

// TestSecretsRotate covers re-encrypting under a new key: the old key opens
// nothing afterward, and the new one reads back the same values.
func TestSecretsRotate(t *testing.T) {
	dsn := storetest.DSN(t)
	oldKey := randomKey(t)
	newKey := randomKey(t)

	if code, _, stderr := runCLI(t, "var", "set", "API_URL=https://x", "--secrets-key", oldKey, "--database-url", dsn); code != exitOK {
		t.Fatalf("var set: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "secrets", "rotate", "--new-key", newKey, "--secrets-key", oldKey, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("secrets rotate: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "ORG") || !strings.Contains(stdout, "VARIABLES") {
		t.Errorf("secrets rotate did not print a per-organization count:\n%s", stdout)
	}
	for _, want := range []string{"DATABASES", "STORAGE_TARGETS", "ENGINE_TARGETS", "HOOK_SECRETS",
		"re-encrypted 1 variables, 0 cloud credentials, 0 git sources, 0 registries, 0 tunnel credentials, " +
			"0 databases, 0 storage targets, 0 engine targets, 0 hook secrets and 0 second factors"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("secrets rotate printed no %q:\n%s", want, stdout)
		}
	}

	code, _, stderr = runCLI(t, "var", "list", "--secrets-key", oldKey, "--database-url", dsn)
	if code != exitError {
		t.Fatalf("var list under the old key: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}

	code, stdout, stderr = runCLI(t, "var", "list", "--secrets-key", newKey, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("var list under the new key: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "https://x") {
		t.Errorf("var list under the new key did not show the value:\n%s", stdout)
	}
}

// TestHubRefusesWithoutSecretsKey covers useDirectKey's door check: a
// database already holding a variable stops the hub before it ever binds a
// listener, rather than answering every request with a decrypt failure.
func TestHubRefusesWithoutSecretsKey(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	if code, _, stderr := runCLI(t, "var", "set", "API_URL=https://x", "--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("var set: exit %d, stderr: %s", code, stderr)
	}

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
		t.Fatalf("hub with a variable and no key: exit %d, want %d; stderr: %s", code, exitError, errb.String())
	}
	if !strings.Contains(errb.String(), "MACHINATOR_SECRETS_KEY") {
		t.Errorf("stderr does not name MACHINATOR_SECRETS_KEY:\n%s", errb.String())
	}
	if strings.Contains(errb.String(), "hub listening") {
		t.Errorf("the hub bound a listener before refusing:\n%s", errb.String())
	}
}

// TestHubRefusesWithoutSecretsKeyForACloudCredential is
// TestHubRefusesWithoutSecretsKey with a cloud credential's provider token
// in place of a variable: useDirectKey's door check has to count both, or a
// hub holding only credentials would start with no key and fail every read
// of one at call time instead.
func TestHubRefusesWithoutSecretsKeyForACloudCredential(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	if code, _, stderr := runCLI(t, "cloud", "credential", "add", "--provider", "hetzner", "--name", "prod",
		"--token", "hetzner-secret", "--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("cloud credential add: exit %d, stderr: %s", code, stderr)
	}

	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb bytes.Buffer
	code := run(ctx, []string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0"}, strings.NewReader(""), &out, &errb)
	if code != exitError {
		t.Fatalf("hub with a cloud credential and no key: exit %d, want %d; stderr: %s", code, exitError, errb.String())
	}
	if !strings.Contains(errb.String(), "MACHINATOR_SECRETS_KEY") {
		t.Errorf("stderr does not name MACHINATOR_SECRETS_KEY:\n%s", errb.String())
	}
}

// TestHubRefusesWithoutSecretsKeyForAGitSource is
// TestHubRefusesWithoutSecretsKey with a git source's sealed configuration in
// place of a variable: useDirectKey's door check has to count all three, or
// a hub holding only a deploy key or a GitHub App's private key would start
// with no key and fail every deploy and every push webhook instead.
func TestHubRefusesWithoutSecretsKeyForAGitSource(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	if code, _, stderr := runCLI(t, "source", "add", "ci", "--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("source add: exit %d, stderr: %s", code, stderr)
	}

	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errb bytes.Buffer
	code := run(ctx, []string{"hub", "--database-url", dsn, "--listen", "127.0.0.1:0"}, strings.NewReader(""), &out, &errb)
	if code != exitError {
		t.Fatalf("hub with a git source and no key: exit %d, want %d; stderr: %s", code, exitError, errb.String())
	}
	if !strings.Contains(errb.String(), "MACHINATOR_SECRETS_KEY") {
		t.Errorf("stderr does not name MACHINATOR_SECRETS_KEY:\n%s", errb.String())
	}
}

// TestNewCommandGroupsUsage is TestHostTokenGroupUsage for the six commands
// this file and variables.go add: -h, --help and help answer on stdout with
// exit 0, and a bare invocation is a usage error on stderr with exit 2.
func TestNewCommandGroupsUsage(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"project -h", []string{"project", "-h"}, exitOK, "project add", ""},
		{"env -h", []string{"env", "-h"}, exitOK, "env add", ""},
		{"app -h", []string{"app", "-h"}, exitOK, "app add", ""},
		{"tag -h", []string{"tag", "-h"}, exitOK, "tag add", ""},
		{"var -h", []string{"var", "-h"}, exitOK, "var set", ""},
		{"secrets -h", []string{"secrets", "-h"}, exitOK, "secrets rotate", ""},
		{"project alone", []string{"project"}, exitUsage, "", "Usage: machinator project"},
		{"env alone", []string{"env"}, exitUsage, "", "Usage: machinator env"},
		{"app alone", []string{"app"}, exitUsage, "", "Usage: machinator app"},
		{"tag alone", []string{"tag"}, exitUsage, "", "Usage: machinator tag"},
		{"var alone", []string{"var"}, exitUsage, "", "Usage: machinator var"},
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
// tag, var and secrets alongside the commands it already listed.
func TestHelpMentionsNewCommands(t *testing.T) {
	code, stdout, stderr := runCLI(t, "help")
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"project", "env", "app", "tag", "var", "secrets"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help does not mention %q:\n%s", want, stdout)
		}
	}
}
