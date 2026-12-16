package oauth_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/netaccess"
	"github.com/blagojsk/machinator/internal/hub/oauth"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

const (
	rfcVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	rfcChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	callback     = "https://app.example/cb"
)

type liveHub struct {
	svc    *hub.Service
	st     *store.Store
	org    *store.OrgStore
	orgID  string
	url    string
	client model.OAuthClient
	users  int
}

func newLiveHub(t *testing.T) *liveHub {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)
	srv := httptest.NewUnstartedServer(nil)
	base := "http://" + srv.Listener.Addr().String()
	svc := hub.New(st, hub.Config{PublicURL: base, OAuthResource: base + "/mcp"}, nil)
	mux := http.NewServeMux()
	h := oauth.Handler(svc, base, nil, netaccess.NewRateLimiter(100, time.Minute), nil)
	for _, p := range oauth.Paths {
		mux.Handle(p, h)
	}
	mux.Handle("/mcp", mcpserver.HandlerWithOptions(svc, "v-test", nil,
		mcpserver.Options{ResourceMetadataURL: oauth.ResourceMetadataURL(base)}))
	srv.Config.Handler = mux
	srv.Start()
	t.Cleanup(srv.Close)
	client, err := svc.RegisterOAuthClient(context.Background(), "Assistant", []string{callback})
	if err != nil {
		t.Fatal(err)
	}
	return &liveHub{svc: svc, st: st, org: org, orgID: orgID, url: base, client: client}
}

func (l *liveHub) code(t *testing.T, role model.Role, grants map[string]model.Role) string {
	t.Helper()
	ctx := context.Background()
	l.users++
	user, _, err := l.st.CreateUser(ctx, store.NewUser{Email: fmt.Sprintf("%s%d@example.test", role, l.users)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.st.AddMembership(ctx, l.orgID, user.ID, role); err != nil {
		t.Fatal(err)
	}
	for project, r := range grants {
		if _, _, err := l.org.SetGrant(ctx, project, user.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	session, err := l.st.CreateSession(ctx, user.ID, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := l.svc.Viewer(ctx, session, l.orgID)
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := l.svc.AuthorizeOAuth(ctx, v, hub.OAuthRequest{ClientID: l.client.ID, RedirectURI: callback,
		ResponseType: "code", CodeChallenge: rfcChallenge, CodeChallengeMethod: "S256", Scope: "read act",
		Resource: l.url + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (l *liveHub) form(t *testing.T, values url.Values) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(l.url+"/oauth/token", values)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp, body
}

func (l *liveHub) exchange(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {rfcVerifier},
		"client_id": {l.client.ID}, "redirect_uri": {callback}, "resource": {l.url + "/mcp"}}
}

func (l *liveHub) tools(t *testing.T, secret string) (*mcp.ClientSession, int) {
	t.Helper()
	transport := &mcp.StreamableClientTransport{Endpoint: l.url + "/mcp",
		HTTPClient: &http.Client{Transport: bearer(secret)}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "v0"}, nil).Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return cs, len(list.Tools)
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestTokenEndpoint(t *testing.T) {
	l := newLiveHub(t)

	t.Run("the code grant answers a token, a refresh and the scope, uncached", func(t *testing.T) {
		resp, body := l.form(t, l.exchange(l.code(t, model.RoleOwner, nil)))
		if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("status %d, cache %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
		if body["token_type"] != "Bearer" || body["expires_in"] != float64(3600) || body["scope"] != "read act" ||
			body["access_token"] == "" || body["refresh_token"] == "" {
			t.Fatalf("body = %v", body)
		}
		access := body["access_token"].(string)
		_, n := l.tools(t, access)
		_, static := l.staticTools(t)
		if n != static || n == 0 {
			t.Errorf("a consented token lists %d tools, a static one %d", n, static)
		}

		resp, next := l.form(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {body["refresh_token"].(string)},
			"client_id": {l.client.ID}})
		if resp.StatusCode != 200 || next["access_token"] == access || next["refresh_token"] == body["refresh_token"] {
			t.Errorf("refresh = %d %v", resp.StatusCode, next)
		}
	})

	refusals := []struct {
		name   string
		values func() url.Values
		want   string
	}{
		{"a wrong verifier", func() url.Values {
			v := l.exchange(l.code(t, model.RoleOwner, nil))
			v.Set("code_verifier", strings.Repeat("a", 43))
			return v
		}, "invalid_grant"},
		{"an unknown code", func() url.Values { return l.exchange("nope") }, "invalid_grant"},
		{"a made-up refresh token", func() url.Values {
			return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"a.b"}, "client_id": {l.client.ID}}
		}, "invalid_grant"},
		{"another grant type", func() url.Values { return url.Values{"grant_type": {"password"}} }, "unsupported_grant_type"},
		{"no grant type", func() url.Values { return url.Values{} }, "unsupported_grant_type"},
	}
	for _, tt := range refusals {
		t.Run(tt.name+" is 400 with the error alone", func(t *testing.T) {
			resp, body := l.form(t, tt.values())
			if resp.StatusCode != 400 || len(body) != 1 || body["error"] != tt.want {
				t.Errorf("status %d body %v, want 400 {error: %s}", resp.StatusCode, body, tt.want)
			}
		})
	}
	t.Run("a JSON body is refused", func(t *testing.T) {
		resp, err := http.Post(l.url+"/oauth/token", "application/json", strings.NewReader(`{"grant_type":"refresh_token"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
	})
}

func (l *liveHub) staticTools(t *testing.T) (*mcp.ClientSession, int) {
	t.Helper()
	_, secret, err := l.org.CreateToken(t.Context(), "static", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	return l.tools(t, secret)
}

func TestConsentedOperatorCannotWidenItsReach(t *testing.T) {
	l := newLiveHub(t)
	ctx := t.Context()
	actor := model.Principal{OrgID: l.orgID, Token: &model.Token{Name: "setup", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll()}
	shop, err := l.svc.AddProject(ctx, actor, "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	blog, err := l.svc.AddProject(ctx, actor, "blog", "")
	if err != nil {
		t.Fatal(err)
	}
	_, body := l.form(t, l.exchange(l.code(t, model.RoleOperator, map[string]model.Role{shop.ID: model.RoleOperator})))
	cs, _ := l.tools(t, body["access_token"].(string))

	for name, args := range map[string]map[string]any{
		"grant_project_access": {"project": blog.Name, "user": "operator1@example.test", "role": "viewer"},
		"create_project":       {"name": "forged"},
	} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := ""
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text += tc.Text
			}
		}
		if !res.IsError || !strings.Contains(text, "forbidden") {
			t.Errorf("%s: isError %v, %q; want the tool error for 403", name, res.IsError, text)
		}
	}
	projects, err := l.svc.ListProjects(ctx, actor)
	if err != nil || len(projects) != 2 {
		t.Errorf("%d projects after the refused create_project, %v", len(projects), err)
	}
}
