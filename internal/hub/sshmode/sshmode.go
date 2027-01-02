// Package sshmode is the hub's second way to reach a host. Where an agent
// connects out to the hub and posts a report, the hub connects out over SSH
// and runs the same collectors itself: /proc and /etc arrive through one
// command per interval, systemctl and journalctl through sessions of their
// own, and the Docker socket through a stream forwarded over the same
// connection. What comes back is the model.Report an agent would have
// posted, handed to the same ingest — so diffing, events, samples,
// alerting, retention and offline detection are shared and know nothing
// about how a host was reached.
//
// No port is opened anywhere. The hub connects out, exactly as the agent
// does in the other direction.
//
// It reads the host list from internal/hub/store and names what it needs of
// the hub's service as [Fleet], so the service depends on nothing here —
// the arrangement internal/hub/uptime already has.
package sshmode

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Fleet is the hub's service as the poller uses it: the ingest path a
// report takes, the queue an agent would long-poll, the result an agent
// would post, and the sink every event leaves through. *hub.Service
// implements it.
type Fleet interface {
	// Ingest writes one report and returns the commands queued for the host
	// since it was last heard from.
	Ingest(ctx context.Context, host model.Host, r model.Report) ([]model.Command, error)
	// WaitCommands parks until a command is queued for the host or wait
	// elapses.
	WaitCommands(ctx context.Context, hostID string, wait time.Duration) ([]model.Command, error)
	// CompleteCommand delivers a result to whoever asked for the command.
	CompleteCommand(ctx context.Context, hostID string, res model.CommandResult) error
	// Emit stores one event in the host's organization.
	Emit(ctx context.Context, orgID string, e model.Event) error
	// WriteStream publishes one chunk of a live stream to whoever is
	// watching it, and fails once the stream has ended -- which is how the
	// follow producing it learns to stop.
	WriteStream(streamID string, data []byte) error
	// EndStream ends a stream, saying why, so its watchers are told rather
	// than left holding a connection that will carry nothing more.
	EndStream(streamID, reason string)
}

// Defaults for a zero-valued [Config], here rather than in the CLI so that a
// poller a test builds behaves like the one a deployment builds.
const (
	defaultInterval    = 10 * time.Second
	defaultReloadEvery = time.Minute
	defaultDialTimeout = 15 * time.Second
)

// Reconnection is capped rather than unbounded: a host that has been down
// for a day should be retried once a minute, not once an hour, because the
// operator who fixes it is watching the dashboard while they do.
const (
	initialBackoff = time.Second
	maxBackoff     = time.Minute
)

// How the command side behaves, matching the agent's own so that a command
// takes the same shape of path whichever way its host is reached.
//
// commandWait is shorter than the agent's own 25-second long-poll: a new
// command still reaches waitCommands at once, since the broker wakes a
// parked call the moment one is queued, but this also bounds how long
// waitCommands may hold serve's deliverMu when nothing is queued -- and
// report's own ticker shares that lock, so a longer wait here would show up
// as report running late.
const (
	commandQueueCapacity = 64
	commandWait          = 3 * time.Second
	commandErrorPause    = 5 * time.Second
	// maxConcurrentStreams bounds how many follows one host's connection
	// carries at once, matching what an agent allows itself: a fleet of
	// forgotten browser tabs must not leave a host running an unbounded
	// number of journalctls.
	maxConcurrentStreams = 4
)

// Config is everything New needs beyond the store and the fleet. Every zero
// value has a working default.
type Config struct {
	Interval time.Duration // report period; <= 0 means 10s
	// GatherTimeout bounds one interval's worth of work -- the gather script
	// and the collector calls agent.BuildReport makes from it. <= 0 means
	// twice Interval, long enough that an ordinary gather is never mistaken
	// for a stuck one.
	GatherTimeout time.Duration
	ReloadEvery   time.Duration    // how often the SSH host list is re-read; <= 0 means 1m
	DialTimeout   time.Duration    // how long a connection may take to come up; <= 0 means 15s
	Version       string           // reported as HostInfo.AgentVersion, because the hub is what collected it
	Logger        *slog.Logger     // nil means a logger that discards everything
	Clock         func() time.Time // nil means time.Now
}

