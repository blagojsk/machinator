package web

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/totp"
)

func (f *fixture) invite(t *testing.T, email string) string {
	t.Helper()
	_, secret, _, err := f.svc.CreateInvitationAs(context.Background(), f.orgID, "test", email, model.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestInvitePage(t *testing.T) {
	f := newFixture(t)
	t.Run("the offer names the organization, the email and the role, and keeps itself private", func(t *testing.T) {
		secret := f.invite(t, "fresh@example.com")
		rec := f.get(t, "/invite/"+secret)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "fresh@example.com") || !strings.Contains(body, "viewer") {
			t.Fatalf("status %d body %s", rec.Code, body)
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("headers = %v", rec.Header())
		}
	})
	t.Run("a new person sets a password and is signed in", func(t *testing.T) {
		secret := f.invite(t, "new@example.com")
		rec := f.post(t, "/invite/"+secret, url.Values{"name": {"New"}, "password": {"correct horse battery"}})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" || cookieNamed(rec, sessionCookie) == nil {
			t.Fatalf("status %d location %q", rec.Code, rec.Header().Get("Location"))
		}
		if f.get(t, "/invite/"+secret).Code != http.StatusNotFound {
			t.Error("the used link still answers")
		}
	})
	t.Run("a short password is refused and the link stays", func(t *testing.T) {
		secret := f.invite(t, "short@example.com")
		rec := f.post(t, "/invite/"+secret, url.Values{"name": {"S"}, "password": {"short"}})
		if rec.Code != http.StatusBadRequest || f.get(t, "/invite/"+secret).Code != http.StatusOK {
			t.Errorf("status %d", rec.Code)
		}
	})
	t.Run("a known email is sent to sign in, and a post creates nothing", func(t *testing.T) {
		secret := f.invite(t, f.admin.user.Email)
		if body := f.get(t, "/invite/"+secret).Body.String(); !strings.Contains(body, "/login?next=/invite/"+secret) {
			t.Errorf("no sign-in link:\n%s", body)
		}
		if rec := f.post(t, "/invite/"+secret, url.Values{"password": {"correct horse battery"}}); rec.Code != http.StatusForbidden {
			t.Errorf("anonymous post = %d, want 403", rec.Code)
		}
	})
	t.Run("a session as that email accepts, as someone else is told", func(t *testing.T) {
		secret := f.invite(t, f.admin.user.Email)
		other := f.signIn(t, f.owner)
		if body := f.get(t, "/invite/"+secret, other).Body.String(); !strings.Contains(body, "owner@example.com") {
			t.Errorf("the wrong person is not told:\n%s", body)
		}
		if rec := f.post(t, "/invite/"+secret, url.Values{}, other); rec.Code != http.StatusForbidden {
			t.Errorf("post as another = %d", rec.Code)
		}
		own := f.signIn(t, f.admin)
		if body := f.get(t, "/invite/"+secret, own).Body.String(); !strings.Contains(body, "Join") {
			t.Errorf("no accept button:\n%s", body)
		}
		rec := f.post(t, "/invite/"+secret, url.Values{}, own)
		if rec.Code != http.StatusSeeOther || cookieNamed(rec, orgCookie) == nil {
			t.Errorf("accept = %d, org cookie %v", rec.Code, cookieNamed(rec, orgCookie))
		}
	})
	t.Run("dead links answer one identical 404", func(t *testing.T) {
		revoked := f.invite(t, "gone@example.com")
		list, _ := f.svc.Invitations(context.Background(),
			model.Principal{OrgID: f.orgID, User: &f.owner.user, Role: model.RoleOwner, Reach: model.ReachAll()})
		for _, inv := range list {
			if inv.Email == "gone@example.com" {
				_ = f.svc.RevokeInvitation(context.Background(),
					model.Principal{OrgID: f.orgID, User: &f.owner.user, Role: model.RoleOwner, Reach: model.ReachAll()}, inv.ID)
			}
		}
		bodies := map[string]bool{}
		for _, s := range []string{revoked, "00ff00ff", "x"} {
			rec := f.get(t, "/invite/"+s)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%q = %d", s, rec.Code)
			}
			bodies[rec.Body.String()] = true
		}
		if len(bodies) != 1 {
			t.Errorf("bodies differ: %v", bodies)
		}
	})
	t.Run("the eleventh post from one address is 429", func(t *testing.T) {
		g := newFixture(t)
		var last int
		for i := 0; i < 11; i++ {
			last = g.post(t, "/invite/nothing", url.Values{}).Code
		}
		if last != http.StatusTooManyRequests {
			t.Errorf("eleventh = %d", last)
		}
	})
}

