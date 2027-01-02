package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// member creates a user and makes them a member of the organization.
func member(t *testing.T, s *store.Store, org *store.OrgStore, email string, role model.Role) model.User {
	t.Helper()
	ctx := context.Background()
	u, _, err := s.CreateUser(ctx, store.NewUser{Email: email})
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", email, err)
	}
	if _, err := s.AddMembership(ctx, org.OrgID(), u.ID, role); err != nil {
		t.Fatalf("AddMembership(%s): %v", email, err)
	}
	return u
}

func TestSetGrant(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	project := storetest.Project(t, s, org.OrgID(), "api")
	alice := member(t, s, org, "alice@example.test", model.RoleOperator)
	outsider, _, err := s.CreateUser(ctx, store.NewUser{Email: "outsider@example.test"})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("create then replace", func(t *testing.T) {
		g, created, err := org.SetGrant(ctx, project.ID, alice.ID, model.RoleViewer)
		if err != nil || !created {
			t.Fatalf("first grant: created=%v err=%v", created, err)
		}
		if g.Project != "api" || g.Email != "alice@example.test" || g.Role != model.RoleViewer || g.ProjectID != project.ID {
			t.Errorf("grant = %+v", g)
		}
		g, created, err = org.SetGrant(ctx, project.ID, alice.ID, model.RoleOperator)
		if err != nil || created {
			t.Fatalf("second grant: created=%v err=%v", created, err)
		}
		if g.Role != model.RoleOperator {
			t.Errorf("replaced role = %q", g.Role)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM project_members`); n != 1 {
			t.Errorf("%d rows after a replace, want 1", n)
		}
	})
	t.Run("owner is refused", func(t *testing.T) {
		if _, _, err := org.SetGrant(ctx, project.ID, alice.ID, model.RoleOwner); err == nil {
			t.Fatal("owner was granted")
		}
	})
	t.Run("the database refuses owner too", func(t *testing.T) {
		err := s.Exec(ctx, `INSERT INTO project_members (org_id, project_id, user_id, role, created_at)
			VALUES ($1, $2, $3, 'owner', now())`, org.OrgID(), project.ID, alice.ID)
		if err == nil {
			t.Fatal("the check constraint accepted owner")
		}
	})
	t.Run("not found", func(t *testing.T) {
		tests := []struct{ name, project, user string }{
			{"a user who is not a member", project.ID, outsider.ID},
			{"an unknown project", "nope", alice.ID},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				if _, _, err := org.SetGrant(ctx, tc.project, tc.user, model.RoleViewer); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("err = %v, want ErrNotFound", err)
				}
			})
		}
	})
}

func TestGrantsReadAndDelete(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	one := storetest.Project(t, s, org.OrgID(), "one")
	two := storetest.Project(t, s, org.OrgID(), "two")
	alice := member(t, s, org, "alice@example.test", model.RoleOperator)
	bob := member(t, s, org, "bob@example.test", model.RoleViewer)

	empty, err := org.Grants(ctx, "")
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty Grants = %#v, %v; want a non-nil empty slice", empty, err)
	}
	for _, g := range []struct{ project, user string }{{one.ID, alice.ID}, {two.ID, alice.ID}, {two.ID, bob.ID}} {
		if _, _, err := org.SetGrant(ctx, g.project, g.user, model.RoleViewer); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name string
		read func() ([]model.ProjectMember, error)
		want int
	}{
		{"all", func() ([]model.ProjectMember, error) { return org.Grants(ctx, "") }, 3},
		{"one project", func() ([]model.ProjectMember, error) { return org.Grants(ctx, two.ID) }, 2},
		{"one member", func() ([]model.ProjectMember, error) { return org.GrantsForMember(ctx, alice.ID) }, 2},
		{"a member with none", func() ([]model.ProjectMember, error) { return org.GrantsForMember(ctx, "nobody") }, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.read()
			if err != nil || got == nil || len(got) != tc.want {
				t.Fatalf("got %d grants (nil=%v), err %v; want %d", len(got), got == nil, err, tc.want)
			}
		})
	}

	t.Run("another organization's handle reads nothing", func(t *testing.T) {
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Org(other.ID).Grants(ctx, "")
		if err != nil || len(got) != 0 {
			t.Fatalf("other organization read %d grants, %v", len(got), err)
		}
		if err := s.Org(other.ID).DeleteGrant(ctx, one.ID, alice.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("other organization deleted a grant: %v", err)
		}
	})
	t.Run("delete then a missing delete", func(t *testing.T) {
		if err := org.DeleteGrant(ctx, one.ID, alice.ID); err != nil {
			t.Fatal(err)
		}
		if err := org.DeleteGrant(ctx, one.ID, alice.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("second delete = %v, want ErrNotFound", err)
		}
	})
}

func TestGrantsCascade(t *testing.T) {
	ctx := context.Background()
	t.Run("removing a membership removes the member's grants", func(t *testing.T) {
		s, org := newStore(t)
		project := storetest.Project(t, s, org.OrgID(), "api")
		alice := member(t, s, org, "alice@example.test", model.RoleOperator)
		if _, _, err := org.SetGrant(ctx, project.ID, alice.ID, model.RoleViewer); err != nil {
			t.Fatal(err)
		}
		if err := s.Exec(ctx, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2`, org.OrgID(), alice.ID); err != nil {
			t.Fatal(err)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM project_members`); n != 0 {
			t.Errorf("%d grants survived the membership", n)
		}
	})
	t.Run("deleting a project removes its grants and its restricted tokens", func(t *testing.T) {
		s, org := newStore(t)
		project := storetest.Project(t, s, org.OrgID(), "api")
		alice := member(t, s, org, "alice@example.test", model.RoleOperator)
		if _, _, err := org.SetGrant(ctx, project.ID, alice.ID, model.RoleViewer); err != nil {
			t.Fatal(err)
		}
		if _, _, err := org.CreateToken(ctx, "ci", []model.Scope{model.ScopeRead}, time.Time{}, project.ID); err != nil {
			t.Fatal(err)
		}
		if err := org.DeleteProject(ctx, project.ID); err != nil {
			t.Fatal(err)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM project_members`); n != 0 {
			t.Errorf("%d grants survived the project", n)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM tokens WHERE name = 'ci'`); n != 0 {
			t.Errorf("%d restricted tokens survived the project", n)
		}
	})
}

func TestRestrictedToken(t *testing.T) {
	ctx := context.Background()
	s, org := newStore(t)
	project := storetest.Project(t, s, org.OrgID(), "api")
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	foreign := storetest.Project(t, s, other.ID, "theirs")

	t.Run("a restricted token round-trips", func(t *testing.T) {
		created, secret, err := org.CreateToken(ctx, "ci", []model.Scope{model.ScopeAct}, time.Time{}, project.ID)
		if err != nil || created.ProjectID != project.ID {
			t.Fatalf("create: %+v, %v", created, err)
		}
		got, err := s.TokenBySecret(ctx, secret)
		if err != nil || got.ProjectID != project.ID {
			t.Fatalf("TokenBySecret: %+v, %v", got, err)
		}
		listed, _ := org.ListTokens(ctx)
		if len(listed) != 1 || listed[0].ProjectID != project.ID {
			t.Errorf("ListTokens = %+v", listed)
		}
		rotated, _, err := org.RotateToken(ctx, created.ID)
		if err != nil || rotated.ProjectID != project.ID {
			t.Errorf("RotateToken kept project %q, %v", rotated.ProjectID, err)
		}
	})
	t.Run("a project of another organization is refused", func(t *testing.T) {
		if _, _, err := org.CreateToken(ctx, "bad", []model.Scope{model.ScopeRead}, time.Time{}, foreign.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("an unrestricted token carries an empty project", func(t *testing.T) {
		created, secret, err := org.CreateToken(ctx, "free", []model.Scope{model.ScopeRead}, time.Time{}, "")
		if err != nil || created.ProjectID != "" {
			t.Fatalf("create: %+v, %v", created, err)
		}
		got, err := s.TokenBySecret(ctx, secret)
		if err != nil || got.ProjectID != "" {
			t.Fatalf("TokenBySecret: %+v, %v", got, err)
		}
	})
}
