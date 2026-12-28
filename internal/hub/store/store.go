// Package store is the hub's only persistence: one PostgreSQL database holding
// the organizations everything belongs to, the users who sign in, and each
// organization's hosts, samples, unit and container snapshots, events, checks,
// alerts and API tokens.
//
// Nothing above this package writes SQL. The API, MCP and the dashboard reach
// the database through hub.Service, and Service reaches it through here, so the
// schema can change without a handler noticing.
//
// [Store] itself holds only what is above tenancy -- organizations, users,
// memberships, invitations, sessions, and the two lookups that resolve a
// presented secret. Everything else is reached through [Store.Org], the handle
// for one organization, or through [Store.Across], which lifts the boundary for
// the tickers and the operator and says so in every method name.
//
// Two reasons the code does not show. PostgreSQL rather than an embedded file:
// a hub is one process with state, and a hosted hub is one database per
// customer in a managed cluster that already has backups, failover and no
// single-writer limit -- the same database most self-hosters already run.
// pgx natively rather than through database/sql: the driver then keeps
// PostgreSQL's own types, so a timestamptz scans straight into a time.Time and
// a text[] into a []string, where database/sql would flatten both through
// driver.Value and hand back an interface to re-parse.
//
// Two conventions run through every method. A lookup that finds nothing returns
// an error wrapping [ErrNotFound], which a caller tests with errors.Is and never
// with ==. A method that returns a list returns an empty non-nil slice when
// there is nothing to return, because the API encodes an empty result as [] and
// never as null, and that promise is cheapest to keep at the bottom.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/blagojsk/machinator/internal/model"
)

// ErrNotFound is what every lookup in this package wraps when the row is not
// there. Callers test for it with errors.Is.
var ErrNotFound = errors.New("not found")

// ErrNoHosts is what queueing the deploy a preview is owed wraps when its application runs on no hosts.
var ErrNoHosts = errors.New("the application runs on no hosts")

// The migrations are embedded so a copied binary carries its own schema. A
// deployment is one file scp'd to /usr/local/bin; there is no directory of SQL
// to ship beside it and nothing to go missing on a VPS.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationLock is the advisory lock every process takes before it looks at
// schema_migrations. Two processes do start together -- the hub as a systemd
// unit and someone running `machinator host add` -- and without the lock both
// would read an empty ledger and both would run 001. The number is arbitrary
// and permanent; it is the ASCII of "MACHINAT", the first eight letters of
// machinator, which fits an int64 exactly so a pg_locks row is readable.
const migrationLock int64 = 0x4D414348494E4154

// defaultMaxConns is the pool size when the URL does not name one. A hub is a
// handful of concurrent readers and one writer per report; pgxpool's own
// default grows with the CPU count, which on a large database host would open
// far more connections than this workload has any use for.
const defaultMaxConns = 8

// Store is the hub's database. It is safe for concurrent use.
type Store struct {
	// Clock is where a defaulted timestamp comes from: the time an event is
	// stamped with when it carries none, the time a token was created, the
	// moment a token was last used. [Open] sets it to time.Now. A test replaces
	// it to freeze time, which is what makes a bucketed average or a retention
	// window assertable.
	Clock func() time.Time

	// EnforcePlanLimits is the hosted mode's switch, down here because
	// [OrgStore.AddHost] is the one write it changes and both the hub and the
	// management CLI have to agree about it. False -- a self-hosted hub, and
	// every hub before the hosted mode existed -- means a plan's host limit is
	// a row nobody compares anything against, so an organization on `free`
	// adds its hundredth host without being asked to pay for it.
	EnforcePlanLimits bool

	// Logger is where the steps at start that wait or finish say so; nil means slog's default.
	Logger *slog.Logger

	// LockWait is how long a step at start waits for the secrets rotation lock; zero means 30 seconds.
	LockWait time.Duration

	pool *pgxpool.Pool

	// secretsKey is the master key every variable's value is encrypted under,
	// installed by [Store.UseSecretsKey] before the store is shared and never
	// changed afterwards. It is nil on a hub that has none, which is legal
	// exactly as long as the database holds no variables.
	secretsKey *keyRing

	// keyFiles are the keys of the key files a wrapped store was given; the last wraps every key the store makes.
	keyMu    sync.RWMutex
	keyFiles [][]byte

	// afterRotationRead, when set, runs between a rotation's read of one table and its updates. Tests use it to
	// write a value in that gap.
	afterRotationRead func(orgID, table string)
}

