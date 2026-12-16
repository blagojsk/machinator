package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/internal/model"
)

// The relay tunnel: this host has no public address, so it opens one SSH
// connection outwards to a host that has one and asks it to listen on a
// socket of its own. Every request the relay's proxy sends to that socket
// comes back down this connection and is handed to this host's own proxy.
//
// The connection is held by the agent process rather than by a container
// running an ssh client: a reverse forward is a connection and not a
// configuration, so the thing that owns it is the thing that can tell it has
// dropped and open it again. What that costs is a process restart -- nothing
// on the host holds the tunnel while the agent is down -- which is why the
// spec is written to disk and [Configurer.Restore] opens it again at startup.

// Dialer opens an SSH connection to a relay. It is the one seam this package
// reaches the network through, so a test serves a relay of its own and
// nothing leaves the machine.
type Dialer func(ctx context.Context, address string, cfg *ssh.ClientConfig) (*ssh.Client, error)

// How a dropped relay connection is reopened. The first wait is short because
// the ordinary reason a connection drops is a relay that restarted and is
// already back; the cap is what keeps a relay that is gone for a day from
// being dialled a million times.
//
// Package variables rather than constants for the reason internal/agent's own
// tunables are: a test lowers them to watch a reconnection happen, and nothing
// else writes them.
var (
	relayBackoff    = 2 * time.Second
	relayBackoffMax = 1 * time.Minute
)

const (
	// relayDialTimeout bounds one attempt, so a relay that accepts a TCP
	// connection and then says nothing does not hold the attempt open.
	relayDialTimeout = 20 * time.Second
	// relayUpstreamTimeout bounds the dial to this host's own proxy. It is
	// short: the proxy is a container on this machine or it is not there.
	relayUpstreamTimeout = 5 * time.Second
)

// StateName is the file [Configurer.Configure] writes a relay tunnel's spec
// to, under [Dir] in the Configurer's root, so the agent can open the tunnel
// again after a restart without waiting for the hub to send the command
// twice. It holds the private key and is written at 0600.
const StateName = "relay.json"

// relayState is that file: the spec as it arrived, and the relay's host key as
// this host first saw it.
type relayState struct {
	Spec model.TunnelSpec `json:"spec"`
	// HostKey is the relay's own key, one authorized_keys line, pinned the
	// first time it was offered. A relay whose key the hub already knows
	// sends it in the spec instead and this is never consulted.
	HostKey string `json:"host_key"`
}

// relayTunnel is one running reverse tunnel: what it was asked to be, the
// relay key it is pinned to, and the two channels that end it.
type relayTunnel struct {
	spec    model.TunnelSpec
	hostKey string
	cancel  context.CancelFunc
	done    chan struct{}
}

// configureRelayTunnel holds a reverse tunnel to the relay open. It returns
// once the relay has accepted the key and agreed to listen on the socket --
// whether that happened is the whole of what a configure_tunnel's result says
// -- and the connection is then kept up by a goroutine that outlives the
// command.
func (c *Configurer) configureRelayTunnel(ctx context.Context, log *buildLog, spec model.TunnelSpec) (Result, error) {
	if err := checkRelay(spec); err != nil {
		return Result{Log: log.String()}, err
	}
	// A host that was reached through Cloudflare and is now relayed has a
	// connector container to take down; one that was already relayed has
	// none, and remove says so and succeeds.
	if err := c.remove(ctx, log); err != nil {
		return Result{Log: log.String()}, err
	}
	if running := c.runningRelay(); running != nil && sameRelay(running.spec, spec) {
		log.note(fmt.Sprintf("already forwarding %s to %s", spec.RelaySocket, relayDestination(spec)))
		return Result{Log: log.String()}, nil
	}
	if err := c.startRelay(ctx, spec); err != nil {
		return Result{Log: log.String()}, err
	}
	log.note(fmt.Sprintf("forwarding %s on %s to %s", spec.RelaySocket, relayDestination(spec), c.localProxy))
	log.note(fmt.Sprintf("serving %s", hostnameList(spec.Hostnames)))
	return Result{Log: log.String()}, nil
}

