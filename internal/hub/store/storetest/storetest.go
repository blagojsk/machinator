// Package storetest gives a test package a PostgreSQL server and a fresh,
// empty database on it for every test.
//
// The store is the one thing in machinator that cannot be faked without testing
// the fake instead: the schema, the partial unique index that enforces one open
// alert per key, and the bucketing date_bin does are all the database's
// behaviour. So every package that needs a store gets a real one, and this
// package makes that cheap enough to do per test:
//
//	func TestMain(m *testing.M) { os.Exit(storetest.Main(m)) }
//
//	func TestSomething(t *testing.T) {
//		st := storetest.Open(t)
//		...
//	}
//
// The server is MACHINATOR_TEST_DATABASE_URL when it is set -- CI, or a developer
// who already runs PostgreSQL -- and otherwise a Docker container named
// machinator-test-postgres, started on first use and left running for the next
// run. It is a development fixture, not state a test depends on:
// `docker rm -f machinator-test-postgres` removes it and the next run starts it
// again.
package storetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
)

// The Docker fixture. The port is deliberately not 5432: a developer's own
// PostgreSQL keeps that one, and a test fixture that fought it for the port
// would be a puzzle to debug.
const (
	containerName = "machinator-test-postgres"
	containerHost = "127.0.0.1"
	containerPort = "55432"
	image         = "postgres:19-alpine"
	password      = "machinator"

	// serverEnv names a server to use instead of the container.
	serverEnv = "MACHINATOR_TEST_DATABASE_URL"

	// readyTimeout is how long a container gets to accept connections. A cold
	// start initialises a data directory, which is seconds, not milliseconds.
	readyTimeout = 30 * time.Second
)

// serverURL is the maintenance connection: the server every test database is
// created on and dropped from. Main sets it once for the whole test binary.
var serverURL string

// Main is what a test package's TestMain calls. It makes a PostgreSQL server
// available, lowers the cost of hashing a password (see
// [store.UseTestPasswordCost]), runs the tests, and returns the process exit
// code.
//
// A test binary that cannot reach a database fails loudly rather than skipping:
// a store test that quietly does not run is a store test that quietly stops
// being true.
func Main(m *testing.M) int {
	dsn, err := server()
	if err != nil {
		// TestMain has no *testing.T to fail through, which is why this is the
		// one place outside main.go and internal/cli that writes to a process
		// stream.
		fmt.Fprintf(os.Stderr, "storetest: no PostgreSQL server for the tests: %v\n", err)
		return 1
	}
	serverURL = dsn
	store.UseTestPasswordCost()
	return m.Run()
}

// Open creates a fresh database on the server, opens a [store.Store] on it with
// every migration applied, and drops the database when the test ends. Every
// test therefore starts from an empty schema and tests may run in parallel.
func Open(t *testing.T) *store.Store {
	t.Helper()
	dsn := DSN(t)
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	opened.Store(st, dsn)
	// Registered after the drop DSN registered, so it runs before it: cleanups
	// run in reverse order, and a database with a pool still attached to it is
	// a database that argues about being dropped.
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	return st
}

// opened maps each store [Open] returned to the URL of its database.
var opened sync.Map

