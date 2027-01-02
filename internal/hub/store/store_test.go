package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// TestMain makes a PostgreSQL server available before any test runs. Every
// package that touches a store has this line; the fixture is in one place.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// base is the instant every test freezes the clock at. It sits on a minute
// boundary so the bucket arithmetic in the sample tests is readable.
var base = time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)

// newStore opens a store on a database of this test's own, with the clock
// frozen at base, and returns it together with the handle scoped to the
// fixture's organization. The database is dropped when the test ends.
func newStore(t *testing.T) (*store.Store, *store.OrgStore) {
	t.Helper()
	s, _, org := storetest.OrgFixture(t)
	s.Clock = func() time.Time { return base }
	return s, org
}

// addHost registers a host and returns its id, failing the test on error.
func addHost(t *testing.T, org *store.OrgStore, name string) string {
	t.Helper()
	h, secret, err := org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%q): %v", name, err)
	}
	if secret == "" {
		t.Fatalf("AddHost(%q) returned an empty secret", name)
	}
	return h.ID
}

// count runs a counting query straight against the database, which is how a
// cascade is checked: the rows are gone, not merely unreachable through a
// method that filters them. It reads through the pool, which is the
// fixture's superuser and therefore sits outside row-level security -- which
// is what still lets it see a cascade rather than a policy's filtered view.
func count(t *testing.T, s *store.Store, query string, args ...any) int {
	t.Helper()
	n, err := s.Count(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func TestOpenAppliesTheSchema(t *testing.T) {
	s, _ := newStore(t)

	tests := []struct {
		name  string
		table string
	}{
		{"hosts", "hosts"},
		{"samples", "samples"},
		{"disk samples", "disk_samples"},
		{"container samples", "container_samples"},
		{"units", "units"},
		{"containers", "containers"},
		{"events", "events"},
		{"checks", "checks"},
		{"check results", "check_results"},
		{"alerts", "alerts"},
		{"tokens", "tokens"},
		{"channels", "channels"},
		{"routes", "routes"},
		{"status pages", "status_pages"},
		{"status page checks", "status_page_checks"},
		{"the migration ledger", "schema_migrations"},
	}
	for _, tt := range tests {
		t.Run(tt.name+" exists", func(t *testing.T) {
			const q = `SELECT COUNT(*) FROM information_schema.tables
				WHERE table_schema = 'public' AND table_name = $1`
			if got := count(t, s, q, tt.table); got != 1 {
				t.Errorf("table %s: found %d, want 1", tt.table, got)
			}
		})
	}

	t.Run("one open alert per key is the database's rule", func(t *testing.T) {
		// The partial unique index is the reason OpenAlert can be one statement.
		const q = `SELECT COUNT(*) FROM pg_indexes
			WHERE tablename = 'alerts' AND indexname = 'alerts_one_open_per_key'`
		if got := count(t, s, q); got != 1 {
			t.Errorf("found %d partial unique indexes on alerts, want 1", got)
		}
	})
}

func TestOpenAppliesMigrationsOnce(t *testing.T) {
	// One database, opened twice: the second Open finds every migration
	// already recorded and runs nothing, which is what the ledger is for. The
	// count is read rather than written down, so adding the next numbered
	// migration does not make this test wrong.
	dsn := storetest.DSN(t)
	ctx := context.Background()

	first, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	first.Clock = func() time.Time { return base }
	org, err := first.AddOrganization(ctx, "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	id := addHost(t, first.Org(org.ID), "web-1")
	applied := count(t, first, `SELECT COUNT(*) FROM schema_migrations`)
	if applied == 0 {
		t.Fatal("schema_migrations is empty after the first Open")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if got := count(t, second, `SELECT COUNT(*) FROM schema_migrations`); got != applied {
		t.Errorf("after reopening, schema_migrations holds %d rows, want %d", got, applied)
	}
	h, err := second.Org(org.ID).HostByID(ctx, id)
	if err != nil {
		t.Fatalf("HostByID after reopening: %v", err)
	}
	if h.Name != "web-1" {
		t.Errorf("host name after reopening = %q, want %q", h.Name, "web-1")
	}
}

func TestOpenRejects(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		dsn  string
	}{
		{"a url that is not a connection string", "://nonsense"},
		{"a server that is not there", "postgres://postgres:machinator@127.0.0.1:1/postgres?sslmode=disable&connect_timeout=2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := store.Open(ctx, tt.dsn)
			if err == nil {
				_ = s.Close()
				t.Fatalf("Open(%q) succeeded, want an error", tt.dsn)
			}
		})
	}
}

func TestStoredNormalisesTheInstant(t *testing.T) {
	tests := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{"the zero time stays the zero time", time.Time{}, time.Time{}},
		{"an instant is left alone", base, base},
		{"a zone is dropped, not applied", base.In(time.FixedZone("x", 3600)), base},
		{"nanoseconds the column cannot hold are truncated",
			base.Add(1500 * time.Nanosecond), base.Add(time.Microsecond)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := store.Stored(tt.in)
			if got != tt.want {
				t.Errorf("Stored(%v) = %v, want %v", tt.in, got, tt.want)
			}
			if !got.IsZero() && got.Location() != time.UTC {
				t.Errorf("Stored returned a time in %v, want UTC", got.Location())
			}
		})
	}
}

func TestNullTimeIsNever(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// A host that has never reported holds NULL, not year 1: the column says
	// "never", and the store reads that back as the zero time.
	const nulls = `SELECT COUNT(*) FROM hosts
		WHERE first_seen IS NULL AND last_seen IS NULL AND boot_time IS NULL`
	if got := count(t, s, nulls); got != 1 {
		t.Errorf("%d hosts with no times, want 1", got)
	}
	h, err := org.HostByID(ctx, id)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if !h.FirstSeen.IsZero() || !h.LastSeen.IsZero() || !h.Info.BootTime.IsZero() {
		t.Errorf("host = %+v, want every unseen time zero", h)
	}
}

func TestForeignKeysReject(t *testing.T) {
	_, org := newStore(t)
	err := org.AddSample(context.Background(), "nosuchhost", sample(base, 1))
	if err == nil {
		t.Fatal("AddSample for an unknown host succeeded, want a foreign key failure")
	}
}
