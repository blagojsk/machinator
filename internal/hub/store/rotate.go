package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// RotationCount is one organization's share of a key rotation: the rows
// re-encrypted under the new key, and the rows that already opened under it
// and were left as they were.
type RotationCount struct {
	OrgID                    string
	Variables                int
	CloudCredentials         int
	GitSources               int
	Registries               int
	TunnelCredentials        int
	Databases                int
	StorageTargets           int
	EngineTargets            int
	HookSecrets              int
	SkippedVariables         int
	SkippedCloudCredentials  int
	SkippedGitSources        int
	SkippedRegistries        int
	SkippedTunnelCredentials int
	SkippedDatabases         int
	SkippedStorageTargets    int
	SkippedEngineTargets     int
	SkippedHookSecrets       int
}

// counters returns where one organization column's counts are kept.
func (c *RotationCount) counters(col sealedColumn) (rotated, skipped *int) {
	switch col.table {
	case "variables":
		return &c.Variables, &c.SkippedVariables
	case "cloud_credentials":
		return &c.CloudCredentials, &c.SkippedCloudCredentials
	case "git_sources":
		return &c.GitSources, &c.SkippedGitSources
	case "registries":
		return &c.Registries, &c.SkippedRegistries
	case "tunnel_credentials":
		return &c.TunnelCredentials, &c.SkippedTunnelCredentials
	case "databases":
		return &c.Databases, &c.SkippedDatabases
	case "storage_targets":
		return &c.StorageTargets, &c.SkippedStorageTargets
	case "engine_targets":
		return &c.EngineTargets, &c.SkippedEngineTargets
	default:
		return &c.HookSecrets, &c.SkippedHookSecrets
	}
}

// Rotation is what a key rotation did: each organization's counts, and the
// hub-wide share of the users' second factors.
type Rotation struct {
	Organizations []RotationCount
	// Users and SkippedUsers are the TOTP secrets re-encrypted and the ones
	// already under the new key.
	Users, SkippedUsers int
	// RecoveryCodes is how many recovery codes were deleted: a keyed hash
	// cannot be moved to a new key without the code.
	RecoveryCodes int
}

// sealedColumn names one table's sealed column. Both names are constants of
// this package and never input. perUser marks the one column keyed per user
// rather than per organization; nullable marks a column a row may leave NULL.
type sealedColumn struct {
	table, column     string
	noun              string
	perUser, nullable bool
}

// holds is the condition of a row whose column holds a sealed value. One of zero bytes was discarded with the secrets
// key: a sealed value is its nonce, its text and its tag, and so never that short.
func (c sealedColumn) holds() string { return "octet_length(" + c.column + ") > 0" }

// sealedColumns is the rotation inventory: every sealed column, and the only
// ones. The schema test fails on a BYTEA column that is not listed here.
var sealedColumns = []sealedColumn{
	{table: "variables", noun: "variables", column: "value_ciphertext"},
	{table: "cloud_credentials", noun: "cloud credentials", column: "token_ciphertext"},
	{table: "git_sources", noun: "git sources", column: "config_ciphertext"},
	{table: "registries", noun: "registries", column: "secret_ciphertext"},
	{table: "tunnel_credentials", noun: "tunnel credentials", column: "config_ciphertext"},
	{table: "databases", noun: "managed databases", column: "credentials_ciphertext"},
	{table: "storage_targets", noun: "storage targets", column: "secret_ciphertext"},
	{table: "engine_targets", noun: "engine target URLs", column: "url_ciphertext", nullable: true},
	{table: "applications", noun: "deploy hook secrets", column: "hook_secret", nullable: true},
	{table: "users", noun: "second factors", column: "totp_secret_ciphertext", perUser: true, nullable: true},
}

// orgSealedColumns is the inventory's organization columns, in rotation order.
func orgSealedColumns() []sealedColumn {
	var out []sealedColumn
	for _, c := range sealedColumns {
		if !c.perUser {
			out = append(out, c)
		}
	}
	return out
}

// reseal is one row's new ciphertext.
type reseal struct {
	id     string
	was    []byte
	sealed []byte
}

