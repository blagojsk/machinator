// Package agent runs on a monitored host. It tells the hub what is running
// there and carries out whatever the hub asks in return. It depends only on
// internal/model and the standard library — collect.Host, collect.Systemd
// and collect.Docker satisfy the interfaces below, but this package never
// imports internal/collect, so it can be tested with hand-written fakes and
// wired to the real collectors only at the top, by the CLI.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/model"
	"github.com/blagojsk/machinator/internal/update"
)

// Config is everything the agent needs to run.
type Config struct {
	HubURL     string        // e.g. "https://hub.example.com"; a trailing slash is tolerated
	Token      string        // the host's credential, sent as "Authorization: Bearer <token>"
	Interval   time.Duration // report period; <= 0 means 10s
	Version    string        // reported as HostInfo.AgentVersion
	Logger     *slog.Logger  // nil means a logger that discards everything
	HTTPClient *http.Client  // nil means a client with a 40s timeout (the long-poll waits up to 30s)
	// ExePath is the running binary's own path, from os.Executable() --
	// resolved by internal/cli, never by this package, so a test can point
	// it at a scratch file instead of the test binary itself. "" disables
	// self_update entirely: a command asking for it fails with a result
	// rather than touching any file.
	ExePath string
}

// HostCollector is the host-metrics half of internal/collect that the agent
// needs: the static description of the machine, one point-in-time sample,
// and the process and listener inventory.
type HostCollector interface {
	Info(agentVersion string) model.HostInfo
	Sample(now time.Time) model.Sample
	Processes(now time.Time) []model.Process
	Listeners() []model.Listener
}

// SystemdCollector is the systemd half of internal/collect that the agent
// needs: whether systemctl is usable, the current units, and the two actions
// a command can ask for. Logs takes since and match as plain strings, not
// collect.LogOptions, so this package never has to import internal/collect
// to name the type; internal/cli adapts the real collector's signature to
// this one where it wires the two together.
type SystemdCollector interface {
	Available(ctx context.Context) bool
	Units(ctx context.Context) ([]model.Unit, error)
	Restart(ctx context.Context, unit string) (output string, err error)
	Start(ctx context.Context, unit string) (output string, err error)
	Stop(ctx context.Context, unit string) (output string, err error)
	Enable(ctx context.Context, unit string) (output string, err error)
	Disable(ctx context.Context, unit string) (output string, err error)
	Logs(ctx context.Context, unit string, lines int, since, match string) (string, error)
	// Tail follows the unit's journal into w, line by line, until ctx is
	// done or a write to w fails. It is Logs held open rather than a second
	// way of reading the same thing.
	Tail(ctx context.Context, unit string, lines int, since, match string, w io.Writer) error
}

// RestartCounter is what a SystemdCollector adds when it can read how many times systemd restarted each unit
// (NRestarts). The agent asks for it with a type assertion, so a collector that cannot, such as SSH mode's, still
// serves every other call.
type RestartCounter interface {
	Restarts(ctx context.Context, units []string) (map[string]int, error)
}

// UnknownUnitReporter is what a SystemdCollector adds when Units can leave rows out for a lookup that failed:
// UnknownUnits, read right after Units, names them. The agent asks for it with a type assertion.
type UnknownUnitReporter interface {
	UnknownUnits() []string
}

// UnitAllower is what a SystemdCollector adds when this agent reports only some of the host's units: Allowed says
// whether a unit's logs may be read. A collector without it allows every unit.
type UnitAllower interface {
	Allowed(unit string) bool
}

// OSUpdatesCollector is what the agent reads of the operating system's update state: the last result, nil while
// there is none. It never waits; the collector refreshes itself in the background.
type OSUpdatesCollector interface {
	Current() *model.OSUpdates
}

// DockerCollector is the Docker half of internal/collect that the agent
// needs: whether the socket is usable, the current containers, a resource
// sample for one of them, and the three actions a command can ask for. See
// SystemdCollector's Logs for why since and match are plain strings here.
// Prune never returns an error of its own: it runs every kind it is given
// and reports each one's own outcome, so one kind failing never stops the
// others from running.
type DockerCollector interface {
	Available(ctx context.Context) bool
	Containers(ctx context.Context) ([]model.Container, error)
	// Stats answers the container's resource sample and, from the same inspect, its health and restart policy; both
	// are empty when the call failed.
	Stats(ctx context.Context, id string) (model.ContainerSample, model.ContainerInspect, error)
	// Exit answers the code an exited container exited with and its restart policy, from one inspect.
	Exit(ctx context.Context, id string) (model.ContainerExit, error)
	Restart(ctx context.Context, nameOrID string) (string, error)
	Start(ctx context.Context, nameOrID string) (string, error)
	Stop(ctx context.Context, nameOrID string) (string, error)
	// StartStack, StopStack and RestartStack act on every container of one compose project.
	StartStack(ctx context.Context, project string) (string, error)
	StopStack(ctx context.Context, project string) (string, error)
	RestartStack(ctx context.Context, project string) (string, error)
	Logs(ctx context.Context, nameOrID string, lines int, since, match string) (string, error)
	// Tail is SystemdCollector.Tail for a container's output.
	Tail(ctx context.Context, nameOrID string, lines int, since, match string, w io.Writer) error
	Prune(ctx context.Context, kinds []model.PruneKind) []model.PruneResult
}

// DeployExecutor is the deploy half of the agent: what internal/deploy does
// to a host, named here as an interface for the same reason the collectors
// are. It returns the build log alongside the error, so a failed deploy is
// as readable as one that worked, plus the commit and the image set that
// came up.
type DeployExecutor interface {
	// progress, when it is not nil, receives the build log line by line as
	// it is produced, so a deployment page shows the build happening. It is
	// a copy of what the returned log carries and never a replacement for
	// it: a progress writer that fails is dropped and the deploy carries on.
	Deploy(ctx context.Context, spec model.DeploySpec, progress io.Writer) (log string, commit string, imageSet map[string]string, err error)
	Rollback(ctx context.Context, spec model.DeploySpec, progress io.Writer) (log string, commit string, imageSet map[string]string, err error)
	// Build builds an application's image on this host and pushes it to the
	// application's registry, bringing nothing up. It is what a dedicated
	// build host does; the deploy that follows is a separate command to a
	// separate host.
	Build(ctx context.Context, spec model.DeploySpec, progress io.Writer) (log string, commit string, imageSet map[string]string, err error)
	// RunTask runs one of an application's stored tasks inside that
	// application's own container and returns what it printed. The argv is
	// the spec's, which the hub read out of the task's row; nothing here
	// takes a command from a request.
	RunTask(ctx context.Context, spec model.TaskSpec) (output string, err error)
	// RemoveDatabase takes the managed database with this id off the host: its container, its volume and its
	// directory. The id is the only thing it is given, and every name it acts on is built from it.
	RemoveDatabase(ctx context.Context, databaseID string) (log string, err error)
	// RemoveApplication takes a preview's stack and what a deploy left for it off the host. The spec carries the
	// application's id, name, project, environment and kind and nothing else; the compose project's name is worked
	// out from them here and not taken from the hub.
	RemoveApplication(ctx context.Context, spec model.DeploySpec) (log string, err error)
}

