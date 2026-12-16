package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fakePrivateKey is a string shaped like an OpenSSH container -- the store
// never parses it, so any string round-trips, and this is enough to tell a
// leaked private half from a redacted one.
const fakePrivateKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nfake\n-----END OPENSSH PRIVATE KEY-----"

// gitSourceFixture is a store with a secrets key installed and one project's
// production environment: a key to seal a configuration under, and somewhere
// to hang an application that names a source.
type gitSourceFixture struct {
	st      *store.Store
	org     *store.OrgStore
	project model.Project
	env     model.Environment
}

func newGitSourceFixture(t *testing.T) *gitSourceFixture {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	project, env := projectWithProduction(t, org, "shop")
	return &gitSourceFixture{st: st, org: org, project: project, env: env}
}

// TestAddGitSourceSealsConfiguration is the promise the type itself makes:
// [model.GitSource] carries the public key and the kind and nothing of the
// private half, and [store.OrgStore.GitSourceConfig] is the only read that
// opens it, returning exactly what was sealed.
func TestAddGitSourceSealsConfiguration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newGitSourceFixture(t)

	src, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA ci")
	if err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}
	if src.Kind != model.DeployKeySource {
		t.Errorf("kind = %q, want %q", src.Kind, model.DeployKeySource)
	}

	t.Run("the record carries no private material", func(t *testing.T) {
		encoded, err := json.Marshal(src)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(encoded), "PRIVATE KEY") {
			t.Errorf("the encoded record carries the private key: %s", encoded)
		}
	})

	t.Run("ListGitSources carries the public key and the kind", func(t *testing.T) {
		sources, err := f.org.ListGitSources(ctx)
		if err != nil {
			t.Fatalf("ListGitSources: %v", err)
		}
		if len(sources) != 1 {
			t.Fatalf("sources = %+v, want one", sources)
		}
		if sources[0].PublicKey != src.PublicKey || sources[0].Kind != model.DeployKeySource {
			t.Errorf("sources[0] = %+v", sources[0])
		}
	})

	t.Run("GitSourceByID matches", func(t *testing.T) {
		got, err := f.org.GitSourceByID(ctx, src.ID)
		if err != nil {
			t.Fatalf("GitSourceByID: %v", err)
		}
		if got.PublicKey != src.PublicKey {
			t.Errorf("public key = %q, want %q", got.PublicKey, src.PublicKey)
		}
	})

	t.Run("GitSourceConfig opens exactly what was stored", func(t *testing.T) {
		config, err := f.org.GitSourceConfig(ctx, src.ID)
		if err != nil {
			t.Fatalf("GitSourceConfig: %v", err)
		}
		if config.PrivateKey != fakePrivateKey {
			t.Errorf("private key = %q, want %q", config.PrivateKey, fakePrivateKey)
		}
	})
}

// TestGitSourceNameUniquePerOrganization checks the constraint AddGitSource
// reads as a sentence: a name taken once in an organization is refused
// again, and the same name is free in another.
func TestGitSourceNameUniquePerOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newGitSourceFixture(t)

	if _, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub-1"); err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}
	if _, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub-2"); err == nil {
		t.Error("a duplicate name was accepted")
	}

	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := f.st.Org(other.ID).AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub-3"); err != nil {
		t.Errorf("the same name in another organization was refused: %v", err)
	}
}

// TestGitSourceLookups checks that both GitSourceByID and GitSourceByName
// resolve the same row, and that an unknown one of either wraps
// [store.ErrNotFound].
func TestGitSourceLookups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newGitSourceFixture(t)
	src, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub")
	if err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}

	t.Run("by id", func(t *testing.T) {
		got, err := f.org.GitSourceByID(ctx, src.ID)
		if err != nil || got.ID != src.ID {
			t.Fatalf("GitSourceByID = %+v, %v", got, err)
		}
	})
	t.Run("by name", func(t *testing.T) {
		got, err := f.org.GitSourceByName(ctx, "ci")
		if err != nil || got.ID != src.ID {
			t.Fatalf("GitSourceByName = %+v, %v", got, err)
		}
	})
	t.Run("unknown id", func(t *testing.T) {
		if _, err := f.org.GitSourceByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("GitSourceByID(nope) = %v, want ErrNotFound", err)
		}
	})
	t.Run("unknown name", func(t *testing.T) {
		if _, err := f.org.GitSourceByName(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("GitSourceByName(nope) = %v, want ErrNotFound", err)
		}
	})
}

