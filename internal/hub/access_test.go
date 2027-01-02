package hub

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// accessFixture is two projects, one application in each, a variable at every scope, a task and a database in each,
// and the principals a grant can produce.
type accessFixture struct {
	*projectFixture
	shop, blog         model.Project
	shopApp, blogApp   model.Application
	shopTask, blogTask model.ApplicationTask
	shopDB, blogDB     model.Database
	orgVariable        model.Variable
	projectVariable    map[string]model.Variable
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	ctx := context.Background()
	f := &accessFixture{projectFixture: newProjectFixture(t), projectVariable: map[string]model.Variable{}}
	f.shop = f.project
	var err error
	if f.blog, err = f.svc.AddProject(ctx, f.actor, "blog", ""); err != nil {
		t.Fatal(err)
	}
	blogEnv, err := f.svc.ResolveEnvironment(ctx, f.actor, f.blog.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	add := func(project model.Project, env model.Environment, name string) (model.Application, model.ApplicationTask, model.Database) {
		app, err := f.svc.AddApplication(ctx, f.actor, model.Application{
			ProjectID: project.ID, EnvironmentID: env.ID, Name: name, Kind: model.KindCompose,
			Source: model.SourceOf(model.KindCompose, "github.com/acme/"+name), Hosts: []string{"web-1"},
		})
		if err != nil {
			t.Fatalf("AddApplication(%s): %v", name, err)
		}
		task, err := f.org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: app.ID, Name: "nightly", Argv: []string{"echo", "hi"}, Schedule: "every 1h", Enabled: true,
		})
		if err != nil {
			t.Fatalf("AddApplicationTask(%s): %v", name, err)
		}
		db, err := f.org.AddDatabase(ctx, model.Database{
			ProjectID: project.ID, EnvironmentID: env.ID, HostID: f.host.ID, Name: name + "_db",
			Engine: model.EnginePostgreSQL, Version: "16",
		}, "pw")
		if err != nil {
			t.Fatalf("AddDatabase(%s): %v", name, err)
		}
		if _, err := f.svc.SetVariable(ctx, f.actor, model.Variable{
			Scope: model.ProjectScope, ScopeID: project.ID, Name: "FROM_" + name, Value: "v",
		}); err != nil {
			t.Fatal(err)
		}
		return app, task, db
	}
	f.shopApp, f.shopTask, f.shopDB = add(f.shop, f.env, "storefront")
	f.blogApp, f.blogTask, f.blogDB = add(f.blog, blogEnv, "journal")
	if f.orgVariable, err = f.svc.SetVariable(ctx, f.actor, model.Variable{
		Scope: model.OrganizationScope, Name: "ORG_WIDE", Value: "v",
	}); err != nil {
		t.Fatal(err)
	}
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
	case errors.Is(err, ErrMonitorOnly):
		return "refused"
	}
	return "error: " + err.Error()
}

