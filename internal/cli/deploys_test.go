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

// TestAppDeployCommand covers `app deploy`: it prints the queued row, the
// database holds it with actor cli, and the request is recorded as an
// action event naming cli.
func TestAppDeployCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")

	code, stdout, stderr := runCLI(t, "app", "deploy", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app deploy: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"1", "web-1", "queued"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("app deploy did not mention %q:\n%s", want, stdout)
		}
	}
	if !strings.Contains(stdout, "the hub picks it up") {
		t.Errorf("app deploy did not print the note about the hub picking it up:\n%s", stdout)
	}

	ctx := context.Background()
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	rows, err := org.ListDeployments(ctx, app.ID, 0)
	if err != nil {
		t.Fatalf("ListDeployments: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("deployments = %+v, want 1", rows)
	}
	if rows[0].Status != model.DeploymentQueued {
		t.Errorf("status = %q, want %q", rows[0].Status, model.DeploymentQueued)
	}
	if rows[0].Actor != cliActor {
		t.Errorf("actor = %q, want %q", rows[0].Actor, cliActor)
	}

	events, err := org.Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if len(events) != 1 || events[0].Actor != cliActor {
		t.Errorf("action events = %+v, want one naming %q", events, cliActor)
	}
}

// TestAppDeployNoHosts covers an application with no hosts to deploy to:
// the failure names --hosts, the flag that fixes it.
func TestAppDeployNoHosts(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "app", "add", "storefront",
		"--project", "shop", "--env", "production", "--kind", "compose",
		"--source-ref", "github.com/acme/shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}

	code, _, stderr := runCLI(t, "app", "deploy", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("app deploy with no hosts: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "--hosts") {
		t.Errorf("stderr does not name --hosts:\n%s", stderr)
	}
}

// TestAppDeploymentsCommand covers `app deployments`: two deploys of the
// same application list newest number first.
func TestAppDeploymentsCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")

	for i := 0; i < 2; i++ {
		if code, _, stderr := runCLI(t, "app", "deploy", "storefront",
			"--project", "shop", "--env", "production", "--database-url", dsn); code != exitOK {
			t.Fatalf("app deploy #%d: exit %d, stderr: %s", i+1, code, stderr)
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

// TestAppRollbackCommand covers `app rollback`: nothing to roll back to
// fails with a message saying so, and once an earlier deployment has
// succeeded, a rollback queues a row pinned to its image set.
func TestAppRollbackCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")

	code, _, stderr := runCLI(t, "app", "rollback", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("app rollback with nothing to roll back to: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "no earlier succeeded deployment") {
		t.Errorf("stderr does not say there is no earlier succeeded deployment:\n%s", stderr)
	}

	// Arrange two succeeded deployments the way a hub's dispatcher would have
	// left them, through the store handle this test already has: the CLI is
	// itself a store client, so writing the rows and finishing them here is
	// the state a hub would have produced, not a shortcut around it. Two, not
	// one: "the previous succeeded deployment" means the one before whatever
	// is running now, so a single succeeded deployment is still nothing to
	// roll back to -- exactly the refusal just above.
	ctx := context.Background()
	_, org := openOrgStore(t, dsn, "default")
	app := oneApplication(t, org)

	first, err := org.AddDeployments(ctx, model.Deployment{
		ApplicationID: app.ID, Kind: model.DeployKind, Actor: cliActor,
	}, app.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments (first): %v", err)
	}
	earlier, err := org.FinishDeployment(ctx, first[0].ID, model.DeploymentSucceeded, "ok\n", "abcdef1",
		map[string]string{"web": "nginx@sha256:aa"})
	if err != nil {
		t.Fatalf("FinishDeployment (first): %v", err)
	}
	second, err := org.AddDeployments(ctx, model.Deployment{
		ApplicationID: app.ID, Kind: model.DeployKind, Actor: cliActor,
	}, app.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments (second): %v", err)
	}
	if _, err := org.FinishDeployment(ctx, second[0].ID, model.DeploymentSucceeded, "ok\n", "2222222",
		map[string]string{"web": "nginx@sha256:bb"}); err != nil {
		t.Fatalf("FinishDeployment (second): %v", err)
	}

	code, stdout, stderr := runCLI(t, "app", "rollback", "storefront",
		"--project", "shop", "--env", "production", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app rollback: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "rolling storefront back to deployment 1") {
		t.Errorf("app rollback printed:\n%s", stdout)
	}

	rows, err := org.ListDeployments(ctx, app.ID, 0)
	if err != nil {
		t.Fatalf("ListDeployments: %v", err)
	}
	rollback := rows[0] // newest first: the row the rollback above just queued
	if rollback.Kind != model.RollbackKind {
		t.Fatalf("kind = %q, want %q", rollback.Kind, model.RollbackKind)
	}
	if rollback.RollbackOf != earlier.ID {
		t.Errorf("rollback_of = %q, want %q", rollback.RollbackOf, earlier.ID)
	}
	if rollback.ImageSet["web"] != earlier.ImageSet["web"] {
		t.Errorf("image_set = %v, want %v", rollback.ImageSet, earlier.ImageSet)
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
		{"deploy without project", []string{"app", "deploy", "x", "--env", "production"}},
		{"deploy without env", []string{"app", "deploy", "x", "--project", "shop"}},
		{"rollback without project", []string{"app", "rollback", "x", "--env", "production"}},
		{"rollback without env", []string{"app", "rollback", "x", "--project", "shop"}},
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
