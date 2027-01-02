package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// noOptions is a provider that offers no region, size or image.
type noOptions struct{ *fakeCloudProvider }

func (noOptions) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return nil, nil, nil, nil
}

// TestCloudCredentialAndServerTools drives the tools that read and manage
// cloud credentials, and get_cloud_server, against the package's fake
// provider.
func TestCloudCredentialAndServerTools(t *testing.T) {
	f, _ := newCloudFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	inUse, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "in-use", "sk-in-use-token")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	server, err := f.st.Org(actor.OrgID).AddCloudServer(ctx, model.CloudServer{
		CredentialID: inUse.ID, Provider: model.Hetzner, ProviderID: "srv-1", Name: "web-1",
		Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	neighbour := f.otherOrgPrincipal(t)
	otherCred, err := f.svc.AddCloudCredential(ctx, neighbour, model.Hetzner, "theirs", "sk-theirs")
	if err != nil {
		t.Fatalf("AddCloudCredential (other org): %v", err)
	}
	otherServer, err := f.st.Org(neighbour.OrgID).AddCloudServer(ctx, model.CloudServer{
		CredentialID: otherCred.ID, Provider: model.Hetzner, ProviderID: "srv-1", Name: "theirs-1",
		Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("AddCloudServer: %v", err)
	}
	cs := f.actorServer(t)

	const token = "sk-brand-new-provider-token"
	var newID any
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "list_cloud_credentials never carries a token", tool: "list_cloud_credentials",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 1 {
					t.Errorf("credentials = %d, want this organization's one", n)
				}
				absentFrom(t, res, "sk-in-use-token", "sk-theirs")
				f.sameAsRoute(t, res, "/api/cloud/credentials")
			},
		},
		{
			name: "create_cloud_credential never answers its token", tool: "create_cloud_credential", events: 1,
			args: map[string]any{"provider": "digitalocean", "name": "do", "token": token},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				absentFrom(t, res, token)
				var got model.CloudCredential
				decode(t, res, &got)
				if got.Name != "do" || got.Provider != model.DigitalOcean {
					t.Errorf("credential = %+v", got)
				}
				newID = idOf(t, res)
			},
		},
		{
			name: "create_cloud_credential refuses a provider it does not know", tool: "create_cloud_credential",
			args: map[string]any{"provider": "aws", "name": "x", "token": "t"}, wantErr: "aws",
		},
		{
			name: "cloud_credential_options", tool: "cloud_credential_options",
			args: map[string]any{"credential": "in-use"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got struct{ Regions, Sizes, Images []cloud.Option }
				decode(t, res, &got)
				if len(got.Regions) != 1 || got.Regions[0].ID != "fsn1" || len(got.Sizes) != 1 || len(got.Images) != 1 {
					t.Errorf("options = %+v", got)
				}
				f.sameAsRoute(t, res, "/api/cloud/credentials/"+inUse.ID+"/options")
			},
		},
		{
			name: "cloud_credential_options of another organization's credential", tool: "cloud_credential_options",
			args: map[string]any{"credential": otherCred.ID}, wantErr: "not found: cloud credential",
		},
		{
			name: "get_cloud_server by name", tool: "get_cloud_server", args: map[string]any{"server": "web-1"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.CloudServer
				decode(t, res, &got)
				if got.ID != server.ID {
					t.Errorf("server = %+v, want %s", got, server.ID)
				}
				f.sameAsRoute(t, res, "/api/cloud/servers/"+server.ID)
			},
		},
		{
			name: "get_cloud_server of another organization's server", tool: "get_cloud_server",
			args: map[string]any{"server": otherServer.ID}, wantErr: "not found: server",
		},
		{
			name: "delete_cloud_credential is refused while a server is live", tool: "delete_cloud_credential",
			args: map[string]any{"credential": "in-use"}, wantErr: store.ErrCloudCredentialInUse.Error(),
		},
		{
			name: "delete_cloud_credential of another organization's credential", tool: "delete_cloud_credential",
			args: map[string]any{"credential": otherCred.ID}, wantErr: "not found: cloud credential",
		},
		{
			name: "delete_cloud_credential", tool: "delete_cloud_credential", events: 1,
			argsFn: func() map[string]any { return map[string]any{"credential": newID} },
		},
	})

	t.Run("cloud_credential_options answers three empty lists when the provider offers none", func(t *testing.T) {
		bare := noOptions{newFakeCloudProvider()}
		g := newFixture(t, func(cfg *hub.Config) {
			cfg.CloudProviders = func(model.CloudProvider, string) (cloud.Provider, error) { return bare, nil }
		})
		installSecretsKey(t, g.st)
		cred, err := g.svc.AddCloudCredential(ctx, actPrincipal(g), model.Hetzner, "bare", "sk-x")
		if err != nil {
			t.Fatalf("AddCloudCredential: %v", err)
		}
		res := callTool(t, g.actorServer(t), "cloud_credential_options", map[string]any{"credential": cred.ID})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got map[string][]any
		decode(t, res, &got)
		for _, key := range []string{"regions", "sizes", "images"} {
			if list, ok := got[key]; !ok || list == nil || len(list) != 0 {
				t.Errorf("%s = %v (present: %v), want []", key, list, ok)
			}
		}
	})
}

// actPrincipal is the act principal named "actor" of f's organization.
func actPrincipal(f *fixture) model.Principal {
	return f.principal("actor", model.ScopeRead, model.ScopeAct)
}
