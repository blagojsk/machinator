package cli

import (
	"context"
	"io"
	"net"
	"os"
	"time"

	"github.com/blagojsk/machinator/internal/agent"
	"github.com/blagojsk/machinator/internal/backup"
	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/deploy"
	"github.com/blagojsk/machinator/internal/model"
	"github.com/blagojsk/machinator/internal/proxy"
	"github.com/blagojsk/machinator/internal/tunnel"
)

// runAgent reports this host to a hub. It is where internal/collect and
// internal/agent meet: the agent package names what it needs as interfaces and
// never imports the collectors, so the real ones are chosen here and a test
// hands it fakes instead.
func runAgent(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "agent", "[flags]")
	hubURL := fs.String("hub", envOr("MACHINATOR_HUB_URL", ""), "hub base URL, e.g. https://hub.example.com (MACHINATOR_HUB_URL)")
	token := fs.String("token", envOr("MACHINATOR_AGENT_TOKEN", ""), "host token printed by host add (MACHINATOR_AGENT_TOKEN)")
	intervalDefault, err := envDuration("MACHINATOR_AGENT_INTERVAL", 10*time.Second)
	if err != nil {
		return err
	}
	interval := fs.Duration("interval", intervalDefault, "report period (MACHINATOR_AGENT_INTERVAL)")
	socket := fs.String("docker", envOr("MACHINATOR_AGENT_DOCKER", "/var/run/docker.sock"), "Docker socket; empty disables the Docker collector (MACHINATOR_AGENT_DOCKER)")
	level := fs.String("log-level", envOr("MACHINATOR_LOG_LEVEL", "info"), "debug, info, warn or error (MACHINATOR_LOG_LEVEL)")
	// Defaults are the real paths, so a bare install needs none of these; the
	// agent image sets all three to reach a host filesystem mounted read-only
	// at /host instead of its own.
	procRoot := fs.String("proc-root", envOr("MACHINATOR_AGENT_PROC_ROOT", "/proc"), "procfs root (MACHINATOR_AGENT_PROC_ROOT)")
	etcRoot := fs.String("etc-root", envOr("MACHINATOR_AGENT_ETC_ROOT", "/etc"), "/etc root, for os-release (MACHINATOR_AGENT_ETC_ROOT)")
	root := fs.String("root", envOr("MACHINATOR_AGENT_ROOT", "/"), "filesystem root, for statfs (MACHINATOR_AGENT_ROOT)")
	deployRoot := fs.String("deploy-root", envOr("MACHINATOR_AGENT_DEPLOY_ROOT", deploy.DefaultRoot),
		"where deploys keep each application's checkout (MACHINATOR_AGENT_DEPLOY_ROOT)")
	backupRoot := fs.String("backup-root", envOr("MACHINATOR_AGENT_BACKUP_ROOT", backup.DefaultRoot),
		"where a database dump is spooled on its way to and from the object store (MACHINATOR_AGENT_BACKUP_ROOT)")
	stateDir := fs.String("state-dir", envOr("MACHINATOR_AGENT_STATE_DIR", collect.DefaultStateDir),
		"where the agent keeps os-updates.json (MACHINATOR_AGENT_STATE_DIR)")
	runRoot := fs.String("run-root", envOr("MACHINATOR_AGENT_RUN_ROOT", collect.DefaultRunRoot),
		"root for reboot-required and reboot-required.pkgs (MACHINATOR_AGENT_RUN_ROOT)")
	aptCheck := fs.String("apt-check", envOr("MACHINATOR_AGENT_APT_CHECK", collect.AptCheckPath),
		"path of Ubuntu's apt-check; a host without it reports no os_updates (MACHINATOR_AGENT_APT_CHECK)")
	units := fs.String("units", envOr("MACHINATOR_AGENT_UNITS", ""),
		"comma-separated path.Match globs; only matching service units are reported (MACHINATOR_AGENT_UNITS)")
	timers := fs.String("timers", envOr("MACHINATOR_AGENT_TIMERS", ""),
		"comma-separated name.timer=maxage pairs, each reported as a unit row; maxage is a duration or <n>d, "+
			"default 26h (MACHINATOR_AGENT_TIMERS)")
	certs := fs.String("certs", envOr("MACHINATOR_AGENT_CERTS", ""),
		"comma-separated name[@host:port] entries; the certificate each serves is looked up hourly, "+
			"address default 127.0.0.1:443 (MACHINATOR_AGENT_CERTS)")
	monitorOnlyDefault, err := envBool("MACHINATOR_AGENT_MONITOR_ONLY")
	if err != nil {
		return err
	}
	monitorOnly := fs.Bool("monitor-only", monitorOnlyDefault,
		"refuse every command but the log kinds (MACHINATOR_AGENT_MONITOR_ONLY)")
	actUnits := fs.String("act-units", envOr("MACHINATOR_AGENT_ACT_UNITS", ""),
		"comma-separated exact unit names a monitor-only agent may start, stop and restart "+
			"(MACHINATOR_AGENT_ACT_UNITS)")
	readOnlyDefault, err := envBool("MACHINATOR_AGENT_DOCKER_READ_ONLY")
	if err != nil {
		return err
	}
	readOnly := fs.Bool("docker-read-only", readOnlyDefault,
		"use the Docker socket only when it answers as machinator docker-proxy (MACHINATOR_AGENT_DOCKER_READ_ONLY)")

	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *hubURL == "" {
		return usagef(fs.Usage, "--hub is required (or MACHINATOR_HUB_URL)")
	}
	if *token == "" {
		return usagef(fs.Usage, "--token is required (or MACHINATOR_AGENT_TOKEN)")
	}
	logger, err := newLogger(e.stderr, *level)
	if err != nil {
		return usagef(fs.Usage, "%v", err)
	}
	globs, err := collect.ParseUnitGlobs(*units)
	if err != nil {
		return usagef(fs.Usage, "--units: %v", err)
	}
	timerSpecs, err := collect.ParseTimers(*timers)
	if err != nil {
		return usagef(fs.Usage, "--timers: %v", err)
	}

	actSpecs, err := collect.ParseActUnits(*actUnits)
	if err != nil {
		return usagef(fs.Usage, "--act-units (MACHINATOR_AGENT_ACT_UNITS): %v", err)
	}
	if len(actSpecs) > 0 && !*monitorOnly {
		return usagef(fs.Usage, "--act-units (MACHINATOR_AGENT_ACT_UNITS) %q needs --monitor-only "+
			"(MACHINATOR_AGENT_MONITOR_ONLY=true)", *actUnits)
	}

	if *readOnly && !*monitorOnly {
		return usagef(fs.Usage, "--docker-read-only (MACHINATOR_AGENT_DOCKER_READ_ONLY) needs --monitor-only "+
			"(MACHINATOR_AGENT_MONITOR_ONLY=true)")
	}

	certSpecs, err := collect.ParseCerts(*certs)
	if err != nil {
		return usagef(fs.Usage, "--certs: %v", err)
	}

	// The paths default to the real ones; a collector that finds nothing there
	// — no /proc on macOS, no systemctl in a container — reports absence, so
	// the agent is wired the same way on every host.
	//
	// os.DirFS and not os.OpenRoot: three of the files a report reads are
	// symlinks on a real host — /proc/mounts and /proc/net through /proc/self,
	// and /etc/os-release out to /usr/lib — and a root-confined filesystem
	// refuses the last of those for leaving the tree it was opened at.
	// One Configurer for the whole run: the relay tunnel is a connection this
	// process holds, so the commands that replace or end it have to reach the
	// object holding it.
	tunnels := tunnel.New(collect.ExecRunner{}, *deployRoot, logger)
	collectors := agent.Collectors{
		Host: collect.NewHost(os.DirFS(*procRoot), os.DirFS(*etcRoot), *root, collect.LocalSystem{}),
		Systemd: systemdAdapter{collect.NewSystemdWith(collect.ExecRunner{},
			collect.SystemdOptions{Units: globs, Timers: timerSpecs, Logger: logger, CgroupPath: ownCgroup})},
		MonitorOnly: *monitorOnly,
		ActUnits:    actSpecs,
		Certs:       collect.NewCertificates(certSpecs, nil, nil, nil),
		// The same ExecRunner the systemd collector uses: git and docker
		// compose are external commands like systemctl, and one os/exec
		// implementation serves both seams.
		Deploy: deployAdapter{deploy.New(collect.ExecRunner{}, *deployRoot)},
		// The proxy runs one Caddy container beside those checkouts, and
		// keeps its Caddyfile under the same root, so a host that deploys
		// and a host that serves need one directory between them.
		Proxy: proxyAdapter{proxy.New(collect.ExecRunner{}, *deployRoot)},
		// The tunnel is the other side of the same question the proxy
		// answers -- what this host serves and how it is reached -- and keeps
		// its relay tunnel's state under the same root.
		Tunnel: tunnelAdapter{c: tunnels},
		// The same runner again: a database dump is docker on this host, like
		// git and docker compose, and one os/exec implementation serves every
		// seam that runs a program.
		Backup: backupAdapter{backup.New(collect.ExecRunner{}, nil, *backupRoot)},
	}
	collectors.OSUpdates = startOSUpdates(ctx, collect.OSUpdatesOptions{
		StateDir: *stateDir, RunRoot: *runRoot, ProcRoot: *procRoot, AptCheck: *aptCheck, Logger: logger,
	})
	// Engines reads the databases and web servers the hub names. Its Docker route is the same socket, and what it
	// opens beyond that it opens from this host, never listening on anything.
	collectors.Engines = collect.NewEngines(engineDial(*socket, *readOnly), (&net.Dialer{}).DialContext)
	// Left as a nil interface when the socket is empty, never as a Docker with
	// no path: the agent asks `Docker != nil && Available`, and a typed nil
	// would answer the first half yes.
	var docker *collect.Docker
	if *socket != "" {
		docker = collect.NewDocker(collect.UnixSocket(*socket)).RefuseOwnContainer(ownMountinfo)
		if *readOnly {
			docker.RequireReadOnlyProxy(*socket, logger)
		}
		collectors.Docker = dockerAdapter{docker}
	}
	// One seam for both shapes a terminal takes: a pty on the host through the
	// same ExecRunner above, and a Docker exec with a TTY for a container. A
	// nil docker is a host with no Docker, which a terminal asked for a
	// container answers with a result saying so.
	collectors.Terminal = collect.NewTerminal(collect.ExecRunner{}, docker)

	// Resolved here, not inside internal/agent, so a test can point ExePath
	// at a scratch file instead of the test binary itself; a binary that
	// cannot locate itself still reports and still runs restarts, it just
	// cannot carry out a self_update.
	exePath, err := os.Executable()
	if err != nil {
		logger.Warn("agent: locate the running binary; self-update is disabled", "error", err)
		exePath = ""
	}

	// A relay tunnel is held by this process and not by a container, so it is
	// opened again here: the hub sends a configure_tunnel when something
	// changes, not every time an agent comes back.
	if err := tunnels.Restore(ctx); err != nil {
		logger.Warn("agent: reopen the relay tunnel", "error", err)
	}

	logger.Info("agent starting", "hub", *hubURL, "interval", *interval, "version", version)
	err = agent.Run(ctx, agent.Config{
		HubURL:   *hubURL,
		Token:    *token,
		Interval: *interval,
		Version:  version,
		Logger:   logger,
		ExePath:  exePath,
	}, collectors)
	if err != nil {
		return err
	}
	logger.Info("agent stopped")
	return nil
}

