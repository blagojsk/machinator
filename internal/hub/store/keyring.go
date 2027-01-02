package store

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// keyWrapSalt is HKDF's salt for the key that wraps the keys in secrets_keys. It differs from the salts of
// secrets.go and twofactor.go, so one 32-byte value may be both a key file's key and a data key without one
// derivation meeting another.
const keyWrapSalt = "machinator/key-wrap/v1"

// reloadEvery is how rarely a failed open may cause secrets_keys to be read again.
const reloadEvery = 5 * time.Second

// reloadTimeout bounds one reload, which a read inside a transaction triggers while holding a connection.
const reloadTimeout = 5 * time.Second

// Key purposes and states of a row of secrets_keys.
const (
	purposeData     = "data"
	purposeRecovery = "recovery"
	stateActive     = "active"
	statePrevious   = "previous"
	stateRetired    = "retired"
)

// ErrKeyFile is what a key file that unwraps no active key of the hub comes back as.
var ErrKeyFile = errors.New("the key file does not open this hub's data keys")

// ErrNoKeyFile is what a wrapped hub answers to a caller that has no key file to unwrap its keys with.
var ErrNoKeyFile = errors.New("this hub keeps its data keys in the database; it needs --secrets-key-file " +
	"(MACHINATOR_SECRETS_KEY_FILE)")

// keyRing is the keys a store seals and opens with: the data key sealed under now, the one a rotation is moving
// away from, and the recovery key. A ring built by UseSecretsKey holds one key and never reloads.
type keyRing struct {
	st *Store

	mu       sync.RWMutex
	active   []byte
	previous []byte
	recovery []byte
	lastLoad time.Time

	reloads atomic.Int64
}

// wrapped reports whether the ring's keys come from secrets_keys.
func (r *keyRing) wrapped() bool { return r != nil && r.st != nil }

// keySet is what a read of secrets_keys yields.
type keySet struct {
	active, previous, recovery []byte
}

// newDirectRing is the ring of one key that direct mode uses.
func newDirectRing(master []byte) *keyRing { return &keyRing{active: master} }

// keys returns the data keys to open with, active first. A nil ring has none.
func (r *keyRing) keys() (active, previous []byte) {
	if r == nil {
		return nil, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.active, r.previous
}

// sealKey is the data key every seal uses.
func (r *keyRing) sealKey() ([]byte, error) {
	active, _ := r.keys()
	if len(active) != secretsKeyLen {
		return nil, ErrNoSecretsKey
	}
	return active, nil
}

// recoveryKey is the key recovery codes are hashed under: the stored recovery key in wrapped mode, and the
// derivation the two-factor salt gives from the master key in direct mode.
func (r *keyRing) recoveryKey() ([]byte, error) {
	if r != nil {
		r.mu.RLock()
		recovery := r.recovery
		r.mu.RUnlock()
		if len(recovery) == secretsKeyLen {
			return recovery, nil
		}
	}
	active, err := r.sealKey()
	if err != nil {
		return nil, err
	}
	return deriveRecoveryKey(active)
}

// set installs a loaded set of keys.
func (r *keyRing) set(k keySet) {
	r.mu.Lock()
	r.active, r.previous, r.recovery = k.active, k.previous, k.recovery
	r.mu.Unlock()
}

// replaceDirect swaps the one key of a direct ring, as an operator-run rotation does when it returns.
func (r *keyRing) replaceDirect(master []byte) {
	r.mu.Lock()
	r.active, r.previous = master, nil
	r.mu.Unlock()
}

// open tries every key the ring holds. When none opens it and the ring can be loaded again, it loads once per
// reloadEvery and tries a last time, so a hub learns of a key another process made active.
func (r *keyRing) open(try func(master []byte) (string, error)) (string, error) {
	active, previous := r.keys()
	if len(active) != secretsKeyLen {
		return "", ErrNoSecretsKey
	}
	value, err := tryKeys(try, active, previous)
	if err == nil || r.st == nil || !r.reload() {
		return value, err
	}
	active, previous = r.keys()
	return tryKeys(try, active, previous)
}

func tryKeys(try func([]byte) (string, error), active, previous []byte) (string, error) {
	value, err := try(active)
	if err == nil || len(previous) != secretsKeyLen {
		return value, err
	}
	if value, perr := try(previous); perr == nil {
		return value, nil
	}
	return "", err
}

// reload reads secrets_keys again unless it did so within reloadEvery. It reports whether it read.
func (r *keyRing) reload() bool {
	now := r.st.now()
	r.mu.Lock()
	if !r.lastLoad.IsZero() && now.Sub(r.lastLoad) < reloadEvery {
		r.mu.Unlock()
		return false
	}
	r.lastLoad = now
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), reloadTimeout)
	defer cancel()
	r.reloads.Add(1)
	keys, err := r.st.readKeys(ctx)
	if err != nil {
		return false
	}
	r.set(keys)
	return true
}

