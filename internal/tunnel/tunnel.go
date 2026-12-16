// Package tunnel is the agent's side of a host without a public address: it
// turns a [model.TunnelSpec] into one connection held open outwards --
// cloudflared in a container against a Cloudflare Tunnel, or an SSH reverse
// tunnel this process holds to a relay host -- and a [model.RelaySpec] into
// the authorized_keys a relay accepts those tunnels with.
//
// It is not a collector. internal/collect reads what a host already is; this
// changes it, which is why it lives beside internal/deploy and internal/proxy
// and reaches the outside world through seams the way both of them do: one
// [Runner] for Docker, one [Dialer] for the relay and one working-directory
// root, so a test drives the whole thing with a fake, no Docker and no
// network.
//
// Both specs are snapshots, never changes. Enabled false is the tunnel taken
// down, and a relay's key set is the whole file rather than a line to append,
// so a key the hub no longer knows about is gone after the next command
// rather than left behind in a file nobody is diffing.
//
// The connection is always outbound. Nothing here opens a port on a host:
// cloudflared dials Cloudflare's edge, and the relay tunnel dials the relay,
// which is what lets a host behind NAT serve at all. What the relay listens
// on for the traffic coming back is a Unix socket in [model.RelaySocketDir],
// not a port -- see relay.go.
package tunnel

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/blagojsk/machinator/internal/deploy"
	"github.com/blagojsk/machinator/internal/model"
)

// Runner runs a program and returns its combined stdout and stderr. It is the
// same shape collect.Runner, deploy.Runner and proxy.Runner have,
// deliberately: collect.ExecRunner satisfies all four, so there is still
// exactly one place in the binary that calls os/exec.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// What a tunnel is made of on a host.
const (
	// ContainerName is the one container this package drives, whichever
	// provider it is for: a host is reached one way at a time, and a name an
	// operator can type is what makes `docker logs` useful when it is not.
	ContainerName = "machinator-tunnel"
	// CloudflaredImage is pinned to latest rather than a digest, and for the
	// reason internal/proxy pins Caddy to a major version: a connector that
	// never picked up a patch release would keep talking a protocol
	// Cloudflare had moved on from, which is the failure this exists to
	// avoid.
	CloudflaredImage = "cloudflare/cloudflared:latest"
	// Network is the user-defined bridge the tunnel container and the proxy
	// container share. The default bridge resolves no container names, so
	// forwarding to "machinator-proxy:80" needs a network of its own; the
	// proxy is joined to it here rather than in internal/proxy, because a
	// host with no tunnel needs none.
	Network = "machinator-proxy-net"
	// ProxyContainer is what a tunnel forwards to, by the name internal/proxy
	// gives the host's Caddy.
	ProxyContainer = "machinator-proxy"
	// ProxyPort is the port that container answers plain HTTP on. TLS is the
	// tunnel's own, terminated at Cloudflare's edge or at the relay's Caddy,
	// so a tunnelled host never asks a certificate authority for anything.
	ProxyPort = 80

	// Dir is the directory under the deploy root a relay tunnel's state file
	// lives in. See [StateName].
	Dir = "tunnel"

	// RelayHome is the home directory the installer's --relay gives the
	// machinator-relay user, and therefore where its authorized_keys is
	// written.
	RelayHome = "/home/" + model.RelayUser

	// LocalProxy is where a relayed connection is handed to this host's own
	// proxy: the port internal/proxy publishes the Caddy container on. The
	// loopback address and not the container's name -- this runs on the host,
	// not on Docker's network.
	LocalProxy = "127.0.0.1:80"
)

// redacted is what a secret is written as in the log a result carries. The
// value itself travels in an env-file, never in an argument, so it is on no
// command line and in no log line but a tool's echo of it.
const redacted = "<redacted>"

