package hub

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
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

func (f *placementFixture) provision(p model.Principal, name, project, environment string) (model.CloudServer, error) {
	return f.svc.ProvisionServer(context.Background(), p, ProvisionRequest{
		Credential: f.cred.ID, Name: name, Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
		Project: project, Environment: environment,
	})
}

func (f *placementFixture) hostCount(t *testing.T) int {
	t.Helper()
	hosts, err := f.org.ListHosts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(hosts)
}

func TestProvisionServerPlacementByPrincipal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	probe := newPlacementFixture(t)
	requests := []struct {
		name, project, environment string
	}{
		{"no placement", "", ""},
		{"shop", "shop", ""},
		{"shop and production", "shop", "production"},
		{"shop and billing's environment", "shop", probe.billingProd.ID},
		{"production alone", "", "production"},
	}
	// want[request][principal]: nil is a placed or unplaced server.
	type outcome struct {
		err     error
		project bool // the stored row names shop
		env     bool
	}
	ok := func(project, env bool) outcome { return outcome{project: project, env: env} }
	refused := func(err error) outcome { return outcome{err: err} }
	want := [][]outcome{
		// owner, operator, viewer grant, no grant, restricted, unrestricted
		{ok(false, false), ok(false, false), ok(false, false), ok(false, false),
			refused(ErrTokenRestricted), ok(false, false)},
		{ok(true, false), ok(true, false), refused(ErrForbidden), refused(store.ErrNotFound),
			refused(ErrTokenRestricted), ok(true, false)},
		{ok(true, true), ok(true, true), refused(ErrForbidden), refused(store.ErrNotFound),
			refused(ErrTokenRestricted), ok(true, true)},
		{refused(store.ErrNotFound), refused(store.ErrNotFound), refused(ErrForbidden), refused(store.ErrNotFound),
			refused(ErrTokenRestricted), refused(store.ErrNotFound)},
		{refused(ErrEnvironmentNeedsProject), refused(ErrEnvironmentNeedsProject),
			refused(ErrEnvironmentNeedsProject), refused(ErrEnvironmentNeedsProject),
			refused(ErrTokenRestricted), refused(ErrEnvironmentNeedsProject)},
	}
	for ri, req := range requests {
		for pi := range probe.principals {
			name := req.name + "/" + probe.principals[pi].name
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newPlacementFixture(t)
				p := f.principals[pi].p
				environment := req.environment
				if environment == probe.billingProd.ID {
					environment = f.billingProd.ID
				}
				got, err := f.provision(p, "web-1", req.project, environment)
				w := want[ri][pi]
				if w.err != nil {
					if !errors.Is(err, w.err) {
						t.Fatalf("error = %v, want %v", err, w.err)
					}
					if f.hostCount(t) != 0 || f.provider.nextID != 0 || len(f.events(t, model.EventAction)) != 1 {
						t.Errorf("a refused request created something: hosts %d, creates %d, actions %d",
							f.hostCount(t), f.provider.nextID, len(f.events(t, model.EventAction)))
					}
					return
				}
				if err != nil {
					t.Fatalf("ProvisionServer: %v", err)
				}
				stored, err := f.org.CloudServerByID(ctx, got.ID)
				if err != nil {
					t.Fatal(err)
				}
				wantProject, wantEnv := "", ""
				if w.project {
					wantProject = f.shop.ID
				}
				if w.env {
					wantEnv = f.shopProd.ID
				}
				if stored.ProjectID != wantProject || stored.EnvironmentID != wantEnv {
					t.Errorf("stored placement = %q/%q, want %q/%q", stored.ProjectID, stored.EnvironmentID, wantProject, wantEnv)
				}
			})
		}
	}
}