// ProxyConfigurer is the proxy half of the agent: what internal/proxy does
// to a host, named here as an interface for the same reason the collectors
// are. It returns the log alongside the error, so a proxy that could not be
// configured says why, plus the hash of the Caddyfile it wrote.
type ProxyConfigurer interface {
	Configure(ctx context.Context, spec model.ProxySpec) (log string, configHash string, err error)
}

// BackupExecutor is the backup half of the agent: what internal/backup does
// to a host, named here as an interface for the same reason the collectors
// are. Both return the log alongside the error, so a failed run is as
// readable as one that worked; only a backup has a size to report, and the
// key it was written under is the one the command already named.
type BackupExecutor interface {
	Backup(ctx context.Context, spec model.BackupSpec) (log string, sizeBytes int64, err error)
	Restore(ctx context.Context, spec model.BackupSpec) (log string, err error)
	// Save has a Redis server write its snapshot and answer that it did.
	Save(ctx context.Context, spec model.BackupSpec) (log string, err error)
}

// TunnelConfigurer is the tunnel half of the agent: what internal/tunnel does
// to a host, named here as an interface for the same reason the collectors
// are. Configure is the side of a host with no public address -- one
// container holding a connection open outwards -- and ConfigureRelay the side
// of the host that accepts those connections. Both return the log alongside
// the error, so a tunnel that did not come up says why.
type TunnelConfigurer interface {
	Configure(ctx context.Context, spec model.TunnelSpec) (log string, stackRevision int, err error)
	ConfigureRelay(ctx context.Context, spec model.RelaySpec) (log string, err error)
}

// CertificateCollector is the certificate half of internal/collect that the agent needs: Watch runs the lookups
// until ctx is done, and Results only reads what they found (nil until every entry has a result), so a report never
// waits on a handshake.
type CertificateCollector interface {
	Watch(ctx context.Context)
	Results() []model.Certificate
}

// EnginesCollector holds the engine targets the hub configured and reads them once a cycle. Collect returns one
// sample per target, and Revision is the revision of the configuration it holds, "" before it has had one.
type EnginesCollector interface {
	Configure(spec model.EnginesSpec)
	Collect(ctx context.Context) []model.EngineSample
	Revision() string
}

// Collectors bundles what the agent reads from and acts on. Systemd, Docker,
// Deploy, Proxy and Backup may be nil, which means the corresponding
// subsystem is absent on this host; Host may not be, since a report with no
// host data is not a report.
type Collectors struct {
	Host    HostCollector
	Systemd SystemdCollector
	Docker  DockerCollector
	Deploy  DeployExecutor
	// Streams is where a command that produces output while it runs writes
	// it. nil means this agent cannot stream at all, which a streaming
	// command answers with a result saying so rather than a silence.
	Streams StreamOpener
	Proxy   ProxyConfigurer
	Backup  BackupExecutor
	Tunnel  TunnelConfigurer
	// OSUpdates is the update state a report carries; nil means this host reports none, as SSH mode's does.
	OSUpdates OSUpdatesCollector
	// Terminal opens the one interactive shell open_terminal runs, and
	// TerminalInput is where its keystrokes arrive from. Either being nil
	// means this host cannot open a terminal -- an SSH host has neither --
	// which the kind answers with a result saying so.
	Terminal      TerminalOpener
	TerminalInput TerminalInputOpener
	// Certs may be nil: the report then says nothing about certificates.
	Certs CertificateCollector
	// Engines reads the engine targets the hub configured; nil means this build collects none, which a
	// configure_engines command answers with a result saying so.
	Engines EnginesCollector
	// MonitorOnly makes Execute and the streaming path refuse every command kind except the four log kinds.
	MonitorOnly bool
	// ActUnits are the exact units a monitor-only agent may still start, stop and restart.
	ActUnits []string
}

// Tunables below are overridden by tests through package variables rather
// than Config fields: they are failure-path timing, not something a real
// deployment should ever need to adjust, so they stay out of the public API.
var (
	pollWaitSeconds  = 25              // sent as ?wait= on the long-poll
	pollErrorPause   = 5 * time.Second // after a transport error or 5xx
	pollAuthPause    = 30 * time.Second
	pollClientPause  = 30 * time.Second // after a non-401 4xx
	resultRetryPause = 2 * time.Second
	// updateGraceTimeout is how long a freshly swapped-in agent has to
	// report successfully before Run decides the update was a mistake and
	// rolls it back. It matches the hub's own two-minute window for the
	// same decision about itself; a test shortens it rather than waiting
	// two minutes for a rollback to happen.
	updateGraceTimeout = 2 * time.Minute
)

const (
	commandQueueCapacity = 64  // buffered so a burst from a report response doesn't block the poller
	recentIDCapacity     = 256 // how far back the executor remembers command IDs, for dedupe
	resultAttempts       = 3   // total POSTs of a result before giving up
	commandTimeout       = 25 * time.Second
	// deployTimeout bounds a deploy rather than commandTimeout, which is cut
	// to the hub's own 30-second wait for a restart. A clone and an image
	// pull are minutes of work the hub is deliberately not waiting on, and
	// cutting one off at 25 seconds would fail every real deploy.
	deployTimeout = 15 * time.Minute
	// proxyTimeout bounds a configure_proxy for the same reason: the first
	// one on a host pulls the Caddy image, which is not a 25-second job, and
	// the hub is not waiting on this one inside a request either.
	proxyTimeout = 5 * time.Minute
	// tunnelTimeout bounds a configure_tunnel for the reason proxyTimeout
	// bounds a configure_proxy: the first one on a host pulls a connector or
	// an ssh image, which is not a 25-second job, and the hub is not waiting
	// on this one inside a request either. A configure_relay writes one file
	// and gets the ordinary bound.
	tunnelTimeout      = 5 * time.Minute
	defaultInterval    = 10 * time.Second
	defaultHTTPTimeout = 40 * time.Second
	selfUpdateTimeout  = 45 * time.Second // longer than commandTimeout: a self_update includes a download
	// streamTimeout is a backstop and not the ordinary end of a stream: the
	// hub ends one when the last watcher goes away or its own maximum
	// duration passes, and the agent notices that through a failed write.
	// This is what bounds a tail whose hub went away without saying so.
	streamTimeout = time.Hour
	// terminalTimeout is the same backstop for a terminal, and is longer than
	// streamTimeout deliberately: the hub allows a session two hours, so
	// anything shorter here would cut off a terminal somebody was still
	// typing into. What it catches is a hub that went away without ending it.
	terminalTimeout = 3 * time.Hour
	// maxConcurrentStreams bounds how many tails one agent runs at once, so
	// a fleet of forgotten browser tabs cannot leave a host running an
	// unbounded number of journalctls.
	maxConcurrentStreams = 4
	// taskTimeout bounds one run of an application's scheduled task. A
	// migration or a nightly job is minutes rather than seconds, and this
	// stays under the hub's own bound on the same command so the hub is
	// still waiting when the agent gives up and says why.
	taskTimeout = 4 * time.Minute
	// maxReleaseSize bounds how much of a hub's release response this
	// package ever holds in memory: an agent binary is a few tens of
	// megabytes, never anywhere near this.
	maxReleaseSize = 256 << 20

	containerStateRunning = "running"
	containerStateExited  = "exited"
	composeProjectLabel   = "com.docker.compose.project"

	// containerStatsConcurrency bounds how many Stats calls run at once: a
	// host with dozens of containers should not open dozens of simultaneous
	// requests against its own Docker socket every interval.
	containerStatsConcurrency = 4
	// containerStatsTimeout bounds one container's Stats call, so a
	// container stuck answering it never holds up the rest of the report.
	containerStatsTimeout = 5 * time.Second
)

