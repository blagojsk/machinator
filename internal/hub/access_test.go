package hub

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// accessFixture is two projects with one application in each, and the principals a grant can produce.
type accessFixture struct {
	*projectFixture
	shop, blog       model.Project
	shopApp, blogApp string
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	f := &accessFixture{projectFixture: newProjectFixture(t)}
	f.shop, f.blog = f.project, storetest.Project(t, f.st, f.orgID, "blog")
	blogEnv, err := f.svc.ResolveEnvironment(context.Background(), f.actor, f.blog.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	f.shopApp = storetest.Application(t, f.st, f.env, "storefront", f.host.ID)
	f.blogApp = storetest.Application(t, f.st, blogEnv, "journal", f.host.ID)
	return f
}

// person is a member of the organization holding orgRole and the given grants, as the dashboard would see them: a
// session resolved through Service.Viewer.
func (f *accessFixture) person(t *testing.T, email string, orgRole model.Role, grants map[string]model.Role) model.Principal {
	t.Helper()
	ctx := context.Background()
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: email})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, orgRole); err != nil {
		t.Fatal(err)
	}
	for project, role := range grants {
		if _, _, err := f.org.SetGrant(ctx, project, user.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	secret, err := f.st.CreateSession(ctx, user.ID, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.Viewer(ctx, secret, f.orgID)
	if err != nil {
		t.Fatal(err)
	}
	return v.Principal()
}

// token is an API token with the scopes, restricted to a project when project is not empty, as AuthenticateToken
// resolves it.
func (f *accessFixture) token(t *testing.T, name, project string) model.Principal {
	t.Helper()
	ctx := context.Background()
	_, secret, err := f.org.CreateToken(ctx, name, []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, project)
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.AuthenticateToken(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// accessPrincipal names a principal and what it is expected to reach.
type accessPrincipal struct {
	name      string
	p         model.Principal
	reachShop bool
	reachBlog bool
	shopRole  model.Role // the role in the shop project, where it is reached
}

func (f *accessFixture) principals(t *testing.T) []accessPrincipal {
	t.Helper()
	return []accessPrincipal{
		{"owner", f.person(t, "owner@example.test", model.RoleOwner, nil), true, true, model.RoleOwner},
		{"admin", f.person(t, "admin@example.test", model.RoleAdmin, nil), true, true, model.RoleOwner},
		{"operator with operator grant", f.person(t, "op@example.test", model.RoleOperator,
			map[string]model.Role{f.shop.ID: model.RoleOperator}), true, false, model.RoleOperator},
		{"operator with viewer grant", f.person(t, "opv@example.test", model.RoleOperator,
			map[string]model.Role{f.shop.ID: model.RoleViewer}), true, false, model.RoleViewer},
		{"viewer with admin grant", f.person(t, "viewer@example.test", model.RoleViewer,
			map[string]model.Role{f.shop.ID: model.RoleAdmin}), true, false, model.RoleViewer},
		{"operator with no grant", f.person(t, "none@example.test", model.RoleOperator, nil), false, false, ""},
		{"restricted token", f.token(t, "restricted", f.shop.ID), true, false, model.RoleAdmin},
		{"unrestricted token", f.token(t, "free", ""), true, true, model.RoleOwner},
	}
}

func TestReachIsFilledAtAuthentication(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	for _, tc := range f.principals(t) {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.p.Reach.Reaches(f.shop.ID); got != tc.reachShop {
				t.Errorf("reaches the shop = %v, want %v", got, tc.reachShop)
			}
			if got := tc.p.Reach.Reaches(f.blog.ID); got != tc.reachBlog {
				t.Errorf("reaches the blog = %v, want %v", got, tc.reachBlog)
			}
			if tc.reachShop && tc.p.Reach.RoleIn(f.shop.ID) != tc.shopRole {
				t.Errorf("role in the shop = %q, want %q", tc.p.Reach.RoleIn(f.shop.ID), tc.shopRole)
			}
		})
	}
	t.Run("a principal with a zero reach lists no project and resolves none", func(t *testing.T) {
		ctx := context.Background()
		zero := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "zero"}}
		projects, err := f.svc.ListProjects(ctx, zero)
		if err != nil || len(projects) != 0 {
			t.Errorf("ListProjects = %v, %v; want none", projects, err)
		}
		if _, err := f.svc.ResolveProject(ctx, zero, f.shop.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveProject = %v, want ErrNotFound", err)
		}
	})
}

func TestViewerMakesOneGrantRead(t *testing.T) {
	ctx := context.Background()
	f, counter := newCountedFixture(t)
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: "op@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	secret, err := f.st.CreateSession(ctx, user.ID, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []struct {
		role model.Role
		want int
	}{{model.RoleOperator, 1}, {model.RoleAdmin, 0}} {
		t.Run(string(role.role), func(t *testing.T) {
			if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, role.role); err != nil {
				t.Fatal(err)
			}
			before := counter.count("FROM project_members")
			if _, err := f.Viewer(ctx, secret, f.orgID); err != nil {
				t.Fatal(err)
			}
			if got := counter.count("FROM project_members") - before; got != role.want {
				t.Errorf("Viewer made %d grant reads, want %d", got, role.want)
			}
		})
	}
}

