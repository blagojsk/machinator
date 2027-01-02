package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The client's name and the member's email are subselects rather than joins, so TokenBySecret stays one UPDATE.
const tokenColumns = `id, org_id, name, scopes, created_at, last_used, expires_at, revoked_at, COALESCE(project_id, ''),
	COALESCE(client_id, ''), COALESCE(user_id, ''), refresh_expires_at,
	COALESCE((SELECT c.name FROM oauth_clients c WHERE c.id = tokens.client_id), ''),
	COALESCE((SELECT u.email FROM users u WHERE u.id = tokens.user_id), '')`

// ErrGrantNotRotatable is what RotateToken answers for a token a person consented to: a copy of it would lose the
// client and the member it is bound by, and with them the reach that member has.
var ErrGrantNotRotatable = errors.New("a token a person consented to is revoked and consented to again, never rotated")

// CreateToken issues an API credential and returns it together with its
// secret. The secret is returned exactly once: only its SHA-256 is stored, so
// a lost token is revoked and reissued, never recovered.
//
// expiresAt is when the token stops authenticating; the zero time means
// never, which is what every token 002_organizations.sql carried forward and
// every one created without --expires still gets.
//
// projectID restricts the token to one project of the organization; "" leaves it unrestricted. A project of
// another organization is [ErrNotFound].
//
// This is the API side of the wall. A token created here can authenticate
// /api/* and /mcp and can never authenticate /api/agent/*, because that path
// resolves through HostByToken and a different table.
func (o *OrgStore) CreateToken(ctx context.Context, name string, scopes []model.Scope, expiresAt time.Time, projectID string) (model.Token, string, error) {
	return o.createToken(ctx, name, scopes, expiresAt, projectID, nil)
}

// CreateTokenRecording is [OrgStore.CreateToken] and the write of the event that records it, built from the new
// token, in one transaction: a failed event write leaves no token, so the same call made again succeeds.
func (o *OrgStore) CreateTokenRecording(ctx context.Context, name string, scopes []model.Scope, expiresAt time.Time,
	projectID string, event func(model.Token) model.Event) (model.Token, string, model.Event, error) {
	var e model.Event
	t, secret, err := o.createToken(ctx, name, scopes, expiresAt, projectID, func(tx pgx.Tx, t model.Token) error {
		e = o.prepareEvent(event(t))
		return recordEvent(o.insertEvent(ctx, tx, &e))
	})
	return t, secret, e, err
}

// createToken is CreateToken with a step that runs in its transaction once the row exists.
func (o *OrgStore) createToken(ctx context.Context, name string, scopes []model.Scope, expiresAt time.Time,
	projectID string, after func(pgx.Tx, model.Token) error) (model.Token, string, error) {
	name, err := requiredName(name, "token name")
	if err != nil {
		return model.Token{}, "", err
	}
	if len(scopes) == 0 {
		return model.Token{}, "", errors.New("store: token needs at least one scope")
	}
	for _, sc := range scopes {
		if sc != model.ScopeRead && sc != model.ScopeAct {
			return model.Token{}, "", fmt.Errorf("store: unknown scope %q", sc)
		}
	}
	secret, err := randomHex(16)
	if err != nil {
		return model.Token{}, "", err
	}
	created := o.st.now()
	var id int64
	var t model.Token
	err = o.within(ctx, func(tx pgx.Tx) error {
		// The partial unique index on (org_id, name) -- true only among rows
		// with no revoked_at -- is the guarantee. This read exists only so
		// that the common mistake reads as a sentence instead of a
		// constraint violation.
		var taken int
		const count = `SELECT COUNT(*) FROM tokens WHERE org_id = $1 AND name = $2 AND revoked_at IS NULL`
		if err := tx.QueryRow(ctx, count, o.orgID, name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return fmt.Errorf("token %q already exists", name)
		}
		if projectID != "" {
			const project = `SELECT COUNT(*) FROM projects WHERE org_id = $1 AND id = $2`
			var found int
			if err := tx.QueryRow(ctx, project, o.orgID, projectID).Scan(&found); err != nil {
				return err
			}
			if found == 0 {
				return ErrNotFound
			}
		}
		const q = `INSERT INTO tokens (org_id, name, hash, scopes, created_at, expires_at, project_id)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, '')) RETURNING id`
		if err := tx.QueryRow(ctx, q, o.orgID, name, hashSecret(secret), scopeStrings(scopes), created,
			nullTime(expiresAt), projectID).Scan(&id); err != nil {
			return err
		}
		t = model.Token{ID: id, OrgID: o.orgID, Name: name, Scopes: scopes, CreatedAt: created,
			ExpiresAt: stored(expiresAt), ProjectID: projectID}
		if after != nil {
			return after(tx, t)
		}
		return nil
	})
	if err != nil {
		return model.Token{}, "", fmt.Errorf("store: create token %q: %w", name, err)
	}
	return t, secret, nil
}

