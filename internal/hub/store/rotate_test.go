package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// sealedHub is one organization holding a value in every sealed column of the rotation inventory that hangs off
// an organization, each written through the store's own writers.
type sealedHub struct {
	dsn     string
	orgID   string
	hostID  string
	appHook string
	appNone string
}

const (
	sealedVariable = "variable-value"
	sealedToken    = "cloud-token-value"
	sealedRegPass  = "registry-password"
	sealedDBPass   = "database-password"
	sealedS3Secret = "storage-secret-value"
	sealedEngURL   = "postgres://engine:secret@db.example.com/orders"
)

// seedSealedHub writes one value into every organization column under key.
func seedSealedHub(t *testing.T, key string) sealedHub {
	t.Helper()
	ctx := context.Background()
	h := sealedHub{dsn: storetest.DSN(t)}
	st := openWithKey(t, h.dsn, key)
	rec, err := st.AddOrganization(ctx, "sealed")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	h.orgID = rec.ID
	org := st.Org(rec.ID)
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	set(t, org, model.Variable{Scope: model.OrganizationScope, Name: "V", Value: sealedVariable})
	_, err = org.AddCloudCredential(ctx, model.Hetzner, "prod", sealedToken)
	must("AddCloudCredential", err)
	_, err = org.AddGitSource(ctx, model.DeployKeySource, "ci", model.GitSourceConfig{PrivateKey: fakePrivateKey},
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA ci")
	must("AddGitSource", err)
	_, err = org.AddRegistry(ctx, "hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "bot", Password: sealedRegPass})
	must("AddRegistry", err)
	_, err = org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf",
		model.TunnelCredentialConfig{AccountID: "acct", ZoneID: "zone", APIToken: cloudflareAPIToken}, "", "")
	must("AddTunnelCredential", err)

	project, env := projectWithProduction(t, org, "shop")
	host, _, err := org.AddHost(ctx, "db-1")
	must("AddHost", err)
	h.hostID = host.ID
	db, err := org.AddDatabase(ctx, model.Database{
		ProjectID: project.ID, EnvironmentID: env.ID, HostID: host.ID,
		Name: "orders", Engine: model.EnginePostgreSQL, Version: "18-alpine",
	}, sealedDBPass)
	must("AddDatabase", err)
	_, err = org.AddStorageTarget(ctx, model.StorageTarget{
		Name: "s3", Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "backups", AccessKeyID: "AKIA",
	}, sealedS3Secret)
	must("AddStorageTarget", err)
	_, _, err = org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: host.ID, Kind: model.EngineKindPostgreSQL, Name: "external", URL: sealedEngURL})
	must("SetEngineTarget with a URL", err)
	_, _, err = org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: host.ID, Kind: model.EngineKindPostgreSQL, Name: "managed", DatabaseID: db.ID})
	must("SetEngineTarget with a database", err)
	h.appHook = addApp(t, org, project.ID, env.ID, "with-hook")
	h.appNone = addApp(t, org, project.ID, env.ID, "without-hook")
	_, err = org.SetHookSecret(ctx, h.appHook)
	must("SetHookSecret", err)
	return h
}

func addApp(t *testing.T, org *store.OrgStore, projectID, envID, name string) string {
	t.Helper()
	app, err := org.AddApplication(context.Background(), model.Application{
		ProjectID: projectID, EnvironmentID: envID, Name: name, Kind: model.KindCompose})
	if err != nil {
		t.Fatalf("AddApplication(%s): %v", name, err)
	}
	return app.ID
}