// deriveRecoveryKey is the key direct mode hashes recovery codes under, and what the move to wrapped mode stores.
func deriveRecoveryKey(master []byte) ([]byte, error) {
	if len(master) != secretsKeyLen {
		return nil, ErrNoSecretsKey
	}
	key, err := hkdf.Key(sha256.New, master, []byte(twoFactorSalt), "recovery codes", secretsKeyLen)
	if err != nil {
		return nil, fmt.Errorf("store: derive recovery code key: %w", err)
	}
	return key, nil
}

// wrapLabel is both the HKDF info and the additional data of a wrapped key, so a wrapped value moved to another
// row does not open.
func wrapLabel(purpose string, generation int) string {
	return fmt.Sprintf("%s %d", purpose, generation)
}

// wrapKey seals one key of secrets_keys under the key file's key.
func wrapKey(fileKey []byte, purpose string, generation int, key []byte) ([]byte, error) {
	if len(fileKey) != secretsKeyLen {
		return nil, ErrNoSecretsKey
	}
	label := wrapLabel(purpose, generation)
	wrapping, err := hkdf.Key(sha256.New, fileKey, []byte(keyWrapSalt), label, secretsKeyLen)
	if err != nil {
		return nil, fmt.Errorf("store: derive wrapping key: %w", err)
	}
	gcm, err := newGCM(wrapping)
	if err != nil {
		return nil, err
	}
	return sealWith(gcm, label, string(key))
}

// unwrapKey is wrapKey's inverse.
func unwrapKey(fileKey []byte, purpose string, generation int, wrapped []byte) ([]byte, error) {
	if len(fileKey) != secretsKeyLen {
		return nil, ErrNoSecretsKey
	}
	label := wrapLabel(purpose, generation)
	wrapping, err := hkdf.Key(sha256.New, fileKey, []byte(keyWrapSalt), label, secretsKeyLen)
	if err != nil {
		return nil, fmt.Errorf("store: derive wrapping key: %w", err)
	}
	gcm, err := newGCM(wrapping)
	if err != nil {
		return nil, err
	}
	key, err := openWith(gcm, label, wrapped)
	if err != nil {
		return nil, err
	}
	if len(key) != secretsKeyLen {
		return nil, ErrDecrypt
	}
	return []byte(key), nil
}

// keyRow is one row of secrets_keys as the ring is built from it.
type keyRow struct {
	purpose    string
	generation int
	state      string
	wrapped    []byte
}

