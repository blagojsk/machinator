package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The tables above tenancy: organizations, users, memberships, sessions and
// invitations. They hang off Store itself and carry no policy, so what has to
// be held here is what the code enforces rather than what the database does --
// uniqueness, normalisation, expiry, and the one-use rule an invitation keeps.

func TestOrganizations(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	acme, err := s.AddOrganization(ctx, "acme")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if len(acme.ID) != 8 {
		t.Errorf("id = %q, want eight hex characters", acme.ID)
	}
	if !acme.CreatedAt.Equal(base) {
		t.Errorf("created_at = %v, want the clock's %v", acme.CreatedAt, base)
	}

	if _, err := s.AddOrganization(ctx, "acme"); err == nil {
		t.Error("a second organization was created under a name already taken")
	}
	if _, err := s.AddOrganization(ctx, "   "); err == nil {
		t.Error("an organization was created with a blank name")
	}

	byName, err := s.OrganizationByName(ctx, "acme")
	if err != nil {
		t.Fatalf("OrganizationByName: %v", err)
	}
	byID, err := s.OrganizationByID(ctx, acme.ID)
	if err != nil {
		t.Fatalf("OrganizationByID: %v", err)
	}
	if byName != byID || byName != acme {
		t.Errorf("the three reads disagree: %+v, %+v, %+v", acme, byName, byID)
	}

	if _, err := s.OrganizationByName(ctx, "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("OrganizationByName(unknown) = %v, want ErrNotFound", err)
	}
	if _, err := s.OrganizationByID(ctx, "deadbeef"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("OrganizationByID(unknown) = %v, want ErrNotFound", err)
	}

	// The list is by name, and it holds the two organizations that were here
	// before this one: `default`, which migration 002 creates, and the
	// fixture's own.
	orgs, err := s.ListOrganizations(ctx)
	if err != nil {
		t.Fatalf("ListOrganizations: %v", err)
	}
	names := make([]string, 0, len(orgs))
	for _, o := range orgs {
		names = append(names, o.Name)
	}
	if len(names) != 3 || names[0] != "acme" || names[1] != "default" || names[2] != "fixture" {
		t.Errorf("ListOrganizations = %v, want acme, default, fixture", names)
	}
}

func TestCreateUser(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	// The email is normalised on the way in, so an address typed with a
	// capital in it is the same account either way.
	user, password, err := s.CreateUser(ctx, store.NewUser{Email: "  You@Example.COM ", Name: "You"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.Email != "you@example.com" {
		t.Errorf("email = %q, want it trimmed and lower-cased", user.Email)
	}
	if !user.Active {
		t.Error("a new user is not active")
	}
	if user.IsAdmin {
		t.Error("a new user is a platform admin")
	}
	if password == "" {
		t.Fatal("CreateUser returned no password")
	}
	// PBKDF2 keeps a salt and a count beside the key, so the stored value is
	// not a hash the test can recompute; what it checks is that the clear
	// text is nowhere.
	if got := count(t, s, `SELECT COUNT(*) FROM users WHERE password_hash = $1`, password); got != 0 {
		t.Error("the password was stored in clear")
	}

	if _, _, err := s.CreateUser(ctx, store.NewUser{Email: "YOU@example.com"}); err == nil {
		t.Error("the same address was registered twice under a different case")
	}
	if _, _, err := s.CreateUser(ctx, store.NewUser{Email: "  "}); err == nil {
		t.Error("a user was created with no email")
	}

	found, err := s.UserByEmail(ctx, "YOU@EXAMPLE.COM")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if found != user {
		t.Errorf("UserByEmail = %+v, want %+v", found, user)
	}
	if _, err := s.UserByEmail(ctx, "nobody@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UserByEmail(unknown) = %v, want ErrNotFound", err)
	}
}

func TestAuthenticateUser(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	user, password, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com", Name: "You"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	tests := []struct {
		name     string
		email    string
		password string
		want     bool
	}{
		{"right", user.Email, password, true},
		{"right, other case", "YOU@example.com", password, true},
		{"wrong password", user.Email, "not-the-password", false},
		{"empty password", user.Email, "", false},
		{"unknown email", "nobody@example.com", password, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.AuthenticateUser(ctx, tt.email, tt.password)
			switch {
			case tt.want && err != nil:
				t.Fatalf("AuthenticateUser = %v, want the user", err)
			case tt.want && got.ID != user.ID:
				t.Errorf("AuthenticateUser returned %q, want %q", got.ID, user.ID)
			case !tt.want && err == nil:
				t.Error("AuthenticateUser accepted a credential it should not have")
			}
		})
	}
}