// engineDial is how the engine collector reaches Docker: not at all behind the read-only proxy, which passes no exec,
// and which its own requests would not be held to.
func engineDial(socket string, readOnly bool) collect.Dial {
	if readOnly {
		return nil
	}
	return collect.UnixSocket(socket)
}

// startOSUpdates builds the update collector and starts its background runs; a variable so a test can see the
// options the flags became without an Ubuntu host.
var startOSUpdates = func(ctx context.Context, o collect.OSUpdatesOptions) agent.OSUpdatesCollector {
	c := collect.NewOSUpdates(collect.ExecRunner{}, o)
	c.Start(ctx)
	return c
}

// ownCgroup and ownMountinfo name the agent's own process, never --proc-root's: a stop of the unit or the
// container the agent runs in would end it before it answers.
const (
	ownCgroup    = "/proc/self/cgroup"
	ownMountinfo = "/proc/self/mountinfo"
)

// systemdAdapter narrows *collect.Systemd to agent.SystemdCollector. The
// agent package never imports internal/collect, so its Logs takes since and
// match as plain strings rather than collect.LogOptions; every other method
// is promoted unchanged from the embedded collector.
type systemdAdapter struct{ *collect.Systemd }

func (s systemdAdapter) Logs(ctx context.Context, unit string, lines int, since, match string) (string, error) {
	return s.Systemd.Logs(ctx, unit, lines, collect.LogOptions{Since: since, Match: match})
}

