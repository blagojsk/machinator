package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// aboveTenancy is every table that is deliberately not scoped by an
// organization, each with the reason it is not. Every other table in the
// database has to carry org_id and a policy, which is what the test below
// asserts -- so a table added later without them fails here rather than in
// production.
var aboveTenancy = map[string]string{
	"organizations":     "the tenant itself; it is what everything else is scoped by",
	"users":             "a person, who may belong to several organizations",
	"memberships":       "which is the scoping, so it cannot be scoped by itself",
	"invitations":       "an offer of a membership, made before there is one",
	"sessions":          "a sign-in belongs to a user, not to an organization",
	"recovery_codes":    "how a person signs in without their authenticator, and a person is above tenancy as users are",
	"schema_migrations": "the migration ledger, which is the database's own",
	"plans":             "the price list: the same rows for every organization, written by the operator",
	"billing_events":    "the provider's delivery ledger, keyed by an event id that arrives before any organization is known",
	"hub_settings":      "what the running hub is, written by the hub and read by the operator's own commands",
	"secrets_keys":      "the hub's own data keys, which seal the rows of every organization and of users",
	"oauth_clients":     "a client registers before anyone has consented, so it belongs to no organization until a grant names one",
}

func TestSchemaScopesEveryTenantTable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	conn := connect(t, dsn)
	rows, err := conn.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename`)
	if err != nil {
		t.Fatalf("read pg_tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("read pg_tables: %v", err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("read pg_tables: %v", err)
	}
	if len(tables) < len(aboveTenancy) {
		t.Fatalf("found %d tables, which cannot be the whole schema", len(tables))
	}

	for _, table := range tables {
		if _, exempt := aboveTenancy[table]; exempt {
			continue
		}
		t.Run(table, func(t *testing.T) {
			var hasOrgID bool
			const column = `SELECT EXISTS (SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'org_id')`
			if err := conn.QueryRow(ctx, column, table).Scan(&hasOrgID); err != nil {
				t.Fatalf("read columns: %v", err)
			}
			if !hasOrgID {
				t.Error("no org_id column")
			}

			var enabled, forced bool
			const security = `SELECT relrowsecurity, relforcerowsecurity FROM pg_class
				WHERE oid = ('public.' || $1)::regclass`
			if err := conn.QueryRow(ctx, security, table).Scan(&enabled, &forced); err != nil {
				t.Fatalf("read pg_class: %v", err)
			}
			if !enabled {
				t.Error("row level security is not enabled")
			}
			// Without FORCE the policies would not apply to the role that owns
			// the tables, which on a self-hosted hub is the role the hub
			// connects as.
			if !forced {
				t.Error("row level security is not forced")
			}

			var policies int
			const count = `SELECT COUNT(*) FROM pg_policies WHERE schemaname = 'public' AND tablename = $1`
			if err := conn.QueryRow(ctx, count, table).Scan(&policies); err != nil {
				t.Fatalf("read pg_policies: %v", err)
			}
			if policies == 0 {
				t.Error("no policy")
			}
		})
	}
}

func TestRowLevelSecurityHidesOtherOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	a, err := st.AddOrganization(ctx, "a")
	if err != nil {
		t.Fatalf("add organization a: %v", err)
	}
	b, err := st.AddOrganization(ctx, "b")
	if err != nil {
		t.Fatalf("add organization b: %v", err)
	}
	if _, _, err := st.Org(a.ID).AddHost(ctx, "web-1"); err != nil {
		t.Fatalf("add host: %v", err)
	}

	// The store's own pool connects as the fixture's superuser, and PostgreSQL
	// puts superusers outside row-level security entirely -- so asking it
	// would test nothing. This asks as an ordinary role instead, which is what
	// a hub connects as in production.
	conn := connect(t, dsn)
	role := probeRole(t, conn)
	runSQL(t, conn, `SET ROLE `+role)

	for _, tc := range []struct {
		name    string
		setting string // "" leaves app.org_id unset
		want    int
	}{
		{name: "unset", setting: "", want: 0},
		{name: "other organization", setting: b.ID, want: 0},
		{name: "own organization", setting: a.ID, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setting != "" {
				if _, err := conn.Exec(ctx, `SELECT set_config('app.org_id', $1, false)`, tc.setting); err != nil {
					t.Fatalf("set app.org_id: %v", err)
				}
			}
			var n int
			if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM hosts`).Scan(&n); err != nil {
				t.Fatalf("count hosts: %v", err)
			}
			if n != tc.want {
				t.Errorf("hosts visible = %d, want %d", n, tc.want)
			}
		})
	}
}

// connect opens one raw connection to the test database, for the questions
// that are about the database itself rather than about anything the store
// does with it.
func connect(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	return conn
}

