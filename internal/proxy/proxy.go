// Package proxy is the agent's side of the proxy: it turns a
// [model.ProxySpec] -- the host's complete route set -- into a Caddyfile and
// one Caddy container on the host, and reports back what every step printed
// and the hash of the file it wrote.
//
// It is not a collector. internal/collect reads what a host already is; this
// changes it, which is why it lives beside that package as internal/deploy
// does. Like both of them it reaches the outside world through one seam -- a
// [Runner] and a working-directory root -- so a test drives the whole thing
// with a fake and no Docker.
//
// The spec is a snapshot, never a change: everything the host should serve
// is in it, and the Caddyfile is rendered whole from it every time. A route
// the hub no longer knows about is therefore gone after the next command
// rather than left behind in a file nobody is diffing.
//
// Caddy owns the certificates. The hub asks for a domain and nothing more;
// issuing and renewing one is Caddy's, on a named volume that outlives the
// container, so turning the proxy off and on again does not ask a
// certificate authority for everything a second time.
package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/blagojsk/machinator/internal/deploy"
	"github.com/blagojsk/machinator/internal/model"
)

// Runner runs a program and returns its combined stdout and stderr. It is
// the same shape collect.Runner and deploy.Runner have, deliberately:
// collect.ExecRunner satisfies all three, so there is still exactly one
// place in the binary that calls os/exec.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// What the proxy is made of on a host.
const (
	// ContainerName is the one container the hub drives. It is fixed rather
	// than derived: there is one proxy per host, and a name an operator can
	// type is what makes `docker logs` useful when something is wrong.
	ContainerName = "machinator-proxy"
	// Image is pinned to a major version rather than a digest: Caddy's 2.x
	// line is the contract this renders a Caddyfile for, and an agent that
	// pulled a digest would never pick up a patch release for a certificate
	// bug it is the whole point of this to avoid.
	Image = "caddy:2-alpine"
	// DataVolume holds the certificates and the ACME account key. It is
	// named, so it survives the container being recreated and the proxy
	// being turned off -- which is what stops a restart from asking a
	// certificate authority for every certificate again.
	DataVolume = "machinator-proxy-data"
	// ConfigPath is where the Caddyfile is mounted inside the container.
	ConfigPath = "/etc/caddy/Caddyfile"
	// Dir is the directory under the deploy root the Caddyfile is written
	// in, and CaddyfileName is the file itself.
	Dir           = "proxy"
	CaddyfileName = "Caddyfile"
)

// Configurer configures the proxy on this host.
type Configurer struct {
	run  Runner
	root string
}

// New returns a Configurer that runs docker through r and keeps its
// Caddyfile under root, the same root a deploy keeps its checkouts in. An
// empty root means [deploy.DefaultRoot].
func New(r Runner, root string) *Configurer {
	if root == "" {
		root = deploy.DefaultRoot
	}
	return &Configurer{run: r, root: root}
}

// Result is what configuring the proxy leaves behind: every step's output in
// the order it ran, and the SHA-256 of the Caddyfile that was written --
// which is what says whether two hosts are serving the same route set
// without shipping the file itself back.
type Result struct {
	Log  string
	Hash string
}

// CaddyfilePath is where this Configurer writes the file the container
// mounts.
func (c *Configurer) CaddyfilePath() string {
	return filepath.Join(c.root, Dir, CaddyfileName)
}

// Configure brings the host's proxy in line with spec. The error names the
// step that failed; Result.Log carries every step's output either way, so a
// failure is as readable as a success.
func (c *Configurer) Configure(ctx context.Context, spec model.ProxySpec) (Result, error) {
	log := &buildLog{}
	if !spec.Enabled {
		err := c.remove(ctx, log)
		return Result{Log: log.String()}, err
	}

	body, err := Caddyfile(spec)
	if err != nil {
		return Result{Log: log.String()}, err
	}
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	if err := c.write(body); err != nil {
		return Result{Log: log.String()}, err
	}
	log.note(fmt.Sprintf("wrote %s for %d route(s), sha256:%s", c.CaddyfilePath(), len(spec.Routes), hash))

	created, err := c.ensureContainer(ctx, log)
	if err != nil {
		return Result{Log: log.String(), Hash: hash}, err
	}
	c.connectNetworks(ctx, log, spec.Routes)
	if !created {
		// A container this call started for the first time has already read
		// the file it was given; only one that was already running has an
		// older configuration to be told about.
		if _, err := c.docker(ctx, log, "exec", ContainerName,
			"caddy", "reload", "--config", ConfigPath, "--adapter", "caddyfile"); err != nil {
			return Result{Log: log.String(), Hash: hash}, err
		}
	}
	return Result{Log: log.String(), Hash: hash}, nil
}

