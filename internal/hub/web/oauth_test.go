package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const (
	testIssuer    = "https://hub.example.test"
	testChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
)

func newOAuthFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixture(t, func(c *hub.Config) {
		c.PublicURL, c.OAuthResource = testIssuer, testIssuer+"/mcp"
	})
}

func (f *fixture) registerClient(t *testing.T, name, redirect string) model.OAuthClient {
	t.Helper()
	c, err := f.svc.RegisterOAuthClient(context.Background(), name, []string{redirect})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func authorizeValues(c model.OAuthClient, redirect string) url.Values {
	return url.Values{"client_id": {c.ID}, "redirect_uri": {redirect}, "response_type": {"code"},
		"code_challenge": {testChallenge}, "code_challenge_method": {"S256"}, "scope": {"read act"},
		"resource": {testIssuer + "/mcp"}, "state": {"st-1"}}
}

func authorizeURI(v url.Values) string { return oauth.AuthorizePath + "?" + v.Encode() }

func h1Of(body string) string {
	m := regexp.MustCompile(`(?s)<h1>(.*?)</h1>`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

func TestConsentPage(t *testing.T) {
	f := newOAuthFixture(t)
	client := f.registerClient(t, "Assistant", "https://app.example/cb")
	owner := f.signIn(t, f.owner)

	t.Run("a visitor with no session is sent to sign in with the whole request", func(t *testing.T) {
		uri := authorizeURI(authorizeValues(client, "https://app.example/cb"))
		rec := f.get(t, uri)
		want := "/login?next=" + url.QueryEscape(uri)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Fatalf("%d to %q, want %q", rec.Code, rec.Header().Get("Location"), want)
		}
		login := f.get(t, rec.Header().Get("Location"))
		next := cookieNamed(login, nextCookie)
		if next == nil {
			t.Fatal("no return address kept")
		}
		back := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}}, next)
		if back.Header().Get("Location") != uri {
			t.Errorf("returned to %q, want %q", back.Header().Get("Location"), uri)
		}
	})

	t.Run("a long redirect uri and state survive the sign-in byte for byte", func(t *testing.T) {
		long := "https://app.example/" + strings.Repeat("p", 512-len("https://app.example/"))
		c := f.registerClient(t, "Long", long)
		v := authorizeValues(c, long)
		v.Set("state", strings.Repeat("s", 512))
		uri := authorizeURI(v)
		rec := f.get(t, uri)
		login := f.get(t, rec.Header().Get("Location"))
		back := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}},
			cookieNamed(login, nextCookie))
		if back.Header().Get("Location") != uri {
			t.Fatal("the request changed on the way through sign-in")
		}
		page := f.get(t, back.Header().Get("Location"), cookieNamed(back, sessionCookie))
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), strings.Repeat("s", 512)) {
			t.Errorf("consent page = %d", page.Code)
		}
	})

	padded := func(total int) string {
		v := authorizeValues(client, "https://app.example/cb")
		v.Del("state")
		base := oauth.AuthorizePath + "?" + v.Encode() + "&state="
		return base + strings.Repeat("a", total-len(base))
	}
	t.Run("2801 bytes is refused with and without a session, redirecting nowhere", func(t *testing.T) {
		for name, cookies := range map[string][]*http.Cookie{"no session": nil, "live session": {owner}} {
			rec := f.get(t, padded(2801), cookies...)
			if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" ||
				!strings.Contains(rec.Body.String(), "too long") {
				t.Errorf("%s: %d, Location %q", name, rec.Code, rec.Header().Get("Location"))
			}
		}
	})
	t.Run("2800 bytes is kept through /login and comes back whole", func(t *testing.T) {
		uri := padded(2800)
		rec := f.get(t, uri)
		if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=") {
			t.Fatalf("no session: %d to %q", rec.Code, rec.Header().Get("Location"))
		}
		login := f.get(t, rec.Header().Get("Location"))
		next := cookieNamed(login, nextCookie)
		if next == nil {
			t.Fatal("the return address was dropped")
		}
		back := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}}, next)
		if back.Header().Get("Location") != uri {
			t.Error("the request did not come back whole")
		}
		if f.get(t, uri, owner).Code != http.StatusOK {
			t.Error("a live session at 2800 bytes is refused")
		}
	})

	t.Run("an unknown client and an unregistered redirect uri are shown, never redirected", func(t *testing.T) {
		unknown := authorizeValues(client, "https://app.example/cb")
		unknown.Set("client_id", "nope")
		other := authorizeValues(client, "https://evil.example/cb")
		for name, v := range map[string]url.Values{"unknown client": unknown, "other redirect": other} {
			rec := f.get(t, authorizeURI(v), owner)
			if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
				t.Errorf("%s: %d, Location %q", name, rec.Code, rec.Header().Get("Location"))
			}
		}
	})

	t.Run("the heading names where the grant goes, and the client's name stays outside it", func(t *testing.T) {
		evil := f.registerClient(t, "GitHub", "https://evil.example/cb")
		rec := f.get(t, authorizeURI(authorizeValues(evil, "https://evil.example/cb")), owner)
		body := rec.Body.String()
		if rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Error("the page can be framed")
		}
		if h := h1Of(body); !strings.Contains(h, "evil.example") || strings.Contains(h, "GitHub") {
			t.Errorf("h1 = %q", h)
		}
		if !strings.Contains(body, `It calls itself "GitHub"`) {
			t.Error("the client's own name is not shown as such")
		}
		loop := f.registerClient(t, "Local", "http://127.0.0.1:7777/cb")
		body = f.get(t, authorizeURI(authorizeValues(loop, "http://127.0.0.1:7777/cb")), owner).Body.String()
		if h := h1Of(body); !strings.Contains(h, "an application on this computer (port 7777)") {
			t.Errorf("loopback h1 = %q", h)
		}
	})

	t.Run("a viewer is told act is not theirs to give", func(t *testing.T) {
		viewer := f.signIn(t, f.member)
		body := f.get(t, authorizeURI(authorizeValues(client, "https://app.example/cb")), viewer).Body.String()
		if !strings.Contains(body, "not yours to give") {
			t.Errorf("no word about act:\n%s", body)
		}
	})

	t.Run("the platform operator with no membership is told there is no organization", func(t *testing.T) {
		rec := f.get(t, authorizeURI(authorizeValues(client, "https://app.example/cb")), f.signIn(t, f.admin))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "belong to no organization") {
			t.Errorf("%d: %s", rec.Code, rec.Body)
		}
	})
}

