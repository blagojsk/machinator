package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// drainFor is how long the previous data key stays readable after the last row moved: far longer than the minute a
// process may seal under a key it has not yet learned is no longer active.
const drainFor = 24 * time.Hour

// Who started a rotation, as secrets_keys.started_by and an action event's actor spell it.
const (
	StartedBySchedule = "schedule"
	StartedByCLI      = "cli"
)

// ErrRotationRunning is what AdvanceRotation returns to a caller that did not get the rotation lock.
var ErrRotationRunning = errors.New("a rotation is already running")

// ErrNotWrapped is what a rotation of the hub's data key returns on a hub in direct mode.
var ErrNotWrapped = errors.New("this hub keeps no data keys in the database")

// RecordFunc writes one organization's `action` event for a rotation: the organization, the new generation and who
// started it.
type RecordFunc func(ctx context.Context, orgID string, generation int, startedBy string) error

// Advance is what one call of AdvanceRotation did.
type Advance struct {
	// Generation is the active data key's generation when the call ended.
	Generation int
	// Started is true when the call made a new data key.
	Started bool
	// Pass holds the counts of the re-encryption or the sweep this call ran, empty when it ran none.
	Pass Rotation
	// Passed, Recorded and Retired say which later steps this call completed.
	Passed, Recorded, Retired bool
}

// RotationState is what a caller needs to decide whether a rotation is due.
type RotationState struct {
	Generation int
	CreatedAt  time.Time
	// Rotating is true while a previous data key exists.
	Rotating bool
}

// dataState is the active and previous data keys' rows.
type dataState struct {
	generation             int
	createdAt              time.Time
	resealedAt, recordedAt *time.Time
	startedBy              string
	previous               bool
	previousGen            int
}

func (s *Store) readDataState(ctx context.Context) (dataState, error) {
	rows, err := s.pool.Query(ctx, `SELECT generation, state, created_at, resealed_at, recorded_at,
		COALESCE(started_by, '') FROM secrets_keys WHERE purpose = 'data' AND state IN ('active', 'previous')`)
	if err != nil {
		return dataState{}, fmt.Errorf("store: read secrets_keys: %w", err)
	}
	defer rows.Close()
	var st dataState
	found := false
	for rows.Next() {
		var gen int
		var state, by string
		var created time.Time
		var resealed, recorded *time.Time
		if err := rows.Scan(&gen, &state, &created, &resealed, &recorded, &by); err != nil {
			return dataState{}, fmt.Errorf("store: read secrets_keys: %w", err)
		}
		if state == statePrevious {
			st.previous, st.previousGen = true, gen
			continue
		}
		found = true
		st.generation, st.createdAt, st.resealedAt, st.recordedAt, st.startedBy = gen, created, resealed, recorded, by
	}
	if err := rows.Err(); err != nil {
		return dataState{}, err
	}
	if !found {
		return dataState{}, ErrNotWrapped
	}
	return st, nil
}

// RotationState reads the active data key's generation and age, and whether a rotation is under way.
func (s *Store) RotationState(ctx context.Context) (RotationState, error) {
	st, err := s.readDataState(ctx)
	if err != nil {
		return RotationState{}, err
	}
	return RotationState{Generation: st.generation, CreatedAt: st.createdAt, Rotating: st.previous}, nil
}

// AdvanceRotation takes a hub's data key as far through a rotation as the database says it has come, one durable
// step at a time under the rotation lock. startBy, when not empty, asks for a rotation to start if none is under
// way. record writes one organization's event once every row has moved. A caller that does not get the lock gets
// ErrRotationRunning and changes nothing.
func (s *Store) AdvanceRotation(ctx context.Context, startBy string, record RecordFunc) (Advance, error) {
	var out Advance
	lock, err := s.tryRotationLock(ctx)
	if err != nil {
		return out, err
	}
	if lock == nil {
		return out, ErrRotationRunning
	}
	defer lock.release()
	if err := s.ReloadKeys(ctx); err != nil {
		return out, err
	}
	st, err := s.readDataState(ctx)
	if err != nil {
		return out, err
	}

	if !st.previous && startBy != "" {
		if err := s.startRotation(ctx, st.generation, startBy); err != nil {
			return out, err
		}
		out.Started = true
		if st, err = s.readDataState(ctx); err != nil {
			return out, err
		}
	}
	out.Generation = st.generation
	if !st.previous {
		return out, s.finishUnrecorded(ctx, st, record, &out)
	}

	if st.resealedAt == nil {
		if err := s.pass(ctx, &out); err != nil {
			return out, err
		}
		now := s.now()
		if err := s.markResealed(ctx, now); err != nil {
			return out, err
		}
		st.resealedAt = &now
		out.Passed = true
	}
	if err := s.finishUnrecorded(ctx, st, record, &out); err != nil {
		return out, err
	}
	if st.startedBy != "" && st.recordedAt == nil {
		return out, nil
	}
	if out.Passed || s.now().Sub(*st.resealedAt) < drainFor {
		return out, nil
	}
	return out, s.sweepAndRetire(ctx, &out)
}

