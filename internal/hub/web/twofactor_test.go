package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/totp"
)

// tfFixture is the dashboard with a secrets key, and who may sign in to it.
type tfFixture struct {
	*fixture
	server *server
}

// newTFFixture is newFixture with a second-factor-capable hub; require turns
// the hub-wide requirement on. trusted lists the proxies whose X-Forwarded-For
// the dashboard believes; none by default.
func newTFFixture(t *testing.T, require bool, trusted ...netaccess.CIDRList) *tfFixture {
	t.Helper()
	f := newFixture(t)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("read random: %v", err)
	}
	if err := f.st.UseSecretsKey(base64.StdEncoding.EncodeToString(raw)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	f.svc = hub.New(f.st, hub.Config{RequireTwoFactor: require, PublicURL: "https://hub.example.com"}, nil)
	var proxies netaccess.CIDRList
	if len(trusted) > 0 {
		proxies = trusted[0]
	}
	srv, handler, err := newServer(f.svc, "test", nil, proxies)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	f.handler = handler
	return &tfFixture{fixture: f, server: srv}
}

var secretText = regexp.MustCompile(`class="secret-text">([A-Z2-7]{32})<`)
var recoveryText = regexp.MustCompile(`<code>([0-9a-z]{4}-[0-9a-z]{4}-[0-9a-z]{4}-[0-9a-z]{4})</code>`)

// enrol takes a signed-in account through /settings/security, returning its
// secret and recovery codes.
func (f *tfFixture) enrol(t *testing.T, a account, session *http.Cookie) (string, []string) {
	t.Helper()
	rec := f.post(t, "/settings/security/two-factor/enrol", url.Values{"password": {a.password}}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("enrol = %d: %s", rec.Code, rec.Body)
	}
	m := secretText.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("no secret in the enrolment page: %s", rec.Body)
	}
	code, _ := totp.Code(m[1], totp.Step(time.Now()))
	rec = f.post(t, "/settings/security/two-factor/confirm", url.Values{"code": {code}}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm = %d: %s", rec.Code, rec.Body)
	}
	var codes []string
	for _, c := range recoveryText.FindAllStringSubmatch(rec.Body.String(), -1) {
		codes = append(codes, c[1])
	}
	if len(codes) != totp.RecoveryCodes {
		t.Fatalf("%d recovery codes on the page, want %d", len(codes), totp.RecoveryCodes)
	}
	return m[1], codes
}

