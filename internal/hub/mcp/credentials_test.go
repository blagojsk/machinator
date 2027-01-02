package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// TestAlertRuleSourceRegistryAndTunnelCredentialTools drives the tools that
// read an alert rule and that read and delete the credentials the hub holds:
// git sources, registries and tunnel credentials.
func TestAlertRuleSourceRegistryAndTunnelCredentialTools(t *testing.T) {
	f, _ := newTunnelFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project := f.addProject(t, actor, "shop")
	neighbour := f.otherOrgPrincipal(t)

	rule, err := f.svc.CreateAlertRule(ctx, actor, model.AlertRule{
		Name: "cpu", Metric: "cpu_percent", Op: "gt", Threshold: 90, Severity: model.Warning, Enabled: true,
	}, "")
	if err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	otherRule, err := f.svc.CreateAlertRule(ctx, neighbour, model.AlertRule{
		Name: "theirs", Metric: "cpu_percent", Op: "gt", Threshold: 90, Severity: model.Warning, Enabled: true,
	}, "")
	if err != nil {
		t.Fatalf("CreateAlertRule (other org): %v", err)
	}
	source, err := f.svc.CreateDeployKeySource(ctx, actor, "ci")
	if err != nil {
		t.Fatalf("CreateDeployKeySource: %v", err)
	}
	otherSource, err := f.svc.CreateDeployKeySource(ctx, neighbour, "theirs")
	if err != nil {
		t.Fatalf("CreateDeployKeySource (other org): %v", err)
	}
	registry, err := f.svc.CreateRegistry(ctx, actor, "ghcr", "ghcr.io", "acme", "registry-password-bytes")
	if err != nil {
		t.Fatalf("CreateRegistry: %v", err)
	}
	otherRegistry, err := f.svc.CreateRegistry(ctx, neighbour, "theirs", "ghcr.io", "them", "other-password")
	if err != nil {
		t.Fatalf("CreateRegistry (other org): %v", err)
	}
	cred := f.addCloudflareCredential(t, actor, "in-use-cf")
	otherCred, err := f.svc.AddTunnelCredential(ctx, neighbour, model.CloudflareTunnel, "theirs", "a", "z", "t")
	if err != nil {
		t.Fatalf("AddTunnelCredential (other org): %v", err)
	}
	cfHost, _, err := f.org.AddHost(ctx, "cf-host")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := f.org.SetHostTunnel(ctx, cfHost.ID, cred.ID, "cf-host.example.test", "cf-1"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}
	envs, err := f.svc.ListEnvironments(ctx, actor, project.ID)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	var production model.Environment
	for _, e := range envs {
		if e.Name == "production" {
			production = e
		}
	}
	clonesWithSource, err := f.svc.AddApplication(ctx, actor, model.Application{
		ProjectID: project.ID, EnvironmentID: production.ID, Name: "cloner", Kind: model.KindCompose,
		Source: model.SourceOf(model.KindCompose, "github.com/x/y"), SourceID: source.ID,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	pullsWithRegistry, err := f.svc.AddApplication(ctx, actor, model.Application{
		ProjectID: project.ID, EnvironmentID: production.ID, Name: "puller", Kind: model.KindImage,
		Source: model.SourceOf(model.KindImage, "ghcr.io/acme/web:1"), RegistryID: registry.ID,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	cs := f.actorServer(t)

	const token = "cf-brand-new-api-token"
	var newCredID any
	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "get_alert_rule", tool: "get_alert_rule", args: map[string]any{"id": rule.ID},
			check: func(t *testing.T, res *mcp.CallToolResult) { f.sameAsRoute(t, res, "/api/alert-rules/"+rule.ID) },
		},
		{
			name: "get_alert_rule of another organization's rule", tool: "get_alert_rule",
			args: map[string]any{"id": otherRule.ID}, wantErr: "not found: alert rule",
		},
		{
			name: "get_git_source answers the public key and no private material", tool: "get_git_source",
			args: map[string]any{"source": "ci"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.GitSource
				decode(t, res, &got)
				if !strings.HasPrefix(got.PublicKey, "ssh-ed25519 ") {
					t.Errorf("public key = %q, want the ssh line", got.PublicKey)
				}
				absentFrom(t, res, "PRIVATE KEY")
				f.sameAsRoute(t, res, "/api/git-sources/"+source.ID)
			},
		},
		{
			name: "get_git_source of another organization's source", tool: "get_git_source",
			args: map[string]any{"source": otherSource.ID}, wantErr: "not found: git source",
		},
		{
			name: "delete_git_source is refused while an application clones with it", tool: "delete_git_source",
			args: map[string]any{"source": "ci"}, wantErr: hub.ErrGitSourceInUse.Error(),
		},
		{
			name: "delete_git_source of another organization's source", tool: "delete_git_source",
			args: map[string]any{"source": otherSource.ID}, wantErr: "not found: git source",
		},
		{
			name: "delete_registry is refused while an application pulls with it", tool: "delete_registry",
			args: map[string]any{"registry": "ghcr"}, wantErr: hub.ErrRegistryInUse.Error(),
		},
		{
			name: "delete_registry of another organization's registry", tool: "delete_registry",
			args: map[string]any{"registry": otherRegistry.ID}, wantErr: "not found: registry",
		},
		{
			name: "create_tunnel_credential never answers its token", tool: "create_tunnel_credential", events: 1,
			args: map[string]any{"provider": "cloudflare", "name": "new-cf", "account_id": "acct-9",
				"zone_id": "zone-9", "token": token},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				absentFrom(t, res, token)
				var got model.TunnelCredential
				decode(t, res, &got)
				if got.Name != "new-cf" || got.Provider != model.CloudflareTunnel {
					t.Errorf("credential = %+v", got)
				}
				newCredID = idOf(t, res)
			},
		},
		{
			name: "create_tunnel_credential refuses a relay, which is generated by attaching", tool: "create_tunnel_credential",
			args:    map[string]any{"provider": "relay", "name": "r", "account_id": "a", "zone_id": "z", "token": "t"},
			wantErr: hub.ErrTunnelProvider.Error(),
		},
		{
			name: "delete_tunnel_credential is refused while a host is reached through it", tool: "delete_tunnel_credential",
			args: map[string]any{"credential": "in-use-cf"}, wantErr: hub.ErrTunnelInUse.Error(),
		},
		{
			name: "delete_tunnel_credential of another organization's credential", tool: "delete_tunnel_credential",
			args: map[string]any{"credential": otherCred.ID}, wantErr: "not found",
		},
		{
			name: "delete_tunnel_credential", tool: "delete_tunnel_credential", events: 1,
			argsFn: func() map[string]any { return map[string]any{"credential": newCredID} },
		},
	})

	// The two deletes the family refuses are allowed once nothing uses what
	// they would remove.
	if err := f.svc.DeleteApplication(ctx, actor, clonesWithSource.ID); err != nil {
		t.Fatalf("DeleteApplication: %v", err)
	}
	if err := f.svc.DeleteApplication(ctx, actor, pullsWithRegistry.ID); err != nil {
		t.Fatalf("DeleteApplication: %v", err)
	}
	f.runToolCases(t, cs, "actor", []toolCase{
		{name: "delete_git_source once nothing clones with it", tool: "delete_git_source", events: 1,
			args: map[string]any{"source": "ci"}},
		{name: "delete_registry once nothing pulls with it", tool: "delete_registry", events: 1,
			args: map[string]any{"registry": "ghcr"}},
	})
}