// Configurer configures a host's tunnel, or its relay. One Configurer per
// agent: it holds the relay tunnel this host is keeping open, so the commands
// that replace or end that tunnel go through the same object.
type Configurer struct {
	run  Runner
	root string
	log  *slog.Logger
	// dial is how a relay is reached, and localProxy where a relayed request
	// is sent on this host. Both are seams a test replaces, so its relay is a
	// server in the same process and its upstream an httptest one.
	dial       Dialer
	localProxy string
	// relayHome and relaySocketDir are the machinator-relay user's home
	// directory and the directory its forwarded sockets live in -- seams of
	// the same kind the collectors keep: the real paths are fixed by the
	// installer, and a test points them at a temporary directory instead of
	// writing under /home and /var/lib.
	relayHome      string
	relaySocketDir string

	// mu guards relay, which the command that configures a tunnel writes and
	// the goroutine holding one reads.
	mu    sync.Mutex
	relay *relayTunnel
}

// New returns a Configurer that runs docker through r, dials a relay over the
// network, and keeps the relay tunnel's state file under root -- the same
// root a deploy keeps its checkouts in. An empty root means
// [deploy.DefaultRoot]; a nil log means nothing is logged, which is not what
// an agent wants and is convenient in a test.
func New(r Runner, root string, log *slog.Logger) *Configurer {
	if root == "" {
		root = deploy.DefaultRoot
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Configurer{
		run:            r,
		root:           root,
		log:            log,
		dial:           dialSSH,
		localProxy:     LocalProxy,
		relayHome:      RelayHome,
		relaySocketDir: model.RelaySocketDir,
	}
}

// Result is what configuring a tunnel leaves behind: every step's output in
// the order it ran, with any secret in a command line replaced by
// [redacted]. There is no hash here as there is for a proxy -- a tunnel
// renders no file whose sameness across hosts means anything.
type Result struct {
	Log string
	// StackRevision is model.StackRevisionEnvFile when a Cloudflare connector was run by this agent, which reads
	// its token from an env-file, and 0 for every other outcome.
	StackRevision int
}

// Configure brings the host's tunnel in line with spec. The error names the
// step that failed; Result.Log carries every step's output either way, so a
// failure is as readable as a success.
func (c *Configurer) Configure(ctx context.Context, spec model.TunnelSpec) (Result, error) {
	log := &buildLog{}
	if !spec.Enabled {
		c.takeRelayDown(log)
		// The error first and the log second: a return's operands are
		// evaluated left to right, so reading the log in the same statement
		// that removes the container would read it before the removal wrote
		// anything to it.
		err := c.remove(ctx, log)
		return Result{Log: log.String()}, err
	}
	switch spec.Provider {
	case model.CloudflareTunnel:
		// A host that was relayed and is now reached through Cloudflare holds
		// a connection this process should stop holding.
		c.takeRelayDown(log)
		return c.configureCloudflare(ctx, log, spec)
	case model.RelayTunnel:
		return c.configureRelayTunnel(ctx, log, spec)
	}
	return Result{Log: log.String()}, fmt.Errorf("%q is not a tunnel provider", spec.Provider)
}

// takeRelayDown ends the relay tunnel this host is holding, if it is holding
// one, and forgets the spec so a restart does not open it again. A file that
// could not be removed is a note and not a failure: the connection is down,
// which is what was asked for, and the next command writes the file anyway.
func (c *Configurer) takeRelayDown(log *buildLog) {
	if c.runningRelay() == nil {
		if err := c.forgetRelay(); err != nil {
			log.note(err.Error())
		}
		return
	}
	c.stopRelay()
	log.note("the relay tunnel is closed")
	if err := c.forgetRelay(); err != nil {
		log.note(err.Error())
	}
}

// configureCloudflare runs one cloudflared container against the connector
// token the hub sent. The ingress is Cloudflare's own -- the tunnel is
// created with config_src "cloudflare" -- so the container needs nothing but
// the token, and a hostname added or removed at the hub changes what is
// served without this ever running again.
func (c *Configurer) configureCloudflare(ctx context.Context, log *buildLog, spec model.TunnelSpec) (Result, error) {
	if spec.Token == "" {
		return Result{Log: log.String()}, fmt.Errorf("no connector token in the command")
	}
	if err := c.ensureNetwork(ctx, log); err != nil {
		return Result{Log: log.String()}, err
	}
	if err := c.remove(ctx, log); err != nil {
		return Result{Log: log.String()}, err
	}
	log.note(fmt.Sprintf("serving %s through cloudflare", hostnameList(spec.Hostnames)))
	envFile, removeEnv, err := c.writeEnvFile("TUNNEL_TOKEN=" + spec.Token)
	if err != nil {
		return Result{Log: log.String()}, err
	}
	defer removeEnv()
	_, err = c.docker(ctx, log, spec.Token,
		"run", "-d",
		"--name", ContainerName,
		"--restart", "unless-stopped",
		"--network", Network,
		"--env-file", envFile,
		CloudflaredImage,
		"tunnel", "run")
	if err != nil {
		return Result{Log: log.String()}, err
	}
	return Result{Log: log.String(), StackRevision: model.StackRevisionEnvFile}, nil
}

// writeEnvFile writes one NAME=value line to a 0600 file in a directory of its own under the tunnel's state
// directory and returns the file's path and the function that removes the directory. Docker reads the file
// literally, so a value holding a line break is refused.
func (c *Configurer) writeEnvFile(line string) (string, func(), error) {
	if strings.ContainsAny(line, "\n\r") {
		return "", nil, fmt.Errorf("the connector token holds a line break")
	}
	parent := filepath.Join(c.root, Dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", nil, fmt.Errorf("create %s: %w", parent, err)
	}
	dir, err := os.MkdirTemp(parent, "env-")
	if err != nil {
		return "", nil, fmt.Errorf("create an environment directory under %s: %w", parent, err)
	}
	remove := func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, "env")
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		remove()
		return "", nil, fmt.Errorf("write the environment file: %w", err)
	}
	return path, remove, nil
}