// sealedReads is one reader per organization column, each of which opens the ciphertext of its own column.
func (h sealedHub) sealedReads(t *testing.T, st *store.Store) []struct {
	column string
	read   func(context.Context) error
} {
	t.Helper()
	org := st.Org(h.orgID)
	first := func(t *testing.T, ids []string) string {
		t.Helper()
		if len(ids) == 0 {
			t.Fatal("seeded hub lost a row")
		}
		return ids[0]
	}
	return []struct {
		column string
		read   func(context.Context) error
	}{
		{"variables", func(ctx context.Context) error {
			_, err := org.ListVariables(ctx, store.VariableFilter{})
			return err
		}},
		{"cloud_credentials", func(ctx context.Context) error {
			list, err := org.ListCloudCredentials(ctx)
			if err != nil {
				return err
			}
			_, _, err = org.CloudCredentialToken(ctx, first(t, ids(list, func(c model.CloudCredential) string { return c.ID })))
			return err
		}},
		{"git_sources", func(ctx context.Context) error {
			list, err := org.ListGitSources(ctx)
			if err != nil {
				return err
			}
			_, err = org.GitSourceConfig(ctx, first(t, ids(list, func(c model.GitSource) string { return c.ID })))
			return err
		}},
		{"registries", func(ctx context.Context) error {
			list, err := org.ListRegistries(ctx)
			if err != nil {
				return err
			}
			_, err = org.RegistryCredential(ctx, first(t, ids(list, func(c model.Registry) string { return c.ID })))
			return err
		}},
		{"tunnel_credentials", func(ctx context.Context) error {
			list, err := org.ListTunnelCredentials(ctx)
			if err != nil {
				return err
			}
			_, err = org.TunnelCredentialConfig(ctx, first(t, ids(list, func(c model.TunnelCredential) string { return c.ID })))
			return err
		}},
		{"databases", func(ctx context.Context) error {
			dbs, err := org.DatabasesOnHost(ctx, h.hostID)
			if err != nil {
				return err
			}
			_, err = org.DatabasePassword(ctx, first(t, ids(dbs, func(d model.Database) string { return d.ID })))
			return err
		}},
		{"storage_targets", func(ctx context.Context) error {
			target, err := org.StorageTargetByName(ctx, "s3")
			if err != nil {
				return err
			}
			_, err = org.StorageTargetSecret(ctx, target.ID)
			return err
		}},
		{"engine_targets", func(ctx context.Context) error {
			_, err := org.EngineTargetSpecs(ctx, h.hostID)
			return err
		}},
		{"applications", func(ctx context.Context) error {
			_, err := org.HookSecret(ctx, h.appHook)
			return err
		}},
	}
}

func ownCount(t *testing.T, r store.Rotation, orgID string) store.RotationCount {
	t.Helper()
	for _, c := range r.Organizations {
		if c.OrgID == orgID {
			return c
		}
	}
	t.Fatalf("the rotation has no count for organization %s", orgID)
	return store.RotationCount{}
}

func ids[T any](list []T, id func(T) string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, id(v))
	}
	return out
}

