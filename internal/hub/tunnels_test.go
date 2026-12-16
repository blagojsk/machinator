package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// ingressCall is one SetIngress a fakeTunnelProvider saw.
type ingressCall struct {
	id      string
	ingress []tunnel.Ingress
}

// dnsCall is one SetDNS a fakeTunnelProvider saw.
type dnsCall struct {
	id        string
	hostnames []string
}

// fakeTunnelProvider is a recording tunnel.Provider a test installs through
// Config.TunnelProviders instead of the real Cloudflare API: every call it
// saw, in order, and a settable error per method so a refusal is exercised
// with no network at all.
type fakeTunnelProvider struct {
	mu sync.Mutex

	createErr    error
	tokenErr     error
	ingressErr   error
	dnsErr       error
	deleteDNSErr error
	deleteTunErr error

	seq               int
	createdNames      []string
	tokenReads        []string
	ingressCalls      []ingressCall
	dnsCalls          []dnsCall
	deleteDNSCalls    [][]string
	deleteTunnelCalls []string
}

func (p *fakeTunnelProvider) CreateTunnel(_ context.Context, name string) (tunnel.Tunnel, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.createdNames = append(p.createdNames, name)
	if p.createErr != nil {
		return tunnel.Tunnel{}, p.createErr
	}
	p.seq++
	id := fmt.Sprintf("cf-tunnel-%d", p.seq)
	return tunnel.Tunnel{ID: id, Name: name, Token: p.tokenForLocked(id)}, nil
}

func (p *fakeTunnelProvider) TunnelToken(_ context.Context, id string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokenReads = append(p.tokenReads, id)
	if p.tokenErr != nil {
		return "", p.tokenErr
	}
	return p.tokenForLocked(id), nil
}

// tokenForLocked is what CreateTunnel and TunnelToken both answer for the
// same tunnel id, so a test can check that the one token AttachTunnel read
// is the one the command carried. Caller holds p.mu.
func (p *fakeTunnelProvider) tokenForLocked(id string) string {
	return "connector-token-" + id
}

func (p *fakeTunnelProvider) SetIngress(_ context.Context, id string, ingress []tunnel.Ingress) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ingressCalls = append(p.ingressCalls, ingressCall{id: id, ingress: ingress})
	return p.ingressErr
}

func (p *fakeTunnelProvider) SetDNS(_ context.Context, id string, hostnames []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dnsCalls = append(p.dnsCalls, dnsCall{id: id, hostnames: hostnames})
	return p.dnsErr
}

func (p *fakeTunnelProvider) DeleteDNS(_ context.Context, hostnames []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleteDNSCalls = append(p.deleteDNSCalls, hostnames)
	return p.deleteDNSErr
}

func (p *fakeTunnelProvider) DeleteTunnel(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleteTunnelCalls = append(p.deleteTunnelCalls, id)
	return p.deleteTunErr
}

// The accessors below return copies taken under the lock, so a test reading
// them races with nothing a command's own goroutine is still doing.

func (p *fakeTunnelProvider) created() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.createdNames...)
}

func (p *fakeTunnelProvider) ingressCallCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ingressCalls)
}

func (p *fakeTunnelProvider) lastIngress() ingressCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ingressCalls) == 0 {
		return ingressCall{}
	}
	return p.ingressCalls[len(p.ingressCalls)-1]
}

func (p *fakeTunnelProvider) lastDNS() dnsCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.dnsCalls) == 0 {
		return dnsCall{}
	}
	return p.dnsCalls[len(p.dnsCalls)-1]
}

func (p *fakeTunnelProvider) deletedDNS() [][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]string(nil), p.deleteDNSCalls...)
}

func (p *fakeTunnelProvider) deletedTunnels() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.deleteTunnelCalls...)
}