func (s systemdAdapter) Tail(ctx context.Context, unit string, lines int, since, match string, w io.Writer) error {
	return s.Systemd.Tail(ctx, unit, lines, collect.LogOptions{Since: since, Match: match}, w)
}

// dockerAdapter is systemdAdapter's counterpart for *collect.Docker.
type dockerAdapter struct{ *collect.Docker }

func (d dockerAdapter) Logs(ctx context.Context, nameOrID string, lines int, since, match string) (string, error) {
	return d.Docker.Logs(ctx, nameOrID, lines, collect.LogOptions{Since: since, Match: match})
}

func (d dockerAdapter) Tail(ctx context.Context, nameOrID string, lines int, since, match string, w io.Writer) error {
	return d.Docker.Tail(ctx, nameOrID, lines, collect.LogOptions{Since: since, Match: match}, w)
}

// deployAdapter narrows *deploy.Deployer to agent.DeployExecutor. The agent
// package returns the three results a deploy produces as plain values rather
// than importing deploy.Result, for the same reason its Logs takes since and
// match as strings: it names what it needs and imports nothing to say it.
type deployAdapter struct{ *deploy.Deployer }

func (d deployAdapter) Deploy(ctx context.Context, spec model.DeploySpec, progress io.Writer) (string, string, map[string]string, error) {
	res, err := d.Deployer.Deploy(ctx, spec, progress)
	return res.Log, res.Commit, res.ImageSet, err
}