func TestSecuritySetupShowsASecretOnceAndNeverCaches(t *testing.T) {
	f := newTFFixture(t, false)
	session := f.signIn(t, f.owner)

	if rec := f.get(t, "/settings/security", session); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "Members") {
		t.Fatalf("GET /settings/security = %d, want a page that lists members for an owner", rec.Code)
	}
	rec := f.post(t, "/settings/security/two-factor/enrol", url.Values{"password": {"wrong"}}, session)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("enrol with a wrong password = %d, want 401", rec.Code)
	}
	rec = f.post(t, "/settings/security/two-factor/enrol", url.Values{"password": {f.owner.password}}, session)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("enrol = %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if !strings.Contains(rec.Body.String(), `<a href="otpauth://totp/hub.example.com:owner@example.com?secret=`) {
		t.Errorf("the enrolment page lacks an otpauth href: %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "<svg") {
		t.Error("the start response has no QR code")
	}
	secret := secretText.FindStringSubmatch(rec.Body.String())[1]
	if rec := f.get(t, "/settings/security", session); strings.Contains(rec.Body.String(), secret) ||
		strings.Contains(rec.Body.String(), "<svg") {
		t.Error("the secret or its QR code is on the page when it is fetched again")
	}
	code, _ := totp.Code(secret, totp.Step(time.Now()))
	rec = f.post(t, "/settings/security/two-factor/confirm", url.Values{"code": {code}}, session)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		len(recoveryText.FindAllString(rec.Body.String(), -1)) != totp.RecoveryCodes {
		t.Fatalf("confirm = %d, %q: %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body)
	}
	if strings.Contains(rec.Body.String(), "<svg") {
		t.Error("the confirm response still has the QR code")
	}
}

func TestTwoFactorSignIn(t *testing.T) {
	f := newTFFixture(t, false)
	session := f.signIn(t, f.owner)
	secret, recovery := f.enrol(t, f.owner, session)

	login := func() *httptest.ResponseRecorder {
		return f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}})
	}
	rec := login()
	pending := cookieNamed(rec, pendingCookie)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login/two-factor" || pending == nil ||
		cookieNamed(rec, sessionCookie) != nil {
		t.Fatalf("POST /login = %d to %q, pending %v; want a redirect to the second step and no session",
			rec.Code, rec.Header().Get("Location"), pending)
	}
	if pending.Path != "/login" || pending.MaxAge != 600 || !pending.HttpOnly || pending.SameSite != http.SameSiteLaxMode {
		t.Errorf("pending cookie = %+v, want Path=/login, Max-Age 600, HttpOnly, Lax", pending)
	}
	t.Run("the pending cookie opens no page", func(t *testing.T) {
		as := &http.Cookie{Name: sessionCookie, Value: pending.Value}
		if rec := f.get(t, "/", as); rec.Code != http.StatusSeeOther {
			t.Errorf("GET / with the pending value as a session = %d, want a redirect to /login", rec.Code)
		}
		if rec := f.get(t, "/", pending); rec.Code != http.StatusSeeOther {
			t.Errorf("GET / with the pending cookie = %d, want a redirect to /login", rec.Code)
		}
		// A script's fetch under /ui/ is answered 401, never a redirect it would mistake for a page.
		for name, c := range map[string]*http.Cookie{"as the pending cookie": pending, "as a session value": as} {
			if rec := f.get(t, "/ui/stream", c); rec.Code != http.StatusUnauthorized {
				t.Errorf("GET /ui/stream with the pending value %s = %d, want 401", name, rec.Code)
			}
		}
	})
	t.Run("a wrong code is 401 and a posted email is ignored", func(t *testing.T) {
		rec := f.post(t, "/login/two-factor", url.Values{"code": {"000000"}, "email": {"other@example.com"}}, pending)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), hub.ErrCodeInvalid.Error()) {
			t.Errorf("wrong code = %d: %s", rec.Code, rec.Body)
		}
	})
	t.Run("a correct code signs in", func(t *testing.T) {
		code, _ := totp.Code(secret, totp.Step(time.Now())+1)
		rec := f.post(t, "/login/two-factor", url.Values{"code": {code}}, pending)
		got := cookieNamed(rec, sessionCookie)
		if rec.Code != http.StatusSeeOther || got == nil || got.Value == "" {
			t.Fatalf("correct code = %d, session %v", rec.Code, got)
		}
		if cleared := cookieNamed(rec, pendingCookie); cleared == nil || cleared.MaxAge >= 0 || cleared.Path != "/login" {
			t.Errorf("the pending cookie was not cleared at its own path: %+v", cleared)
		}
		if rec := f.get(t, "/", got); rec.Code != http.StatusOK {
			t.Errorf("GET / with the new session = %d", rec.Code)
		}
	})
	t.Run("a recovery code signs in once", func(t *testing.T) {
		pending := cookieNamed(login(), pendingCookie)
		rec := f.post(t, "/login/two-factor", url.Values{"code": {recovery[0]}}, pending)
		if cookieNamed(rec, sessionCookie) == nil {
			t.Fatalf("recovery code = %d: %s", rec.Code, rec.Body)
		}
		pending = cookieNamed(login(), pendingCookie)
		if rec := f.post(t, "/login/two-factor", url.Values{"code": {recovery[0]}}, pending); rec.Code != http.StatusUnauthorized {
			t.Errorf("the same recovery code again = %d, want 401", rec.Code)
		}
	})
	t.Run("without a pending sign-in the page goes to /login", func(t *testing.T) {
		if rec := f.get(t, "/login/two-factor"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("GET /login/two-factor with no cookie = %d to %q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("five wrong codes lock it and a lock answers 429", func(t *testing.T) {
		g := newTFFixture(t, false)
		s := g.signIn(t, g.member)
		sec, _ := g.enrol(t, g.member, s)
		// The wrong codes go through the service so the form's own limiter is not what stops them.
		for range 5 {
			res, err := g.svc.SignIn(context.Background(), g.member.user.Email, g.member.password, "", "")
			if err != nil {
				t.Fatalf("SignIn: %v", err)
			}
			_, _ = g.svc.SecondStep(context.Background(), res.Pending, "123450", "", "")
		}
		p := cookieNamed(g.post(t, "/login", url.Values{"email": {g.member.user.Email}, "password": {g.member.password}}), pendingCookie)
		code, _ := totp.Code(sec, totp.Step(time.Now())+1)
		rec := g.post(t, "/login/two-factor", url.Values{"code": {code}}, p)
		if rec.Code != http.StatusTooManyRequests || cookieNamed(rec, sessionCookie) != nil {
			t.Errorf("a correct code during the lock = %d, want 429 and no session", rec.Code)
		}
	})
}

// proxyPeer is the address httptest gives every request it builds; the
// limiter tests trust it, so each request's X-Forwarded-For is believed.
const proxyPeer = "192.0.2.1"

// postFrom is post with the client address a trusted proxy would report.
func (f *fixture) postFrom(t *testing.T, path string, form url.Values, addr string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", addr)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func trustedProxy(t *testing.T) netaccess.CIDRList {
	t.Helper()
	list, err := netaccess.ParseCIDRList(proxyPeer + "/32")
	if err != nil {
		t.Fatalf("ParseCIDRList: %v", err)
	}
	return list
}

// TestSecondStepLimiterCountsEachKey proves the two keys apart. Every sign-in
// attempt and every code attempt counts one against "email:<pending email>"
// and one against "ip:<client address>", ten of each per window. The case
// that must be refused is spent on one key only, so the other cannot be what
// refuses it, and the case just short of the limit is answered normally.
func TestSecondStepLimiterCountsEachKey(t *testing.T) {
	tests := []struct {
		name string
		// extra is how many more sign-ins are made after the two the owner already has
		// (the setup's and the one that opened the pending sign-in); each gets email(i) and addr(i).
		extra int
		email func(i int) string
		addr  func(i int) string
		// final is the address the code step comes from.
		final  string
		want   int
		reason string
	}{
		{
			name: "one account from eleven addresses is refused by the email key", extra: 8,
			email: func(int) string { return "owner@example.com" },
			addr:  func(i int) string { return "198.51.100." + strconv.Itoa(i+1) },
			final: "203.0.113.77", want: http.StatusTooManyRequests, reason: tooManyAttempts,
		},
		{
			name: "ten attempts on one account are still answered", extra: 7,
			email: func(int) string { return "owner@example.com" },
			addr:  func(i int) string { return "198.51.100." + strconv.Itoa(i+1) },
			final: "203.0.113.77", want: http.StatusUnauthorized, reason: hub.ErrCodeInvalid.Error(),
		},
		{
			name: "one address trying eleven accounts is refused by the address key", extra: 10,
			email: func(i int) string { return "nobody" + strconv.Itoa(i) + "@example.com" },
			addr:  func(int) string { return "203.0.113.9" },
			final: "203.0.113.9", want: http.StatusTooManyRequests, reason: tooManyAttempts,
		},
		{
			name: "ten attempts from one address are still answered", extra: 9,
			email: func(i int) string { return "nobody" + strconv.Itoa(i) + "@example.com" },
			addr:  func(int) string { return "203.0.113.9" },
			final: "203.0.113.9", want: http.StatusUnauthorized, reason: hub.ErrCodeInvalid.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newTFFixture(t, false, trustedProxy(t))
			session := f.signIn(t, f.owner)
			f.enrol(t, f.owner, session)
			// The pending sign-in comes from an address no case reuses.
			pending := cookieNamed(f.postFrom(t, "/login", url.Values{
				"email": {f.owner.user.Email}, "password": {f.owner.password}}, "192.0.2.200"), pendingCookie)
			if pending == nil {
				t.Fatal("no pending sign-in after a right password")
			}
			for i := range tt.extra {
				f.postFrom(t, "/login", url.Values{"email": {tt.email(i)}, "password": {f.owner.password}}, tt.addr(i))
			}
			rec := f.postFrom(t, "/login/two-factor", url.Values{"code": {"000000"}}, tt.final, pending)
			if rec.Code != tt.want || !strings.Contains(rec.Body.String(), tt.reason) {
				t.Errorf("code step = %d, want %d with %q: %s", rec.Code, tt.want, tt.reason, rec.Body)
			}
		})
	}
}