// newTunnelFixture is newDeployFixture with what a tunnel test needs on top:
// a short ProxyTimeout, since configure_tunnel and configure_relay share
// configure_proxy's lock and timeout budget, and Config.TunnelProviders
// pointed at provider instead of the real Cloudflare API. The relay provider
// is never built through it -- a relay is a second machinator host, reached
// through a command -- so the closure only ever has to answer for cloudflare.
func newTunnelFixture(t *testing.T, provider *fakeTunnelProvider, hosts ...string) *deployFixture {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t, func(c *Config) {
		c.CommandTimeout = 2 * time.Second
		c.DeployTimeout = 2 * time.Second
		c.ProxyTimeout = 2 * time.Second
		c.TunnelProviders = func(p model.TunnelProvider, _ model.TunnelCredentialConfig) (tunnel.Provider, error) {
			if p != model.CloudflareTunnel {
				return nil, fmt.Errorf("%q has no provider client", p)
			}
			return provider, nil
		}
	})
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	actor := f.principal("tunneler")
	if len(hosts) == 0 {
		hosts = []string{"web-1"}
	}
	online := make([]model.Host, 0, len(hosts))
	for _, name := range hosts {
		online = append(online, f.online(t, name))
	}
	ids := make([]string, 0, len(online))
	for _, h := range online {
		ids = append(ids, h.ID)
	}
	project, err := f.AddProject(ctx, actor, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, actor, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := f.AddApplication(ctx, actor, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
		Source: model.Source{
			"kind": "compose", "url": "https://example.test/acme/shop.git", "ref": "release", "path": "deploy/compose.yml",
		},
		Hosts: ids,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return &deployFixture{fixture: f, actor: actor, host: online[0], app: app}
}

// enabledProxy enables host's proxy and returns the host record refreshed.
// EnableProxy answers with a model.ProxyState and not a model.Host, and
// AttachRelay's own check reads ProxyEnabled off the struct it is handed --
// a caller still holding the value from before the call would see it false
// and be refused for a reason that is no longer true.
func (f *deployFixture) enabledProxy(t *testing.T, host model.Host, email string) model.Host {
	t.Helper()
	ctx := context.Background()
	if _, err := f.EnableProxy(ctx, f.actor, host, email); err != nil {
		t.Fatalf("EnableProxy: %v", err)
	}
	updated, err := f.ResolveHost(ctx, f.actor, host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	return updated
}

// setDomain gives the fixture's application a proxied domain on host, the
// shape every tunnel test needs to have something for the tunnel to carry.
func (f *deployFixture) setDomain(t *testing.T, host model.Host, domain string, port int) model.Domain {
	t.Helper()
	d, err := f.SetDomain(context.Background(), f.actor, f.app, model.Domain{HostID: host.ID, Domain: domain, Port: port})
	if err != nil {
		t.Fatalf("SetDomain(%q): %v", domain, err)
	}
	return d
}

// addTunnelCredential adds a cloudflare credential the tests below attach,
// failing the test if the add itself is refused.
func (f *deployFixture) addTunnelCredential(t *testing.T, name string) model.TunnelCredential {
	t.Helper()
	cred, err := f.AddTunnelCredential(context.Background(), f.actor, model.CloudflareTunnel, name, "account-1", "zone-1", "api-token-1")
	if err != nil {
		t.Fatalf("AddTunnelCredential(%q): %v", name, err)
	}
	return cred
}

// lastActionNaming polls until an action event naming subject exists and
// returns it, filtering by kind server-side so it never races the
// tunnel_configured or proxy_configured events a configuration goroutine
// writes on its own schedule -- the action itself is always written
// synchronously, before the call that triggered it returns, so this only
// ever waits out an actual failure to record one.
func lastActionNaming(t *testing.T, f *deployFixture, subject string) model.Event {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		events, err := f.Events(context.Background(), f.actor, store.EventFilter{Kind: model.EventAction, Subject: subject})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		if len(events) > 0 {
			return events[0] // newest first
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("no action event names %q", subject)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAddTunnelCredential(t *testing.T) {
	ctx := context.Background()
	provider := &fakeTunnelProvider{}
	f := newTunnelFixture(t, provider)

	cred := f.addTunnelCredential(t, "prod-cloudflare")
	if cred.Provider != model.CloudflareTunnel || cred.Name != "prod-cloudflare" {
		t.Fatalf("cred = %+v, want the cloudflare credential just added", cred)
	}
	if cred.PublicKey != "" || cred.RelayHostID != "" {
		t.Errorf("cred = %+v, want no public key or relay host for a cloudflare credential", cred)
	}

	event := lastActionNaming(t, f, cred.Name)
	if event.Actor != f.actor.Actor() {
		t.Errorf("action actor = %q, want %q", event.Actor, f.actor.Actor())
	}

	creds, err := f.ListTunnelCredentials(ctx, f.actor)
	if err != nil {
		t.Fatalf("ListTunnelCredentials: %v", err)
	}
	if len(creds) != 1 || creds[0].ID != cred.ID {
		t.Fatalf("ListTunnelCredentials = %+v, want the one credential added", creds)
	}

	t.Run("refusals", func(t *testing.T) {
		tests := []struct {
			name                        string
			provider                    model.TunnelProvider
			accountID, zoneID, apiToken string
		}{
			{"a relay credential is not added by hand", model.RelayTunnel, "a", "z", "t"},
			{"a missing account id", model.CloudflareTunnel, "", "z", "t"},
			{"a missing zone id", model.CloudflareTunnel, "a", "", "t"},
			{"a missing api token", model.CloudflareTunnel, "a", "z", ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				_, err := f.AddTunnelCredential(ctx, f.actor, tt.provider, "refused", tt.accountID, tt.zoneID, tt.apiToken)
				if !errors.Is(err, ErrTunnelProvider) {
					t.Errorf("err = %v, want ErrTunnelProvider", err)
				}
			})
		}
	})
}

// TestAttachTunnel checks the whole shape of attaching a Cloudflare tunnel to
// a host with domains: the provider calls it drives directly, the host row
// it leaves behind, the action event, and the configure_tunnel command the
// host is sent once the provider has answered.
func TestAttachTunnel(t *testing.T) {
	ctx := context.Background()

	t.Run("attaches a host with domains", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		agent := &deployAgent{}
		startDeployAgent(t, f, agent, f.host.ID)

		f.setDomain(t, f.host, "shop.example.com", 8080)
		f.setDomain(t, f.host, "api.example.com", 9090)
		cred := f.addTunnelCredential(t, "prod-cloudflare")

		state, err := f.AttachTunnel(ctx, f.actor, f.host, cred)
		if err != nil {
			t.Fatalf("AttachTunnel: %v", err)
		}
		if !state.Attached || state.Provider != model.CloudflareTunnel {
			t.Fatalf("state = %+v, want it attached through cloudflare", state)
		}
		if state.CredentialID != cred.ID || state.CredentialName != cred.Name {
			t.Errorf("state = %+v, want the credential just attached", state)
		}
		wantHostnames := []string{"api.example.com", "shop.example.com"} // sorted
		if !slices.Equal(state.Hostnames, wantHostnames) {
			t.Errorf("hostnames = %v, want %v", state.Hostnames, wantHostnames)
		}
		if state.Hostname != wantHostnames[0] {
			t.Errorf("hostname = %q, want the first alphabetically %q", state.Hostname, wantHostnames[0])
		}

		// The provider was asked to create the tunnel, write the ingress --
		// one rule per domain, every one at the host's own proxy -- and
		// write the DNS.
		if created := provider.created(); len(created) != 1 {
			t.Fatalf("CreateTunnel was called %d time(s), want 1", len(created))
		}
		ingress := provider.lastIngress()
		wantIngress := []tunnel.Ingress{
			{Hostname: "api.example.com", Service: tunnel.ProxyService},
			{Hostname: "shop.example.com", Service: tunnel.ProxyService},
		}
		if !slices.Equal(ingress.ingress, wantIngress) {
			t.Errorf("ingress = %+v, want %+v", ingress.ingress, wantIngress)
		}
		dns := provider.lastDNS()
		if !slices.Equal(dns.hostnames, wantHostnames) {
			t.Errorf("DNS hostnames = %v, want %v", dns.hostnames, wantHostnames)
		}

		// The host row names the credential, the primary hostname and the
		// provider's own tunnel id.
		host, err := f.ResolveHost(ctx, f.actor, f.host.ID)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		if host.TunnelID != cred.ID || host.TunnelHostname != wantHostnames[0] {
			t.Errorf("host = %+v, want the credential and primary hostname recorded", host)
		}
		if host.TunnelProviderID == "" {
			t.Error("host.TunnelProviderID is empty, want the provider's own tunnel id")
		}

		if event := lastActionNaming(t, f, f.host.Name); event.Actor != f.actor.Actor() {
			t.Errorf("action actor = %q, want %q", event.Actor, f.actor.Actor())
		}

		// The host was sent a configure_tunnel command carrying the
		// connector token the provider returned and the hostnames.
		waitForEvents(t, f, model.EventTunnelConfigured, 1)
		sent := agent.commands()
		if len(sent) != 1 {
			t.Fatalf("host received %d command(s), want 1", len(sent))
		}
		cmd := sent[0]
		if cmd.Kind != model.ConfigureTunnel || cmd.Target != model.TunnelTarget {
			t.Fatalf("command = %+v, want a %s on target %q", cmd, model.ConfigureTunnel, model.TunnelTarget)
		}
		if cmd.Tunnel == nil {
			t.Fatal("the command carries no tunnel spec")
		}
		if !cmd.Tunnel.Enabled || cmd.Tunnel.Provider != model.CloudflareTunnel {
			t.Errorf("tunnel spec = %+v, want it enabled for cloudflare", cmd.Tunnel)
		}
		if cmd.Tunnel.Token == "" {
			t.Error("tunnel spec carries no connector token")
		}
		if !slices.Equal(cmd.Tunnel.Hostnames, wantHostnames) {
			t.Errorf("tunnel spec hostnames = %v, want %v", cmd.Tunnel.Hostnames, wantHostnames)
		}
	})

	t.Run("a provider that fails the create leaves nothing attached", func(t *testing.T) {
		provider := &fakeTunnelProvider{createErr: &tunnel.Error{Provider: "cloudflare", Status: 400, Message: "invalid account"}}
		f := newTunnelFixture(t, provider)
		f.setDomain(t, f.host, "shop.example.com", 8080)
		cred := f.addTunnelCredential(t, "prod-cloudflare")

		_, err := f.AttachTunnel(ctx, f.actor, f.host, cred)
		if !errors.Is(err, provider.createErr) {
			t.Fatalf("AttachTunnel err = %v, want the provider's own error", err)
		}
		if len(provider.ingressCalls) != 0 || len(provider.dnsCalls) != 0 {
			t.Errorf("SetIngress/SetDNS were called after CreateTunnel failed")
		}
		host, err := f.ResolveHost(ctx, f.actor, f.host.ID)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		if host.TunnelID != "" || host.TunnelProviderID != "" {
			t.Errorf("host = %+v, want nothing attached after a failed create", host)
		}
	})
}

// TestAttachTunnelRefusesARelayCredential checks the other direction of
// ErrTunnelProvider: a relay credential is not something AttachTunnel, which
// only ever drives a provider's own API, can do anything with.
func TestAttachTunnelRefusesARelayCredential(t *testing.T) {
	ctx := context.Background()
	provider := &fakeTunnelProvider{}
	f := newTunnelFixture(t, provider, "nat-host")
	relay := f.enabledProxy(t, f.online(t, "relay-1"), "")
	startDeployAgent(t, f, &deployAgent{}, relay.ID, f.host.ID)
	waitForEvents(t, f, model.EventProxyConfigured, 1)

	if _, err := f.AttachRelay(ctx, f.actor, f.host, relay); err != nil {
		t.Fatalf("AttachRelay: %v", err)
	}
	waitForEvents(t, f, model.EventTunnelConfigured, 2)

	current, err := f.ResolveHost(ctx, f.actor, f.host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	relayCred, err := f.org.TunnelCredentialByID(ctx, current.TunnelID)
	if err != nil {
		t.Fatalf("TunnelCredentialByID: %v", err)
	}

	if _, err := f.AttachTunnel(ctx, f.actor, f.host, relayCred); !errors.Is(err, ErrTunnelProvider) {
		t.Errorf("AttachTunnel with a relay credential = %v, want ErrTunnelProvider", err)
	}
}

// TestAttachRelay checks the whole shape of putting a relay in front of a
// host behind NAT: the generated keypair, the host row, the action event and
// the three commands the attachment sends -- the relay's key set, the host's
// own connection spec, and the relay's route set carrying the tunnelled
// host's domain at its relay upstream.
func TestAttachRelay(t *testing.T) {
	ctx := context.Background()
	provider := &fakeTunnelProvider{}
	f := newTunnelFixture(t, provider, "nat-host")
	relay := f.enabledProxy(t, f.online(t, "relay-1"), "ops@example.com")
	relayAgent := &deployAgent{}
	hostAgent := &deployAgent{}
	startDeployAgent(t, f, relayAgent, relay.ID)
	startDeployAgent(t, f, hostAgent, f.host.ID)
	waitForEvents(t, f, model.EventProxyConfigured, 1) // EnableProxy settling

	f.setDomain(t, f.host, "shop.example.com", 8080)

	state, err := f.AttachRelay(ctx, f.actor, f.host, relay)
	if err != nil {
		t.Fatalf("AttachRelay: %v", err)
	}
	if !state.Attached || state.Provider != model.RelayTunnel {
		t.Fatalf("state = %+v, want it attached through a relay", state)
	}
	if state.RelayHostID != relay.ID || state.RelayHostName != relay.Name {
		t.Errorf("state = %+v, want the relay named", state)
	}
	if state.RelaySocket != model.RelaySocketPath(f.host.ID) {
		t.Errorf("relay socket = %q, want %q", state.RelaySocket, model.RelaySocketPath(f.host.ID))
	}

	creds, err := f.ListTunnelCredentials(ctx, f.actor)
	if err != nil {
		t.Fatalf("ListTunnelCredentials: %v", err)
	}
	var cred model.TunnelCredential
	for _, c := range creds {
		if c.Provider == model.RelayTunnel {
			cred = c
		}
	}
	if cred.ID == "" {
		t.Fatal("no relay credential was created")
	}
	if cred.PublicKey == "" {
		t.Error("the credential carries no public key")
	}
	if cred.RelayHostID != relay.ID {
		t.Errorf("cred.RelayHostID = %q, want %q", cred.RelayHostID, relay.ID)
	}
	config, err := f.org.TunnelCredentialConfig(ctx, cred.ID)
	if err != nil {
		t.Fatalf("TunnelCredentialConfig: %v", err)
	}
	if config.PrivateKey == "" {
		t.Error("the credential's sealed config carries no private key")
	}
	// The listing type -- what every reader outside the store sees -- has
	// nowhere to put a private key at all; this is the same guarantee
	// checked from the other side, that the value itself never appears in
	// what ListTunnelCredentials handed back.
	for _, c := range creds {
		if c.PublicKey == config.PrivateKey {
			t.Error("a listed credential's public key equals the private one, want the two kept apart")
		}
	}

	if event := lastActionNaming(t, f, f.host.Name); event.Actor != f.actor.Actor() {
		t.Errorf("action actor = %q, want %q", event.Actor, f.actor.Actor())
	}

	// The relay accepted the key, the host was told how to reach it, and the
	// relay's route set now carries the tunnelled host's domain.
	waitForEvents(t, f, model.EventTunnelConfigured, 2)
	waitForEvents(t, f, model.EventProxyConfigured, 2)

	hostSent := hostAgent.commands()
	if len(hostSent) != 1 {
		t.Fatalf("the host received %d command(s), want 1", len(hostSent))
	}
	hostCmd := hostSent[0]
	if hostCmd.Kind != model.ConfigureTunnel || hostCmd.Target != model.TunnelTarget {
		t.Fatalf("command = %+v, want a %s on target %q", hostCmd, model.ConfigureTunnel, model.TunnelTarget)
	}
	if hostCmd.Tunnel == nil {
		t.Fatal("the command carries no tunnel spec")
	}
	if hostCmd.Tunnel.Provider != model.RelayTunnel || !hostCmd.Tunnel.Enabled {
		t.Errorf("tunnel spec = %+v, want it enabled for a relay", hostCmd.Tunnel)
	}
	if hostCmd.Tunnel.RelayUser != model.RelayUser || hostCmd.Tunnel.RelayAddress != relay.Name {
		t.Errorf("tunnel spec = %+v, want relay user %q and address %q", hostCmd.Tunnel, model.RelayUser, relay.Name)
	}
	if hostCmd.Tunnel.RelaySocket != model.RelaySocketPath(f.host.ID) {
		t.Errorf("tunnel spec relay socket = %q, want %q", hostCmd.Tunnel.RelaySocket, model.RelaySocketPath(f.host.ID))
	}
	if hostCmd.Tunnel.PrivateKey != config.PrivateKey {
		t.Error("tunnel spec does not carry the generated private key")
	}

	var relayCmd, proxyCmd model.Command
	for _, c := range relayAgent.commands() {
		switch c.Kind {
		case model.ConfigureRelay:
			relayCmd = c
		case model.ConfigureProxy:
			proxyCmd = c
		}
	}
	if relayCmd.Relay == nil || !slices.Contains(relayCmd.Relay.PublicKeys, cred.PublicKey) {
		t.Errorf("relay was sent %+v, want its key set to carry %q", relayCmd.Relay, cred.PublicKey)
	}
	if proxyCmd.Proxy == nil {
		t.Fatal("the relay received no configure_proxy command")
	}
	var sawRelayedRoute bool
	for _, r := range proxyCmd.Proxy.Routes {
		if r.Domain == "shop.example.com" {
			sawRelayedRoute = true
			if r.Upstream != model.RelayUpstream(f.host.ID) {
				t.Errorf("route upstream = %q, want %q", r.Upstream, model.RelayUpstream(f.host.ID))
			}
		}
	}
	if !sawRelayedRoute {
		t.Errorf("relay route set = %+v, want the tunnelled host's domain in it", proxyCmd.Proxy.Routes)
	}
}

// TestAttachRelayRefusals checks the three ways a host cannot relay for
// another, all ErrRelayHost: itself, a relay that is itself tunnelled, and a
// relay whose own proxy is off.
func TestAttachRelayRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("a host cannot relay for itself", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		if _, err := f.AttachRelay(ctx, f.actor, f.host, f.host); !errors.Is(err, ErrRelayHost) {
			t.Errorf("err = %v, want ErrRelayHost", err)
		}
	})

	t.Run("a relay that is itself reached through a tunnel", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider, "nat-host")
		tunnelled := f.online(t, "already-tunnelled")
		startDeployAgent(t, f, &deployAgent{}, tunnelled.ID)
		cred := f.addTunnelCredential(t, "prod-cloudflare")
		if _, err := f.AttachTunnel(ctx, f.actor, tunnelled, cred); err != nil {
			t.Fatalf("AttachTunnel: %v", err)
		}
		waitForEvents(t, f, model.EventTunnelConfigured, 1)

		current, err := f.ResolveHost(ctx, f.actor, tunnelled.ID)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		if _, err := f.AttachRelay(ctx, f.actor, f.host, current); !errors.Is(err, ErrRelayHost) {
			t.Errorf("err = %v, want ErrRelayHost", err)
		}
	})

	t.Run("a relay whose proxy is off", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		relay := f.addHost(t, "relay-1") // never online, proxy never enabled
		if _, err := f.AttachRelay(ctx, f.actor, f.host, relay); !errors.Is(err, ErrRelayHost) {
			t.Errorf("err = %v, want ErrRelayHost", err)
		}
	})
}

