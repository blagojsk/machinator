package store_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The tables below are of features that no longer write them. Their constraints, cascades and migrations hold for the
// rows an earlier release left, and for that release itself when it runs on this schema again.

func TestDatabasesOfAnEarlierRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _, org, rows := earlierStore(t)
	web, err := org.HostByName(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	theirs := st.Org(other.ID)
	list := func(o *store.OrgStore, environment string) func() ([]model.Database, error) {
		return func() ([]model.Database, error) { return o.ListDatabases(ctx, environment) }
	}
	on := func(o *store.OrgStore, host string) func() ([]model.Database, error) {
		return func() ([]model.Database, error) { return o.DatabasesOnHost(ctx, host) }
	}
	for _, tc := range []struct {
		name string
		read func() ([]model.Database, error)
		want []string
	}{
		{"every environment, by name", list(org, ""), []string{rows.One.Database, rows.Two.Database}},
		{"one environment", list(org, rows.Two.Environment), []string{rows.Two.Database}},
		{"on the host they are on", on(org, web.ID), []string{rows.One.Database, rows.Two.Database}},
		{"on another host", on(org, "nope"), nil},
		{"another organization lists none", list(theirs, ""), nil},
		{"another organization finds none on the host", on(theirs, web.ID), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.read()
			if err != nil || got == nil {
				t.Fatalf("read = %v, %v, want a slice", got, err)
			}
			var ids []string
			for _, d := range got {
				ids = append(ids, d.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("databases = %v, want %v", ids, tc.want)
			}
		})
	}
	t.Run("every column", func(t *testing.T) {
		got, err := org.ListDatabases(ctx, rows.One.Environment)
		if err != nil || len(got) != 1 {
			t.Fatalf("ListDatabases = %+v, %v", got, err)
		}
		d := got[0]
		if d.ProjectID != rows.One.Project || d.HostID != web.ID || d.Name != "cache" || d.Engine != "postgresql" ||
			d.Version != "18-alpine" || d.PublicPort != 15432 || d.Status != "running" || d.CreatedAt.IsZero() {
			t.Errorf("database = %+v", d)
		}
	})
}

func TestEngineTablesConstraints(t *testing.T) {
	st, orgID, org, rows := earlierStore(t)
	ctx := context.Background()
	host := addHost(t, org, "db-1")
	insert := `INSERT INTO engine_targets (id, org_id, host_id, kind, name, database_id, url_ciphertext, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now())`
	cipher := []byte("sealed")
	nilBytes := []byte(nil)
	tests := []struct {
		name    string
		kind    string
		db      any
		cipher  []byte
		refused bool
	}{
		{"postgresql with a database", "postgresql", rows.One.Database, nilBytes, false},
		{"postgresql with a URL", "postgresql", nil, cipher, false},
		{"postgresql with both", "postgresql", rows.One.Database, cipher, true},
		{"postgresql with neither", "postgresql", nil, nilBytes, true},
		{"nginx naming a database", "nginx", rows.One.Database, nilBytes, true},
		{"nginx with a URL", "nginx", nil, cipher, false},
		{"nginx with neither", "nginx", nil, nilBytes, false},
		{"a kind of mysql", "mysql", nil, cipher, true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := string(rune('a'+i)) + "0000000"
			err := st.Exec(ctx, insert, id, orgID, host, tt.kind, "t"+id, tt.db, tt.cipher)
			if tt.refused && err == nil {
				t.Error("the database accepted the row")
			}
			if !tt.refused && err != nil {
				t.Errorf("the database refused the row: %v", err)
			}
		})
	}
}