// Restore opens the relay tunnel this host was last told to hold, if there is
// one, and keeps it open for as long as ctx lives. It is what the agent calls
// at startup: the hub sends a configure_tunnel when something changes, not
// every time an agent comes back, so a tunnel that only ever lived in a
// process would be gone after an update.
//
// Unlike a command, this does not wait for the first connection: an agent
// starts whether its relay is reachable or not, and the same loop that
// reopens a dropped tunnel is what opens this one.
func (c *Configurer) Restore(ctx context.Context) error {
	state, err := c.loadRelay()
	if err != nil {
		return err
	}
	if state == nil {
		return nil
	}
	if err := checkRelay(state.Spec); err != nil {
		return fmt.Errorf("%s: %w", c.statePath(), err)
	}
	c.log.Info("tunnel: reopening the relay tunnel", "relay", relayDestination(state.Spec),
		"socket", state.Spec.RelaySocket)
	c.superviseRelay(ctx, state.Spec, state.HostKey, nil, nil)
	return nil
}

// startRelay connects, asks the relay to listen, and leaves a goroutine
// holding both. The old tunnel is stopped only once the new connection is up,
// and before the new forward is requested: two connections asking one relay
// for the same socket is the one ordering that fails.
func (c *Configurer) startRelay(ctx context.Context, spec model.TunnelSpec) error {
	pinned := ""
	if state, err := c.loadRelay(); err == nil && state != nil && state.Spec.RelayAddress == spec.RelayAddress {
		pinned = state.HostKey
	}
	client, hostKey, err := c.connect(ctx, spec, pinned)
	if err != nil {
		return err
	}
	c.stopRelay()
	listener, err := client.ListenUnix(spec.RelaySocket)
	if err != nil {
		client.Close()
		return fmt.Errorf("the relay refused to listen on %s: %w", spec.RelaySocket, err)
	}
	if err := c.saveRelay(relayState{Spec: spec, HostKey: hostKey}); err != nil {
		listener.Close()
		client.Close()
		return err
	}
	c.superviseRelay(ctx, spec, hostKey, client, listener)
	return nil
}

// superviseRelay records the tunnel as this Configurer's own and starts the
// goroutine that keeps it up. The goroutine's context is detached from the
// command's: a command is answered in seconds and the connection it asked for
// has to outlive it.
func (c *Configurer) superviseRelay(ctx context.Context, spec model.TunnelSpec, hostKey string,
	client *ssh.Client, listener net.Listener) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	t := &relayTunnel{spec: spec, hostKey: hostKey, cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	c.relay = t
	c.mu.Unlock()
	go c.supervise(runCtx, t, client, listener)
}

// supervise holds one relay tunnel open for as long as ctx lives, reopening
// it whenever it drops. client and listener are the ones startRelay already
// established, and nil when Restore is what started this.
func (c *Configurer) supervise(ctx context.Context, t *relayTunnel, client *ssh.Client, listener net.Listener) {
	defer close(t.done)
	wait := relayBackoff
	for {
		if client == nil {
			var err error
			client, listener, err = c.open(ctx, t)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				c.log.Warn("tunnel: relay connection failed", "relay", relayDestination(t.spec), "error", err)
				if !sleep(ctx, wait) {
					return
				}
				wait = min(wait*2, relayBackoffMax)
				continue
			}
			c.log.Info("tunnel: relay tunnel open", "relay", relayDestination(t.spec), "socket", t.spec.RelaySocket)
			wait = relayBackoff
		}
		started := time.Now()
		err := c.serve(ctx, client, listener)
		client.Close()
		client, listener = nil, nil
		if ctx.Err() != nil {
			return
		}
		held := time.Since(started)
		c.log.Warn("tunnel: relay tunnel ended", "relay", relayDestination(t.spec), "held", held, "error", err)
		// A tunnel that stood for a while and then dropped is a relay that
		// restarted, and is dialled again at once; one that ends immediately
		// is something that will not work yet, and is backed off.
		if held >= relayBackoffMax {
			wait = relayBackoff
			continue
		}
		if !sleep(ctx, wait) {
			return
		}
		wait = min(wait*2, relayBackoffMax)
	}
}

