package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// SecondFactorError is what RetireSecretsKey returns while a user has a second factor on.
type SecondFactorError struct {
	Emails []string
}

func (e *SecondFactorError) Error() string {
	return `a second factor needs the secrets key; switch it off or run "machinator user reset-two-factor" for: ` +
		strings.Join(e.Emails, ", ")
}

// KeyUse is everything in the database that the secrets key seals or protects.
type KeyUse struct {
	// Values is the sealed values of each organization column of the rotation inventory, in its order.
	Values []SealedCount
	// SecondFactors is the emails of the users whose second factor is on.
	SecondFactors []string
	// Unconfirmed is how many users began a second factor and never confirmed it.
	Unconfirmed   int
	RecoveryCodes int
	// DataKeys is how many rows secrets_keys holds, the retired ones too.
	DataKeys int

	values map[string]int // by organization
}

// Empty reports whether nothing is left for the key to seal or protect.
func (u KeyUse) Empty() bool {
	return u.total() == 0 && len(u.SecondFactors) == 0 && u.Unconfirmed == 0 && u.RecoveryCodes == 0 && u.DataKeys == 0
}

func (u KeyUse) total() int {
	n := 0
	for _, c := range u.Values {
		n += c.Count
	}
	return n
}

// KeyUse counts what the secrets key seals, in every organization, and changes nothing.
func (s *Store) KeyUse(ctx context.Context) (KeyUse, error) {
	var out KeyUse
	err := s.Across().within(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = readKeyUse(ctx, tx)
		return err
	})
	if err != nil {
		return KeyUse{}, fmt.Errorf("store: count what the secrets key seals: %w", err)
	}
	return out, nil
}

// readKeyUse counts in a transaction that reaches every organization.
func readKeyUse(ctx context.Context, tx pgx.Tx) (KeyUse, error) {
	out := KeyUse{values: map[string]int{}}
	users, err := tx.Query(ctx, `SELECT email, totp_enabled FROM users
		WHERE totp_enabled OR totp_secret_ciphertext IS NOT NULL ORDER BY email`)
	if err != nil {
		return KeyUse{}, err
	}
	var email string
	var enabled bool
	if _, err := pgx.ForEachRow(users, []any{&email, &enabled}, func() error {
		if enabled {
			out.SecondFactors = append(out.SecondFactors, email)
		} else {
			out.Unconfirmed++
		}
		return nil
	}); err != nil {
		return KeyUse{}, err
	}
	for _, c := range orgSealedColumns() {
		rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT org_id, COUNT(*) FROM %s WHERE %s GROUP BY org_id`,
			c.table, c.holds()))
		if err != nil {
			return KeyUse{}, err
		}
		count := SealedCount{Kind: c.noun}
		var orgID string
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&orgID, &n}, func() error {
			count.Count += n
			out.values[orgID] += n
			return nil
		}); err != nil {
			return KeyUse{}, err
		}
		out.Values = append(out.Values, count)
	}
	err = tx.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM recovery_codes), (SELECT COUNT(*) FROM secrets_keys)`).
		Scan(&out.RecoveryCodes, &out.DataKeys)
	return out, err
}

// RetireSecretsKey discards everything KeyUse counts, in one transaction, and returns what it discarded. Every row of
// an organization stays: its value becomes zero bytes long, which the constraints on all nine columns allow and NULL
// is not. Each organization gets an action event that names actor, unless there was nothing to discard. It refuses
// with a SecondFactorError while a user has a second factor on, and with ErrRotationRunning while another process
// holds the rotation's lock.
func (s *Store) RetireSecretsKey(ctx context.Context, actor string) (KeyUse, error) {
	lock, err := s.tryRotationLock(ctx)
	if err != nil {
		return KeyUse{}, err
	}
	if lock == nil {
		return KeyUse{}, ErrRotationRunning
	}
	defer lock.release()
	var use KeyUse
	err = s.Across().within(ctx, func(tx pgx.Tx) error {
		// The keys first, so that whoever seals a second factor waits from before the count until the commit
		// (lockForSealing), and a user created meanwhile too. Then every user, so that none turns theirs off in between.
		for _, q := range []string{`SELECT 1 FROM secrets_keys ORDER BY purpose, generation FOR UPDATE`,
			`SELECT 1 FROM users ORDER BY id FOR NO KEY UPDATE`} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		if use, err = readKeyUse(ctx, tx); err != nil {
			return err
		}
		if len(use.SecondFactors) > 0 {
			return &SecondFactorError{Emails: use.SecondFactors}
		}
		if use.Empty() {
			return nil
		}
		return s.discard(ctx, tx, use, actor)
	})
	var refused *SecondFactorError
	if errors.As(err, &refused) {
		return KeyUse{}, refused
	}
	if err != nil {
		return KeyUse{}, fmt.Errorf("store: retire the secrets key: %w", err)
	}
	return use, nil
}

const stopTheHub = "stop the hub and run secrets retire again"

// discard empties what use counted. A statement that changed another number of rows than were counted, or a count
// afterwards that is not zero, fails the transaction.
func (s *Store) discard(ctx context.Context, tx pgx.Tx, use KeyUse, actor string) error {
	change := func(what string, want int, q string) error {
		tag, err := tx.Exec(ctx, q)
		if err == nil && tag.RowsAffected() != int64(want) {
			err = fmt.Errorf("%s: counted %d and changed %d; %s", what, want, tag.RowsAffected(), stopTheHub)
		}
		return err
	}
	for i, c := range orgSealedColumns() {
		q := fmt.Sprintf(`UPDATE %s SET %s = ''::bytea WHERE %s`, c.table, c.column, c.holds())
		if err := change(c.noun, use.Values[i].Count, q); err != nil {
			return err
		}
	}
	if err := change("unconfirmed second factors", use.Unconfirmed, `UPDATE users SET totp_secret_ciphertext = NULL,
		totp_started_at = NULL WHERE NOT totp_enabled AND totp_secret_ciphertext IS NOT NULL`); err != nil {
		return err
	}
	if err := change("recovery codes", use.RecoveryCodes, `DELETE FROM recovery_codes`); err != nil {
		return err
	}
	if err := change("data keys", use.DataKeys, `DELETE FROM secrets_keys`); err != nil {
		return err
	}
	left, err := readKeyUse(ctx, tx)
	if err != nil {
		return err
	}
	if !left.Empty() {
		return fmt.Errorf("%d values, %d second factors, %d recovery codes and %d data keys are still there; "+
			stopTheHub, left.total(), len(left.SecondFactors)+left.Unconfirmed, left.RecoveryCodes, left.DataKeys)
	}
	orgs, err := collect[struct{ ID string }](ctx, tx, `SELECT id FROM organizations ORDER BY id`)
	if err != nil {
		return err
	}
	for _, org := range orgs {
		o := s.Org(org.ID)
		e := o.prepareEvent(model.Event{Kind: model.EventAction, Subject: "secrets key", Actor: actor,
			Message: fmt.Sprintf("secrets key retired; discarded %d values, removed %d data keys",
				use.values[org.ID], use.DataKeys)})
		if err := o.insertEvent(ctx, tx, &e); err != nil {
			return err
		}
	}
	return nil
}
