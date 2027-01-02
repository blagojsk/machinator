package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func (f *fixture) consent(t *testing.T, client model.OAuthClient, session *http.Cookie) hub.OAuthTokens {
	t.Helper()
	v := authorizeValues(client, "https://app.example/cb")
	v.Set("decision", "approve")
	rec := f.post(t, oauth.AuthorizePath, v, session)
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || u.Query().Get("code") == "" {
		t.Fatalf("consent = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	tokens, err := f.svc.ExchangeOAuthCode(context.Background(), hub.OAuthTokenRequest{
		Code: u.Query().Get("code"), CodeVerifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk",
		ClientID: client.ID, RedirectURI: "https://app.example/cb", Resource: testIssuer + "/mcp",
	})
	if err != nil {
		t.Fatal(err)
	}
	return tokens
}

func TestTokensPage(t *testing.T) {
	f := newOAuthFixture(t)
	client := f.registerClient(t, "Assistant", "https://app.example/cb")
	ctx := context.Background()
	_, static, err := f.org.CreateToken(ctx, "ci-token", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	owner, operator := f.signIn(t, f.owner), f.signIn(t, f.operator)
	ownerGrant := f.consent(t, client, owner)
	opGrant := f.consent(t, client, operator)

	body := f.get(t, "/settings/tokens", owner).Body.String()
	for _, want := range []string{"ci-token", "Assistant", "owner@example.com", "operator@example.com", "Revoke", "Consented by"} {
		if !strings.Contains(body, want) {
			t.Errorf("the owner's page lacks %q", want)
		}
	}
	for _, secret := range []string{static, ownerGrant.AccessToken, ownerGrant.RefreshToken, opGrant.AccessToken, opGrant.RefreshToken} {
		if strings.Contains(body, secret) {
			t.Error("a secret is on the page")
		}
	}
	opBody := f.get(t, "/settings/tokens", operator).Body.String()
	if !strings.Contains(opBody, "operator@example.com") || strings.Contains(opBody, "ci-token") ||
		strings.Contains(opBody, "owner@example.com") {
		t.Errorf("the operator's page shows more than their own grant:\n%s", opBody)
	}

	tokens, err := f.svc.Tokens(ctx, mustViewer(t, f, operator))
	if err != nil || len(tokens) != 1 {
		t.Fatalf("operator's tokens = %d, %v", len(tokens), err)
	}
	id := strconv.FormatInt(tokens[0].ID, 10)
	t.Run("another member's grant is a 404", func(t *testing.T) {
		all, _ := f.svc.Tokens(ctx, mustViewer(t, f, owner))
		for _, tok := range all {
			if tok.ConsentedBy == "owner@example.com" {
				if rec := f.post(t, "/settings/tokens/"+strconv.FormatInt(tok.ID, 10)+"/revoke", nil, operator); rec.Code != http.StatusNotFound {
					t.Errorf("revoking another's grant = %d, want 404", rec.Code)
				}
			}
		}
	})
	t.Run("revoking stops both secrets and removes the button", func(t *testing.T) {
		rec := f.post(t, "/settings/tokens/"+id+"/revoke", nil, operator)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings/tokens" {
			t.Fatalf("revoke = %d to %q", rec.Code, rec.Header().Get("Location"))
		}
		if _, err := f.svc.AuthenticateToken(ctx, opGrant.AccessToken); !errors.Is(err, hub.ErrUnauthorized) {
			t.Errorf("the access secret still works: %v", err)
		}
		if _, err := f.svc.RefreshOAuthToken(ctx, opGrant.RefreshToken, client.ID); !errors.Is(err, hub.ErrInvalidGrant) {
			t.Errorf("the refresh secret still works: %v", err)
		}
		page := f.get(t, "/settings/tokens", operator).Body.String()
		if strings.Contains(page, "/revoke") {
			t.Error("a revoked row still offers Revoke")
		}
		if rec := f.post(t, "/settings/tokens/"+id+"/revoke", nil, operator); rec.Code != http.StatusNotFound {
			t.Errorf("revoking twice = %d, want 404", rec.Code)
		}
	})
}

func mustViewer(t *testing.T, f *fixture, session *http.Cookie) hub.Viewer {
	t.Helper()
	v, err := f.svc.Viewer(context.Background(), session.Value, "")
	if err != nil {
		t.Fatal(err)
	}
	return v
}