// Poller holds one SSH connection per SSH host, in every organization, and
// keeps that set of connections in step with the store as hosts are added,
// removed and edited. It is one poller for the whole hub, which is why it
// reads the host list across organizations and then writes each report back
// through the organization its host belongs to.
type Poller struct {
	store *store.Store
	fleet Fleet

	interval      time.Duration
	gatherTimeout time.Duration
	reloadEvery   time.Duration
	dialTimeout   time.Duration
	version       string
	log           *slog.Logger
	now           func() time.Time
}

// New builds a Poller over st and fleet. It does nothing until Run is
// called.
func New(st *store.Store, fleet Fleet, cfg Config) *Poller {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	if cfg.GatherTimeout <= 0 {
		cfg.GatherTimeout = 2 * cfg.Interval
	}
	if cfg.ReloadEvery <= 0 {
		cfg.ReloadEvery = defaultReloadEvery
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultDialTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &Poller{
		store:         st,
		fleet:         fleet,
		interval:      cfg.Interval,
		gatherTimeout: cfg.GatherTimeout,
		reloadEvery:   cfg.ReloadEvery,
		dialTimeout:   cfg.DialTimeout,
		version:       cfg.Version,
		log:           cfg.Logger,
		now:           cfg.Clock,
	}
}

// connected is what Run remembers about one host's goroutine: how to stop
// it, the row it was started from so a later reload can tell whether
// anything that matters has changed, and done, which runHost closes on its
// way out. A refusal ends that goroutine on its own, with nothing in the
// row to show it: the pin it never got to make stays blank in this record
// the same as before it connected, so reconnects alone cannot tell a
// goroutine that is still running from one reload found already dead.
type connected struct {
	cancel context.CancelFunc
	host   model.Host
	done   <-chan struct{}
}

// alive reports whether c's goroutine is still running. c may be nil, which
// is what a host reload has never seen before answers with, exactly like
// one whose goroutine has already returned.
func (c *connected) alive() bool {
	if c == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// Run starts one goroutine per SSH host, re-reads the list every
// ReloadEvery — starting new hosts, stopping removed ones, restarting ones
// whose goroutine already returned on its own (a refusal, almost always) or
// whose address, user, port, key or pinned host key changed — and returns
// nil once ctx is done and every goroutine it started has stopped.
//
// The map is touched only from this goroutine, never from the hosts' own,
// so starting, stopping and diffing on reload needs no lock even though the
// connections run concurrently with each other and with this loop. Reading
// a connected's done channel is the one exception, and needs none either:
// a channel close is exactly the synchronization a receive like this needs.
func (p *Poller) Run(ctx context.Context) error {
	active := make(map[string]*connected)
	var wg sync.WaitGroup

	start := func(host model.Host) {
		hctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		active[host.ID] = &connected{cancel: cancel, host: host, done: done}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done)
			p.runHost(hctx, host)
		}()
	}
	stop := func(id string) {
		active[id].cancel()
		delete(active, id)
	}

	reload := func() {
		hosts, err := p.store.Across().SSHHostsAcrossOrganizations(ctx)
		if err != nil {
			p.log.Warn("sshmode: list ssh hosts failed", "error", err)
			return
		}
		seen := make(map[string]bool, len(hosts))
		for _, host := range hosts {
			seen[host.ID] = true
			running, isRunning := active[host.ID]
			switch {
			case !isRunning:
				start(host)
			case !running.alive():
				// The goroutine already returned on its own, which only
				// happens on a refusal, and refuse never touches the pinned
				// key -- only ssh-trust does, by clearing it. A key that is
				// still non-empty here is the same refusal trying again,
				// which is exactly the hot loop refuse's own doc comment
				// says this package never wants; an empty one -- or any
				// other field reconnects already tracks -- is what actually
				// earns a fresh attempt, whether or not running.host itself
				// noticed the change in time.
				if host.SSHHostKey == "" || reconnects(running.host, host) {
					stop(host.ID)
					start(host)
				}
			case reconnects(running.host, host):
				stop(host.ID)
				start(host)
			default:
				running.host = host
			}
		}
		for id := range active {
			if !seen[id] {
				stop(id)
			}
		}
	}

	reload()
	ticker := time.NewTicker(p.reloadEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			for id := range active {
				stop(id)
			}
			wg.Wait()
			return nil
		case <-ticker.C:
			reload()
		}
	}
}

