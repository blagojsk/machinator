package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// The verifier and challenge of RFC 7636, Appendix B.
const (
	rfcVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	rfcChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	oauthIssuer  = "https://hub.example.test"
	oauthCB      = "https://app.example/cb"
)

type oauthFixture struct {
	*accessFixture
	o      *Service
	client model.OAuthClient
}

func newOAuthFixture(t *testing.T) *oauthFixture {
	t.Helper()
	f := &oauthFixture{accessFixture: newAccessFixture(t)}
	f.o = New(f.st, Config{PublicURL: oauthIssuer + "/", OAuthResource: oauthIssuer + "/mcp"}, nil)
	client, err := f.o.RegisterOAuthClient(context.Background(), "Assistant", []string{oauthCB})
	if err != nil {
		t.Fatal(err)
	}
	f.client = client
	return f
}

func (f *oauthFixture) viewer(t *testing.T, email string, role model.Role, grants map[string]model.Role) Viewer {
	t.Helper()
	ctx := context.Background()
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: email})
	if err != nil {
		t.Fatal(err)
	}
	if role != "" {
		if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	for project, grant := range grants {
		if _, _, err := f.org.SetGrant(ctx, project, user.ID, grant); err != nil {
			t.Fatal(err)
		}
	}
	secret, err := f.st.CreateSession(ctx, user.ID, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.o.Viewer(ctx, secret, f.orgID)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *oauthFixture) request() OAuthRequest {
	return OAuthRequest{ClientID: f.client.ID, RedirectURI: oauthCB, ResponseType: "code", CodeChallenge: rfcChallenge,
		CodeChallengeMethod: "S256", State: "xyz", Scope: "read act", Resource: oauthIssuer + "/mcp"}
}

func (f *oauthFixture) tokenRequest(code string) OAuthTokenRequest {
	return OAuthTokenRequest{Code: code, CodeVerifier: rfcVerifier, ClientID: f.client.ID, RedirectURI: oauthCB,
		Resource: oauthIssuer + "/mcp"}
}

// grant consents as v and exchanges the code, and returns the principal the access secret authenticates.
func (f *oauthFixture) grant(t *testing.T, v Viewer) (OAuthTokens, model.Principal) {
	t.Helper()
	ctx := context.Background()
	code, _, err := f.o.AuthorizeOAuth(ctx, v, f.request())
	if err != nil {
		t.Fatalf("AuthorizeOAuth: %v", err)
	}
	tokens, err := f.o.ExchangeOAuthCode(ctx, f.tokenRequest(code))
	if err != nil {
		t.Fatalf("ExchangeOAuthCode: %v", err)
	}
	p, err := f.o.AuthenticateToken(ctx, tokens.AccessToken)
	if err != nil {
		t.Fatalf("AuthenticateToken: %v", err)
	}
	return tokens, p
}

func (f *oauthFixture) actions(t *testing.T) []model.Event {
	t.Helper()
	all, err := f.o.Events(context.Background(), f.actor, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatal(err)
	}
	var events []model.Event
	for _, e := range all {
		if e.Actor != f.actor.Actor() {
			events = append(events, e)
		}
	}
	return events
}

func TestAuthorizeOAuth(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		role    model.Role
		tune    func(*OAuthRequest)
		wantErr error
		scopes  string
		dropped bool
	}{
		{"an owner is granted what is asked", model.RoleOwner, nil, nil, "read act", false},
		{"a viewer asking read act gets read and is told", model.RoleViewer, nil, nil, "read", true},
		{"nothing asked is read", model.RoleOperator, func(r *OAuthRequest) { r.Scope = "" }, nil, "read", false},
		{"an unknown client", model.RoleOwner, func(r *OAuthRequest) { r.ClientID = "nope" }, ErrOAuthRequest, "", false},
		{"an unregistered redirect uri", model.RoleOwner,
			func(r *OAuthRequest) { r.RedirectURI = oauthCB + "/x" }, ErrOAuthRequest, "", false},
		{"a prefix of the registered redirect uri", model.RoleOwner,
			func(r *OAuthRequest) { r.RedirectURI = "https://app.example/c" }, ErrOAuthRequest, "", false},
		{"a wrong response type", model.RoleOwner, func(r *OAuthRequest) { r.ResponseType = "token" }, ErrOAuthRequest, "", false},
		{"a wrong challenge method", model.RoleOwner, func(r *OAuthRequest) { r.CodeChallengeMethod = "plain" },
			ErrOAuthRequest, "", false},
		{"no challenge", model.RoleOwner, func(r *OAuthRequest) { r.CodeChallenge = "" }, ErrOAuthRequest, "", false},
		{"a wrong resource", model.RoleOwner, func(r *OAuthRequest) { r.Resource = oauthIssuer + "/api" }, ErrOAuthRequest, "", false},
		{"an organization the viewer is not a member of", model.RoleOwner,
			func(r *OAuthRequest) { r.OrgID = "ffffffff" }, ErrOAuthRequest, "", false},
		{"a person who belongs to no organization", "", nil, ErrNoOrganization, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOAuthFixture(t)
			v := f.viewer(t, "ada@example.test", tt.role, nil)
			req := f.request()
			if tt.tune != nil {
				tt.tune(&req)
			}
			code, consent, err := f.o.AuthorizeOAuth(ctx, v, req)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || code != "" {
					t.Fatalf("err = %v, code %q; want %v and no code", err, code, tt.wantErr)
				}
				if got := len(f.actions(t)); got != 0 {
					t.Errorf("%d events written by a refusal", got)
				}
				return
			}
			if err != nil || len(code) != 64 {
				t.Fatalf("AuthorizeOAuth = %q, %v", code, err)
			}
			if got := joinScopes(consent.Scopes); got != tt.scopes || consent.ActDropped != tt.dropped {
				t.Errorf("scopes %q dropped %v, want %q %v", got, consent.ActDropped, tt.scopes, tt.dropped)
			}
			events := f.actions(t)
			id8 := f.client.ID[:8]
			if len(events) != 1 || events[0].Actor != "ada@example.test" ||
				events[0].Subject != "oauth:Assistant:ada@example.test:"+id8 ||
				events[0].Message != "ada@example.test granted "+tt.scopes+" to Assistant ("+id8+")" {
				t.Errorf("events = %+v", events)
			}
		})
	}
}

