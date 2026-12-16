package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// domainFixture is a store with a key, one application and one host -- what
// every test below hangs its domains off.
type domainFixture struct {
	st   *store.Store
	org  *store.OrgStore
	app  model.Application
	host model.Host
}

func newDomainFixture(t *testing.T) *domainFixture {
	t.Helper()
	ctx := context.Background()
	st, org := newStore(t)
	project, env := projectWithProduction(t, org, "shop")
	app, err := org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	return &domainFixture{st: st, org: org, app: app, host: host}
}

func TestSetDomainUpserts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	first, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "app.example.com",
		Service: "web", Port: 8080, TLS: true,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}
	if first.ID == "" {
		t.Fatal("SetDomain returned no id")
	}

	second, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "app.example.com",
		Service: "api", Port: 9090, TLS: false,
	})
	if err != nil {
		t.Fatalf("SetDomain again: %v", err)
	}

	if second.ID != first.ID {
		t.Errorf("id changed from %q to %q, want the same row updated", first.ID, second.ID)
	}
	if second.Service != "api" || second.Port != 9090 || second.TLS {
		t.Errorf("second = %+v, want service api, port 9090, tls false", second)
	}

	const q = `SELECT COUNT(*) FROM domains WHERE host_id = $1 AND domain = $2`
	if got := count(t, f.st, q, f.host.ID, "app.example.com"); got != 1 {
		t.Errorf("%d rows for (host, domain), want 1: SetDomain must upsert, not insert a second row", got)
	}
}

func TestDomainsAndDomainsOnHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	t.Run("no domains yet is empty, not nil", func(t *testing.T) {
		got, err := f.org.Domains(ctx, f.app.ID)
		if err != nil {
			t.Fatalf("Domains: %v", err)
		}
		if got == nil {
			t.Fatal("Domains = nil, want a non-nil empty slice")
		}
		if len(got) != 0 {
			t.Errorf("Domains = %+v, want none", got)
		}

		onHost, err := f.org.DomainsOnHost(ctx, f.host.ID)
		if err != nil {
			t.Fatalf("DomainsOnHost: %v", err)
		}
		if onHost == nil {
			t.Fatal("DomainsOnHost = nil, want a non-nil empty slice")
		}
		if len(onHost) != 0 {
			t.Errorf("DomainsOnHost = %+v, want none", onHost)
		}
	})

	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "zebra.example.com", Service: "web", Port: 80,
	}); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}
	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "alpha.example.com", Service: "web", Port: 81,
	}); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	t.Run("sorted by domain", func(t *testing.T) {
		got, err := f.org.Domains(ctx, f.app.ID)
		if err != nil {
			t.Fatalf("Domains: %v", err)
		}
		if len(got) != 2 || got[0].Domain != "alpha.example.com" || got[1].Domain != "zebra.example.com" {
			t.Fatalf("Domains = %+v, want alpha before zebra", got)
		}

		onHost, err := f.org.DomainsOnHost(ctx, f.host.ID)
		if err != nil {
			t.Fatalf("DomainsOnHost: %v", err)
		}
		if len(onHost) != 2 || onHost[0].Domain != "alpha.example.com" || onHost[1].Domain != "zebra.example.com" {
			t.Fatalf("DomainsOnHost = %+v, want alpha before zebra", onHost)
		}
	})
}

func TestDomainByID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	d, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "app.example.com", Service: "web", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	got, err := f.org.DomainByID(ctx, d.ID)
	if err != nil {
		t.Fatalf("DomainByID: %v", err)
	}
	if got.Domain != "app.example.com" {
		t.Errorf("Domain = %q, want %q", got.Domain, "app.example.com")
	}

	t.Run("missing", func(t *testing.T) {
		if _, err := f.org.DomainByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DomainByID(nope) = %v, want ErrNotFound", err)
		}
	})

	t.Run("another organization's domain is not found", func(t *testing.T) {
		other, otherApp, otherHost := secondOrgApp(t, f.st)
		theirs, err := other.SetDomain(ctx, model.Domain{
			ApplicationID: otherApp.ID, HostID: otherHost.ID, Domain: "other.example.com", Service: "web", Port: 80,
		})
		if err != nil {
			t.Fatalf("SetDomain in the other organization: %v", err)
		}
		if _, err := f.org.DomainByID(ctx, theirs.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DomainByID(the other organization's domain) = %v, want ErrNotFound", err)
		}
	})
}