// Run reports this host to the hub and executes whatever commands come back,
// until ctx is cancelled. It returns nil once its goroutines have all
// stopped, and an error only for a configuration problem — HubURL, Token or
// Collectors.Host missing — which is checked before anything is sent over
// the network.
func Run(ctx context.Context, cfg Config, c Collectors) error {
	if cfg.HubURL == "" {
		return errors.New("agent: HubURL is required")
	}
	if cfg.Token == "" {
		return errors.New("agent: Token is required")
	}
	if c.Host == nil {
		return errors.New("agent: Collectors.Host is required")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	hub := &hubClient{
		http:   cfg.HTTPClient,
		base:   strings.TrimRight(cfg.HubURL, "/"),
		token:  cfg.Token,
		logger: cfg.Logger,
	}
	// Wired here rather than by the caller: a stream is a request to this
	// same hub with this same token, which is a fact about the agent's
	// transport and not something whoever chose the collectors decides.
	if c.Streams == nil {
		c.Streams = newHubStreams(hub)
	}
	// Wired here for the same reason, and only when this agent can open a
	// terminal at all: the input channel is a request to this same hub with
	// this same token.
	if c.Terminal != nil && c.TerminalInput == nil {
		c.TerminalInput = newHubTerminals(hub)
	}

	// runCtx, not ctx, is what every goroutine below actually selects on: a
	// self_update command that just swapped the binary in has nothing left
	// to do but stop everything and let Run return, and cancelling runCtx is
	// how it does that without also cancelling ctx, which belongs to
	// whoever called Run and outlives this particular process's decision to
	// exit.
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()

	// Producers (reporter, poller) and the one consumer (executor) meet
	// here. Capacity absorbs the ordinary case — a report response and a
	// stale poll both carrying the same freshly issued command — without
	// either producer blocking on the executor.
	commands := make(chan model.Command, commandQueueCapacity)

	// reported is closed the moment the reporter's first POST to
	// /api/agent/report succeeds. It matters only when a marker is present
	// -- watchUpdate below is its one reader -- but signalling it costs
	// nothing on an ordinary start with nobody watching.
	reported := make(chan struct{})
	var reportedOnce sync.Once
	signalReported := func() { reportedOnce.Do(func() { close(reported) }) }

	var updater *selfUpdater
	if cfg.ExePath != "" {
		updater = &selfUpdater{hub: hub, exePath: cfg.ExePath, version: cfg.Version}
	}

	var wg sync.WaitGroup
	// watchErr is written by watchUpdate, if it runs at all, strictly before
	// its wg.Done(); reading it only after wg.Wait() below is what makes
	// that safe without a lock of its own.
	var watchErr error
	if cfg.ExePath != "" {
		marker, hasMarker, err := update.ReadMarker(update.PathsFor(cfg.ExePath).Marker)
		if err != nil {
			cfg.Logger.Warn("agent: read update marker", "error", err)
		} else if hasMarker {
			cfg.Logger.Info("agent: starting after a self-update", "old_version", marker.OldVersion, "version", cfg.Version)
			wg.Add(1)
			go func() {
				defer wg.Done()
				watchErr = watchUpdate(runCtx, cfg.Logger, cfg.ExePath, reported, stopRun)
			}()
		}
	}

	if c.Certs != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Certs.Watch(runCtx)
		}()
	}

	wg.Add(3)
	go func() {
		defer wg.Done()
		runReporter(runCtx, cfg, hub, c, commands, signalReported)
	}()
	go func() {
		defer wg.Done()
		runPoller(runCtx, hub, commands)
	}()
	go func() {
		defer wg.Done()
		runExecutor(runCtx, hub, c, commands, updater, stopRun)
	}()
	wg.Wait()
	return watchErr
}

// selfUpdater is what execute needs to carry out a self_update command:
// download the release from the hub and swap it in for the binary currently
// running. It is nil whenever Config.ExePath is empty, which is what makes
// self-update unavailable on such a build rather than a nil-pointer panic.
type selfUpdater struct {
	hub     *hubClient
	exePath string
	version string // the version running right now, written into the marker as "old" once apply swaps it out
}

// apply downloads version for this host's architecture, verifies it, and
// swaps it in for u.exePath. The returned output, on success, is what a
// human reads in the command result; the process itself has nothing further
// to do once this returns without error, since runExecutor is what decides
// to stop Run and let the new binary take over on the next start.
func (u *selfUpdater) apply(ctx context.Context, version string) (output string, err error) {
	if u == nil {
		return "", errors.New("self-update is not configured on this agent (no executable path)")
	}
	if !model.ValidVersion(version) {
		return "", fmt.Errorf("%w: %q", model.ErrInvalidVersion, version)
	}
	data, sum, err := u.hub.fetchRelease(ctx, version, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	if err := update.Apply(update.PathsFor(u.exePath), data, sum, u.version, time.Now()); err != nil {
		return "", err
	}
	return fmt.Sprintf("updated from %s to %s; restarting", u.version, version), nil
}

// watchUpdate runs for the one start that finds a marker beside its own
// binary: the first one since a self_update swapped it in, which has not
// yet proven itself. If reported closes -- the reporter's first successful
// POST -- before updateGraceTimeout, the marker is simply removed. If not,
// the swap is blamed: Rollback puts the previous binary back and stop is
// called so Run returns and the process exits, restarted by systemd into
// the binary Rollback just restored, this time with no marker left to trip
// over.
func watchUpdate(runCtx context.Context, logger *slog.Logger, exePath string, reported <-chan struct{}, stop context.CancelFunc) error {
	timer := time.NewTimer(updateGraceTimeout)
	defer timer.Stop()
	select {
	case <-reported:
		if err := update.RemoveMarker(update.PathsFor(exePath).Marker); err != nil {
			logger.Warn("agent: remove update marker", "error", err)
		} else {
			logger.Info("agent: self-update confirmed healthy")
		}
		return nil
	case <-timer.C:
		logger.Error("agent: did not report successfully within the update grace period; rolling back")
		if err := update.Rollback(update.PathsFor(exePath)); err != nil {
			logger.Error("agent: rollback failed", "error", err)
		}
		stop()
		return errors.New("agent: self-update rolled back after failing to report")
	case <-runCtx.Done():
		return nil
	}
}

// hubClient carries what every request to the hub needs, so the reporter,
// poller and executor share one place that sets the bearer header instead
// of each building requests by hand.
type hubClient struct {
	http   *http.Client
	base   string
	token  string
	logger *slog.Logger
}

func (h *hubClient) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return h.http.Do(req)
}

