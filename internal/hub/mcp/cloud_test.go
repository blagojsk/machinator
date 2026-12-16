package mcpserver_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeCloudProvider is this package's own minimal stand-in for a real
// provider -- create, get and delete over a map, nothing dialed.
type fakeCloudProvider struct {
	nextID  int
	servers map[string]cloud.Server

	rebooted  []string // provider ids RebootServer was called with
	rebootErr error
}

func newFakeCloudProvider() *fakeCloudProvider {
	return &fakeCloudProvider{servers: map[string]cloud.Server{}}
}

func (f *fakeCloudProvider) CreateServer(_ context.Context, req cloud.CreateRequest) (cloud.Server, error) {
	f.nextID++
	id := "srv-" + strconv.Itoa(f.nextID)
	s := cloud.Server{ID: id, Name: req.Name, Status: "running", IPv4: "203.0.113.20"}
	f.servers[id] = s
	return s, nil
}

func (f *fakeCloudProvider) GetServer(_ context.Context, id string) (cloud.Server, error) {
	s, ok := f.servers[id]
	if !ok {
		return cloud.Server{}, &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
	}
	return s, nil
}

func (f *fakeCloudProvider) DeleteServer(_ context.Context, id string) error {
	delete(f.servers, id)
	return nil
}

// RebootServer records the provider id it was asked to reboot.
func (f *fakeCloudProvider) RebootServer(_ context.Context, id string) error {
	f.rebooted = append(f.rebooted, id)
	return f.rebootErr
}

func (f *fakeCloudProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return []cloud.Option{{ID: "fsn1", Name: "Falkenstein"}},
		[]cloud.Option{{ID: "cx22", Name: "CX22"}},
		[]cloud.Option{{ID: "ubuntu-24.04", Name: "Ubuntu 24.04"}}, nil
}

// newCloudFixture is newFixture plus a Service configured to provision
// against the fake provider above.
func newCloudFixture(t *testing.T) (*fixture, *fakeCloudProvider) {
	t.Helper()
	provider := newFakeCloudProvider()
	f := newFixture(t, func(cfg *hub.Config) {
		cfg.PublicURL = "https://hub.example.com"
		cfg.CloudProviders = func(model.CloudProvider, string) (cloud.Provider, error) { return provider, nil }
	})
	installSecretsKey(t, f.st)
	return f, provider
}

