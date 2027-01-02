package store_test

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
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
		if n := count(t, st, `SELECT count(*) FROM cloud_servers WHERE id = 'feedface' AND project_id IS NULL
			AND environment_id IS NULL`); n != 1 {
			t.Error("the older row has a placement")
		}
	})

	t.Run("running the file again changes nothing", func(t *testing.T) {
		if err := st.Exec(ctx, `INSERT INTO projects (id, org_id, name, created_at) VALUES ('5c5dd082', $1, 'shop',
			now())`, org.ID); err != nil {
			t.Fatal(err)
		}
		if err := st.Exec(ctx, `UPDATE cloud_servers SET project_id = '5c5dd082' WHERE id = 'feedface'`); err != nil {
			t.Fatal(err)
		}
		body, err := store.MigrationBody("037_cloud_server_placement.sql")
		if err != nil {
			t.Fatalf("MigrationBody: %v", err)
		}
		if err := st.Exec(ctx, body); err != nil {
			t.Fatalf("second run: %v", err)
		}
		if n := count(t, st, `SELECT count(*) FROM cloud_servers WHERE project_id = '5c5dd082'`); n != 1 {
			t.Error("the second run changed the placement")
		}
	})
}