func TestConsentDecision(t *testing.T) {
	f := newOAuthFixture(t)
	client := f.registerClient(t, "Assistant", "https://app.example/cb")
	owner := f.signIn(t, f.owner)
	form := func(decision string) url.Values {
		v := authorizeValues(client, "https://app.example/cb")
		v.Set("decision", decision)
		return v
	}

	t.Run("approving redirects to the registered uri with a code and the state unchanged", func(t *testing.T) {
		rec := f.post(t, oauth.AuthorizePath, form("approve"), owner)
		u, err := url.Parse(rec.Header().Get("Location"))
		if rec.Code != http.StatusSeeOther || err != nil || u.Host != "app.example" || u.Path != "/cb" ||
			u.Query().Get("state") != "st-1" || len(u.Query().Get("code")) != 64 {
			t.Fatalf("%d to %q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("refusing redirects with access_denied and the state", func(t *testing.T) {
		rec := f.post(t, oauth.AuthorizePath, form("deny"), owner)
		u, _ := url.Parse(rec.Header().Get("Location"))
		if rec.Code != http.StatusSeeOther || u.Query().Get("error") != "access_denied" ||
			u.Query().Get("state") != "st-1" || u.Query().Get("code") != "" {
			t.Fatalf("%d to %q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("a POST that changes the redirect uri is refused, approve or deny", func(t *testing.T) {
		for _, decision := range []string{"approve", "deny"} {
			v := form(decision)
			v.Set("redirect_uri", "https://evil.example/cb")
			rec := f.post(t, oauth.AuthorizePath, v, owner)
			if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
				t.Errorf("%s: %d to %q", decision, rec.Code, rec.Header().Get("Location"))
			}
		}
	})
	t.Run("a visitor with no session is sent to sign in", func(t *testing.T) {
		rec := f.post(t, oauth.AuthorizePath, form("approve"))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("%d to %q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("a viewer who approves a request for act gets read alone", func(t *testing.T) {
		rec := f.post(t, oauth.AuthorizePath, form("approve"), f.signIn(t, f.member))
		u, _ := url.Parse(rec.Header().Get("Location"))
		tokens, err := f.svc.ExchangeOAuthCode(context.Background(), hub.OAuthTokenRequest{
			Code: u.Query().Get("code"), CodeVerifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", ClientID: client.ID,
			RedirectURI: "https://app.example/cb", Resource: testIssuer + "/mcp",
		})
		if err != nil || tokens.Scope != "read" {
			t.Errorf("scope = %q, %v", tokens.Scope, err)
		}
	})
}

func TestOAuthPagesAreAbsentWithoutAPublicURL(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{oauth.AuthorizePath + "?client_id=x", "/settings/tokens"} {
		sessions := map[string][]*http.Cookie{"no session": nil, "signed in": {f.signIn(t, f.owner)}}
		if path == "/settings/tokens" {
			delete(sessions, "no session")
		}
		for name, cookies := range sessions {
			if rec := f.get(t, path, cookies...); rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", path, name, rec.Code)
			}
		}
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, oauth.AuthorizePath, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST = %d, want 404", rec.Code)
	}
}