// TestGitSourcesDoNotCrossOrganizations is the tenancy wall: another
// organization's handle finds nothing of this one's git source, either by id
// or through its sealed configuration, while
// [store.AcrossStore.GitSourceAcrossOrganizations] finds it regardless --
// which is exactly the asymmetry a push webhook's path needs.
func TestGitSourcesDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newGitSourceFixture(t)
	src, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub")
	if err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := f.st.Org(other.ID)

	t.Run("not found by id", func(t *testing.T) {
		if _, err := b.GitSourceByID(ctx, src.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("GitSourceByID = %v, want ErrNotFound", err)
		}
	})
	t.Run("config not found", func(t *testing.T) {
		if _, err := b.GitSourceConfig(ctx, src.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("GitSourceConfig = %v, want ErrNotFound", err)
		}
	})
	t.Run("not listed", func(t *testing.T) {
		sources, err := b.ListGitSources(ctx)
		if err != nil {
			t.Fatalf("ListGitSources: %v", err)
		}
		if len(sources) != 0 {
			t.Errorf("the other organization sees %+v", sources)
		}
	})
	t.Run("found across organizations regardless", func(t *testing.T) {
		got, err := f.st.Across().GitSourceAcrossOrganizations(ctx, src.ID)
		if err != nil {
			t.Fatalf("GitSourceAcrossOrganizations: %v", err)
		}
		if got.ID != src.ID {
			t.Errorf("got = %+v, want id %q", got, src.ID)
		}
	})
}

// TestGitSourceConfigDoesNotOpenAcrossOrganizations is
// TestSecretsRoundTripAndIsolation's isolation promise for a git source's
// configuration: a ciphertext sealed under one organization's derived key
// does not open under another's, even for a row moved there directly on a
// raw connection -- the one way it could ever cross, since no store method
// does.
func TestGitSourceConfigDoesNotOpenAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st := openWithKey(t, dsn, randomKey(t))

	a, err := st.AddOrganization(ctx, "a")
	if err != nil {
		t.Fatalf("add organization a: %v", err)
	}
	b, err := st.AddOrganization(ctx, "b")
	if err != nil {
		t.Fatalf("add organization b: %v", err)
	}
	src, err := st.Org(a.ID).AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub")
	if err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}

	conn := connect(t, dsn)
	runSQL(t, conn, `SELECT set_config('app.across', 'on', false)`)
	const copyRow = `INSERT INTO git_sources
		(id, org_id, kind, name, config_ciphertext, public_key, created_at)
		SELECT 'ffffffff', $1, kind, name, config_ciphertext, public_key, created_at
		FROM git_sources WHERE org_id = $2 AND id = $3`
	if _, err := conn.Exec(ctx, copyRow, b.ID, a.ID, src.ID); err != nil {
		t.Fatalf("copy ciphertext into the other organization: %v", err)
	}
	if _, err := st.Org(b.ID).GitSourceConfig(ctx, "ffffffff"); !errors.Is(err, store.ErrDecrypt) {
		t.Errorf("another organization's read = %v, want ErrDecrypt", err)
	}
}

