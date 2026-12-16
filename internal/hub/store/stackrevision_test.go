package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// addRedis records a Redis database on the fixture's host.
func (f *databaseFixture) addRedis(t *testing.T, org *store.OrgStore, name string) model.Database {
	t.Helper()
	db, err := org.AddDatabase(context.Background(), model.Database{
		ProjectID: f.project.ID, EnvironmentID: f.prod.ID, HostID: f.hostID,
		Name: name, Engine: model.EngineRedis, Version: "7-alpine",
	}, "s3cr3tpassword")
	if err != nil {
		t.Fatalf("AddDatabase(%q): %v", name, err)
	}
	return db
}

func TestMigration035(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()

	t.Run("a row the previous release wrote reads revision 1", func(t *testing.T) {
		// The previous release's INSERT, which names neither new column.
		err := f.st.Exec(ctx, `INSERT INTO databases
			(id, org_id, project_id, environment_id, host_id, name, engine, version,
			 credentials_ciphertext, public_port, status, created_at)
			VALUES ('feedface', $1, $2, $3, $4, 'old', 'redis', '7-alpine', '\x00', NULL, 'running', now())`,
			f.orgID, f.project.ID, f.prod.ID, f.hostID)
		if err != nil {
			t.Fatalf("the previous release's insert: %v", err)
		}
		if got, err := f.org.DatabaseStackRevision(ctx, "feedface"); err != nil || got != 1 {
			t.Errorf("revision = %d, %v, want 1", got, err)
		}
		if got, err := f.org.HostTunnelStackRevision(ctx, f.hostID); err != nil || got != 1 {
			t.Errorf("tunnel revision = %d, %v, want 1", got, err)
		}
	})

	t.Run("running the file again changes nothing", func(t *testing.T) {
		body, err := store.MigrationBody("035_stack_revision.sql")
		if err != nil {
			t.Fatalf("MigrationBody: %v", err)
		}
		created := f.addRedis(t, f.org, "cache")
		if err := f.st.Exec(ctx, body); err != nil {
			t.Fatalf("second run: %v", err)
		}
		if got, err := f.org.DatabaseStackRevision(ctx, created.ID); err != nil || got != model.StackRevisionEnvFile {
			t.Errorf("revision after the second run = %d, %v, want %d", got, err, model.StackRevisionEnvFile)
		}
		if got, _ := f.org.DatabaseStackRevision(ctx, "feedface"); got != 1 {
			t.Errorf("the old row reads %d after the second run, want 1", got)
		}
	})
}

func TestDatabasesAreCreatedAtRevision2(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	for _, engine := range model.DatabaseEngines {
		t.Run(string(engine), func(t *testing.T) {
			db, err := f.org.AddDatabase(ctx, model.Database{
				ProjectID: f.project.ID, EnvironmentID: f.prod.ID, HostID: f.hostID,
				Name: "db_" + string(engine), Engine: engine, Version: "1",
			}, "pw")
			if err != nil {
				t.Fatalf("AddDatabase: %v", err)
			}
			if got, err := f.org.DatabaseStackRevision(ctx, db.ID); err != nil || got != model.StackRevisionEnvFile {
				t.Errorf("revision = %d, %v, want %d", got, err, model.StackRevisionEnvFile)
			}
			if err := f.org.SetDatabaseStackRevision(ctx, db.ID, 1); err != nil {
				t.Fatalf("SetDatabaseStackRevision: %v", err)
			}
			if got, _ := f.org.DatabaseStackRevision(ctx, db.ID); got != 1 {
				t.Errorf("revision after a write = %d, want 1", got)
			}
		})
	}
	if err := f.org.SetDatabaseStackRevision(ctx, "nothere1", 2); err == nil {
		t.Error("writing the revision of a database that does not exist succeeded")
	}
}

