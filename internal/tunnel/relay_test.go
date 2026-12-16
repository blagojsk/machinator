package tunnel

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// relayFixture is one host behind NAT: a relay to forward to, a proxy of its
// own to hand relayed requests to, and the Configurer between them.
type relayFixture struct {
	*Configurer
	run     *fakeRunner
	relay   *relayServer
	private string
	public  string
}

// newRelayFixture starts the relay and the upstream and points the Configurer
// at both.
func newRelayFixture(t *testing.T) *relayFixture {
	t.Helper()
	run := newFakeRunner()
	c := newTestConfigurer(t, run)
	relay := startRelayServer(t)
	upstream := startUpstream(t, "served")
	c.localProxy = strings.TrimPrefix(upstream.URL, "http://")
	private, public := newClientKey(t)
	relay.authorized = public
	return &relayFixture{Configurer: c, run: run, relay: relay, private: private, public: public}
}

// spec is what the hub would send this host: the relay it dials, the socket it
// asks the relay to listen on, and the key it authenticates with. hostKey is
// what the hub knows of the relay's own key, which for an agent host is
// nothing.
func (f *relayFixture) spec(hostKey string) model.TunnelSpec {
	return model.TunnelSpec{
		Provider:     model.RelayTunnel,
		Enabled:      true,
		RelayAddress: f.relay.address,
		RelayUser:    model.RelayUser,
		RelaySSHPort: f.relay.port,
		RelaySocket:  model.RelaySocketPath("ab12cd34"),
		PrivateKey:   f.private,
		RelayHostKey: hostKey,
	}
}

func TestRelayTunnelForwardsToTheProxy(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)

	spec := f.spec(f.relay.hostKeyLine())
	res, err := f.Configure(ctx, spec)
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := f.relay.requested(); len(got) != 1 || got[0] != spec.RelaySocket {
		t.Fatalf("the relay was asked to listen on %v, want [%s]", got, spec.RelaySocket)
	}
	if !strings.Contains(res.Log, spec.RelaySocket) || !strings.Contains(res.Log, f.localProxy) {
		t.Errorf("the log does not say what is forwarded where:\n%s", res.Log)
	}
	// The private key never reaches the log a result carries.
	if strings.Contains(res.Log, "PRIVATE KEY") {
		t.Errorf("the log carries the relay key:\n%s", res.Log)
	}

	// One request down the tunnel, the way the relay's own proxy sends one.
	response := f.relay.get("/status")
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the body: %v", err)
	}
	if want := "served relayed.example.com/status"; string(body) != want {
		t.Errorf("body = %q, want %q", body, want)
	}

	// The spec is on disk so a restarted agent opens the tunnel again, and at
	// 0600 because it carries the key.
	info, err := os.Stat(f.statePath())
	if err != nil {
		t.Fatalf("stat %s: %v", f.statePath(), err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	var state relayState
	stored, err := os.ReadFile(f.statePath())
	if err != nil {
		t.Fatalf("read %s: %v", f.statePath(), err)
	}
	if err := json.Unmarshal(stored, &state); err != nil {
		t.Fatalf("decode %s: %v", f.statePath(), err)
	}
	if state.Spec.RelaySocket != spec.RelaySocket || state.Spec.PrivateKey != f.private {
		t.Errorf("the stored spec is %+v, want the one that was sent", state.Spec)
	}
	if state.HostKey != f.relay.hostKeyLine() {
		t.Errorf("host key = %q, want the relay's own", state.HostKey)
	}
}

func TestRelayTunnelNoProxyOnThisHost(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)
	// Nothing answers, which is a host whose proxy is not up. The tunnel is
	// still correctly configured: it is the relayed request that fails.
	f.localProxy = "127.0.0.1:1"

	if _, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine())); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	// The relay's own Caddy turns this into a 502; there is nothing here to
	// answer with.
	if response, err := f.relay.request("/"); err == nil {
		response.Body.Close()
		t.Fatalf("the relayed request was answered %s, want nothing at all", response.Status)
	}
}

func TestRelayTunnelRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("a relay that does not allow the forward", func(t *testing.T) {
		f := newRelayFixture(t)
		f.relay.deny = true
		_, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine()))
		if err == nil || !strings.Contains(err.Error(), "refused to listen") {
			t.Fatalf("err = %v, want it to say the relay refused to listen", err)
		}
		if f.runningRelay() != nil {
			t.Error("a refused forward left a tunnel running")
		}
		if _, err := os.Stat(f.statePath()); err == nil {
			t.Error("a refused forward was written to disk")
		}
	})

	t.Run("a key the relay does not accept", func(t *testing.T) {
		f := newRelayFixture(t)
		_, other := newClientKey(t)
		f.relay.authorized = other
		_, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine()))
		if err == nil || !strings.Contains(err.Error(), "connect to the relay") {
			t.Fatalf("err = %v, want it to say the connection failed", err)
		}
	})

	t.Run("a host key that is not the one the hub pinned", func(t *testing.T) {
		f := newRelayFixture(t)
		_, imposter := newClientKey(t)
		_, err := f.Configure(ctx, f.spec(imposter))
		if err == nil || !strings.Contains(err.Error(), "host key") {
			t.Fatalf("err = %v, want it to say the host key is wrong", err)
		}
	})
}