// TestSecondStepCountsThePendingEmailNotTheFormsOne posts another account's
// email with the code: that account's own sign-ins must be answered as if
// nothing had happened.
func TestSecondStepCountsThePendingEmailNotTheFormsOne(t *testing.T) {
	f := newTFFixture(t, false, trustedProxy(t))
	session := f.signIn(t, f.owner)
	f.enrol(t, f.owner, session)
	pending := cookieNamed(f.postFrom(t, "/login", url.Values{
		"email": {f.owner.user.Email}, "password": {f.owner.password}}, "192.0.2.200"), pendingCookie)
	for i := range 4 { // a fifth wrong code would end the pending sign-in
		rec := f.postFrom(t, "/login/two-factor",
			url.Values{"code": {"000000"}, "email": {f.member.user.Email}}, "198.51.100."+strconv.Itoa(i+1), pending)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d = %d, want 401", i, rec.Code)
		}
	}
	for i := range loginRateLimit {
		rec := f.postFrom(t, "/login", url.Values{
			"email": {f.member.user.Email}, "password": {f.member.password}}, "203.0.113."+strconv.Itoa(i+1))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("member sign-in %d = %d, want 303: the posted email was counted against them", i+1, rec.Code)
		}
	}
	// The budget is the member's own and is now spent, which shows it was the thing being counted.
	rec := f.postFrom(t, "/login", url.Values{"email": {f.member.user.Email}, "password": {f.member.password}}, "203.0.113.99")
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("the eleventh member sign-in = %d, want 429", rec.Code)
	}
}

