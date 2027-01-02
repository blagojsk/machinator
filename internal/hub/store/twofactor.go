package store

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// A user's second factor sits above tenancy with the user it belongs to: the
// secret is sealed under a key derived per user, never per organization,
// because a user belongs to several organizations or to none.

// twoFactorSalt is HKDF's salt for the second factor's two keys, kept apart
// from the variables' so the derivations can never collide.
const twoFactorSalt = "machinator/two-factor/v1"

// ErrTwoFactorEnabled is what starting an enrolment, or opening a session
// without a second factor, returns for a user whose second factor is enabled;
// the latter returns it too when no user row matches.
var ErrTwoFactorEnabled = errors.New("store: a second factor is already enabled")

// ErrCodeRefused is what confirming an enrolment returns when no row accepts
// it: the secret is gone, the factor is already enabled, or the step is not
// newer than the last one accepted.
var ErrCodeRefused = errors.New("store: the code was not accepted")

// userGCM builds the AEAD for one user, under a key derived from the master.
func userGCM(master []byte, userID string) (cipher.AEAD, error) {
	if len(master) != secretsKeyLen {
		return nil, ErrNoSecretsKey
	}
	key, err := hkdf.Key(sha256.New, master, []byte(twoFactorSalt), "user "+userID, secretsKeyLen)
	if err != nil {
		return nil, fmt.Errorf("store: derive user key: %w", err)
	}
	return newGCM(key)
}

// sealUserSecret seals a TOTP secret for one user, with the user id as the
// additional data, so a row copied onto another user fails to open twice
// over.
func sealUserSecret(ring *keyRing, userID, secret string) ([]byte, error) {
	master, err := ring.sealKey()
	if err != nil {
		return nil, err
	}
	return sealUserUnder(master, userID, secret)
}

// sealUserUnder is sealUserSecret under one named master key.
func sealUserUnder(master []byte, userID, secret string) ([]byte, error) {
	gcm, err := userGCM(master, userID)
	if err != nil {
		return nil, err
	}
	return sealWith(gcm, userID, secret)
}

// openUserSecret is sealUserSecret's inverse.
func openUserSecret(ring *keyRing, userID string, sealed []byte) (string, error) {
	return ring.open(func(master []byte) (string, error) { return openUserUnder(master, userID, sealed) })
}

// openUserUnder is openUserSecret under one named master key.
func openUserUnder(master []byte, userID string, sealed []byte) (string, error) {
	gcm, err := userGCM(master, userID)
	if err != nil {
		return "", err
	}
	return openWith(gcm, userID, sealed)
}