// commandsResponse is the shape both /api/agent/report and
// /api/agent/commands answer with.
type commandsResponse struct {
	Commands []model.Command `json:"commands"`
}

// fetchRelease downloads one release's agent binary for arch from the hub
// and verifies it against the checksum the hub sends in
// model.ReleaseSHA256Header before returning it. The hub has already
// verified the same bytes against the release's own checksums file, so this
// is a check against transport corruption between here and there, not a
// second supply-chain check -- the agent never talks to GitHub itself.
func (h *hubClient) fetchRelease(ctx context.Context, version, arch string) (data []byte, sha256hex string, err error) {
	path := "/api/agent/release/" + url.PathEscape(version) + "/" + url.PathEscape(arch)
	resp, err := h.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, "", fmt.Errorf("agent: fetch release %s: %w", version, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("agent: fetch release %s: status %d: %s", version, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	want := resp.Header.Get(model.ReleaseSHA256Header)
	if want == "" {
		return nil, "", fmt.Errorf("agent: fetch release %s: hub sent no %s header", version, model.ReleaseSHA256Header)
	}
	got, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseSize))
	if err != nil {
		return nil, "", fmt.Errorf("agent: fetch release %s: read body: %w", version, err)
	}
	if sum := update.SHA256Hex(got); sum != want {
		return nil, "", fmt.Errorf("agent: fetch release %s: checksum mismatch: got %s, want %s", version, sum, want)
	}
	return got, want, nil
}

// runReporter builds and posts a model.Report immediately, then again every
// cfg.Interval, until ctx is done. A time.Ticker rather than a sleep loop:
// if one POST runs long, the next tick has already been counted, so the
// period does not drift with response time. onSuccess is called once for
// every report the hub accepts with 200 -- watchUpdate's whole signal, when
// anyone is listening for it -- and is nil-safe when nobody is.
func runReporter(ctx context.Context, cfg Config, hub *hubClient, c Collectors, out chan<- model.Command, onSuccess func()) {
	restarts := newRestartTracker()
	report := func() {
		rep, commit := buildReport(ctx, cfg.Version, c, cfg.Logger, restarts)
		hub.postReport(ctx, rep, out, func() {
			commit()
			if onSuccess != nil {
				onSuccess()
			}
		})
	}
	report()

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			report()
		}
	}
}

// BuildReport reads every collector. A subsystem is reported present only
// when it says it is available; Units and Containers always come back as a
// non-nil slice, whether that is because the subsystem is absent, it errored,
// or it genuinely has nothing to report — model.Report's JSON contract is
// "[]", never "null".
//
// It is exported because SSH mode builds its reports with it too: the hub
// drives the same collectors over an SSH connection, and a second
// implementation of "what goes in a report" would drift from this one.
func BuildReport(ctx context.Context, version string, c Collectors, logger *slog.Logger) model.Report {
	rep, _ := buildReport(ctx, version, c, logger, nil)
	return rep
}

// buildReport is BuildReport with the restart baselines of a long-lived agent: it sets restarts_since from
// restarts and returns the commit that moves the baselines, to be called once the hub has accepted the report. A
// nil restarts reports no restarts and commits nothing.
func buildReport(ctx context.Context, version string, c Collectors, logger *slog.Logger,
	restarts *restartTracker) (model.Report, func()) {
	now := time.Now()
	rep := model.Report{
		Host:      c.Host.Info(version),
		Sample:    c.Host.Sample(now),
		Processes: c.Host.Processes(now),
		Listeners: c.Host.Listeners(),
	}
	if rep.Processes == nil {
		rep.Processes = []model.Process{}
	}
	if rep.Listeners == nil {
		rep.Listeners = []model.Listener{}
	}

	if c.Systemd != nil && c.Systemd.Available(ctx) {
		rep.Systemd = true
		units, err := c.Systemd.Units(ctx)
		if err != nil {
			logger.Warn("agent: systemd units failed", "error", err)
			rep.UnitsFailed = true
		} else {
			rep.Units = units
			if u, ok := c.Systemd.(UnknownUnitReporter); ok {
				rep.UnitsUnknown = u.UnknownUnits()
			}
		}
	}
	if rep.Units == nil {
		rep.Units = []model.Unit{}
	}

	if c.Docker != nil && c.Docker.Available(ctx) {
		rep.Docker = true
		containers, err := c.Docker.Containers(ctx)
		if err != nil {
			logger.Warn("agent: docker containers failed", "error", err)
			rep.ContainersFailed = true
		} else {
			var inspects map[string]model.ContainerInspect
			var exits map[string]model.ContainerExit
			rep.ContainerSamples, inspects, exits = sampleContainers(ctx, c.Docker, containers, logger)
			for i := range containers {
				inspect := inspects[containers[i].ID]
				containers[i].Health, containers[i].RestartPolicy = inspect.Health, inspect.RestartPolicy
				if exit, ok := exits[containers[i].ID]; ok {
					code := exit.Code
					containers[i].ExitCode = &code
					containers[i].RestartPolicy = exit.RestartPolicy
				}
			}
			rep.Containers = containers
		}
	}
	if c.Certs != nil {
		rep.Certificates = c.Certs.Results()
	}
	if rep.Containers == nil {
		rep.Containers = []model.Container{}
	}
	if c.OSUpdates != nil {
		rep.OSUpdates = c.OSUpdates.Current()
	}
	if c.Engines != nil {
		rep.Engines = c.Engines.Collect(ctx)
		rep.EnginesRevision = c.Engines.Revision()
	}
	if rep.ContainerSamples == nil {
		rep.ContainerSamples = []model.ContainerSample{}
	}

	if restarts == nil {
		return rep, func() {}
	}
	counts, err := unitRestartCounts(ctx, c, rep.Units, logger)
	rep.RestartsUnknown = err != nil
	return rep, restarts.annotate(&rep, counts)
}

