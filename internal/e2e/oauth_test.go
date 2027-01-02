package e2e

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/api"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/hub/web"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const e2eRedirect = "http://127.0.0.1:9/callback"

// TestOAuthEndToEnd connects the SDK's own OAuth client to the hub as a stranger would: it discovers the server from
// the 401, registers, is sent to the consent page, where a person signs in and approves over HTTP, calls a tool,
// refreshes, and loses access the moment the person revokes the grant on the tokens page.
func TestOAuthEndToEnd(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()

	// The hub must know its own address before it serves, so the listener is bound first and the handler set after.
	server := httptest.NewUnstartedServer(nil)
	server.Start()
	t.Cleanup(server.Close)
	base := server.URL
	svc := hub.New(st, hub.Config{PublicURL: base, OAuthResource: base + mcpserver.Path}, nil)

	mux := http.NewServeMux()
	apiHandler := api.New(svc, "v-e2e", nil)
	mux.Handle("/api/", apiHandler)
	mux.Handle(mcpserver.Path, mcpserver.HandlerWithOptions(svc, "v-e2e", nil,
		mcpserver.Options{ResourceMetadataURL: oauth.ResourceMetadataURL(base)}))
	authorizationServer := oauth.Handler(svc, base, nil, netaccess.NewRateLimiter(100, time.Minute), nil)
	for _, path := range oauth.Paths {
		mux.Handle(path, authorizationServer)
	}
	dashboard, err := web.New(svc, "v-e2e", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux.Handle("/", dashboard)
	server.Config.Handler = mux

	person, password, err := st.CreateUser(ctx, store.NewUser{Email: "ada@example.com", Name: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMembership(ctx, store.DefaultOrgID, person.ID, model.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Org(store.DefaultOrgID).AddHost(ctx, "e2e-web-1"); err != nil {
		t.Fatal(err)
	}

	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, target string, form url.Values) *http.Response {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			t.Fatal(err)
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	var clientID string
	fetch := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		u, err := url.Parse(args.URL)
		if err != nil || !strings.HasPrefix(args.URL, base+oauth.AuthorizePath+"?") {
			t.Errorf("sent to %q", args.URL)
			return nil, errors.New("unexpected authorization URL")
		}
		clientID = u.Query().Get("client_id")
		if r := do(http.MethodGet, args.URL, nil); r.StatusCode != http.StatusSeeOther ||
			!strings.HasPrefix(r.Header.Get("Location"), "/login?next=") {
			t.Errorf("a visitor with no session: %d to %q", r.StatusCode, r.Header.Get("Location"))
		}
		login := do(http.MethodPost, base+"/login", url.Values{"email": {person.Email}, "password": {password}})
		if login.StatusCode != http.StatusSeeOther {
			t.Errorf("sign-in = %d", login.StatusCode)
		}
		page := do(http.MethodGet, args.URL, nil)
		body, _ := io.ReadAll(page.Body)
		if page.StatusCode != http.StatusOK || !strings.Contains(string(body), "127.0.0.1") && !strings.Contains(string(body), "this computer") {
			t.Errorf("consent page = %d: %s", page.StatusCode, body)
		}
		form := url.Values{"decision": {"approve"}}
		for k, v := range u.Query() {
			form[k] = v
		}
		done := do(http.MethodPost, base+oauth.AuthorizePath, form)
		back, err := url.Parse(done.Header.Get("Location"))
		if err != nil || done.StatusCode != http.StatusSeeOther || back.Query().Get("code") == "" {
			t.Errorf("approval = %d to %q", done.StatusCode, done.Header.Get("Location"))
			return nil, errors.New("not approved")
		}
		return &auth.AuthorizationResult{Code: back.Query().Get("code"), State: back.Query().Get("state")}, nil
	}

	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			RedirectURIs: []string{e2eRedirect}, ClientName: "e2e assistant", GrantTypes: []string{"authorization_code", "refresh_token"},
		}},
		RedirectURL:              e2eRedirect,
		AuthorizationCodeFetcher: fetch,
		Client:                   http.DefaultClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	connect := func(h auth.OAuthHandler) *mcp.ClientSession {
		t.Helper()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-oauth", Version: "v0.0.0"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + mcpserver.Path, OAuthHandler: h}, nil)
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	listHosts := func(cs *mcp.ClientSession) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_hosts"})
		if err != nil || res.IsError {
			t.Fatalf("list_hosts: %v %+v", err, res)
		}
		if tc, ok := res.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, "e2e-web-1") {
			t.Errorf("list_hosts did not find the host: %+v", res.Content)
		}
	}

	listHosts(connect(handler))

	page := do(http.MethodGet, base+"/settings/tokens", nil)
	body, _ := io.ReadAll(page.Body)
	row := regexp.MustCompile(`/settings/tokens/(\d+)/revoke`).FindStringSubmatch(string(body))
	if page.StatusCode != http.StatusOK || row == nil || !strings.Contains(string(body), "e2e assistant") ||
		!strings.Contains(string(body), "ada@example.com") {
		t.Fatalf("tokens page = %d, no grant row:\n%s", page.StatusCode, body)
	}

	// A refresh: a second client holding only the refresh secret and an access token the client treats as expired.
	source, err := handler.TokenSource(ctx)
	if err != nil || source == nil {
		t.Fatalf("TokenSource: %v", err)
	}
	first, err := source.Token()
	if err != nil || first.RefreshToken == "" {
		t.Fatalf("no refresh token was issued: %v", err)
	}
	config := &oauth2.Config{ClientID: clientID, Endpoint: oauth2.Endpoint{
		TokenURL: base + oauth.TokenPath, AuthStyle: oauth2.AuthStyleInParams,
	}}
	stale := &oauth2.Token{AccessToken: first.AccessToken, RefreshToken: first.RefreshToken, Expiry: time.Now().Add(-time.Minute)}
	refreshing, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			RedirectURIs: []string{e2eRedirect}, ClientName: "e2e assistant",
		}},
		RedirectURL: e2eRedirect,
		AuthorizationCodeFetcher: func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return nil, errors.New("no browser")
		},
		InitialTokenSource: config.TokenSource(ctx, stale),
	})
	if err != nil {
		t.Fatal(err)
	}
	refreshed := connect(refreshing)
	listHosts(refreshed)
	next, err := refreshing.TokenSource(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := next.Token(); err != nil || tok.AccessToken == first.AccessToken {
		t.Errorf("the refresh gave the same access secret (%v)", err)
	}

	revoke := do(http.MethodPost, base+"/settings/tokens/"+row[1]+"/revoke", url.Values{})
	if revoke.StatusCode != http.StatusSeeOther {
		t.Fatalf("revoke = %d", revoke.StatusCode)
	}
	// Both grants (the first and its refresh) are one row: the secret that was current is dead now.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+mcpserver.Path, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+first.AccessToken)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("after revoke /mcp answered %v, %v", resp, err)
	}
}