func TestEngineTablesCascade(t *testing.T) {
	st, _, org, rows := earlierStore(t)
	ctx := context.Background()
	left := func(table string) int { return count(t, st, `SELECT COUNT(*) FROM `+table) }
	if left("engine_targets") != 3 || left("postgresql_samples") == 0 || left("nginx_samples") == 0 {
		t.Fatal("the rows of an earlier release hold no targets or no samples")
	}
	if err := st.Exec(ctx, `DELETE FROM databases WHERE id = $1`, rows.One.Database); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM engine_targets WHERE id = $1`, rows.EngineTarget); n != 0 {
		t.Errorf("deleting the database left %d of its targets", n)
	}
	if n := left("postgresql_samples"); n != 0 {
		t.Errorf("deleting the target left %d samples", n)
	}
	web, err := org.HostByName(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := org.RemoveHost(ctx, web.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"engine_targets", "nginx_samples"} {
		if n := left(table); n != 0 {
			t.Errorf("deleting the host left %d rows in %s", n, table)
		}
	}
}

// TestEarlierMigrationsRunTwice runs the files of these tables again over the rows of an earlier release.
func TestEarlierMigrationsRunTwice(t *testing.T) {
	for _, tc := range []struct {
		file     string
		tables   []string
		policies int
	}{
		{"032_engine_metrics.sql", []string{"engine_targets", "postgresql_samples", "nginx_samples",
			"postgresql_samples_5m", "postgresql_samples_1h", "nginx_samples_5m", "nginx_samples_1h"}, 7},
		{"035_stack_revision.sql", []string{"databases", "hosts"}, 2},
		{"036_more_databases.sql", []string{"databases"}, 1},
		{"038_previews.sql", []string{"previews", "preview_settings"}, 2},
	} {
		t.Run(tc.file, func(t *testing.T) {
			st, _, _, _ := earlierStore(t)
			ctx := context.Background()
			policies := func() int {
				return count(t, st, `SELECT COUNT(*) FROM pg_policies WHERE tablename = ANY ($1)`, tc.tables)
			}
			if n := policies(); n != tc.policies {
				t.Fatalf("the tables have %d policies, want %d", n, tc.policies)
			}
			before := storetest.Rows(t, st)
			body, err := store.MigrationBody(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Exec(ctx, body); err != nil {
				t.Fatalf("the file run a second time: %v", err)
			}
			if n := policies(); n != tc.policies {
				t.Errorf("a second run changed the policies from %d to %d", tc.policies, n)
			}
			if !maps.Equal(storetest.Rows(t, st), before) {
				t.Error("a second run changed a row")
			}
		})
	}
}

func TestMigration035(t *testing.T) {
	st, orgID, org, rows := earlierStore(t)
	ctx := context.Background()
	host := addHost(t, org, "db-1")
	// The INSERT of the release before the column, which names it nowhere.
	err := st.Exec(ctx, `INSERT INTO databases
		(id, org_id, project_id, environment_id, host_id, name, engine, version,
		 credentials_ciphertext, public_port, status, created_at)
		VALUES ('feedface', $1, $2, $3, $4, 'old', 'redis', '7-alpine', '\x00', NULL, 'running', now())`,
		orgID, rows.One.Project, rows.One.Environment, host)
	if err != nil {
		t.Fatalf("the insert of the release before: %v", err)
	}
	if n := count(t, st, `SELECT stack_revision FROM databases WHERE id = 'feedface'`); n != 1 {
		t.Errorf("revision = %d, want 1", n)
	}
	if n := count(t, st, `SELECT tunnel_stack_revision FROM hosts WHERE id = $1`, host); n != 1 {
		t.Errorf("tunnel revision = %d, want 1", n)
	}
}

func TestMigration036(t *testing.T) {
	st, orgID, org, rows := earlierStore(t)
	ctx := context.Background()
	host := addHost(t, org, "db-1")
	insert := func(id, engine string) error {
		return st.Exec(ctx, `INSERT INTO databases (id, org_id, project_id, environment_id, host_id, name, engine, version,
			credentials_ciphertext, status, created_at) VALUES ($1, $2, $3, $4, $5, $6, $6, '7', '\x00'::bytea, 'running',
			now())`, id, orgID, rows.One.Project, rows.One.Environment, host, engine)
	}
	if err := insert("feedface", "mariadb"); err != nil {
		t.Errorf("mariadb: %v", err)
	}
	if err := insert("deadbeef", "mongodb"); err == nil || !strings.Contains(err.Error(), "databases_engine_check") {
		t.Errorf("mongodb: %v, want a violation of databases_engine_check", err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM pg_constraint WHERE conrelid = 'databases'::regclass
		AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%engine%'`); n != 1 {
		t.Errorf("%d checks on engine, want 1", n)
	}
}