// Exec runs a statement straight against the database st was opened on, outside every policy, for a test that needs
// a state no method writes, such as a deactivated user.
func Exec(t *testing.T, st *store.Store, statement string, args ...any) {
	t.Helper()
	dsn, ok := opened.Load(st)
	if !ok {
		t.Fatal("storetest: Exec on a store that Open did not return")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn.(string))
	if err != nil {
		t.Fatalf("storetest: connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, statement, args...); err != nil {
		t.Fatalf("storetest: %s: %v", statement, err)
	}
}

// Rows is a digest of every table of the database st was opened on, by table name, for a test that says a call wrote
// nothing at all.
func Rows(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	dsn, ok := opened.Load(st)
	if !ok {
		t.Fatal("storetest: Rows on a store that Open did not return")
	}
	return RowsAt(t, dsn.(string))
}

// RowsAt is Rows for a database that DSN made.
func RowsAt(t *testing.T, dsn string) map[string]string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("storetest: connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, `SELECT relname FROM pg_class
		WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')`)
	if err != nil {
		t.Fatalf("storetest: list tables: %v", err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("storetest: list tables: %v", err)
	}
	digests := make(map[string]string, len(tables))
	for _, table := range tables {
		var digest string
		query := `SELECT count(*) || ' ' || coalesce(md5(string_agg(r::text, chr(10) ORDER BY r::text)), '') FROM ` +
			pgx.Identifier{table}.Sanitize() + ` r`
		if err := conn.QueryRow(ctx, query).Scan(&digest); err != nil {
			t.Fatalf("storetest: read %s: %v", table, err)
		}
		digests[table] = digest
	}
	return digests
}

// OrgFixture is [Open] plus the one organization a test that only needs a
// tenant would otherwise create for itself: it returns the store, the
// organization's id, and the handle scoped to it.
//
// The organization is a new one rather than the `default` migration 002
// creates, because a test that ran against a fixed id would pass for a hub
// with one organization and say nothing about a hub with two.
func OrgFixture(t *testing.T) (*store.Store, string, *store.OrgStore) {
	t.Helper()
	st := Open(t)
	org, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("storetest: add organization: %v", err)
	}
	return st, org.ID, st.Org(org.ID)
}

// DSN creates a fresh database and returns its URL, for a test that has to hand
// a connection string to something other than [Open] -- the binary, or a
// command that takes MACHINATOR_DATABASE_URL. The database is dropped when the
// test ends.
func DSN(t *testing.T) string {
	t.Helper()
	if serverURL == "" {
		t.Fatal("storetest: no server; the package's TestMain must call storetest.Main")
	}
	name := "test_" + randomHex(t)
	ctx := context.Background()

	// CREATE DATABASE takes no parameters -- it is a utility statement, not a
	// query -- so the name is interpolated. It is eight hex characters this
	// function generated, which is why that is safe here and nowhere else.
	if err := runSQL(ctx, serverURL, `CREATE DATABASE `+name); err != nil {
		t.Fatalf("storetest: create database %s: %v", name, err)
	}
	t.Cleanup(func() {
		// FORCE terminates whatever is still connected. Open's own cleanup has
		// closed the pool by now; FORCE is for the test that took a connection
		// of its own and did not.
		if err := runSQL(ctx, serverURL, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`); err != nil {
			t.Errorf("storetest: drop database %s: %v", name, err)
		}
	})
	return databaseURL(t, name)
}

// databaseURL is serverURL pointed at another database on the same server.
func databaseURL(t *testing.T, name string) string {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("storetest: parse the server url: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

// server returns the maintenance URL of a PostgreSQL server, starting the
// Docker fixture when no server was named.
func server() (string, error) {
	if dsn := os.Getenv(serverEnv); dsn != "" {
		if err := ping(dsn); err != nil {
			return "", fmt.Errorf("%s is set but unreachable: %w", serverEnv, err)
		}
		return dsn, nil
	}
	dsn := fmt.Sprintf("postgres://postgres:%s@%s:%s/postgres?sslmode=disable",
		password, containerHost, containerPort)
	if err := startContainer(); err != nil {
		return "", fmt.Errorf("%w (set %s to use a server of your own)", err, serverEnv)
	}
	if err := waitReady(dsn); err != nil {
		return "", err
	}
	return dsn, nil
}

// startContainer starts the fixture container, creating it the first time.
func startContainer() error {
	// Starting a container that is already running is a no-op that succeeds, so
	// this is also the "is it there?" question, asked in the way that answers it
	// and fixes it at once.
	if out, err := docker("start", containerName); err != nil {
		created, createErr := docker("run", "--detach",
			"--name", containerName,
			"--env", "POSTGRES_PASSWORD="+password,
			"--publish", containerHost+":"+containerPort+":5432",
			image)
		// Two package test binaries start at the same moment and both find no
		// container, so both try to create one. The loser is told the name is
		// taken, which means the winner has created exactly what it wanted.
		if createErr != nil && !strings.Contains(created, "already in use") {
			return fmt.Errorf("docker start: %s: docker run: %s", out, created)
		}
	}
	running, err := docker("inspect", "--format", "{{.Config.Image}}", containerName)
	if err != nil {
		return fmt.Errorf("docker inspect: %s", running)
	}
	return sameImage(running)
}

// sameImage refuses a container an earlier version of this file left running: it would answer, on another PostgreSQL.
func sameImage(running string) error {
	if running == image {
		return nil
	}
	return fmt.Errorf("container %s runs %s, not %s: remove it with `docker rm -fv %s`",
		containerName, running, image, containerName)
}

// waitReady blocks until the server accepts connections, or the timeout.
func waitReady(dsn string) error {
	deadline := time.Now().Add(readyTimeout)
	var last error
	for time.Now().Before(deadline) {
		// pg_isready inside the container answers whether the server is up; the
		// connection afterwards answers whether it is reachable from here, which
		// is the published port and a different question.
		if _, err := docker("exec", containerName, "pg_isready", "--username", "postgres"); err == nil {
			if last = ping(dsn); last == nil {
				return nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("container %s did not become ready within %s: %w", containerName, readyTimeout, last)
}

// ping opens one connection, uses it, and closes it.
func ping(dsn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	return conn.Ping(ctx)
}

// runSQL runs one statement on a connection of its own. CREATE DATABASE and
// DROP DATABASE cannot run inside a transaction, and a pool would be a thing to
// keep alive for two statements a test binary runs a handful of times.
func runSQL(ctx context.Context, dsn, statement string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, statement)
	return err
}

// docker runs the Docker CLI and returns its combined output, which is where
// Docker puts the reason a command failed. Every argument is a separate value:
// nothing here goes near a shell.
func docker(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// randomHex is eight hex characters, enough that two databases created in the
// same second on the same server cannot collide.
func randomHex(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("storetest: read random bytes: %v", err)
	}
	return hex.EncodeToString(b)
}
