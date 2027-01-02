package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// setupAppWithHost adds a project, one host, and one compose application
// running on it, through the CLI exactly as an operator would -- the state
// every deploy command test below starts from.
func setupAppWithHost(t *testing.T, dsn, project, app, host string) {
	t.Helper()
	if code, _, stderr := runCLI(t, "project", "add", project, "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", host, "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "app", "add", app,
		"--project", project, "--env", "production", "--kind", "compose",
		"--source-ref", "github.com/acme/shop", "--hosts", host, "--database-url", dsn); code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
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

// oneApplication reads back the one application setupAppWithHost created.
func oneApplication(t *testing.T, org *store.OrgStore) model.Application {
	t.Helper()
	apps, err := org.ListApplications(context.Background(), store.ApplicationFilter{})
	if err != nil {
		t.Fatalf("ListApplications: %v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("applications = %+v, want 1", apps)
	}
	return apps[0]
}

// hookSecretOf pulls the one-time secret out of what `app hook` printed.
func hookSecretOf(t *testing.T, stdout string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if rest, ok := strings.CutPrefix(line, "secret: "); ok {
			return rest
		}
	}
	t.Fatalf("no secret line in output:\n%s", stdout)
	return ""
}

// TestAppDeploymentsCommand covers `app deployments`: two deploys of the
// same application list newest number first.
func TestAppDeploymentsCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")

	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)
	for range 2 {
		if _, err := org.AddDeployments(context.Background(),
			model.Deployment{ApplicationID: app.ID, Kind: model.DeployKind, Actor: "operator"}, app.Hosts); err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
	}

	code, stdout, stderr := runCLI(t, "app", "deployments", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app deployments: exit %d, stderr: %s", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 3 {
		t.Fatalf("app deployments printed %d lines, want a header and 2 rows:\n%s", len(lines), stdout)
	}
	first := strings.Fields(lines[1])
	second := strings.Fields(lines[2])
	if first[0] != "2" || second[0] != "1" {
		t.Errorf("app deployments is not newest first:\n%s", stdout)
	}
}

// TestAppHookCommand covers `app hook`: the path and secret it prints, that
// it says the secret is shown only once, and that calling it again rotates
// to a different secret.
func TestAppHookCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	code, stdout, stderr := runCLI(t, "app", "hook", "storefront",
		"--project", "shop", "--env", "production", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app hook: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "/api/hooks/"+app.ID) {
		t.Errorf("app hook did not print the path:\n%s", stdout)
	}
	if !strings.Contains(stdout, "this is the only time it is shown") {
		t.Errorf("app hook did not say the secret is shown once:\n%s", stdout)
	}
	first := hookSecretOf(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "hook", "storefront",
		"--project", "shop", "--env", "production", "--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app hook (again): exit %d, stderr: %s", code, stderr)
	}
	second := hookSecretOf(t, stdout)
	if first == second {
		t.Error("app hook printed the same secret twice")
	}
}

// TestAppHookWithoutSecretsKey covers the usage error every variable
// command shares: no --secrets-key and no MACHINATOR_SECRETS_KEY either.
func TestAppHookWithoutSecretsKey(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	t.Setenv("MACHINATOR_SECRETS_KEY", "")

	code, _, stderr := runCLI(t, "app", "hook", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("app hook without a secrets key: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "--secrets-key") {
		t.Errorf("stderr does not name --secrets-key:\n%s", stderr)
	}
}

// TestDeployCommandsRequireProjectAndEnv covers all four deploy subcommands
// missing --project or --env, one flag at a time.
func TestDeployCommandsRequireProjectAndEnv(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"deployments without project", []string{"app", "deployments", "x", "--env", "production"}},
		{"deployments without env", []string{"app", "deployments", "x", "--project", "shop"}},
		{"hook without project", []string{"app", "hook", "x", "--env", "production"}},
		{"hook without env", []string{"app", "hook", "x", "--project", "shop"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			args := append(append([]string{}, tt.args...), "--database-url", dsn)
			code, _, stderr := runCLI(t, args...)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d; stderr: %s", code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, "--project and --env are required") {
				t.Errorf("stderr: %s", stderr)
			}
		})
	}
}

// TestAppAddSourceURLAndPath covers `app add --source-url --source-path`:
// both land in the application's source object, read back through the
// store exactly as a deploy would read them.
func TestAppAddSourceURLAndPath(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	code, _, stderr := runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-url", "https://github.com/acme/shop.git", "--source-path", "deploy/compose.yml",
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}

	_, org := openOrgStore(t, dsn, "default")
	source := oneApplication(t, org).Source
	if got, _ := source["url"].(string); got != "https://github.com/acme/shop.git" {
		t.Errorf("source[url] = %v, want %q", source["url"], "https://github.com/acme/shop.git")
	}
	if got, _ := source["path"].(string); got != "deploy/compose.yml" {
		t.Errorf("source[path] = %v, want %q", source["path"], "deploy/compose.yml")
	}
}
