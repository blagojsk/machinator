package mcpserver_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeTunnelProvider is this package's own minimal stand-in for a real
// Cloudflare account -- create, read back the token, write ingress and DNS,
// delete, all over a map, nothing dialed. It records the ingress and DNS
// hostnames each call was given, so a test could assert on what AttachTunnel
// sent a provider without either of them touching the network.
type fakeTunnelProvider struct {
	nextID     int
	tunnels    map[string]tunnel.Tunnel
	ingress    map[string][]tunnel.Ingress
	dns        map[string][]string
	deletedDNS [][]string
}

func newFakeTunnelProvider() *fakeTunnelProvider {
	return &fakeTunnelProvider{
		tunnels: map[string]tunnel.Tunnel{},
		ingress: map[string][]tunnel.Ingress{},
		dns:     map[string][]string{},
	}
}

func (f *fakeTunnelProvider) CreateTunnel(_ context.Context, name string) (tunnel.Tunnel, error) {
	f.nextID++
	id := "tun-" + strconv.Itoa(f.nextID)
	t := tunnel.Tunnel{ID: id, Name: name, Token: "fake-connector-token-" + id}
	f.tunnels[id] = t
	return t, nil
}

func (f *fakeTunnelProvider) TunnelToken(_ context.Context, id string) (string, error) {
	t, ok := f.tunnels[id]
	if !ok {
		return "", &tunnel.Error{Provider: "fake", Status: http.StatusNotFound, Message: "tunnel not found"}
	}
	return t.Token, nil
}

func (f *fakeTunnelProvider) SetIngress(_ context.Context, id string, ingress []tunnel.Ingress) error {
	if _, ok := f.tunnels[id]; !ok {
		return &tunnel.Error{Provider: "fake", Status: http.StatusNotFound, Message: "tunnel not found"}
	}
	f.ingress[id] = ingress
	return nil
}

func (f *fakeTunnelProvider) SetDNS(_ context.Context, id string, hostnames []string) error {
	if _, ok := f.tunnels[id]; !ok {
		return &tunnel.Error{Provider: "fake", Status: http.StatusNotFound, Message: "tunnel not found"}
	}
	f.dns[id] = hostnames
	return nil
}

func (f *fakeTunnelProvider) DeleteDNS(_ context.Context, hostnames []string) error {
	f.deletedDNS = append(f.deletedDNS, hostnames)
	return nil
}

func (f *fakeTunnelProvider) DeleteTunnel(_ context.Context, id string) error {
	delete(f.tunnels, id)
	delete(f.ingress, id)
	delete(f.dns, id)
	return nil
}

// newTunnelFixture is newFixture plus a Service configured to reach the fake
// provider above instead of a real Cloudflare account, with short timeouts:
// attaching or detaching a tunnel sends the host a command on a detached
// goroutine of Service's own, and every host in this file is added through
// AddHost and never polls, so runCommand's own unreachable check refuses it
// before it ever waits -- the short timeouts just keep that goroutine from
// lingering once the test's database is gone.
func newTunnelFixture(t *testing.T) (*fixture, *fakeTunnelProvider) {
	t.Helper()
	provider := newFakeTunnelProvider()
	f := newFixture(t, func(cfg *hub.Config) {
		cfg.TunnelProviders = func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error) {
			return provider, nil
		}
		cfg.CommandTimeout = 200 * time.Millisecond
		cfg.ProxyTimeout = 200 * time.Millisecond
	})
	installSecretsKey(t, f.st)
	return f, provider
}

// addCloudflareCredential stores one Cloudflare tunnel credential through
// Service, the same call AddTunnelCredential's own caller makes -- there is
// no MCP tool that adds one, so every test that needs one goes through
// Service directly, exactly as the cloud tool tests add a cloud credential.
func (f *fixture) addCloudflareCredential(t *testing.T, actor model.Principal, name string) model.TunnelCredential {
	t.Helper()
	cred, err := f.svc.AddTunnelCredential(context.Background(), actor, model.CloudflareTunnel, name,
		"acct-123", "zone-456", "cf-api-token-secret")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	return cred
}

