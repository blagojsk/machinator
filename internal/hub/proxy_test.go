package hub

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// waitForEvents polls until at least want events of kind have been recorded
// for f's organization, and returns them. Configuring a proxy runs on a
// detached goroutine no request waits for, so this is what every assertion
// about its outcome waits on -- the same shape as settled, for an outcome
// that is an event rather than a row.
func waitForEvents(t *testing.T, f *deployFixture, kind string, want int) []model.Event {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		events, err := f.Events(context.Background(), f.actor, store.EventFilter{Kind: kind})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		if len(events) >= want {
			return events
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for %d %s event(s); have %d", want, kind, len(events))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// assertNoCommandArrives polls briefly and fails as soon as agent has
// received anything. It is the negative half of waitForEvents, for the one
// assertion that is about something that must never happen: there is nothing
// to poll toward, so this is the closest a deadline loop gets to it.
func assertNoCommandArrives(t *testing.T, agent *deployAgent, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if sent := agent.commands(); len(sent) != 0 {
			t.Fatalf("host received %+v, want nothing", sent)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSetDomainRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("a domain that is not a hostname", func(t *testing.T) {
		f := newDeployFixture(t)
		_, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "not a domain!", Port: 8080,
		})
		if !errors.Is(err, model.ErrInvalidName) {
			t.Fatalf("err = %v, want model.ErrInvalidName", err)
		}
	})

	t.Run("a host the application does not run on", func(t *testing.T) {
		f := newDeployFixture(t)
		other := f.online(t, "web-2") // not one of f.app's hosts
		_, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: other.ID, Domain: "shop.example.com", Port: 8080,
		})
		if !errors.Is(err, ErrHostNotInApplication) {
			t.Fatalf("err = %v, want ErrHostNotInApplication", err)
		}
	})

	t.Run("a port out of range", func(t *testing.T) {
		f := newDeployFixture(t)
		_, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "shop.example.com", Port: 70000,
		})
		if err == nil {
			t.Fatal("SetDomain with port 70000 succeeded, want a refusal")
		}
	})

	t.Run("a domain redirecting to itself", func(t *testing.T) {
		f := newDeployFixture(t)
		created, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
		})
		if err != nil {
			t.Fatalf("SetDomain: %v", err)
		}
		_, err = f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: created.Domain, RedirectTo: created.Domain,
		})
		if err == nil {
			t.Fatal("SetDomain redirecting a domain to itself succeeded, want a refusal")
		}
	})
}

// TestSetDomainDefaultsServiceToTheApplicationName checks that leaving
// Service empty picks up the application's own name, which is what its
// compose file calls its one service for the common case of one.
func TestSetDomainDefaultsServiceToTheApplicationName(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	created, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}
	if created.Service != f.app.Name {
		t.Errorf("service = %q, want the application's own name %q", created.Service, f.app.Name)
	}
}

// TestSetDomainRedirect checks that a redirect is stored by the target's id
// -- never the name a caller may have typed -- with the service and port
// cleared, and that a caller may name the target either way: by its id or by
// the domain itself.
func TestSetDomainRedirect(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	target, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain (target): %v", err)
	}

	tests := []struct {
		name       string
		domain     string
		redirectTo string
	}{
		{"by the target's id", "www.shop.example.com", target.ID},
		{"by the target's own domain", "shop2.example.com", target.Domain},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			redirect, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
				HostID: f.host.ID, Domain: tt.domain, RedirectTo: tt.redirectTo,
			})
			if err != nil {
				t.Fatalf("SetDomain: %v", err)
			}
			if redirect.RedirectTo != target.ID {
				t.Errorf("redirect_to = %q, want the target's id %q", redirect.RedirectTo, target.ID)
			}
			if redirect.Service != "" || redirect.Port != 0 {
				t.Errorf("a redirect carries service=%q port=%d, want both cleared", redirect.Service, redirect.Port)
			}
		})
	}
}

