package sshmode

import (
	"context"
	"io"
	"io/fs"
	"net"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/v2/internal/agent"
	"github.com/blagojsk/machinator/v2/internal/collect"
)

// remote is one SSH connection seen as the three collectors internal/agent
// reads a report from. It exists because collect.Host keeps its CPU-jiffie
// baseline between calls and is therefore built once per connection: what
// changes every interval is the snapshot underneath it, not the collector
// on top.
type remote struct {
	client *ssh.Client
	proc   *swapFS
	etc    *swapFS

	mu    sync.RWMutex // guards facts, replaced whole by refresh
	facts facts
}

// newRemote builds the collectors for one connection. Nothing has been
// gathered yet, so every read reports absence until the first refresh.
func newRemote(cl *ssh.Client) *remote {
	return &remote{client: cl, proc: &swapFS{}, etc: &swapFS{}}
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
