package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeTunnelPrivateKey is the string a relay credential's config carries in
// these tests, shaped like fakePrivateKey in gitsources_test.go: the store
// never parses it, so any string round-trips.
const fakeTunnelPrivateKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nfake-relay\n-----END OPENSSH PRIVATE KEY-----"

// cloudflareAPIToken is the secret every cloudflare credential fixture below
// seals, distinct enough from an ordinary word that a test asserting its
// absence from a listing or a record is not fooled by a coincidental match.
const cloudflareAPIToken = "cf-s3cr3t-api-token"

// tunnelFixture is a store with a secrets key installed -- what every tunnel
// credential test below seals a configuration under.
type tunnelFixture struct {
	st  *store.Store
	org *store.OrgStore
}

func newTunnelFixture(t *testing.T) *tunnelFixture {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(randomKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	return &tunnelFixture{st: st, org: org}
}

// TestAddCloudflareTunnelCredentialSealsConfiguration is the promise the
// type itself makes: [model.TunnelCredential] carries the provider and the
// name and nothing of the account id, the zone id or the API token, and
// [store.OrgStore.TunnelCredentialConfig] is the only read that opens them,
// returning exactly what was sealed.
func TestAddCloudflareTunnelCredentialSealsConfiguration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)

	cred, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod", model.TunnelCredentialConfig{
		AccountID: "acct-1", ZoneID: "zone-1", APIToken: cloudflareAPIToken,
	}, "", "")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	if cred.Provider != model.CloudflareTunnel || cred.Name != "cf-prod" {
		t.Errorf("cred = %+v", cred)
	}
	if cred.PublicKey != "" {
		t.Errorf("public key = %q, want empty for a cloudflare credential", cred.PublicKey)
	}
	if cred.RelayHostID != "" {
		t.Errorf("relay host id = %q, want empty for a cloudflare credential", cred.RelayHostID)
	}

	t.Run("the record carries no secret material", func(t *testing.T) {
		encoded, err := json.Marshal(cred)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if strings.Contains(string(encoded), cloudflareAPIToken) ||
			strings.Contains(string(encoded), "acct-1") || strings.Contains(string(encoded), "zone-1") {
			t.Errorf("the encoded record carries the sealed configuration: %s", encoded)
		}
	})

	t.Run("a fresh read carries the same provider, name and empty fields", func(t *testing.T) {
		got, err := f.org.TunnelCredentialByID(ctx, cred.ID)
		if err != nil {
			t.Fatalf("TunnelCredentialByID: %v", err)
		}
		if got.Provider != model.CloudflareTunnel || got.Name != "cf-prod" || got.PublicKey != "" || got.RelayHostID != "" {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("TunnelCredentialConfig opens exactly what was stored", func(t *testing.T) {
		config, err := f.org.TunnelCredentialConfig(ctx, cred.ID)
		if err != nil {
			t.Fatalf("TunnelCredentialConfig: %v", err)
		}
		if config.AccountID != "acct-1" || config.ZoneID != "zone-1" || config.APIToken != cloudflareAPIToken {
			t.Errorf("config = %+v", config)
		}
	})
}

// TestAddRelayTunnelCredential checks the relay provider's own fields: the
// public key and the relay host id both round trip through the record
// AddTunnelCredential returns and through a fresh read, exactly as the
// cloudflare provider's account id and zone id round trip through its own
// sealed configuration.
func TestAddRelayTunnelCredential(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	relayHostID := addHost(t, f.org, "relay-1")
	const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA nat-host"

	cred, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "to-relay-1",
		model.TunnelCredentialConfig{PrivateKey: fakeTunnelPrivateKey}, publicKey, relayHostID)
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	if cred.Provider != model.RelayTunnel || cred.PublicKey != publicKey || cred.RelayHostID != relayHostID {
		t.Fatalf("cred = %+v, want provider %q, public key %q, relay host %q",
			cred, model.RelayTunnel, publicKey, relayHostID)
	}

	t.Run("a fresh read carries the public key and the relay host id", func(t *testing.T) {
		got, err := f.org.TunnelCredentialByID(ctx, cred.ID)
		if err != nil {
			t.Fatalf("TunnelCredentialByID: %v", err)
		}
		if got.PublicKey != publicKey || got.RelayHostID != relayHostID {
			t.Errorf("got = %+v", got)
		}
	})

	t.Run("TunnelCredentialConfig opens the private key", func(t *testing.T) {
		config, err := f.org.TunnelCredentialConfig(ctx, cred.ID)
		if err != nil {
			t.Fatalf("TunnelCredentialConfig: %v", err)
		}
		if config.PrivateKey != fakeTunnelPrivateKey {
			t.Errorf("private key = %q, want %q", config.PrivateKey, fakeTunnelPrivateKey)
		}
	})
}

// TestAddTunnelCredentialNoSecretsKey checks the same rule every sealed
// write makes: with no secrets key installed, AddTunnelCredential fails
// closed with [store.ErrNoSecretsKey] rather than storing the configuration
// unsealed.
func TestAddTunnelCredentialNoSecretsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, _, org := storetest.OrgFixture(t)
	_, err := org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod", model.TunnelCredentialConfig{
		AccountID: "acct-1", ZoneID: "zone-1", APIToken: cloudflareAPIToken,
	}, "", "")
	if !errors.Is(err, store.ErrNoSecretsKey) {
		t.Errorf("AddTunnelCredential with no key = %v, want ErrNoSecretsKey", err)
	}
}

