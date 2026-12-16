package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// testPassword is the password every registry fixture below seals, distinct
// enough from an ordinary word that a test asserting its absence from a
// listing or a ciphertext is not fooled by a coincidental match.
const testPassword = "s3cr3t-registry-pw"

// registryFixture is a store with a secrets key installed and one project's
// production environment: a key to seal a password under, and somewhere to
// hang an application that names a registry.
type registryFixture struct {
	st      *store.Store
	org     *store.OrgStore
	project model.Project
	env     model.Environment
}

func newRegistryFixture(t *testing.T) *registryFixture {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	project, env := projectWithProduction(t, org, "shop")
	return &registryFixture{st: st, org: org, project: project, env: env}
}

// TestAddRegistrySealsPassword is the promise the type itself makes:
// [model.Registry] carries the server and the username and nothing of the
// password, and [store.OrgStore.RegistryCredential] is the only read that
// opens it, returning exactly what was sealed.
func TestAddRegistrySealsPassword(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRegistryFixture(t)

	reg, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-deploy", Password: testPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	if reg.Server != "registry.example.com" || reg.Username != "svc-deploy" {
		t.Errorf("reg = %+v", reg)
	}

	t.Run("the record carries no password", func(t *testing.T) {
		encoded, err := json.Marshal(reg)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(encoded), testPassword) {
			t.Errorf("the encoded record carries the password: %s", encoded)
		}
	})

	t.Run("ListRegistries carries the server and username, never the password", func(t *testing.T) {
		registries, err := f.org.ListRegistries(ctx)
		if err != nil {
			t.Fatalf("ListRegistries: %v", err)
		}
		if len(registries) != 1 {
			t.Fatalf("registries = %+v, want one", registries)
		}
		if registries[0].Server != reg.Server || registries[0].Username != reg.Username {
			t.Errorf("registries[0] = %+v", registries[0])
		}
		encoded, err := json.Marshal(registries)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(encoded), testPassword) {
			t.Errorf("the listing carries the password: %s", encoded)
		}
	})

	t.Run("RegistryByID matches", func(t *testing.T) {
		got, err := f.org.RegistryByID(ctx, reg.ID)
		if err != nil {
			t.Fatalf("RegistryByID: %v", err)
		}
		if got.Server != reg.Server || got.Username != reg.Username {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("RegistryByName matches", func(t *testing.T) {
		got, err := f.org.RegistryByName(ctx, "docker-hub")
		if err != nil {
			t.Fatalf("RegistryByName: %v", err)
		}
		if got.ID != reg.ID {
			t.Errorf("got = %+v, want id %q", got, reg.ID)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		if _, err := f.org.RegistryByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RegistryByID(nope) = %v, want ErrNotFound", err)
		}
	})

	t.Run("unknown name", func(t *testing.T) {
		if _, err := f.org.RegistryByName(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RegistryByName(nope) = %v, want ErrNotFound", err)
		}
	})

	t.Run("RegistryCredential opens exactly what was stored", func(t *testing.T) {
		cred, err := f.org.RegistryCredential(ctx, reg.ID)
		if err != nil {
			t.Fatalf("RegistryCredential: %v", err)
		}
		if cred.Server != reg.Server || cred.Username != reg.Username || cred.Password != testPassword {
			t.Errorf("cred = %+v", cred)
		}
	})
}

// TestRegistryPasswordNotStoredInClear reads the raw column AddRegistry wrote
// on a connection of its own, the way
// TestGitSourceConfigDoesNotOpenAcrossOrganizations reads config_ciphertext:
// whatever secret_ciphertext holds, it does not hold the password's own
// bytes.
func TestRegistryPasswordNotStoredInClear(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st := openWithKey(t, dsn, randomKey(t))

	a, err := st.AddOrganization(ctx, "a")
	if err != nil {
		t.Fatalf("add organization: %v", err)
	}
	reg, err := st.Org(a.ID).AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-deploy", Password: testPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}

	conn := connect(t, dsn)
	var sealed []byte
	const q = `SELECT secret_ciphertext FROM registries WHERE id = $1`
	if err := conn.QueryRow(ctx, q, reg.ID).Scan(&sealed); err != nil {
		t.Fatalf("read secret_ciphertext: %v", err)
	}
	if bytes.Contains(sealed, []byte(testPassword)) {
		t.Errorf("the sealed ciphertext carries the password in clear: %s", sealed)
	}
}

// TestRegistriesDoNotCrossOrganizations is the tenancy wall: another
// organization's handle finds nothing of this one's registry, whether by id,
// by name, through its listing or through its sealed credential.
func TestRegistriesDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRegistryFixture(t)
	reg, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-deploy", Password: testPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := f.st.Org(other.ID)

	t.Run("not found by id", func(t *testing.T) {
		if _, err := b.RegistryByID(ctx, reg.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RegistryByID = %v, want ErrNotFound", err)
		}
	})
	t.Run("not found by name", func(t *testing.T) {
		if _, err := b.RegistryByName(ctx, "docker-hub"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RegistryByName = %v, want ErrNotFound", err)
		}
	})
	t.Run("credential not found", func(t *testing.T) {
		if _, err := b.RegistryCredential(ctx, reg.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RegistryCredential = %v, want ErrNotFound", err)
		}
	})
	t.Run("not listed", func(t *testing.T) {
		registries, err := b.ListRegistries(ctx)
		if err != nil {
			t.Fatalf("ListRegistries: %v", err)
		}
		if len(registries) != 0 {
			t.Errorf("the other organization sees %+v", registries)
		}
	})
}

// TestRegistryNameUniquePerOrganization checks the constraint AddRegistry
// reads as a sentence: a name taken once in an organization is refused
// again, and the same name is free in another.
func TestRegistryNameUniquePerOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRegistryFixture(t)

	if _, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-1", Password: testPassword,
	}); err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	if _, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-2", Password: testPassword,
	}); err == nil {
		t.Error("a duplicate name was accepted")
	}

	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := f.st.Org(other.ID).AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-3", Password: testPassword,
	}); err != nil {
		t.Errorf("the same name in another organization was refused: %v", err)
	}
}

