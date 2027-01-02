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

const oauthClientColumns = `id, name, redirect_uris, created_at, last_used`

// IssuedGrant is a grant's token row together with the two secrets it was just given, which are never shown again.
type IssuedGrant struct {
	Token         model.Token
	AccessSecret  string
	RefreshSecret string
}

// CreateOAuthClient registers a public client. A client belongs to no organization until a grant names one.
func (s *Store) CreateOAuthClient(ctx context.Context, name string, redirectURIs []string) (model.OAuthClient, error) {
	id, err := randomHex(16)
	if err != nil {
		return model.OAuthClient{}, err
	}
	created := s.now()
	const q = `INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ($1, $2, $3, $4)`
	if _, err := s.pool.Exec(ctx, q, id, name, redirectURIs, created); err != nil {
		return model.OAuthClient{}, fmt.Errorf("store: create oauth client: %w", err)
	}
	return model.OAuthClient{ID: id, Name: name, RedirectURIs: redirectURIs, CreatedAt: created}, nil
}

// OAuthClient returns a registered client, or [ErrNotFound].
func (s *Store) OAuthClient(ctx context.Context, id string) (model.OAuthClient, error) {
	c, err := scanOAuthClient(s.pool.QueryRow(ctx, `SELECT `+oauthClientColumns+` FROM oauth_clients WHERE id = $1`, id))
	if notFound(err) {
		return model.OAuthClient{}, fmt.Errorf("store: oauth client: %w", ErrNotFound)
	}
	if err != nil {
		return model.OAuthClient{}, fmt.Errorf("store: oauth client: %w", err)
	}
	return c, nil
}