func TestResolvingReadsAreNarrowedByReach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	type target struct {
		project model.Project
		app     model.Application
		task    model.ApplicationTask
		db      model.Database
	}
	targets := []target{{f.shop, f.shopApp, f.shopTask, f.shopDB}, {f.blog, f.blogApp, f.blogTask, f.blogDB}}
	reads := []struct {
		name string
		do   func(p model.Principal, tg target) error
	}{
		{"ResolveProject", func(p model.Principal, tg target) error {
			_, err := f.svc.ResolveProject(ctx, p, tg.project.Name)
			return err
		}},
		{"Application", func(p model.Principal, tg target) error { _, err := f.svc.Application(ctx, p, tg.app.ID); return err }},
		{"ResolveEnvironment", func(p model.Principal, tg target) error {
			_, err := f.svc.ResolveEnvironment(ctx, p, tg.project.ID, "production")
			return err
		}},
		{"Domains", func(p model.Principal, tg target) error { _, err := f.svc.Domains(ctx, p, tg.app.ID); return err }},
		{"Deployments", func(p model.Principal, tg target) error {
			_, err := f.svc.Deployments(ctx, p, tg.app.ID, 10)
			return err
		}},
		{"ListApplicationTasks", func(p model.Principal, tg target) error {
			_, err := f.svc.ListApplicationTasks(ctx, p, tg.app.ID)
			return err
		}},
		{"ResolvedVariables", func(p model.Principal, tg target) error {
			_, err := f.svc.ResolvedVariables(ctx, p, tg.app.ID)
			return err
		}},
		{"Database", func(p model.Principal, tg target) error { _, err := f.svc.Database(ctx, p, tg.db.ID); return err }},
		{"BackupSchedule", func(p model.Principal, tg target) error {
			_, err := f.svc.BackupSchedule(ctx, p, tg.db.ID)
			if errors.Is(err, store.ErrNotFound) && f.org != nil {
				// no schedule is a not found of its own; the project check is the first read
				if _, derr := f.svc.Database(ctx, p, tg.db.ID); derr == nil {
					return nil
				}
			}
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
			apps, err := f.svc.ListApplications(ctx, pr.p, store.ApplicationFilter{})
			if err != nil || len(apps) != wantProjects {
				t.Errorf("ListApplications = %d, %v; want %d", len(apps), err, wantProjects)
			}
			onHost, err := f.svc.ApplicationsOnHost(ctx, pr.p, f.host.ID)
			if err != nil || len(onHost) != wantProjects {
				t.Errorf("ApplicationsOnHost = %d, %v; want %d", len(onHost), err, wantProjects)
			}
			tasks, err := f.svc.ListAllApplicationTasks(ctx, pr.p)
			if err != nil || len(tasks) != wantProjects {
				t.Errorf("ListAllApplicationTasks = %d, %v; want %d", len(tasks), err, wantProjects)
			}
			dbs, err := f.svc.Databases(ctx, pr.p, "")
			if err != nil || len(dbs) != wantProjects {
				t.Errorf("Databases = %d, %v; want %d", len(dbs), err, wantProjects)
			}
			envs, err := f.svc.ListEnvironments(ctx, pr.p, "")
			if err != nil || len(envs) != 2*wantProjects {
				t.Errorf("ListEnvironments = %d, %v; want %d", len(envs), err, 2*wantProjects)
			}
			vars, err := f.svc.Variables(ctx, pr.p, store.VariableFilter{})
			// the organization's variable is always listed, and each reached project's own
			if err != nil || len(vars) != 1+wantProjects {
				t.Errorf("Variables = %d, %v; want %d", len(vars), err, 1+wantProjects)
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
		tasks, err := f.svc.ListAllApplicationTasks(ctx, none)
		if err != nil || tasks == nil {
			t.Errorf("ListAllApplicationTasks = %#v, %v", tasks, err)
		}
	})
}

func TestWritesNeedTheEffectiveRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	type target struct {
		project model.Project
		app     model.Application
	}
	targets := []target{{f.shop, f.shopApp}, {f.blog, f.blogApp}}
	writes := []struct {
		name string
		act  bool // refused to everyone whose role would do
		do   func(p model.Principal, tg target) error
	}{
		{"SetVariable at the application", false, func(p model.Principal, tg target) error {
			_, err := f.svc.SetVariable(ctx, p, model.Variable{
				Scope: model.ApplicationScope, ScopeID: tg.app.ID, Name: "A", Value: "1"})
			return err
		}},
		{"SetVariable at the project", false, func(p model.Principal, tg target) error {
			_, err := f.svc.SetVariable(ctx, p, model.Variable{
				Scope: model.ProjectScope, ScopeID: tg.project.ID, Name: "P", Value: "1"})
			return err
		}},
		{"AddEnvironment", false, func(p model.Principal, tg target) error {
			_, err := f.svc.AddEnvironment(ctx, p, tg.project.ID, "env-"+string(p.Reach.RoleIn(tg.project.ID))+p.Actor())
			return err
		}},
		{"AddApplicationTask", true, func(p model.Principal, tg target) error {
			_, err := f.svc.AddApplicationTask(ctx, p, tg.app, model.ApplicationTask{
				Name: "t-" + p.Actor(), Argv: []string{"true"}, Schedule: "every 1h", Enabled: true})
			return err
		}},
		{"SetTag at the application", false, func(p model.Principal, tg target) error {
			return f.svc.SetTag(ctx, p, model.TagApplication, tg.app.ID, "x")
		}},
		{"CreateHookSecret", true, func(p model.Principal, tg target) error {
			_, err := f.svc.CreateHookSecret(ctx, p, tg.app)
			return err
		}},
		{"SetApplicationSettings", false, func(p model.Principal, tg target) error {
			_, err := f.svc.SetApplicationSettings(ctx, p, tg.app, model.RuntimeSettings{})
			return err
		}},
		{"UpdateProject", false, func(p model.Principal, tg target) error {
			_, err := f.svc.UpdateProject(ctx, p, tg.project.ID, tg.project.Name, "d")
			return err
		}},
	}
	for _, pr := range f.principals(t) {
		for _, w := range writes {
			for _, tg := range targets {
				t.Run(pr.name+"/"+w.name+"/"+tg.project.Name, func(t *testing.T) {
					want := pr.expectation(tg.project.ID, f.shop.ID, true)
					if w.act && want == "ok" {
						want = "refused"
					}
					if got := verdict(w.do(pr.p, tg)); got != want {
						t.Errorf("answered %s, want %s", got, want)
					}
				})
			}
		}
	}

	t.Run("a refused deploy queues nothing", func(t *testing.T) {
		viewer := f.person(t, "deployer-viewer@example.test", model.RoleOperator,
			map[string]model.Role{f.shop.ID: model.RoleViewer})
		app, _ := f.svc.Application(ctx, viewer, f.shopApp.ID)
		before, _ := f.svc.Deployments(ctx, f.actor, f.shopApp.ID, 10)
		if _, err := f.svc.Deploy(ctx, viewer, app, "", ""); !errors.Is(err, ErrForbidden) {
			t.Fatalf("Deploy = %v, want ErrForbidden", err)
		}
		after, _ := f.svc.Deployments(ctx, f.actor, f.shopApp.ID, 10)
		if len(after) != len(before) {
			t.Errorf("a refused deploy left %d new rows", len(after)-len(before))
		}
		none := f.person(t, "deployer-none@example.test", model.RoleOperator, nil)
		if _, err := f.svc.Deploy(ctx, none, f.shopApp, "", ""); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Deploy by a member with no grant = %v, want ErrNotFound", err)
		}
	})
}

