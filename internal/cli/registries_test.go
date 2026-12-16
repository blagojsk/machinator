package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestRegistryAddAndListCommands covers registry add printing the name and
// id once and never the password, and registry list reading the record back
// with the same four columns and no password column at all.
func TestRegistryAddAndListCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	code, stdout, stderr := runCLI(t, "registry", "add", "ghcr",
		"--server", "ghcr.io", "--username", "acme", "--password", "s3cretpass",
		"--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("registry add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "registry ghcr added (id ") {
		t.Errorf("registry add printed:\n%s", stdout)
	}
	if strings.Contains(stdout, "s3cretpass") {
		t.Fatalf("registry add printed the password:\n%s", stdout)
	}
	registryID := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "registry", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("registry list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"ghcr", "ghcr.io", "acme", registryID} {
		if !strings.Contains(stdout, want) {
			t.Errorf("registry list did not mention %q:\n%s", want, stdout)
		}
	}
	if got := fieldOf(t, stdout, "ghcr", 1); got != "ghcr.io" {
		t.Errorf("registry list SERVER column = %q, want %q:\n%s", got, "ghcr.io", stdout)
	}
	if got := fieldOf(t, stdout, "ghcr", 2); got != "acme" {
		t.Errorf("registry list USERNAME column = %q, want %q:\n%s", got, "acme", stdout)
	}
	if got := fieldOf(t, stdout, "ghcr", 3); got != registryID {
		t.Errorf("registry list ID column = %q, want %q:\n%s", got, registryID, stdout)
	}
	if strings.Contains(stdout, "s3cretpass") {
		t.Fatalf("registry list printed the password:\n%s", stdout)
	}
}

// TestRegistryAddWithoutSecretsKey covers the usage error every command that
// seals a secret shares -- see TestAppHookWithoutSecretsKey and
// TestSourceGroupUsage's own kin -- with no --secrets-key and no
// MACHINATOR_SECRETS_KEY either: a password with nothing to seal it under
// must not be written.
func TestRegistryAddWithoutSecretsKey(t *testing.T) {
	dsn := storetest.DSN(t)
	t.Setenv("MACHINATOR_SECRETS_KEY", "")

	code, _, stderr := runCLI(t, "registry", "add", "ghcr",
		"--server", "ghcr.io", "--username", "acme", "--password", "s3cretpass", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("registry add without a secrets key: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "--secrets-key") {
		t.Errorf("stderr does not name --secrets-key:\n%s", stderr)
	}
}

// TestRegistryAddUsageErrors covers the two shapes of --server and
// --password registry add refuses before ever opening the database: a
// server carrying a scheme, and an empty password.
func TestRegistryAddUsageErrors(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name:       "server with a scheme",
			args:       []string{"--server", "https://registry.example.com", "--username", "acme", "--password", "pw"},
			wantStderr: "--server",
		},
		{
			name:       "empty password",
			args:       []string{"--server", "registry.example.com", "--username", "acme", "--password", ""},
			wantStderr: "--password",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			key := randomKey(t)
			args := append([]string{"registry", "add", "ghcr"}, tc.args...)
			args = append(args, "--secrets-key", key, "--database-url", dsn)
			code, _, stderr := runCLI(t, args...)
			if code != exitUsage {
				t.Fatalf("registry add: exit %d, want %d; stderr: %s", code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, tc.wantStderr) {
				t.Errorf("stderr %q does not contain %q", stderr, tc.wantStderr)
			}

			code, stdout, _ := runCLI(t, "registry", "list", "--database-url", dsn)
			if code != exitOK || strings.Contains(stdout, "ghcr") {
				t.Errorf("registry list shows a registry that should never have been stored:\n%s", stdout)
			}
		})
	}
}