func TestStacksToReapplyAcrossOrganizations(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()

	// One organization has a Redis database at 1, a Redis database at 2 and a PostgreSQL database at 1; the
	// other has a Redis database at 1. Each has a Cloudflare tunnel at 1, and the first a relay at 1 as well.
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherOrg := f.st.Org(other.ID)
	otherProject, otherProd := projectWithProduction(t, otherOrg, "theirs")
	otherHost, _, err := otherOrg.AddHost(ctx, "their-host")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := otherOrg.RecordReport(ctx, otherHost.ID, model.HostInfo{AgentVersion: "v9"}, time.Now()); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}

	listed := f.addRedis(t, f.org, "listed")
	done := f.addRedis(t, f.org, "done")
	pg := f.addDatabase(t, "pg", "")
	for _, id := range []string{listed.ID, pg.ID} {
		if err := f.org.SetDatabaseStackRevision(ctx, id, 1); err != nil {
			t.Fatal(err)
		}
	}
	theirs, err := otherOrg.AddDatabase(ctx, model.Database{
		ProjectID: otherProject.ID, EnvironmentID: otherProd.ID, HostID: otherHost.ID,
		Name: "theirs", Engine: model.EngineRedis, Version: "7-alpine",
	}, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if err := otherOrg.SetDatabaseStackRevision(ctx, theirs.ID, 1); err != nil {
		t.Fatal(err)
	}

	cf, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf",
		model.TunnelCredentialConfig{AccountID: "a", ZoneID: "z", APIToken: "t"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.org.SetHostTunnel(ctx, f.hostID, cf.ID, "shop.example.com", "provider-id"); err != nil {
		t.Fatal(err)
	}
	theirCF, err := otherOrg.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf",
		model.TunnelCredentialConfig{AccountID: "a", ZoneID: "z", APIToken: "t"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := otherOrg.SetHostTunnel(ctx, otherHost.ID, theirCF.ID, "theirs.example.com", "p2"); err != nil {
		t.Fatal(err)
	}
	relayHost, _, err := f.org.AddHost(ctx, "behind-nat")
	if err != nil {
		t.Fatal(err)
	}
	relayCred, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "relay-x",
		model.TunnelCredentialConfig{PrivateKey: "k"}, "pub", f.hostID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.org.SetHostTunnel(ctx, relayHost.ID, relayCred.ID, "n.example.com", ""); err != nil {
		t.Fatal(err)
	}

	got, err := f.st.Across().StacksToReapplyAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("StacksToReapplyAcrossOrganizations: %v", err)
	}
	type row struct {
		kind    model.StackKind
		org, id string
	}
	have := map[row]model.StackToReapply{}
	for _, s := range got {
		have[row{s.Kind, s.OrgID, s.ID}] = s
	}
	want := []row{
		{model.StackDatabase, f.orgID, listed.ID},
		{model.StackDatabase, other.ID, theirs.ID},
		{model.StackTunnel, f.orgID, f.hostID},
		{model.StackTunnel, other.ID, otherHost.ID},
	}
	if len(got) != len(want) {
		t.Fatalf("listed %d stacks, want %d: %+v", len(got), len(want), got)
	}
	for _, w := range want {
		if _, ok := have[w]; !ok {
			t.Errorf("%+v is not listed", w)
		}
	}
	for _, absent := range []string{done.ID, pg.ID, relayHost.ID} {
		for _, s := range got {
			if s.ID == absent {
				t.Errorf("%s is listed, want it left out: %+v", absent, s)
			}
		}
	}
	if s := have[row{model.StackDatabase, other.ID, theirs.ID}]; s.OrgName != "other" || s.HostName != "their-host" ||
		s.Name != "theirs" {
		t.Errorf("a row lacks its organization or host: %+v", s)
	}

	t.Run("a tunnel written at 2 leaves the list and a detach brings it back to 1", func(t *testing.T) {
		if err := f.org.SetHostTunnelStackRevision(ctx, f.hostID, 2); err != nil {
			t.Fatal(err)
		}
		after, _ := f.st.Across().StacksToReapplyAcrossOrganizations(ctx)
		if len(after) != len(want)-1 {
			t.Errorf("listed %d after the write, want %d", len(after), len(want)-1)
		}
		if err := f.org.SetHostTunnel(ctx, f.hostID, cf.ID, "shop.example.com", "provider-id"); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.HostTunnelStackRevision(ctx, f.hostID); got != 2 {
			t.Errorf("a route update changed the revision to %d", got)
		}
		if err := f.org.SetHostTunnel(ctx, f.hostID, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.org.HostTunnelStackRevision(ctx, f.hostID); got != 1 {
			t.Errorf("revision after a detach = %d, want 1", got)
		}
	})
}