func TestRequirementHoldsSignInAtEnrolment(t *testing.T) {
	f := newTFFixture(t, true)
	rec := f.post(t, "/login", url.Values{"email": {f.member.user.Email}, "password": {f.member.password}})
	pending := cookieNamed(rec, pendingCookie)
	if rec.Header().Get("Location") != "/login/two-factor/enrol" || pending == nil || cookieNamed(rec, sessionCookie) != nil {
		t.Fatalf("POST /login = %d to %q; want the enrolment page and no session", rec.Code, rec.Header().Get("Location"))
	}
	rec = f.post(t, "/login/two-factor/enrol", url.Values{}, pending)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("enrol start = %d, %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if !strings.Contains(rec.Body.String(), "<svg") {
		t.Error("the forced enrolment's start response has no QR code")
	}
	secret := secretText.FindStringSubmatch(rec.Body.String())[1]
	code, _ := totp.Code(secret, totp.Step(time.Now()))
	rec = f.post(t, "/login/two-factor/enrol/confirm", url.Values{"code": {code}}, pending)
	session := cookieNamed(rec, sessionCookie)
	if rec.Code != http.StatusOK || session == nil || len(recoveryText.FindAllString(rec.Body.String(), -1)) != totp.RecoveryCodes {
		t.Fatalf("confirm = %d, session %v: %s", rec.Code, session, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "<svg") {
		t.Error("the forced enrolment's confirm response still has the QR code")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("the recovery codes were served cacheable")
	}
	if rec := f.get(t, "/", session); rec.Code != http.StatusOK {
		t.Errorf("GET / after enrolling = %d", rec.Code)
	}
	t.Run("disable is refused under the requirement", func(t *testing.T) {
		next, _ := totp.Code(secret, totp.Step(time.Now())+1)
		rec := f.post(t, "/settings/security/two-factor/disable",
			url.Values{"password": {f.member.password}, "code": {next}}, session)
		if rec.Code != http.StatusForbidden {
			t.Errorf("disable = %d, want 403", rec.Code)
		}
	})
	t.Run("a token still works with no second factor", func(t *testing.T) {
		g := newTFFixture(t, true)
		_, secret, err := g.st.Org(g.orgID).CreateToken(context.Background(), "ci", []model.Scope{model.ScopeRead}, time.Time{}, "")
		if err != nil {
			t.Fatalf("CreateToken: %v", err)
		}
		if _, err := g.svc.AuthenticateToken(context.Background(), secret); err != nil {
			t.Errorf("a token was refused under the requirement: %v", err)
		}
	})
}

func TestSecurityWritesShareOneBudget(t *testing.T) {
	f := newTFFixture(t, false)
	session := f.signIn(t, f.owner)
	for i := range loginRateLimit {
		path := []string{"/settings/security/two-factor/enrol", "/settings/security/recovery-codes"}[i%2]
		rec := f.post(t, path, url.Values{"password": {"wrong"}, "code": {"000000"}}, session)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("attempt %d was refused early", i+1)
		}
	}
	rec := f.post(t, "/settings/security/two-factor/disable",
		url.Values{"password": {f.owner.password}, "code": {"000000"}}, session)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("an eleventh write across routes = %d, want 429", rec.Code)
	}
}