// TestListCloudServersAndProvisionServerTools drives provision_server, then
// checks its act-scope gate and that list_cloud_servers reports what it
// created.
func TestListCloudServersAndProvisionServerTools(t *testing.T) {
	f, _ := newCloudFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cred, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "provision_server", map[string]any{
		"credential": cred.ID, "name": "web-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	})
	if res.IsError {
		t.Fatalf("provision_server: IsError, content = %v", res.Content)
	}
	var created model.CloudServer
	decode(t, res, &created)
	if created.Name != "web-1" || created.HostID == "" {
		t.Fatalf("provision_server = %+v", created)
	}

	t.Run("requires the act scope", func(t *testing.T) {
		readOnly := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		readCS := connect(t, readOnly)
		forbidden := callTool(t, readCS, "provision_server", map[string]any{
			"credential": cred.ID, "name": "denied", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
		})
		if !forbidden.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, forbidden); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	t.Run("list_cloud_servers reports it", func(t *testing.T) {
		listRes := callTool(t, cs, "list_cloud_servers", nil)
		if listRes.IsError {
			t.Fatalf("IsError, content = %v", listRes.Content)
		}
		var servers []model.CloudServer
		decode(t, listRes, &servers)
		if len(servers) != 1 || servers[0].ID != created.ID {
			t.Fatalf("list_cloud_servers = %+v, want [%q]", servers, created.ID)
		}
	})
}

// TestDeleteServerTool checks that delete_server requires the act scope and
// that an act principal's call removes the server's host and marks it
// deleted.
func TestDeleteServerTool(t *testing.T) {
	f, _ := newCloudFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cred, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	created, err := f.svc.ProvisionServer(ctx, actor, hub.ProvisionRequest{
		Credential: cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	readOnly := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	readCS := connect(t, readOnly)
	forbidden := callTool(t, readCS, "delete_server", map[string]any{"server": created.ID})
	if !forbidden.IsError {
		t.Fatalf("IsError = false, want true")
	}

	res := callTool(t, cs, "delete_server", map[string]any{"server": created.ID})
	if res.IsError {
		t.Fatalf("delete_server: IsError, content = %v", res.Content)
	}
	var deleted model.CloudServer
	decode(t, res, &deleted)
	if deleted.Status != model.CloudServerDeleted {
		t.Errorf("status = %q, want deleted", deleted.Status)
	}

	if _, err := f.org.HostByID(ctx, created.HostID); err == nil {
		t.Error("the host still exists after delete_server")
	}
}

// reaching is a token principal of the fixture's organization that reaches no project but the given ones.
func (f *fixture) reaching(name string, projects map[string]model.Role, scopes ...model.Scope) model.Principal {
	p := f.principal(name, scopes...)
	p.Reach = model.ReachProjects(projects)
	return p
}

// TestProvisionServerToolPlacesAServer drives the placement through the tools: a project the token's reach holds
// is stored, one it does not is the tool's not-found error, and both reads carry the placement.
func TestProvisionServerToolPlacesAServer(t *testing.T) {
	f, provider := newCloudFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cred, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatal(err)
	}
	shop, err := f.org.AddProject(ctx, "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	billing, err := f.org.AddProject(ctx, "billing", "")
	if err != nil {
		t.Fatal(err)
	}
	envs, err := f.org.ListEnvironments(ctx, shop.ID)
	if err != nil || len(envs) == 0 {
		t.Fatalf("ListEnvironments: %v, %v", envs, err)
	}
	var prod model.Environment
	for _, e := range envs {
		if e.Name == "production" {
			prod = e
		}
	}
	provision := func(cs *mcp.ClientSession, name, project string) *mcp.CallToolResult {
		return callTool(t, cs, "provision_server", map[string]any{
			"credential": cred.ID, "name": name, "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
			"project": project, "environment": "production",
		})
	}

	operator := f.reaching("operator", map[string]model.Role{shop.ID: model.RoleOperator}, model.ScopeRead, model.ScopeAct)
	cs := connect(t, mcpserver.NewServer(f.svc, operator, "v-test", nil))

	res := provision(cs, "web-1", "shop")
	if res.IsError {
		t.Fatalf("provision_server: %v", res.Content)
	}
	var created model.CloudServer
	decode(t, res, &created)
	if created.ProjectID != shop.ID || created.EnvironmentID != prod.ID {
		t.Errorf("provision_server placement = %q/%q, want %q/%q", created.ProjectID, created.EnvironmentID, shop.ID, prod.ID)
	}

	t.Run("a project the token's reach does not hold is not found", func(t *testing.T) {
		made := provider.nextID
		res := provision(cs, "web-2", "billing")
		if !res.IsError {
			t.Fatal("IsError = false, want the not-found error")
		}
		if provider.nextID != made {
			t.Error("the provider was asked to create a server")
		}
	})

	t.Run("a restricted token cannot place a server, its own project included", func(t *testing.T) {
		restricted := f.reaching("restricted", map[string]model.Role{shop.ID: model.RoleAdmin}, model.ScopeRead, model.ScopeAct)
		restricted.Token.ProjectID = shop.ID
		res := provision(connect(t, mcpserver.NewServer(f.svc, restricted, "v-test", nil)), "web-3", "shop")
		if !res.IsError || !strings.Contains(contentText(t, res), "token is restricted to a project") {
			t.Errorf("result = %v, want the restricted-token refusal", res.Content)
		}
	})

	t.Run("both reads carry the placement, narrowed to what the caller reaches", func(t *testing.T) {
		outsider := f.reaching("outsider", map[string]model.Role{billing.ID: model.RoleViewer}, model.ScopeRead)
		for _, tc := range []struct {
			who  string
			cs   *mcp.ClientSession
			want string
		}{
			{"operator", cs, shop.ID},
			{"outsider", connect(t, mcpserver.NewServer(f.svc, outsider, "v-test", nil)), ""},
		} {
			var listed []model.CloudServer
			decode(t, callTool(t, tc.cs, "list_cloud_servers", nil), &listed)
			var got model.CloudServer
			decode(t, callTool(t, tc.cs, "get_cloud_server", map[string]any{"server": "web-1"}), &got)
			if len(listed) != 1 || listed[0].ProjectID != tc.want || got.ProjectID != tc.want {
				t.Errorf("%s: list %+v, get %q, want project %q", tc.who, listed, got.ProjectID, tc.want)
			}
		}
	})
}

// TestRebootServerTool checks reboot_server: it reboots a running server at its provider, refuses one that is not
// running with its status, and refuses a restricted token with nothing asked of the provider.
func TestRebootServerTool(t *testing.T) {
	f, provider := newCloudFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cred, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatal(err)
	}
	created, err := f.svc.ProvisionServer(ctx, actor, hub.ProvisionRequest{
		Credential: cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatal(err)
	}
	cs := connect(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))

	t.Run("a creating server is refused with its status", func(t *testing.T) {
		res := callTool(t, cs, "reboot_server", map[string]any{"server": created.ID})
		if !res.IsError || !strings.Contains(contentText(t, res), "cloud server web-1 is creating, not running") {
			t.Fatalf("result = %v", res.Content)
		}
		if len(provider.rebooted) != 0 {
			t.Error("the provider was asked")
		}
	})

	if err := f.org.SetCloudServerStatus(ctx, created.ID, model.CloudServerRunning, "203.0.113.7"); err != nil {
		t.Fatal(err)
	}

	t.Run("a running server is rebooted at its provider", func(t *testing.T) {
		res := callTool(t, cs, "reboot_server", map[string]any{"server": "web-1"})
		if res.IsError {
			t.Fatalf("reboot_server: %v", res.Content)
		}
		var got model.CloudServer
		decode(t, res, &got)
		if got.ID != created.ID || got.Status != model.CloudServerRunning {
			t.Errorf("answered %+v", got)
		}
		if len(provider.rebooted) != 1 || provider.rebooted[0] != created.ProviderID {
			t.Errorf("provider reboots = %v, want [%s]", provider.rebooted, created.ProviderID)
		}
	})

	t.Run("a read-only token is refused and the provider is not asked", func(t *testing.T) {
		readCS := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
		res := callTool(t, readCS, "reboot_server", map[string]any{"server": created.ID})
		if !res.IsError || contentText(t, res) != "forbidden: token lacks act scope" {
			t.Errorf("result = %v", res.Content)
		}
		if len(provider.rebooted) != 1 {
			t.Errorf("provider reboots = %v, want only the first", provider.rebooted)
		}
	})

	t.Run("a restricted token is refused", func(t *testing.T) {
		restricted := f.principal("restricted", model.ScopeRead, model.ScopeAct)
		restricted.Token.ProjectID = "00000000"
		res := callTool(t, connect(t, mcpserver.NewServer(f.svc, restricted, "v-test", nil)), "reboot_server",
			map[string]any{"server": created.ID})
		if !res.IsError || !strings.Contains(contentText(t, res), "token is restricted to a project") {
			t.Errorf("result = %v", res.Content)
		}
		if len(provider.rebooted) != 1 {
			t.Errorf("provider reboots = %v, want only the first", provider.rebooted)
		}
	})
}