// TokenBySecret resolves the bearer token on an API or MCP request and
// touches last_used, and with it the organization the token acts in. A token
// that has expired or been revoked refuses with the same [ErrNotFound] as one
// that never existed -- there is nothing about either a caller presenting a
// dead secret needs to be told beyond "unauthorized".
//
// It stays on Store, and crosses organizations, because it is one of the two
// lookups that discover an organization: there is nothing to scope by until
// the secret has resolved. The touch only moves the stored value forward when
// it is more than five minutes stale, so an agent calling MCP tools in a loop
// does not put a write on every call. The returned token carries whatever
// last_used now holds, touched or not.
func (s *Store) TokenBySecret(ctx context.Context, secret string) (model.Token, error) {
	// RETURNING makes the touch and the read one statement, so there is no
	// window in which a second request reads the row between the update and
	// the select. The CASE keeps that to one statement while skipping the
	// write itself when the existing value is already recent enough.
	//
	// revoked_at IS NULL and the expiry comparison sit in the WHERE clause
	// rather than after the scan: a row excluded by either matches nothing,
	// UPDATE affects zero rows, and RETURNING hands back none -- the same
	// shape a wrong secret produces, with no second branch to keep in step.
	const q = `UPDATE tokens SET last_used = CASE
			WHEN last_used IS NULL OR last_used < $1::timestamptz - interval '5 minutes' THEN $1::timestamptz
			ELSE last_used
		END WHERE hash = $2 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $1::timestamptz)
		RETURNING ` + tokenColumns
	used := s.now()
	var t model.Token
	err := s.Across().within(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = scanToken(tx.QueryRow(ctx, q, used, hashSecret(secret)))
		return err
	})
	if notFound(err) {
		return model.Token{}, fmt.Errorf("store: api token: %w", ErrNotFound)
	}
	if err != nil {
		return model.Token{}, fmt.Errorf("store: token by secret: %w", err)
	}
	return t, nil
}