// unitRestartCounts reads NRestarts for the service units in units. A collector that cannot, or a read that
// fails, gives no counts, so no unit's baseline moves and none reports a rise; only the failed read is an error.
func unitRestartCounts(ctx context.Context, c Collectors, units []model.Unit,
	logger *slog.Logger) (map[string]int, error) {
	counter, ok := c.Systemd.(RestartCounter)
	if !ok || len(units) == 0 {
		return nil, nil
	}
	var names []string
	for _, u := range units {
		if strings.HasSuffix(u.Name, ".service") {
			names = append(names, u.Name)
		}
	}
	counts, err := counter.Restarts(ctx, names)
	if err != nil {
		logger.Warn("agent: systemd restart counts failed", "error", err)
		return nil, err
	}
	return counts, nil
}

// sampleContainers fetches a Stats reading for every running container and its exit code and restart policy for every
// exited one that carries a compose project label, together up to containerStatsConcurrency at a time, each call
// bounded by containerStatsTimeout. It returns the samples, what each running container's Stats inspect answered by
// container id, and the exit states by container id. A call that fails leaves its container out of all three and is
// logged at Debug: a container that is exiting as the agent reads it is not something to warn an operator about every
// interval.
func sampleContainers(ctx context.Context, docker DockerCollector, containers []model.Container,
	logger *slog.Logger) ([]model.ContainerSample, map[string]model.ContainerInspect, map[string]model.ContainerExit) {
	var running, exited []model.Container
	for _, c := range containers {
		switch {
		case c.State == containerStateRunning:
			running = append(running, c)
		case c.State == containerStateExited && c.Labels[composeProjectLabel] != "":
			exited = append(exited, c)
		}
	}
	inspects := make(map[string]model.ContainerInspect, len(running))
	exits := make(map[string]model.ContainerExit, len(exited))
	if len(running) == 0 && len(exited) == 0 {
		return []model.ContainerSample{}, inspects, exits
	}

	samples := make([]model.ContainerSample, len(running))
	ok := make([]bool, len(running))
	var mu sync.Mutex
	sem := make(chan struct{}, containerStatsConcurrency)
	var wg sync.WaitGroup
	for i, c := range running {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, c model.Container) {
			defer wg.Done()
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, containerStatsTimeout)
			defer cancel()
			sample, inspect, err := docker.Stats(cctx, c.ID)
			if err != nil {
				logger.Debug("agent: container stats failed", "container", c.Name, "error", err)
				return
			}
			sample.Name = c.Name
			samples[i] = sample
			ok[i] = true
			mu.Lock()
			inspects[c.ID] = inspect
			mu.Unlock()
		}(i, c)
	}
	for _, c := range exited {
		wg.Add(1)
		sem <- struct{}{}
		go func(c model.Container) {
			defer wg.Done()
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, containerStatsTimeout)
			defer cancel()
			exit, err := docker.Exit(cctx, c.ID)
			if err != nil {
				logger.Debug("agent: container exit code failed", "container", c.Name, "error", err)
				return
			}
			mu.Lock()
			exits[c.ID] = exit
			mu.Unlock()
		}(c)
	}
	wg.Wait()

	out := make([]model.ContainerSample, 0, len(running))
	for i, got := range ok {
		if got {
			out = append(out, samples[i])
		}
	}
	return out, inspects, exits
}

// postReport sends a report and enqueues whatever commands the hub returns
// with it. Any failure — transport, decode, or a status other than 200 — is
// logged and left for the next tick; the report is not retried standalone,
// because the next one is only Interval away and carries the same data.
func (h *hubClient) postReport(ctx context.Context, rep model.Report, out chan<- model.Command, onSuccess func()) {
	body, err := json.Marshal(rep)
	if err != nil {
		h.logger.Warn("agent: report: encode failed", "error", err)
		return
	}
	resp, err := h.do(ctx, http.MethodPost, "/api/agent/report", body)
	if err != nil {
		h.logger.Warn("agent: report: request failed", "error", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		h.logger.Error("agent: report: token was rejected by the hub")
		return
	}
	if resp.StatusCode != http.StatusOK {
		h.logger.Warn("agent: report: unexpected status", "status", resp.StatusCode)
		return
	}
	if onSuccess != nil {
		onSuccess()
	}
	var decoded commandsResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		h.logger.Warn("agent: report: decode failed", "error", err)
		return
	}
	enqueue(h.logger, out, decoded.Commands)
}

// runPoller holds GET /api/agent/commands?wait= open, one request at a time,
// until ctx is done. Every branch that is not success sleeps before the next
// attempt so a hub that is down or rejecting the token does not become a hot
// loop; success loops straight back into the next long-poll, which is the
// point of a long-poll.
func runPoller(ctx context.Context, hub *hubClient, out chan<- model.Command) {
	path := "/api/agent/commands?wait=" + strconv.Itoa(pollWaitSeconds)
	for {
		if ctx.Err() != nil {
			return
		}
		resp, err := hub.do(ctx, http.MethodGet, path, nil)
		if err != nil {
			if ctx.Err() != nil {
				return // the request failed because Run is shutting down, not because the hub is unreachable
			}
			hub.logger.Warn("agent: poll: request failed", "error", err)
			sleep(ctx, pollErrorPause)
			continue
		}

		switch {
		case resp.StatusCode == http.StatusOK:
			var decoded commandsResponse
			err := json.NewDecoder(resp.Body).Decode(&decoded)
			resp.Body.Close()
			if err != nil {
				hub.logger.Warn("agent: poll: decode failed", "error", err)
				continue
			}
			enqueue(hub.logger, out, decoded.Commands)
		case resp.StatusCode == http.StatusUnauthorized:
			resp.Body.Close()
			hub.logger.Error("agent: poll: token was rejected by the hub")
			sleep(ctx, pollAuthPause)
		case resp.StatusCode >= 500:
			resp.Body.Close()
			hub.logger.Warn("agent: poll: server error", "status", resp.StatusCode)
			sleep(ctx, pollErrorPause)
		case resp.StatusCode >= 400:
			resp.Body.Close()
			hub.logger.Warn("agent: poll: unexpected status", "status", resp.StatusCode)
			sleep(ctx, pollClientPause)
		default:
			resp.Body.Close()
			hub.logger.Warn("agent: poll: unexpected status", "status", resp.StatusCode)
		}
	}
}

// enqueue offers each command to the executor without blocking. A full
// queue is not a lost command: the hub still holds it and will hand it back
// on the next report or poll once the executor has caught up, so dropping it
// here only needs a warning, not a retry.
func enqueue(logger *slog.Logger, out chan<- model.Command, cmds []model.Command) {
	for _, cmd := range cmds {
		select {
		case out <- cmd:
		default:
			logger.Warn("agent: command queue full, dropping command", "id", cmd.ID, "kind", cmd.Kind)
		}
	}
}