func TestOrganizationScopeVariablesNeedEveryProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	principals := []struct {
		name  string
		p     model.Principal
		write bool
	}{
		{"owner", f.person(t, "o@example.test", model.RoleOwner, nil), true},
		{"operator with one grant", f.person(t, "g@example.test", model.RoleOperator,
			map[string]model.Role{f.shop.ID: model.RoleOperator}), false},
		{"restricted token", f.token(t, "r", f.shop.ID), false},
		{"unrestricted token", f.token(t, "u", ""), true},
	}
	for i, tc := range principals {
		suffix := fmt.Sprint(i)
		writes := []struct {
			name string
			do   func() error
		}{
			{"set", func() error {
				_, err := f.svc.SetVariable(ctx, tc.p, model.Variable{Scope: model.OrganizationScope, Name: "SET_" + suffix, Value: "1"})
				return err
			}},
			{"import", func() error {
				_, err := f.svc.ImportVariables(ctx, tc.p, model.OrganizationScope, "", "IMP_"+suffix+"=1", false, false)
				return err
			}},
			{"delete", func() error {
				v, err := f.svc.SetVariable(ctx, f.actor, model.Variable{Scope: model.OrganizationScope, Name: "DEL_" + suffix, Value: "1"})
				if err != nil {
					return err
				}
				return f.svc.DeleteVariable(ctx, tc.p, v.ID)
			}},
		}
		for _, w := range writes {
			t.Run(tc.name+"/"+w.name, func(t *testing.T) {
				err := w.do()
				if tc.write && err != nil {
					t.Fatalf("refused: %v", err)
				}
				if !tc.write && !errors.Is(err, ErrForbidden) {
					t.Fatalf("answered %v, want ErrForbidden", err)
				}
			})
		}
		t.Run(tc.name+"/still lists them", func(t *testing.T) {
			vars, err := f.svc.Variables(ctx, tc.p, store.VariableFilter{Scope: model.OrganizationScope})
			if err != nil || len(vars) == 0 {
				t.Errorf("Variables = %d, %v; want the organization's variables", len(vars), err)
			}
		})
	}
	t.Run("a refused delete leaves the variable", func(t *testing.T) {
		op := f.person(t, "keep@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})
		if err := f.svc.DeleteVariable(ctx, op, f.orgVariable.ID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v", err)
		}
		if _, err := f.org.VariableByID(ctx, f.orgVariable.ID); err != nil {
			t.Errorf("the variable is gone: %v", err)
		}
	})
	t.Run("a project-scope write by the operator on its project is unchanged", func(t *testing.T) {
		op := f.person(t, "scoped@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})
		if _, err := f.svc.SetVariable(ctx, op, model.Variable{
			Scope: model.ProjectScope, ScopeID: f.shop.ID, Name: "MINE", Value: "1"}); err != nil {
			t.Errorf("SetVariable: %v", err)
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
			{"create a project", func() error { _, err := f.svc.AddProject(ctx, tc.p, "p-"+tc.name, ""); return err }},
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

func TestRunbooksAreCheckedAgainstTheReachOfRequesterAndApprover(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	owner := f.person(t, "rb-owner@example.test", model.RoleOwner, nil)
	operator := f.person(t, "rb-op@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})
	plan := func(name string, app model.Application) model.Runbook {
		rb, err := f.org.AddRunbook(ctx, model.Runbook{Name: name, Steps: []model.RunbookStep{
			{Kind: model.StepDeployApplication, Application: app.ID, NeedsApproval: true}}})
		if err != nil {
			t.Fatalf("CreateRunbook: %v", err)
		}
		return rb
	}
	blogPlan, shopPlan := plan("deploy-blog", f.blogApp), plan("deploy-shop", f.shopApp)

	t.Run("a run naming an application the requester does not reach is refused before it is queued", func(t *testing.T) {
		if _, err := f.svc.StartRunbook(ctx, operator, blogPlan.Name); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("StartRunbook = %v, want ErrNotFound", err)
		}
		runs, err := f.svc.RunbookRuns(ctx, owner, blogPlan.Name, 10)
		if err != nil || len(runs) != 0 {
			t.Errorf("%d runs were queued, %v", len(runs), err)
		}
	})
	t.Run("a run naming a reached application is refused as every act is", func(t *testing.T) {
		if _, err := f.svc.StartRunbook(ctx, operator, shopPlan.Name); !errors.Is(err, ErrMonitorOnly) {
			t.Fatalf("StartRunbook = %v, want ErrMonitorOnly", err)
		}
	})
	t.Run("an approver who does not reach the application is refused", func(t *testing.T) {
		run, err := f.org.AddRunbookRun(ctx, blogPlan.ID, "owner", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.ApproveRun(ctx, operator, run.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("ApproveRun = %v, want ErrNotFound", err)
		}
		got, err := f.svc.RunbookRun(ctx, owner, run.ID)
		if err != nil || got.Status != model.RunPendingApproval {
			t.Errorf("the run is %s, %v; want it still pending", got.Status, err)
		}
	})
}