// TestDeleteRegistryRefusedWhileApplicationUsesIt checks the sentence
// DeleteRegistry turns the foreign key into: it names the application that
// still reaches an image with the registry, and succeeds once that
// application no longer does.
func TestDeleteRegistryRefusedWhileApplicationUsesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRegistryFixture(t)
	reg, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-deploy", Password: testPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	app, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindImage, RegistryID: reg.ID,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	err = f.org.DeleteRegistry(ctx, reg.ID)
	if err == nil {
		t.Fatal("DeleteRegistry while in use was accepted")
	}
	if !strings.Contains(err.Error(), app.Name) {
		t.Errorf("error = %q, want it to name %q", err, app.Name)
	}

	app.RegistryID = ""
	if _, err := f.org.UpdateApplication(ctx, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if err := f.org.DeleteRegistry(ctx, reg.ID); err != nil {
		t.Fatalf("DeleteRegistry: %v", err)
	}
	if _, err := f.org.RegistryByID(ctx, reg.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RegistryByID after delete = %v, want ErrNotFound", err)
	}
}

// TestApplicationRegistryColumns covers the two columns a registry gives an
// application: RegistryID and BuildHostID round trip through both
// AddApplication and UpdateApplication, an application that sets neither
// reads back both empty, and ListApplications narrows to a registry with
// [store.ApplicationFilter.RegistryID].
func TestApplicationRegistryColumns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRegistryFixture(t)
	first, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-1", Password: testPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	second, err := f.org.AddRegistry(ctx, "ghcr", model.RegistryCredential{
		Server: "ghcr.example.com", Username: "svc-2", Password: testPassword,
	})
	if err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	builder, _, err := f.org.AddHost(ctx, "builder-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	app, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindImage,
		RegistryID: first.ID, BuildHostID: builder.ID,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if app.RegistryID != first.ID || app.BuildHostID != builder.ID {
		t.Fatalf("app = %+v", app)
	}

	t.Run("round trips through a read", func(t *testing.T) {
		got, err := f.org.ApplicationByID(ctx, app.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if got.RegistryID != first.ID || got.BuildHostID != builder.ID {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("update replaces the registry and keeps the build host", func(t *testing.T) {
		app.RegistryID = second.ID
		updated, err := f.org.UpdateApplication(ctx, app)
		if err != nil {
			t.Fatalf("UpdateApplication: %v", err)
		}
		if updated.RegistryID != second.ID {
			t.Errorf("registry id = %q, want %q", updated.RegistryID, second.ID)
		}
		if updated.BuildHostID != builder.ID {
			t.Errorf("build host id = %q, want kept as %q", updated.BuildHostID, builder.ID)
		}
	})

	bare, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "bare", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	t.Run("an application with neither reads back empty", func(t *testing.T) {
		if bare.RegistryID != "" {
			t.Errorf("registry id = %q, want empty", bare.RegistryID)
		}
		if bare.BuildHostID != "" {
			t.Errorf("build host id = %q, want empty", bare.BuildHostID)
		}
	})

	t.Run("ListApplications narrows by registry", func(t *testing.T) {
		apps, err := f.org.ListApplications(ctx, store.ApplicationFilter{RegistryID: second.ID})
		if err != nil {
			t.Fatalf("ListApplications: %v", err)
		}
		if len(apps) != 1 || apps[0].ID != app.ID {
			t.Errorf("apps = %+v, want just %q", apps, app.ID)
		}
	})
}

// TestCountRegistriesAcrossOrganizations checks that the count is of every
// registry on the hub, not just one organization's.
func TestCountRegistriesAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRegistryFixture(t)
	if _, err := f.org.AddRegistry(ctx, "docker-hub", model.RegistryCredential{
		Server: "registry.example.com", Username: "svc-1", Password: testPassword,
	}); err != nil {
		t.Fatalf("AddRegistry: %v", err)
	}
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := f.st.Org(other.ID).AddRegistry(ctx, "ghcr", model.RegistryCredential{
		Server: "ghcr.example.com", Username: "svc-2", Password: testPassword,
	}); err != nil {
		t.Fatalf("AddRegistry (other org): %v", err)
	}

	n, err := f.st.Across().CountRegistriesAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("CountRegistriesAcrossOrganizations: %v", err)
	}
	if n != 2 {
		t.Errorf("count = %d, want 2", n)
	}
}