// TestDeleteGitSourceRefusedWhileApplicationUsesIt checks the sentence
// DeleteGitSource turns the foreign key into: it names the application that
// still clones with the source, and succeeds once that application no
// longer does.
func TestDeleteGitSourceRefusedWhileApplicationUsesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newGitSourceFixture(t)
	src, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub")
	if err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}
	app, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindCompose, SourceID: src.ID,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	err = f.org.DeleteGitSource(ctx, src.ID)
	if err == nil {
		t.Fatal("DeleteGitSource while in use was accepted")
	}
	if !strings.Contains(err.Error(), app.Name) {
		t.Errorf("error = %q, want it to name %q", err, app.Name)
	}

	app.SourceID = ""
	if _, err := f.org.UpdateApplication(ctx, app); err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if err := f.org.DeleteGitSource(ctx, src.ID); err != nil {
		t.Fatalf("DeleteGitSource: %v", err)
	}
	if _, err := f.org.GitSourceByID(ctx, src.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GitSourceByID after delete = %v, want ErrNotFound", err)
	}
}

// TestAddGitSourceNoSecretsKey checks the same rule every sealed write
// makes: with no secrets key installed, AddGitSource fails closed with
// [store.ErrNoSecretsKey] rather than storing the configuration unsealed.
func TestAddGitSourceNoSecretsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	_, err := org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub")
	if !errors.Is(err, store.ErrNoSecretsKey) {
		t.Errorf("AddGitSource with no key = %v, want ErrNoSecretsKey", err)
	}
}

// TestApplicationGitSourceColumns covers the three columns a git source
// gives an application: SourceID, BaseDir and WatchPaths round trip through
// both AddApplication and UpdateApplication, an application that sets none
// of them reads back a SourceID of "" and a WatchPaths that is empty but
// never nil, and ListApplications narrows to a source with
// [store.ApplicationFilter.SourceID].
func TestApplicationGitSourceColumns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newGitSourceFixture(t)
	src, err := f.org.AddGitSource(ctx, model.DeployKeySource, "ci",
		model.GitSourceConfig{PrivateKey: fakePrivateKey}, "pub")
	if err != nil {
		t.Fatalf("AddGitSource: %v", err)
	}

	withSource, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "web", Kind: model.KindCompose,
		SourceID: src.ID, BaseDir: "services/api", WatchPaths: []string{"services/api", "shared"},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if withSource.SourceID != src.ID || withSource.BaseDir != "services/api" {
		t.Fatalf("withSource = %+v", withSource)
	}
	if got := withSource.WatchPaths; len(got) != 2 || got[0] != "services/api" || got[1] != "shared" {
		t.Fatalf("watch paths = %+v", got)
	}

	t.Run("round trips through a read", func(t *testing.T) {
		got, err := f.org.ApplicationByID(ctx, withSource.ID)
		if err != nil {
			t.Fatalf("ApplicationByID: %v", err)
		}
		if got.SourceID != src.ID || got.BaseDir != "services/api" || len(got.WatchPaths) != 2 {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("update replaces them", func(t *testing.T) {
		withSource.BaseDir = "services/web"
		withSource.WatchPaths = []string{"services/web"}
		updated, err := f.org.UpdateApplication(ctx, withSource)
		if err != nil {
			t.Fatalf("UpdateApplication: %v", err)
		}
		if updated.BaseDir != "services/web" || len(updated.WatchPaths) != 1 || updated.WatchPaths[0] != "services/web" {
			t.Errorf("updated = %+v", updated)
		}
		if updated.SourceID != src.ID {
			t.Errorf("source id = %q, want it kept as %q", updated.SourceID, src.ID)
		}
	})

	bare, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "bare", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	t.Run("an application with none reads back empty, not null", func(t *testing.T) {
		if bare.SourceID != "" {
			t.Errorf("source id = %q, want empty", bare.SourceID)
		}
		if bare.WatchPaths == nil {
			t.Error("watch paths is nil, want an empty non-nil slice")
		}
		if len(bare.WatchPaths) != 0 {
			t.Errorf("watch paths = %+v, want none", bare.WatchPaths)
		}
	})

	t.Run("ListApplications narrows by source", func(t *testing.T) {
		apps, err := f.org.ListApplications(ctx, store.ApplicationFilter{SourceID: src.ID})
		if err != nil {
			t.Fatalf("ListApplications: %v", err)
		}
		if len(apps) != 1 || apps[0].ID != withSource.ID {
			t.Errorf("apps = %+v, want just %q", apps, withSource.ID)
		}
	})
}