// Open connects to the PostgreSQL database named by dsn -- a URL of the form
// postgres://user:password@host:5432/database?sslmode=disable -- and applies
// every migration that database has not yet seen.
func Open(ctx context.Context, dsn string) (*Store, error) {
	s, err := connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := s.migrate(ctx, 0, nil); err != nil {
		s.pool.Close()
		return nil, err
	}
	return s, nil
}

// connect opens the pool and checks that the database answers; it applies nothing.
func connect(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// The cause is left out: it quotes the string, and pgx does not hide a password written with spaces.
		return nil, errors.New("store: the database URL cannot be parsed")
	}
	// ParseConfig has already applied pool_max_conns when the URL carries one,
	// and a deployment that tunes the pool means it; only the unset case is
	// ours to answer.
	if u, err := url.Parse(dsn); err != nil || !u.Query().Has("pool_max_conns") {
		cfg.MaxConns = defaultMaxConns
	}
	// Every instant leaves the database in UTC, decided once on the connection
	// rather than remembered at every Scan. pgx otherwise hands a timestamptz
	// back in the process's own zone: the same instant, but not the same
	// time.Time as the one that was written, which a test comparing records
	// notices and a log line reads confusingly.
	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{
			Name:  "timestamptz",
			OID:   pgtype.TimestamptzOID,
			Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
		})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	// NewWithConfig is lazy, so without this the first failure would surface
	// somewhere far from the configuration that caused it.
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	return &Store{Clock: time.Now, pool: pool}, nil
}

// MigrateOptions is what [Migrate] does beside applying the migrations.
type MigrateOptions struct {
	// Applied, when set, is called with each migration's file name once it is committed.
	Applied func(name string)

	// LockTimeout is how long a statement waits for a table another session holds before the migration fails; zero
	// means for ever. Every later query on that table queues behind the wait.
	LockTimeout time.Duration

	// AllowInsecureRole skips the check [Store.CheckRoleSecurity] makes.
	AllowInsecureRole bool
}

// Migrate applies the embedded migrations to the database at dsn and disconnects. It refuses a role the hub would
// refuse to start as, before anything is applied: what a migration creates belongs to the role that ran it.
func Migrate(ctx context.Context, dsn string, opts MigrateOptions) error {
	s, err := connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer s.pool.Close()
	if !opts.AllowInsecureRole {
		if err := s.CheckRoleSecurity(ctx); err != nil {
			return err
		}
	}
	return s.migrate(ctx, opts.LockTimeout, opts.Applied)
}

// Close releases every connection in the pool. The error is there for a caller
// that defers it beside every other Close; the pool's own has none to report.
func (s *Store) Close() error {
	s.pool.Close()
	return nil
}

// migrate applies the embedded migrations that schema_migrations has not
// recorded, in name order.
func (s *Store) migrate(ctx context.Context, lockTimeout time.Duration, applied func(name string)) error {
	// One connection for the whole run: a session-level advisory lock lives on
	// the connection that took it, so acquiring it from the pool and letting the
	// next statement land on a different connection would leave the lock held by
	// nobody's session and the migrations racing anyway.
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("store: acquire connection for migrations: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return fmt.Errorf("store: take migration lock: %w", err)
	}
	// The unlock runs on the same connection before it goes back to the pool.
	// A process that dies here releases the lock by losing its session, which is
	// the property session-level advisory locks are chosen for.
	defer func() { _, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, migrationLock) }()

	// Set only now, so that it does not cut short the wait for another run above.
	if lockTimeout > 0 {
		if _, err := conn.Exec(ctx, `SELECT set_config('lock_timeout', $1, false)`,
			fmt.Sprintf("%dms", lockTimeout.Milliseconds())); err != nil {
			return fmt.Errorf("store: set the lock timeout: %w", err)
		}
	}

	// The ledger is created here rather than in 001_initial.sql: the runner has
	// to read it before it can decide whether 001 has run.
	const ledger = `CREATE TABLE IF NOT EXISTS schema_migrations (
		name       TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL
	)`
	if _, err := conn.Exec(ctx, ledger); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}
	recorded, err := appliedMigrations(ctx, conn)
	if err != nil {
		return err
	}
	// fs.ReadDir sorts by file name, which is the apply order: 001 before 002
	// before 010, as long as the numbers keep their width.
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("store: read migrations: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") || recorded[name] {
			continue
		}
		body, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("store: read migration %s: %w", name, err)
		}
		if err := s.applyMigration(ctx, conn, name, string(body)); err != nil {
			return err
		}
		if applied != nil {
			applied(name)
		}
	}
	return nil
}