// checkRelay refuses a spec that could not have been written by this hub,
// before an argv is built from it. A name or an address is checked rather
// than sanitised, exactly as a unit or a container name is.
func checkRelay(spec model.TunnelSpec) error {
	if spec.PrivateKey == "" {
		return fmt.Errorf("no relay key in the command")
	}
	if spec.RelayUser != model.RelayUser {
		return fmt.Errorf("relay user %q is not %s", spec.RelayUser, model.RelayUser)
	}
	if !model.ValidDomain(spec.RelayAddress) && !isIPv4(spec.RelayAddress) {
		return fmt.Errorf("relay address %q is neither a hostname nor an address", spec.RelayAddress)
	}
	if !model.ValidPort(spec.RelaySSHPort) {
		return fmt.Errorf("relay ssh port %d is not a port", spec.RelaySSHPort)
	}
	if !model.ValidRelaySocket(spec.RelaySocket) {
		return fmt.Errorf("relay socket %q is not one this hub names", spec.RelaySocket)
	}
	return nil
}

// isIPv4 reports whether s is a dotted-quad address. A relay is often reached
// by address rather than name, and ValidDomain refuses one for the digits in
// its last label.
func isIPv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

// ConfigureRelay writes the machinator-relay user's whole authorized_keys
// from spec. It is the other end of a relay tunnel: this host has an address
// and accepts the connections the hosts behind NAT open to it.
//
// The file is written whole and never appended to, so a host detached from
// this relay stops being able to reach it after the next command. Every line
// carries model.RelayKeyOptions, which turns everything off and port
// forwarding back on: an account that can do nothing else is what makes
// handing out a key to a fleet reasonable.
func (c *Configurer) ConfigureRelay(ctx context.Context, spec model.RelaySpec) (Result, error) {
	log := &buildLog{}
	keys, err := checkedKeys(spec.PublicKeys)
	if err != nil {
		return Result{Log: log.String()}, err
	}
	dir := filepath.Join(c.relayHome, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("create %s: %w", dir, err)
	}
	if err := c.ensureSocketDir(ctx, log); err != nil {
		return Result{Log: log.String()}, err
	}
	path := filepath.Join(dir, "authorized_keys")
	var body strings.Builder
	body.WriteString("# Written by machinator. Every change is a whole file: attach and detach hosts, not this.\n")
	for _, key := range keys {
		body.WriteString(model.RelayKeyOptions + " " + key + "\n")
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o600); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("write %s: %w", path, err)
	}
	// WriteFile leaves an existing file's mode alone, and sshd refuses an
	// authorized_keys file anyone but its owner can write -- which is a key
	// silently not accepted rather than an error anybody sees.
	if err := os.Chmod(path, 0o600); err != nil {
		return Result{Log: log.String()}, fmt.Errorf("chmod %s: %w", path, err)
	}
	log.note(fmt.Sprintf("wrote %s with %d key(s)", path, len(keys)))
	// The agent runs as root and the file has to be readable by sshd as the
	// relay user, which owns neither the directory nor the file this created.
	if _, err := c.run.Run(ctx, "chown", "-R", model.RelayUser+":"+model.RelayUser, dir); err != nil {
		log.command("chown", []string{"-R", model.RelayUser + ":" + model.RelayUser, dir})
		return Result{Log: log.String()}, fmt.Errorf("chown %s: %w", dir, err)
	}
	log.command("chown", []string{"-R", model.RelayUser + ":" + model.RelayUser, dir})
	return Result{Log: log.String()}, nil
}

