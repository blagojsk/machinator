package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func TestMembersPage(t *testing.T) {
	f := newFixture(t)
	project, _, _ := f.seededProject(t)
	ctx := context.Background()
	admin := f.newAccount(t, "boss@example.com", false, map[string]model.Role{f.orgID: model.RoleAdmin})
	sessions := map[string]*http.Cookie{}
	for _, a := range []account{f.owner, admin, f.operator, f.member} {
		sessions[a.user.Email] = f.signIn(t, a)
	}
	t.Run("owner and admin see it, others get the plain 403", func(t *testing.T) {
		for _, tc := range []struct {
			a    account
			want int
		}{{f.owner, 200}, {admin, 200}, {f.operator, 403}, {f.member, 403}} {
			rec := f.get(t, "/settings/members", sessions[tc.a.user.Email])
			if rec.Code != tc.want {
				t.Errorf("%s = %d, want %d", tc.a.user.Email, rec.Code, tc.want)
			}
		}
	})
	t.Run("a member of another organization appears nowhere", func(t *testing.T) {
		body := f.get(t, "/settings/members", sessions[f.owner.user.Email]).Body.String()
		if !strings.Contains(body, "operator@example.com") {
			t.Errorf("a member is missing:\n%s", body)
		}
		other := f.newAccount(t, "elsewhere@example.com", false, map[string]model.Role{f.otherOrgID: model.RoleOwner})
		if strings.Contains(f.get(t, "/settings/members", sessions[f.owner.user.Email]).Body.String(), other.user.Email) {
			t.Error("another organization's member is listed")
		}
	})
	t.Run("grant, replace and revoke write the row and an event naming the viewer", func(t *testing.T) {
		owner := sessions[f.owner.user.Email]
		target := f.newAccount(t, "plain@example.com", false, map[string]model.Role{f.orgID: model.RoleOperator})
		path := "/settings/members/" + target.user.ID + "/projects"
		if rec := f.post(t, path, url.Values{"project": {project.ID}, "role": {"viewer"}}, owner); rec.Code != http.StatusSeeOther {
			t.Fatalf("grant = %d %s", rec.Code, rec.Body)
		}
		if rec := f.post(t, path, url.Values{"project": {project.ID}, "role": {"owner"}}, owner); rec.Code != http.StatusBadRequest {
			t.Errorf("owner as a grant = %d, want 400", rec.Code)
		}
		grants, err := f.org.GrantsForMember(ctx, target.user.ID)
		if err != nil || len(grants) != 1 || grants[0].Role != model.RoleViewer {
			t.Fatalf("grants = %+v, %v", grants, err)
		}
		if rec := f.post(t, path+"/"+project.ID+"/revoke", url.Values{}, owner); rec.Code != http.StatusSeeOther {
			t.Fatalf("revoke = %d", rec.Code)
		}
		if grants, _ := f.org.GrantsForMember(ctx, target.user.ID); len(grants) != 0 {
			t.Errorf("the grant stayed: %+v", grants)
		}
		said := map[string]bool{}
		events, _ := f.svc.Events(ctx, model.Principal{OrgID: f.orgID, User: &f.owner.user, Role: model.RoleOwner, Reach: model.ReachAll()},
			store.EventFilter{Kind: model.EventAction, Limit: 500})
		for _, e := range events {
			if e.Actor == "owner@example.com" {
				said[e.Message] = true
			}
		}
		for _, m := range []string{"granted viewer on shop to plain@example.com", "revoked access to shop from plain@example.com"} {
			if !said[m] {
				t.Errorf("no action event %q by the owner", m)
			}
		}
		if rec := f.post(t, "/settings/members/nobody/projects", url.Values{"project": {project.ID}, "role": {"viewer"}}, owner); rec.Code != http.StatusNotFound {
			t.Errorf("a user that is not a member = %d, want 404", rec.Code)
		}
		if rec := f.post(t, "/settings/members/"+f.orgID+"x/projects/"+project.ID+"/revoke", url.Values{}, owner); rec.Code != http.StatusNotFound {
			t.Errorf("revoking for a stranger = %d, want 404", rec.Code)
		}
	})
	t.Run("an invitation shows its link once with no-store; an admin may not invite an owner", func(t *testing.T) {
		rec := f.post(t, "/settings/members/invitations", url.Values{"email": {"guest@example.com"}, "role": {"viewer"}}, sessions[admin.user.Email])
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/invite/") || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("invite = %d %v", rec.Code, rec.Header())
		}
		if again := f.get(t, "/settings/members", sessions[admin.user.Email]).Body.String(); strings.Contains(again, "/invite/") {
			t.Error("the link is shown again")
		}
		if rec := f.post(t, "/settings/members/invitations", url.Values{"email": {"x@example.com"}, "role": {"owner"}}, sessions[admin.user.Email]); rec.Code != 403 {
			t.Errorf("admin inviting an owner = %d, want 403", rec.Code)
		}
		list, _ := f.svc.Invitations(ctx, model.Principal{OrgID: f.orgID, User: &f.owner.user, Role: model.RoleOwner, Reach: model.ReachAll()})
		if len(list) != 1 {
			t.Fatalf("invitations = %d", len(list))
		}
		if rec := f.post(t, "/settings/members/invitations/"+list[0].ID+"/revoke", url.Values{}, sessions[admin.user.Email]); rec.Code != http.StatusSeeOther {
			t.Errorf("revoke = %d", rec.Code)
		}
		if rec := f.post(t, "/settings/members/invitations/"+list[0].ID+"/revoke", url.Values{}, sessions[admin.user.Email]); rec.Code != http.StatusNotFound {
			t.Errorf("revoking again = %d, want 404", rec.Code)
		}
	})
	t.Run("an operator posting any of the four gets 403", func(t *testing.T) {
		op := sessions[f.operator.user.Email]
		for _, p := range []string{"/settings/members/x/projects", "/settings/members/x/projects/y/revoke",
			"/settings/members/invitations", "/settings/members/invitations/1/revoke"} {
			if rec := f.post(t, p, url.Values{}, op); rec.Code != http.StatusForbidden {
				t.Errorf("%s = %d", p, rec.Code)
			}
		}
	})
}

