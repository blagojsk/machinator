package sshmode

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/internal/agent"
	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/model"
)

// errDeployNeedsAgent is what an SSH host answers a deploy or rollback with.
// internal/deploy clones a repository and drives docker compose on the
// host's own filesystem, which is work an agent does locally; SSH mode has
// no process running there to do it, only a connection the hub holds open
// for monitoring and the handful of commands that fit through a session.
// Wiring deploy.Runner over that connection is the follow-up to "Discovered
// applications", not this one.
var errDeployNeedsAgent = errors.New("deploys need the agent; SSH mode carries monitoring and restarts")

// unavailableDeploy is the agent.DeployExecutor an SSH connection's
// collectors carry, so a deploy, build, rollback or task command routed to an
// SSH host fails with errDeployNeedsAgent instead of the generic "deploys not
// available" a real agent gives a host that simply has none configured.
type unavailableDeploy struct{}

func (unavailableDeploy) Deploy(context.Context, model.DeploySpec, io.Writer) (string, string, map[string]string, error) {
	return "", "", nil, errDeployNeedsAgent
}

func (unavailableDeploy) Rollback(context.Context, model.DeploySpec, io.Writer) (string, string, map[string]string, error) {
	return "", "", nil, errDeployNeedsAgent
}

func (unavailableDeploy) Build(context.Context, model.DeploySpec, io.Writer) (string, string, map[string]string, error) {
	return "", "", nil, errDeployNeedsAgent
}

func (unavailableDeploy) RunTask(context.Context, model.TaskSpec) (string, error) {
	return "", errDeployNeedsAgent
}

func (unavailableDeploy) RemoveDatabase(context.Context, string) (string, error) {
	return "", errDeployNeedsAgent
}

func (unavailableDeploy) RemoveApplication(context.Context, model.DeploySpec) (string, error) {
	return "", errDeployNeedsAgent
}

// errProxyNeedsAgent is what an SSH host answers a configure_proxy command
// with. internal/proxy runs `docker` on the host's own filesystem to bring
// up and reload the Caddy container, which is work an agent does locally;
// SSH mode has no process running there to do it, only a connection the hub
// holds open for monitoring and the handful of commands that fit through a
// session.
var errProxyNeedsAgent = errors.New("the proxy needs the agent; SSH mode carries monitoring and restarts")

// unavailableProxy is the agent.ProxyConfigurer an SSH connection's
// collectors carry, so a configure_proxy command routed to an SSH host
// fails with errProxyNeedsAgent instead of the generic "proxy not
// available" a real agent gives a host that simply has none configured.
type unavailableProxy struct{}

func (unavailableProxy) Configure(context.Context, model.ProxySpec) (string, string, error) {
	return "", "", errProxyNeedsAgent
}

// errBackupNeedsAgent is what an SSH host answers a backup or restore with.
// internal/backup runs an engine's own dump and restore tools against the
// database's container and, for a restore, a scratch container beside it --
// work an agent does locally; SSH mode has no process running there to do
// it, only a connection the hub holds open for monitoring and the handful
// of commands that fit through a session.
var errBackupNeedsAgent = errors.New("backups need the agent; SSH mode carries monitoring and restarts")

// unavailableBackup is the agent.BackupExecutor an SSH connection's
// collectors carry, so a backup or restore command routed to an SSH host
// fails with errBackupNeedsAgent instead of the generic "backups not
// available" a real agent gives a host that simply has none configured.
type unavailableBackup struct{}

func (unavailableBackup) Backup(context.Context, model.BackupSpec) (string, int64, error) {
	return "", 0, errBackupNeedsAgent
}

func (unavailableBackup) Save(context.Context, model.BackupSpec) (string, error) {
	return "", errBackupNeedsAgent
}

func (unavailableBackup) Restore(context.Context, model.BackupSpec) (string, error) {
	return "", errBackupNeedsAgent
}

// remote is one SSH connection seen as the three collectors internal/agent
// reads a report from. It exists because collect.Host keeps its CPU-jiffie
// baseline between calls and is therefore built once per connection: what
// changes every interval is the snapshot underneath it, not the collector
// on top.
type remote struct {
	client *ssh.Client
	proc   *swapFS
	etc    *swapFS

	// engines is built once with the connection, like the host collector, because it keeps the targets the hub
	// configured and the counters it read last cycle.
	engines *collect.Engines

	mu    sync.RWMutex // guards facts, replaced whole by refresh
	facts facts
}

// newRemote builds the collectors for one connection. Nothing has been
// gathered yet, so every read reports absence until the first refresh.
func newRemote(cl *ssh.Client) *remote {
	r := &remote{client: cl, proc: &swapFS{}, etc: &swapFS{}}
	r.engines = collect.NewEngines(r.dialDocker, r.dialTCP)
	return r
}

// dialDocker opens the daemon's socket through direct-streamlocal, so it is reached without a port being opened
// anywhere: the stream is one more channel on the connection the hub already made. Bounded by ctx through
// boundedOpen for the same reason a session is: Dial blocks on the channel-open request with no deadline of its
// own.
func (r *remote) dialDocker(ctx context.Context) (net.Conn, error) {
	return boundedOpen(ctx, func() (net.Conn, error) {
		return r.client.Dial("unix", dockerSocket)
	})
}

// dialTCP opens an address as the host sees it, through a direct-tcpip channel on the same connection, bounded the
// same way. Nothing listens on the hub for it.
func (r *remote) dialTCP(ctx context.Context, network, address string) (net.Conn, error) {
	return boundedOpen(ctx, func() (net.Conn, error) {
		return r.client.Dial(network, address)
	})
}