// open reconnects one tunnel: the same connection and forward startRelay made,
// pinned to the key that tunnel already accepted.
func (c *Configurer) open(ctx context.Context, t *relayTunnel) (*ssh.Client, net.Listener, error) {
	client, hostKey, err := c.connect(ctx, t.spec, t.hostKey)
	if err != nil {
		return nil, nil, err
	}
	listener, err := client.ListenUnix(t.spec.RelaySocket)
	if err != nil {
		client.Close()
		return nil, nil, fmt.Errorf("the relay refused to listen on %s: %w", t.spec.RelaySocket, err)
	}
	if hostKey != t.hostKey {
		t.hostKey = hostKey
		if err := c.saveRelay(relayState{Spec: t.spec, HostKey: hostKey}); err != nil {
			c.log.Warn("tunnel: pin the relay host key", "error", err)
		}
	}
	return client, listener, nil
}

// serve hands every connection the relay sends down this tunnel to the host's
// own proxy, and returns when the tunnel ends -- because the relay went away,
// or because ctx did.
func (c *Configurer) serve(ctx context.Context, client *ssh.Client, listener net.Listener) error {
	// Closing the client is what unblocks Accept; the stop channel is what
	// keeps this goroutine from outliving the call.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			client.Close()
		case <-stop:
		}
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go c.forward(ctx, conn)
	}
}

// forward joins one relayed connection to this host's own proxy. A proxy that
// is not up is a line in the log and a connection closed, which the relay's
// own Caddy reports as a 502 -- the truth about that host.
func (c *Configurer) forward(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	dialer := net.Dialer{Timeout: relayUpstreamTimeout}
	up, err := dialer.DialContext(ctx, "tcp", c.localProxy)
	if err != nil {
		c.log.Warn("tunnel: relayed request has nowhere to go", "upstream", c.localProxy, "error", err)
		return
	}
	defer up.Close()
	go func() {
		io.Copy(up, conn)
		// Half-close rather than close: the proxy has the whole request and
		// the response is still coming back the other way.
		if tcp, ok := up.(*net.TCPConn); ok {
			tcp.CloseWrite()
		}
	}()
	io.Copy(conn, up)
}

// connect opens one SSH connection to the relay and reports the host key it
// offered, whether that key was already known or is being seen for the first
// time.
func (c *Configurer) connect(ctx context.Context, spec model.TunnelSpec, pinned string) (*ssh.Client, string, error) {
	signer, err := ssh.ParsePrivateKey([]byte(spec.PrivateKey))
	if err != nil {
		return nil, "", fmt.Errorf("the relay key is not a private key: %w", err)
	}
	expected := spec.RelayHostKey
	if expected == "" {
		expected = pinned
	}
	var offered string
	callback := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		offered = keyLine(key)
		if expected == "" {
			// First contact with a relay whose key the hub does not know
			// either. The key is pinned from here on, so a relay that is
			// replaced is refused rather than trusted a second time.
			return nil
		}
		if offered != expected {
			return fmt.Errorf("the relay's host key is not the pinned one")
		}
		return nil
	}
	cfg := &ssh.ClientConfig{
		User:            spec.RelayUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: callback,
		Timeout:         relayDialTimeout,
	}
	address := net.JoinHostPort(spec.RelayAddress, fmt.Sprint(spec.RelaySSHPort))
	client, err := c.dial(ctx, address, cfg)
	if err != nil {
		return nil, "", fmt.Errorf("connect to the relay at %s: %w", address, err)
	}
	return client, offered, nil
}