func TestExchangeOAuthCode(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	owner := f.viewer(t, "ada@example.test", model.RoleOwner, nil)

	wrong := []struct {
		name string
		tune func(*OAuthTokenRequest)
	}{
		{"verifier", func(r *OAuthTokenRequest) { r.CodeVerifier = strings.Repeat("a", 43) }},
		{"short verifier", func(r *OAuthTokenRequest) { r.CodeVerifier = "short" }},
		{"client", func(r *OAuthTokenRequest) { r.ClientID = "other" }},
		{"redirect uri", func(r *OAuthTokenRequest) { r.RedirectURI = oauthCB + "/x" }},
		{"resource", func(r *OAuthTokenRequest) { r.Resource = oauthIssuer + "/api" }},
		{"code", func(r *OAuthTokenRequest) { r.Code = strings.Repeat("0", 64) }},
	}
	for _, tt := range wrong {
		t.Run("a wrong "+tt.name+" is refused and the code still works with the right ones", func(t *testing.T) {
			code, _, err := f.o.AuthorizeOAuth(ctx, owner, f.request())
			if err != nil {
				t.Fatal(err)
			}
			req := f.tokenRequest(code)
			tt.tune(&req)
			if _, err := f.o.ExchangeOAuthCode(ctx, req); !errors.Is(err, ErrInvalidGrant) {
				t.Fatalf("err = %v, want ErrInvalidGrant", err)
			}
			if tt.name == "code" {
				return
			}
			if _, err := f.o.ExchangeOAuthCode(ctx, f.tokenRequest(code)); err != nil {
				t.Errorf("the code stopped working after a refusal: %v", err)
			}
		})
	}

	t.Run("a code used twice fails the second time", func(t *testing.T) {
		code, _, err := f.o.AuthorizeOAuth(ctx, owner, f.request())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.o.ExchangeOAuthCode(ctx, f.tokenRequest(code)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.o.ExchangeOAuthCode(ctx, f.tokenRequest(code)); !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("second exchange = %v, want ErrInvalidGrant", err)
		}
	})

	t.Run("the token is named for the client, the person and the client id", func(t *testing.T) {
		tokens, p := f.grant(t, owner)
		want := "oauth:Assistant:ada@example.test:" + f.client.ID[:8]
		if p.Token.Name != want || p.Actor() != want {
			t.Errorf("name = %q, want %q", p.Token.Name, want)
		}
		if tokens.ExpiresIn != 3600 || tokens.Scope != "read act" || !strings.Contains(tokens.RefreshToken, ".") {
			t.Errorf("tokens = %+v", tokens)
		}
	})

	t.Run("two clients registered under one name both hold live grants", func(t *testing.T) {
		g := newOAuthFixture(t)
		v := g.viewer(t, "ada@example.test", model.RoleOwner, nil)
		_, first := g.grant(t, v)
		second, err := g.o.RegisterOAuthClient(ctx, "Assistant", []string{oauthCB})
		if err != nil {
			t.Fatal(err)
		}
		req := g.request()
		req.ClientID = second.ID
		code, _, err := g.o.AuthorizeOAuth(ctx, v, req)
		if err != nil {
			t.Fatal(err)
		}
		tr := g.tokenRequest(code)
		tr.ClientID = second.ID
		tokens, err := g.o.ExchangeOAuthCode(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.o.AuthenticateToken(ctx, tokens.AccessToken); err != nil {
			t.Errorf("the second client's grant: %v", err)
		}
		list, err := g.o.Tokens(ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		live := 0
		for _, tok := range list {
			if tok.ClientID != "" && tok.RevokedAt.IsZero() {
				live++
			}
		}
		if live != 2 || first.Token.Name == "" {
			t.Errorf("%d live grants, want 2", live)
		}
	})
}

func TestRefreshOAuthToken(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	owner := f.viewer(t, "ada@example.test", model.RoleOwner, nil)
	first, p := f.grant(t, owner)

	next, err := f.o.RefreshOAuthToken(ctx, first.RefreshToken, f.client.ID)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := f.o.AuthenticateToken(ctx, first.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("the old access secret: %v", err)
	}
	if _, err := f.o.AuthenticateToken(ctx, next.AccessToken); err != nil {
		t.Errorf("the new access secret: %v", err)
	}
	if got := len(f.actions(t)); got != 1 {
		t.Errorf("%d events after a refresh, want the consent alone", got)
	}
	if _, err := f.o.RefreshOAuthToken(ctx, first.RefreshToken, f.client.ID); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("a replaced secret = %v, want ErrInvalidGrant", err)
	}
	if _, err := f.o.AuthenticateToken(ctx, next.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("the grant survives a replaced secret: %v", err)
	}
	events := f.actions(t)
	if len(events) != 2 || events[0].Actor != p.Token.Name ||
		events[0].Message != "grant revoked: a replaced refresh token was presented" {
		t.Errorf("events = %+v", events)
	}
	if _, err := f.o.RefreshOAuthToken(ctx, "made.up", f.client.ID); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("a made-up secret = %v", err)
	}
	if got := len(f.actions(t)); got != 2 {
		t.Errorf("a made-up secret wrote an event")
	}
}

