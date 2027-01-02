package hub

import (
	"context"
	"errors"
	"fmt"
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

// setDomain gives the fixture's application a proxied domain on host, the
// shape every tunnel test needs to have something for the tunnel to carry.
func (f *deployFixture) setDomain(t *testing.T, host model.Host, domain string, port int) model.Domain {
	t.Helper()
	d, err := f.org.SetDomain(context.Background(), model.Domain{ApplicationID: f.app.ID, HostID: host.ID, Domain: domain, Port: port})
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

// TestTunnels checks that the aggregate listing carries the organization's
// credentials and one state per attached host, and that TunnelState -- what
// it calls per host -- survives being handed a host whose credential the
// column has not caught up with yet.
func TestTunnels(t *testing.T) {
	ctx := context.Background()
	provider := &fakeTunnelProvider{}
	f := newTunnelFixture(t, provider, "nat-host")
	f.setDomain(t, f.host, "shop.example.com", 8080)
	cred := f.addTunnelCredential(t, "prod-cloudflare")
	if err := f.org.SetHostTunnel(ctx, f.host.ID, cred.ID, "nat-host.example.com", "provider-id"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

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
