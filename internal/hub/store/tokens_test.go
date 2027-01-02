package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestCreateTokenValidation(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	tok, secret, err := org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if len(secret) != 32 {
		t.Errorf("secret is %d characters, want 32", len(secret))
	}
	if tok.ID == 0 {
		t.Error("CreateToken returned no id")
	}
	if tok.OrgID != org.OrgID() {
		t.Errorf("token org = %q, want %q", tok.OrgID, org.OrgID())
	}
	if !tok.CreatedAt.Equal(base) {
		t.Errorf("created_at = %v, want the clock's %v", tok.CreatedAt, base)
	}
	if !tok.LastUsed.IsZero() {
		t.Errorf("last_used = %v, want the zero time", tok.LastUsed)
	}
	if !tok.ExpiresAt.IsZero() {
		t.Errorf("expires_at = %v, want the zero time (never)", tok.ExpiresAt)
	}
	if !tok.RevokedAt.IsZero() {
		t.Errorf("revoked_at = %v, want the zero time (not revoked)", tok.RevokedAt)
	}
	if !tok.Has(model.ScopeRead) || !tok.Has(model.ScopeAct) {
		t.Errorf("scopes = %v, want read and act", tok.Scopes)
	}
	if got := count(t, s, `SELECT COUNT(*) FROM tokens WHERE hash = $1`, secret); got != 0 {
		t.Error("the secret was stored in clear")
	}

	tests := []struct {
		name      string
		tokenName string
		scopes    []model.Scope
	}{
		{"no name", "", []model.Scope{model.ScopeRead}},
		{"a name already taken", "claude", []model.Scope{model.ScopeRead}},
		{"no scopes", "codex", nil},
		{"an empty scope list", "codex", []model.Scope{}},
		{"a scope that does not exist", "codex", []model.Scope{model.ScopeRead, "admin"}},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			if _, _, err := org.CreateToken(ctx, tt.tokenName, tt.scopes, time.Time{}, ""); err == nil {
				t.Errorf("CreateToken(%q, %v) succeeded, want an error", tt.tokenName, tt.scopes)
			}
		})
	}
	if got := count(t, s, `SELECT COUNT(*) FROM tokens`); got != 1 {
		t.Errorf("%d tokens stored, want only the valid one", got)
	}
}

func TestCreateTokenExpiry(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()

	expires := base.Add(30 * 24 * time.Hour)
	tok, _, err := org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead}, expires, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if !tok.ExpiresAt.Equal(expires) {
		t.Errorf("expires_at = %v, want %v", tok.ExpiresAt, expires)
	}

	listed, err := org.ListTokens(ctx)
	if err != nil {
		t.Fatalf("ListTokens: %v", err)
	}
	if len(listed) != 1 || !listed[0].ExpiresAt.Equal(expires) {
		t.Errorf("ListTokens = %+v, want expires_at %v", listed, expires)
	}
}