// TestSetDomainRejectsRedirectCycles checks the indirect form of "a domain
// cannot redirect to itself": A redirecting to B and then B redirecting back
// to A, or to a longer chain that eventually reaches A, would have Caddy
// answer every one of those requests with a 308 to the next hop forever.
func TestSetDomainRejectsRedirectCycles(t *testing.T) {
	ctx := context.Background()

	t.Run("a direct two-domain cycle", func(t *testing.T) {
		f := newDeployFixture(t)
		a, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "a.example.com", Port: 8080,
		})
		if err != nil {
			t.Fatalf("SetDomain a: %v", err)
		}
		if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "b.example.com", RedirectTo: a.ID,
		}); err != nil {
			t.Fatalf("SetDomain b: %v", err)
		}
		// a already proxies to a service; repointing it to redirect at b
		// would close the loop a <-> b.
		if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "a.example.com", RedirectTo: "b.example.com",
		}); err == nil {
			t.Fatal("SetDomain a -> b -> a = nil error, want a refusal")
		}
	})

	t.Run("a longer chain", func(t *testing.T) {
		f := newDeployFixture(t)
		a, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "a.example.com", Port: 8080,
		})
		if err != nil {
			t.Fatalf("SetDomain a: %v", err)
		}
		b, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "b.example.com", RedirectTo: a.ID,
		})
		if err != nil {
			t.Fatalf("SetDomain b: %v", err)
		}
		if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "c.example.com", RedirectTo: b.ID,
		}); err != nil {
			t.Fatalf("SetDomain c: %v", err)
		}
		// Repointing a at c would close a -> c -> b -> a.
		if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "a.example.com", RedirectTo: "c.example.com",
		}); err == nil {
			t.Fatal("SetDomain a -> c -> b -> a = nil error, want a refusal")
		}
	})
}

// TestSetDomainTwiceKeepsTheIDAndReplacesTheRest is what makes `domain add`
// idempotent: setting the same (host, domain) again is one row, not two, and
// every other field reads back as whatever the second call sent.
func TestSetDomainTwiceKeepsTheIDAndReplacesTheRest(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	first, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Service: "storefront", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain (first): %v", err)
	}

	second, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Service: "storefront", Port: 9090, Primary: true,
	})
	if err != nil {
		t.Fatalf("SetDomain (second): %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("id = %q, want the first row's id %q", second.ID, first.ID)
	}
	if second.Port != 9090 || !second.Primary {
		t.Errorf("second = %+v, want port 9090 and primary", second)
	}

	domains, err := f.Domains(ctx, f.actor, f.app.ID)
	if err != nil {
		t.Fatalf("Domains: %v", err)
	}
	if len(domains) != 1 {
		t.Fatalf("domains = %+v, want exactly one row after setting the same domain twice", domains)
	}
}

// TestDomainWritesExactlyOneActionEvent checks that SetDomain and
// RemoveDomain each leave exactly one action event naming the actor -- with
// the fixture's host proxy off throughout, so a reconfiguration this write
// might otherwise trigger never has an event of its own to be confused with.
func TestDomainWritesExactlyOneActionEvent(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	f.events.take() // discard the project and application creation events

	created, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}
	events := f.events.take()
	if len(events) != 1 {
		t.Fatalf("SetDomain emitted %+v, want exactly one event", events)
	}
	if events[0].Kind != model.EventAction || events[0].Actor != f.actor.Actor() {
		t.Errorf("event = %+v, want an action naming %q", events[0], f.actor.Actor())
	}

	if err := f.RemoveDomain(ctx, f.actor, f.app, created); err != nil {
		t.Fatalf("RemoveDomain: %v", err)
	}
	events = f.events.take()
	if len(events) != 1 {
		t.Fatalf("RemoveDomain emitted %+v, want exactly one event", events)
	}
	if events[0].Kind != model.EventAction || events[0].Actor != f.actor.Actor() {
		t.Errorf("event = %+v, want an action naming %q", events[0], f.actor.Actor())
	}
}

