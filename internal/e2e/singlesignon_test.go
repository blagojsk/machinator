package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/hub/web"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/oidc/oidctest"
)

// TestSingleSignOnEndToEnd follows a browser from a consent request with no session, through the issuer and back to
// the consent page, on a hub that requires a second factor and for a person who has none.
func TestSingleSignOnEndToEnd(t *testing.T) {
	for _, tt := range []struct {
		name, subject string
		status        int
	}{
		{name: "a pinned subject", subject: "sub-ada", status: http.StatusSeeOther},
		{name: "an unpinned subject", subject: "sub-stranger", status: http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := storetest.Open(t)
			if err := st.UseSecretsKey(e2eSecretsKey); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			issuer := oidctest.New(t)
			issuer.SignInAs(tt.subject, "ada@example.com")

			server := httptest.NewUnstartedServer(nil)
			server.Start()
			t.Cleanup(server.Close)
			base := server.URL
			svc := hub.New(st, hub.Config{PublicURL: base, OAuthResource: base + mcpserver.Path, RequireTwoFactor: true,
				SingleSignOn: &hub.SingleSignOn{Issuer: issuer.URL, ClientID: issuer.ClientID,
					ClientSecret: issuer.ClientSecret, Subjects: map[string]string{"sub-ada": "ada@example.com"},
					Client: issuer.Client()}}, nil)

			mux := http.NewServeMux()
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

			person, _, err := st.CreateUser(ctx, store.NewUser{Email: "ada@example.com", Name: "Ada"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.AddMembership(ctx, store.DefaultOrgID, person.ID, model.RoleOwner); err != nil {
				t.Fatal(err)
			}

			jar, _ := cookiejar.New(nil)
			// The issuer's client, so the one browser trusts its certificate too.
			browser := &http.Client{Jar: jar, Transport: issuer.Client().Transport,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			get := func(target string) (*http.Response, string) {
				t.Helper()
				if strings.HasPrefix(target, "/") {
					target = base + target
				}
				resp, err := browser.Get(target)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = resp.Body.Close() }()
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return resp, string(body)
			}

			registered, err := browser.Post(base+oauth.RegisterPath, "application/json",
				strings.NewReader(`{"client_name":"e2e assistant","redirect_uris":["`+e2eRedirect+`"]}`))
			if err != nil {
				t.Fatal(err)
			}
			var client struct {
				ID string `json:"client_id"`
			}
			err = json.NewDecoder(registered.Body).Decode(&client)
			_ = registered.Body.Close()
			if err != nil || client.ID == "" {
				t.Fatalf("register: %d, %v", registered.StatusCode, err)
			}
			authorize := oauth.AuthorizePath + "?" + url.Values{
				"client_id": {client.ID}, "redirect_uri": {e2eRedirect}, "response_type": {"code"},
				"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}, "state": {"s"},
				"resource": {base + mcpserver.Path},
			}.Encode()

			resp, _ := get(authorize)
			login := resp.Header.Get("Location")
			if !strings.HasPrefix(login, "/login?next=") {
				t.Fatalf("a visitor with no session: %d to %q", resp.StatusCode, login)
			}
			get(login)
			resp, _ = get("/login/oidc")
			if !strings.HasPrefix(resp.Header.Get("Location"), issuer.URL+oidctest.AuthorizePath+"?") {
				t.Fatalf("start: %d to %q", resp.StatusCode, resp.Header.Get("Location"))
			}
			resp, _ = get(resp.Header.Get("Location"))
			resp, body := get(resp.Header.Get("Location"))
			if resp.StatusCode != tt.status {
				t.Fatalf("callback = %d, want %d: %s", resp.StatusCode, tt.status, body)
			}

			if tt.status == http.StatusForbidden {
				if !strings.Contains(body, tt.subject) {
					t.Errorf("the page does not name the subject: %s", body)
				}
				if resp, _ := get("/"); resp.Header.Get("Location") != "/login" {
					t.Errorf("GET / = %d to %q, want signed out", resp.StatusCode, resp.Header.Get("Location"))
				}
				return
			}
			if got := resp.Header.Get("Location"); got != authorize {
				t.Fatalf("sent to %q, want the consent request", got)
			}
			if resp, body := get(authorize); resp.StatusCode != http.StatusOK ||
				!strings.Contains(body, "is asking for access to") {
				t.Errorf("consent page = %d: %s", resp.StatusCode, body)
			}
			if resp, _ := get("/"); resp.StatusCode != http.StatusOK {
				t.Errorf("GET / = %d", resp.StatusCode)
			}
		})
	}
}