// reconnects reports whether a host's row changed in a way an open
// connection cannot carry: where it is, who it connects as, or which key it
// trusts.
//
// A pin appearing where there was none is not one of them. That write is the
// poller's own, made on the connection it is already holding, and treating
// it as a change would tear down every connection one reload after it came
// up.
func reconnects(was, now model.Host) bool {
	if was.SSHAddress != now.SSHAddress || was.SSHUser != now.SSHUser ||
		was.SSHPort != now.SSHPort || was.SSHKeyPath != now.SSHKeyPath {
		return true
	}
	return was.SSHHostKey != "" && was.SSHHostKey != now.SSHHostKey
}

// refuse is what a host key that is not the pinned one costs: the host is
// marked offline, the event says so once, and this host's goroutine returns
// rather than retrying. Nothing about the machine will make it present the
// old key again — only `mach host ssh-trust` clears the pin, and the reload
// that follows starts the goroutine afresh.
//
// The offline mark is written straight to the store rather than through
// Ingest, so on its own it carries no host_offline event the way a silently
// disappeared host's does through checkOffline. host_key_changed is emitted
// for the audit trail, but it cannot double as that alert: eventPairs maps
// each resolving kind to exactly one opener, and host_online already
// resolves host_offline, so pairing it with host_key_changed too would
// silently steal that mapping instead of adding to it. Emitting host_offline
// here as well is what actually reaches alerting -- the same event
// checkOffline would have raised had this host simply gone silent instead of
// presenting an impostor key -- and the host_online a later, trusted
// reconnect reports through the ordinary Ingest path resolves it exactly as
// it would any other outage.
func (p *Poller) refuse(ctx context.Context, host model.Host) {
	p.log.Error("sshmode: host key changed, refusing to connect",
		"host", host.Name, "address", host.SSHAddress, "pinned", host.SSHHostKey)
	if err := p.store.Org(host.OrgID).SetHostOnline(ctx, host.ID, false); err != nil {
		p.log.Error("sshmode: mark host offline", "host", host.Name, "error", err)
	}
	now := p.now()
	if err := p.fleet.Emit(ctx, host.OrgID, model.Event{
		At:       now,
		HostID:   host.ID,
		Kind:     model.EventHostOffline,
		Message:  fmt.Sprintf("%s is offline: it presented an SSH host key other than the pinned one", host.Name),
		Severity: model.Critical,
	}); err != nil {
		p.log.Error("sshmode: emit host_offline", "host", host.Name, "error", err)
	}
	if err := p.fleet.Emit(ctx, host.OrgID, model.Event{
		At:     now,
		HostID: host.ID,
		Kind:   model.EventHostKeyChanged,
		Message: fmt.Sprintf("%s presented an SSH host key other than the pinned one; "+
			"not connecting until it is trusted again", host.Name),
		Severity: model.Critical,
	}); err != nil {
		p.log.Error("sshmode: emit host_key_changed", "host", host.Name, "error", err)
	}
}

// sleep waits for d or until ctx is done, and reports whether it was the
// wait that ended rather than the poller stopping.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// nextBackoff doubles up to the cap.
func nextBackoff(d time.Duration) time.Duration {
	if d *= 2; d > maxBackoff {
		return maxBackoff
	}
	return d
}