// TestRotationCoversEverySealedColumn is the defect behind issue 199: a rotation re-encrypted five of the nine
// organization columns and left the rest under a key nothing holds afterwards.
func TestRotationCoversEverySealedColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, second := randomKey(t), randomKey(t)
	h := seedSealedHub(t, first)
	st := openWithKey(t, h.dsn, first)

	rotation, err := st.RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	c := ownCount(t, rotation, h.orgID)
	counts := []struct {
		kind          string
		got, wantDone int
	}{
		{"variables", c.Variables, 1}, {"cloud credentials", c.CloudCredentials, 1},
		{"git sources", c.GitSources, 1}, {"registries", c.Registries, 1},
		{"tunnel credentials", c.TunnelCredentials, 1}, {"databases", c.Databases, 1},
		{"storage targets", c.StorageTargets, 1}, {"engine targets", c.EngineTargets, 1},
		{"hook secrets", c.HookSecrets, 1},
	}
	for _, tt := range counts {
		t.Run("counts "+tt.kind, func(t *testing.T) {
			if tt.got != tt.wantDone {
				t.Errorf("re-encrypted %d %s, want %d", tt.got, tt.kind, tt.wantDone)
			}
		})
	}

	fresh := openWithKey(t, h.dsn, second)
	stale := openWithKey(t, h.dsn, first)
	for i, r := range h.sealedReads(t, fresh) {
		t.Run("new key opens "+r.column, func(t *testing.T) {
			if err := r.read(ctx); err != nil {
				t.Errorf("read under the new key: %v", err)
			}
		})
		t.Run("old key does not open "+r.column, func(t *testing.T) {
			if err := h.sealedReads(t, stale)[i].read(ctx); !errors.Is(err, store.ErrDecrypt) {
				t.Errorf("read under the old key = %v, want ErrDecrypt", err)
			}
		})
	}

	t.Run("values read back unchanged", func(t *testing.T) {
		org := fresh.Org(h.orgID)
		dbs, err := org.DatabasesOnHost(ctx, h.hostID)
		if err != nil || len(dbs) != 1 {
			t.Fatalf("DatabasesOnHost: %v (%d)", err, len(dbs))
		}
		if got, err := org.DatabasePassword(ctx, dbs[0].ID); err != nil || got != sealedDBPass {
			t.Errorf("database password changed or unreadable: %v", err)
		}
		target, err := org.StorageTargetByName(ctx, "s3")
		if err != nil {
			t.Fatalf("StorageTargetByName: %v", err)
		}
		if got, err := org.StorageTargetSecret(ctx, target.ID); err != nil || got != sealedS3Secret {
			t.Errorf("storage secret changed or unreadable: %v", err)
		}
		spec, err := org.EngineTargetSpecs(ctx, h.hostID)
		if err != nil {
			t.Fatalf("EngineTargetSpecs: %v", err)
		}
		var urls int
		for _, tg := range spec.Targets {
			if tg.URL == sealedEngURL {
				urls++
			}
		}
		if urls != 1 {
			t.Errorf("%d engine targets carry the original URL, want 1", urls)
		}
		if _, err := org.HookSecret(ctx, h.appHook); err != nil {
			t.Errorf("hook secret unreadable: %v", err)
		}
		if _, err := org.HookSecret(ctx, h.appNone); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("an application with no hook = %v, want ErrNotFound", err)
		}
	})

	t.Run("a second run changes nothing", func(t *testing.T) {
		again, err := openWithKey(t, h.dsn, first).RotateSecretsKey(ctx, second)
		if err != nil {
			t.Fatalf("second RotateSecretsKey: %v", err)
		}
		a := ownCount(t, again, h.orgID)
		if a.Databases+a.StorageTargets+a.EngineTargets+a.HookSecrets != 0 ||
			a.SkippedDatabases != 1 || a.SkippedStorageTargets != 1 || a.SkippedEngineTargets != 1 ||
			a.SkippedHookSecrets != 1 {
			t.Errorf("second run = %+v, want every new kind skipped and none re-encrypted", a)
		}
	})
}

// TestRotationDoesNotPutAnOlderValueBack is the lost update of issue 199: a value the hub writes between the
// rotation's read of a table and its update must be kept.
func TestRotationDoesNotPutAnOlderValueBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, second := randomKey(t), randomKey(t)
	h := seedSealedHub(t, first)
	runner := openWithKey(t, h.dsn, first)
	writer := openWithKey(t, h.dsn, first)

	var fired int
	runner.OnRotationRead(func(orgID, table string) {
		if orgID != h.orgID || table != "variables" {
			return
		}
		fired++
		set(t, writer.Org(h.orgID), model.Variable{Scope: model.OrganizationScope, Name: "V", Value: "written-meanwhile"})
	})
	rotation, err := runner.RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("RotateSecretsKey: %v", err)
	}
	if fired == 0 {
		t.Fatal("the hook never ran")
	}
	c := ownCount(t, rotation, h.orgID)
	if c.Variables != 0 || c.SkippedVariables != 1 {
		t.Errorf("variables re-encrypted %d, skipped %d, want 0 and 1", c.Variables, c.SkippedVariables)
	}

	value := func(key string) (string, error) {
		vars, err := openWithKey(t, h.dsn, key).Org(h.orgID).ListVariables(ctx, store.VariableFilter{})
		if err != nil || len(vars) != 1 {
			return "", errors.Join(err, errors.New("want one variable"))
		}
		return vars[0].Value, nil
	}
	if got, err := value(first); err != nil || got != "written-meanwhile" {
		t.Fatalf("after the run the variable holds %q, %v; want the value written meanwhile", got, err)
	}

	runner.OnRotationRead(nil)
	again, err := openWithKey(t, h.dsn, first).RotateSecretsKey(ctx, second)
	if err != nil {
		t.Fatalf("second RotateSecretsKey: %v", err)
	}
	if n := ownCount(t, again, h.orgID).Variables; n != 1 {
		t.Errorf("the second run moved %d variables, want 1", n)
	}
	if got, err := value(second); err != nil || got != "written-meanwhile" {
		t.Errorf("after the second run the variable holds %q, %v", got, err)
	}
}