// probeRole creates an ordinary role with nothing but SELECT on hosts and
// returns its name, dropping it when the test ends. A role is cluster-wide
// rather than per database, so the name carries randomness and the cleanup
// gives back the grants before the role goes -- otherwise the second run of
// this test would find the first one's role still there.
func probeRole(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	// CREATE ROLE takes no parameters, so the name is interpolated. It is this
	// function's own hex, which is why that is safe here and nowhere else.
	role := "rls_probe_" + randomSuffix(t)
	runSQL(t, conn, `CREATE ROLE `+role)
	runSQL(t, conn, `GRANT SELECT ON hosts TO `+role)
	t.Cleanup(func() {
		runSQL(t, conn, `RESET ROLE`)
		runSQL(t, conn, `DROP OWNED BY `+role)
		runSQL(t, conn, `DROP ROLE `+role)
	})
	return role
}

// runSQL runs one statement on a raw connection, for the handful of things
// a test has to do that no store method does.
func runSQL(t *testing.T, conn *pgx.Conn, statement string) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func randomSuffix(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	return hex.EncodeToString(b)
}

// notSealed is every BYTEA column that holds no value sealed under the secrets key, with the reason.
var notSealed = map[string]string{
	"secrets_keys.wrapped": "a data key sealed under the key file's key, never under a data key",
}

// unclassifiedByteaColumns names every BYTEA column in schema public that is neither in the rotation inventory nor
// in exceptions.
func unclassifiedByteaColumns(ctx context.Context, conn *pgx.Conn, exceptions map[string]string) ([]string, error) {
	classified := map[string]bool{}
	for _, c := range store.SealedColumns() {
		classified[c] = true
	}
	for c := range exceptions {
		classified[c] = true
	}
	rows, err := conn.Query(ctx, `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND data_type = 'bytea' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var missing []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !classified[name] {
			missing = append(missing, name)
		}
	}
	return missing, rows.Err()
}

// migratedConn opens a fresh database, applies every migration and returns a plain connection to it.
func migratedConn(t *testing.T) *pgx.Conn {
	t.Helper()
	dsn := storetest.DSN(t)
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return connect(t, dsn)
}

// TestEverySealedTableLetsTheHubsOwnPassThrough guards the counts of sealed values: under a policy without the hub's own
// setting they would be zero, and a hub would start without the key it needs or retire one that still seals something.
func TestEverySealedTableLetsTheHubsOwnPassThrough(t *testing.T) {
	t.Parallel()
	conn := migratedConn(t)
	for _, name := range store.SealedColumns() {
		table, _, _ := strings.Cut(name, ".")
		var bound, through bool
		err := conn.QueryRow(context.Background(), `SELECT c.relrowsecurity, COALESCE(bool_or(
				p.qual LIKE '%app.across%' AND COALESCE(p.with_check, p.qual) LIKE '%app.across%'), FALSE)
			FROM pg_class c LEFT JOIN pg_policies p ON p.schemaname = 'public' AND p.tablename = c.relname
			WHERE c.oid = ('public.' || $1)::regclass GROUP BY c.relrowsecurity`, table).Scan(&bound, &through)
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if bound && !through {
			t.Errorf("%s has row-level security and no policy for app.across", table)
		}
	}
}

// TestEveryByteaColumnIsInTheRotationInventory keeps a rule that backup scripts outside this repository rely on, to tell
// from the database alone whether it needs the secrets key: in schema public every BYTEA value longer than zero bytes
// is sealed, and nothing sealed is of another type.
func TestEveryByteaColumnIsInTheRotationInventory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("the schema as migrated", func(t *testing.T) {
		conn := migratedConn(t)
		missing, err := unclassifiedByteaColumns(ctx, conn, notSealed)
		if err != nil {
			t.Fatalf("read columns: %v", err)
		}
		for _, c := range missing {
			t.Errorf("%s is a BYTEA column in neither the rotation inventory nor notSealed", c)
		}
	})

	t.Run("a column nobody classified is named", func(t *testing.T) {
		conn := migratedConn(t)
		if _, err := conn.Exec(ctx, `ALTER TABLE hosts ADD COLUMN x BYTEA`); err != nil {
			t.Fatalf("add column: %v", err)
		}
		missing, err := unclassifiedByteaColumns(ctx, conn, notSealed)
		if err != nil {
			t.Fatalf("read columns: %v", err)
		}
		if len(missing) != 1 || missing[0] != "hosts.x" {
			t.Errorf("unclassified = %v, want [hosts.x]", missing)
		}
	})

	t.Run("an exception classifies it", func(t *testing.T) {
		conn := migratedConn(t)
		if _, err := conn.Exec(ctx, `ALTER TABLE hosts ADD COLUMN x BYTEA`); err != nil {
			t.Fatalf("add column: %v", err)
		}
		missing, err := unclassifiedByteaColumns(ctx, conn,
			map[string]string{"hosts.x": "a test column", "secrets_keys.wrapped": "wrapped"})
		if err != nil || len(missing) != 0 {
			t.Errorf("unclassified = %v, %v, want none", missing, err)
		}
	})
}