// write puts the Caddyfile where the container mounts it.
//
// In place, and never through a temporary file and a rename: the container
// bind-mounts this one file, and a rename would give the path a new inode
// the running container cannot see, so every reload after the first would
// read the file that was mounted at start.
func (c *Configurer) write(body []byte) error {
	dir := filepath.Join(c.root, Dir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	path := filepath.Join(dir, CaddyfileName)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// containerState is what one inspect tells us about the proxy container:
// whether it is there at all, the image it was created from, whether it is
// running, and the host paths it has mounted.
type containerState struct {
	exists  bool
	image   string
	running bool
	mounts  []string
}

// inspectFormat asks for the three things ensureContainer decides on in one
// call. "|" separates them because none of the three can contain one.
const inspectFormat = `{{.Config.Image}}|{{.State.Running}}|{{range .Mounts}}{{.Source}} {{end}}`

// ensureContainer leaves exactly one usable proxy container running, and
// reports whether this call is what created it.
//
// A container whose image or mounts are not the ones this agent would give it
// is replaced rather than reused: those are fixed at creation and no reload
// can change them, so a container created by an older agent would otherwise
// keep serving from a file nothing writes any more -- or, once this host
// relays, have no way to reach a socket a reverse tunnel is bound to.
func (c *Configurer) ensureContainer(ctx context.Context, log *buildLog) (created bool, err error) {
	state, err := c.inspect(ctx, log)
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", ContainerName, err)
	}
	switch {
	case !state.exists:
	case state.image != Image || !slices.Contains(state.mounts, c.CaddyfilePath()) ||
		!slices.Contains(state.mounts, model.RelaySocketDir):
		log.note(fmt.Sprintf("%s was created from %q; replacing it", ContainerName, state.image))
		if _, err := c.docker(ctx, log, "rm", "-f", ContainerName); err != nil {
			return false, err
		}
	case state.running:
		return false, nil
	default:
		_, err := c.docker(ctx, log, "start", ContainerName)
		return false, err
	}

	_, err = c.docker(ctx, log, "run", "-d",
		"--name", ContainerName,
		"--restart", "unless-stopped",
		"-p", "80:80",
		"-p", "443:443",
		"-v", DataVolume+":/data",
		"-v", c.CaddyfilePath()+":"+ConfigPath+":ro",
		// Where a host that relays finds the sockets the hosts behind NAT
		// forward from. Mounted on every host and not only on a relay: a
		// mount cannot be added to a container that is already running, and
		// the proxy is running long before anything is attached to this host.
		"-v", model.RelaySocketDir+":"+model.RelaySocketMount,
		Image)
	return err == nil, err
}

// notFoundMarker is the text `docker container inspect` prints for a name
// nothing answers to. It is the one failure inspect reads as absence; every
// other one -- the daemon unavailable, a permission error, a canceled
// context -- is returned rather than guessed at, since treating it as
// absence would tell a caller there is nothing left to remove when there may
// well be.
const notFoundMarker = "No such container"

// inspect reads the proxy container's state. A container that is not there
// is not a failure: inspect answers with a non-zero status naming it "No
// such container", and that is the ordinary first run.
func (c *Configurer) inspect(ctx context.Context, log *buildLog) (containerState, error) {
	out, err := c.docker(ctx, log, "container", "inspect", "--format", inspectFormat, ContainerName)
	if err != nil {
		if strings.Contains(out, notFoundMarker) {
			return containerState{}, nil
		}
		return containerState{}, err
	}
	image, rest, ok := strings.Cut(strings.TrimSpace(out), "|")
	if !ok {
		return containerState{}, fmt.Errorf("unreadable inspect output: %q", out)
	}
	running, mounts, _ := strings.Cut(rest, "|")
	return containerState{
		exists:  true,
		image:   strings.TrimSpace(image),
		running: strings.TrimSpace(running) == "true",
		mounts:  strings.Fields(mounts),
	}, nil
}

// remove takes the proxy down. The certificates stay on their volume, so
// turning it on again resumes rather than starts over.
func (c *Configurer) remove(ctx context.Context, log *buildLog) error {
	state, err := c.inspect(ctx, log)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", ContainerName, err)
	}
	if !state.exists {
		log.note(ContainerName + " is not running; nothing to take down")
		return nil
	}
	_, err = c.docker(ctx, log, "rm", "-f", ContainerName)
	if err == nil {
		log.note("the certificates are kept on " + DataVolume)
	}
	return err
}