// TestRegistryRemoveCommand covers remove refusing while an application
// still reaches an image with the registry, and succeeding once that
// application is gone.
func TestRegistryRemoveCommand(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "registry", "add", "ghcr",
		"--server", "ghcr.io", "--username", "acme", "--password", "s3cretpass",
		"--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("registry add: exit %d, stderr: %s", code, stderr)
	}
	code, _, stderr := runCLI(t, "app", "add", "web",
		"--project", "shop", "--env", "production", "--kind", "image",
		"--source-ref", "ghcr.io/acme/web:latest", "--registry", "ghcr", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add --registry: exit %d, stderr: %s", code, stderr)
	}

	code, _, stderr = runCLI(t, "registry", "remove", "ghcr", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("removing a registry in use: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "used by") {
		t.Errorf("stderr does not say it is in use:\n%s", stderr)
	}

	if code, _, stderr := runCLI(t, "app", "remove", "web",
		"--project", "shop", "--env", "production", "--database-url", dsn); code != exitOK {
		t.Fatalf("app remove: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "registry", "remove", "ghcr", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("registry remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed ghcr") {
		t.Errorf("registry remove printed:\n%s", stdout)
	}

	code, stdout, _ = runCLI(t, "registry", "list", "--database-url", dsn)
	if code != exitOK || strings.Contains(stdout, "ghcr") {
		t.Errorf("registry list still shows the removed registry:\n%s", stdout)
	}
}

// TestAppAddDockerfileStoresSourceKeys covers app add --kind dockerfile
// writing --dockerfile and --context into the application's source, the two
// keys DeploySourceOf reads that a compose application has no use for.
func TestAppAddDockerfileStoresSourceKeys(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "app", "add", "web",
		"--project", "shop", "--env", "production", "--kind", "dockerfile",
		"--source-ref", "main", "--dockerfile", "docker/Dockerfile.prod", "--context", "services/api",
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add --kind dockerfile: exit %d, stderr: %s", code, stderr)
	}
	appID := parenID(t, stdout)

	app := applicationByID(t, dsn, appID)
	if app.Kind != model.KindDockerfile {
		t.Errorf("Kind = %q, want %q", app.Kind, model.KindDockerfile)
	}
	if got := app.Source["dockerfile"]; got != "docker/Dockerfile.prod" {
		t.Errorf("Source[dockerfile] = %v, want %q", got, "docker/Dockerfile.prod")
	}
	if got := app.Source["context"]; got != "services/api" {
		t.Errorf("Source[context] = %v, want %q", got, "services/api")
	}
}

// TestAppAddBuildpackStoresBuilder covers app add --kind buildpack writing
// --builder into the application's source.
func TestAppAddBuildpackStoresBuilder(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "app", "add", "web",
		"--project", "shop", "--env", "production", "--kind", "buildpack",
		"--source-ref", "main", "--builder", "gcr.io/buildpacks/builder:v1",
		"--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add --kind buildpack: exit %d, stderr: %s", code, stderr)
	}
	appID := parenID(t, stdout)

	app := applicationByID(t, dsn, appID)
	if app.Kind != model.KindBuildpack {
		t.Errorf("Kind = %q, want %q", app.Kind, model.KindBuildpack)
	}
	if got := app.Source["builder"]; got != "gcr.io/buildpacks/builder:v1" {
		t.Errorf("Source[builder] = %v, want %q", got, "gcr.io/buildpacks/builder:v1")
	}
}

// TestAppAddBuildHostRequiresRegistry covers app add refusing a build host
// with no registry: the image it builds has no way to reach the hosts that
// run it otherwise.
func TestAppAddBuildHostRequiresRegistry(t *testing.T) {
	dsn := storetest.DSN(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", "builder-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}

	code, _, stderr := runCLI(t, "app", "add", "web",
		"--project", "shop", "--env", "production", "--kind", "dockerfile",
		"--source-ref", "main", "--build-host", "builder-1", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("app add --build-host with no --registry: exit %d, want %d; stderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "registry") {
		t.Errorf("stderr does not mention a registry:\n%s", stderr)
	}
}

// TestAppSetRegistryAndBuildHost covers app set --registry and --build-host
// resolving onto an application that was created with neither.
func TestAppSetRegistryAndBuildHost(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: exit %d, stderr: %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "host", "add", "builder-1", "--database-url", dsn); code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, "registry", "add", "ghcr",
		"--server", "ghcr.io", "--username", "acme", "--password", "s3cretpass",
		"--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("registry add: exit %d, stderr: %s", code, stderr)
	}
	registryID := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "add", "web",
		"--project", "shop", "--env", "production", "--kind", "dockerfile",
		"--source-ref", "main", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app add: exit %d, stderr: %s", code, stderr)
	}
	appID := parenID(t, stdout)

	code, stdout, stderr = runCLI(t, "app", "set", "web", "--project", "shop", "--env", "production",
		"--registry", "ghcr", "--build-host", "builder-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("app set --registry --build-host: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "application web updated in shop/production") {
		t.Errorf("app set printed:\n%s", stdout)
	}

	app := applicationByID(t, dsn, appID)
	if app.RegistryID != registryID {
		t.Errorf("RegistryID = %q, want %q", app.RegistryID, registryID)
	}
	if app.BuildHostID == "" {
		t.Error("BuildHostID is empty, want the id builder-1 resolved to")
	}
}

// applicationByID opens dsn's default organization and reads one application
// back, the way TestAppAddWithGitSource and TestAppSetChangesOnlyGivenFlags
// verify a write landed as more than an exit code.
func applicationByID(t *testing.T, dsn, appID string) model.Application {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	org, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	app, err := st.Org(org.ID).ApplicationByID(ctx, appID)
	if err != nil {
		t.Fatalf("ApplicationByID: %v", err)
	}
	return app
}