// sleep waits for d or until ctx is done, whichever comes first, so a
// failure-path pause never delays Run's return after cancellation.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// runExecutor drains commands one at a time, in the order they arrive, so
// two restarts of the same unit never run concurrently. It stops as soon as
// ctx is done rather than waiting for the channel to close, since the
// reporter and poller — its only writers — never close it.
//
// A self_update that succeeded is the one command whose result posting is
// not the end of the story: the swap already happened, and the new binary
// only takes over once this process exits and something starts it again,
// so there is nothing left for this run to do but call stop and return.
func runExecutor(ctx context.Context, hub *hubClient, c Collectors, in <-chan model.Command, updater *selfUpdater, stop context.CancelFunc) {
	recent := newIDRing(recentIDCapacity)
	// A tail runs for as long as somebody is watching it, which is minutes
	// or the hub's own maximum -- and holding the queue for that would stop
	// every restart on this host until the last browser tab closed. A stream
	// changes nothing on the host, so it runs beside the queue rather than
	// in it, still posting exactly one result when it ends. Everything that
	// acts still runs one at a time, in arrival order, below.
	var streaming sync.WaitGroup
	defer streaming.Wait()
	slots := make(chan struct{}, maxConcurrentStreams)

	for {
		select {
		case <-ctx.Done():
			return
		case cmd := <-in:
			if recent.seenOrAdd(cmd.ID) {
				continue // already ran: the same ID arrived from both a report response and a poll
			}
			if cmd.Kind.Streams() {
				startStream(ctx, hub, c, cmd, &streaming, slots)
				continue
			}
			result := Execute(ctx, c, cmd, updater)
			hub.postResult(ctx, result)
			if cmd.Kind == model.SelfUpdate && result.OK {
				stop()
				return
			}
		}
	}
}

// startStream runs one streaming command on a goroutine of its own, or
// refuses it outright when this agent already has as many open as it allows.
// Either way exactly one result is posted, which is what a refusal owes the
// caller waiting on the stream that will now never carry anything.
func startStream(ctx context.Context, hub *hubClient, c Collectors, cmd model.Command,
	streaming *sync.WaitGroup, slots chan struct{}) {
	if refused := refuseMonitorOnly(c, cmd); refused != nil {
		hub.postResult(ctx, *refused)
		return
	}
	select {
	case slots <- struct{}{}:
	default:
		hub.postResult(ctx, model.CommandResult{
			ID:         cmd.ID,
			Error:      fmt.Sprintf("this host already has %d streams open", maxConcurrentStreams),
			FinishedAt: time.Now(),
		})
		return
	}
	streaming.Add(1)
	go func() {
		defer streaming.Done()
		defer func() { <-slots }()
		hub.postResult(ctx, Execute(ctx, c, cmd, nil))
	}()
}

// Execute runs one command against the matching collector and turns the
// outcome into a model.CommandResult. It never returns an error itself:
// every failure, including an invalid target or a missing collector, is
// encoded in the result so the caller always has exactly one thing to post.
//
// It is exported for the same reason BuildReport is: SSH mode runs the same
// collectors against the same command kinds, and the switch below is the
// whole of the action vocabulary.
//
// result is a named return so the deferred FinishedAt assignment lands on
// the value the caller receives, not on a copy already handed back by an
// earlier `return result`. updater may be nil, which SelfUpdate's own branch
// below is the only one that has to care about -- SSH mode always passes
// nil, the same as a real agent built with no executable path to swap.
func Execute(ctx context.Context, c Collectors, cmd model.Command, updater *selfUpdater) (result model.CommandResult) {
	result = model.CommandResult{ID: cmd.ID}
	// Every branch below returns through here, so FinishedAt is set once,
	// on whichever path was taken, instead of being repeated at each return.
	defer func() { result.FinishedAt = time.Now() }()

	if refused := refuseMonitorOnly(c, cmd); refused != nil {
		return *refused
	}

	if !model.ValidName(cmd.Target) {
		result.Error = "invalid target"
		return result
	}

	cctx, cancel := context.WithTimeout(ctx, timeoutFor(cmd.Kind))
	defer cancel()

	var output string
	var err error
	switch cmd.Kind {
	case model.RestartUnit:
		if c.Systemd == nil {
			result.Error = "systemd not available"
			return result
		}
		output, err = c.Systemd.Restart(cctx, cmd.Target)
	case model.StartUnit, model.StopUnit, model.EnableUnit, model.DisableUnit:
		if c.Systemd == nil {
			result.Error = "systemd not available"
			return result
		}
		verbs := map[model.CommandKind]func(context.Context, string) (string, error){
			model.StartUnit: c.Systemd.Start, model.StopUnit: c.Systemd.Stop,
			model.EnableUnit: c.Systemd.Enable, model.DisableUnit: c.Systemd.Disable,
		}
		output, err = verbs[cmd.Kind](cctx, cmd.Target)
	case model.UnitLogs:
		if c.Systemd == nil {
			result.Error = "systemd not available"
			return result
		}
		if !unitAllowed(c, cmd.Target) {
			result.Error = errUnitNotAllowed
			return result
		}
		output, err = c.Systemd.Logs(cctx, cmd.Target, cmd.Lines, cmd.Since, cmd.Match)
	case model.RestartContainer:
		if c.Docker == nil {
			result.Error = "docker not available"
			return result
		}
		output, err = c.Docker.Restart(cctx, cmd.Target)
	case model.StartContainer, model.StopContainer:
		if c.Docker == nil {
			result.Error = "docker not available"
			return result
		}
		if cmd.Kind == model.StartContainer {
			output, err = c.Docker.Start(cctx, cmd.Target)
		} else {
			output, err = c.Docker.Stop(cctx, cmd.Target)
		}
	case model.StartStack, model.StopStack, model.RestartStack:
		if c.Docker == nil {
			result.Error = "docker not available"
			return result
		}
		verbs := map[model.CommandKind]func(context.Context, string) (string, error){
			model.StartStack: c.Docker.StartStack, model.StopStack: c.Docker.StopStack,
			model.RestartStack: c.Docker.RestartStack,
		}
		output, err = verbs[cmd.Kind](cctx, cmd.Target)
	case model.ContainerLogs:
		if c.Docker == nil {
			result.Error = "docker not available"
			return result
		}
		output, err = c.Docker.Logs(cctx, cmd.Target, cmd.Lines, cmd.Since, cmd.Match)
	case model.StreamUnitLogs:
		if c.Systemd == nil {
			result.Error = "systemd not available"
			return result
		}
		if !unitAllowed(c, cmd.Target) {
			result.Error = errUnitNotAllowed
			return result
		}
		output, err = runStream(cctx, c.Streams, cmd.StreamID, func(ctx context.Context, w io.Writer) error {
			return c.Systemd.Tail(ctx, cmd.Target, cmd.Lines, cmd.Since, cmd.Match, w)
		})
	case model.StreamContainerLogs:
		if c.Docker == nil {
			result.Error = "docker not available"
			return result
		}
		output, err = runStream(cctx, c.Streams, cmd.StreamID, func(ctx context.Context, w io.Writer) error {
			return c.Docker.Tail(ctx, cmd.Target, cmd.Lines, cmd.Since, cmd.Match, w)
		})
	case model.OpenTerminal:
		output, err = runTerminal(cctx, c, cmd)
	case model.DeployApplication, model.RollbackApplication, model.BuildApplication:
		return deploy(cctx, c, cmd, result)
	case model.ConfigureProxy:
		return configureProxy(cctx, c, cmd, result)
	case model.BackupDatabase, model.RestoreDatabase, model.SaveDatabase:
		return backup(cctx, c, cmd, result)
	case model.ConfigureTunnel:
		return configureTunnel(cctx, c, cmd, result)
	case model.ConfigureEngines:
		return configureEngines(c, cmd, result)
	case model.ConfigureRelay:
		return configureRelay(cctx, c, cmd, result)
	case model.RunApplicationTask:
		if c.Deploy == nil {
			result.Error = "deploys not available"
			return result
		}
		if cmd.Task == nil {
			result.Error = "no task in the command"
			return result
		}
		output, err = c.Deploy.RunTask(cctx, *cmd.Task)
	case model.RemoveDatabase:
		databaseID, ok := model.DatabaseIDFromContainer(cmd.Target)
		if !ok {
			result.Error = "not a managed database's container"
			return result
		}
		if c.Deploy == nil {
			result.Error = "deploys not available"
			return result
		}
		output, err = c.Deploy.RemoveDatabase(cctx, databaseID)
	case model.RemoveApplication:
		if c.Deploy == nil {
			result.Error = "deploys not available"
			return result
		}
		if cmd.Deploy == nil || cmd.Deploy.ApplicationName != cmd.Target {
			result.Error = "the command names no application it can remove"
			return result
		}
		output, err = c.Deploy.RemoveApplication(cctx, *cmd.Deploy)
	case model.DockerPrune:
		if c.Docker == nil {
			result.Error = "docker not available"
			return result
		}
		kinds, ok := model.ParsePruneTarget(cmd.Target)
		if !ok {
			result.Error = "invalid prune target"
			return result
		}
		output, err = formatPrune(c.Docker.Prune(cctx, kinds))
	case model.SelfUpdate:
		output, err = updater.apply(cctx, cmd.Target)
	default:
		result.Error = model.UnknownKindText(cmd.Kind)
		return result
	}

	result.Output = output
	if errors.Is(err, model.ErrDockerUnavailable) {
		err = model.ErrDockerUnavailable
	}
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.OK = true
	return result
}