// ensureSocketDir leaves the directory a relay's forwarded sockets are bound
// in place, owned by the user that binds them. The installer's --relay creates
// it; this is what makes a relay that lost the directory work again after one
// command rather than after a second install.
func (c *Configurer) ensureSocketDir(ctx context.Context, log *buildLog) error {
	if err := os.MkdirAll(c.relaySocketDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", c.relaySocketDir, err)
	}
	owner := model.RelayUser + ":" + model.RelayUser
	if _, err := c.run.Run(ctx, "chown", owner, c.relaySocketDir); err != nil {
		log.command("chown", []string{owner, c.relaySocketDir})
		return fmt.Errorf("chown %s: %w", c.relaySocketDir, err)
	}
	log.command("chown", []string{owner, c.relaySocketDir})
	log.note(fmt.Sprintf("%s is where a forwarded socket is bound", c.relaySocketDir))
	return nil
}

// checkedKeys refuses anything that is not one OpenSSH public key line, and
// returns them sorted and deduplicated so the same key set is always the same
// file. A newline in a key would be a second authorized_keys line with
// options this hub never wrote, which is the whole reason this checks at all.
func checkedKeys(keys []string) ([]string, error) {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if strings.ContainsAny(key, "\n\r") {
			return nil, fmt.Errorf("a public key spans more than one line")
		}
		if !strings.HasPrefix(key, "ssh-") {
			return nil, fmt.Errorf("%q is not an OpenSSH public key line", key)
		}
		out = append(out, key)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ensureNetwork leaves the tunnel's own network in place with the proxy on
// it. Both steps are idempotent and neither is inferred from the text of a
// Docker error: the network is inspected first, and the proxy's membership is
// read out of that same inspection.
//
// A proxy that is not running yet is a note and not a failure. The tunnel is
// correctly configured either way -- it answers 502 until the proxy is up,
// which is the truth about that host.
func (c *Configurer) ensureNetwork(ctx context.Context, log *buildLog) error {
	out, err := c.docker(ctx, log, "", "network", "inspect", "--format",
		`{{range .Containers}}{{.Name}} {{end}}`, Network)
	if err != nil {
		if _, err := c.docker(ctx, log, "", "network", "create", Network); err != nil {
			return err
		}
		out = ""
	}
	// Whole names, never a prefix: "machinator-proxy-old" on the same network
	// is not the proxy this forwards to.
	if slices.Contains(strings.Fields(out), ProxyContainer) {
		return nil
	}
	if _, err := c.docker(ctx, log, "", "network", "connect", Network, ProxyContainer); err != nil {
		log.note(fmt.Sprintf("could not join %s to %s; the tunnel will answer 502 until it is up",
			ProxyContainer, Network))
	}
	return nil
}

// notFoundMarker is the text `docker container inspect` prints for a name
// nothing answers to. It is the one failure remove reads as absence; every
// other one -- the daemon unavailable, a permission error, a canceled
// context -- is returned rather than guessed at.
const notFoundMarker = "No such container"

// remove takes the tunnel container down. It is also how a tunnel is
// replaced: the token and the forward are fixed at creation and no signal
// changes either, so a container carrying the previous ones is never reused.
func (c *Configurer) remove(ctx context.Context, log *buildLog) error {
	out, err := c.docker(ctx, log, "", "container", "inspect", "--format", "{{.Name}}", ContainerName)
	if err != nil {
		if strings.Contains(out, notFoundMarker) {
			return nil
		}
		return fmt.Errorf("inspect %s: %w", ContainerName, err)
	}
	_, err = c.docker(ctx, log, "", "rm", "-f", ContainerName)
	return err
}

// docker runs one docker invocation, recording it and its output in the log.
// Nothing here is a shell string: the program and each argument travel to the
// Runner separately.
//
// secret, when it is not empty, is what the recorded line has replaced by
// [redacted] -- the connector token travels in an env-file, but a tool may
// echo it, and the log a result carries is read by anyone who can read an event.
func (c *Configurer) docker(ctx context.Context, log *buildLog, secret string, args ...string) (string, error) {
	log.command("docker", redact(args, secret))
	out, err := c.run.Run(ctx, "docker", args...)
	log.output(redactString(string(out), secret))
	if err != nil {
		return string(out), fmt.Errorf("docker %s: %w", strings.Join(redact(args, secret), " "), err)
	}
	return string(out), nil
}

// redact copies args with every occurrence of secret replaced. A copy and not
// the slice itself: the caller's own argv is what actually runs.
func redact(args []string, secret string) []string {
	if secret == "" {
		return args
	}
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = redactString(a, secret)
	}
	return out
}