// RotateSecretsKey re-encrypts every sealed column of the rotation inventory
// under a new master key and leaves the store using it. newEncoded is base64 of 32 bytes, as
// MACHINATOR_SECRETS_KEY is.
//
// All ten hold ciphertext under a key derived from the same master key, so a
// rotation that touched only variables would leave the rest permanently
// undecryptable the moment s.secretsKey below changes -- there is no other copy
// of the old key once this returns.
//
// One transaction per organization per table, and one for the users, not one
// for the hub: a rotation is a long write over rows a running hub is also
// reading. A run can be repeated: every row is first opened under the new key,
// and a row that opens is already rotated and is skipped, so a run after a
// failure finishes what the first left and a run on a rotated hub changes
// nothing. The caller changes the environment only after a run that reported
// no error.
//
// Recovery codes are a keyed hash and cannot be moved to a new key, so the
// users' transaction deletes them -- but only when it re-sealed a secret: a
// run that rotated nothing leaves the codes people made under the new key.
func (s *Store) RotateSecretsKey(ctx context.Context, newEncoded string) (Rotation, error) {
	var out Rotation
	if !s.HasSecretsKey() {
		return out, ErrNoSecretsKey
	}
	next, err := decodeSecretsKey(newEncoded)
	if err != nil {
		return out, err
	}
	old, _ := s.secretsKey.keys()
	out, err = s.reencrypt(ctx, old, next, true)
	if err != nil {
		return out, err
	}
	s.secretsKey.replaceDirect(next)
	return out, nil
}

// reencrypt moves every sealed row from old to next: each organization column one transaction per organization per
// table, then the second factors in one more. A row that opens under next is skipped. deleteCodes says whether the
// recovery codes go when a second factor moved, which only a rotation of a direct-mode master key needs.
func (s *Store) reencrypt(ctx context.Context, old, next []byte, deleteCodes bool) (Rotation, error) {
	var out Rotation
	orgs, err := s.ListOrganizations(ctx)
	if err != nil {
		return out, err
	}
	out.Organizations = make([]RotationCount, 0, len(orgs))
	for _, org := range orgs {
		o := s.Org(org.ID)
		c := RotationCount{OrgID: org.ID}
		for _, column := range orgSealedColumns() {
			rotated, skipped := c.counters(column)
			var err error
			*rotated, *skipped, err = o.rotateSealed(ctx, column, old, next)
			if err != nil {
				return out, fmt.Errorf("store: rotate %s: %w", org.Name, err)
			}
		}
		out.Organizations = append(out.Organizations, c)
	}
	out.Users, out.SkippedUsers, out.RecoveryCodes, err = s.rotateUsers(ctx, old, next, deleteCodes)
	if err != nil {
		return out, fmt.Errorf("store: rotate second factors: %w", err)
	}
	return out, nil
}

// rotateSealed re-encrypts one organization's rows of one sealed column,
// reading with old and writing with next, in one transaction. A row that
// already opens under next is skipped.
func (o *OrgStore) rotateSealed(ctx context.Context, c sealedColumn, old, next []byte) (rotated, skipped int,
	err error) {
	selectRows := fmt.Sprintf(`SELECT id, %s FROM %s WHERE org_id = $1 AND %s`, c.column, c.table, c.holds())
	update := fmt.Sprintf(`UPDATE %s SET %s = $3 WHERE org_id = $1 AND id = $2 AND %s = $4`,
		c.table, c.column, c.column)
	err = o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectRows, o.orgID)
		if err != nil {
			return err
		}
		// Collected before anything is written: an UPDATE on the same table
		// while its rows are still streaming is what a driver cannot do on one
		// connection.
		var pending []reseal
		skipped = 0
		for rows.Next() {
			var id string
			var sealed []byte
			if err := rows.Scan(&id, &sealed); err != nil {
				rows.Close()
				return err
			}
			if _, err := openUnder(next, o.orgID, sealed); err == nil {
				skipped++
				continue
			}
			value, err := openUnder(old, o.orgID, sealed)
			if err != nil {
				rows.Close()
				return err
			}
			resealed, err := sealUnder(next, o.orgID, value)
			if err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, reseal{id: id, was: sealed, sealed: resealed})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if o.st.afterRotationRead != nil {
			o.st.afterRotationRead(o.orgID, c.table)
		}
		rotated = 0
		for _, p := range pending {
			tag, err := tx.Exec(ctx, update, o.orgID, p.id, p.sealed, p.was)
			if err != nil {
				return err
			}
			// A row that no longer holds what was read was written meanwhile; it stays as written and the
			// next pass finds it if it is still under the old key.
			if tag.RowsAffected() == 0 {
				skipped++
				continue
			}
			rotated++
		}
		return nil
	})
	if err != nil {
		return 0, 0, &rotationError{where: c.table + " in organization " + o.orgID, err: err}
	}
	return rotated, skipped, nil
}