// TestEnableProxyQueuesConfigureProxyCommand checks the whole shape of what
// enabling the proxy on an online host sends it: one configure_proxy command
// on the proxy target, carrying Enabled true, the email given, and the
// host's current route set, and a proxy_configured event at info once the
// agent has answered.
func TestEnableProxyQueuesConfigureProxyCommand(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
	}); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	agent := &deployAgent{}
	startDeployAgent(t, f, agent, f.host.ID)

	state, err := f.EnableProxy(ctx, f.actor, f.host, "ops@example.com")
	if err != nil {
		t.Fatalf("EnableProxy: %v", err)
	}
	if !state.Enabled || state.Email != "ops@example.com" {
		t.Fatalf("state = %+v, want it enabled with the email given", state)
	}

	events := waitForEvents(t, f, model.EventProxyConfigured, 1)
	if events[0].Severity != model.Info {
		t.Errorf("severity = %q, want %q", events[0].Severity, model.Info)
	}

	sent := agent.commands()
	if len(sent) != 1 {
		t.Fatalf("host received %d command(s), want 1", len(sent))
	}
	cmd := sent[0]
	if cmd.Kind != model.ConfigureProxy || cmd.Target != model.ProxyTarget {
		t.Fatalf("command = %+v, want a %s on target %q", cmd, model.ConfigureProxy, model.ProxyTarget)
	}
	if cmd.Proxy == nil {
		t.Fatal("the command carries no proxy spec")
	}
	if !cmd.Proxy.Enabled || cmd.Proxy.Email != "ops@example.com" {
		t.Errorf("proxy spec = %+v, want enabled with the email given", cmd.Proxy)
	}

	routes, err := f.HostRoutes(ctx, f.actor, f.host.ID)
	if err != nil {
		t.Fatalf("HostRoutes: %v", err)
	}
	if len(routes) != 1 {
		t.Fatalf("HostRoutes = %+v, want the one domain that was set", routes)
	}
	if len(cmd.Proxy.Routes) != 1 || cmd.Proxy.Routes[0].Domain != routes[0].Domain {
		t.Errorf("command routes = %+v, want %+v", cmd.Proxy.Routes, routes)
	}
}

// TestConfigureProxyAgentFailureIsCritical checks that a host refusing the
// route set it was sent leaves a critical proxy_failed event: a host serving
// the wrong thing, or nothing at all, is not something to find out from a
// page.
func TestConfigureProxyAgentFailureIsCritical(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	agent := &deployAgent{fail: "caddy: could not bind :443"}
	startDeployAgent(t, f, agent, f.host.ID)

	if _, err := f.EnableProxy(ctx, f.actor, f.host, ""); err != nil {
		t.Fatalf("EnableProxy: %v", err)
	}

	events := waitForEvents(t, f, model.EventProxyFailed, 1)
	if events[0].Severity != model.Critical {
		t.Errorf("severity = %q, want %q", events[0].Severity, model.Critical)
	}
}

// TestSetDomainQueuesAConfigureProxyOnlyWhenTheHostsProxyIsOn checks the
// gate every domain write goes through: a domain set on a host whose proxy
// is off is a row and nothing more, and only once the proxy is on does
// setting one reach the host at all.
func TestSetDomainQueuesAConfigureProxyOnlyWhenTheHostsProxyIsOn(t *testing.T) {
	ctx := context.Background()

	t.Run("the proxy is off", func(t *testing.T) {
		f := newDeployFixture(t)
		agent := &deployAgent{}
		startDeployAgent(t, f, agent, f.host.ID)

		if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
		}); err != nil {
			t.Fatalf("SetDomain: %v", err)
		}
		assertNoCommandArrives(t, agent, 300*time.Millisecond)
	})

	t.Run("the proxy is on", func(t *testing.T) {
		f := newDeployFixture(t)
		agent := &deployAgent{}
		startDeployAgent(t, f, agent, f.host.ID)
		if _, err := f.EnableProxy(ctx, f.actor, f.host, ""); err != nil {
			t.Fatalf("EnableProxy: %v", err)
		}
		waitForEvents(t, f, model.EventProxyConfigured, 1)

		if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
			HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
		}); err != nil {
			t.Fatalf("SetDomain: %v", err)
		}
		waitForEvents(t, f, model.EventProxyConfigured, 2)
		if sent := agent.commands(); len(sent) != 2 {
			t.Errorf("host received %d command(s), want 2 (enabling, then the domain)", len(sent))
		}
	})
}