// errUnitNotAllowed is the result's error for a unit's logs asked of an agent whose allowlist leaves the unit out.
const errUnitNotAllowed = "unit not in this agent's allowlist"

// errMonitorOnly is the result's error for any command a monitor-only agent refuses.
const errMonitorOnly = model.ErrTextMonitorOnly

func unitAllowed(c Collectors, unit string) bool {
	allower, ok := c.Systemd.(UnitAllower)
	return !ok || allower.Allowed(unit)
}

// refuseMonitorOnly returns the one result a monitor-only agent answers cmd with, or nil when cmd may run. Both
// Execute and startStream call it, since a stream starts beside the queue and never passes through it.
func refuseMonitorOnly(c Collectors, cmd model.Command) *model.CommandResult {
	if !c.MonitorOnly {
		return nil
	}
	switch cmd.Kind {
	case model.UnitLogs, model.ContainerLogs, model.StreamUnitLogs, model.StreamContainerLogs:
		return nil
	case model.RestartUnit, model.StartUnit, model.StopUnit:
		if slices.Contains(c.ActUnits, cmd.Target) {
			return nil
		}
	}
	return &model.CommandResult{ID: cmd.ID, Error: errMonitorOnly, FinishedAt: time.Now()}
}

// timeoutFor is how long one command may take. Every kind but the three
// deploy kinds, the two backup kinds and a proxy configuration is a single
// call to a local tool; a deploy clones a repository, builds or pulls images,
// a backup dumps a whole database and moves it over the network, and a proxy
// configuration may pull an image, which are all minutes rather than seconds.
func timeoutFor(kind model.CommandKind) time.Duration {
	switch kind {
	case model.DeployApplication, model.RollbackApplication, model.BuildApplication, model.RemoveDatabase,
		model.RemoveApplication, model.BackupDatabase, model.RestoreDatabase, model.SaveDatabase:
		return deployTimeout
	case model.ConfigureProxy:
		return proxyTimeout
	case model.ConfigureTunnel:
		return tunnelTimeout
	case model.SelfUpdate:
		// A self_update includes a download from the hub and has to stay under
		// the hub's own updateTimeout for its result to arrive before the hub
		// gives up waiting.
		return selfUpdateTimeout
	case model.RunApplicationTask:
		// A task is somebody's own job -- a migration, a nightly report --
		// and thirty seconds is not what one of those takes. It stays under
		// the hub's own taskTimeout for the same reason a self_update does.
		return taskTimeout
	case model.StreamUnitLogs, model.StreamContainerLogs:
		return streamTimeout
	case model.OpenTerminal:
		return terminalTimeout
	}
	return commandTimeout
}

// deploy runs one of the three deploy kinds and fills in the three fields
// only they set. The build log is the result's output whether the deploy
// worked or not: what a failed deploy printed is the whole of why it failed.
func deploy(ctx context.Context, c Collectors, cmd model.Command, result model.CommandResult) model.CommandResult {
	if c.Deploy == nil {
		result.Error = "deploys not available"
		return result
	}
	if cmd.Deploy == nil {
		result.Error = "no deploy in the command"
		return result
	}
	// A stream the hub asked for, so the deployment page shows the build as
	// it happens. One that will not open is not a reason to refuse the
	// deploy: the whole build log still comes back with the result.
	var progress io.Writer
	if cmd.StreamID != "" && c.Streams != nil {
		if sink, err := c.Streams.Open(ctx, cmd.StreamID); err == nil {
			defer sink.Close() //nolint:errcheck // Close only ends the request that carried the stream
			progress = sink
		}
	}
	var log, commit string
	var images map[string]string
	var err error
	switch cmd.Kind {
	case model.RollbackApplication:
		log, commit, images, err = c.Deploy.Rollback(ctx, *cmd.Deploy, progress)
	case model.BuildApplication:
		log, commit, images, err = c.Deploy.Build(ctx, *cmd.Deploy, progress)
	default:
		log, commit, images, err = c.Deploy.Deploy(ctx, *cmd.Deploy, progress)
	}
	result.Output = log
	result.Commit = commit
	result.ImageSet = images
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.OK = true
	return result
}