// liveKeyRows reads the rows that are not retired.
func (s *Store) liveKeyRows(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]keyRow, error) {
	rows, err := q.Query(ctx, `SELECT purpose, generation, state, wrapped FROM secrets_keys
		WHERE state <> 'retired' ORDER BY purpose, generation`)
	if err != nil {
		return nil, fmt.Errorf("store: read secrets_keys: %w", err)
	}
	defer rows.Close()
	var out []keyRow
	for rows.Next() {
		var r keyRow
		if err := rows.Scan(&r.purpose, &r.generation, &r.state, &r.wrapped); err != nil {
			return nil, fmt.Errorf("store: read secrets_keys: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// readKeys reads secrets_keys and unwraps every live row with the key files the store was given, each row under
// whichever of them opens it. A store given none cannot unwrap.
func (s *Store) readKeys(ctx context.Context) (keySet, error) {
	rows, err := s.liveKeyRows(ctx, s.pool)
	if err != nil {
		return keySet{}, err
	}
	return unwrapRows(rows, s.fileKeys())
}

// unwrapRows unwraps every row, and refuses with ErrKeyFile unless the active data key opened.
func unwrapRows(rows []keyRow, fileKeys [][]byte) (keySet, error) {
	var out keySet
	for _, r := range rows {
		var key []byte
		for _, fk := range fileKeys {
			if k, err := unwrapKey(fk, r.purpose, r.generation, r.wrapped); err == nil {
				key = k
				break
			}
		}
		if key == nil {
			return keySet{}, ErrKeyFile
		}
		switch {
		case r.purpose == purposeData && r.state == stateActive:
			out.active = key
		case r.purpose == purposeData && r.state == statePrevious:
			out.previous = key
		case r.purpose == purposeRecovery && r.state == stateActive:
			out.recovery = key
		}
	}
	if out.active == nil {
		return keySet{}, ErrKeyFile
	}
	return out, nil
}

// fileKeys is the key files the store was given, the one a new key is wrapped under last.
func (s *Store) fileKeys() [][]byte {
	s.keyMu.RLock()
	defer s.keyMu.RUnlock()
	return s.keyFiles
}

// wrapUnder is the key file's key every key this store makes is wrapped under: the next file's when one is given.
func (s *Store) wrapUnder() ([]byte, error) {
	files := s.fileKeys()
	if len(files) == 0 {
		return nil, ErrNoKeyFile
	}
	return files[len(files)-1], nil
}

// loadKeys installs the key files and builds the ring from secrets_keys: the hub's wrapped mode. It is called at
// start, before the store is shared, like UseSecretsKey.
func (s *Store) loadKeys(ctx context.Context, fileKeys ...[]byte) error {
	s.keyMu.Lock()
	s.keyFiles = fileKeys
	s.keyMu.Unlock()
	keys, err := s.readKeys(ctx)
	if err != nil {
		return err
	}
	ring := &keyRing{st: s, active: keys.active, previous: keys.previous, recovery: keys.recovery}
	s.secretsKey = ring
	return nil
}

// Wrapped reports whether secrets_keys holds a row: the hub keeps its data keys in the database.
func (s *Store) Wrapped(ctx context.Context) (bool, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM secrets_keys`).Scan(&n); err != nil {
		return false, fmt.Errorf("store: read secrets_keys: %w", err)
	}
	return n > 0, nil
}

// UseKeyFiles puts the store in wrapped mode: it unwraps the keys of secrets_keys with the key files' keys, each
// row under whichever opens it, and wraps every key it makes under the last. A key that opens no active row is
// ErrKeyFile. It is called once, at start, before the store is shared.
func (s *Store) UseKeyFiles(ctx context.Context, fileKeys ...[]byte) error {
	return s.loadKeys(ctx, fileKeys...)
}

// ReloadKeys reads secrets_keys again, so a store that only writes learns of a key another process made active.
func (s *Store) ReloadKeys(ctx context.Context) error {
	if s.secretsKey == nil || s.secretsKey.st == nil {
		return nil
	}
	keys, err := s.readKeys(ctx)
	if err != nil {
		return err
	}
	s.secretsKey.set(keys)
	return nil
}

// rotationLock is the session advisory lock every step that changes secrets_keys takes: the move to wrapped mode,
// the re-wrap for a next key file and the rotation. The number is the ASCII of "MACKEYS!".
const rotationLock int64 = 0x4D41434B45595321

// defaultLockWait is how long a step at start waits for the rotation lock.
const defaultLockWait = 30 * time.Second

// ErrLockHeld is what a step that waits for the rotation lock returns when it did not get it in time.
var ErrLockHeld = errors.New("the secrets rotation lock is held")

// held is the connection a session advisory lock lives on.
type held struct {
	conn *pgxpool.Conn
}

// release unlocks and returns the connection to the pool.
func (h *held) release() {
	_, _ = h.conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, rotationLock)
	h.conn.Release()
}

// tryRotationLock takes the rotation lock without waiting. It returns nil, nil when another session holds it.
func (s *Store) tryRotationLock(ctx context.Context) (*held, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: acquire connection for the rotation lock: %w", err)
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, rotationLock).Scan(&got); err != nil {
		conn.Release()
		return nil, fmt.Errorf("store: take the rotation lock: %w", err)
	}
	if !got {
		conn.Release()
		return nil, nil
	}
	return &held{conn: conn}, nil
}

// waitRotationLock takes the rotation lock, waiting for it up to LockWait and logging once that it waits.
func (s *Store) waitRotationLock(ctx context.Context) (*held, error) {
	h, err := s.tryRotationLock(ctx)
	if h != nil || err != nil {
		return h, err
	}
	s.logger().Info("waiting for the secrets rotation lock")
	wait := s.LockWait
	if wait <= 0 {
		wait = defaultLockWait
	}
	deadline := time.Now().Add(wait)
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %v", ErrLockHeld, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
		if h, err = s.tryRotationLock(ctx); h != nil || err != nil {
			if err != nil && ctx.Err() != nil {
				return nil, fmt.Errorf("%w: %v", ErrLockHeld, ctx.Err())
			}
			return h, err
		}
		if time.Now().After(deadline) {
			return nil, ErrLockHeld
		}
	}
}

// probeSealed opens one value of every column of the rotation inventory that holds one under key. It returns the
// table of the first that does not open, and whether the database holds any sealed value at all.
func (s *Store) probeSealed(ctx context.Context, key []byte) (failed string, holds bool, err error) {
	err = s.Across().within(ctx, func(tx pgx.Tx) error {
		for _, c := range sealedColumns {
			owner := "org_id"
			if c.perUser {
				owner = "id"
			}
			q := fmt.Sprintf(`SELECT %s, %s FROM %s WHERE %s LIMIT 1`, owner, c.column, c.table, c.holds())
			var id string
			var sealed []byte
			switch err := tx.QueryRow(ctx, q).Scan(&id, &sealed); {
			case errors.Is(err, pgx.ErrNoRows):
				continue
			case err != nil:
				return err
			}
			holds = true
			var openErr error
			if c.perUser {
				_, openErr = openUserUnder(key, id, sealed)
			} else {
				_, openErr = openUnder(key, id, sealed)
			}
			if openErr != nil && failed == "" {
				failed = c.table
			}
		}
		return nil
	})
	if err != nil {
		return "", false, fmt.Errorf("store: probe sealed values: %w", err)
	}
	return failed, holds, nil
}

// AdoptKeyFile moves a hub in direct mode to wrapped mode: it writes data generation 1 and the recovery key,
// wrapped under fileKey, in one transaction under the rotation lock, and only when secrets_keys is empty. No sealed
// row changes. envKey is the base64 of the key the hub was sealing under, or empty. It reports whether it wrote.
func (s *Store) AdoptKeyFile(ctx context.Context, fileKey []byte, envKey string) (bool, error) {
	if len(fileKey) != secretsKeyLen {
		return false, ErrNoSecretsKey
	}
	var env []byte
	if envKey != "" {
		var err error
		if env, err = decodeSecretsKey(envKey); err != nil {
			return false, err
		}
	}
	lock, err := s.waitRotationLock(ctx)
	if err != nil {
		return false, err
	}
	defer lock.release()
	if wrapped, err := s.Wrapped(ctx); err != nil || wrapped {
		return false, err
	}

	data := env
	switch {
	case env != nil:
		if failed, _, err := s.probeSealed(ctx, env); err != nil {
			return false, err
		} else if failed != "" {
			return false, fmt.Errorf("MACHINATOR_SECRETS_KEY does not open this database's values in %s", failed)
		}
	default:
		failed, holds, err := s.probeSealed(ctx, fileKey)
		if err != nil {
			return false, err
		}
		switch {
		case failed != "":
			return false, fmt.Errorf("the database holds values in %s sealed under a key this hub was not given; "+
				"start it once with MACHINATOR_SECRETS_KEY set as well", failed)
		case holds:
			data = fileKey
		}
	}
	var recovery []byte
	if data == nil {
		if data, err = randomKey(); err != nil {
			return false, err
		}
		if recovery, err = randomKey(); err != nil {
			return false, err
		}
	} else if recovery, err = deriveRecoveryKey(data); err != nil {
		return false, err
	}

	rows := []struct {
		purpose string
		key     []byte
	}{{purposeData, data}, {purposeRecovery, recovery}}
	tx, err := lock.conn.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, r := range rows {
		wrapped, err := wrapKey(fileKey, r.purpose, 1, r.key)
		if err != nil {
			return false, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO secrets_keys (purpose, generation, state, wrapped, created_at)
			VALUES ($1, 1, 'active', $2, $3)`, r.purpose, wrapped, s.now())
		if err != nil {
			return false, fmt.Errorf("store: write secrets_keys: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("store: commit: %w", err)
	}
	return true, nil
}

// randomKey is 32 fresh random bytes.
func randomKey() ([]byte, error) {
	key := make([]byte, secretsKeyLen)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("store: read random bytes: %w", err)
	}
	return key, nil
}

// RewrapKeys wraps every key of secrets_keys that is not retired under next, in one transaction under the rotation
// lock, which it waits for. Each row is unwrapped under whichever of current and next opens it; a row already under
// next is left as it is, so a second run changes nothing. No sealed row is touched.
func (s *Store) RewrapKeys(ctx context.Context, current, next []byte) error {
	lock, err := s.waitRotationLock(ctx)
	if err != nil {
		return err
	}
	defer lock.release()
	tx, err := lock.conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT purpose, generation, wrapped FROM secrets_keys
		WHERE state <> 'retired' ORDER BY purpose, generation FOR UPDATE`)
	if err != nil {
		return fmt.Errorf("store: read secrets_keys: %w", err)
	}
	type rewrapped struct {
		purpose    string
		generation int
		wrapped    []byte
	}
	var pending []rewrapped
	for rows.Next() {
		var r rewrapped
		if err := rows.Scan(&r.purpose, &r.generation, &r.wrapped); err != nil {
			rows.Close()
			return fmt.Errorf("store: read secrets_keys: %w", err)
		}
		if _, err := unwrapKey(next, r.purpose, r.generation, r.wrapped); err == nil {
			continue
		}
		key, err := unwrapKey(current, r.purpose, r.generation, r.wrapped)
		if err != nil {
			rows.Close()
			return ErrKeyFile
		}
		if r.wrapped, err = wrapKey(next, r.purpose, r.generation, key); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: read secrets_keys: %w", err)
	}
	for _, r := range pending {
		if _, err := tx.Exec(ctx, `UPDATE secrets_keys SET wrapped = $3 WHERE purpose = $1 AND generation = $2`,
			r.purpose, r.generation, r.wrapped); err != nil {
			return fmt.Errorf("store: rewrap secrets_keys: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	s.logger().Info("every data key is wrapped under the next key file")
	return nil
}

// logger is where the steps that wait or finish at start say so.
func (s *Store) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// KeyInfo is one secrets_keys row as `secrets status` shows it: everything but the wrapped key.
type KeyInfo struct {
	Purpose, State, StartedBy, LastError string
	Generation                           int
	CreatedAt                            time.Time
	ResealedAt, RecordedAt, RetiredAt    *time.Time
	LastErrorAt                          *time.Time
}

// KeyInfos lists every row of secrets_keys, oldest first, without the wrapped keys.
func (s *Store) KeyInfos(ctx context.Context) ([]KeyInfo, error) {
	rows, err := s.pool.Query(ctx, `SELECT purpose, generation, state, created_at, resealed_at, recorded_at,
		retired_at, COALESCE(started_by, ''), COALESCE(last_error, ''), last_error_at
		FROM secrets_keys ORDER BY purpose, generation`)
	if err != nil {
		return nil, fmt.Errorf("store: list secrets_keys: %w", err)
	}
	defer rows.Close()
	var out []KeyInfo
	for rows.Next() {
		var k KeyInfo
		if err := rows.Scan(&k.Purpose, &k.Generation, &k.State, &k.CreatedAt, &k.ResealedAt, &k.RecordedAt,
			&k.RetiredAt, &k.StartedBy, &k.LastError, &k.LastErrorAt); err != nil {
			return nil, fmt.Errorf("store: scan secrets_keys: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