// redactString is redact for one string, including output a tool printed:
// cloudflared echoes what it was given often enough that the log has to be
// swept as well as the command line.
func redactString(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, redacted)
}

// hostnameList is the hostnames a tunnel serves, for a log line a person
// reads. "no hostnames yet" rather than an empty string: a tunnel attached
// before any domain was set is a real and correct state.
func hostnameList(hostnames []string) string {
	if len(hostnames) == 0 {
		return "no hostnames yet"
	}
	return strings.Join(hostnames, ", ")
}

// buildLog is the command's output: every invocation in the order it ran,
// followed by what it printed. It is what the event and the result carry, so
// it is assembled for a person to read and parsed by nothing.
type buildLog struct {
	b strings.Builder
}

// command records an invocation as the line an operator would have typed.
func (l *buildLog) command(name string, args []string) {
	l.b.WriteString("$ " + name + " " + strings.Join(args, " ") + "\n")
}

// output records what a command printed, ending it with a newline if it did
// not.
func (l *buildLog) output(out string) {
	if out == "" {
		return
	}
	l.b.WriteString(out)
	if !strings.HasSuffix(out, "\n") {
		l.b.WriteByte('\n')
	}
}

// note records something the configurer did itself rather than something it
// ran.
func (l *buildLog) note(s string) {
	l.b.WriteString("# " + s + "\n")
}

func (l *buildLog) String() string { return l.b.String() }