// ListTokens returns the organization's API tokens, sorted by name. The
// secrets are not there to return.
func (o *OrgStore) ListTokens(ctx context.Context) ([]model.Token, error) {
	tokens := make([]model.Token, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+tokenColumns+` FROM tokens WHERE org_id = $1 ORDER BY name`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanToken(rows)
			if err != nil {
				return err
			}
			tokens = append(tokens, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list tokens: %w", err)
	}
	return tokens, nil
}

// RevokeToken marks an API token revoked rather than deleting it, so an event
// that named it as its actor still resolves the row afterwards. The next
// request that presents its secret fails to resolve, which is what
// revocation means here: there is no session to end. A token already revoked
// is [ErrNotFound] -- there is nothing left for a second revoke to do.
func (o *OrgStore) RevokeToken(ctx context.Context, id int64) error {
	subject := fmt.Sprintf("store: revoke token %d", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE tokens SET revoked_at = $1 WHERE org_id = $2 AND id = $3 AND revoked_at IS NULL`
		tag, err := tx.Exec(ctx, q, o.st.now(), o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// RevokeTokenRecording is [OrgStore.RevokeToken] and the write of the event that records it, in one transaction: a
// failed event write leaves the token live, so running the revoke again completes it.
func (o *OrgStore) RevokeTokenRecording(ctx context.Context, id int64, e model.Event) (model.Event, error) {
	e = o.prepareEvent(e)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `UPDATE tokens SET revoked_at = $1 WHERE org_id = $2 AND id = $3 AND revoked_at IS NULL`
		tag, err := tx.Exec(ctx, q, o.st.now(), o.orgID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return recordEvent(o.insertEvent(ctx, tx, &e))
	})
	if notFound(err) {
		return model.Event{}, fmt.Errorf("store: revoke token %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Event{}, fmt.Errorf("store: revoke token %d: %w", id, err)
	}
	return e, nil
}

// RotateTokenRecording is [OrgStore.RotateToken] and the write of the event that records it, built from the new
// token, in one transaction: a failed event write leaves the original token as it was.
func (o *OrgStore) RotateTokenRecording(ctx context.Context, id int64,
	event func(model.Token) model.Event) (model.Token, string, model.Event, error) {
	var e model.Event
	t, secret, err := o.rotateToken(ctx, id, func(tx pgx.Tx, t model.Token) error {
		e = o.prepareEvent(event(t))
		return recordEvent(o.insertEvent(ctx, tx, &e))
	})
	return t, secret, e, err
}

// RotateToken issues a new secret for the token id under this organization,
// keeping its name, scopes and expiry, and revokes the old row in the same
// transaction that creates the new one -- so a failure part way through
// leaves the original token exactly as it was, never both rows live and
// never neither.
//
// The old row is marked revoked before the new one is inserted, in that
// order and not the other way round: the partial unique index
// 011_token_expiry.sql put in the table's place holds only among rows with
// no revoked_at, and PostgreSQL checks a unique index as each row is
// written rather than at commit, so an insert that ran first would still
// find the old row counted active and be refused by the very index this
// method depends on.
func (o *OrgStore) RotateToken(ctx context.Context, id int64) (model.Token, string, error) {
	return o.rotateToken(ctx, id, nil)
}

// rotateToken is RotateToken with a step that runs in its transaction once the new row exists.
func (o *OrgStore) rotateToken(ctx context.Context, id int64, after func(pgx.Tx, model.Token) error) (model.Token,
	string, error) {
	secret, err := randomHex(16)
	if err != nil {
		return model.Token{}, "", err
	}
	created := o.st.now()
	var t model.Token
	err = o.within(ctx, func(tx pgx.Tx) error {
		var name string
		var scopes []string
		var expires *time.Time
		var revoked *time.Time
		var projectID string
		var grant bool
		const find = `SELECT name, scopes, expires_at, revoked_at, COALESCE(project_id, ''), client_id IS NOT NULL
			FROM tokens WHERE org_id = $1 AND id = $2`
		if err := tx.QueryRow(ctx, find, o.orgID, id).Scan(&name, &scopes, &expires, &revoked, &projectID,
			&grant); err != nil {
			return err
		}
		if grant {
			return ErrGrantNotRotatable
		}
		if revoked != nil {
			return fmt.Errorf("token %d is already revoked", id)
		}
		// The old row is marked first. PostgreSQL checks a unique index as
		// each row is written, not at commit, so inserting the replacement
		// before this update would still see the old row counted as active
		// under the partial index and refuse the very insert this index
		// exists to allow.
		const revoke = `UPDATE tokens SET revoked_at = $1 WHERE org_id = $2 AND id = $3`
		if _, err := tx.Exec(ctx, revoke, created, o.orgID, id); err != nil {
			return err
		}
		const insert = `INSERT INTO tokens (org_id, name, hash, scopes, created_at, expires_at, project_id)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, '')) RETURNING id`
		var newID int64
		if err := tx.QueryRow(ctx, insert, o.orgID, name, hashSecret(secret), scopes, created, expires,
			projectID).Scan(&newID); err != nil {
			return err
		}
		t = model.Token{ID: newID, OrgID: o.orgID, Name: name, Scopes: scopesFrom(scopes), CreatedAt: created,
			ExpiresAt: timeOf(expires), ProjectID: projectID}
		if after != nil {
			return after(tx, t)
		}
		return nil
	})
	if notFound(err) {
		return model.Token{}, "", fmt.Errorf("store: rotate token %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Token{}, "", fmt.Errorf("store: rotate token %d: %w", id, err)
	}
	return t, secret, nil
}

// TokensAcrossOrganizations returns every API token of every organization,
// sorted by name. It is the management CLI's `token list`: the operator reads
// the database, not one tenant's tokens.
func (a *AcrossStore) TokensAcrossOrganizations(ctx context.Context) ([]model.Token, error) {
	tokens := make([]model.Token, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+tokenColumns+` FROM tokens ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanToken(rows)
			if err != nil {
				return err
			}
			tokens = append(tokens, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list tokens: %w", err)
	}
	return tokens, nil
}