// TestInactiveUserIsSignedOut covers the column nothing sets yet: `active` is
// enforced on the sign-in and on the session both, so the command that will
// one day flip it has nothing left to add.
func TestInactiveUserIsSignedOut(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	user, password, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	session, err := s.CreateSession(ctx, user.ID, time.Hour, "203.0.113.7", "test-agent")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// No command deactivates a user yet, so the test does what that command
	// will. The statement needs no WHERE: this database holds one user.
	runSQL(t, connect(t, dsn), `UPDATE users SET active = FALSE`)

	if _, err := s.AuthenticateUser(ctx, user.Email, password); !errors.Is(err, store.ErrInactive) {
		t.Errorf("AuthenticateUser after deactivation = %v, want ErrInactive", err)
	}
	// The session they already held stops resolving too, and says only "not
	// found": which of the ways to be signed out this is, is not the
	// presenter's to learn.
	if _, err := s.SessionUser(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SessionUser after deactivation = %v, want ErrNotFound", err)
	}
}

func TestSessions(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	user, _, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	secret, err := s.CreateSession(ctx, user.ID, time.Hour, "203.0.113.7", "Mozilla/5.0 (test)")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if len(secret) != 64 {
		t.Errorf("session secret is %d characters, want 64", len(secret))
	}
	if got := count(t, s, `SELECT COUNT(*) FROM sessions WHERE token_hash = $1`, secret); got != 0 {
		t.Error("the session secret was stored in clear")
	}
	if got := count(t, s, `SELECT COUNT(*) FROM sessions WHERE token_hash = $1`, store.HashSecret(secret)); got != 1 {
		t.Error("the session is not stored under its hash")
	}

	got, err := s.SessionUser(ctx, secret)
	if err != nil {
		t.Fatalf("SessionUser: %v", err)
	}
	if got.ID != user.ID {
		t.Errorf("SessionUser = %q, want %q", got.ID, user.ID)
	}

	if _, err := s.SessionUser(ctx, "0123456789abcdef"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SessionUser(unknown) = %v, want ErrNotFound", err)
	}
	if _, err := s.CreateSession(ctx, user.ID, 0, "", ""); err == nil {
		t.Error("a session was created with no lifetime")
	}

	t.Run("the ip and user agent round trip", func(t *testing.T) {
		listed, err := s.SessionsForUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("SessionsForUser: %v", err)
		}
		if len(listed) != 1 {
			t.Fatalf("SessionsForUser = %+v, want the one session", listed)
		}
		if listed[0].IP != "203.0.113.7" || listed[0].UserAgent != "Mozilla/5.0 (test)" {
			t.Errorf("SessionsForUser = %+v, want the ip and user agent CreateSession was given", listed[0])
		}
		if !listed[0].CreatedAt.Equal(base) {
			t.Errorf("created_at = %v, want the clock's %v", listed[0].CreatedAt, base)
		}
	})

	t.Run("expiry", func(t *testing.T) {
		// The clock the store reads is the one the expiry was computed
		// against, so moving it past the hour is the whole of "later".
		s.Clock = func() time.Time { return base.Add(2 * time.Hour) }
		defer func() { s.Clock = func() time.Time { return base } }()
		if _, err := s.SessionUser(ctx, secret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SessionUser on an expired session = %v, want ErrNotFound", err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		if err := s.DeleteSession(ctx, secret); err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
		if _, err := s.SessionUser(ctx, secret); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SessionUser after DeleteSession = %v, want ErrNotFound", err)
		}
		// A cookie that resolves to nothing is already signed out.
		if err := s.DeleteSession(ctx, secret); err != nil {
			t.Errorf("DeleteSession twice: %v", err)
		}
	})
}