// applyMigration runs one migration file and records it, both or neither.
func (s *Store) applyMigration(ctx context.Context, conn *pgxpool.Conn, name, body string) error {
	// PostgreSQL runs DDL inside a transaction, so a file that fails half way
	// leaves the database exactly as it was and the name is recorded only with
	// the statements that earned it.
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin migration %s: %w", name, err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once Commit has succeeded
	if _, err := tx.Exec(ctx, body); err != nil {
		return fmt.Errorf("store: apply migration %s: %w", name, err)
	}
	const record = `INSERT INTO schema_migrations (name, applied_at) VALUES ($1, $2)`
	if _, err := tx.Exec(ctx, record, name, s.now()); err != nil {
		return fmt.Errorf("store: record migration %s: %w", name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		// A connection lost here may have been lost after the commit; a run after it reads the answer in the ledger.
		return fmt.Errorf("store: commit migration %s, which may have been applied all the same: %w", name, err)
	}
	return nil
}

// appliedMigrations reads the names schema_migrations already holds.
func appliedMigrations(ctx context.Context, conn *pgxpool.Conn) (map[string]bool, error) {
	rows, err := conn.Query(ctx, `SELECT name FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("store: read schema_migrations: %w", err)
	}
	defer rows.Close()
	applied := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("store: read schema_migrations: %w", err)
		}
		applied[name] = true
	}
	// rows.Err reports the failure that ended the loop early; without it a
	// truncated read looks like an empty table.
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read schema_migrations: %w", err)
	}
	return applied, nil
}

// scanner is what pgx.Row and pgx.Rows have in common, so one scan function
// serves both the single-row and the many-row query.
type scanner interface {
	Scan(dest ...any) error
}

// querier is the part of the pool and of a transaction that a read needs.
// Naming it lets one function serve both the plain read and the read inside a
// transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// execer is everything a statement needs, which the pool and a transaction
// both offer under the same signatures. It is what lets one function body
// serve a plain call and the same call inside somebody else's transaction:
// the hosted mode's rows are reached both ways, and a second copy of a query
// written for the second caller is how the two start to disagree.
type execer interface {
	querier
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// now is the store's clock, normalised the way the database will hand the value
// back. A record therefore compares equal to the one read from the row.
func (s *Store) now() time.Time {
	clock := s.Clock
	if clock == nil {
		clock = time.Now
	}
	return stored(clock())
}

// stored is an instant as timestamptz keeps it: UTC, truncated to the
// microsecond that is PostgreSQL's resolution, and without the monotonic
// reading time.Now carries. Truncating rather than rounding is what the wire
// encoding does with the nanoseconds it cannot send, and doing it here is what
// makes a value this package returns equal to the one a later read produces.
func stored(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

// nullTime encodes an instant that may not have happened. The zero time is SQL
// NULL rather than year 1: "never reported", "never used" and "still open" are
// the absence of a time, and a nullable column says so where a sentinel would
// have to be remembered by every reader.
func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return stored(t)
}

// timeOf is the inverse: a NULL timestamptz is the zero time, which the API
// omits from its JSON. The instant itself needs no conversion -- the connection
// hands every timestamptz back in UTC.
func timeOf(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// nullString encodes an optional foreign key. An empty host id is SQL NULL, not
// "", so the foreign key on events and alerts holds for the rows that name a
// host and stays out of the way of the rows that do not.
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// stringOf is the inverse: model spells "no host" as the empty string.
func stringOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// requiredName trims a name and refuses an empty one. Every "add" in this
// package takes a name and refuses it empty in the same words.
func requiredName(name, what string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", model.Refused(fmt.Errorf("store: %s is required", what))
	}
	return name, nil
}

// checkAffected turns "the UPDATE or DELETE matched nothing" into ErrNotFound,
// which is what a caller means when it asks for a row by id.
func checkAffected(tag pgconn.CommandTag, subject string) error {
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%s: %w", subject, ErrNotFound)
	}
	return nil
}

// notFound recognises the "no rows" a single-row query returns, whichever of
// pgx's two spellings of it arrives.
func notFound(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

// randomHex returns n random bytes, hex-encoded, so the caller gets 2n
// characters.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("store: read random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// hashSecret is the one way a secret ever enters the database. Plain SHA-256 is
// right here where a password hash would not be: the input is 128 bits of
// randomness this package generated, so there is no dictionary to attack and
// nothing for a slow hash to buy.
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