func TestLoginKeepsNext(t *testing.T) {
	f := newFixture(t)
	long := "/oauth/authorize?" + strings.Repeat("a", MaxNextBytes-len("/oauth/authorize?"))
	tests := []struct {
		name string
		next string
		kept bool
	}{
		{"an invitation", "/invite/x", true},
		{"an authorize request", "/oauth/authorize?a=b", true},
		{"another site", "https://x", false},
		{"a protocol-relative address", "//x", false},
		{"a page that is not a return", "/settings/security", false},
		{"2800 bytes", long, true},
		{"2801 bytes", long + "a", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.get(t, "/login?next="+url.QueryEscape(tc.next))
			c := cookieNamed(rec, nextCookie)
			if (c != nil) != tc.kept {
				t.Fatalf("cookie kept = %v", c != nil)
			}
			if !tc.kept {
				return
			}
			raw, err := base64.RawURLEncoding.DecodeString(c.Value)
			if err != nil || string(raw) != tc.next || c.Path != "/login" {
				t.Errorf("cookie %q path %q: %v", c.Value, c.Path, err)
			}
			if len(rec.Header().Get("Set-Cookie")) >= 4096 {
				t.Error("the Set-Cookie header is 4096 bytes or more")
			}
			login := f.post(t, "/login", url.Values{"email": {f.operator.user.Email}, "password": {f.operator.password}}, c)
			if login.Header().Get("Location") != tc.next {
				t.Errorf("redirected to %q", login.Header().Get("Location")[:min(40, len(login.Header().Get("Location")))])
			}
		})
	}
	_ = hub.InvitationPath
}

func TestInviteOnAHubThatRequiresASecondFactor(t *testing.T) {
	f := newTFFixture(t, true)
	_, secret, _, err := f.svc.CreateInvitationAs(context.Background(), f.orgID, "test", "second@example.com", model.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	rec := f.post(t, "/invite/"+secret, url.Values{"name": {"Second"}, "password": {"correct horse battery"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login/two-factor/enrol" ||
		cookieNamed(rec, pendingCookie) == nil || cookieNamed(rec, sessionCookie) != nil {
		t.Errorf("accepting = %d to %q, pending %v, session %v; want the enrolment step and no session",
			rec.Code, rec.Header().Get("Location"), cookieNamed(rec, pendingCookie), cookieNamed(rec, sessionCookie))
	}
}

func TestNextSurvivesTheTwoFactorStep(t *testing.T) {
	f := newTFFixture(t, false)
	secret, _ := f.enrol(t, f.owner, f.signIn(t, f.owner))
	next := &http.Cookie{Name: nextCookie, Value: base64.RawURLEncoding.EncodeToString([]byte("/invite/abc"))}
	rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}}, next)
	pending := cookieNamed(rec, pendingCookie)
	if pending == nil {
		t.Fatalf("no pending cookie: %d", rec.Code)
	}
	code, _ := totp.Code(secret, totp.Step(time.Now())+1)
	rec = f.post(t, "/login/two-factor", url.Values{"code": {code}}, pending, next)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/invite/abc" {
		t.Errorf("after the code = %d to %q, want the kept /invite/abc", rec.Code, rec.Header().Get("Location"))
	}
}

func TestNextSurvivesTheEnrolment(t *testing.T) {
	f := newTFFixture(t, true)
	next := &http.Cookie{Name: nextCookie, Value: base64.RawURLEncoding.EncodeToString([]byte("/invite/abc"))}
	rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}}, next)
	pending := cookieNamed(rec, pendingCookie)
	if pending == nil || rec.Header().Get("Location") != "/login/two-factor/enrol" {
		t.Fatalf("login = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	page := f.post(t, "/login/two-factor/enrol", url.Values{"password": {f.owner.password}}, pending)
	m := secretText.FindStringSubmatch(page.Body.String())
	if m == nil {
		t.Fatalf("no secret shown: %d", page.Code)
	}
	code, _ := totp.Code(m[1], totp.Step(time.Now())+1)
	done := f.post(t, "/login/two-factor/enrol/confirm", url.Values{"code": {code}}, pending, next)
	if !strings.Contains(done.Body.String(), `href="/invite/abc"`) {
		t.Errorf("the link after the codes does not return to the kept address: %d", done.Code)
	}
}
