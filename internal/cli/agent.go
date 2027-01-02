package cli

import (
	"context"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/v2/internal/agent"
	"github.com/blagojsk/machinator/v2/internal/collect"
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
	// What earlier releases read for acting is still read, so an agent configured for one of those starts.
	monitorOnly := envOr("MACHINATOR_AGENT_MONITOR_ONLY", "true")
	fs.BoolFunc("monitor-only", "ignored: an agent only monitors (MACHINATOR_AGENT_MONITOR_ONLY)",
		func(v string) error { monitorOnly = v; return nil })
	actUnits := fs.String("act-units", envOr("MACHINATOR_AGENT_ACT_UNITS", ""),
		"ignored: an agent acts on no unit (MACHINATOR_AGENT_ACT_UNITS)")
	deployRoot := fs.String("deploy-root", envOr("MACHINATOR_AGENT_DEPLOY_ROOT", ""),
		"ignored: an agent deploys nothing (MACHINATOR_AGENT_DEPLOY_ROOT)")
	backupRoot := fs.String("backup-root", envOr("MACHINATOR_AGENT_BACKUP_ROOT", ""),
		"ignored: an agent backs nothing up (MACHINATOR_AGENT_BACKUP_ROOT)")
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

	if on, err := strconv.ParseBool(monitorOnly); monitorOnly != "" && (err != nil || !on) {
		logger.Warn("agent: --monitor-only (MACHINATOR_AGENT_MONITOR_ONLY) is ignored: an agent only monitors",
			"value", monitorOnly)
	}
	if *actUnits != "" {
		logger.Warn("agent: --act-units (MACHINATOR_AGENT_ACT_UNITS) is ignored: an agent only monitors",
			"value", *actUnits)
	}
	if *deployRoot != "" {
		logger.Warn("agent: --deploy-root (MACHINATOR_AGENT_DEPLOY_ROOT) is ignored: an agent only monitors",
			"value", *deployRoot)
	}
	if *backupRoot != "" {
		logger.Warn("agent: --backup-root (MACHINATOR_AGENT_BACKUP_ROOT) is ignored: an agent only monitors",
			"value", *backupRoot)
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
	collectors := agent.Collectors{
		Host: collect.NewHost(os.DirFS(*procRoot), os.DirFS(*etcRoot), *root, collect.LocalSystem{}),
		Systemd: systemdAdapter{collect.NewSystemdWith(collect.ExecRunner{},
			collect.SystemdOptions{Units: globs, Timers: timerSpecs, Logger: logger})},
		Certs: collect.NewCertificates(certSpecs, nil, nil, nil),
	}
	collectors.OSUpdates = startOSUpdates(ctx, collect.OSUpdatesOptions{
		StateDir: *stateDir, RunRoot: *runRoot, ProcRoot: *procRoot, AptCheck: *aptCheck, Logger: logger,
	})
	// Left as a nil interface when the socket is empty, never as a Docker with
	// no path: the agent asks `Docker != nil && Available`, and a typed nil
	// would answer the first half yes.
	if *socket != "" {
		docker := collect.NewDocker(collect.UnixSocket(*socket))
		if *readOnly {
			docker.RequireReadOnlyProxy(*socket, logger)
		}
		collectors.Docker = dockerAdapter{docker}
	}
	// Resolved here, not inside internal/agent, so a test can point ExePath
	// at a scratch file instead of the test binary itself; a binary that
	// cannot locate itself still reports, it just cannot confirm an update.
	exePath, err := os.Executable()
	if err != nil {
		logger.Warn("agent: locate the running binary; an update in progress is not confirmed", "error", err)
		exePath = ""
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

// startOSUpdates builds the update collector and starts its background runs; a variable so a test can see the
// options the flags became without an Ubuntu host.
var startOSUpdates = func(ctx context.Context, o collect.OSUpdatesOptions) agent.OSUpdatesCollector {
	c := collect.NewOSUpdates(collect.ExecRunner{}, o)
	c.Start(ctx)
	return c
}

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