func TestConsentedTokenReach(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	owner := f.viewer(t, "owner@example.test", model.RoleOwner, nil)
	opViewer := f.viewer(t, "op@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})

	t.Run("an owner's grant reaches everything", func(t *testing.T) {
		_, p := f.grant(t, owner)
		projects, err := f.o.ListProjects(ctx, p)
		if err != nil || len(projects) != 2 || !p.Has(model.ScopeAct) {
			t.Errorf("projects = %d, %v, act %v", len(projects), err, p.Has(model.ScopeAct))
		}
	})
	t.Run("an operator's lists one project, and none after the grant is revoked, with no new token", func(t *testing.T) {
		tokens, p := f.grant(t, opViewer)
		projects, err := f.o.ListProjects(ctx, p)
		if err != nil || len(projects) != 1 || projects[0].ID != f.shop.ID {
			t.Fatalf("projects = %v, %v", projects, err)
		}
		if err := f.org.DeleteGrant(ctx, f.shop.ID, opViewer.User.ID); err != nil {
			t.Fatal(err)
		}
		p, err = f.o.AuthenticateToken(ctx, tokens.AccessToken)
		if err != nil {
			t.Fatal(err)
		}
		if projects, err = f.o.ListProjects(ctx, p); err != nil || len(projects) != 0 {
			t.Errorf("projects after the revoke = %v, %v; want none", projects, err)
		}
		if _, _, err := f.org.SetGrant(ctx, f.shop.ID, opViewer.User.ID, model.RoleOperator); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a member demoted to viewer keeps read and is refused an act tool", func(t *testing.T) {
		v := f.viewer(t, "demoted@example.test", model.RoleOperator, nil)
		tokens, p := f.grant(t, v)
		if !p.Has(model.ScopeAct) {
			t.Fatal("an operator's grant lacks act")
		}
		if _, err := f.st.AddMembership(ctx, f.orgID, v.User.ID, model.RoleViewer); err != nil {
			t.Fatal(err)
		}
		p, err := f.o.AuthenticateToken(ctx, tokens.AccessToken)
		if err != nil || !p.Has(model.ScopeRead) || p.Has(model.ScopeAct) {
			t.Fatalf("scopes after demotion = %v, %v", p.Token.Scopes, err)
		}
	})
}

func TestConsentedTokenCannotManageAccess(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	operator := f.viewer(t, "op@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})
	admin := f.viewer(t, "admin@example.test", model.RoleAdmin, nil)
	_, opToken := f.grant(t, operator)
	_, adminToken := f.grant(t, admin)

	operations := []struct {
		name string
		do   func(p model.Principal) error
	}{
		{"GrantProjectAccess", func(p model.Principal) error {
			_, _, err := f.o.GrantProjectAccess(ctx, p, f.blog.Name, operator.User.Email, model.RoleViewer)
			return err
		}},
		{"RevokeProjectAccess", func(p model.Principal) error {
			return f.o.RevokeProjectAccess(ctx, p, f.shop.Name, operator.User.Email)
		}},
		{"ProjectMembers", func(p model.Principal) error { _, err := f.o.ProjectMembers(ctx, p, ""); return err }},
		{"AddProject", func(p model.Principal) error { _, err := f.o.AddProject(ctx, p, "forged", ""); return err }},
		{"SetVariable at the organization scope", func(p model.Principal) error {
			_, err := f.o.SetVariable(ctx, p, model.Variable{Scope: model.OrganizationScope, Name: "FORGED", Value: "v"})
			return err
		}},
	}
	for _, op := range operations {
		t.Run(op.name+" is refused to an operator's grant and written for an admin's", func(t *testing.T) {
			if !opToken.Has(model.ScopeAct) {
				t.Fatal("the operator's grant lacks act, so this proves nothing")
			}
			if err := op.do(opToken); !errors.Is(err, ErrForbidden) {
				t.Errorf("operator's grant: %v, want ErrForbidden", err)
			}
		})
	}
	projects, err := f.o.ListProjects(ctx, f.actor)
	if err != nil || len(projects) != 2 {
		t.Errorf("%d projects after the refusals, %v; want 2", len(projects), err)
	}
	variables, err := f.o.Variables(ctx, f.actor, store.VariableFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range variables {
		if v.Name == "FORGED" {
			t.Error("a refused SetVariable wrote its variable")
		}
	}
	for _, op := range operations[:1] {
		if err := op.do(adminToken); err != nil {
			t.Errorf("admin's grant, %s: %v", op.name, err)
		}
	}
	for _, op := range operations[2:] {
		if err := op.do(adminToken); err != nil {
			t.Errorf("admin's grant, %s: %v", op.name, err)
		}
	}
	if err := operations[1].do(adminToken); err != nil {
		t.Errorf("admin's grant, %s: %v", operations[1].name, err)
	}
}

func TestStaticTokenAuthenticationStaysOneStatement(t *testing.T) {
	ctx := context.Background()
	f, counter := newCountedFixture(t)
	_, secret, err := f.org.CreateToken(ctx, "ci", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.AuthenticateToken(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if got := counter.count("FROM memberships") + counter.count("FROM project_members"); got != 0 {
		t.Errorf("a static token read %d membership or grant rows", got)
	}
	if got := counter.count("UPDATE tokens"); got != 1 {
		t.Errorf("a static token made %d token statements, want 1", got)
	}
}

func TestTokensAndRevokeToken(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	owner := f.viewer(t, "owner@example.test", model.RoleOwner, nil)
	admin := f.viewer(t, "admin@example.test", model.RoleAdmin, nil)
	operator := f.viewer(t, "op@example.test", model.RoleOperator, nil)
	other := f.viewer(t, "other@example.test", model.RoleOperator, nil)

	_, static, err := f.org.CreateToken(ctx, "ci", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = static
	statics, err := f.org.ListTokens(ctx)
	if err != nil || len(statics) != 1 {
		t.Fatal(statics, err)
	}
	staticID := statics[0].ID
	_, ownerGrant := f.grant(t, owner)
	_, opGrant := f.grant(t, operator)
	_, otherGrant := f.grant(t, other)

	t.Run("owner and admin list every token, an operator only their own grants", func(t *testing.T) {
		for name, tc := range map[string]struct {
			v    Viewer
			want int
		}{"owner": {owner, 4}, "admin": {admin, 4}, "operator": {operator, 1}} {
			got, err := f.o.Tokens(ctx, tc.v)
			if err != nil || len(got) != tc.want {
				t.Errorf("%s sees %d tokens, %v; want %d", name, len(got), err, tc.want)
			}
		}
	})
	t.Run("an operator cannot revoke a static token or another member's grant", func(t *testing.T) {
		for name, id := range map[string]int64{"static": staticID, "another's grant": otherGrant.Token.ID} {
			if err := f.o.RevokeToken(ctx, operator, id); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: %v, want ErrNotFound", name, err)
			}
		}
		if _, err := f.o.AuthenticateToken(ctx, mustAccess(t, f, other)); err != nil {
			t.Errorf("the other grant was touched: %v", err)
		}
	})
	t.Run("a token of another organization is not found", func(t *testing.T) {
		second, err := f.st.AddOrganization(ctx, "second")
		if err != nil {
			t.Fatal(err)
		}
		foreign, _, err := f.st.Org(second.ID).CreateToken(ctx, "theirs", []model.Scope{model.ScopeRead}, time.Time{}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.o.RevokeToken(ctx, owner, foreign.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("an operator revokes their own grant and the event names them", func(t *testing.T) {
		tokens, p := f.grant(t, operator)
		_ = p
		if err := f.o.RevokeToken(ctx, operator, opGrant.Token.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("revoking a replaced grant: %v", err)
		}
		list, _ := f.o.Tokens(ctx, operator)
		var live model.Token
		for _, tok := range list {
			if tok.RevokedAt.IsZero() {
				live = tok
			}
		}
		if err := f.o.RevokeToken(ctx, operator, live.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.o.AuthenticateToken(ctx, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("the revoked grant still authenticates: %v", err)
		}
		events := f.actions(t)
		last := events[0]
		if last.Actor != "op@example.test" || last.Message != "token "+live.Name+" revoked" {
			t.Errorf("event = %+v", last)
		}
	})
	t.Run("an owner revokes any token", func(t *testing.T) {
		if err := f.o.RevokeToken(ctx, owner, ownerGrant.Token.ID); err != nil {
			t.Fatal(err)
		}
		if err := f.o.RevokeToken(ctx, owner, staticID); err != nil {
			t.Fatal(err)
		}
	})
}

func mustAccess(t *testing.T, f *oauthFixture, v Viewer) string {
	t.Helper()
	tokens, _ := f.grant(t, v)
	return tokens.AccessToken
}

func TestInactiveMemberGrant(t *testing.T) {
	ctx := context.Background()
	f := newOAuthFixture(t)
	deactivate := func(t *testing.T, v Viewer) {
		t.Helper()
		storetest.Exec(t, f.st, `UPDATE users SET active = FALSE WHERE id = $1`, v.User.ID)
	}
	tests := []struct {
		name string
		do   func(t *testing.T, v Viewer) error
		want error
	}{
		{"its access secret no longer authenticates", func(t *testing.T, v Viewer) error {
			tokens, _ := f.grant(t, v)
			deactivate(t, v)
			_, err := f.o.AuthenticateToken(ctx, tokens.AccessToken)
			return err
		}, ErrUnauthorized},
		{"its refresh secret is refused", func(t *testing.T, v Viewer) error {
			tokens, _ := f.grant(t, v)
			deactivate(t, v)
			_, err := f.o.RefreshOAuthToken(ctx, tokens.RefreshToken, f.client.ID)
			return err
		}, ErrInvalidGrant},
		{"a code consented to before is not exchanged", func(t *testing.T, v Viewer) error {
			code, _, err := f.o.AuthorizeOAuth(ctx, v, f.request())
			if err != nil {
				t.Fatal(err)
			}
			deactivate(t, v)
			_, err = f.o.ExchangeOAuthCode(ctx, f.tokenRequest(code))
			return err
		}, ErrInvalidGrant},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := f.viewer(t, fmt.Sprintf("gone%d@example.test", i), model.RoleOwner, nil)
			if err := tt.do(t, v); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}