// TestSessionsForUserAndSignOutEverywhere covers the "sign out everywhere"
// page's two reads and its one write: every session a user holds, and ending
// all of them at once, including the one the request making the call is
// using.
func TestSessionsForUserAndSignOutEverywhere(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	user, _, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	other, _, err := s.CreateUser(ctx, store.NewUser{Email: "other@example.com"})
	if err != nil {
		t.Fatalf("CreateUser (other): %v", err)
	}

	first, err := s.CreateSession(ctx, user.ID, time.Hour, "203.0.113.7", "laptop")
	if err != nil {
		t.Fatalf("CreateSession (first): %v", err)
	}
	second, err := s.CreateSession(ctx, user.ID, time.Hour, "198.51.100.9", "phone")
	if err != nil {
		t.Fatalf("CreateSession (second): %v", err)
	}
	othersSession, err := s.CreateSession(ctx, other.ID, time.Hour, "192.0.2.1", "other")
	if err != nil {
		t.Fatalf("CreateSession (other user): %v", err)
	}

	t.Run("SessionsForUser lists only this user's own, and excludes one that has expired", func(t *testing.T) {
		expiring, err := s.CreateSession(ctx, user.ID, time.Minute, "203.0.113.8", "expiring")
		if err != nil {
			t.Fatalf("CreateSession (expiring): %v", err)
		}
		// Five minutes on: past the one-minute session's expiry, short of the
		// hour-long ones'.
		s.Clock = func() time.Time { return base.Add(5 * time.Minute) }
		defer func() { s.Clock = func() time.Time { return base } }()

		listed, err := s.SessionsForUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("SessionsForUser: %v", err)
		}
		if len(listed) != 2 {
			t.Fatalf("SessionsForUser = %+v, want the two sessions still valid five minutes on", listed)
		}
		for _, sess := range listed {
			if sess.UserAgent == "expiring" {
				t.Errorf("SessionsForUser included the expired session %+v", sess)
			}
		}
		if _, err := s.SessionUser(ctx, expiring); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SessionUser(expiring) = %v, want ErrNotFound", err)
		}
	})

	t.Run("SignOutEverywhere ends every one of this user's sessions and none of another's", func(t *testing.T) {
		if err := s.DeleteSessionsForUser(ctx, user.ID); err != nil {
			t.Fatalf("DeleteSessionsForUser: %v", err)
		}
		for _, secret := range []string{first, second} {
			if _, err := s.SessionUser(ctx, secret); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("SessionUser after sign-out-everywhere = %v, want ErrNotFound", err)
			}
		}
		if _, err := s.SessionUser(ctx, othersSession); err != nil {
			t.Errorf("SessionUser for another user's session = %v, want it untouched", err)
		}
		listed, err := s.SessionsForUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("SessionsForUser after sign-out-everywhere: %v", err)
		}
		if len(listed) != 0 {
			t.Errorf("SessionsForUser after sign-out-everywhere = %+v, want none", listed)
		}
	})
}