// TestTunnelCredentialNameUniquePerOrganization checks the constraint
// AddTunnelCredential reads as a sentence: a name taken once in an
// organization is refused again and names it, and the same name is free in
// another organization.
func TestTunnelCredentialNameUniquePerOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)

	if _, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", ""); err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	_, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: "another-token"}, "", "")
	if err == nil {
		t.Fatal("a duplicate name was accepted")
	}
	if !strings.Contains(err.Error(), "cf-prod") {
		t.Errorf("error = %q, want it to name %q", err, "cf-prod")
	}

	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := f.st.Org(other.ID).AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: "yet-another-token"}, "", ""); err != nil {
		t.Errorf("the same name in another organization was refused: %v", err)
	}
}

// TestListTunnelCredentials checks that the listing is sorted by name and
// that an organization with none reads back an empty slice, never nil.
func TestListTunnelCredentials(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)

	t.Run("none yet is empty, not nil", func(t *testing.T) {
		creds, err := f.org.ListTunnelCredentials(ctx)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		if creds == nil {
			t.Fatal("ListTunnelCredentials = nil, want a non-nil empty slice")
		}
		if len(creds) != 0 {
			t.Errorf("ListTunnelCredentials = %+v, want none", creds)
		}
	})

	if _, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "zebra",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", ""); err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	if _, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "alpha",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", ""); err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}

	t.Run("sorted by name", func(t *testing.T) {
		creds, err := f.org.ListTunnelCredentials(ctx)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		if len(creds) != 2 || creds[0].Name != "alpha" || creds[1].Name != "zebra" {
			t.Fatalf("ListTunnelCredentials = %+v, want alpha before zebra", creds)
		}
	})
}

// TestTunnelCredentialLookups checks that both TunnelCredentialByID and
// TunnelCredentialByName resolve the same row, and that an unknown one of
// either wraps [store.ErrNotFound].
func TestTunnelCredentialLookups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	cred, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", "")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}

	t.Run("by id", func(t *testing.T) {
		got, err := f.org.TunnelCredentialByID(ctx, cred.ID)
		if err != nil || got.ID != cred.ID {
			t.Fatalf("TunnelCredentialByID = %+v, %v", got, err)
		}
	})
	t.Run("by name", func(t *testing.T) {
		got, err := f.org.TunnelCredentialByName(ctx, "cf-prod")
		if err != nil || got.ID != cred.ID {
			t.Fatalf("TunnelCredentialByName = %+v, %v", got, err)
		}
	})
	t.Run("unknown id", func(t *testing.T) {
		if _, err := f.org.TunnelCredentialByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("TunnelCredentialByID(nope) = %v, want ErrNotFound", err)
		}
	})
	t.Run("unknown name", func(t *testing.T) {
		if _, err := f.org.TunnelCredentialByName(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("TunnelCredentialByName(nope) = %v, want ErrNotFound", err)
		}
	})
}