// refresh runs one gather and swaps what the collectors read. Its error is
// the connection's, not the host's: a machine with no systemd and no Docker
// still gathers.
func (r *remote) refresh(ctx context.Context) error {
	snap, err := gather(ctx, r.client)
	if err != nil {
		return err
	}
	r.proc.swap(snap.proc)
	r.etc.swap(snap.etc)
	r.mu.Lock()
	r.facts = snap.facts
	r.mu.Unlock()
	return nil
}

// Hostname is the remote host's own name, from `uname -n`.
func (r *remote) Hostname() string { return r.fact(func(f facts) string { return f.hostname }) }

// Kernel is the remote host's kernel release, from `uname -r`.
func (r *remote) Kernel() string { return r.fact(func(f facts) string { return f.kernel }) }

// Arch is the remote host's architecture as a GOARCH name.
func (r *remote) Arch() string { return r.fact(func(f facts) string { return f.arch }) }

// CPUs is how many CPUs the remote host's /proc/stat accounts for.
func (r *remote) CPUs() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.facts.cpus
}

// Usage answers from the last `df` rather than from statfs: the filesystem
// is on the other side of the connection, and nothing on the hub could stat
// it. A path df did not name is not measurable, which leaves the mount out
// of the report exactly as an unstattable one does locally.
func (r *remote) Usage(path string) (total, used uint64, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	space, ok := r.facts.usage[path]
	return space.total, space.used, ok
}

func (r *remote) fact(pick func(facts) string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return pick(r.facts)
}

// collectors is what internal/agent builds a report from and runs a command
// against, wired to this connection. It is the same three collectors an
// agent has on the host itself; only what they read through differs.
//
// streams is where a streaming command's output goes, and may be nil, which
// is what a caller building a report rather than running a command passes.
// Unlike an agent's, it is not an HTTP request back to the hub: the hub is
// already here, so a chunk goes straight into its broker.
func (r *remote) collectors(streams agent.StreamOpener) agent.Collectors {
	return agent.Collectors{
		Streams: streams,
		Host:    collect.NewHost(r.proc, r.etc, "/", r),
		Systemd: systemdCollector{collect.NewSystemd(runner{client: r.client})},
		Docker:  dockerCollector{collect.NewDocker(r.dialDocker)},
		Engines: r.engines,
		Deploy:  unavailableDeploy{},
		Proxy:   unavailableProxy{},
		Backup:  unavailableBackup{},
	}
}

// The two adapters below narrow collect's own Logs signature to the plain
// strings internal/agent names, which internal/cli does identically for the
// agent's local collectors: the agent package deliberately does not import
// internal/collect, so whoever wires the two together bridges the one
// difference.
type systemdCollector struct{ *collect.Systemd }

func (s systemdCollector) Logs(ctx context.Context, unit string, lines int, since, match string) (string, error) {
	return s.Systemd.Logs(ctx, unit, lines, collect.LogOptions{Since: since, Match: match})
}

func (s systemdCollector) Tail(ctx context.Context, unit string, lines int, since, match string, w io.Writer) error {
	return s.Systemd.Tail(ctx, unit, lines, collect.LogOptions{Since: since, Match: match}, w)
}

type dockerCollector struct{ *collect.Docker }

func (d dockerCollector) Logs(ctx context.Context, nameOrID string, lines int, since, match string) (string, error) {
	return d.Docker.Logs(ctx, nameOrID, lines, collect.LogOptions{Since: since, Match: match})
}

func (d dockerCollector) Tail(ctx context.Context, nameOrID string, lines int, since, match string, w io.Writer) error {
	return d.Docker.Tail(ctx, nameOrID, lines, collect.LogOptions{Since: since, Match: match}, w)
}

// swapFS is the filesystem a collector holds for the life of a connection,
// pointing at whichever snapshot the last gather produced. Every method
// forwards; the pointer is atomic because the gather that replaces it runs
// on the report goroutine while a command executing on another may be
// reading through it.
type swapFS struct {
	current atomic.Pointer[memFS]
}

var (
	_ fs.ReadFileFS = (*swapFS)(nil)
	_ fs.ReadDirFS  = (*swapFS)(nil)
	_ fs.StatFS     = (*swapFS)(nil)
	_ fs.ReadLinkFS = (*swapFS)(nil)
)

func (s *swapFS) swap(next *memFS) { s.current.Store(next) }

// at is the snapshot to answer from, or an empty one before the first
// gather: a collector that reads too early finds nothing, which is the same
// absence every other unreadable root reports.
func (s *swapFS) at() *memFS {
	if current := s.current.Load(); current != nil {
		return current
	}
	return newMemFS(nil, nil)
}

func (s *swapFS) Open(name string) (fs.File, error)          { return s.at().Open(name) }
func (s *swapFS) ReadFile(name string) ([]byte, error)       { return s.at().ReadFile(name) }
func (s *swapFS) ReadDir(name string) ([]fs.DirEntry, error) { return s.at().ReadDir(name) }
func (s *swapFS) Stat(name string) (fs.FileInfo, error)      { return s.at().Stat(name) }
func (s *swapFS) ReadLink(name string) (string, error)       { return s.at().ReadLink(name) }
func (s *swapFS) Lstat(name string) (fs.FileInfo, error)     { return s.at().Lstat(name) }
