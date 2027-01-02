package web

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/oidc/oidctest"
)

const signOnLink = `<a href="/login/oidc">Sign in with single sign-on</a>`

type ssoFixture struct {
	*fixture
	iss *oidctest.Issuer
}

// newSSOFixture is a hub that requires a second factor and signs the owner, who has none, in through a test issuer;
// the subject "sub-ghost" is pinned to an address no user has.
func newSSOFixture(t *testing.T) *ssoFixture {
	t.Helper()
	f := newFixture(t)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random: %v", err)
	}
	if err := f.st.UseSecretsKey(base64.StdEncoding.EncodeToString(raw)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	iss := oidctest.New(t)
	iss.SignInAs("sub-owner", "")
	f.svc = hub.New(f.st, hub.Config{
		RequireTwoFactor: true, PublicURL: "https://hub.example.com", OAuthResource: "https://hub.example.com/mcp",
		SingleSignOn: &hub.SingleSignOn{Issuer: iss.URL, ClientID: iss.ClientID, ClientSecret: iss.ClientSecret,
			Subjects: map[string]string{"sub-owner": f.owner.user.Email, "sub-ghost": "ghost@example.com"},
			Client:   iss.Client()},
	}, nil)
	handler, err := New(f.svc, "test", nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f.handler = handler
	return &ssoFixture{fixture: f, iss: iss}
}

// start begins an attempt and returns its cookie and the callback the issuer sends the browser to.
func (f *ssoFixture) start(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	rec := f.get(t, "/login/oidc")
	cookie := cookieNamed(rec, attemptCookie)
	if rec.Code != http.StatusSeeOther || cookie == nil {
		t.Fatalf("GET /login/oidc = %d: %s", rec.Code, rec.Body)
	}
	back, err := url.Parse(f.iss.Authorize(t, f.iss.Client(), rec.Header().Get("Location")))
	if err != nil {
		t.Fatal(err)
	}
	return cookie, back.RequestURI()
}

func (f *ssoFixture) signInThrough(t *testing.T, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	cookie, callback := f.start(t)
	return f.get(t, callback, append(cookies, cookie)...)
}

func TestSingleSignOnOffServesNothing(t *testing.T) {
	f := newFixture(t)
	if rec := f.get(t, "/login"); strings.Contains(rec.Body.String(), "/login/oidc") {
		t.Error("the sign-in page links to single sign-on")
	}
	for _, path := range []string{"/login/oidc", "/login/oidc/callback"} {
		t.Run(path, func(t *testing.T) {
			if rec := f.get(t, path); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
		})
	}
}

func TestSingleSignOnStart(t *testing.T) {
	f := newSSOFixture(t)
	if rec := f.get(t, "/login"); !strings.Contains(rec.Body.String(), signOnLink) {
		t.Errorf("the sign-in page lacks the link: %s", rec.Body)
	}
	for _, tt := range []struct {
		name, proto string
		secure      bool
	}{
		{name: "in clear"},
		{name: "behind TLS", proto: "https", secure: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/login/oidc", nil)
			req.Header.Set("X-Forwarded-Proto", tt.proto)
			rec := httptest.NewRecorder()
			f.handler.ServeHTTP(rec, req)
			to, err := url.Parse(rec.Header().Get("Location"))
			if rec.Code != http.StatusSeeOther || err != nil || !strings.HasPrefix(to.String(), f.iss.URL+"/authorize?") {
				t.Fatalf("GET /login/oidc = %d to %q", rec.Code, to)
			}
			q := to.Query()
			for name, want := range map[string]string{"client_id": f.iss.ClientID, "scope": "openid email",
				"redirect_uri": "https://hub.example.com/login/oidc/callback", "code_challenge_method": "S256"} {
				if q.Get(name) != want {
					t.Errorf("%s = %q, want %q", name, q.Get(name), want)
				}
			}
			c := cookieNamed(rec, attemptCookie)
			if c == nil || c.Name != "machinator_oidc" || c.Path != "/login/oidc" || c.MaxAge != 600 || !c.HttpOnly ||
				c.SameSite != http.SameSiteLaxMode || c.Secure != tt.secure {
				t.Fatalf("cookie = %+v", c)
			}
			parts := strings.Split(c.Value, ".")
			if len(parts) != 4 || parts[0] != "v1" || parts[1] != q.Get("state") || parts[2] != q.Get("nonce") {
				t.Errorf("the cookie does not hold the attempt that was sent")
			}
		})
	}
}

func TestSingleSignOnOpensASession(t *testing.T) {
	const consent = "/oauth/authorize?client_id=x&state=y"
	next := func(v string) *http.Cookie {
		return preference(nextCookie, base64.RawURLEncoding.EncodeToString([]byte(v)))
	}
	for _, tt := range []struct {
		name, to string
		cookies  []*http.Cookie
	}{
		{name: "to the fleet", to: "/"},
		{name: "back to the consent page", to: consent, cookies: []*http.Cookie{next(consent)}},
		{name: "not off the hub", to: "/", cookies: []*http.Cookie{next("https://elsewhere.example/")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newSSOFixture(t)
			rec := f.signInThrough(t, tt.cookies...)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != tt.to {
				t.Fatalf("callback = %d to %q, want %q: %s", rec.Code, rec.Header().Get("Location"), tt.to, rec.Body)
			}
			if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Errorf("headers = %v", rec.Header())
			}
			for _, name := range []string{attemptCookie, pendingCookie} {
				if c := cookieNamed(rec, name); c == nil || c.MaxAge >= 0 {
					t.Errorf("%s is not cleared: %+v", name, c)
				}
			}
			if len(tt.cookies) > 0 {
				if c := cookieNamed(rec, nextCookie); c == nil || c.MaxAge >= 0 {
					t.Errorf("the return address is not cleared: %+v", c)
				}
			}
			session := cookieNamed(rec, sessionCookie)
			if session == nil || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode ||
				session.MaxAge != int(hub.SessionTTL.Seconds()) {
				t.Fatalf("session cookie = %+v", session)
			}
			if rec := f.get(t, "/", session); rec.Code != http.StatusOK {
				t.Errorf("GET / = %d: the requirement held the session back", rec.Code)
			}
		})
	}
}

