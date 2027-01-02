package hub

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// placementFixture is a cloud fixture with two projects, shop and billing, and the six principals the placement
// rules are asked of.
type placementFixture struct {
	*cloudFixture
	shop, billing         model.Project
	shopProd, billingProd model.Environment
	principals            []placementPrincipal
}

type placementPrincipal struct {
	name string
	p    model.Principal
}

func newPlacementFixture(t *testing.T) *placementFixture {
	t.Helper()
	ctx := context.Background()
	f := &placementFixture{cloudFixture: newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})}
	var err error
	if f.shop, err = f.org.AddProject(ctx, "shop", ""); err != nil {
		t.Fatal(err)
	}
	if f.billing, err = f.org.AddProject(ctx, "billing", ""); err != nil {
		t.Fatal(err)
	}
	f.shopProd = f.production(t, f.shop)
	f.billingProd = f.production(t, f.billing)

	user := func(email string) *model.User { return &model.User{ID: email, Email: email} }
	token := func(name, project string) *model.Token {
		return &model.Token{Name: name, Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}, ProjectID: project}
	}
	grant := func(role model.Role) model.Reach {
		return model.ReachProjects(map[string]model.Role{f.shop.ID: role})
	}
	f.principals = []placementPrincipal{
		{"owner", model.Principal{OrgID: f.orgID, User: user("owner"), Role: model.RoleOwner, Reach: model.ReachAll()}},
		{"operator granted operator", model.Principal{
			OrgID: f.orgID, User: user("op"), Role: model.RoleOperator, Reach: grant(model.RoleOperator)}},
		{"operator granted viewer", model.Principal{
			OrgID: f.orgID, User: user("vw"), Role: model.RoleOperator, Reach: grant(model.RoleViewer)}},
		{"operator with no grant", model.Principal{
			OrgID: f.orgID, User: user("none"), Role: model.RoleOperator, Reach: model.ReachProjects(nil)}},
		{"restricted token", model.Principal{
			OrgID: f.orgID, Token: token("restricted", f.shop.ID), Reach: grant(model.RoleAdmin)}},
		{"unrestricted token", model.Principal{OrgID: f.orgID, Token: token("free", ""), Reach: model.ReachAll()}},
	}
	return f
}

// production finds the environment every new project starts with.
func (f *placementFixture) production(t *testing.T, p model.Project) model.Environment {
	t.Helper()
	envs, err := f.org.ListEnvironments(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if e.Name == "production" {
			return e
		}
	}
	t.Fatalf("project %s has no production environment", p.Name)
	return model.Environment{}
}

func TestCloudServerReadsAreNarrowedByReach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newPlacementFixture(t)
	owner := f.principals[0].p
	placed := map[string]model.CloudServer{}
	for _, tc := range []struct{ name, project, env string }{
		{"in-shop", "shop", "production"}, {"in-billing", "billing", "production"}, {"loose", "", ""},
	} {
		projectID, environmentID, err := f.svc.resolvePlacement(ctx, owner, tc.project, tc.env)
		if err != nil {
			t.Fatalf("resolvePlacement %s: %v", tc.name, err)
		}
		host, _, err := f.org.AddHost(ctx, tc.name)
		if err != nil {
			t.Fatalf("AddHost %s: %v", tc.name, err)
		}
		srv, err := f.org.AddCloudServer(ctx, model.CloudServer{
			CredentialID: f.cred.ID, Provider: model.Hetzner, ProviderID: "srv-" + tc.name, Name: tc.name,
			Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04", Status: model.CloudServerRunning, HostID: host.ID,
			ProjectID: projectID, EnvironmentID: environmentID,
		})
		if err != nil {
			t.Fatalf("AddCloudServer %s: %v", tc.name, err)
		}
		placed[tc.name] = srv
	}
	// reads[principal] is the project id each server should show, by server name.
	reads := map[string]map[string]string{
		"owner":                     {"in-shop": f.shop.ID, "in-billing": f.billing.ID, "loose": ""},
		"operator granted operator": {"in-shop": f.shop.ID, "in-billing": "", "loose": ""},
		"operator granted viewer":   {"in-shop": f.shop.ID, "in-billing": "", "loose": ""},
		"operator with no grant":    {"in-shop": "", "in-billing": "", "loose": ""},
		"restricted token":          {"in-shop": f.shop.ID, "in-billing": "", "loose": ""},
		"unrestricted token":        {"in-shop": f.shop.ID, "in-billing": f.billing.ID, "loose": ""},
	}
	before, _ := f.org.ListCloudServers(ctx)
	for _, pr := range f.principals {
		t.Run(pr.name, func(t *testing.T) {
			listed, err := f.svc.ListCloudServers(ctx, pr.p)
			if err != nil || len(listed) != 3 {
				t.Fatalf("ListCloudServers = %d servers, %v, want 3", len(listed), err)
			}
			for _, srv := range listed {
				want := reads[pr.name][srv.Name]
				if srv.ProjectID != want {
					t.Errorf("listed %s: project %q, want %q", srv.Name, srv.ProjectID, want)
				}
				if (want == "") != (srv.EnvironmentID == "") {
					t.Errorf("listed %s: environment %q with project %q", srv.Name, srv.EnvironmentID, srv.ProjectID)
				}
				byID, err := f.svc.ResolveCloudServer(ctx, pr.p, srv.ID)
				if err != nil || byID.ProjectID != want {
					t.Errorf("by id %s: %q, %v, want %q", srv.Name, byID.ProjectID, err, want)
				}
				byName, err := f.svc.ResolveCloudServer(ctx, pr.p, srv.Name)
				if err != nil || byName.ProjectID != want {
					t.Errorf("by name %s: %q, %v, want %q", srv.Name, byName.ProjectID, err, want)
				}
			}
		})
	}
	after, _ := f.org.ListCloudServers(ctx)
	if len(after) != len(before) {
		t.Fatalf("rows changed: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("a read changed the stored row %s", before[i].Name)
		}
	}
}

// TestCloudPageReadsDoNotGrowWithTheServers counts the statements of the four reads the /cloud page makes, which
// resolve every row's credential and placement from lists read once.
func TestCloudPageReadsDoNotGrowWithTheServers(t *testing.T) {
	ctx := context.Background()
	reads := func(t *testing.T, servers int) int {
		f, counter := newCountedFixture(t)
		if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
			t.Fatal(err)
		}
		p := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "t"}, Reach: model.ReachAll()}
		project, err := f.org.AddProject(ctx, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		envs, err := f.org.ListEnvironments(ctx, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < servers; i++ {
			if _, err := f.org.AddCloudServer(ctx, model.CloudServer{
				CredentialID: cred.ID, Provider: model.Hetzner, Name: "web-" + string(rune('a'+i)),
				Region: "fsn1", Size: "cx22", Image: "ubuntu", ProjectID: project.ID, EnvironmentID: envs[0].ID,
			}); err != nil {
				t.Fatal(err)
			}
		}
		before := counter.total()
		if _, err := f.ListCloudServers(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ListCloudCredentials(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ListProjects(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ListEnvironments(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
		return counter.total() - before
	}
	few, many := reads(t, 2), reads(t, 20)
	if few != many {
		t.Errorf("statements for 2 servers = %d, for 20 = %d, want the same", few, many)
	}
}
