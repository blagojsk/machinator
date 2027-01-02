package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestTokenListShowsAGrantsClientAndPerson(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	org, err := st.AddOrganization(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := st.CreateUser(ctx, store.NewUser{Email: "ada@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMembership(ctx, org.ID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Org(org.ID).CreateToken(ctx, "ci", []model.Scope{model.ScopeRead}, time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	client, err := st.CreateOAuthClient(ctx, "Assistant", []string{"https://app.example/cb"})
	if err != nil {
		t.Fatal(err)
	}
	code, err := st.Org(org.ID).CreateOAuthCode(ctx, model.OAuthCode{ClientID: client.ID, UserID: user.ID,
		Scopes: []model.Scope{model.ScopeRead}, RedirectURI: "x", CodeChallenge: "c", Resource: "r"})
	if err != nil {
		t.Fatal(err)
	}
	grant, err := st.Across().ExchangeOAuthCodeAcrossOrganizations(ctx, code, func(model.OAuthCode) error { return nil },
		func(c model.OAuthClient, email string) string { return "oauth:" + c.Name + ":" + email })
	if err != nil {
		t.Fatal(err)
	}

	exit, stdout, stderr := runCLI(t, "token", "list", "--database-url", dsn)
	if exit != exitOK {
		t.Fatalf("token list: exit %d: %s", exit, stderr)
	}
	for _, want := range []string{"CLIENT", "CONSENTED BY"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the header lacks %q:\n%s", want, stdout)
		}
	}
	var grantRow, staticRow string
	for _, line := range strings.Split(stdout, "\n") {
		switch {
		case strings.Contains(line, "oauth:Assistant"):
			grantRow = line
		case strings.Contains(line, " ci "):
			staticRow = line
		}
	}
	if !strings.Contains(grantRow, "Assistant") || !strings.Contains(grantRow, "ada@example.com") {
		t.Errorf("the grant's row = %q", grantRow)
	}
	if strings.Contains(staticRow, "ada@example.com") || strings.Contains(staticRow, "Assistant") {
		t.Errorf("a static token's row names a client or person: %q", staticRow)
	}
	if strings.Contains(stdout, grant.AccessSecret) || strings.Contains(stdout, grant.RefreshSecret) {
		t.Error("token list printed a secret")
	}
	if exit, _, stderr := runCLI(t, "token", "rotate", idOf(t, stdout, "oauth:Assistant:ada@example.com"), "--database-url", dsn); exit == exitOK ||
		!strings.Contains(stderr, "never rotated") {
		t.Errorf("rotating a token is refused for a grant: exit %d, %s", exit, stderr)
	}
}

func hubFor(t *testing.T, publicURL string, apiAllow netaccess.CIDRList) (http.Handler, *hub.Service, *store.Store, string) {
	t.Helper()
	st, orgID, _ := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{PublicURL: publicURL, OAuthResource: oauthResource(publicURL)}, nil)
	h, err := newHubHandler(svc, "v-test", nil, hubRoutes{PublicURL: publicURL, APIAllow: apiAllow})
	if err != nil {
		t.Fatal(err)
	}
	return h, svc, st, orgID
}

func TestHubMountsTheAuthorizationServerOnlyWithAPublicURL(t *testing.T) {
	paths := []struct{ method, path string }{
		{"GET", "/.well-known/oauth-protected-resource"}, {"GET", "/.well-known/oauth-protected-resource/mcp"},
		{"GET", "/.well-known/oauth-authorization-server"}, {"POST", "/oauth/register"}, {"POST", "/oauth/token"},
		{"GET", "/oauth/authorize"},
	}
	serve := func(h http.Handler, method, path, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("without a public url every path is 404 and a static token still lists tools", func(t *testing.T) {
		h, svc, st, orgID := hubFor(t, "", nil)
		for _, p := range paths {
			if rec := serve(h, p.method, p.path, "127.0.0.1:1"); rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", p.method, p.path, rec.Code)
			}
		}
		_, secret, err := st.Org(orgID).CreateToken(t.Context(), "static", []model.Scope{model.ScopeRead}, time.Time{}, "")
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		defer srv.Close()
		if n := countTools(t, srv.URL+"/mcp", secret); n == 0 {
			t.Error("a static token lists no tools")
		}
		rec := serve(h, "POST", "/mcp", "127.0.0.1:1")
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("/mcp without a credential = %d, challenge %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
		_ = svc
	})

	t.Run("with one the documents answer and /mcp challenges", func(t *testing.T) {
		const base = "https://hub.example.test"
		h, _, _, _ := hubFor(t, base, nil)
		for _, p := range paths[:3] {
			if rec := serve(h, p.method, p.path, "127.0.0.1:1"); rec.Code != http.StatusOK {
				t.Errorf("%s = %d, want 200", p.path, rec.Code)
			}
		}
		rec := serve(h, "POST", "/mcp", "127.0.0.1:1")
		want := `Bearer resource_metadata="` + base + `/.well-known/oauth-protected-resource/mcp"`
		if rec.Header().Get("WWW-Authenticate") != want {
			t.Errorf("challenge = %q, want %q", rec.Header().Get("WWW-Authenticate"), want)
		}
	})

	t.Run("an address outside the api allowlist gets the API's 403 for the token endpoint", func(t *testing.T) {
		allow, err := netaccess.ParseCIDRList("10.0.0.0/8")
		if err != nil {
			t.Fatal(err)
		}
		h, _, _, _ := hubFor(t, "https://hub.example.test", allow)
		rec := serve(h, "POST", "/oauth/token", "192.0.2.1:1")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "error") {
			t.Errorf("= %d %s, want the API's JSON 403", rec.Code, rec.Body)
		}
		if rec := serve(h, "POST", "/oauth/token", "10.1.2.3:1"); rec.Code == http.StatusForbidden {
			t.Error("an allowed address was refused")
		}
	})
}

func countTools(t *testing.T, endpoint, secret string) int {
	t.Helper()
	transport := &mcp.StreamableClientTransport{Endpoint: endpoint,
		HTTPClient: &http.Client{Transport: bearerRoundTripper(secret)}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "v0"}, nil).Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return len(list.Tools)
}

type bearerRoundTripper string

func (b bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}
