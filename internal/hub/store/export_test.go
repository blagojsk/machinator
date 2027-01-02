package store

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// This file is compiled only into the test binary, and it is what lets the
// store's own tests live in package store_test. They have to: their fixture is
// storetest, storetest imports this package to hand back a *Store, and Go
// allows that loop to close only through an external test package. What the
// tests need from the inside comes through here, named once.

// Count runs a counting query straight against the database. A cascade is
// checked with it: the rows are gone, not merely unreachable through a method
// that filters them.
func (s *Store) Count(ctx context.Context, query string, args ...any) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, query, args...).Scan(&n)
	return n, err
}

// Exec runs a statement straight against the database, outside every policy, for a test that needs a row the
// methods would refuse to write.
func (s *Store) Exec(ctx context.Context, statement string, args ...any) error {
	_, err := s.pool.Exec(ctx, statement, args...)
	return err
}

// Bytes reads one bytea value straight from the database.
func (s *Store) Bytes(ctx context.Context, query string, args ...any) ([]byte, error) {
	var b []byte
	err := s.pool.QueryRow(ctx, query, args...).Scan(&b)
	return b, err
}

// MigrationBody is the text of one embedded migration.
func MigrationBody(name string) (string, error) {
	body, err := migrationFiles.ReadFile("migrations/" + name)
	return string(body), err
}

// The unexported functions the tests assert on directly.
var (
	HashSecret        = hashSecret
	Stored            = stored
	EventLimit        = eventLimit
	ScopesFrom        = scopesFrom
	ScopeStrings      = scopeStrings
	CheckRoleSecurity = checkRoleSecurity
	HashPassword      = hashPassword
	VerifyPassword    = verifyPassword
	DecoyHash         = decoyHash
)

// MigrationLock is the advisory lock a migration run holds.
const MigrationLock = migrationLock

// PasswordIterations is the count new hashes are being made with in this
// binary, read rather than copied so the test sees what storetest.Main set.
func PasswordIterations() int { return passwordIterations }

// The limits Events applies, so the test asserts against the constants rather
// than against copies of them.
const (
	DefaultEventLimit = defaultEventLimit
	MaxEventLimit     = maxEventLimit

	PasswordScheme               = passwordScheme
	ProductionPasswordIterations = productionPasswordIterations
	TestPasswordIterations       = testPasswordIterations
)

// OpenThrough opens a store on dsn and applies the embedded migrations up to and including last, and no later one,
// so a test can seed what an older release left behind.
func OpenThrough(ctx context.Context, dsn, last string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{Clock: time.Now, pool: pool}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		pool.Close()
		return nil, err
	}
	defer conn.Release()
	const ledger = `CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL)`
	if _, err := conn.Exec(ctx, ledger); err != nil {
		pool.Close()
		return nil, err
	}
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		pool.Close()
		return nil, err
	}
	for _, e := range entries {
		if e.Name() > last {
			break
		}
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			pool.Close()
			return nil, err
		}
		if err := s.applyMigration(ctx, conn, e.Name(), string(body)); err != nil {
			pool.Close()
			return nil, err
		}
	}
	return s, nil
}

// ApplyMigration applies one embedded migration the way the runner does, and returns what app.across reads on the
// same connection afterwards.
func (s *Store) ApplyMigration(ctx context.Context, name string) (string, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()
	body, err := migrationFiles.ReadFile("migrations/" + name)
	if err != nil {
		return "", err
	}
	if err := s.applyMigration(ctx, conn, name, string(body)); err != nil {
		return "", err
	}
	var across string
	err = conn.QueryRow(ctx, `SELECT COALESCE(current_setting('app.across', true), '')`).Scan(&across)
	return across, err
}

// SealedColumns is the rotation inventory as table.column names, for the schema test that every BYTEA column is
// classified.
func SealedColumns() []string {
	out := make([]string, 0, len(sealedColumns))
	for _, c := range sealedColumns {
		out = append(out, c.table+"."+c.column)
	}
	return out
}

// OnRotationRead sets a function run between a rotation's read of one table and its updates.
func (s *Store) OnRotationRead(f func(orgID, table string)) { s.afterRotationRead = f }

// WrapKey and UnwrapKey expose the key wrapping of secrets_keys.
func WrapKey(fileKey []byte, purpose string, generation int, key []byte) ([]byte, error) {
	return wrapKey(fileKey, purpose, generation, key)
}

// UnwrapKey is WrapKey's inverse.
func UnwrapKey(fileKey []byte, purpose string, generation int, wrapped []byte) ([]byte, error) {
	return unwrapKey(fileKey, purpose, generation, wrapped)
}

// DeriveOrgKey is the key one organization's values are sealed under, for a test that compares derivations.
func DeriveOrgKey(master []byte, orgID string) ([]byte, error) { return orgSecretsKey(master, orgID) }

// OpenSealed opens one organization's sealed value with the key in use.
func (s *Store) OpenSealed(orgID string, sealed []byte) (string, error) {
	return s.secretsKey.open(func(master []byte) (string, error) { return openUnder(master, orgID, sealed) })
}

// Seal seals a value of an organization under the key the store seals with.
func (s *Store) Seal(orgID, value string) ([]byte, error) {
	master, err := s.secretsKey.sealKey()
	if err != nil {
		return nil, err
	}
	return sealUnder(master, orgID, value)
}

// RingReloads counts how many times the ring read secrets_keys because an open failed.
func (s *Store) RingReloads() int64 { return s.secretsKey.reloads.Load() }

// WrapNew wraps a key under the key file this store wraps every key it makes under.
func (s *Store) WrapNew(purpose string, generation int, key []byte) ([]byte, error) {
	file, err := s.wrapUnder()
	if err != nil {
		return nil, err
	}
	return wrapKey(file, purpose, generation, key)
}

// HoldRotationLock takes the rotation lock on its own connection and returns what releases it.
func (s *Store) HoldRotationLock(ctx context.Context) (func(), error) {
	h, err := s.tryRotationLock(ctx)
	if err != nil || h == nil {
		return nil, errors.Join(err, errors.New("the lock is not free"))
	}
	return h.release, nil
}

// DeriveRecoveryKey is the key direct mode hashes recovery codes under.
func DeriveRecoveryKey(master []byte) ([]byte, error) { return deriveRecoveryKey(master) }

// StartRotationOnly makes the next data key active under the rotation lock and does nothing more, which is the state
// a hub stopped right after the first transaction leaves.
func (s *Store) StartRotationOnly(ctx context.Context, startedBy string) error {
	h, err := s.tryRotationLock(ctx)
	if err != nil || h == nil {
		return errors.Join(err, errors.New("the lock is not free"))
	}
	defer h.release()
	st, err := s.readDataState(ctx)
	if err != nil {
		return err
	}
	return s.startRotation(ctx, st.generation, startedBy)
}

// QueryText reads one text value straight from the database.
func (s *Store) QueryText(ctx context.Context, query string, dest *string) error {
	return s.pool.QueryRow(ctx, query).Scan(dest)
}

// WrappedRow is one live row of secrets_keys with its wrapped value.
type WrappedRow struct {
	Purpose    string
	Generation int
	Wrapped    []byte
}

// WrappedRows reads every row that is not retired.
func (s *Store) WrappedRows(ctx context.Context) ([]WrappedRow, error) {
	rows, err := s.liveKeyRows(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	out := make([]WrappedRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, WrappedRow{r.purpose, r.generation, r.wrapped})
	}
	return out, nil
}