// TestTunnelCredentialsDoNotCrossOrganizations is the tenancy wall: another
// organization's handle finds nothing of this one's tunnel credential,
// whether by id, by name, in its listing or through its sealed
// configuration.
func TestTunnelCredentialsDoNotCrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	cred, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", "")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	b := f.st.Org(other.ID)

	t.Run("not found by id", func(t *testing.T) {
		if _, err := b.TunnelCredentialByID(ctx, cred.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("TunnelCredentialByID = %v, want ErrNotFound", err)
		}
	})
	t.Run("not found by name", func(t *testing.T) {
		if _, err := b.TunnelCredentialByName(ctx, "cf-prod"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("TunnelCredentialByName = %v, want ErrNotFound", err)
		}
	})
	t.Run("config not found", func(t *testing.T) {
		if _, err := b.TunnelCredentialConfig(ctx, cred.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("TunnelCredentialConfig = %v, want ErrNotFound", err)
		}
	})
	t.Run("not listed", func(t *testing.T) {
		creds, err := b.ListTunnelCredentials(ctx)
		if err != nil {
			t.Fatalf("ListTunnelCredentials: %v", err)
		}
		if len(creds) != 0 {
			t.Errorf("the other organization sees %+v", creds)
		}
	})
}

// TestSetHostTunnel checks that attaching a host to a credential records the
// credential, the hostname and the provider id on the host, that an empty
// credential id detaches it, and that TunnelledHosts returns only the hosts
// still attached, sorted by name.
func TestSetHostTunnel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	cred, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", "")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	zebraID := addHost(t, f.org, "zebra")
	alphaID := addHost(t, f.org, "alpha")
	bareID := addHost(t, f.org, "bare")

	if err := f.org.SetHostTunnel(ctx, zebraID, cred.ID, "zebra.example.com", "cf-tunnel-1"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}
	if err := f.org.SetHostTunnel(ctx, alphaID, cred.ID, "alpha.example.com", "cf-tunnel-2"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	t.Run("the host reads back the credential, the hostname and the provider id", func(t *testing.T) {
		got, err := f.org.HostByID(ctx, zebraID)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		if got.TunnelID != cred.ID || got.TunnelHostname != "zebra.example.com" || got.TunnelProviderID != "cf-tunnel-1" {
			t.Errorf("host = %+v", got)
		}
	})

	t.Run("TunnelledHosts returns only attached hosts, sorted by name", func(t *testing.T) {
		hosts, err := f.org.TunnelledHosts(ctx)
		if err != nil {
			t.Fatalf("TunnelledHosts: %v", err)
		}
		if len(hosts) != 2 || hosts[0].ID != alphaID || hosts[1].ID != zebraID {
			t.Fatalf("TunnelledHosts = %+v, want alpha then zebra, not %q", hosts, bareID)
		}
	})

	t.Run("an empty credential id detaches the host", func(t *testing.T) {
		if err := f.org.SetHostTunnel(ctx, zebraID, "", "", ""); err != nil {
			t.Fatalf("SetHostTunnel(detach): %v", err)
		}
		got, err := f.org.HostByID(ctx, zebraID)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		if got.TunnelID != "" || got.TunnelHostname != "" || got.TunnelProviderID != "" {
			t.Errorf("host after detach = %+v, want every tunnel field empty", got)
		}

		hosts, err := f.org.TunnelledHosts(ctx)
		if err != nil {
			t.Fatalf("TunnelledHosts: %v", err)
		}
		if len(hosts) != 1 || hosts[0].ID != alphaID {
			t.Fatalf("TunnelledHosts after detach = %+v, want only alpha", hosts)
		}
	})
}