// TestDetachTunnel checks the refusal and both provider paths: a Cloudflare
// tunnel, where the host is told first and the account credential survives,
// and a relay, where the generated credential goes with the attachment.
func TestDetachTunnel(t *testing.T) {
	ctx := context.Background()

	t.Run("refuses a host with no tunnel", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		if err := f.DetachTunnel(ctx, f.actor, f.host); !errors.Is(err, ErrNoTunnel) {
			t.Errorf("err = %v, want ErrNoTunnel", err)
		}
	})

	t.Run("a cloudflare tunnel", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		agent := &deployAgent{}
		startDeployAgent(t, f, agent, f.host.ID)
		f.setDomain(t, f.host, "shop.example.com", 8080)
		cred := f.addTunnelCredential(t, "prod-cloudflare")
		if _, err := f.AttachTunnel(ctx, f.actor, f.host, cred); err != nil {
			t.Fatalf("AttachTunnel: %v", err)
		}
		waitForEvents(t, f, model.EventTunnelConfigured, 1)
		if created := provider.created(); len(created) != 1 {
			t.Fatalf("CreateTunnel was called %d time(s), want 1", len(created))
		}

		current, err := f.ResolveHost(ctx, f.actor, f.host.ID)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		if err := f.DetachTunnel(ctx, f.actor, current); err != nil {
			t.Fatalf("DetachTunnel: %v", err)
		}

		// The host is told first: a second configure_tunnel, this one
		// disabled.
		waitForEvents(t, f, model.EventTunnelConfigured, 2)
		sent := agent.commands()
		last := sent[len(sent)-1]
		if last.Kind != model.ConfigureTunnel || last.Tunnel == nil || last.Tunnel.Enabled {
			t.Errorf("last command = %+v, want a %s with Enabled false", last, model.ConfigureTunnel)
		}

		// The provider was asked to delete the DNS records and then the
		// tunnel, and the account credential was left in place.
		if dns := provider.deletedDNS(); len(dns) != 1 || !slices.Equal(dns[0], []string{"shop.example.com"}) {
			t.Errorf("DeleteDNS calls = %v, want one call with [shop.example.com]", dns)
		}
		if tunnels := provider.deletedTunnels(); len(tunnels) != 1 || tunnels[0] != current.TunnelProviderID {
			t.Errorf("DeleteTunnel calls = %v, want one call with %q", tunnels, current.TunnelProviderID)
		}
		creds, err := f.ListTunnelCredentials(ctx, f.actor)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		if len(creds) != 1 || creds[0].ID != cred.ID {
			t.Errorf("credentials after detach = %+v, want the account credential left in place", creds)
		}

		if event := lastActionNaming(t, f, f.host.Name); event.Actor != f.actor.Actor() {
			t.Errorf("action actor = %q, want %q", event.Actor, f.actor.Actor())
		}
	})

	t.Run("a relay", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider, "nat-host")
		relay := f.enabledProxy(t, f.online(t, "relay-1"), "")
		relayAgent := &deployAgent{}
		hostAgent := &deployAgent{}
		startDeployAgent(t, f, relayAgent, relay.ID)
		startDeployAgent(t, f, hostAgent, f.host.ID)
		waitForEvents(t, f, model.EventProxyConfigured, 1) // EnableProxy settling

		f.setDomain(t, f.host, "shop.example.com", 8080)
		if _, err := f.AttachRelay(ctx, f.actor, f.host, relay); err != nil {
			t.Fatalf("AttachRelay: %v", err)
		}
		waitForEvents(t, f, model.EventTunnelConfigured, 2)
		waitForEvents(t, f, model.EventProxyConfigured, 2)

		current, err := f.ResolveHost(ctx, f.actor, f.host.ID)
		if err != nil {
			t.Fatalf("ResolveHost: %v", err)
		}
		relayCredID := current.TunnelID
		beforeRelay := len(relayAgent.commands())
		beforeHost := len(hostAgent.commands())

		if err := f.DetachTunnel(ctx, f.actor, current); err != nil {
			t.Fatalf("DetachTunnel: %v", err)
		}

		// One more tunnel_configured for the host told to stop, and one
		// more for the relay's key set recomputed without it, plus the
		// relay's route set recomputed too.
		waitForEvents(t, f, model.EventTunnelConfigured, 4)
		waitForEvents(t, f, model.EventProxyConfigured, 3)

		hostSent := hostAgent.commands()
		newHostCmds := hostSent[beforeHost:]
		if len(newHostCmds) != 1 {
			t.Fatalf("the host received %d new command(s), want 1", len(newHostCmds))
		}
		if c := newHostCmds[0]; c.Kind != model.ConfigureTunnel || c.Tunnel == nil || c.Tunnel.Enabled {
			t.Errorf("command = %+v, want a %s with Enabled false", c, model.ConfigureTunnel)
		}

		relaySent := relayAgent.commands()
		newRelayCmds := relaySent[beforeRelay:]
		var relaySpec *model.RelaySpec
		var proxySpec *model.ProxySpec
		for _, c := range newRelayCmds {
			switch c.Kind {
			case model.ConfigureRelay:
				relaySpec = c.Relay
			case model.ConfigureProxy:
				proxySpec = c.Proxy
			}
		}
		if relaySpec == nil || len(relaySpec.PublicKeys) != 0 {
			t.Errorf("relay key set after detach = %+v, want none left", relaySpec)
		}
		if proxySpec == nil {
			t.Fatal("the relay received no configure_proxy after detach")
		}
		for _, r := range proxySpec.Routes {
			if r.Domain == "shop.example.com" {
				t.Errorf("relay route set after detach still carries %q", r.Domain)
			}
		}

		creds, err := f.ListTunnelCredentials(ctx, f.actor)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		for _, c := range creds {
			if c.ID == relayCredID {
				t.Errorf("the relay credential %q is still on record after detach", relayCredID)
			}
		}

		if event := lastActionNaming(t, f, f.host.Name); event.Actor != f.actor.Actor() {
			t.Errorf("action actor = %q, want %q", event.Actor, f.actor.Actor())
		}
	})
}