// recoveryCodeHash is the hex HMAC-SHA256 of a normalised recovery code under
// a key derived from the master key. The key is what keeps a stolen table from
// being searched; the 80 bits of the code are what keep it from being searched
// with the key.
func recoveryCodeHash(ring *keyRing, code string) (string, error) {
	key, err := ring.recoveryKey()
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// TwoFactor is what is stored of one user's second factor, never the secret.
type TwoFactor struct {
	Enabled bool
	// HasSecret is true for an unconfirmed secret too.
	HasSecret bool
	// StartedAt is when an unconfirmed secret was made; zero when there is none.
	StartedAt time.Time
	// LastStep is the step of the last TOTP code accepted.
	LastStep int64
	// Failures counts consecutive wrong values at the second step.
	Failures int
	// LockedUntil is when the second step stops refusing everything; zero when it is not locked.
	LockedUntil time.Time
}

// TwoFactorOf reads one user's second factor.
func (s *Store) TwoFactorOf(ctx context.Context, userID string) (TwoFactor, error) {
	const q = `SELECT totp_enabled, totp_secret_ciphertext IS NOT NULL, totp_started_at, totp_last_step,
		totp_failures, totp_locked_until FROM users WHERE id = $1`
	var tf TwoFactor
	var started, locked *time.Time
	err := s.pool.QueryRow(ctx, q, userID).
		Scan(&tf.Enabled, &tf.HasSecret, &started, &tf.LastStep, &tf.Failures, &locked)
	if notFound(err) {
		return TwoFactor{}, fmt.Errorf("store: second factor of %q: %w", userID, ErrNotFound)
	}
	if err != nil {
		return TwoFactor{}, fmt.Errorf("store: second factor of %q: %w", userID, err)
	}
	tf.StartedAt, tf.LockedUntil = timeOf(started), timeOf(locked)
	return tf, nil
}

// UserByID returns the user with this id.
func (s *Store) UserByID(ctx context.Context, id string) (model.User, error) {
	q := `SELECT ` + userColumns + ` FROM users WHERE id = $1`
	u, err := scanUser(s.pool.QueryRow(ctx, q, id))
	if notFound(err) {
		return model.User{}, fmt.Errorf("store: user %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.User{}, fmt.Errorf("store: user %q: %w", id, err)
	}
	return u, nil
}

// StartTOTPEnrolment stores a new, unconfirmed secret for a user, sealed, with
// the time it was made. It replaces an unconfirmed secret and refuses while a
// second factor is enabled. Nothing is written without a secrets key, or once it
// was retired (lockForSealing).
func (s *Store) StartTOTPEnrolment(ctx context.Context, userID, secret string, now time.Time) error {
	sealed, err := sealUserSecret(s.secretsKey, userID, secret)
	if err != nil {
		return err
	}
	var started bool
	err = s.inTx(ctx, "start second factor", func(tx pgx.Tx) error {
		if err := s.lockForSealing(ctx, tx, userID); err != nil {
			return err
		}
		const q = `UPDATE users SET totp_secret_ciphertext = $2, totp_started_at = $3
			WHERE id = $1 AND NOT totp_enabled`
		tag, err := tx.Exec(ctx, q, userID, sealed, stored(now))
		started = tag.RowsAffected() == 1
		return err
	})
	if err != nil || started {
		return err
	}
	tf, err := s.TwoFactorOf(ctx, userID)
	if err != nil {
		return err
	}
	if tf.Enabled {
		return ErrTwoFactorEnabled
	}
	return fmt.Errorf("store: start enrolment for %q: %w", userID, ErrNotFound)
}

// lockForSealing does nothing in direct mode. In wrapped mode it locks a user's row and the active data key's, and
// returns ErrNoSecretsKey when there is no such key: a hub that runs on after the key was retired still has the old one
// in memory, and would seal what no later start can open. A retirement locks every user there is when it begins, so
// most wait for it at their own row; one created since waits at the key's, which the retirement deletes.
func (s *Store) lockForSealing(ctx context.Context, tx pgx.Tx, userID string) error {
	if !s.secretsKey.wrapped() {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
		return err
	}
	const q = `SELECT 1 FROM secrets_keys WHERE purpose = 'data' AND state = 'active' FOR KEY SHARE`
	tag, err := tx.Exec(ctx, q)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNoSecretsKey
	}
	return err
}

// TOTPSecret opens a user's stored secret. It is the one read that returns it
// in clear, for checking a code or showing it at enrolment.
func (s *Store) TOTPSecret(ctx context.Context, userID string) (string, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT totp_secret_ciphertext FROM users WHERE id = $1`, userID).Scan(&sealed)
	if notFound(err) || (err == nil && sealed == nil) {
		return "", fmt.Errorf("store: second factor secret of %q: %w", userID, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("store: second factor secret of %q: %w", userID, err)
	}
	return openUserSecret(s.secretsKey, userID, sealed)
}

// ConfirmTOTP enables a user's second factor, replaces their recovery codes
// with codes and ends every session they hold but the one whose cookie value
// is keep, in one transaction; an empty keep ends them all. It is accepted
// only for an unconfirmed secret and a step newer than the last one accepted,
// one row or ErrCodeRefused, so two requests with one code cannot both pass.
// Nor is it accepted once the key was retired (lockForSealing).
func (s *Store) ConfirmTOTP(ctx context.Context, userID string, step int64, codes []string, keep string) error {
	hashes, err := s.hashCodes(codes)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "confirm second factor", func(tx pgx.Tx) error {
		if err := s.lockForSealing(ctx, tx, userID); err != nil {
			return err
		}
		const enable = `UPDATE users SET totp_enabled = TRUE, totp_started_at = NULL, totp_last_step = $2,
			totp_failures = 0, totp_locked_until = NULL
			WHERE id = $1 AND NOT totp_enabled AND totp_secret_ciphertext IS NOT NULL AND totp_last_step < $2`
		tag, err := tx.Exec(ctx, enable, userID, step)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCodeRefused
		}
		if err := replaceCodes(ctx, tx, userID, hashes); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, userID, hashSecret(keep))
		return err
	})
}

// AcceptTOTPStep records step as the last one accepted for an enabled second
// factor, and reports whether it was newer than the one before. It is one
// statement, so two requests with one code cannot both pass.
func (s *Store) AcceptTOTPStep(ctx context.Context, userID string, step int64) (bool, error) {
	const q = `UPDATE users SET totp_last_step = $2 WHERE id = $1 AND totp_enabled AND totp_last_step < $2`
	tag, err := s.pool.Exec(ctx, q, userID, step)
	if err != nil {
		return false, fmt.Errorf("store: accept step for %q: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// UseRecoveryCode marks an unused recovery code used and reports whether it
// was one. code is the normalised code; one statement, so two requests with
// one code cannot both pass.
func (s *Store) UseRecoveryCode(ctx context.Context, userID, code string, now time.Time) (bool, error) {
	hash, err := recoveryCodeHash(s.secretsKey, code)
	if err != nil {
		return false, err
	}
	const q = `UPDATE recovery_codes SET used_at = $3 WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`
	tag, err := s.pool.Exec(ctx, q, userID, hash, stored(now))
	if err != nil {
		return false, fmt.Errorf("store: use recovery code for %q: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// ReplaceRecoveryCodes deletes every recovery code a user holds and stores
// codes, normalised, in one transaction.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, codes []string) error {
	hashes, err := s.hashCodes(codes)
	if err != nil {
		return err
	}
	return s.inTx(ctx, "replace recovery codes", func(tx pgx.Tx) error {
		return replaceCodes(ctx, tx, userID, hashes)
	})
}

// UnusedRecoveryCodes counts a user's recovery codes that are still good.
func (s *Store) UnusedRecoveryCodes(ctx context.Context, userID string) (int, error) {
	var n int
	const q = `SELECT COUNT(*) FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL`
	if err := s.pool.QueryRow(ctx, q, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count recovery codes of %q: %w", userID, err)
	}
	return n, nil
}

// ClearTwoFactor removes a user's second factor: the flag, the secret, the
// counters, the lock and every recovery code, in one transaction, and with
// them every session the user holds when endSessions is set.
func (s *Store) ClearTwoFactor(ctx context.Context, userID string, endSessions bool) error {
	return s.inTx(ctx, "clear second factor", func(tx pgx.Tx) error {
		const clear = `UPDATE users SET totp_enabled = FALSE, totp_secret_ciphertext = NULL, totp_started_at = NULL,
			totp_last_step = 0, totp_failures = 0, totp_locked_until = NULL WHERE id = $1`
		if _, err := tx.Exec(ctx, clear, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1`, userID); err != nil {
			return err
		}
		if endSessions {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearUnconfirmedTOTP removes an unconfirmed secret and the time it was made.
// An enabled second factor is left alone.
func (s *Store) ClearUnconfirmedTOTP(ctx context.Context, userID string) error {
	const q = `UPDATE users SET totp_secret_ciphertext = NULL, totp_started_at = NULL
		WHERE id = $1 AND NOT totp_enabled`
	if _, err := s.pool.Exec(ctx, q, userID); err != nil {
		return fmt.Errorf("store: clear unconfirmed secret of %q: %w", userID, err)
	}
	return nil
}

// ReserveTwoFactorAttempt takes one attempt at the second step before the value
// is checked, in one statement that refuses while the user is locked: it adds
// one to the count and sets the lock by the schedule, 15 minutes at 5
// attempts, an hour at 10, four hours at 15, 24 hours at 20 and at every five
// after. It returns the new count and the lock it set, zero when none is in
// force, and reserved false, changing nothing, while a lock is in force.
// ClearTwoFactorFailures gives the attempts back on a value that verifies.
func (s *Store) ReserveTwoFactorAttempt(ctx context.Context, userID string, now time.Time) (
	failures int, locked time.Time, reserved bool, err error) {
	const q = `UPDATE users SET totp_failures = totp_failures + 1,
		totp_locked_until = CASE
			WHEN totp_failures + 1 >= 20 AND (totp_failures + 1) % 5 = 0 THEN $2::timestamptz + INTERVAL '24 hours'
			WHEN totp_failures + 1 = 15 THEN $2::timestamptz + INTERVAL '4 hours'
			WHEN totp_failures + 1 = 10 THEN $2::timestamptz + INTERVAL '1 hour'
			WHEN totp_failures + 1 = 5 THEN $2::timestamptz + INTERVAL '15 minutes'
			ELSE totp_locked_until END
		WHERE id = $1 AND (totp_locked_until IS NULL OR totp_locked_until <= $2::timestamptz)
		RETURNING totp_failures, totp_locked_until`
	var until *time.Time
	err = s.pool.QueryRow(ctx, q, userID, stored(now)).Scan(&failures, &until)
	if notFound(err) {
		if _, err := s.TwoFactorOf(ctx, userID); err != nil {
			return 0, time.Time{}, false, err
		}
		return 0, time.Time{}, false, nil
	}
	if err != nil {
		return 0, time.Time{}, false, fmt.Errorf("store: reserve attempt for %q: %w", userID, err)
	}
	return failures, timeOf(until), true, nil
}

// ReleaseTwoFactorAttempt gives back the attempt a reservation took when the
// value could not be checked for a reason that is not the person's, ending the
// lock that reservation started. It changes nothing once the count has moved
// past failures, the count that reservation returned.
func (s *Store) ReleaseTwoFactorAttempt(ctx context.Context, userID string, failures int) error {
	const q = `UPDATE users SET totp_failures = totp_failures - 1,
		totp_locked_until = CASE
			WHEN totp_failures IN (5, 10, 15) OR (totp_failures >= 20 AND totp_failures % 5 = 0) THEN NULL
			ELSE totp_locked_until END
		WHERE id = $1 AND totp_failures = $2 AND totp_failures > 0`
	if _, err := s.pool.Exec(ctx, q, userID, failures); err != nil {
		return fmt.Errorf("store: release attempt of %q: %w", userID, err)
	}
	return nil
}

// ClearTwoFactorFailures sets a user's wrong-value count back to 0 and ends the
// lock the attempt that verified may itself have started.
func (s *Store) ClearTwoFactorFailures(ctx context.Context, userID string) error {
	const q = `UPDATE users SET totp_failures = 0, totp_locked_until = NULL
		WHERE id = $1 AND (totp_failures <> 0 OR totp_locked_until IS NOT NULL)`
	if _, err := s.pool.Exec(ctx, q, userID); err != nil {
		return fmt.Errorf("store: clear failures of %q: %w", userID, err)
	}
	return nil
}

// CountTOTPSecrets counts the users holding a stored secret, confirmed or not.
// It is what the hub asks at startup: a database holding one and no
// configured key could open none of them.
func (s *Store) CountTOTPSecrets(ctx context.Context) (int, error) {
	var n int
	const q = `SELECT COUNT(*) FROM users WHERE totp_secret_ciphertext IS NOT NULL`
	if err := s.pool.QueryRow(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count second factors: %w", err)
	}
	return n, nil
}

// MemberTwoFactor is one member of an organization as the owner's reset list
// shows them.
type MemberTwoFactor struct {
	User model.User
	Role model.Role
}

// MembersWithTwoFactor lists an organization's members, by email, with whether
// each has a second factor enabled.
func (s *Store) MembersWithTwoFactor(ctx context.Context, orgID string) ([]MemberTwoFactor, error) {
	q := `SELECT ` + columnsOf("u", userColumns) + `, m.role FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 ORDER BY u.email`
	rows, err := s.pool.Query(ctx, q, orgID)
	if err != nil {
		return nil, fmt.Errorf("store: members of %q: %w", orgID, err)
	}
	defer rows.Close()
	out := make([]MemberTwoFactor, 0)
	for rows.Next() {
		var m MemberTwoFactor
		var role string
		if err := rows.Scan(&m.User.ID, &m.User.Email, &m.User.Name, &m.User.IsAdmin, &m.User.Active,
			&m.User.CreatedAt, &m.User.TwoFactor, &role); err != nil {
			return nil, fmt.Errorf("store: members of %q: %w", orgID, err)
		}
		m.Role = model.Role(role)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: members of %q: %w", orgID, err)
	}
	return out, nil
}

// MemberOf returns a user and their role in an organization, or ErrNotFound
// when they are not a member of it.
func (s *Store) MemberOf(ctx context.Context, orgID, userID string) (model.User, model.Role, error) {
	q := `SELECT ` + columnsOf("u", userColumns) + `, m.role FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 AND m.user_id = $2`
	var u model.User
	var role string
	err := s.pool.QueryRow(ctx, q, orgID, userID).Scan(&u.ID, &u.Email, &u.Name, &u.IsAdmin, &u.Active,
		&u.CreatedAt, &u.TwoFactor, &role)
	if notFound(err) {
		return model.User{}, "", fmt.Errorf("store: member %q of %q: %w", userID, orgID, ErrNotFound)
	}
	if err != nil {
		return model.User{}, "", fmt.Errorf("store: member %q of %q: %w", userID, orgID, err)
	}
	return u, model.Role(role), nil
}

// CountMemberships counts the organizations a user belongs to.
func (s *Store) CountMemberships(ctx context.Context, userID string) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM memberships WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count memberships of %q: %w", userID, err)
	}
	return n, nil
}

// hashCodes is the hash stored for each normalised recovery code.
func (s *Store) hashCodes(codes []string) ([]string, error) {
	hashes := make([]string, 0, len(codes))
	for _, code := range codes {
		hash, err := recoveryCodeHash(s.secretsKey, code)
		if err != nil {
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	return hashes, nil
}

// replaceCodes deletes a user's recovery codes and stores hashes in their place.
func replaceCodes(ctx context.Context, tx pgx.Tx, userID string, hashes []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, hash := range hashes {
		const q = `INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1, $2)`
		if _, err := tx.Exec(ctx, q, userID, hash); err != nil {
			return err
		}
	}
	return nil
}

// inTx runs fn in one transaction on the pool, for the tables above tenancy.
func (s *Store) inTx(ctx context.Context, what string, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: %s: %w", what, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return fmt.Errorf("store: %s: %w", what, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: %s: %w", what, err)
	}
	return nil
}