// TestListTunnelsTool checks that list_tunnels reports the organization's
// credentials and every attached host -- one of each provider -- and that
// neither the Cloudflare API token nor the relay's private key appears
// anywhere in the result.
func TestListTunnelsTool(t *testing.T) {
	f, _ := newTunnelFixture(t)
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)

	cred := f.addCloudflareCredential(t, actor, "prod-cf")
	cfHost, _, err := f.org.AddHost(ctx, "cf-host")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := f.org.SetHostTunnel(ctx, cfHost.ID, cred.ID, "cf-host.example.test", "cf-1"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	relay, _, err := f.org.AddHost(ctx, "relay-1")
	if err != nil {
		t.Fatalf("AddHost (relay): %v", err)
	}
	relayed, _, err := f.org.AddHost(ctx, "behind-nat")
	if err != nil {
		t.Fatalf("AddHost (relayed): %v", err)
	}
	relayCred, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "relay-1", model.TunnelCredentialConfig{}, "", relay.ID)
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	if err := f.org.SetHostTunnel(ctx, relayed.ID, relayCred.ID, "behind-nat.example.test", ""); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "list_tunnels", nil)
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var listing model.TunnelListing
	decode(t, res, &listing)

	if len(listing.Credentials) != 2 {
		t.Fatalf("credentials = %+v, want 2 (one cloudflare, one relay)", listing.Credentials)
	}
	if len(listing.Hosts) != 2 {
		t.Fatalf("hosts = %+v, want 2", listing.Hosts)
	}
	states := make(map[string]model.TunnelState, len(listing.Hosts))
	for _, s := range listing.Hosts {
		states[s.HostID] = s
	}
	cfState, ok := states[cfHost.ID]
	if !ok || !cfState.Attached || cfState.Provider != model.CloudflareTunnel || cfState.CredentialID != cred.ID {
		t.Errorf("cloudflare host state = %+v", cfState)
	}
	relayState, ok := states[relayed.ID]
	if !ok || !relayState.Attached || relayState.Provider != model.RelayTunnel || relayState.RelayHostID != relay.ID {
		t.Errorf("relay host state = %+v", relayState)
	}

	// The token and the private key are not fields on model.TunnelCredential
	// or model.TunnelState, so decoding above already proves they cannot
	// come back; this checks the wire text too, in case something upstream
	// ever concatenates a secret into a field that is on one of them.
	text := contentText(t, res)
	for _, secret := range []string{"cf-api-token-secret", "acct-123", "private_key", "PrivateKey"} {
		if strings.Contains(text, secret) {
			t.Errorf("list_tunnels result contains %q: %s", secret, text)
		}
	}
}

// TestTunnelToolsScopes checks that a read-only token still sees all three
// tunnel tools in ListTools -- scopes are checked per tool at call time,
// never by hiding a tool -- and that list_tunnels works for it while
// attach_tunnel and detach_tunnel come back as tool errors naming the act
// scope, before either would resolve a host or a credential.
func TestTunnelToolsScopes(t *testing.T) {
	f, _ := newTunnelFixture(t)
	ctx := context.Background()
	if _, _, err := f.org.AddHost(ctx, "web-1"); err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, reader)

	toolsRes, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make(map[string]bool, len(toolsRes.Tools))
	for _, tool := range toolsRes.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"list_tunnels", "attach_tunnel", "detach_tunnel"} {
		if !names[want] {
			t.Errorf("ListTools for a read-only token is missing %q", want)
		}
	}

	if listRes := callTool(t, cs, "list_tunnels", nil); listRes.IsError {
		t.Fatalf("list_tunnels: IsError, content = %v", listRes.Content)
	}

	tests := []struct {
		name string
		tool string
		args map[string]any
	}{
		{name: "attach_tunnel", tool: "attach_tunnel", args: map[string]any{"host": "web-1", "credential": "anything"}},
		{name: "detach_tunnel", tool: "detach_tunnel", args: map[string]any{"host": "web-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); text != "forbidden: token lacks act scope" {
				t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
			}
		})
	}
}