func TestDeleteDomain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	d, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "app.example.com", Service: "web", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	if err := f.org.DeleteDomain(ctx, d.ID); err != nil {
		t.Fatalf("DeleteDomain: %v", err)
	}
	if _, err := f.org.DomainByID(ctx, d.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DomainByID after delete = %v, want ErrNotFound", err)
	}

	t.Run("deleting again is ErrNotFound", func(t *testing.T) {
		if err := f.org.DeleteDomain(ctx, d.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteDomain again = %v, want ErrNotFound", err)
		}
	})
}

// TestDeleteDomainClearsRedirectTarget checks the schema's own ON DELETE SET
// NULL: a domain that redirects to another keeps its own row when the target
// is deleted, reading back as a domain proxied nowhere rather than vanishing
// or dragging the redirect down with it.
func TestDeleteDomainClearsRedirectTarget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	target, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "example.com", Service: "web", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain target: %v", err)
	}
	redirect, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "www.example.com", RedirectTo: target.ID,
	})
	if err != nil {
		t.Fatalf("SetDomain redirect: %v", err)
	}

	if err := f.org.DeleteDomain(ctx, target.ID); err != nil {
		t.Fatalf("DeleteDomain: %v", err)
	}

	got, err := f.org.DomainByID(ctx, redirect.ID)
	if err != nil {
		t.Fatalf("DomainByID: %v", err)
	}
	if got.RedirectTo != "" {
		t.Errorf("RedirectTo = %q after its target was deleted, want empty", got.RedirectTo)
	}
}

// TestHostRoutes checks the one query a configure_proxy command is built
// from: it carries the compose project name computed the same way a deploy
// would, and a redirect resolves to the target's domain name rather than its
// id -- the agent knows nothing about ids.
func TestHostRoutes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	target, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "example.com",
		Service: "web", Port: 8080, TLS: true,
	})
	if err != nil {
		t.Fatalf("SetDomain target: %v", err)
	}
	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "www.example.com",
		RedirectTo: target.ID, TLS: true,
	}); err != nil {
		t.Fatalf("SetDomain redirect: %v", err)
	}

	routes, err := f.org.HostRoutes(ctx, f.host.ID)
	if err != nil {
		t.Fatalf("HostRoutes: %v", err)
	}
	if len(routes) != 2 {
		t.Fatalf("routes = %+v, want 2", routes)
	}
	proxied, redirect := routes[0], routes[1]
	if proxied.Domain != "example.com" || redirect.Domain != "www.example.com" {
		t.Fatalf("routes = %+v, want example.com then www.example.com, sorted", routes)
	}

	wantProject, err := model.ComposeProject("shop", "production", "storefront", f.app.ID)
	if err != nil {
		t.Fatalf("model.ComposeProject: %v", err)
	}
	if proxied.Project != wantProject {
		t.Errorf("proxied route Project = %q, want %q", proxied.Project, wantProject)
	}
	if redirect.Project != wantProject {
		t.Errorf("redirect route Project = %q, want %q", redirect.Project, wantProject)
	}
	if proxied.Service != "web" || proxied.Port != 8080 {
		t.Errorf("proxied route = %+v, want service web on port 8080", proxied)
	}
	if redirect.RedirectTo != "example.com" {
		t.Errorf("RedirectTo = %q, want the target's domain name %q, not its id", redirect.RedirectTo, "example.com")
	}
	if !redirect.RedirectTLS {
		t.Error("RedirectTLS = false, want true: the target is public and served with tls true")
	}
}