// rotationError says where a pass stopped. Its text names a table and an organization or a user and never a value.
type rotationError struct {
	where string
	err   error
}

func (e *rotationError) Error() string { return e.where + ": " + e.err.Error() }

func (e *rotationError) Unwrap() error { return e.err }

// rotateUsers re-encrypts every TOTP secret, each under its per-user key
// derived from next, and deletes the recovery codes when it re-sealed any, in
// one transaction. A secret that already opens under next is skipped. The rows
// are locked as they are read, so an enrolment a running hub starts or confirms
// meanwhile waits for the commit and is never overwritten with the older value.
// The lock is FOR NO KEY UPDATE, not FOR UPDATE: a recovery code insert takes
// FOR KEY SHARE on its user row, which only the stronger lock would block.
func (s *Store) rotateUsers(ctx context.Context, old, next []byte, deleteCodes bool) (rotated, skipped, codes int,
	err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id, totp_secret_ciphertext FROM users WHERE totp_secret_ciphertext IS NOT NULL
		ORDER BY id FOR NO KEY UPDATE`)
	if err != nil {
		return 0, 0, 0, err
	}
	var pending []reseal
	for rows.Next() {
		var id string
		var sealed []byte
		if err := rows.Scan(&id, &sealed); err != nil {
			rows.Close()
			return 0, 0, 0, err
		}
		if _, err := openUserUnder(next, id, sealed); err == nil {
			skipped++
			continue
		}
		secret, err := openUserUnder(old, id, sealed)
		if err != nil {
			rows.Close()
			return 0, 0, 0, &rotationError{where: "second factor of user " + id, err: err}
		}
		resealed, err := sealUserUnder(next, id, secret)
		if err != nil {
			rows.Close()
			return 0, 0, 0, err
		}
		pending = append(pending, reseal{id: id, sealed: resealed})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, 0, err
	}
	for _, p := range pending {
		if _, err := tx.Exec(ctx, `UPDATE users SET totp_secret_ciphertext = $2 WHERE id = $1`, p.id, p.sealed); err != nil {
			return 0, 0, 0, err
		}
	}
	if len(pending) > 0 && deleteCodes {
		tag, err := tx.Exec(ctx, `DELETE FROM recovery_codes`)
		if err != nil {
			return 0, 0, 0, err
		}
		codes = int(tag.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, 0, err
	}
	return len(pending), skipped, codes, nil
}

// SealedCount is how many sealed values of one kind the hub holds.
type SealedCount struct {
	// Kind is what the kind is called in a refusal.
	Kind  string
	Count int
}

// CountSealedAcrossOrganizations counts the values held in every organization column of the rotation inventory, so
// the hub can say at start which kind it holds that it has no key for.
func (a *AcrossStore) CountSealedAcrossOrganizations(ctx context.Context) ([]SealedCount, error) {
	var out []SealedCount
	err := a.within(ctx, func(tx pgx.Tx) error {
		out = out[:0]
		for _, c := range orgSealedColumns() {
			var n int
			q := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE %s`, c.table, c.holds())
			if err := tx.QueryRow(ctx, q).Scan(&n); err != nil {
				return err
			}
			out = append(out, SealedCount{Kind: c.noun, Count: n})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: count sealed values: %w", err)
	}
	return out, nil
}