// configureProxy runs one configure_proxy command. The log is the result's
// output whether it worked or not, exactly as a deploy's is: what the steps
// printed is the whole of why one failed.
func configureProxy(ctx context.Context, c Collectors, cmd model.Command, result model.CommandResult) model.CommandResult {
	if c.Proxy == nil {
		result.Error = "proxy not available"
		return result
	}
	if cmd.Proxy == nil {
		result.Error = "no proxy in the command"
		return result
	}
	log, hash, err := c.Proxy.Configure(ctx, *cmd.Proxy)
	result.Output = log
	result.ConfigHash = hash
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.OK = true
	return result
}

// configureEngines runs one configure_engines command. The spec may carry a database URL, so it is checked, applied
// and never echoed: the result names how many targets it holds and nothing else.
func configureEngines(c Collectors, cmd model.Command, result model.CommandResult) model.CommandResult {
	if c.Engines == nil {
		result.Error = "engines not available"
		return result
	}
	if cmd.Engines == nil {
		result.Error = "no engines in the command"
		return result
	}
	seen := make(map[string]bool, len(cmd.Engines.Targets))
	for _, t := range cmd.Engines.Targets {
		if !validEngineTarget(t) || seen[t.ID] {
			result.Error = "invalid target"
			return result
		}
		seen[t.ID] = true
	}
	c.Engines.Configure(*cmd.Engines)
	result.Output = fmt.Sprintf("%d engine targets configured", len(cmd.Engines.Targets))
	result.OK = true
	return result
}

// validEngineTarget reports whether t names a kind, a name and a way in the agent will use: a managed database by
// container and user, or a URL.
func validEngineTarget(t model.EngineTargetSpec) bool {
	if t.ID == "" || !t.Kind.Valid() || !model.ValidName(t.Name) {
		return false
	}
	switch {
	case t.Kind == model.EngineKindPostgreSQL && t.Container != "":
		return model.ValidName(t.Container) && model.ValidName(t.User) && t.URL == ""
	default:
		return t.URL != ""
	}
}

// configureTunnel runs one configure_tunnel command. The log is the result's
// output whether it worked or not, exactly as a proxy configuration's is --
// with every secret in it already replaced by internal/tunnel, since this
// output reaches an event and an event is read by anyone who can read one.
func configureTunnel(ctx context.Context, c Collectors, cmd model.Command, result model.CommandResult) model.CommandResult {
	if c.Tunnel == nil {
		result.Error = "tunnels not available"
		return result
	}
	if cmd.Tunnel == nil {
		result.Error = "no tunnel in the command"
		return result
	}
	log, revision, err := c.Tunnel.Configure(ctx, *cmd.Tunnel)
	result.Output = log
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.StackRevision = revision
	result.OK = true
	return result
}

// configureRelay runs one configure_relay command: this host has an address
// and is being told the whole set of keys it accepts reverse tunnels from.
func configureRelay(ctx context.Context, c Collectors, cmd model.Command, result model.CommandResult) model.CommandResult {
	if c.Tunnel == nil {
		result.Error = "tunnels not available"
		return result
	}
	if cmd.Relay == nil {
		result.Error = "no relay in the command"
		return result
	}
	log, err := c.Tunnel.ConfigureRelay(ctx, *cmd.Relay)
	result.Output = log
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.OK = true
	return result
}

// backup runs one of the backup kinds and fills in the one field only
// backup_database sets. The log is the result's output whether the run worked
// or not: what a failed backup printed is the whole of why it failed.
func backup(ctx context.Context, c Collectors, cmd model.Command, result model.CommandResult) model.CommandResult {
	if c.Backup == nil {
		result.Error = "backups not available"
		return result
	}
	if cmd.Backup == nil {
		result.Error = "no backup in the command"
		return result
	}
	var log string
	var size int64
	var err error
	switch cmd.Kind {
	case model.RestoreDatabase:
		log, err = c.Backup.Restore(ctx, *cmd.Backup)
	case model.SaveDatabase:
		log, err = c.Backup.Save(ctx, *cmd.Backup)
	default:
		log, size, err = c.Backup.Backup(ctx, *cmd.Backup)
	}
	result.Output = log
	result.SizeBytes = size
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.OK = true
	return result
}

// formatPrune turns a docker_prune command's per-kind results into the
// output a CommandResult carries, one line per kind in the order it ran,
// and, when any kind failed, an error naming which -- so a docker_prune
// command still reports the bytes every other kind reclaimed even when one
// of them did not run.
func formatPrune(results []model.PruneResult) (string, error) {
	lines := make([]string, 0, len(results))
	var failed []string
	for _, r := range results {
		if r.Error != "" {
			lines = append(lines, fmt.Sprintf("%s: error: %s", r.Kind, r.Error))
			failed = append(failed, string(r.Kind))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %d bytes reclaimed", r.Kind, r.Reclaimed))
	}
	output := strings.Join(lines, "\n")
	if len(failed) > 0 {
		return output, fmt.Errorf("prune failed for %s", strings.Join(failed, ", "))
	}
	return output, nil
}

// postResult posts a result, retrying up to resultAttempts times with
// resultRetryPause between them. A result that still fails after that is
// dropped: the hub already timed out waiting for it and has moved on, so
// holding onto it any longer would only delay the next command.
func (h *hubClient) postResult(ctx context.Context, result model.CommandResult) {
	body, err := json.Marshal(result)
	if err != nil {
		h.logger.Error("agent: result: encode failed", "id", result.ID, "error", err)
		return
	}

	var lastErr error
	for attempt := 1; attempt <= resultAttempts; attempt++ {
		if attempt > 1 {
			sleep(ctx, resultRetryPause)
			if ctx.Err() != nil {
				return
			}
		}
		resp, err := h.do(ctx, http.MethodPost, "/api/agent/results", body)
		if err != nil {
			lastErr = err
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusNoContent {
			return
		}
		lastErr = fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	h.logger.Error("agent: result: giving up", "id", result.ID, "error", lastErr)
}

// idRing remembers the most recently seen command IDs so the executor can
// dedupe. It is touched only from runExecutor's single goroutine, so unlike
// hubClient it needs no lock.
type idRing struct {
	ids   map[string]struct{}
	order []string
	cap   int
}

func newIDRing(capacity int) *idRing {
	return &idRing{ids: make(map[string]struct{}, capacity), cap: capacity}
}

// seenOrAdd reports whether id has been recorded before, recording it if
// not. The oldest ID is forgotten once the ring is full, which is why this
// is a dedupe window, not a permanent record: a command need only be
// remembered long enough to outlast the race it is guarding against.
func (r *idRing) seenOrAdd(id string) bool {
	if _, ok := r.ids[id]; ok {
		return true
	}
	if len(r.order) >= r.cap {
		delete(r.ids, r.order[0])
		r.order = r.order[1:]
	}
	r.order = append(r.order, id)
	r.ids[id] = struct{}{}
	return false
}