func (d deployAdapter) Rollback(ctx context.Context, spec model.DeploySpec, progress io.Writer) (string, string, map[string]string, error) {
	res, err := d.Deployer.Rollback(ctx, spec, progress)
	return res.Log, res.Commit, res.ImageSet, err
}

func (d deployAdapter) Build(ctx context.Context, spec model.DeploySpec, progress io.Writer) (string, string, map[string]string, error) {
	res, err := d.Deployer.Build(ctx, spec, progress)
	return res.Log, res.Commit, res.ImageSet, err
}

func (d deployAdapter) RemoveDatabase(ctx context.Context, databaseID string) (string, error) {
	res, err := d.Deployer.RemoveDatabase(ctx, databaseID)
	return res.Log, err
}

func (d deployAdapter) RemoveApplication(ctx context.Context, spec model.DeploySpec) (string, error) {
	res, err := d.Deployer.Remove(ctx, spec)
	return res.Log, err
}

// proxyAdapter narrows *proxy.Configurer to agent.ProxyConfigurer, for the
// same reason deployAdapter does: the agent names what it needs and imports
// nothing to say it.
type proxyAdapter struct{ *proxy.Configurer }

func (p proxyAdapter) Configure(ctx context.Context, spec model.ProxySpec) (string, string, error) {
	res, err := p.Configurer.Configure(ctx, spec)
	return res.Log, res.Hash, err
}

// tunnelAdapter narrows *tunnel.Configurer to agent.TunnelConfigurer, for the
// same reason proxyAdapter does. The embedded field is named because both
// this and proxyAdapter would otherwise promote a method called Configure.
type tunnelAdapter struct{ c *tunnel.Configurer }

func (t tunnelAdapter) Configure(ctx context.Context, spec model.TunnelSpec) (string, int, error) {
	res, err := t.c.Configure(ctx, spec)
	return res.Log, res.StackRevision, err
}

func (t tunnelAdapter) ConfigureRelay(ctx context.Context, spec model.RelaySpec) (string, error) {
	res, err := t.c.ConfigureRelay(ctx, spec)
	return res.Log, err
}

// backupAdapter narrows *backup.Backuper to agent.BackupExecutor, for the
// same reason deployAdapter narrows the deployer: the agent names what it
// needs as plain values and imports nothing to say it.
type backupAdapter struct{ *backup.Backuper }

func (b backupAdapter) Backup(ctx context.Context, spec model.BackupSpec) (string, int64, error) {
	res, err := b.Backuper.Backup(ctx, spec)
	return res.Log, res.SizeBytes, err
}

func (b backupAdapter) Save(ctx context.Context, spec model.BackupSpec) (string, error) {
	res, err := b.Backuper.Save(ctx, spec)
	return res.Log, err
}

func (b backupAdapter) Restore(ctx context.Context, spec model.BackupSpec) (string, error) {
	res, err := b.Backuper.Restore(ctx, spec)
	return res.Log, err
}
