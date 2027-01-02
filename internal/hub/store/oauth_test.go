package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

type oauthFixture struct {
	s      *store.Store
	org    *store.OrgStore
	user   model.User
	client model.OAuthClient
	now    *time.Time
}

func newOAuthFixture(t *testing.T) oauthFixture {
	t.Helper()
	s, org := newStore(t)
	now := base
	s.Clock = func() time.Time { return now }
	ctx := context.Background()
	user, _, err := s.CreateUser(ctx, store.NewUser{Email: "ada@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := s.AddMembership(ctx, org.OrgID(), user.ID, model.RoleOperator); err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	client, err := s.CreateOAuthClient(ctx, "Assistant", []string{"https://app.example/cb"})
	if err != nil {
		t.Fatalf("CreateOAuthClient: %v", err)
	}
	return oauthFixture{s: s, org: org, user: user, client: client, now: &now}
}

func (f oauthFixture) code(t *testing.T, client model.OAuthClient, user model.User) string {
	t.Helper()
	code, err := f.org.CreateOAuthCode(context.Background(), model.OAuthCode{
		ClientID: client.ID, UserID: user.ID, Scopes: []model.Scope{model.ScopeRead, model.ScopeAct},
		RedirectURI: "https://app.example/cb", CodeChallenge: "challenge", Resource: "https://hub.example/mcp",
	})
	if err != nil {
		t.Fatalf("CreateOAuthCode: %v", err)
	}
	return code
}

func grantName(c model.OAuthClient, email string) string {
	return "oauth:" + c.Name + ":" + email + ":" + c.ID[:8]
}

func (f oauthFixture) exchange(code string) (store.IssuedGrant, error) {
	return f.s.Across().ExchangeOAuthCodeAcrossOrganizations(context.Background(), code,
		func(model.OAuthCode) error { return nil }, grantName)
}

func (f oauthFixture) exchangeOK(t *testing.T, code string) store.IssuedGrant {
	t.Helper()
	g, err := f.exchange(code)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	return g
}

func (f oauthFixture) live(t *testing.T) int {
	t.Helper()
	return count(t, f.s, `SELECT COUNT(*) FROM tokens WHERE client_id IS NOT NULL AND revoked_at IS NULL`)
}

func TestOAuthMigration(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(t *testing.T, f oauthFixture)
	}{
		{"deleting a membership deletes the member's grants and codes", func(t *testing.T, f oauthFixture) {
			f.exchangeOK(t, f.code(t, f.client, f.user))
			f.code(t, f.client, f.user)
			if err := f.s.Exec(ctx, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2`,
				f.org.OrgID(), f.user.ID); err != nil {
				t.Fatal(err)
			}
			if n := count(t, f.s, `SELECT COUNT(*) FROM tokens WHERE client_id IS NOT NULL`); n != 0 {
				t.Errorf("%d grants kept after the membership went", n)
			}
			if n := count(t, f.s, `SELECT COUNT(*) FROM oauth_codes`); n != 0 {
				t.Errorf("%d codes kept after the membership went", n)
			}
		}},
		{"a client a token names cannot be deleted", func(t *testing.T, f oauthFixture) {
			f.exchangeOK(t, f.code(t, f.client, f.user))
			if err := f.s.Exec(ctx, `DELETE FROM oauth_clients WHERE id = $1`, f.client.ID); err == nil {
				t.Error("a client with a token was deleted")
			}
		}},
		{"a token names a client and a member together or neither", func(t *testing.T, f oauthFixture) {
			const insert = `INSERT INTO tokens (org_id, name, hash, scopes, created_at, %s) VALUES ($1, 'x', 'h', '{read}', $2, $3)`
			for _, column := range []string{"client_id", "user_id"} {
				value := f.client.ID
				if column == "user_id" {
					value = f.user.ID
				}
				if err := f.s.Exec(ctx, strings.Replace(insert, "%s", column, 1), f.org.OrgID(), base, value); err == nil {
					t.Errorf("a token with only %s was stored", column)
				}
			}
		}},
		{"a grant of a user who is not a member is refused", func(t *testing.T, f oauthFixture) {
			const insert = `INSERT INTO tokens (org_id, name, hash, scopes, created_at, client_id, user_id)
				VALUES ($1, 'x', 'h', '{read}', $2, $3, 'nobody')`
			if err := f.s.Exec(ctx, insert, f.org.OrgID(), base, f.client.ID); err == nil {
				t.Error("a grant of a stranger was stored")
			}
		}},
		{"the file runs twice", func(t *testing.T, f oauthFixture) {
			body, err := store.MigrationBody("034_mcp_oauth.sql")
			if err != nil {
				t.Fatal(err)
			}
			if err := f.s.Exec(ctx, body); err != nil {
				t.Errorf("second run: %v", err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, newOAuthFixture(t)) })
	}
}

func TestOAuthClients(t *testing.T) {
	f := newOAuthFixture(t)
	ctx := context.Background()
	got, err := f.s.OAuthClient(ctx, f.client.ID)
	if err != nil || got.Name != "Assistant" || len(got.RedirectURIs) != 1 || !got.CreatedAt.Equal(base) {
		t.Fatalf("OAuthClient = %+v, %v", got, err)
	}
	if _, err := f.s.OAuthClient(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown client: %v, want ErrNotFound", err)
	}
	if n, err := f.s.OAuthClientCount(ctx); err != nil || n != 1 {
		t.Errorf("OAuthClientCount = %d, %v, want 1", n, err)
	}
}

func TestExchangeOAuthCode(t *testing.T) {
	ctx := context.Background()
	t.Run("a good exchange leaves one live token and no code", func(t *testing.T) {
		f := newOAuthFixture(t)
		code := f.code(t, f.client, f.user)
		if n := count(t, f.s, `SELECT COUNT(*) FROM oauth_codes WHERE hash = $1`, code); n != 0 {
			t.Fatal("the code was stored in clear")
		}
		g := f.exchangeOK(t, code)
		if f.live(t) != 1 || count(t, f.s, `SELECT COUNT(*) FROM oauth_codes`) != 0 {
			t.Errorf("live grants = %d, codes = %d", f.live(t), count(t, f.s, `SELECT COUNT(*) FROM oauth_codes`))
		}
		tok := g.Token
		if tok.Name != grantName(f.client, "ada@example.com") || tok.ClientName != "Assistant" ||
			tok.ConsentedBy != "ada@example.com" || tok.UserID != f.user.ID || !tok.Has(model.ScopeAct) {
			t.Errorf("token = %+v", tok)
		}
		if !tok.ExpiresAt.Equal(base.Add(model.OAuthAccessLife)) || !tok.RefreshExpiresAt.Equal(base.Add(model.OAuthRefreshLife)) {
			t.Errorf("expiries = %v, %v", tok.ExpiresAt, tok.RefreshExpiresAt)
		}
		resolved, err := f.s.TokenBySecret(ctx, g.AccessSecret)
		if err != nil || resolved.ID != tok.ID || resolved.ClientName != "Assistant" {
			t.Errorf("TokenBySecret = %+v, %v", resolved, err)
		}
		family, _, _ := strings.Cut(g.RefreshSecret, ".")
		for _, secret := range []string{g.AccessSecret, g.RefreshSecret, family} {
			if n := count(t, f.s, `SELECT COUNT(*) FROM tokens WHERE hash = $1 OR refresh_hash = $1 OR refresh_family_hash = $1`,
				secret); n != 0 {
				t.Errorf("a secret is in the table in clear")
			}
		}
	})
	t.Run("a failed check leaves the code and no token, and the code still works afterwards", func(t *testing.T) {
		f := newOAuthFixture(t)
		code := f.code(t, f.client, f.user)
		refused := errors.New("refused")
		_, err := f.s.Across().ExchangeOAuthCodeAcrossOrganizations(ctx, code,
			func(model.OAuthCode) error { return refused }, grantName)
		if !errors.Is(err, refused) {
			t.Fatalf("err = %v, want the check's", err)
		}
		if f.live(t) != 0 || count(t, f.s, `SELECT COUNT(*) FROM oauth_codes`) != 1 {
			t.Error("a failed check changed something")
		}
		f.exchangeOK(t, code)
	})
	t.Run("an unknown, expired or spent code is not found", func(t *testing.T) {
		f := newOAuthFixture(t)
		spent := f.code(t, f.client, f.user)
		f.exchangeOK(t, spent)
		expired := f.code(t, f.client, f.user)
		*f.now = base.Add(model.OAuthCodeLife)
		for name, code := range map[string]string{"unknown": "nope", "expired": expired, "spent": spent} {
			if _, err := f.exchange(code); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: %v, want ErrNotFound", name, err)
			}
		}
	})
	t.Run("two goroutines exchanging one code produce one token", func(t *testing.T) {
		f := newOAuthFixture(t)
		code := f.code(t, f.client, f.user)
		var wg sync.WaitGroup
		results := make([]error, 2)
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, results[i] = f.exchange(code)
			}()
		}
		wg.Wait()
		wins := 0
		for _, err := range results {
			if err == nil {
				wins++
			} else if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("loser: %v, want ErrNotFound", err)
			}
		}
		if wins != 1 || f.live(t) != 1 {
			t.Errorf("wins = %d, live grants = %d, want 1 and 1", wins, f.live(t))
		}
	})
	t.Run("a second exchange for the same member and client revokes the first", func(t *testing.T) {
		f := newOAuthFixture(t)
		first := f.exchangeOK(t, f.code(t, f.client, f.user))
		*f.now = base.Add(2 * time.Hour)
		second := f.exchangeOK(t, f.code(t, f.client, f.user))
		if f.live(t) != 1 {
			t.Fatalf("%d live grants, want 1", f.live(t))
		}
		if _, err := f.s.TokenBySecret(ctx, first.AccessSecret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the first grant still resolves: %v", err)
		}
		if _, err := f.s.TokenBySecret(ctx, second.AccessSecret); err != nil {
			t.Errorf("the second grant does not resolve: %v", err)
		}
	})
	t.Run("two clients under one name both hold live grants", func(t *testing.T) {
		f := newOAuthFixture(t)
		other, err := f.s.CreateOAuthClient(ctx, "Assistant", []string{"https://app.example/cb"})
		if err != nil {
			t.Fatal(err)
		}
		f.exchangeOK(t, f.code(t, f.client, f.user))
		f.exchangeOK(t, f.code(t, other, f.user))
		if f.live(t) != 2 {
			t.Errorf("%d live grants, want 2", f.live(t))
		}
	})
}

func TestRefreshOAuthToken(t *testing.T) {
	ctx := context.Background()
	across := func(f oauthFixture) *store.AcrossStore { return f.s.Across() }
	grant := func(t *testing.T, f oauthFixture) store.IssuedGrant {
		t.Helper()
		return f.exchangeOK(t, f.code(t, f.client, f.user))
	}
	revoked := func(t *testing.T, f oauthFixture, g store.IssuedGrant) bool {
		t.Helper()
		return count(t, f.s, `SELECT COUNT(*) FROM tokens WHERE id = $1 AND revoked_at IS NOT NULL`, g.Token.ID) == 1
	}

	t.Run("a refresh replaces both secrets, keeps the family and moves both expiries", func(t *testing.T) {
		f := newOAuthFixture(t)
		g := grant(t, f)
		familyHash := store.HashSecret(strings.SplitN(g.RefreshSecret, ".", 2)[0])
		*f.now = base.Add(2 * time.Hour)
		n, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID)
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if _, err := f.s.TokenBySecret(ctx, g.AccessSecret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the old access secret still resolves: %v", err)
		}
		if _, err := f.s.TokenBySecret(ctx, n.AccessSecret); err != nil {
			t.Errorf("the new access secret does not resolve: %v", err)
		}
		if n.Token.ID != g.Token.ID || !n.Token.ExpiresAt.Equal(f.now.Add(model.OAuthAccessLife)) ||
			!n.Token.RefreshExpiresAt.Equal(f.now.Add(model.OAuthRefreshLife)) {
			t.Errorf("token = %+v", n.Token)
		}
		if got := count(t, f.s, `SELECT COUNT(*) FROM tokens WHERE id = $1 AND refresh_family_hash = $2 AND refresh_hash = $3`,
			g.Token.ID, familyHash, store.HashSecret(n.RefreshSecret)); got != 1 {
			t.Error("the family changed or the new refresh hash is not stored")
		}
		if strings.SplitN(n.RefreshSecret, ".", 2)[0] != strings.SplitN(g.RefreshSecret, ".", 2)[0] {
			t.Error("the refresh secret does not begin with the grant's family")
		}
	})
	t.Run("the old refresh secret revokes the grant", func(t *testing.T) {
		f := newOAuthFixture(t)
		g := grant(t, f)
		n, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("replaced secret refreshed: %v", err)
		}
		got, err := across(f).RevokeByRefreshFamilyAcrossOrganizations(ctx, g.RefreshSecret)
		if err != nil || got.ID != g.Token.ID || got.Name != g.Token.Name || got.OrgID != f.org.OrgID() {
			t.Fatalf("revoke = %+v, %v", got, err)
		}
		if _, err := f.s.TokenBySecret(ctx, n.AccessSecret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the new access secret still resolves: %v", err)
		}
	})
	for _, generation := range []int{0, 1, 2} {
		t.Run("after three refreshes secret "+string(rune('1'+generation))+" revokes the grant", func(t *testing.T) {
			f := newOAuthFixture(t)
			g := grant(t, f)
			secrets := []string{g.RefreshSecret}
			for range 3 {
				n, err := across(f).RefreshTokenAcrossOrganizations(ctx, secrets[len(secrets)-1], f.client.ID)
				if err != nil {
					t.Fatal(err)
				}
				secrets = append(secrets, n.RefreshSecret)
			}
			if _, err := across(f).RevokeByRefreshFamilyAcrossOrganizations(ctx, secrets[generation]); err != nil {
				t.Fatalf("replaced secret %d did not revoke: %v", generation, err)
			}
			if !revoked(t, f, g) {
				t.Error("the row is not revoked")
			}
		})
	}
	t.Run("a current secret revokes nothing through the family", func(t *testing.T) {
		f := newOAuthFixture(t)
		g := grant(t, f)
		if _, err := across(f).RevokeByRefreshFamilyAcrossOrganizations(ctx, g.RefreshSecret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if revoked(t, f, g) {
			t.Error("the current secret revoked its grant")
		}
	})
	t.Run("strings that are no grant's leave every row alone", func(t *testing.T) {
		f := newOAuthFixture(t)
		g := grant(t, f)
		other, err := f.s.CreateOAuthClient(ctx, "Other", []string{"https://other.example/cb"})
		if err != nil {
			t.Fatal(err)
		}
		og := f.exchangeOK(t, f.code(t, other, f.user))
		family, _, _ := strings.Cut(og.RefreshSecret, ".")
		for _, tt := range []struct{ name, secret string }{
			{"unknown", "nothing.at-all"}, {"no dot", "justastring"}, {"empty halves", "."}, {"empty second half", family + "."},
			{"empty", ""},
		} {
			if _, err := across(f).RevokeByRefreshFamilyAcrossOrganizations(ctx, tt.secret); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: %v, want ErrNotFound", tt.name, err)
			}
			if _, err := across(f).RefreshTokenAcrossOrganizations(ctx, tt.secret, f.client.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s refresh: %v, want ErrNotFound", tt.name, err)
			}
		}
		if _, err := across(f).RevokeByRefreshFamilyAcrossOrganizations(ctx, family+".made-up"); err != nil {
			t.Errorf("another grant's family with a made-up part: %v", err)
		}
		if revoked(t, f, g) {
			t.Error("the first grant was touched")
		}
	})
	t.Run("a refresh is refused when expired, revoked or for another client", func(t *testing.T) {
		f := newOAuthFixture(t)
		other, err := f.s.CreateOAuthClient(ctx, "Other", []string{"https://other.example/cb"})
		if err != nil {
			t.Fatal(err)
		}
		g := grant(t, f)
		if _, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, other.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("another client: %v", err)
		}
		if _, err := across(f).RevokeByRefreshFamilyAcrossOrganizations(ctx, g.RefreshSecret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("a current secret presented by another client revoked the grant: %v", err)
		}
		*f.now = base.Add(model.OAuthRefreshLife)
		if _, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("expired: %v", err)
		}
		*f.now = base
		if err := f.org.RevokeToken(ctx, g.Token.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("revoked: %v", err)
		}
	})
	t.Run("an expired access secret still refreshes", func(t *testing.T) {
		f := newOAuthFixture(t)
		g := grant(t, f)
		*f.now = base.Add(model.OAuthAccessLife + time.Minute)
		if _, err := f.s.TokenBySecret(ctx, g.AccessSecret); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expired access secret resolves: %v", err)
		}
		if _, err := across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID); err != nil {
			t.Errorf("refresh: %v", err)
		}
	})
	t.Run("two goroutines refreshing with one secret, exactly one wins", func(t *testing.T) {
		f := newOAuthFixture(t)
		g := grant(t, f)
		var wg sync.WaitGroup
		results := make([]error, 2)
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, results[i] = across(f).RefreshTokenAcrossOrganizations(ctx, g.RefreshSecret, f.client.ID)
			}()
		}
		wg.Wait()
		if (results[0] == nil) == (results[1] == nil) {
			t.Errorf("results = %v, want exactly one success", results)
		}
	})
}

func TestOAuthRetention(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	f.code(t, f.client, f.user)
	*f.now = base.Add(model.OAuthCodeLife + time.Second)
	fresh := f.code(t, f.client, f.user)
	if n, err := f.s.Across().DeleteExpiredOAuthCodesAcrossOrganizations(ctx, *f.now); err != nil || n != 1 {
		t.Fatalf("deleted %d codes, %v, want the 61-second-old one", n, err)
	}
	f.exchangeOK(t, fresh)

	day := 24 * time.Hour
	clientAt := func(age time.Duration) model.OAuthClient {
		*f.now = base.Add(-age)
		c, err := f.s.CreateOAuthClient(ctx, "Aged", []string{"https://a.example/cb"})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	old, withRevoked, young := clientAt(31*day), clientAt(31*day), clientAt(29*day)
	code, err := f.org.CreateOAuthCode(ctx, model.OAuthCode{ClientID: withRevoked.ID, UserID: f.user.ID,
		Scopes: []model.Scope{model.ScopeRead}, RedirectURI: "x", CodeChallenge: "c", Resource: "r"})
	if err != nil {
		t.Fatal(err)
	}
	*f.now = base.Add(-31*day + time.Second)
	g := f.exchangeOK(t, code)
	if err := f.org.RevokeToken(ctx, g.Token.ID); err != nil {
		t.Fatal(err)
	}
	*f.now = base
	if n, err := f.s.Across().DeleteUnusedOAuthClientsAcrossOrganizations(ctx, base.Add(-30*day)); err != nil || n != 1 {
		t.Fatalf("deleted %d clients, %v, want 1", n, err)
	}
	for name, c := range map[string]model.OAuthClient{"31 days, no token": old} {
		if _, err := f.s.OAuthClient(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s kept", name)
		}
	}
	for name, c := range map[string]model.OAuthClient{"revoked token": withRevoked, "29 days": young, "granted": f.client} {
		if _, err := f.s.OAuthClient(ctx, c.ID); err != nil {
			t.Errorf("%s deleted: %v", name, err)
		}
	}
}