// connectNetworks attaches the proxy to every application's compose network,
// which is what makes `reverse_proxy <service>:<port>` resolve: compose
// gives each service a network alias of its own name on that network.
//
// A network that does not exist yet is a note and not a failure: the route
// set may name an application that has not been deployed on this host, and
// the proxy is correctly configured either way -- Caddy answers 502 for it
// until the stack is up, which is the truth about that domain.
func (c *Configurer) connectNetworks(ctx context.Context, log *buildLog, routes []model.ProxyRoute) {
	for _, network := range networksOf(routes) {
		out, err := c.docker(ctx, log, "network", "inspect", "--format",
			`{{range .Containers}}{{.Name}} {{end}}`, network)
		if err != nil {
			log.note(fmt.Sprintf("network %s does not exist yet; its application is not up on this host", network))
			continue
		}
		// Whole names, never a prefix: "machinator-proxy-old" on the same
		// network is not this container.
		if slices.Contains(strings.Fields(out), ContainerName) {
			continue
		}
		if _, err := c.docker(ctx, log, "network", "connect", network, ContainerName); err != nil {
			log.note(fmt.Sprintf("could not join %s; %s will answer 502 for it", network, ContainerName))
		}
	}
}

// networksOf is every compose network the route set reaches into, sorted and
// deduplicated so the same spec produces the same commands in the same
// order. A redirect names no upstream and therefore no network.
func networksOf(routes []model.ProxyRoute) []string {
	seen := make(map[string]bool, len(routes))
	for _, r := range routes {
		if r.RedirectTo != "" || r.Project == "" {
			continue
		}
		seen[r.Project+"_default"] = true
	}
	networks := make([]string, 0, len(seen))
	for n := range seen {
		networks = append(networks, n)
	}
	sort.Strings(networks)
	return networks
}