func TestMemberships(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	acme, err := s.AddOrganization(ctx, "acme")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	user, _, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if _, err := s.AddMembership(ctx, org.OrgID(), user.ID, model.RoleOwner); err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	if _, err := s.AddMembership(ctx, acme.ID, user.ID, model.RoleViewer); err != nil {
		t.Fatalf("AddMembership (second organization): %v", err)
	}
	if _, err := s.AddMembership(ctx, acme.ID, user.ID, model.RoleAdmin); err != nil {
		t.Fatalf("AddMembership (again): %v", err)
	}
	if _, err := s.AddMembership(ctx, acme.ID, user.ID, model.Role("superuser")); err == nil {
		t.Error("a membership was created with a role that does not exist")
	}

	memberships, err := s.MembershipsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("MembershipsForUser: %v", err)
	}
	fixture, err := s.OrganizationByID(ctx, org.OrgID())
	if err != nil {
		t.Fatalf("OrganizationByID: %v", err)
	}
	// Sorted by organization name, and joining twice is a role changed rather
	// than a second row: the switcher lists each organization once.
	want := []store.OrganizationMembership{
		{Organization: acme, Role: model.RoleAdmin},
		{Organization: fixture, Role: model.RoleOwner},
	}
	if len(memberships) != len(want) {
		t.Fatalf("MembershipsForUser = %+v, want %+v", memberships, want)
	}
	for i, w := range want {
		if memberships[i] != w {
			t.Errorf("membership %d = %+v, want %+v", i, memberships[i], w)
		}
	}

	other, _, err := s.CreateUser(ctx, store.NewUser{Email: "other@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	none, err := s.MembershipsForUser(ctx, other.ID)
	if err != nil {
		t.Fatalf("MembershipsForUser (no memberships): %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Errorf("MembershipsForUser for a member of nothing = %+v, want an empty non-nil slice", none)
	}
}

func TestInvitations(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	user, _, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	t.Run("validation", func(t *testing.T) {
		if _, _, err := s.CreateInvitation(ctx, org.OrgID(), " ", model.RoleViewer, time.Hour); err == nil {
			t.Error("an invitation was created with no email")
		}
		if _, _, err := s.CreateInvitation(ctx, org.OrgID(), "a@b.c", model.Role("superuser"), time.Hour); err == nil {
			t.Error("an invitation was created with a role that does not exist")
		}
		if _, _, err := s.CreateInvitation(ctx, org.OrgID(), "a@b.c", model.RoleViewer, 0); err == nil {
			t.Error("an invitation was created with no lifetime")
		}
	})

	t.Run("the secret is stored hashed", func(t *testing.T) {
		inv, secret, err := s.CreateInvitation(ctx, org.OrgID(), "You@Example.com", model.RoleOperator, time.Hour)
		if err != nil {
			t.Fatalf("CreateInvitation: %v", err)
		}
		if inv.Email != "you@example.com" || !inv.AcceptedAt.IsZero() {
			t.Errorf("invitation = %+v, want a normalised email and no acceptance", inv)
		}
		if got := count(t, s, `SELECT COUNT(*) FROM invitations WHERE token_hash = $1`, secret); got != 0 {
			t.Error("the invitation secret was stored in clear")
		}
	})

	t.Run("a second invitation ends the first", func(t *testing.T) {
		_, first, err := s.CreateInvitation(ctx, org.OrgID(), "twice@example.com", model.RoleViewer, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		_, second, err := s.CreateInvitation(ctx, org.OrgID(), "twice@example.com", model.RoleOperator, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.InvitationBySecret(ctx, first); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("the first link = %v, want ErrNotFound", err)
		}
		live, err := s.InvitationBySecret(ctx, second)
		if err != nil || live.Role != model.RoleOperator {
			t.Errorf("the second link = %+v, %v", live, err)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM invitations WHERE email = 'twice@example.com'`); n != 1 {
			t.Errorf("%d invitations for one address, want 1", n)
		}
	})

	t.Run("list and revoke", func(t *testing.T) {
		list, err := s.Invitations(ctx, org.OrgID())
		if err != nil || len(list) == 0 {
			t.Fatalf("Invitations = %v, %v", list, err)
		}
		for i := 1; i < len(list); i++ {
			if list[i-1].Email > list[i].Email {
				t.Errorf("invitations are not sorted by email: %v", list)
			}
		}
		other, err := s.AddOrganization(ctx, "elsewhere")
		if err != nil {
			t.Fatal(err)
		}
		none, err := s.Invitations(ctx, other.ID)
		if err != nil || none == nil || len(none) != 0 {
			t.Errorf("another organization lists %v, %v; want an empty non-nil slice", none, err)
		}
		if err := s.DeleteInvitation(ctx, other.ID, list[0].ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("another organization revoked it: %v", err)
		}
		if err := s.DeleteInvitation(ctx, org.OrgID(), list[0].ID); err != nil {
			t.Errorf("revoke: %v", err)
		}
		if err := s.DeleteInvitation(ctx, org.OrgID(), list[0].ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("revoke twice = %v, want ErrNotFound", err)
		}
	})

	accepts := []struct {
		name   string
		accept func(secret string) error
	}{
		{"as a new user", func(secret string) error {
			_, _, err := s.AcceptInvitationAsNewUser(ctx, secret, "New", "hash")
			return err
		}},
		{"as a user", func(secret string) error {
			_, err := s.AcceptInvitationAsUser(ctx, secret, user.ID)
			return err
		}},
	}
	for _, tc := range accepts {
		t.Run("accepted twice "+tc.name, func(t *testing.T) {
			_, secret, err := s.CreateInvitation(ctx, org.OrgID(), "you@example.com", model.RoleViewer, time.Hour)
			if tc.name == "as a new user" {
				_, secret, err = s.CreateInvitation(ctx, org.OrgID(), "fresh-"+t.Name()[len(t.Name())-3:]+"@example.com",
					model.RoleViewer, time.Hour)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.accept(secret); err != nil {
				t.Fatalf("first accept: %v", err)
			}
			if err := tc.accept(secret); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("second accept = %v, want ErrNotFound", err)
			}
		})
		t.Run("accepted after expiry "+tc.name, func(t *testing.T) {
			_, secret, err := s.CreateInvitation(ctx, org.OrgID(), "late"+tc.name[3:5]+"@example.com", model.RoleViewer, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			s.Clock = func() time.Time { return base.Add(2 * time.Hour) }
			defer func() { s.Clock = func() time.Time { return base } }()
			if err := tc.accept(secret); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("accept after expiry = %v, want ErrNotFound", err)
			}
		})
		t.Run("an unknown secret "+tc.name, func(t *testing.T) {
			if err := tc.accept("0123456789abcdef"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("accept(unknown) = %v, want ErrNotFound", err)
			}
		})
	}

	t.Run("a new user, a membership and the stamp appear together", func(t *testing.T) {
		inv, secret, err := s.CreateInvitation(ctx, org.OrgID(), "newbie@example.com", model.RoleOperator, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		u, m, err := s.AcceptInvitationAsNewUser(ctx, secret, " Newbie ", "stored-hash")
		if err != nil {
			t.Fatalf("accept: %v", err)
		}
		if u.Email != "newbie@example.com" || u.Name != "Newbie" || !u.Active {
			t.Errorf("user = %+v", u)
		}
		if m.OrgID != org.OrgID() || m.UserID != u.ID || m.Role != model.RoleOperator {
			t.Errorf("membership = %+v", m)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM invitations WHERE id = $1 AND accepted_at IS NOT NULL`, inv.ID); n != 1 {
			t.Error("the invitation was not stamped")
		}
		if n := count(t, s, `SELECT COUNT(*) FROM users WHERE id = $1 AND password_hash = 'stored-hash'`, u.ID); n != 1 {
			t.Error("the password hash was not stored as given")
		}
	})

	t.Run("nothing appears when the membership cannot be written", func(t *testing.T) {
		if err := s.Exec(ctx, `CREATE FUNCTION refuse_membership() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'refused'; END $$`); err != nil {
			t.Fatal(err)
		}
		if err := s.Exec(ctx, `CREATE TRIGGER refuse BEFORE INSERT ON memberships
			FOR EACH ROW EXECUTE FUNCTION refuse_membership()`); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Exec(ctx, `DROP TRIGGER refuse ON memberships`) }()
		inv, secret, err := s.CreateInvitation(ctx, org.OrgID(), "doomed@example.com", model.RoleViewer, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AcceptInvitationAsNewUser(ctx, secret, "Doomed", "h"); err == nil {
			t.Fatal("accept succeeded with the membership refused")
		}
		if n := count(t, s, `SELECT COUNT(*) FROM users WHERE email = 'doomed@example.com'`); n != 0 {
			t.Error("a user was left behind")
		}
		if n := count(t, s, `SELECT COUNT(*) FROM invitations WHERE id = $1 AND accepted_at IS NULL`, inv.ID); n != 1 {
			t.Error("the invitation was stamped")
		}
	})

	t.Run("an email that has a user refuses the new-user method", func(t *testing.T) {
		_, secret, err := s.CreateInvitation(ctx, org.OrgID(), "you@example.com", model.RoleViewer, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AcceptInvitationAsNewUser(ctx, secret, "X", "h"); !errors.Is(err, store.ErrEmailTaken) {
			t.Errorf("err = %v, want ErrEmailTaken", err)
		}
		if _, err := s.InvitationBySecret(ctx, secret); err != nil {
			t.Errorf("the refused accept used the link: %v", err)
		}
	})

	t.Run("a user with another email is refused", func(t *testing.T) {
		_, secret, err := s.CreateInvitation(ctx, org.OrgID(), "someone-else@example.com", model.RoleViewer, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AcceptInvitationAsUser(ctx, secret, user.ID); !errors.Is(err, store.ErrWrongInvitee) {
			t.Errorf("err = %v, want ErrWrongInvitee", err)
		}
		if _, err := s.InvitationBySecret(ctx, secret); err != nil {
			t.Errorf("the refused accept used the link: %v", err)
		}
	})

	t.Run("an existing member keeps their role", func(t *testing.T) {
		member, _, err := s.CreateUser(ctx, store.NewUser{Email: "kept@example.com"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddMembership(ctx, org.OrgID(), member.ID, model.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		_, secret, err := s.CreateInvitation(ctx, org.OrgID(), "kept@example.com", model.RoleViewer, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		m, err := s.AcceptInvitationAsUser(ctx, secret, member.ID)
		if err != nil || m.Role != model.RoleAdmin {
			t.Errorf("membership = %+v, %v; want admin kept", m, err)
		}
	})

	t.Run("two goroutines on one secret, exactly one wins", func(t *testing.T) {
		_, secret, err := s.CreateInvitation(ctx, org.OrgID(), "race@example.com", model.RoleViewer, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		var wins, misses atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, err := s.AcceptInvitationAsNewUser(ctx, secret, "Racer", "h")
				switch {
				case err == nil:
					wins.Add(1)
				case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrEmailTaken):
					misses.Add(1)
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 || misses.Load() != 1 {
			t.Errorf("wins=%d misses=%d, want 1 and 1", wins.Load(), misses.Load())
		}
		if n := count(t, s, `SELECT COUNT(*) FROM users WHERE email = 'race@example.com'`); n != 1 {
			t.Errorf("%d users created, want 1", n)
		}
	})
}

func TestSingleSignOnSessions(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	user, _, err := s.CreateUser(ctx, store.NewUser{Email: "you@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	tag := store.SingleSignOnTag("https://id.example.com", "subject-1")
	secret, err := s.CreateSingleSignOnSession(ctx, user.ID, tag, time.Hour, "203.0.113.7", "laptop")
	if err != nil {
		t.Fatalf("CreateSingleSignOnSession: %v", err)
	}
	password, err := s.CreateSession(ctx, user.ID, time.Hour, "203.0.113.8", "phone")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	other := store.SingleSignOnTag("https://id.example.com", "subject-2")
	prefix := store.SingleSignOnPrefix + tag + "-"
	random, ok := strings.CutPrefix(secret, prefix)
	if !ok || len(random) != 64 {
		t.Fatalf("the secret does not carry %q before 64 characters", prefix)
	}

	for _, tt := range []struct {
		name, secret string
		found        bool
	}{
		{"the session", secret, true},
		{"its prefix removed", random, false},
		{"the prefix put on a password session", prefix + password, false},
		{"another tag put in", store.SingleSignOnPrefix + other + "-" + random, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.SessionUser(ctx, tt.secret)
			if tt.found && (err != nil || got.ID != user.ID) {
				t.Fatalf("SessionUser = %q, %v; want %q", got.ID, err, user.ID)
			}
			if !tt.found && !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("SessionUser error = %v, want ErrNotFound", err)
			}
		})
	}

	for _, tt := range []struct {
		name, secret, tag string
	}{
		{"a single sign-on secret", secret, tag},
		{"a password secret", password, ""},
		{"no tag", store.SingleSignOnPrefix + random, ""},
		{"a short tag", store.SingleSignOnPrefix + "abc-" + random, ""},
		{"nothing after the tag", prefix, ""},
	} {
		t.Run("the tag of "+tt.name, func(t *testing.T) {
			got, ok := store.SingleSignOnSession(tt.secret)
			if got != tt.tag || ok != (tt.tag != "") {
				t.Errorf("SingleSignOnSession = %q, %v; want %q", got, ok, tt.tag)
			}
		})
	}

	listed, err := s.SessionsForUser(ctx, user.ID)
	if err != nil || len(listed) != 2 {
		t.Fatalf("SessionsForUser = %d, %v; want both", len(listed), err)
	}
	if err := s.DeleteSessionsForUser(ctx, user.ID); err != nil {
		t.Fatalf("DeleteSessionsForUser: %v", err)
	}
	if _, err := s.SessionUser(ctx, secret); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the session outlived sign out everywhere: %v", err)
	}
	if _, err := s.CreateSingleSignOnSession(ctx, user.ID, "", time.Hour, "", ""); err == nil {
		t.Error("a single sign-on session was created with no tag")
	}
}