func TestRelayTunnelPinsAHostKeyItWasNotGiven(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)

	// No host key in the spec: the hub has never connected to this relay
	// itself, so the key is accepted once and pinned.
	if _, err := f.Configure(ctx, f.spec("")); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	state, err := f.loadRelay()
	if err != nil || state == nil {
		t.Fatalf("loadRelay() = %v, %v", state, err)
	}
	if state.HostKey != f.relay.hostKeyLine() {
		t.Fatalf("host key = %q, want the relay's own", state.HostKey)
	}

	// The same address answering with a different host key is a relay that was
	// replaced, and is refused rather than trusted a second time.
	replaced := startRelayServer(t)
	replaced.authorized = f.public
	spec := f.spec("")
	spec.RelaySSHPort = replaced.port
	if _, err := f.Configure(ctx, spec); err == nil || !strings.Contains(err.Error(), "host key") {
		t.Fatalf("err = %v, want the pinned key to be enforced", err)
	}
}

func TestRelayTunnelTheSameSpecTwiceIsOneTunnel(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)
	spec := f.spec(f.relay.hostKeyLine())

	if _, err := f.Configure(ctx, spec); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	res, err := f.Configure(ctx, spec)
	if err != nil {
		t.Fatalf("Configure again: %v", err)
	}
	if !strings.Contains(res.Log, "already forwarding") {
		t.Errorf("the log does not say the tunnel was already up:\n%s", res.Log)
	}
	if got := f.relay.requested(); len(got) != 1 {
		t.Errorf("the relay was asked to listen %d times, want once", len(got))
	}
}

func TestRelayTunnelReopensADroppedConnection(t *testing.T) {
	ctx := context.Background()
	lower(t)
	f := newRelayFixture(t)

	if _, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine())); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	f.relay.drop()
	f.relay.waitForForwards(2)

	// The reopened tunnel carries traffic exactly as the first one did.
	response := f.relay.get("/after")
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the body: %v", err)
	}
	if want := "served relayed.example.com/after"; string(body) != want {
		t.Errorf("body = %q, want %q", body, want)
	}
}

func TestRestoreReopensTheRelayTunnel(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)
	if _, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine())); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	// The agent stops: the connection it held is gone and the file it wrote is
	// not.
	f.stopRelay()

	restarted := New(f.run, f.root, nil)
	restarted.localProxy = f.localProxy
	t.Cleanup(restarted.stopRelay)
	if err := restarted.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	f.relay.waitForForwards(2)
	response := f.relay.get("/restored")
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read the body: %v", err)
	}
	if want := "served relayed.example.com/restored"; string(body) != want {
		t.Errorf("body = %q, want %q", body, want)
	}
}

func TestRestoreWithNothingToRestore(t *testing.T) {
	c := newTestConfigurer(t, newFakeRunner())
	if err := c.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if c.runningRelay() != nil {
		t.Error("a host that was never relayed is holding a tunnel")
	}
}

func TestDisabledClosesTheRelayAndForgetsIt(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)
	if _, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine())); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	res, err := f.Configure(ctx, model.TunnelSpec{Enabled: false})
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if !strings.Contains(res.Log, "relay tunnel is closed") {
		t.Errorf("the log does not say the tunnel was closed:\n%s", res.Log)
	}
	if f.runningRelay() != nil {
		t.Error("a tunnel that was taken down is still running")
	}
	if _, err := os.Stat(f.statePath()); err == nil {
		t.Error("the spec is still on disk; a restart would open the tunnel again")
	}
	// And a restarted agent opens nothing.
	restarted := New(f.run, f.root, nil)
	if err := restarted.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if restarted.runningRelay() != nil {
		t.Error("a restarted agent reopened a tunnel that was taken down")
	}
}

func TestCloudflareReplacesARelay(t *testing.T) {
	ctx := context.Background()
	f := newRelayFixture(t)
	if _, err := f.Configure(ctx, f.spec(f.relay.hostKeyLine())); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	if _, err := f.Configure(ctx, model.TunnelSpec{
		Provider: model.CloudflareTunnel, Enabled: true, Token: "t0ken",
	}); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if f.runningRelay() != nil {
		t.Error("the relay tunnel is still held after the host moved to cloudflare")
	}
	if _, err := os.Stat(f.statePath()); err == nil {
		t.Error("the relay spec is still on disk after the host moved to cloudflare")
	}
}

// lower shortens the reconnection wait for the one test that watches a
// reconnection happen, and puts it back afterwards.
func lower(t *testing.T) {
	t.Helper()
	backoff, max := relayBackoff, relayBackoffMax
	relayBackoff, relayBackoffMax = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { relayBackoff, relayBackoffMax = backoff, max })
}