func TestTokenBySecret(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	tok, secret, err := org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	// A host token must never resolve through the API lookup.
	_, hostSecret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	firstUse := base.Add(time.Hour)
	s.Clock = func() time.Time { return firstUse }

	t.Run("the first lookup sets last_used, since it was NULL", func(t *testing.T) {
		got, err := s.TokenBySecret(ctx, secret)
		if err != nil {
			t.Fatalf("TokenBySecret: %v", err)
		}
		if got.ID != tok.ID || got.Name != tok.Name {
			t.Errorf("TokenBySecret = %+v, want %+v", got, tok)
		}
		if !got.LastUsed.Equal(firstUse) {
			t.Errorf("last_used = %v, want %v", got.LastUsed, firstUse)
		}
		// And it stuck: the list shows the same moment.
		listed, err := org.ListTokens(ctx)
		if err != nil {
			t.Fatalf("ListTokens: %v", err)
		}
		if len(listed) != 1 || !listed[0].LastUsed.Equal(firstUse) {
			t.Errorf("ListTokens = %+v, want last_used %v", listed, firstUse)
		}
	})

	t.Run("a lookup one minute later leaves last_used unchanged", func(t *testing.T) {
		s.Clock = func() time.Time { return firstUse.Add(time.Minute) }
		got, err := s.TokenBySecret(ctx, secret)
		if err != nil {
			t.Fatalf("TokenBySecret: %v", err)
		}
		if !got.LastUsed.Equal(firstUse) {
			t.Errorf("last_used = %v, want the untouched %v", got.LastUsed, firstUse)
		}
	})

	t.Run("a lookup six minutes later moves last_used", func(t *testing.T) {
		sixOn := firstUse.Add(6 * time.Minute)
		s.Clock = func() time.Time { return sixOn }
		got, err := s.TokenBySecret(ctx, secret)
		if err != nil {
			t.Fatalf("TokenBySecret: %v", err)
		}
		if !got.LastUsed.Equal(sixOn) {
			t.Errorf("last_used = %v, want %v", got.LastUsed, sixOn)
		}
		listed, err := org.ListTokens(ctx)
		if err != nil {
			t.Fatalf("ListTokens: %v", err)
		}
		if len(listed) != 1 || !listed[0].LastUsed.Equal(sixOn) {
			t.Errorf("ListTokens = %+v, want last_used %v", listed, sixOn)
		}
	})

	tests := []struct {
		name   string
		secret string
	}{
		{"a wrong secret", "0123456789abcdef0123456789abcdef"},
		{"an empty secret", ""},
		{"a host token", hostSecret},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is not found", func(t *testing.T) {
			if _, err := s.TokenBySecret(ctx, tt.secret); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("err = %v, want store.ErrNotFound", err)
			}
		})
	}
}

func TestTokenBySecretReturnsItsOrganization(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	tok, secret, err := org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	got, err := s.TokenBySecret(ctx, secret)
	if err != nil {
		t.Fatalf("TokenBySecret: %v", err)
	}
	if got.OrgID != org.OrgID() || got.OrgID != tok.OrgID {
		t.Errorf("TokenBySecret org = %q, want %q", got.OrgID, org.OrgID())
	}
}

// TestTokenBySecretRefusesExpiredAndRevoked is the store spec's expiry and
// revocation case: a token that has expired or been revoked answers the same
// ErrNotFound as one that
// never existed -- there is no third way to fail this lookup.
func TestTokenBySecretRefusesExpiredAndRevoked(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	t.Run("an expired token", func(t *testing.T) {
		_, secret, err := org.CreateToken(ctx, "expiring", []model.Scope{model.ScopeRead}, base.Add(time.Hour), "")
		if err != nil {
			t.Fatalf("CreateToken: %v", err)
		}
		s.Clock = func() time.Time { return base.Add(30 * time.Minute) }
		if _, err := s.TokenBySecret(ctx, secret); err != nil {
			t.Fatalf("TokenBySecret before expiry: %v", err)
		}
		s.Clock = func() time.Time { return base.Add(2 * time.Hour) }
		if _, err := s.TokenBySecret(ctx, secret); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("TokenBySecret after expiry: err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("a revoked token", func(t *testing.T) {
		s.Clock = func() time.Time { return base }
		tok, secret, err := org.CreateToken(ctx, "revocable", []model.Scope{model.ScopeRead}, time.Time{}, "")
		if err != nil {
			t.Fatalf("CreateToken: %v", err)
		}
		if _, err := s.TokenBySecret(ctx, secret); err != nil {
			t.Fatalf("TokenBySecret before revoke: %v", err)
		}
		if err := org.RevokeToken(ctx, tok.ID); err != nil {
			t.Fatalf("RevokeToken: %v", err)
		}
		if _, err := s.TokenBySecret(ctx, secret); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("TokenBySecret after revoke: err = %v, want store.ErrNotFound", err)
		}
	})
}