// TestHostRoutesRedirectTLSFollowsTheTargetsOwnColumn checks that
// RedirectTLS is the target's actual tls setting and not a guess from its
// name: a public-looking domain an operator turned tls off for redirects
// over plain http just the same as one that is not public at all, which
// matters most for a redirect to a target on a host this query never reads
// -- the agent there has no other way to learn it.
func TestHostRoutesRedirectTLSFollowsTheTargetsOwnColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	target, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "example.com",
		Service: "web", Port: 8080, TLS: false,
	})
	if err != nil {
		t.Fatalf("SetDomain target: %v", err)
	}
	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "www.example.com",
		RedirectTo: target.ID, TLS: true,
	}); err != nil {
		t.Fatalf("SetDomain redirect: %v", err)
	}

	routes, err := f.org.HostRoutes(ctx, f.host.ID)
	if err != nil {
		t.Fatalf("HostRoutes: %v", err)
	}
	var redirect model.ProxyRoute
	for _, r := range routes {
		if r.Domain == "www.example.com" {
			redirect = r
		}
	}
	if redirect.RedirectTLS {
		t.Error("RedirectTLS = true, want false: the target's own tls column is false")
	}
}

// TestHostRoutesExcludesADanglingRedirect checks that a redirect whose
// target was deleted -- RedirectTo cleared to "" by the foreign key, and
// never carrying a service of its own -- drops out of the route set rather
// than reaching checkedRoutes as an unrenderable row that would fail the
// whole host's configuration and leave the deleted target's old route
// active.
func TestHostRoutesExcludesADanglingRedirect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	target, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "example.com",
		Service: "web", Port: 8080, TLS: true,
	})
	if err != nil {
		t.Fatalf("SetDomain target: %v", err)
	}
	redirect, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "www.example.com",
		RedirectTo: target.ID, TLS: true,
	})
	if err != nil {
		t.Fatalf("SetDomain redirect: %v", err)
	}
	if err := f.org.DeleteDomain(ctx, target.ID); err != nil {
		t.Fatalf("DeleteDomain target: %v", err)
	}

	routes, err := f.org.HostRoutes(ctx, f.host.ID)
	if err != nil {
		t.Fatalf("HostRoutes: %v", err)
	}
	if len(routes) != 0 {
		t.Fatalf("routes = %+v, want the dangling redirect left out", routes)
	}

	// The row itself is still there, visible and fixable.
	got, err := f.org.DomainByID(ctx, redirect.ID)
	if err != nil {
		t.Fatalf("DomainByID: %v", err)
	}
	if got.RedirectTo != "" {
		t.Errorf("RedirectTo = %q, want empty now that its target is gone", got.RedirectTo)
	}
}

func TestSetHostProxy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	if err := f.org.SetHostProxy(ctx, f.host.ID, true, "ops@example.com"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}

	got, err := f.org.HostByID(ctx, f.host.ID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if !got.ProxyEnabled || got.ProxyEmail != "ops@example.com" {
		t.Errorf("host = %+v, want the proxy enabled with the address set", got)
	}

	t.Run("reflected in ListHosts", func(t *testing.T) {
		hosts, err := f.org.ListHosts(ctx)
		if err != nil {
			t.Fatalf("ListHosts: %v", err)
		}
		var found bool
		for _, h := range hosts {
			if h.ID != f.host.ID {
				continue
			}
			found = true
			if !h.ProxyEnabled || h.ProxyEmail != "ops@example.com" {
				t.Errorf("host in list = %+v, want the proxy enabled with the address set", h)
			}
		}
		if !found {
			t.Fatal("the host was not found in ListHosts")
		}
	})

	t.Run("turning it back off clears the address", func(t *testing.T) {
		if err := f.org.SetHostProxy(ctx, f.host.ID, false, ""); err != nil {
			t.Fatalf("SetHostProxy: %v", err)
		}
		got, err := f.org.HostByID(ctx, f.host.ID)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		if got.ProxyEnabled || got.ProxyEmail != "" {
			t.Errorf("host = %+v, want the proxy disabled and the address cleared", got)
		}
	})

	t.Run("another organization's host is ErrNotFound", func(t *testing.T) {
		_, _, theirHost := secondOrgApp(t, f.st)
		if err := f.org.SetHostProxy(ctx, theirHost.ID, true, "x@example.com"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SetHostProxy(the other organization's host) = %v, want ErrNotFound", err)
		}
	})
}

// TestSetDomainInstantRoundTrips checks that the instant column survives a
// write and a read back, and defaults to false for a domain nobody marked.
func TestSetDomainInstantRoundTrips(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	ordinary, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "shop.example.com", Service: "web", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}
	if ordinary.Instant {
		t.Error("a domain nobody marked instant reads back instant")
	}

	instant, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "shop-production.apps.example.com",
		Service: "web", Port: 80, TLS: true, Instant: true,
	})
	if err != nil {
		t.Fatalf("SetDomain (instant): %v", err)
	}
	if !instant.Instant {
		t.Error("Instant = false, want true")
	}

	got, err := f.org.DomainByID(ctx, instant.ID)
	if err != nil {
		t.Fatalf("DomainByID: %v", err)
	}
	if !got.Instant {
		t.Error("Instant did not survive a read back by id")
	}
}