// OAuthClientCount is how many clients are registered, which is what the cap on registration is read against.
func (s *Store) OAuthClientCount(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM oauth_clients`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count oauth clients: %w", err)
	}
	return n, nil
}

func scanOAuthClient(sc scanner) (model.OAuthClient, error) {
	var c model.OAuthClient
	var used *time.Time
	if err := sc.Scan(&c.ID, &c.Name, &c.RedirectURIs, &c.CreatedAt, &used); err != nil {
		return model.OAuthClient{}, err
	}
	c.LastUsed = timeOf(used)
	return c, nil
}

// CreateOAuthCode writes the row of an authorization code for the organization and returns the code, which only its
// SHA-256 outlives. The code lives [model.OAuthCodeLife] by the store's clock.
func (o *OrgStore) CreateOAuthCode(ctx context.Context, c model.OAuthCode) (string, error) {
	code, err := randomHex(32)
	if err != nil {
		return "", err
	}
	created := o.st.now()
	const q = `INSERT INTO oauth_codes (hash, client_id, org_id, user_id, scopes, redirect_uri, code_challenge,
			resource, expires_at, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`
	err = o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, hashSecret(code), c.ClientID, o.orgID, c.UserID, scopeStrings(c.Scopes), c.RedirectURI,
			c.CodeChallenge, c.Resource, created.Add(model.OAuthCodeLife), created)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("store: create oauth code: %w", err)
	}
	return code, nil
}

// ExchangeOAuthCodeAcrossOrganizations spends a code in one transaction: it reads the live row by the code's hash
// and locks it, hands the row to check, revokes the member's earlier grant to the same client, inserts the grant
// and deletes the code. A check that fails rolls everything back and its error is returned, so the code stays until
// its own expiry; a code that is unknown, expired or already spent, or whose member has been deactivated, is
// [ErrNotFound]. name builds the grant's token name from the client's name and the member's email.
//
// It crosses organizations because the code is what names the organization.
func (a *AcrossStore) ExchangeOAuthCodeAcrossOrganizations(ctx context.Context, code string,
	check func(model.OAuthCode) error, name func(client model.OAuthClient, email string) string) (IssuedGrant, error) {
	access, err := randomHex(16)
	if err != nil {
		return IssuedGrant{}, err
	}
	family, err := randomHex(16)
	if err != nil {
		return IssuedGrant{}, err
	}
	second, err := randomHex(16)
	if err != nil {
		return IssuedGrant{}, err
	}
	refresh := family + "." + second
	now := a.st.now()
	var issued IssuedGrant
	err = a.within(ctx, func(tx pgx.Tx) error {
		var c model.OAuthCode
		var scopes []string
		const find = `SELECT client_id, org_id, user_id, scopes, redirect_uri, code_challenge, resource, expires_at,
				created_at FROM oauth_codes WHERE hash = $1 AND expires_at > $2 FOR UPDATE`
		err := tx.QueryRow(ctx, find, hashSecret(code), now).Scan(&c.ClientID, &c.OrgID, &c.UserID, &scopes,
			&c.RedirectURI, &c.CodeChallenge, &c.Resource, &c.ExpiresAt, &c.CreatedAt)
		if err != nil {
			return err
		}
		c.Scopes = scopesFrom(scopes)
		if err := check(c); err != nil {
			return err
		}
		client, err := scanOAuthClient(tx.QueryRow(ctx,
			`UPDATE oauth_clients SET last_used = $2 WHERE id = $1 RETURNING `+oauthClientColumns, c.ClientID, now))
		if err != nil {
			return err
		}
		var email string
		if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 AND active`, c.UserID).Scan(&email); err != nil {
			return err
		}
		const revoke = `UPDATE tokens SET revoked_at = $4
			WHERE org_id = $1 AND client_id = $2 AND user_id = $3 AND revoked_at IS NULL`
		if _, err := tx.Exec(ctx, revoke, c.OrgID, c.ClientID, c.UserID, now); err != nil {
			return err
		}
		const insert = `INSERT INTO tokens (org_id, name, hash, scopes, created_at, expires_at, client_id, user_id,
				refresh_hash, refresh_family_hash, refresh_expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING ` + tokenColumns
		issued.Token, err = scanToken(tx.QueryRow(ctx, insert, c.OrgID, name(client, email), hashSecret(access),
			scopeStrings(c.Scopes), now, now.Add(model.OAuthAccessLife), c.ClientID, c.UserID, hashSecret(refresh),
			hashSecret(family), now.Add(model.OAuthRefreshLife)))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM oauth_codes WHERE hash = $1`, hashSecret(code))
		return err
	})
	if notFound(err) {
		return IssuedGrant{}, fmt.Errorf("store: oauth code: %w", ErrNotFound)
	}
	if err != nil {
		return IssuedGrant{}, fmt.Errorf("store: exchange oauth code: %w", err)
	}
	issued.AccessSecret, issued.RefreshSecret = access, refresh
	return issued, nil
}

// refreshFamily is the part of a refresh secret before its dot, and false for a string that is not of that form.
func refreshFamily(secret string) (string, bool) {
	family, rest, ok := strings.Cut(secret, ".")
	if !ok || family == "" || rest == "" {
		return "", false
	}
	return family, true
}

// RefreshTokenAcrossOrganizations replaces a grant's access secret and refresh secret in one statement. It matches
// the presented refresh secret's hash, the client, a row not revoked and a refresh that has not expired; the access
// secret's own expiry is not looked at, since an expired access secret is why a client refreshes, and the member
// who consented must still be active. Anything else is [ErrNotFound]. Two refreshes racing with one secret cannot
// both match.
func (a *AcrossStore) RefreshTokenAcrossOrganizations(ctx context.Context, refresh,
	clientID string) (IssuedGrant, error) {
	family, ok := refreshFamily(refresh)
	if !ok {
		return IssuedGrant{}, fmt.Errorf("store: refresh token: %w", ErrNotFound)
	}
	access, err := randomHex(16)
	if err != nil {
		return IssuedGrant{}, err
	}
	second, err := randomHex(16)
	if err != nil {
		return IssuedGrant{}, err
	}
	next := family + "." + second
	now := a.st.now()
	const q = `UPDATE tokens SET hash = $1, refresh_hash = $2, expires_at = $3, refresh_expires_at = $4
		WHERE refresh_hash = $5 AND client_id = $6 AND revoked_at IS NULL AND refresh_expires_at > $7
			AND EXISTS (SELECT 1 FROM users WHERE users.id = tokens.user_id AND users.active)
		RETURNING ` + tokenColumns
	var t model.Token
	err = a.within(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = scanToken(tx.QueryRow(ctx, q, hashSecret(access), hashSecret(next), now.Add(model.OAuthAccessLife),
			now.Add(model.OAuthRefreshLife), hashSecret(refresh), clientID, now))
		return err
	})
	if notFound(err) {
		return IssuedGrant{}, fmt.Errorf("store: refresh token: %w", ErrNotFound)
	}
	if err != nil {
		return IssuedGrant{}, fmt.Errorf("store: refresh token: %w", err)
	}
	return IssuedGrant{Token: t, AccessSecret: access, RefreshSecret: next}, nil
}

// RevokeByRefreshFamilyAcrossOrganizations revokes the live grant whose family begins the presented refresh secret
// when the secret is not that grant's current one, and returns the row it revoked. A string that names no live grant
// changes nothing and is [ErrNotFound].
func (a *AcrossStore) RevokeByRefreshFamilyAcrossOrganizations(ctx context.Context, refresh string) (model.Token, error) {
	family, ok := refreshFamily(refresh)
	if !ok {
		return model.Token{}, fmt.Errorf("store: refresh family: %w", ErrNotFound)
	}
	const q = `UPDATE tokens SET revoked_at = $1
		WHERE refresh_family_hash = $2 AND refresh_hash <> $3 AND revoked_at IS NULL RETURNING ` + tokenColumns
	var t model.Token
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = scanToken(tx.QueryRow(ctx, q, a.st.now(), hashSecret(family), hashSecret(refresh)))
		return err
	})
	if notFound(err) {
		return model.Token{}, fmt.Errorf("store: refresh family: %w", ErrNotFound)
	}
	if err != nil {
		return model.Token{}, fmt.Errorf("store: refresh family: %w", err)
	}
	return t, nil
}

// TokensConsentedBy returns the organization's tokens the member consented to, sorted by name.
func (o *OrgStore) TokensConsentedBy(ctx context.Context, userID string) ([]model.Token, error) {
	tokens := make([]model.Token, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+tokenColumns+` FROM tokens WHERE org_id = $1 AND user_id = $2 ORDER BY name`, o.orgID, userID)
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
		return nil, errors.Join(fmt.Errorf("store: tokens consented by %q", userID), err)
	}
	return tokens, nil
}

// DeleteExpiredOAuthCodesAcrossOrganizations deletes the codes whose life ended before the given instant.
func (a *AcrossStore) DeleteExpiredOAuthCodesAcrossOrganizations(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := a.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM oauth_codes WHERE expires_at < $1`, stored(before))
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("store: delete expired oauth codes: %w", err)
	}
	return n, nil
}

// DeleteUnusedOAuthClientsAcrossOrganizations deletes the clients registered before the given instant that no token
// names, revoked or not.
func (a *AcrossStore) DeleteUnusedOAuthClientsAcrossOrganizations(ctx context.Context, olderThan time.Time) (int64, error) {
	var n int64
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `DELETE FROM oauth_clients c WHERE c.created_at < $1
			AND NOT EXISTS (SELECT 1 FROM tokens t WHERE t.client_id = c.id)`
		tag, err := tx.Exec(ctx, q, stored(olderThan))
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("store: delete unused oauth clients: %w", err)
	}
	return n, nil
}