// TestDeleteTunnelCredentialRefusedWhileHostUsesIt checks the sentence
// DeleteTunnelCredential turns the foreign key into: it names the host that
// still reaches the credential, and succeeds once that host is detached.
func TestDeleteTunnelCredentialRefusedWhileHostUsesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	cred, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", "")
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	hostID := addHost(t, f.org, "web-1")
	if err := f.org.SetHostTunnel(ctx, hostID, cred.ID, "web.example.com", "cf-tunnel-1"); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	err = f.org.DeleteTunnelCredential(ctx, cred.ID)
	if err == nil {
		t.Fatal("DeleteTunnelCredential while in use was accepted")
	}
	if !strings.Contains(err.Error(), "web-1") {
		t.Errorf("error = %q, want it to name %q", err, "web-1")
	}

	if err := f.org.SetHostTunnel(ctx, hostID, "", "", ""); err != nil {
		t.Fatalf("SetHostTunnel(detach): %v", err)
	}
	if err := f.org.DeleteTunnelCredential(ctx, cred.ID); err != nil {
		t.Fatalf("DeleteTunnelCredential: %v", err)
	}
	if _, err := f.org.TunnelCredentialByID(ctx, cred.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("TunnelCredentialByID after delete = %v, want ErrNotFound", err)
	}
}

// TestRelayKeys checks the whole of what a configure_relay command carries:
// the public keys of relay credentials that a host actually forwards
// through, sorted, and nothing else -- a relay credential nothing is
// attached to contributes no key, and neither does a credential of the
// other provider, even one pointed at the same relay and attached to a
// host.
func TestRelayKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	relayID := addHost(t, f.org, "relay-1")

	attached, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "nat-b",
		model.TunnelCredentialConfig{PrivateKey: fakeTunnelPrivateKey},
		"ssh-ed25519 AAAAB nat-b", relayID)
	if err != nil {
		t.Fatalf("AddTunnelCredential(attached): %v", err)
	}
	attachedHost := addHost(t, f.org, "nat-b-host")
	if err := f.org.SetHostTunnel(ctx, attachedHost, attached.ID, "", ""); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	second, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "nat-a",
		model.TunnelCredentialConfig{PrivateKey: fakeTunnelPrivateKey},
		"ssh-ed25519 AAAAA nat-a", relayID)
	if err != nil {
		t.Fatalf("AddTunnelCredential(second attached): %v", err)
	}
	secondHost := addHost(t, f.org, "nat-a-host")
	if err := f.org.SetHostTunnel(ctx, secondHost, second.ID, "", ""); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	unattached, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "nat-c",
		model.TunnelCredentialConfig{PrivateKey: fakeTunnelPrivateKey},
		"ssh-ed25519 AAAAC nat-c", relayID)
	if err != nil {
		t.Fatalf("AddTunnelCredential(unattached): %v", err)
	}

	cloudflare, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-with-relay-id",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "not-actually-an-ssh-key", relayID)
	if err != nil {
		t.Fatalf("AddTunnelCredential(cloudflare): %v", err)
	}
	cloudflareHost := addHost(t, f.org, "cloudflare-host")
	if err := f.org.SetHostTunnel(ctx, cloudflareHost, cloudflare.ID, "", ""); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	keys, err := f.org.RelayKeys(ctx, relayID)
	if err != nil {
		t.Fatalf("RelayKeys: %v", err)
	}
	if len(keys) != 2 || keys[0] != second.PublicKey || keys[1] != attached.PublicKey {
		t.Fatalf("RelayKeys = %+v, want [%q, %q] (sorted, and neither %q nor %q)",
			keys, second.PublicKey, attached.PublicKey, unattached.PublicKey, cloudflare.PublicKey)
	}
}