type stubMailer struct {
	err  error
	sent []string
}

func (m *stubMailer) Send(_ context.Context, to, _, _ string) error {
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, to)
	return nil
}

func TestMembersInvitationDelivery(t *testing.T) {
	f := newFixture(t)
	owner := f.signIn(t, f.owner)
	const publicURL = "https://hub.example.test"
	tests := []struct {
		name   string
		cfg    hub.Config
		emails []string
		want   []string
	}{
		{"sent", hub.Config{Mailer: &stubMailer{}, PublicURL: publicURL}, []string{"a@example.com"},
			[]string{"sent to a@example.com"}},
		{"failed", hub.Config{Mailer: &stubMailer{err: errors.New("boom")}, PublicURL: publicURL},
			[]string{"b@example.com"}, []string{"not sent: delivery failed"}},
		{"no mailer", hub.Config{PublicURL: publicURL}, []string{"c@example.com"},
			[]string{"not sent: no SMTP server configured"}},
		{"cap reached", hub.Config{Mailer: &stubMailer{}, PublicURL: publicURL, InvitationEmailsPerDay: 1,
			Clock: func() time.Time { return time.Now().Add(48 * time.Hour) }},
			[]string{"d@example.com", "e@example.com"},
			[]string{"sent to d@example.com", "not sent: daily limit reached"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := *f
			g.svc = hub.New(f.st, tc.cfg, nil)
			h, err := New(g.svc, "v0.1.0-test", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			g.handler = h
			for i, email := range tc.emails {
				rec := g.post(t, "/settings/members/invitations", url.Values{"email": {email}, "role": {"viewer"}}, owner)
				body := rec.Body.String()
				if rec.Code != http.StatusOK || !strings.Contains(body, tc.want[i]) {
					t.Fatalf("%s: %d, want %q in\n%s", email, rec.Code, tc.want[i], body)
				}
				if !strings.Contains(body, "/invite/") || rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("%s: the link or no-store is missing: %v", email, rec.Header())
				}
			}
		})
	}
}