func TestPreviewChecks(t *testing.T) {
	st, orgID, _, rows := earlierStore(t)
	ctx := context.Background()
	const setting = `INSERT INTO preview_settings (org_id, application_id, %s, created_at, updated_at)
		VALUES ($1, $2, %s, now(), now())`
	const row = `INSERT INTO previews (org_id, id, base_application_id, kind, status, %s, created_at, updated_at)
		VALUES ($1, $3, $2, %s, now(), now())`
	tests := []struct {
		name  string
		query string
	}{
		{"max_count 0", fmt.Sprintf(setting, "max_count", "0")},
		{"max_count 21", fmt.Sprintf(setting, "max_count", "21")},
		{"max_age_days 0", fmt.Sprintf(setting, "max_age_days", "0")},
		{"max_age_days 91", fmt.Sprintf(setting, "max_age_days", "91")},
		{"cpus 0", fmt.Sprintf(setting, "cpus", "0")},
		{"memory 16777215", fmt.Sprintf(setting, "memory", "16777215")},
		{"kind", fmt.Sprintf(row, "removal_reason", "'tag', 'active', ''")},
		{"status", fmt.Sprintf(row, "removal_reason", "'branch', 'gone', ''")},
		{"removal_reason", fmt.Sprintf(row, "removal_reason", "'branch', 'active', 'because'")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := []any{orgID, rows.Two.Application}
			if strings.Contains(tt.query, "$3") {
				args = append(args, "aaaaaaaa")
			}
			err := st.Exec(ctx, tt.query, args...)
			if err == nil || !strings.Contains(err.Error(), "check constraint") {
				t.Errorf("err = %v, want a check constraint violation", err)
			}
		})
	}
	t.Run("the edges are accepted", func(t *testing.T) {
		const q = `INSERT INTO preview_settings (org_id, application_id, max_count, max_age_days, cpus, memory,
			created_at, updated_at) VALUES ($1, $2, 20, 90, 64, 16777216, now(), now())`
		if err := st.Exec(ctx, q, orgID, rows.Two.Application); err != nil {
			t.Errorf("edges refused: %v", err)
		}
	})
}

func TestPreviewForeignKeysRefuseAndCascade(t *testing.T) {
	st, orgID, org, rows := earlierStore(t)
	ctx := context.Background()

	for name, id := range map[string]string{
		"a base application with a preview": rows.One.Application,
		"a preview's own application":       rows.Preview.Application,
	} {
		t.Run(name+" is not deleted", func(t *testing.T) {
			if err := st.Exec(ctx, `DELETE FROM applications WHERE id = $1`, id); err == nil {
				t.Error("it was deleted")
			}
		})
	}
	t.Run("the keys are NO ACTION and not RESTRICT", func(t *testing.T) {
		n := count(t, st, `SELECT COUNT(*) FROM pg_constraint WHERE conrelid = 'previews'::regclass
			AND contype = 'f' AND confdeltype = 'a' AND confrelid = 'applications'::regclass`)
		if n != 2 {
			t.Errorf("%d foreign keys on applications are NO ACTION, want 2", n)
		}
	})
	t.Run("deleting an application deletes its settings", func(t *testing.T) {
		if err := st.Exec(ctx, `INSERT INTO preview_settings (org_id, application_id, created_at, updated_at)
			VALUES ($1, $2, now(), now())`, orgID, rows.Two.Application); err != nil {
			t.Fatal(err)
		}
		if err := org.DeleteApplication(ctx, rows.Two.Application); err != nil {
			t.Fatal(err)
		}
		if n := count(t, st, `SELECT COUNT(*) FROM preview_settings WHERE application_id = $1`,
			rows.Two.Application); n != 0 {
			t.Errorf("%d settings rows are left", n)
		}
	})
	t.Run("deleting the organization removes every row of both tables in one statement", func(t *testing.T) {
		if err := st.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, orgID); err != nil {
			t.Fatalf("the organization was refused: %v", err)
		}
		for _, table := range []string{"previews", "preview_settings", "applications"} {
			if n := count(t, st, `SELECT COUNT(*) FROM `+table+` WHERE org_id = $1`, orgID); n != 0 {
				t.Errorf("%d rows of %s are left", n, table)
			}
		}
	})
}