// TestDeploySendsConfigureProxyWhenTheHostsProxyIsOn checks the other path
// into reconfigureProxy: a successful deploy replaces the containers the
// proxy reaches, so it sends the route set again on top of the deploy
// command itself.
func TestDeploySendsConfigureProxyWhenTheHostsProxyIsOn(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
	}); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	agent := &deployAgent{commit: "abcdef1"}
	startDeployAgent(t, f, agent, f.host.ID)

	if _, err := f.EnableProxy(ctx, f.actor, f.host, ""); err != nil {
		t.Fatalf("EnableProxy: %v", err)
	}
	waitForEvents(t, f, model.EventProxyConfigured, 1)

	if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	f.settled(t, 1)
	// One configure_proxy for enabling and a second for the deploy that
	// followed: the second is what this test is actually after.
	waitForEvents(t, f, model.EventProxyConfigured, 2)

	var sawDeploy, sawConfigure bool
	for _, cmd := range agent.commands() {
		switch cmd.Kind {
		case model.DeployApplication:
			sawDeploy = true
		case model.ConfigureProxy:
			sawConfigure = true
		}
	}
	if !sawDeploy || !sawConfigure {
		t.Fatalf("host received %+v, want a %s and a %s",
			agent.commands(), model.DeployApplication, model.ConfigureProxy)
	}
}

// TestDisableProxySendsADisableCommand checks that turning the proxy off
// still sends a command -- the host has to be told to take its container
// down -- and that the command it gets carries Enabled false.
func TestDisableProxySendsADisableCommand(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	agent := &deployAgent{}
	startDeployAgent(t, f, agent, f.host.ID)

	if _, err := f.EnableProxy(ctx, f.actor, f.host, "ops@example.com"); err != nil {
		t.Fatalf("EnableProxy: %v", err)
	}
	waitForEvents(t, f, model.EventProxyConfigured, 1)

	state, err := f.DisableProxy(ctx, f.actor, f.host)
	if err != nil {
		t.Fatalf("DisableProxy: %v", err)
	}
	if state.Enabled {
		t.Error("state.Enabled is true after DisableProxy")
	}
	waitForEvents(t, f, model.EventProxyConfigured, 2)

	sent := agent.commands()
	last := sent[len(sent)-1]
	if last.Kind != model.ConfigureProxy || last.Proxy == nil || last.Proxy.Enabled {
		t.Errorf("last command = %+v, want a %s with Enabled false", last, model.ConfigureProxy)
	}
}

// TestDeleteApplicationReconfiguresProxy checks that removing an application
// -- which takes its domains with it through the foreign key, never through
// RemoveDomain -- still tells a proxy-enabled host its route set has
// shrunk, exactly as removing the domain by hand would.
func TestDeleteApplicationReconfiguresProxy(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	agent := &deployAgent{}
	startDeployAgent(t, f, agent, f.host.ID)

	if _, err := f.SetDomain(ctx, f.actor, f.app, model.Domain{
		HostID: f.host.ID, Domain: "shop.example.com", Port: 8080,
	}); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}
	if _, err := f.EnableProxy(ctx, f.actor, f.host, "ops@example.com"); err != nil {
		t.Fatalf("EnableProxy: %v", err)
	}
	waitForEvents(t, f, model.EventProxyConfigured, 1)

	if err := f.DeleteApplication(ctx, f.actor, f.app.ID); err != nil {
		t.Fatalf("DeleteApplication: %v", err)
	}

	events := waitForEvents(t, f, model.EventProxyConfigured, 2)
	if events[len(events)-1].Severity != model.Info {
		t.Errorf("severity = %q, want %q", events[len(events)-1].Severity, model.Info)
	}

	sent := agent.commands()
	last := sent[len(sent)-1]
	if last.Kind != model.ConfigureProxy || last.Proxy == nil {
		t.Fatalf("last command = %+v, want a %s", last, model.ConfigureProxy)
	}
	if len(last.Proxy.Routes) != 0 {
		t.Errorf("routes sent after the application was deleted = %+v, want none", last.Proxy.Routes)
	}
}