// TestRelayedRoutes checks the whole of what a relay's own proxy is sent:
// one route per domain of every host that actually relays through it,
// pointed at that host's own forwarding socket, sorted by domain and
// carrying each domain's own tls setting -- and nothing for a domain with
// neither a service nor a redirect, nor for a host that is not relayed
// through this relay at all.
func TestRelayedRoutes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	project, err := f.org.AddProject(ctx, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.org.EnvironmentByName(ctx, project.ID, "production")
	if err != nil {
		t.Fatalf("EnvironmentByName: %v", err)
	}
	app, err := f.org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	relayID := addHost(t, f.org, "relay-1")
	cred, err := f.org.AddTunnelCredential(ctx, model.RelayTunnel, "to-relay",
		model.TunnelCredentialConfig{PrivateKey: fakeTunnelPrivateKey}, "ssh-ed25519 AAAA relayed", relayID)
	if err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	relayedHostID := addHost(t, f.org, "web-behind-nat")
	if err := f.org.SetHostTunnel(ctx, relayedHostID, cred.ID, "web.example.com", ""); err != nil {
		t.Fatalf("SetHostTunnel: %v", err)
	}

	proxied, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: app.ID, HostID: relayedHostID, Domain: "zebra.example.com",
		Service: "web", Port: 8080, TLS: true,
	})
	if err != nil {
		t.Fatalf("SetDomain(proxied): %v", err)
	}
	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: app.ID, HostID: relayedHostID, Domain: "alpha-redirect.example.com",
		RedirectTo: proxied.ID, TLS: false,
	}); err != nil {
		t.Fatalf("SetDomain(redirect): %v", err)
	}
	// Neither a service nor a redirect: SetDomain never produces this on its
	// own, but the row shape is otherwise ordinary, and RelayedRoutes must
	// leave it out exactly as HostRoutes leaves a dangling redirect out.
	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: app.ID, HostID: relayedHostID, Domain: "bare.example.com",
	}); err != nil {
		t.Fatalf("SetDomain(bare): %v", err)
	}

	// A second host with a domain of its own, never attached to any tunnel:
	// its domain must not appear just because a relay host exists.
	notRelayedHostID := addHost(t, f.org, "not-relayed")
	if _, err := f.org.SetDomain(ctx, model.Domain{
		ApplicationID: app.ID, HostID: notRelayedHostID, Domain: "elsewhere.example.com",
		Service: "web", Port: 80,
	}); err != nil {
		t.Fatalf("SetDomain(not relayed): %v", err)
	}

	routes, err := f.org.RelayedRoutes(ctx, relayID)
	if err != nil {
		t.Fatalf("RelayedRoutes: %v", err)
	}
	if len(routes) != 2 {
		t.Fatalf("routes = %+v, want 2 (the bare domain and the other host's domain left out)", routes)
	}
	redirect, service := routes[0], routes[1]
	if redirect.Domain != "alpha-redirect.example.com" || service.Domain != "zebra.example.com" {
		t.Fatalf("routes = %+v, want alpha-redirect.example.com before zebra.example.com", routes)
	}

	wantUpstream := model.RelayUpstream(relayedHostID)
	if redirect.Upstream != wantUpstream || service.Upstream != wantUpstream {
		t.Errorf("upstream = %q and %q, want both %q", redirect.Upstream, service.Upstream, wantUpstream)
	}
	if redirect.TLS {
		t.Error("redirect.TLS = true, want false: that is the row's own tls column")
	}
	if !service.TLS {
		t.Error("service.TLS = false, want true: that is the row's own tls column")
	}

	t.Run("nothing for a host that is not relayed", func(t *testing.T) {
		for _, r := range routes {
			if r.Domain == "elsewhere.example.com" {
				t.Errorf("routes carry %q, which belongs to a host not relayed through %q", r.Domain, relayID)
			}
		}
	})
}

// TestCountTunnelCredentialsAcrossOrganizations checks that the count is of
// every tunnel credential on the hub, not just one organization's.
func TestCountTunnelCredentialsAcrossOrganizations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newTunnelFixture(t)
	if _, err := f.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "cf-prod",
		model.TunnelCredentialConfig{APIToken: cloudflareAPIToken}, "", ""); err != nil {
		t.Fatalf("AddTunnelCredential: %v", err)
	}
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	// The other organization seals under the same store's key -- one store,
	// one key, every organization's ciphertext derived from it.
	relayHostID := addHost(t, f.st.Org(other.ID), "relay-1")
	if _, err := f.st.Org(other.ID).AddTunnelCredential(ctx, model.RelayTunnel, "to-relay",
		model.TunnelCredentialConfig{PrivateKey: fakeTunnelPrivateKey}, "ssh-ed25519 AAAA other", relayHostID); err != nil {
		t.Fatalf("AddTunnelCredential (other org): %v", err)
	}

	n, err := f.st.Across().CountTunnelCredentialsAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("CountTunnelCredentialsAcrossOrganizations: %v", err)
	}
	if n != 2 {
		t.Errorf("count = %d, want 2", n)
	}
}