// TestTunnels checks that the aggregate listing carries the organization's
// credentials and one state per attached host, and that TunnelState -- what
// it calls per host -- survives being handed a host whose credential the
// column has not caught up with yet.
func TestTunnels(t *testing.T) {
	ctx := context.Background()
	provider := &fakeTunnelProvider{}
	f := newTunnelFixture(t, provider, "nat-host")
	agent := &deployAgent{}
	startDeployAgent(t, f, agent, f.host.ID)
	f.setDomain(t, f.host, "shop.example.com", 8080)
	cred := f.addTunnelCredential(t, "prod-cloudflare")
	if _, err := f.AttachTunnel(ctx, f.actor, f.host, cred); err != nil {
		t.Fatalf("AttachTunnel: %v", err)
	}
	waitForEvents(t, f, model.EventTunnelConfigured, 1)

	listing, err := f.Tunnels(ctx, f.actor)
	if err != nil {
		t.Fatalf("Tunnels: %v", err)
	}
	if len(listing.Credentials) != 1 || listing.Credentials[0].ID != cred.ID {
		t.Fatalf("Credentials = %+v, want the one added", listing.Credentials)
	}
	if len(listing.Hosts) != 1 || listing.Hosts[0].HostID != f.host.ID || !listing.Hosts[0].Attached {
		t.Fatalf("Hosts = %+v, want the one attached host", listing.Hosts)
	}

	t.Run("a host whose credential has gone reads as not attached", func(t *testing.T) {
		// TunnelState reads the host record it is handed, not a fresh one --
		// exactly what Tunnels calls it with, one per host from a list read
		// a moment earlier. A stale TunnelID exercises the same fallback a
		// credential deleted between those two reads would.
		stale := f.host
		stale.TunnelID = "does-not-exist"
		state, err := f.TunnelState(ctx, f.actor, stale)
		if err != nil {
			t.Fatalf("TunnelState: %v", err)
		}
		if state.Attached {
			t.Errorf("state = %+v, want not attached when the credential row is gone", state)
		}
	})
}