// TestSetDomainPrimary checks that it flips is_primary on its own, leaving
// every other column untouched.
func TestSetDomainPrimary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	d, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "shop.example.com",
		Service: "web", Port: 8080, Primary: true, Instant: true,
	})
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	if err := f.org.SetDomainPrimary(ctx, d.ID, false); err != nil {
		t.Fatalf("SetDomainPrimary: %v", err)
	}
	got, err := f.org.DomainByID(ctx, d.ID)
	if err != nil {
		t.Fatalf("DomainByID: %v", err)
	}
	if got.Primary {
		t.Error("Primary = true after SetDomainPrimary(false)")
	}
	if got.Service != "web" || got.Port != 8080 || !got.Instant {
		t.Errorf("SetDomainPrimary touched other columns: got = %+v", got)
	}

	t.Run("another organization's domain is ErrNotFound", func(t *testing.T) {
		other, otherApp, otherHost := secondOrgApp(t, f.st)
		theirs, err := other.SetDomain(ctx, model.Domain{
			ApplicationID: otherApp.ID, HostID: otherHost.ID, Domain: "other.example.com", Service: "web", Port: 80,
		})
		if err != nil {
			t.Fatalf("SetDomain in the other organization: %v", err)
		}
		if err := f.org.SetDomainPrimary(ctx, theirs.ID, true); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SetDomainPrimary(the other organization's domain) = %v, want ErrNotFound", err)
		}
	})
}

// TestRemoveInstantDomains checks that it deletes only a host's instant
// domains, leaving an ordinary one and another host's instant domain alone,
// and that removing none is not an error.
func TestRemoveInstantDomains(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDomainFixture(t)

	if err := f.org.RemoveInstantDomains(ctx, f.host.ID); err != nil {
		t.Fatalf("RemoveInstantDomains with nothing to remove: %v", err)
	}

	ordinary, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "shop.example.com", Service: "web", Port: 8080,
	})
	if err != nil {
		t.Fatalf("SetDomain (ordinary): %v", err)
	}
	instant, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: f.host.ID, Domain: "shop-production.apps.example.com",
		Service: "web", Port: 80, Instant: true,
	})
	if err != nil {
		t.Fatalf("SetDomain (instant): %v", err)
	}
	otherHost, _, err := f.org.AddHost(ctx, "web-2")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	otherInstant, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: f.app.ID, HostID: otherHost.ID, Domain: "shop-production.apps2.example.com",
		Service: "web", Port: 80, Instant: true,
	})
	if err != nil {
		t.Fatalf("SetDomain (other host's instant): %v", err)
	}

	if err := f.org.RemoveInstantDomains(ctx, f.host.ID); err != nil {
		t.Fatalf("RemoveInstantDomains: %v", err)
	}

	if _, err := f.org.DomainByID(ctx, instant.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the instant domain survived: err = %v, want ErrNotFound", err)
	}
	if _, err := f.org.DomainByID(ctx, ordinary.ID); err != nil {
		t.Errorf("the ordinary domain was removed too: %v", err)
	}
	if _, err := f.org.DomainByID(ctx, otherInstant.ID); err != nil {
		t.Errorf("another host's instant domain was removed: %v", err)
	}
}
