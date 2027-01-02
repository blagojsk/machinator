package mcpserver_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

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

// TestListCloudServersTool drives provision_server, then
// checks its act-scope gate and that list_cloud_servers reports what it
// created.
func TestListCloudServersTool(t *testing.T) {
	f, _ := newCloudFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cred, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	created, err := f.st.Org(actor.OrgID).AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, ProviderID: "srv-1", Name: "web-1",
		Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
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