func TestReplaceSignsOutEverywhere(t *testing.T) {
	f := newTFFixture(t, false)
	session := f.signIn(t, f.owner)
	secret, _ := f.enrol(t, f.owner, session)
	code, _ := totp.Code(secret, totp.Step(time.Now())+1)
	rec := f.post(t, "/settings/security/two-factor/replace",
		url.Values{"password": {f.owner.password}, "code": {code}}, session)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("replace = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if c := cookieNamed(rec, sessionCookie); c == nil || c.MaxAge >= 0 {
		t.Errorf("the session cookie was not cleared: %+v", c)
	}
	if rec := f.get(t, "/", session); rec.Code != http.StatusSeeOther {
		t.Errorf("the old session still works: %d", rec.Code)
	}
}

func TestResetMemberRoute(t *testing.T) {
	f := newTFFixture(t, false)
	memberSession := f.signIn(t, f.member)
	f.enrol(t, f.member, memberSession)
	ownerSession := f.signIn(t, f.owner)
	path := func(id string) string { return "/settings/security/members/" + id + "/reset-two-factor" }

	// member belongs to two organizations, so an owner of one gets the operator sentence.
	rec := f.post(t, path(f.member.user.ID), url.Values{}, ownerSession)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), hub.ErrResetByOperator.Error()) {
		t.Errorf("reset of a two-organization member = %d: %s", rec.Code, rec.Body)
	}
	admin := f.post(t, path(f.admin.user.ID), url.Values{}, ownerSession)
	if admin.Code != http.StatusNotFound {
		t.Errorf("reset of a non-member = %d, want 404", admin.Code)
	}
	if rec := f.post(t, path(f.owner.user.ID), url.Values{}, ownerSession); rec.Code != http.StatusBadRequest {
		t.Errorf("reset of oneself = %d, want 400", rec.Code)
	}
	opSession := f.signIn(t, f.operator)
	if rec := f.post(t, path(f.owner.user.ID), url.Values{}, opSession); rec.Code != http.StatusForbidden {
		t.Errorf("reset by a non-owner = %d, want 403", rec.Code)
	}
	// An owner resets someone in only this organization.
	solo := f.newAccount(t, "solo@example.com", false, map[string]model.Role{f.orgID: model.RoleViewer})
	soloSession := f.signIn(t, solo)
	f.enrol(t, solo, soloSession)
	rec = f.post(t, path(solo.user.ID), url.Values{}, ownerSession)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings/security" {
		t.Fatalf("reset of a single-organization member = %d: %s", rec.Code, rec.Body)
	}
	if rec := f.get(t, "/", soloSession); rec.Code != http.StatusSeeOther {
		t.Errorf("the reset member's session still works: %d", rec.Code)
	}
}

