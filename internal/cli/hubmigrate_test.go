package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// migrateExec runs one statement straight against the database at dsn.
func migrateExec(t *testing.T, dsn, statement string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(context.Background(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// migrateLedger is every migration the database at dsn has recorded, in the order they are applied.
func migrateLedger(t *testing.T, dsn string) []string {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(context.Background(), `SELECT name FROM schema_migrations ORDER BY name`)
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	return names
}

func TestHubMigrate(t *testing.T) {
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1") // the fixture's role is a superuser
	dsn := storetest.DSN(t)

	code, stdout, stderr := runCLI(t, "hub", "migrate", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr)
	}
	names := migrateLedger(t, dsn)
	if len(names) == 0 {
		t.Fatal("no migration was recorded")
	}
	want := "applied " + strings.Join(names, "\napplied ") + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}

	t.Run("again applies nothing", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "hub", "migrate", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if stdout != "no migration to apply\n" {
			t.Errorf("stdout = %q", stdout)
		}
		if got := migrateLedger(t, dsn); len(got) != len(names) {
			t.Errorf("%d migrations are recorded, want %d", len(got), len(names))
		}
	})
}

func TestHubMigrateFails(t *testing.T) {
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "1")
	const failing = "039_secrets_keys.sql"
	dsn := storetest.DSN(t)
	// The migration's index cannot be made on a view that took its table's name.
	migrateExec(t, dsn, `CREATE VIEW secrets_keys AS SELECT 'data' AS purpose, 'active' AS state`)

	code, stdout, stderr := runCLI(t, "hub", "migrate", "--database-url", dsn)
	if code != exitError {
		t.Fatalf("exit %d, want %d; stdout: %s", code, exitError, stdout)
	}
	if !strings.Contains(stderr, failing) {
		t.Errorf("stderr does not name %s:\n%s", failing, stderr)
	}
	before := migrateLedger(t, dsn)
	if len(before) == 0 || before[len(before)-1] >= failing {
		t.Fatalf("recorded %v, want every migration before %s and no later one", before, failing)
	}
	if want := "applied " + strings.Join(before, "\napplied ") + "\n"; stdout != want {
		t.Errorf("stdout = %q, want what stayed applied, %q", stdout, want)
	}

	migrateExec(t, dsn, `DROP VIEW secrets_keys`)
	code, stdout, stderr = runCLI(t, "hub", "migrate", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("after the cause is gone: exit %d, stderr: %s", code, stderr)
	}
	if !strings.HasPrefix(stdout, "applied "+failing+"\n") {
		t.Errorf("stdout = %q, want it to go on from %s", stdout, failing)
	}
}

func TestHubMigrateRefusesASuperuser(t *testing.T) {
	t.Setenv("MACHINATOR_HUB_ALLOW_BYPASSRLS", "")
	dsn := storetest.DSN(t)
	code, stdout, stderr := runCLI(t, "hub", "migrate", "--database-url", dsn)
	if code != exitError || !strings.Contains(stderr, "use the hub's own role") {
		t.Errorf("exit %d, want %d and the reason; stderr: %s", code, exitError, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing applied", stdout)
	}
	migrateExec(t, dsn, `CREATE TABLE schema_migrations (proof INT)`) // fails if the run had created it
}

func TestHubMigrateHidesTheURL(t *testing.T) {
	_, _, stderr := runCLI(t, "hub", "migrate", "--database-url", "host=127.0.0.1 port=x password = hunter2")
	if !strings.Contains(stderr, "the database URL cannot be parsed") || strings.Contains(stderr, "hunter2") {
		t.Errorf("stderr = %q, want the refusal without the string", stderr)
	}
}

func TestHubMigrateIsListed(t *testing.T) {
	if _, stdout, _ := runCLI(t, "help"); !strings.Contains(stdout, "hub migrate ") {
		t.Error("help does not name hub migrate")
	}
}

func TestHubMigrateUsage(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no database", nil, "--database-url is required"},
		{"an argument", []string{"039", "--database-url", "postgres://unused"}, "hub migrate takes flags only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MACHINATOR_DATABASE_URL", "")
			code, _, stderr := runCLI(t, append([]string{"hub", "migrate"}, tc.args...)...)
			if code != exitUsage {
				t.Errorf("exit %d, want %d", code, exitUsage)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr does not say %q:\n%s", tc.want, stderr)
			}
		})
	}
}