func TestProvisionServerPlacementDeletedWhileCreating(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newPlacementFixture(t)
	f.provider.onCreate = func() {
		if err := f.org.DeleteProject(ctx, f.shop.ID); err != nil {
			t.Errorf("DeleteProject: %v", err)
		}
	}
	_, err := f.provision(f.principals[0].p, "web-1", "shop", "production")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ProvisionServer = %v, want ErrNotFound", err)
	}
	if len(f.provider.servers) != 0 {
		t.Errorf("the provider still holds %d servers, want the created one deleted", len(f.provider.servers))
	}
	if f.hostCount(t) != 0 {
		t.Error("the host was not removed")
	}
	servers, _ := f.org.ListCloudServers(ctx)
	if len(servers) != 0 {
		t.Errorf("%d cloud server rows, want none", len(servers))
	}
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
		srv, err := f.provision(owner, tc.name, tc.project, tc.env)
		if err != nil {
			t.Fatalf("provision %s: %v", tc.name, err)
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

func TestRebootServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	reboot := func(t *testing.T) (*placementFixture, model.CloudServer) {
		t.Helper()
		f := newPlacementFixture(t)
		srv, err := f.provision(f.principals[0].p, "web-1", "billing", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.org.SetCloudServerStatus(ctx, srv.ID, model.CloudServerRunning, "203.0.113.5"); err != nil {
			t.Fatal(err)
		}
		return f, srv
	}

	t.Run("a running server is rebooted once, by its provider id, with the action first", func(t *testing.T) {
		t.Parallel()
		f, srv := reboot(t)
		got, err := f.svc.RebootServer(ctx, f.principals[1].p, "web-1") // granted on shop only; the server is in billing
		if err != nil {
			t.Fatalf("RebootServer: %v", err)
		}
		if got.ID != srv.ID || got.Status != model.CloudServerRunning {
			t.Errorf("answered %+v", got)
		}
		if calls := f.provider.rebootCalls(); len(calls) != 1 || calls[0] != srv.ProviderID {
			t.Errorf("provider reboots = %v, want [%s]", calls, srv.ProviderID)
		}
		events, err := f.svc.Events(ctx, f.principals[0].p, store.EventFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, e := range events {
			if e.Kind == model.EventAction && e.Actor == "op" && e.Message == "cloud server web-1 reboot requested by op" {
				kinds = append(kinds, "action")
			}
			if e.Kind == model.EventServerRebooted {
				if e.HostID != srv.HostID || e.Message != "cloud server web-1 reboot accepted by hetzner" {
					t.Errorf("server_rebooted = %+v", e)
				}
				kinds = append(kinds, "rebooted")
			}
		}
		// Events are newest first.
		if len(kinds) != 2 || kinds[0] != "rebooted" || kinds[1] != "action" {
			t.Errorf("events = %v, want the action followed by server_rebooted", kinds)
		}
		after, _ := f.org.CloudServerByID(ctx, srv.ID)
		if after.Status != model.CloudServerRunning {
			t.Errorf("status = %q after the reboot", after.Status)
		}
	})

	for _, status := range []model.CloudServerStatus{
		model.CloudServerCreating, model.CloudServerDeleting, model.CloudServerDeleted, model.CloudServerFailed,
	} {
		t.Run("a "+string(status)+" server is refused", func(t *testing.T) {
			t.Parallel()
			f, srv := reboot(t)
			if err := f.org.SetCloudServerStatus(ctx, srv.ID, status, ""); err != nil {
				t.Fatal(err)
			}
			actions := len(f.events(t, model.EventAction))
			_, err := f.svc.RebootServer(ctx, f.principals[0].p, srv.ID)
			if !errors.Is(err, ErrServerNotRunning) {
				t.Fatalf("RebootServer = %v, want ErrServerNotRunning", err)
			}
			if want := "cloud server web-1 is " + string(status) + ", not running"; err.Error() != want {
				t.Errorf("message = %q, want %q", err.Error(), want)
			}
			if len(f.provider.rebootCalls()) != 0 || len(f.events(t, model.EventAction)) != actions ||
				len(f.events(t, model.EventServerRebooted)) != 0 {
				t.Error("a refused reboot called the provider or wrote an event")
			}
		})
	}

	t.Run("another organization's server is not found", func(t *testing.T) {
		t.Parallel()
		f, srv := reboot(t)
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		stranger := model.Principal{OrgID: other.ID, Token: f.principals[5].p.Token, Reach: model.ReachAll()}
		if _, err := f.svc.RebootServer(ctx, stranger, srv.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RebootServer = %v, want ErrNotFound", err)
		}
		if len(f.provider.rebootCalls()) != 0 {
			t.Error("the provider was asked")
		}
	})

	t.Run("a restricted token is refused before anything", func(t *testing.T) {
		t.Parallel()
		f, srv := reboot(t)
		if _, err := f.svc.RebootServer(ctx, f.principals[4].p, srv.ID); !errors.Is(err, ErrTokenRestricted) {
			t.Errorf("RebootServer = %v, want ErrTokenRestricted", err)
		}
		if len(f.provider.rebootCalls()) != 0 || len(f.events(t, model.EventServerRebooted)) != 0 {
			t.Error("a refused reboot called the provider or wrote an event")
		}
	})

	t.Run("a provider that refuses leaves the action and no server_rebooted", func(t *testing.T) {
		t.Parallel()
		f, srv := reboot(t)
		f.provider.rebootErr = &cloud.Error{Provider: "fake", Status: http.StatusServiceUnavailable, Message: "busy"}
		actions := len(f.events(t, model.EventAction))
		_, err := f.svc.RebootServer(ctx, f.principals[0].p, srv.ID)
		var cerr *cloud.Error
		if !errors.As(err, &cerr) || cerr.Status != http.StatusServiceUnavailable {
			t.Fatalf("RebootServer = %v, want the provider's 503", err)
		}
		if got := len(f.events(t, model.EventAction)); got != actions+1 {
			t.Errorf("action events %d -> %d, want one more", actions, got)
		}
		if len(f.events(t, model.EventServerRebooted)) != 0 {
			t.Error("server_rebooted was written for a refused reboot")
		}
		if after, _ := f.org.CloudServerByID(ctx, srv.ID); after.Status != model.CloudServerRunning {
			t.Errorf("status = %q", after.Status)
		}
	})

	t.Run("a credential in use cannot be removed from under a running server", func(t *testing.T) {
		t.Parallel()
		f, _ := reboot(t)
		err := f.org.DeleteCloudCredential(ctx, f.cred.ID)
		if !errors.Is(err, store.ErrCloudCredentialInUse) {
			t.Errorf("DeleteCloudCredential = %v, want ErrCloudCredentialInUse", err)
		}
	})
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