// TokenAcrossOrganizations finds a token by id in whichever organization holds
// it, so the operator's `token revoke` can then act through that
// organization's own handle. A token's id is the table's own primary key, so
// unlike a host or a check there is never more than one to find.
func (a *AcrossStore) TokenAcrossOrganizations(ctx context.Context, id int64) (model.Token, error) {
	var t model.Token
	err := a.within(ctx, func(tx pgx.Tx) error {
		q := `SELECT ` + tokenColumns + ` FROM tokens WHERE id = $1`
		var err error
		t, err = scanToken(tx.QueryRow(ctx, q, id))
		return err
	})
	if notFound(err) {
		return model.Token{}, fmt.Errorf("store: token %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Token{}, fmt.Errorf("store: token %d: %w", id, err)
	}
	return t, nil
}

// scanToken reads one row of tokenColumns.
func scanToken(sc scanner) (model.Token, error) {
	var t model.Token
	var scopes []string
	// A token that has never been presented has no last_used; one created
	// without --expires has no expires_at; one still live has no revoked_at.
	var used, expires, revoked, refreshExpires *time.Time
	if err := sc.Scan(&t.ID, &t.OrgID, &t.Name, &scopes, &t.CreatedAt, &used, &expires, &revoked, &t.ProjectID,
		&t.ClientID, &t.UserID, &refreshExpires, &t.ClientName, &t.ConsentedBy); err != nil {
		return model.Token{}, err
	}
	t.RefreshExpiresAt = timeOf(refreshExpires)
	t.Scopes = scopesFrom(scopes)
	t.LastUsed = timeOf(used)
	t.ExpiresAt = timeOf(expires)
	t.RevokedAt = timeOf(revoked)
	return t, nil
}

// scopeStrings is how the scopes reach the text[] column. A join table for two
// possible values would be three joins to answer "may this token act", and an
// array is a column PostgreSQL can still index and query if that ever changes.
func scopeStrings(scopes []model.Scope) []string {
	out := make([]string, len(scopes))
	for i, sc := range scopes {
		out[i] = string(sc)
	}
	return out
}

// scopesFrom is the inverse, and never returns nil: Token.Scopes is encoded as
// [] when it is empty, never as null.
func scopesFrom(scopes []string) []model.Scope {
	out := make([]model.Scope, 0, len(scopes))
	for _, sc := range scopes {
		if sc = strings.TrimSpace(sc); sc != "" {
			out = append(out, model.Scope(sc))
		}
	}
	return out
}

// recordEvent names a failed event write, so a token command's error says the event is what failed.
func recordEvent(err error) error {
	if err != nil {
		return fmt.Errorf("record the event: %w", err)
	}
	return nil
}
