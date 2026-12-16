package store_test

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

func TestMigration037CloudServerPlacement(t *testing.T) {
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, err := store.OpenThrough(ctx, dsn, "035_stack_revision.sql")
	if err != nil {
		t.Fatalf("migrations up to 035: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	org, err := st.AddOrganization(ctx, "before")
	if err != nil {
		t.Fatal(err)
	}
	// The previous release's INSERT, which names neither new column.
	const insert = `INSERT INTO cloud_servers
		(id, org_id, provider, provider_id, name, region, size, image, ipv4, status, created_at)
		VALUES ('feedface', $1, 'hetzner', '', 'old', 'fsn1', 'cx22', 'ubuntu', '', 'running', now())`
	if err := st.Exec(ctx, insert, org.ID); err != nil {
		t.Fatalf("a row written before the migration: %v", err)
	}
	if _, err := st.ApplyMigration(ctx, "037_cloud_server_placement.sql"); err != nil {
		t.Fatalf("migration 037: %v", err)
	}

	t.Run("an older row reads both columns as none", func(t *testing.T) {
		got, err := st.Org(org.ID).CloudServerByID(ctx, "feedface")
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.ProjectID != "" || got.EnvironmentID != "" {
			t.Errorf("placement = %q/%q, want none", got.ProjectID, got.EnvironmentID)
		}
	})

	t.Run("running the file again changes nothing", func(t *testing.T) {
		project, err := st.Org(org.ID).AddProject(ctx, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Exec(ctx, `UPDATE cloud_servers SET project_id = $1 WHERE id = 'feedface'`, project.ID); err != nil {
			t.Fatal(err)
		}
		body, err := store.MigrationBody("037_cloud_server_placement.sql")
		if err != nil {
			t.Fatalf("MigrationBody: %v", err)
		}
		if err := st.Exec(ctx, body); err != nil {
			t.Fatalf("second run: %v", err)
		}
		got, err := st.Org(org.ID).CloudServerByID(ctx, "feedface")
		if err != nil || got.ProjectID != project.ID {
			t.Errorf("project after the second run = %q, %v, want %q", got.ProjectID, err, project.ID)
		}
	})
}