// dialSSH is [Dialer] over the network, and the only place this package
// dials anything. net.Dialer and not ssh.Dial: a command's context is what
// bounds the attempt, and ssh.Dial takes none.
func dialSSH(ctx context.Context, address string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	dialer := net.Dialer{Timeout: cfg.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	negotiated, chans, reqs, err := ssh.NewClientConn(conn, address, cfg)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return ssh.NewClient(negotiated, chans, reqs), nil
}

// keyLine is a host key as an authorized_keys or known_hosts line carries it:
// the key type, a space, and the key in base64. It is how the hub pins an SSH
// host's key (internal/hub/sshmode's AuthorizedKey renders the same line), so
// a key the hub sent in the spec and a key this host was offered compare
// directly.
func keyLine(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// runningRelay is the tunnel this Configurer is holding open, or nil.
func (c *Configurer) runningRelay() *relayTunnel {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relay
}

// stopRelay ends the tunnel this Configurer is holding open and waits for the
// goroutine to be gone, so the relay's socket is released before anything
// asks for it again.
func (c *Configurer) stopRelay() {
	c.mu.Lock()
	t := c.relay
	c.relay = nil
	c.mu.Unlock()
	if t == nil {
		return
	}
	t.cancel()
	<-t.done
}

// sameRelay reports whether two specs describe the same tunnel. The hostnames
// are not part of it: they are in the spec for the log a result carries, and a
// domain added to a relayed host changes the relay's route set rather than
// this connection.
func sameRelay(a, b model.TunnelSpec) bool {
	return a.RelayAddress == b.RelayAddress && a.RelayUser == b.RelayUser &&
		a.RelaySSHPort == b.RelaySSHPort && a.RelaySocket == b.RelaySocket &&
		a.PrivateKey == b.PrivateKey && a.RelayHostKey == b.RelayHostKey
}

// relayDestination is the relay as a person reads it, for a log line.
func relayDestination(spec model.TunnelSpec) string {
	return spec.RelayUser + "@" + net.JoinHostPort(spec.RelayAddress, fmt.Sprint(spec.RelaySSHPort))
}

// statePath is where this Configurer keeps the relay tunnel it was last told
// to hold.
func (c *Configurer) statePath() string {
	return filepath.Join(c.root, Dir, StateName)
}

// saveRelay writes that file at 0600: it carries the private half of the
// keypair the hub generated for this pair of hosts, exactly as a deploy's own
// key file does.
func (c *Configurer) saveRelay(state relayState) error {
	dir := filepath.Join(c.root, Dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	body, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode %s: %w", c.statePath(), err)
	}
	if err := os.WriteFile(c.statePath(), body, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", c.statePath(), err)
	}
	// WriteFile leaves an existing file's mode alone, and an earlier run
	// could have left one wider than a private key may be.
	if err := os.Chmod(c.statePath(), 0o600); err != nil {
		return fmt.Errorf("chmod %s: %w", c.statePath(), err)
	}
	return nil
}

// loadRelay reads that file. A host that has never been relayed has none,
// which is a nil state and no error.
func (c *Configurer) loadRelay() (*relayState, error) {
	body, err := os.ReadFile(c.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", c.statePath(), err)
	}
	var state relayState
	if err := json.Unmarshal(body, &state); err != nil {
		return nil, fmt.Errorf("read %s: %w", c.statePath(), err)
	}
	return &state, nil
}

// forgetRelay removes that file, so a host whose tunnel was taken down does
// not open it again the next time the agent starts.
func (c *Configurer) forgetRelay() error {
	if err := os.Remove(c.statePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", c.statePath(), err)
	}
	return nil
}

// sleep waits for d and reports whether it got there: false is ctx ending,
// which is the tunnel being taken down.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