// startRotation makes the next data key active, wrapped, with the old one as previous, in one transaction.
func (s *Store) startRotation(ctx context.Context, active int, startBy string) error {
	key, err := randomKey()
	if err != nil {
		return err
	}
	next := active + 1
	wrapped, err := s.wrapNewKey(purposeData, next, key)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE secrets_keys SET state = 'previous'
		WHERE purpose = 'data' AND state = 'active'`); err != nil {
		return fmt.Errorf("store: start rotation: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO secrets_keys (purpose, generation, state, wrapped, created_at, started_by)
		VALUES ('data', $1, 'active', $2, $3, $4)`, next, wrapped, s.now(), startBy); err != nil {
		return fmt.Errorf("store: start rotation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return s.ReloadKeys(ctx)
}

// wrapNewKey wraps a key this store makes under the key file it wraps under.
func (s *Store) wrapNewKey(purpose string, generation int, key []byte) ([]byte, error) {
	file, err := s.wrapUnder()
	if err != nil {
		return nil, err
	}
	return wrapKey(file, purpose, generation, key)
}

// pass moves every row still under the previous key to the active one, recording where it stopped.
func (s *Store) pass(ctx context.Context, out *Advance) error {
	active, previous := s.secretsKey.keys()
	pass, err := s.reencrypt(ctx, previous, active, false)
	out.Pass = pass
	if err != nil {
		s.recordFailure(ctx, failureText(err))
		return err
	}
	return nil
}

// failureText is what last_error holds: where a pass stopped and never a value.
func failureText(err error) string {
	var re *rotationError
	if errors.As(err, &re) {
		if errors.Is(err, ErrDecrypt) {
			return "re-encrypting " + re.where + ": the value opens under neither data key"
		}
		return "re-encrypting " + re.where + ": the database refused"
	}
	return "re-encrypting: the database refused"
}

// recordFailure writes last_error on the active data key, best effort: it is a note, not a step.
func (s *Store) recordFailure(ctx context.Context, text string) {
	_, _ = s.pool.Exec(ctx, `UPDATE secrets_keys SET last_error = $1, last_error_at = $2
		WHERE purpose = 'data' AND state = 'active'`, text, s.now())
}

func (s *Store) markResealed(ctx context.Context, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE secrets_keys SET resealed_at = $1, last_error = NULL, last_error_at = NULL
		WHERE purpose = 'data' AND state = 'active'`, at)
	if err != nil {
		return fmt.Errorf("store: mark rows re-encrypted: %w", err)
	}
	return nil
}

// finishUnrecorded writes the rotation's events when every row has moved and none were written.
func (s *Store) finishUnrecorded(ctx context.Context, st dataState, record RecordFunc, out *Advance) error {
	if st.startedBy == "" || st.resealedAt == nil || st.recordedAt != nil || record == nil {
		return nil
	}
	orgs, err := s.ListOrganizations(ctx)
	if err != nil {
		return err
	}
	for _, org := range orgs {
		if err := record(ctx, org.ID, st.generation, st.startedBy); err != nil {
			text := "recording the rotation in organization " + org.ID
			s.recordFailure(ctx, text)
			return fmt.Errorf("%s: %w", text, err)
		}
	}
	_, err = s.pool.Exec(ctx, `UPDATE secrets_keys SET recorded_at = $1, last_error = NULL, last_error_at = NULL
		WHERE purpose = 'data' AND state = 'active'`, s.now())
	if err != nil {
		return fmt.Errorf("store: mark rotation recorded: %w", err)
	}
	out.Recorded = true
	return nil
}

// sweepAndRetire runs the pass once more after the drain: a row it moves means a process sealed under the old key
// meanwhile, and the drain starts again; a clean sweep retires the previous key.
func (s *Store) sweepAndRetire(ctx context.Context, out *Advance) error {
	if err := s.pass(ctx, out); err != nil {
		return err
	}
	if out.Pass.Moved() > 0 {
		return s.markResealed(ctx, s.now())
	}
	err := s.inTx(ctx, "retire the previous data key", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE secrets_keys SET state = 'retired', wrapped = NULL, retired_at = $1
			WHERE purpose = 'data' AND state = 'previous'`, s.now())
		return err
	})
	if err != nil {
		return err
	}
	out.Retired = true
	return s.ReloadKeys(ctx)
}

// Moved counts every row a pass re-encrypted.
func (r Rotation) Moved() int {
	n := r.Users
	for _, c := range r.Organizations {
		n += c.Variables + c.CloudCredentials + c.GitSources + c.Registries + c.TunnelCredentials +
			c.Databases + c.StorageTargets + c.EngineTargets + c.HookSecrets
	}
	return n
}