// expectReach is what a read or a write on project is expected to answer for a principal.
func (tc accessPrincipal) expectation(project, shopID string, write bool) string {
	reaches := tc.reachBlog
	role := model.RoleOwner
	if project == shopID {
		reaches, role = tc.reachShop, tc.shopRole
	}
	switch {
	case !reaches:
		return "notfound"
	case write && role == model.RoleViewer:
		return "forbidden"
	}
	return "ok"
}

func verdict(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, store.ErrNotFound):
		return "notfound"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	}
	return "error: " + err.Error()
}

func TestResolvingReadsAreNarrowedByReach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	type target struct {
		project model.Project
		env     model.Environment
		app     string
	}
	production := func(project model.Project) model.Environment {
		env, err := f.org.EnvironmentByName(ctx, project.ID, "production")
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	targets := []target{{f.shop, production(f.shop), f.shopApp}, {f.blog, production(f.blog), f.blogApp}}
	reads := []struct {
		name string
		do   func(p model.Principal, tg target) error
	}{
		{"ResolveProject", func(p model.Principal, tg target) error {
			_, err := f.svc.ResolveProject(ctx, p, tg.project.Name)
			return err
		}},
		{"ResolveEnvironment", func(p model.Principal, tg target) error {
			_, err := f.svc.ResolveEnvironment(ctx, p, tg.project.ID, "production")
			return err
		}},
		{"ResolveApplication", func(p model.Principal, tg target) error {
			_, err := f.svc.ResolveApplication(ctx, p, tg.env.ID, tg.app)
			return err
		}},
	}
	for _, pr := range f.principals(t) {
		for _, read := range reads {
			for _, tg := range targets {
				t.Run(pr.name+"/"+read.name+"/"+tg.project.Name, func(t *testing.T) {
					want := pr.expectation(tg.project.ID, f.shop.ID, false)
					if got := verdict(read.do(pr.p, tg)); got != want {
						t.Errorf("answered %s, want %s", got, want)
					}
				})
			}
		}
	}
}

func TestListingsLeaveOutUnreachedProjects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	for _, pr := range f.principals(t) {
		t.Run(pr.name, func(t *testing.T) {
			wantProjects := 0
			for _, reached := range []bool{pr.reachShop, pr.reachBlog} {
				if reached {
					wantProjects++
				}
			}
			projects, err := f.svc.ListProjects(ctx, pr.p)
			if err != nil || len(projects) != wantProjects {
				t.Errorf("ListProjects = %d, %v; want %d", len(projects), err, wantProjects)
			}
			for project, reached := range map[string]bool{f.shop.ID: pr.reachShop, f.blog.ID: pr.reachBlog} {
				envs, err := f.svc.ListEnvironments(ctx, pr.p, project)
				if err != nil || (len(envs) != 0) != reached {
					t.Errorf("ListEnvironments(%s) = %d, %v; want some is %v", project, len(envs), err, reached)
				}
			}
			apps, err := f.svc.ListApplications(ctx, pr.p, store.ApplicationFilter{})
			if err != nil || len(apps) != wantProjects {
				t.Errorf("ListApplications = %d, %v; want %d", len(apps), err, wantProjects)
			}
			onHost, err := f.svc.ApplicationsOnHost(ctx, pr.p, f.host.ID)
			if err != nil || len(onHost) != wantProjects {
				t.Errorf("ApplicationsOnHost = %d, %v; want %d", len(onHost), err, wantProjects)
			}
			envs, err := f.svc.ListEnvironments(ctx, pr.p, "")
			if err != nil || len(envs) != 2*wantProjects {
				t.Errorf("ListEnvironments = %d, %v; want %d", len(envs), err, 2*wantProjects)
			}
			hosts, err := f.svc.ListHosts(ctx, pr.p)
			if err != nil || len(hosts) != 1 {
				t.Errorf("ListHosts = %d, %v; a host stays visible to every principal", len(hosts), err)
			}
		})
	}
	t.Run("a member with none lists empty slices, not nil", func(t *testing.T) {
		none := f.person(t, "empty@example.test", model.RoleViewer, nil)
		projects, err := f.svc.ListProjects(ctx, none)
		if err != nil || projects == nil || len(projects) != 0 {
			t.Errorf("ListProjects = %#v, %v", projects, err)
		}
		apps, err := f.svc.ListApplications(ctx, none, store.ApplicationFilter{})
		if err != nil || apps == nil || len(apps) != 0 {
			t.Errorf("ListApplications = %#v, %v", apps, err)
		}
	})
}

func TestWritesNeedTheEffectiveRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	type target struct {
		project model.Project
		env     model.Environment
		app     string
	}
	production := func(project model.Project) model.Environment {
		env, err := f.org.EnvironmentByName(ctx, project.ID, "production")
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	targets := []target{{f.shop, production(f.shop), f.shopApp}, {f.blog, production(f.blog), f.blogApp}}
	// Each removal has a target of its own to remove, whoever asks.
	environment := func(tg target) string {
		t.Helper()
		id := rand.Text()
		storetest.Exec(t, f.st, `INSERT INTO environments (id, org_id, project_id, name, created_at)
			VALUES ($1, $2, $3, $1, now())`, id, f.orgID, tg.project.ID)
		return id
	}
	writes := []struct {
		name string
		do   func(p model.Principal, tg target) error
	}{
		{"SetTag at the application", func(p model.Principal, tg target) error {
			return f.svc.SetTag(ctx, p, model.TagApplication, tg.app, "x")
		}},
		{"SetTag at the project", func(p model.Principal, tg target) error {
			return f.svc.SetTag(ctx, p, model.TagProject, tg.project.ID, "x")
		}},
		{"DeleteApplication", func(p model.Principal, tg target) error {
			env, err := f.org.EnvironmentByName(ctx, tg.project.ID, "production")
			if err != nil {
				return err
			}
			return f.svc.DeleteApplication(ctx, p, storetest.Application(t, f.st, env, rand.Text()))
		}},
		{"DeleteEnvironment", func(p model.Principal, tg target) error {
			return f.svc.DeleteEnvironment(ctx, p, environment(tg))
		}},
	}
	for _, pr := range f.principals(t) {
		for _, w := range writes {
			for _, tg := range targets {
				t.Run(pr.name+"/"+w.name+"/"+tg.project.Name, func(t *testing.T) {
					want := pr.expectation(tg.project.ID, f.shop.ID, true)
					if got := verdict(w.do(pr.p, tg)); got != want {
						t.Errorf("answered %s, want %s", got, want)
					}
				})
			}
		}
	}

	t.Run("a refused removal of a project removes nothing", func(t *testing.T) {
		viewer := f.person(t, "remover-viewer@example.test", model.RoleOperator,
			map[string]model.Role{f.shop.ID: model.RoleViewer})
		none := f.person(t, "remover-none@example.test", model.RoleOperator, nil)
		before := storetest.Rows(t, f.st)
		if err := f.svc.DeleteProject(ctx, viewer, f.shop.ID); !errors.Is(err, ErrForbidden) {
			t.Errorf("DeleteProject by a viewer = %v, want ErrForbidden", err)
		}
		if err := f.svc.DeleteProject(ctx, none, f.shop.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteProject by a member with no grant = %v, want ErrNotFound", err)
		}
		if !maps.Equal(storetest.Rows(t, f.st), before) {
			t.Error("a refused removal changed a row")
		}
	})
}

func TestGrantManagementNeedsEveryProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	target := f.person(t, "target@example.test", model.RoleOperator, nil)
	consented := model.Principal{
		OrgID: f.orgID, Token: &model.Token{Name: "consented", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachProjects(map[string]model.Role{f.shop.ID: model.RoleOperator}),
	}
	tests := []struct {
		name  string
		p     model.Principal
		wants error
		msg   string
	}{
		{"owner", f.person(t, "o1@example.test", model.RoleOwner, nil), nil, ""},
		{"admin", f.person(t, "a1@example.test", model.RoleAdmin, nil), nil, ""},
		{"unrestricted token", f.token(t, "u1", ""), nil, ""},
		{"operator", f.person(t, "op1@example.test", model.RoleOperator,
			map[string]model.Role{f.shop.ID: model.RoleOperator}), ErrForbidden, ""},
		{"viewer", f.person(t, "v1@example.test", model.RoleViewer, nil), ErrForbidden, ""},
		{"restricted token", f.token(t, "r1", f.shop.ID), ErrTokenRestricted, "forbidden: token is restricted to a project"},
		{"a token that reaches one project without a restriction", consented, ErrNeedsEveryProject,
			"forbidden: this needs access to every project"},
	}
	for _, tc := range tests {
		doors := []struct {
			name string
			do   func() error
		}{
			{"list", func() error { _, err := f.svc.ProjectMembers(ctx, tc.p, ""); return err }},
			{"grant", func() error {
				_, _, err := f.svc.GrantProjectAccess(ctx, tc.p, f.shop.Name, target.User.Email, model.RoleViewer)
				return err
			}},
			{"revoke", func() error { return f.svc.RevokeProjectAccess(ctx, tc.p, f.shop.Name, target.User.Email) }},
		}
		for _, d := range doors {
			t.Run(tc.name+"/"+d.name, func(t *testing.T) {
				err := d.do()
				if tc.wants == nil {
					if err != nil && !errors.Is(err, store.ErrNotFound) {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				if !errors.Is(err, tc.wants) {
					t.Fatalf("answered %v, want %v", err, tc.wants)
				}
				if tc.msg != "" && err.Error() != tc.msg {
					t.Errorf("message = %q, want %q", err.Error(), tc.msg)
				}
			})
		}
	}
}