func TestSingleSignOnRefusals(t *testing.T) {
	const retry = "that sign-in could not be completed; try again"
	tests := []struct {
		name   string
		cookie func(*http.Cookie) *http.Cookie // nil keeps it
		path   func(string) string
		bend   func(*oidctest.Issuer)
		status int
		body   string
	}{
		{name: "no cookie", cookie: func(*http.Cookie) *http.Cookie { return preference("other", "x") },
			status: 400, body: retry},
		{name: "a malformed cookie", cookie: func(*http.Cookie) *http.Cookie { return preference(attemptCookie, "v1.a") },
			status: 400, body: retry},
		{name: "a wrong state", path: func(p string) string { return p + "x" }, status: 400, body: retry},
		{name: "a provider error", path: func(p string) string { return p + "&error=access_denied" },
			status: 400, body: retry},
		{name: "a refused code", path: func(p string) string { return strings.Replace(p, "code=", "code=x", 1) },
			status: 400, body: retry},
		{name: "an unknown subject", bend: func(i *oidctest.Issuer) { i.SignInAs("<b>", "") }, status: 403,
			body: "This hub does not know this identity. Give the operator this subject: &lt;b&gt;"},
		{name: "no account", bend: func(i *oidctest.Issuer) { i.SignInAs("sub-ghost", "") }, status: 403,
			body: "no account for that address"},
		{name: "the issuer down", bend: func(i *oidctest.Issuer) {
			i.Respond(oidctest.TokenPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) })
		}, status: 503, body: "single sign-on is unavailable; sign in with your password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSSOFixture(t)
			if tt.bend != nil {
				tt.bend(f.iss)
			}
			cookie, callback := f.start(t)
			if tt.cookie != nil {
				cookie = tt.cookie(cookie)
			}
			if tt.path != nil {
				callback = tt.path(callback)
			}
			rec := f.get(t, callback, cookie)
			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.body) {
				t.Fatalf("callback = %d, want %d with %q: %s", rec.Code, tt.status, tt.body, rec.Body)
			}
			if c := cookieNamed(rec, attemptCookie); c == nil || c.MaxAge >= 0 {
				t.Errorf("the attempt cookie is not cleared: %+v", c)
			}
			if c := cookieNamed(rec, sessionCookie); c != nil {
				t.Errorf("a session cookie was set: %+v", c)
			}
		})
	}
}

func TestSingleSignOnIssuerUnreachableAtStart(t *testing.T) {
	f := newSSOFixture(t)
	f.iss.Down(true)
	rec := f.get(t, "/login/oidc")
	if rec.Code != http.StatusServiceUnavailable || cookieNamed(rec, attemptCookie) != nil ||
		!strings.Contains(rec.Body.String(), "single sign-on is unavailable; sign in with your password") {
		t.Fatalf("GET /login/oidc = %d: %s", rec.Code, rec.Body)
	}
}

func TestSingleSignOnLimits(t *testing.T) {
	f := newSSOFixture(t)
	for range 11 {
		f.post(t, "/login", url.Values{"email": {"nobody@example.com"}, "password": {"wrong"}})
	}
	// Callbacks with no attempt are a stranger's to send, and are not counted.
	for range 11 {
		if rec := f.get(t, "/login/oidc/callback?state=x&code=y"); rec.Code != http.StatusBadRequest {
			t.Fatalf("a callback with no attempt = %d, want 400", rec.Code)
		}
	}
	cookie, callback := f.start(t)
	wrong := callback + "x"
	for range 11 {
		f.get(t, wrong, cookie)
	}
	for i := range 10 {
		if rec := f.get(t, callback+"&error=access_denied", cookie); rec.Code != http.StatusBadRequest {
			t.Fatalf("callback %d = %d, want 400", i+1, rec.Code)
		}
	}
	asked := f.iss.Hits(oidctest.TokenPath)
	rec := f.get(t, callback, cookie)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), tooManyAttempts) ||
		cookieNamed(rec, sessionCookie) != nil {
		t.Errorf("the eleventh callback = %d: %s", rec.Code, rec.Body)
	}
	if got := f.iss.Hits(oidctest.TokenPath); got != asked {
		t.Error("the eleventh callback reached the issuer")
	}
	discovered := f.iss.Hits(oidctest.DiscoveryPath)
	for i := range 11 {
		if rec := f.get(t, "/login/oidc"); rec.Code != http.StatusSeeOther {
			t.Fatalf("start %d = %d, want 303", i+2, rec.Code)
		}
	}
	if got := f.iss.Hits(oidctest.DiscoveryPath); got != discovered {
		t.Errorf("the starts asked the issuer %d times, want none", got-discovered)
	}
	if rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}}); rec.Code !=
		http.StatusTooManyRequests {
		t.Errorf("/login's own window = %d, want it still closed", rec.Code)
	}
}

func TestAPinnedPersonsPasswordIsNotExempt(t *testing.T) {
	f := newSSOFixture(t)
	rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}})
	if rec.Header().Get("Location") != "/login/two-factor/enrol" || cookieNamed(rec, sessionCookie) != nil {
		t.Errorf("POST /login = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
}