func TestListAndRevokeTokens(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()

	codex, _, err := org.CreateToken(ctx, "codex", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if _, _, err := org.CreateToken(ctx, "antigravity", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, ""); err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	t.Run("the list is sorted by name and carries the scopes", func(t *testing.T) {
		got, err := org.ListTokens(ctx)
		if err != nil {
			t.Fatalf("ListTokens: %v", err)
		}
		if len(got) != 2 || got[0].Name != "antigravity" || got[1].Name != "codex" {
			t.Fatalf("ListTokens = %+v, want antigravity then codex", got)
		}
		if len(got[0].Scopes) != 2 || !got[0].Has(model.ScopeAct) {
			t.Errorf("scopes = %v, want read and act", got[0].Scopes)
		}
		if len(got[1].Scopes) != 1 || got[1].Has(model.ScopeAct) {
			t.Errorf("scopes = %v, want read alone", got[1].Scopes)
		}
	})

	t.Run("revoking marks it rather than removing it", func(t *testing.T) {
		if err := org.RevokeToken(ctx, codex.ID); err != nil {
			t.Fatalf("RevokeToken: %v", err)
		}
		got, err := org.ListTokens(ctx)
		if err != nil {
			t.Fatalf("ListTokens: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("ListTokens = %+v, want both rows -- revoking is not deleting", got)
		}
		for _, tok := range got {
			if tok.Name == "codex" && tok.RevokedAt.IsZero() {
				t.Errorf("codex revoked_at is zero, want it set")
			}
			if tok.Name == "antigravity" && !tok.RevokedAt.IsZero() {
				t.Errorf("antigravity revoked_at = %v, want the zero time", tok.RevokedAt)
			}
		}
	})

	t.Run("revoking twice is not found", func(t *testing.T) {
		if err := org.RevokeToken(ctx, codex.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("the freed name can be reused", func(t *testing.T) {
		// The partial unique index only holds among rows with no revoked_at,
		// so a name a revoke just freed is available again -- the same rule
		// that lets RotateToken insert the replacement before the old row is
		// marked.
		if _, _, err := org.CreateToken(ctx, "codex", []model.Scope{model.ScopeRead}, time.Time{}, ""); err != nil {
			t.Errorf("CreateToken(%q) after revoke: %v", "codex", err)
		}
	})

	t.Run("an empty table is an empty slice", func(t *testing.T) {
		_, empty := newStore(t)
		got, err := empty.ListTokens(ctx)
		if err != nil {
			t.Fatalf("ListTokens: %v", err)
		}
		if got == nil {
			t.Fatal("ListTokens returned nil, want an empty slice")
		}
		if len(got) != 0 {
			t.Errorf("ListTokens = %+v, want none", got)
		}
	})
}

func TestRotateToken(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	expires := base.Add(30 * 24 * time.Hour)
	old, oldSecret, err := org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead, model.ScopeAct}, expires, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	rotated := base.Add(time.Hour)
	s.Clock = func() time.Time { return rotated }
	next, newSecret, err := org.RotateToken(ctx, old.ID)
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if next.ID == old.ID {
		t.Error("RotateToken kept the old id, want a new row")
	}
	if next.Name != old.Name {
		t.Errorf("rotated name = %q, want %q", next.Name, old.Name)
	}
	if !next.Has(model.ScopeRead) || !next.Has(model.ScopeAct) {
		t.Errorf("rotated scopes = %v, want read and act", next.Scopes)
	}
	if !next.ExpiresAt.Equal(expires) {
		t.Errorf("rotated expires_at = %v, want the original %v", next.ExpiresAt, expires)
	}
	if newSecret == oldSecret {
		t.Error("RotateToken returned the same secret")
	}

	t.Run("the new secret resolves", func(t *testing.T) {
		got, err := s.TokenBySecret(ctx, newSecret)
		if err != nil {
			t.Fatalf("TokenBySecret(new): %v", err)
		}
		if got.ID != next.ID {
			t.Errorf("TokenBySecret(new).ID = %d, want %d", got.ID, next.ID)
		}
	})

	t.Run("the old secret no longer does", func(t *testing.T) {
		if _, err := s.TokenBySecret(ctx, oldSecret); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("TokenBySecret(old): err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("the old row is revoked, not gone", func(t *testing.T) {
		listed, err := org.ListTokens(ctx)
		if err != nil {
			t.Fatalf("ListTokens: %v", err)
		}
		if len(listed) != 2 {
			t.Fatalf("ListTokens = %+v, want the old row and the new one", listed)
		}
		for _, tok := range listed {
			if tok.ID == old.ID && !tok.RevokedAt.Equal(rotated) {
				t.Errorf("old token revoked_at = %v, want %v", tok.RevokedAt, rotated)
			}
		}
	})

	t.Run("rotating an already-revoked token fails", func(t *testing.T) {
		if _, _, err := org.RotateToken(ctx, old.ID); err == nil {
			t.Error("RotateToken on a revoked token succeeded, want an error")
		}
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		if _, _, err := org.RotateToken(ctx, 999999); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
}

func TestScopesRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []model.Scope
	}{
		{"one scope", []string{"read"}, []model.Scope{model.ScopeRead}},
		{"two scopes", []string{"read", "act"}, []model.Scope{model.ScopeRead, model.ScopeAct}},
		{"an empty array is an empty slice", []string{}, []model.Scope{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := store.ScopesFrom(tt.in)
			if got == nil {
				t.Fatal("scopesFrom returned nil, want an empty slice")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("store.ScopesFrom(%v) = %v, want %v", tt.in, got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("scope %d = %q, want %q", i, got[i], tt.want[i])
				}
			}
			back := store.ScopeStrings(got)
			if len(back) != len(tt.in) {
				t.Fatalf("scopeStrings round trip = %v, want %v", back, tt.in)
			}
			for i := range tt.in {
				if back[i] != tt.in[i] {
					t.Errorf("column %d = %q, want %q", i, back[i], tt.in[i])
				}
			}
		})
	}
}

func TestTokensCarryTheirGrant(t *testing.T) {
	f := newOAuthFixture(t)
	ctx := context.Background()
	static, _, err := f.org.CreateToken(ctx, "ci", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	g := f.exchangeOK(t, f.code(t, f.client, f.user))

	tests := []struct {
		name   string
		list   func() ([]model.Token, error)
		wantID []int64
	}{
		{"ListTokens", func() ([]model.Token, error) { return f.org.ListTokens(ctx) }, []int64{static.ID, g.Token.ID}},
		{"TokensConsentedBy the member", func() ([]model.Token, error) { return f.org.TokensConsentedBy(ctx, f.user.ID) },
			[]int64{g.Token.ID}},
		{"TokensConsentedBy someone else", func() ([]model.Token, error) { return f.org.TokensConsentedBy(ctx, "nobody") },
			[]int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.list()
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.wantID) {
				t.Fatalf("%d tokens, want %d", len(got), len(tt.wantID))
			}
			for i, tok := range got {
				if tok.ID != tt.wantID[i] {
					t.Errorf("token %d is %d, want %d", i, tok.ID, tt.wantID[i])
				}
				isGrant := tok.ID == g.Token.ID
				if isGrant != (tok.ClientName == "Assistant" && tok.ConsentedBy == "ada@example.com" &&
					!tok.RefreshExpiresAt.IsZero()) {
					t.Errorf("token %q carries %q, %q, %v", tok.Name, tok.ClientName, tok.ConsentedBy, tok.RefreshExpiresAt)
				}
				if !isGrant && (tok.ClientID != "" || tok.UserID != "" || tok.ClientName != "" || tok.ConsentedBy != "" ||
					!tok.RefreshExpiresAt.IsZero()) {
					t.Errorf("a static token carries a grant: %+v", tok)
				}
			}
		})
	}
	t.Run("a grant is not rotated", func(t *testing.T) {
		if _, _, err := f.org.RotateToken(ctx, g.Token.ID); !errors.Is(err, store.ErrGrantNotRotatable) {
			t.Errorf("RotateToken = %v, want ErrGrantNotRotatable", err)
		}
		if f.live(t) != 1 {
			t.Error("the grant was changed")
		}
	})
}