// TestRoutesAreAllGated walks every route registered on the dashboard, so a new
// route under the security or second-step paths cannot be added unguarded.
func TestRoutesAreAllGated(t *testing.T) {
	f := newTFFixture(t, false)
	open := map[string]bool{
		"GET /login/two-factor": true, "POST /login/two-factor": true, "GET /login/two-factor/enrol": true,
		"POST /login/two-factor/enrol": true, "POST /login/two-factor/enrol/confirm": true,
	}
	var seenSecurity, seenSecond int
	for _, pattern := range f.server.patterns {
		switch {
		case strings.Contains(pattern, " /settings/security"):
			seenSecurity++
			path := strings.NewReplacer("{user}", "x").Replace(strings.SplitN(pattern, " ", 2)[1])
			req := httptest.NewRequest(strings.SplitN(pattern, " ", 2)[0], path, nil)
			rec := httptest.NewRecorder()
			f.handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
				t.Errorf("%s with no session = %d to %q, want a redirect to /login", pattern, rec.Code, rec.Header().Get("Location"))
			}
		case strings.Contains(pattern, " /login/two-factor"):
			seenSecond++
			if !open[pattern] {
				t.Errorf("unexpected second-step route %q", pattern)
			}
		}
	}
	if seenSecurity != 7 || seenSecond != 5 {
		t.Errorf("saw %d security and %d second-step routes, want 7 and 5", seenSecurity, seenSecond)
	}
}

// TestEnrolmentPageWorksWithoutAQRCode guards the QR seam's only contract: when
// no code can be drawn the page still shows the secret as text and the link.
func TestEnrolmentPageWorksWithoutAQRCode(t *testing.T) {
	draw := drawQR
	drawQR = func(string) (template.HTML, bool) { return "", false }
	t.Cleanup(func() { drawQR = draw })
	f := newTFFixture(t, false)
	session := f.signIn(t, f.owner)
	rec := f.post(t, "/settings/security/two-factor/enrol", url.Values{"password": {f.owner.password}}, session)
	if !secretText.MatchString(rec.Body.String()) {
		t.Error("the secret is not shown as text")
	}
	if strings.Contains(rec.Body.String(), "<svg") {
		t.Error("an SVG is on the page though none could be drawn")
	}
}

// TestResetRefusalsShareOneBody: a member of two organizations and the platform
// operator holding a membership are both answered 409 with the same bytes, so
// the owner cannot tell which applied. Neither loses their second factor.
func TestResetRefusalsShareOneBody(t *testing.T) {
	f := newTFFixture(t, false)
	operator := f.newAccount(t, "operator-member@example.com", true, map[string]model.Role{f.orgID: model.RoleViewer})
	operatorSession := f.signIn(t, operator)
	f.enrol(t, operator, operatorSession)
	memberSession := f.signIn(t, f.member)
	f.enrol(t, f.member, memberSession)
	ownerSession := f.signIn(t, f.owner)

	tests := []struct {
		name   string
		target account
	}{
		{"a member of another organization too", f.member},
		{"the platform operator with a membership", operator},
	}
	var bodies []string
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.post(t, "/settings/security/members/"+tt.target.user.ID+"/reset-two-factor", url.Values{}, ownerSession)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), hub.ErrResetByOperator.Error()) {
				t.Fatalf("reset = %d: %s", rec.Code, rec.Body)
			}
			bodies = append(bodies, rec.Body.String()+"|"+rec.Header().Get("Content-Type"))
			if tf, err := f.st.TwoFactorOf(context.Background(), tt.target.user.ID); err != nil || !tf.Enabled {
				t.Errorf("second factor after the refusal = %+v, %v; want it left enabled", tf, err)
			}
		})
	}
	if len(bodies) == 2 && bodies[0] != bodies[1] {
		t.Errorf("the two 409 answers differ:\n%q\n%q", bodies[0], bodies[1])
	}
}