// docker runs one docker invocation, recording it and its output in the log.
// Nothing here is a shell string: the program and each argument travel to
// the Runner separately.
func (c *Configurer) docker(ctx context.Context, log *buildLog, args ...string) (string, error) {
	log.command("docker", args)
	out, err := c.run.Run(ctx, "docker", args...)
	log.output(string(out))
	if err != nil {
		return string(out), fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// Caddyfile renders the host's whole configuration from spec. Every route is
// validated before a byte is written: a domain, a service, a port or a
// compose project name that could not have been written by this hub is
// refused here rather than handed to Caddy and hoped about.
func Caddyfile(spec model.ProxySpec) ([]byte, error) {
	routes, err := checkedRoutes(spec.Routes)
	if err != nil {
		return nil, err
	}

	var b strings.Builder
	b.WriteString("# Written by machinator. Every change is a whole file: edit the domains, not this.\n")
	writeGlobals(&b, spec.Email, routes)
	if len(routes) == 0 {
		// An empty file is a configuration Caddy loads and a reload accepts,
		// but it says nothing about why a request is refused. This does.
		b.WriteString("\n:80 {\n\trespond \"machinator: no route for this host\" 404\n}\n")
		return []byte(b.String()), nil
	}
	for _, r := range routes {
		b.WriteByte('\n')
		writeSite(&b, r, routes)
	}
	return []byte(b.String()), nil
}

// checkedRoutes validates every route and returns them sorted by domain, so
// the same route set renders to the same bytes -- and therefore to the same
// hash -- whatever order the hub read them in.
func checkedRoutes(routes []model.ProxyRoute) ([]model.ProxyRoute, error) {
	out := make([]model.ProxyRoute, 0, len(routes))
	seen := make(map[string]bool, len(routes))
	for _, r := range routes {
		if !model.ValidDomain(r.Domain) {
			return nil, fmt.Errorf("domain %q is not a hostname: lower-case letters, digits, - and dots", r.Domain)
		}
		if seen[r.Domain] {
			return nil, fmt.Errorf("domain %q appears twice in one route set", r.Domain)
		}
		seen[r.Domain] = true
		if r.RedirectTo != "" {
			if !model.ValidDomain(r.RedirectTo) {
				return nil, fmt.Errorf("redirect target %q is not a hostname", r.RedirectTo)
			}
			out = append(out, r)
			continue
		}
		if r.Upstream != "" {
			// A relayed route names an address rather than a service on this
			// host: the loopback port a host behind NAT forwards its own
			// proxy from. Nothing else may be written here, which is what
			// ValidUpstream's one shape is for.
			if !model.ValidUpstream(r.Upstream) {
				return nil, fmt.Errorf("upstream %q for %s is not a relayed address", r.Upstream, r.Domain)
			}
			out = append(out, r)
			continue
		}
		if !model.ValidComposeName(r.Service) {
			return nil, fmt.Errorf("service %q is not a compose service: lower-case letters, digits, - and _", r.Service)
		}
		if !model.ValidPort(r.Port) {
			return nil, fmt.Errorf("port %d for %s is not a port", r.Port, r.Domain)
		}
		if r.Project != "" && !model.ValidComposeName(r.Project) {
			return nil, fmt.Errorf("compose project %q is not usable", r.Project)
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Domain < out[j].Domain })
	return out, nil
}

// writeGlobals writes Caddy's global options block: the ACME account address
// when there is one, and auto_https off when nothing here is served over
// TLS.
//
// auto_https is global and has no per-site form, which is why it is only
// written when every route is plain HTTP -- a mix would turn certificates
// off for the sites that need them. A site written as `http://name` already
// carries "no automatic HTTPS" for itself, so the mixed case needs nothing
// here; this is for the host that serves only internal names, where Caddy
// would otherwise bind 443 and keep an ACME client it can never use.
func writeGlobals(b *strings.Builder, email string, routes []model.ProxyRoute) {
	secure := false
	for _, r := range routes {
		if secureRoute(r) {
			secure = true
			break
		}
	}
	if email == "" && secure {
		return
	}
	b.WriteString("\n{\n")
	if email != "" {
		b.WriteString("\temail " + quote(email) + "\n")
	}
	if !secure {
		b.WriteString("\tauto_https off\n")
	}
	b.WriteString("}\n")
}

// writeSite writes one route's site block: a reverse proxy, or the 308 a
// redirect domain answers with.
func writeSite(b *strings.Builder, r model.ProxyRoute, routes []model.ProxyRoute) {
	b.WriteString(siteAddress(r) + " {\n")
	if r.RedirectTo != "" {
		b.WriteString("\tredir " + schemeFor(r, routes) + r.RedirectTo + "{uri} 308\n}\n")
		return
	}
	if r.Upstream != "" {
		b.WriteString("\treverse_proxy " + r.Upstream + "\n}\n")
		return
	}
	b.WriteString("\treverse_proxy " + r.Service + ":" + strconv.Itoa(r.Port) + "\n}\n")
}

// siteAddress is how Caddy is told which requests a block answers: the bare
// domain, which means HTTPS with a certificate Caddy obtains, or the domain
// under an explicit http:// scheme, which means port 80 and no certificate
// at all.
func siteAddress(r model.ProxyRoute) string {
	if secureRoute(r) {
		return r.Domain
	}
	return "http://" + r.Domain
}

// secureRoute reports whether a route is served over TLS, which is
// [model.ServeTLS] over a route: the rule is in internal/model because the
// CLI and the dashboard state it as well, and a host serving over HTTP while
// a listing says otherwise would be two answers to one question.
func secureRoute(r model.ProxyRoute) bool {
	return model.ServeTLS(r.Domain, r.TLS)
}

// schemeFor is the scheme redirect's target is served over: whatever this
// host's own route set says, when the target happens to be on it, or
// redirect.RedirectTLS otherwise -- the hub's own answer for a target that
// may be served on a different host entirely, resolved from the tls column
// on the target's row rather than guessed at from its name. A domain that
// merely reads as public is not the same as one an operator set tls false
// on, and guessing would send a client to a port that target does not
// serve.
func schemeFor(redirect model.ProxyRoute, routes []model.ProxyRoute) string {
	for _, r := range routes {
		if r.Domain == redirect.RedirectTo {
			if secureRoute(r) {
				return "https://"
			}
			return "http://"
		}
	}
	if redirect.RedirectTLS {
		return "https://"
	}
	return "http://"
}

// quote renders a value as a Caddyfile token that cannot be read as two.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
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
