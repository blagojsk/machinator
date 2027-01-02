package hub

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestInvitationLink(t *testing.T) {
	tests := []struct{ name, url, want string }{
		{"plain", "https://hub.example.test", "https://hub.example.test/invite/abc"},
		{"trailing slash", "https://hub.example.test/", "https://hub.example.test/invite/abc"},
		{"none", "", "/invite/abc"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := InvitationLink(tc.url, "abc"); got != tc.want {
				t.Errorf("InvitationLink = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCreateInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	owner := f.person(t, "io@example.test", model.RoleOwner, nil)
	admin := f.person(t, "ia@example.test", model.RoleAdmin, nil)
	operator := f.person(t, "iop@example.test", model.RoleOperator, nil)
	token := f.token(t, "inviter", "")
	tests := []struct {
		name  string
		p     model.Principal
		email string
		role  model.Role
		want  error
	}{
		{"owner invites an owner", owner, "n1@example.test", model.RoleOwner, nil},
		{"admin invites an operator", admin, "n2@example.test", model.RoleOperator, nil},
		{"admin may not invite an owner", admin, "n3@example.test", model.RoleOwner, ErrForbidden},
		{"operator is refused", operator, "n4@example.test", model.RoleViewer, ErrForbidden},
		{"a token is refused whatever its scopes", token, "n5@example.test", model.RoleViewer, ErrForbidden},
		{"a display name is not a plain address", owner, "A <n6@example.test>", model.RoleViewer, ErrInvalidInvitation},
		{"a line break is refused", owner, "n7@example.test\r\nBcc: x@example.test", model.RoleViewer, ErrInvalidInvitation},
		{"an unknown role", owner, "n8@example.test", model.Role("boss"), ErrInvalidInvitation},
		{"already a member", owner, "ia@example.test", model.RoleViewer, ErrInvalidInvitation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv, secret, _, err := f.svc.CreateInvitation(ctx, tc.p, tc.email, tc.role)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (secret == "" || inv.Email != tc.email) {
				t.Errorf("got %+v and secret %q", inv, secret)
			}
			if tc.want != nil && secret != "" {
				t.Error("a refused invitation returned a secret")
			}
		})
	}
	t.Run("the event names the inviter and the list shows it", func(t *testing.T) {
		found := false
		for _, e := range f.actionEvents(t) {
			if e.Message == "invited n2@example.test as operator; email not sent: no SMTP server configured" && e.Actor == "ia@example.test" {
				found = true
			}
		}
		if !found {
			t.Error("no action event for the invitation")
		}
		list, err := f.svc.Invitations(ctx, admin)
		if err != nil || len(list) != 2 {
			t.Fatalf("Invitations = %d, %v", len(list), err)
		}
		if err := f.svc.RevokeInvitation(ctx, admin, list[0].ID); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.RevokeInvitation(ctx, admin, list[0].ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("second revoke = %v, want ErrNotFound", err)
		}
	})
	t.Run("the command line names an actor", func(t *testing.T) {
		if _, _, _, err := f.svc.CreateInvitationAs(ctx, f.orgID, "operator@host", "cli@example.test", model.RoleOwner); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAcceptInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	invite := func(email string) string {
		_, secret, _, err := f.svc.CreateInvitationAs(ctx, f.orgID, "test", email, model.RoleViewer)
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	t.Run("a new person is created and signed in", func(t *testing.T) {
		secret := invite("fresh@example.test")
		res, err := f.svc.AcceptInvitation(ctx, secret, "Fresh", "correct horse battery", nil, "", "")
		if err != nil || res.Session == "" {
			t.Fatalf("AcceptInvitation = %+v, %v", res, err)
		}
		if _, err := f.svc.Viewer(ctx, res.Session, f.orgID); err != nil {
			t.Errorf("the session does not open: %v", err)
		}
		if _, err := f.svc.Invitation(ctx, secret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("a used link = %v, want ErrNotFound", err)
		}
	})
	t.Run("an eleven character password is refused and nothing is written", func(t *testing.T) {
		secret := invite("short@example.test")
		if _, err := f.svc.AcceptInvitation(ctx, secret, "S", strings.Repeat("a", 11), nil, "", ""); !errors.Is(err, ErrPasswordTooShort) {
			t.Fatalf("err = %v", err)
		}
		if _, err := f.st.UserByEmail(ctx, "short@example.test"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("a user was written: %v", err)
		}
		if _, err := f.svc.Invitation(ctx, secret); err != nil {
			t.Errorf("the link was spent: %v", err)
		}
	})
	t.Run("a hub that requires a second factor holds the sign-in", func(t *testing.T) {
		g := New(f.st, Config{RequireTwoFactor: true}, nil)
		secret := invite("twofa@example.test")
		res, err := g.AcceptInvitation(ctx, secret, "T", "correct horse battery", nil, "", "")
		if err != nil || res.Pending == "" || !res.Enrol || res.Session != "" {
			t.Fatalf("AcceptInvitation = %+v, %v", res, err)
		}
	})
	t.Run("an existing account accepts only as the same signed-in email", func(t *testing.T) {
		secret := invite("known@example.test")
		known := f.person(t, "known@example.test", model.RoleViewer, nil)
		other := f.person(t, "other@example.test", model.RoleViewer, nil)
		if _, err := f.svc.AcceptInvitation(ctx, secret, "", "", nil, "", ""); !errors.Is(err, ErrForbidden) {
			t.Errorf("anonymous = %v, want ErrForbidden", err)
		}
		if _, err := f.svc.AcceptInvitation(ctx, secret, "", "", other.User, "", ""); !errors.Is(err, ErrForbidden) {
			t.Errorf("another email = %v, want ErrForbidden", err)
		}
		if _, err := f.svc.AcceptInvitation(ctx, secret, "", "", known.User, "", ""); err != nil {
			t.Errorf("the same email = %v", err)
		}
	})
	t.Run("expired, used, revoked and invented are one ErrNotFound", func(t *testing.T) {
		revoked := invite("revoked@example.test")
		list, _ := f.st.Invitations(ctx, f.orgID)
		for _, inv := range list {
			if inv.Email == "revoked@example.test" {
				_ = f.st.DeleteInvitation(ctx, f.orgID, inv.ID)
			}
		}
		for name, secret := range map[string]string{"revoked": revoked, "invented": "00ff", "empty": ""} {
			if _, err := f.svc.AcceptInvitation(ctx, secret, "x", "correct horse battery", nil, "", ""); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s = %v, want ErrNotFound", name, err)
			}
		}
	})
}

func TestGrantEventsNameTheActor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	owner := f.person(t, "ge@example.test", model.RoleOwner, nil)
	target := f.person(t, "gt@example.test", model.RoleOperator, nil)
	if _, created, err := f.svc.GrantProjectAccess(ctx, owner, f.shop.Name, target.User.Email, model.RoleViewer); err != nil || !created {
		t.Fatalf("grant = %v, %v", created, err)
	}
	if _, created, err := f.svc.GrantProjectAccess(ctx, owner, f.shop.ID, target.User.ID, model.RoleOperator); err != nil || created {
		t.Fatalf("replace = %v, %v", created, err)
	}
	if _, _, err := f.svc.GrantProjectAccess(ctx, owner, f.shop.Name, target.User.Email, model.RoleOwner); err == nil {
		t.Error("owner as a grant role was accepted")
	}
	if _, _, err := f.svc.GrantProjectAccess(ctx, owner, f.shop.Name, "stranger@example.test", model.RoleViewer); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a non-member = %v, want ErrNotFound", err)
	}
	if err := f.svc.RevokeProjectAccess(ctx, owner, f.shop.Name, target.User.Email); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"granted viewer on shop to gt@example.test":   false,
		"granted operator on shop to gt@example.test": false,
		"revoked access to shop from gt@example.test": false,
	}
	for _, e := range f.actionEvents(t) {
		if _, ok := want[e.Message]; ok && e.Actor == "ge@example.test" && e.Subject == "shop" {
			want[e.Message] = true
		}
	}
	for msg, seen := range want {
		if !seen {
			t.Errorf("no action event %q naming the actor", msg)
		}
	}
}