// TestResetOfAMemberWithNoSecondFactorWritesNothing is the table's 303 row
// that is not a reset.
func TestResetOfAMemberWithNoSecondFactorWritesNothing(t *testing.T) {
	f := newTFFixture(t, false)
	bare := f.newAccount(t, "bare@example.com", false, map[string]model.Role{f.orgID: model.RoleViewer})
	ownerSession := f.signIn(t, f.owner)
	rec := f.post(t, "/settings/security/members/"+bare.user.ID+"/reset-two-factor", url.Values{}, ownerSession)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings/security" {
		t.Fatalf("reset = %d to %q, want 303 to /settings/security", rec.Code, rec.Header().Get("Location"))
	}
	events, err := f.org.Events(context.Background(), store.EventFilter{})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	for _, e := range events {
		if strings.Contains(e.Message, "second factor reset") {
			t.Errorf("an event was written for a reset that did nothing: %+v", e)
		}
	}
}

// TestOnlyAnOwnerSeesTheMemberList walks every kind of viewer: the list names
// the organization's members for an owner, and for nobody else.
func TestOnlyAnOwnerSeesTheMemberList(t *testing.T) {
	f := newTFFixture(t, false)
	colleague := f.newAccount(t, "colleague@example.com", false, map[string]model.Role{f.orgID: model.RoleViewer})
	adminRole := f.newAccount(t, "admin-role@example.com", false, map[string]model.Role{f.orgID: model.RoleAdmin})
	operatorOwner := f.newAccount(t, "operator-owner@example.com", true, map[string]model.Role{f.orgID: model.RoleOwner})
	tests := []struct {
		name string
		who  account
		list bool
	}{
		{"an owner", f.owner, true},
		{"an admin", adminRole, false},
		{"an operator", f.operator, false},
		{"a viewer", colleague, false},
		{"the platform operator who owns the organization", operatorOwner, false},
		{"the platform operator with no organization", f.admin, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.get(t, "/settings/security", f.signIn(t, tt.who))
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /settings/security = %d", rec.Code)
			}
			if got := strings.Contains(body, "<h2>Members</h2>"); got != tt.list {
				t.Errorf("member list shown = %v, want %v", got, tt.list)
			}
			if got := strings.Contains(body, "operator@example.com"); got != tt.list && tt.who.user.Email != "operator@example.com" {
				t.Errorf("another member's email shown = %v, want %v", got, tt.list)
			}
		})
	}
}

// TestQRCodeIsCappedBySheet guards the one rule that keeps the enrolment QR
// code from filling a wide column: the markup carries the class and the
// served stylesheet gives it a width cap.
func TestQRCodeIsCappedBySheet(t *testing.T) {
	f := newTFFixture(t, false)
	session := f.signIn(t, f.owner)
	rec := f.post(t, "/settings/security/two-factor/enrol", url.Values{"password": {f.owner.password}}, session)
	if !strings.Contains(rec.Body.String(), `<div class="qr"`) {
		t.Fatalf("the QR code is not wrapped in the qr class: %s", rec.Body)
	}
	css := f.get(t, "/static/app.css").Body.String()
	rule := regexp.MustCompile(`(?m)^\.qr svg \{[^}]*max-width: 16rem;`)
	if !rule.MatchString(css) {
		t.Error("app.css has no `.qr svg` rule capping the width at 16rem")
	}
}

// TestResetButtonAsksFirst: ending someone's sessions and clearing their
// second factor is not undone by clicking again.
func TestResetButtonAsksFirst(t *testing.T) {
	f := newTFFixture(t, false)
	bare := f.newAccount(t, "bare'one@example.com", false, map[string]model.Role{f.orgID: model.RoleViewer})
	f.enrol(t, bare, f.signIn(t, bare))
	session := f.signIn(t, f.owner)
	body := f.get(t, "/settings/security", session).Body.String()
	i := strings.Index(body, "/members/"+bare.user.ID+"/reset-two-factor")
	if i < 0 {
		t.Fatalf("no reset form for the member: %s", body)
	}
	form := body[i : i+strings.Index(body[i:], "</form>")]
	if !strings.Contains(form, `onsubmit="return confirm(`) || !strings.Contains(form, "bare") {
		t.Errorf("the reset form does not confirm with the member's email: %s", form)
	}
	if strings.Contains(form, "'one@") {
		t.Errorf("the email is not escaped inside the confirm string: %s", form)
	}
}