// TestReconfigureTunnelFollowsDomains checks that a domain added to an
// already-tunnelled host reaches the tunnel: the provider's ingress and DNS
// for Cloudflare, the relay's route set for a relay.
func TestReconfigureTunnelFollowsDomains(t *testing.T) {
	ctx := context.Background()

	t.Run("cloudflare", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider)
		agent := &deployAgent{}
		startDeployAgent(t, f, agent, f.host.ID)
		f.setDomain(t, f.host, "shop.example.com", 8080)
		cred := f.addTunnelCredential(t, "prod-cloudflare")
		if _, err := f.AttachTunnel(ctx, f.actor, f.host, cred); err != nil {
			t.Fatalf("AttachTunnel: %v", err)
		}
		waitForEvents(t, f, model.EventTunnelConfigured, 1)
		before := provider.ingressCallCount()

		// reconfigureTunnel for Cloudflare needs no command to the host at
		// all -- the provider calls happen inside SetDomain itself.
		f.setDomain(t, f.host, "api.example.com", 9090)

		if got := provider.ingressCallCount(); got != before+1 {
			t.Fatalf("SetIngress was called %d time(s) after a new domain, want %d", got, before+1)
		}
		wantHosts := []string{"api.example.com", "shop.example.com"}
		ingress := provider.lastIngress()
		if len(ingress.ingress) != len(wantHosts) {
			t.Fatalf("ingress = %+v, want one rule per domain", ingress.ingress)
		}
		for i, want := range wantHosts {
			if ingress.ingress[i].Hostname != want || ingress.ingress[i].Service != tunnel.ProxyService {
				t.Errorf("ingress[%d] = %+v, want %q at %q", i, ingress.ingress[i], want, tunnel.ProxyService)
			}
		}
		if dns := provider.lastDNS(); !slices.Equal(dns.hostnames, wantHosts) {
			t.Errorf("DNS hostnames = %v, want %v", dns.hostnames, wantHosts)
		}
	})

	t.Run("relay", func(t *testing.T) {
		provider := &fakeTunnelProvider{}
		f := newTunnelFixture(t, provider, "nat-host")
		relay := f.enabledProxy(t, f.online(t, "relay-1"), "")
		relayAgent := &deployAgent{}
		startDeployAgent(t, f, relayAgent, relay.ID)
		startDeployAgent(t, f, &deployAgent{}, f.host.ID)
		waitForEvents(t, f, model.EventProxyConfigured, 1) // EnableProxy settling

		f.setDomain(t, f.host, "shop.example.com", 8080)
		if _, err := f.AttachRelay(ctx, f.actor, f.host, relay); err != nil {
			t.Fatalf("AttachRelay: %v", err)
		}
		waitForEvents(t, f, model.EventTunnelConfigured, 2)
		waitForEvents(t, f, model.EventProxyConfigured, 2) // the relay's route set after attaching

		f.setDomain(t, f.host, "api.example.com", 9090)
		waitForEvents(t, f, model.EventProxyConfigured, 3) // the relay's route set again

		var last *model.ProxySpec
		for _, c := range relayAgent.commands() {
			if c.Kind == model.ConfigureProxy {
				last = c.Proxy
			}
		}
		if last == nil {
			t.Fatal("the relay never received a configure_proxy")
		}
		seen := map[string]bool{}
		for _, r := range last.Routes {
			seen[r.Domain] = true
			if r.Upstream != model.RelayUpstream(f.host.ID) {
				t.Errorf("route %q upstream = %q, want %q", r.Domain, r.Upstream, model.RelayUpstream(f.host.ID))
			}
		}
		if !seen["shop.example.com"] || !seen["api.example.com"] {
			t.Errorf("relay's last route set = %+v, want both domains", last.Routes)
		}
	})
}

// TestTunnelStateWithNoTunnel checks the base case every other tunnel test
// builds on top of: a host reached directly reads as not attached, with a
// non-nil empty Hostnames -- an API and MCP contract, never null.
func TestTunnelStateWithNoTunnel(t *testing.T) {
	ctx := context.Background()
	provider := &fakeTunnelProvider{}
	f := newTunnelFixture(t, provider)

	state, err := f.TunnelState(ctx, f.actor, f.host)
	if err != nil {
		t.Fatalf("TunnelState: %v", err)
	}
	if state.Attached {
		t.Errorf("state = %+v, want a host with no tunnel to read as not attached", state)
	}
	if state.Hostnames == nil {
		t.Error("Hostnames is nil, want a non-nil empty slice")
	}
	if len(state.Hostnames) != 0 {
		t.Errorf("Hostnames = %v, want none", state.Hostnames)
	}
}
