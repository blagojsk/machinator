package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// A stream is one live channel from a host to whoever is watching it: a unit
// or container log being followed, or a deploy's build log arriving as it is
// written. It is the one streaming primitive in machinator, and both ends of
// it are the same in either direction a host is reached.
//
// The host never opens a port. An agent posts the stream to the hub as one
// chunked request that stays open for as long as the stream lasts; an SSH
// host has no process to do that, so the poller writes into the same place
// directly. Either way each chunk is fanned out through the subscriber
// broker the dashboard already reads, so a stream is not a second delivery
// mechanism — it is one more kind of [Update].
//
// A stream ends when the last watcher goes away, when nobody ever watched
// it, when the maximum duration passes, or when the host is done. Whichever
// it is, the writer learns of it through a failed write and stops the tail
// producing it, and the command that started it posts the single result
// every command owes: how much it sent, and why it stopped.

// ErrStreamEnded is returned by [Service.WriteStream] for a stream that is
// over. It is the signal a tail stops on, not a failure to report.
var ErrStreamEnded = errors.New("the stream has ended")

// streamEndedByWatchers is the reason a stream ends when the last watcher
// lets go of it — the page closing, in every case that reaches a person. It is
// a constant because a terminal reads it back: that ending is somebody
// deliberately closing a session, and every other one is the host or the hub
// ending it.
const streamEndedByWatchers = "nobody is watching any more"

// Stream lifetime, in one place.
const (
	// defaultStreamMax is how long a stream may last before the hub ends it
	// whatever is still watching. A tail nobody remembers opening should not
	// hold a journalctl on a host forever.
	defaultStreamMax = 30 * time.Minute
	// streamReadSize is how much of a host's request body is taken at once.
	// A tail arrives a line at a time and a read returns whatever has
	// landed, so this is a ceiling on one chunk and never a batch to fill.
	streamReadSize = 8 << 10
	// maxStreamBacklog bounds what a stream holds for its first watcher. It is
	// a shell's opening prompt, not a log: anything past this is a session
	// producing output nobody has come for, which the start grace ends anyway.
	maxStreamBacklog = 8 << 10
)

// streamStartGrace is how long a stream waits for its first watcher. It
// exists because a stream is created before the request that watches it
// arrives: the caller is told the id first and connects a moment later, and
// a stream nobody ever comes for ends here rather than running to the
// maximum with nowhere to send anything.
//
// A variable rather than a Config field, like the agent's own failure-path
// timing: it is not something a deployment should ever need to set, and a
// test that wants to see the grace expire should not wait half a minute for
// it. [New] reads it once, into the service, so a test changing it races
// nothing that is already running.
var streamStartGrace = 30 * time.Second

// streamOptions is what differs between the kinds of stream the hub opens.
// The zero value is a tail's: it ends with its watchers, lasts no longer than
// the hub's own configured maximum, and carries what the host wrote unchanged.
type streamOptions struct {
	// deploymentID is set only for a deploy's build log, which is what makes
	// that stream outlive its watchers -- see liveStream.endsWithWatchers.
	deploymentID string
	// max overrides the hub's own configured maximum for this one stream; 0
	// means use it. A terminal's stream sets it, because a session's length is
	// the terminal's own limits to decide and not MACHINATOR_HUB_STREAM_MAX's.
	max time.Duration
	// terminal marks a terminal's stream, which differs from a log's in two
	// ways. The escape sequences a pty writes are stripped on the way out,
	// because the page showing them is a scrolling pane that cannot act on
	// one. And whatever arrives before the first watcher is held rather than
	// dropped: the shell prints its prompt within a moment of the command
	// reaching the host, which is before the page that asked for it has
	// finished opening the connection it watches on.
	terminal bool
	// scope is what reading the stream needs: "" for the organization, everyProject, or one project id.
	scope string
}

// liveStream is one open stream. Everything about it lives in this process's
// memory, exactly as the command broker does: a stream is only meaningful
// while somebody is watching it, and that watcher does not survive a hub
// restart either.
type liveStream struct {
	id     string
	orgID  string
	hostID string
	// deploymentID is set when the stream carries a deploy's build log, and
	// is what lets a deployment being read say where its log is arriving.
	deploymentID string
	// scope is the reach reading the stream needs, recorded where it was opened.
	scope string
	// max is how long this stream may last, and escapes is the filter its
	// chunks pass through on the way out -- nil unless the stream is a
	// terminal's. The filter carries state between chunks, because a chunk
	// boundary lands in the middle of an escape sequence often enough to
	// matter, and is only ever touched under streamMu.
	max     time.Duration
	escapes *escapeFilter
	// holdEarly is whether what the host writes is still being kept for the
	// first watcher rather than published, and backlog is what has been kept.
	// Both are a terminal's; a log's chunk is published to whoever is there
	// and dropped when nobody is.
	holdEarly bool
	backlog   []byte
	// reason is what ended this stream, written before ended is closed so a
	// terminal waiting on it can record the same thing in its own event
	// rather than guess.
	reason string
	// personsOnly refuses a token this stream altogether -- a terminal's, for
	// the reason the terminal itself refuses one: what somebody typed into a
	// shell and what it printed back is not something a credential reads over
	// their shoulder, and a watcher also keeps the session alive.
	personsOnly bool
	// endsWithWatchers separates a tail from a build log. A tail exists for
	// whoever is reading it and costs a journalctl on the host, so it ends
	// with the last watcher and never starts without one. A build log is
	// being produced whether or not anybody is watching -- the deploy runs
	// regardless -- so its stream stays open for the deploy's own length,
	// and somebody opening the page halfway through still sees the rest.
	endsWithWatchers bool

	watchers int
	watched  bool // whether anyone has ever attached, which decides the start grace
	ended    chan struct{}
}

// StreamChunk is one piece of a stream on its way to whoever is watching:
// the bytes a host just produced, or the notice that the stream is over.
type StreamChunk struct {
	ID   string
	Data string
	// End marks the last chunk of a stream. Reason says what ended it, in
	// the words a person reads at the bottom of a log.
	End    bool
	Reason string
}

// StreamWatch is one watcher's view of a live stream: the organization's
// update feed to read chunks off, and the stream's own end, which arrives
// there too but is also a channel of its own so a watcher whose buffer
// overflowed still learns the stream is over.
type StreamWatch struct {
	svc     *Service
	id      string
	updates <-chan Update
	ended   <-chan struct{}
	release func()
	once    sync.Once
}

// ID is the stream being watched.
func (w *StreamWatch) ID() string { return w.id }

// Updates is the organization's feed. Every kind of update arrives on it;
// a watcher keeps the stream chunks whose ID is its own and ignores the rest.
func (w *StreamWatch) Updates() <-chan Update { return w.updates }

// Ended is closed when the stream is over.
func (w *StreamWatch) Ended() <-chan struct{} { return w.ended }

// Close gives up this watch. The stream ends with it when it was the last
// one: a tail exists for its watchers, and there is nothing to keep a host
// producing for nobody.
func (w *StreamWatch) Close() {
	w.once.Do(func() {
		w.release()
		w.svc.releaseStream(w.id)
	})
}

// newStream registers a stream for a host and starts the goroutine that
// bounds how long it may last.
func (s *Service) newStream(orgID, hostID string, opts streamOptions) string {
	st := &liveStream{
		id:               commandID(),
		orgID:            orgID,
		hostID:           hostID,
		deploymentID:     opts.deploymentID,
		scope:            opts.scope,
		max:              opts.max,
		endsWithWatchers: opts.deploymentID == "",
		ended:            make(chan struct{}),
	}
	if st.max <= 0 {
		st.max = s.streamMax
	}
	if opts.terminal {
		st.escapes = &escapeFilter{}
		st.holdEarly = true
		st.personsOnly = true
	}
	s.streamMu.Lock()
	s.streams[st.id] = st
	if st.deploymentID != "" {
		s.deployStreams[st.deploymentID] = st.id
	}
	s.streamMu.Unlock()
	go s.boundStream(st)
	return st.id
}

// boundStream ends a stream that nobody ever came to watch, and one that has
// run for as long as a stream is allowed to.
func (s *Service) boundStream(st *liveStream) {
	max := time.NewTimer(st.max)
	defer max.Stop()

	// Nil once it has fired, and nil from the start for a stream that does
	// not end with its watchers: a select on a nil channel never proceeds,
	// which is how the grace is checked at most once and the loop then waits
	// only on the two ends that remain.
	var graceC <-chan time.Time
	if st.endsWithWatchers {
		grace := time.NewTimer(s.streamGrace)
		defer grace.Stop()
		graceC = grace.C
	}
	for {
		select {
		case <-st.ended:
			return
		case <-graceC:
			graceC = nil
			if !s.streamWatched(st.id) {
				s.EndStream(st.id, "nobody watched it")
				return
			}
		case <-max.C:
			s.EndStream(st.id, "it reached the maximum stream duration")
			return
		}
	}
}

// streamWatched reports whether anyone has ever attached to the stream. A
// stream that has already ended counts as watched: there is nothing left for
// the start grace to decide about it.
func (s *Service) streamWatched(id string) bool {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streams[id]
	return st == nil || st.watched
}

// WriteStream publishes one chunk to everybody watching the stream. It
// answers [ErrStreamEnded] once the stream is over, which is what tells the
// host's own tail to stop producing. Writing nothing publishes nothing and
// answers the same way, which is what makes it a liveness probe.
//
// It is exported for SSH mode, whose poller writes the stream itself rather
// than receiving it over a request.
func (s *Service) WriteStream(id string, data []byte) error {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streams[id]
	if st == nil {
		return fmt.Errorf("stream %q: %w", id, ErrStreamEnded)
	}
	// An empty write is how a host asks whether anyone is still there: a
	// tail of a quiet unit produces nothing for minutes, and it would learn
	// of the stream's end only when it finally had a line to fail on.
	if len(data) == 0 {
		return nil
	}
	// A terminal's chunks are filtered here rather than by whatever is
	// watching: every watcher would otherwise need the same state machine, and
	// one of them is a page with no build step to put it in.
	if st.escapes != nil {
		data = st.escapes.filter(data)
		if len(data) == 0 {
			return nil
		}
	}
	// Kept for the first watcher, in order, and never an error: the host is
	// writing into a session somebody asked for a moment ago, and the prompt
	// it prints is the one thing they are waiting to see.
	if st.holdEarly {
		if room := maxStreamBacklog - len(st.backlog); room > 0 {
			if len(data) > room {
				data = data[:room]
			}
			st.backlog = append(st.backlog, data...)
		}
		return nil
	}
	// Published under the same lock the registry is read through, so a chunk
	// can never reach a watcher after the end frame it was racing. publish
	// takes the subscriber broker's own lock and never this one, so the two
	// only ever nest in this order.
	s.publish(st.orgID, Update{Stream: &StreamChunk{ID: id, Data: string(data)}})
	return nil
}

// EndStream ends a stream, telling its watchers why. Ending one that has
// already ended, or one nothing knows about, does nothing at all: several
// things race to end a stream and none of them is wrong.
//
// It is exported for the same reason WriteStream is.
func (s *Service) EndStream(id, reason string) {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	s.endStreamLocked(id, reason)
}

// endStreamLocked is EndStream with s.streamMu already held.
func (s *Service) endStreamLocked(id, reason string) {
	st := s.streams[id]
	if st == nil {
		return
	}
	delete(s.streams, id)
	if st.deploymentID != "" {
		delete(s.deployStreams, st.deploymentID)
	}
	st.reason = reason
	close(st.ended)
	s.publish(st.orgID, Update{Stream: &StreamChunk{ID: id, End: true, Reason: reason}})
	s.log.Debug("hub: stream ended", "stream", id, "host", st.hostID, "reason", reason)
}

// WatchStream attaches to a live stream in the principal's own organization.
// A stream in another organization, one that has ended, and a terminal's asked
// for by a token are all [store.ErrNotFound]: a caller cannot learn from this
// that it exists.
func (s *Service) WatchStream(p model.Principal, id string) (*StreamWatch, error) {
	s.streamMu.Lock()
	st := s.streams[id]
	if st == nil || st.orgID != p.OrgID || (st.personsOnly && p.User == nil) || !mayReadScope(p, st.scope, st.personsOnly) {
		s.streamMu.Unlock()
		return nil, fmt.Errorf("stream %q: %w", id, store.ErrNotFound)
	}
	st.watchers++
	st.watched = true
	ended := st.ended
	// Read before subscribing and acted on after: while it is still true the
	// host's writes are being kept rather than published, so nothing can reach
	// this watcher ahead of what is already waiting for it.
	holding := st.holdEarly
	s.streamMu.Unlock()

	updates, release := s.Subscribe(p.OrgID)
	if holding {
		s.streamMu.Lock()
		// Still registered, or the stream ended while this watcher was
		// attaching: publishing then would put a chunk after the end frame,
		// which is the one ordering this file guarantees.
		if s.streams[id] == st {
			backlog := st.backlog
			st.backlog = nil
			st.holdEarly = false
			if len(backlog) > 0 {
				s.publish(st.orgID, Update{Stream: &StreamChunk{ID: id, Data: string(backlog)}})
			}
		}
		s.streamMu.Unlock()
	}
	return &StreamWatch{svc: s, id: id, updates: updates, ended: ended, release: release}, nil
}

// releaseStream gives one watcher back. The stream ends with the last of
// them: a tail exists for whoever is reading it.
func (s *Service) releaseStream(id string) {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streams[id]
	if st == nil {
		return
	}
	st.watchers--
	if st.watchers <= 0 && st.endsWithWatchers {
		s.endStreamLocked(id, streamEndedByWatchers)
	}
}

// ReceiveStream reads a host's stream request body and publishes it, chunk
// by chunk as it arrives, until the body ends, the stream ends, or the
// request is cancelled. A stream id that is not this host's own, in this
// host's own organization, is [store.ErrNotFound].
//
// It never buffers: a read returns whatever the host has sent, and that is
// what is published. Holding a line back for a fuller buffer would defeat
// the whole point of the stream.
func (s *Service) ReceiveStream(ctx context.Context, host model.Host, id string, body io.Reader) error {
	s.streamMu.Lock()
	st := s.streams[id]
	unknown := st == nil || st.orgID != host.OrgID || st.hostID != host.ID
	var ended <-chan struct{}
	if !unknown {
		ended = st.ended
	}
	s.streamMu.Unlock()
	if unknown {
		return fmt.Errorf("stream %q: %w", id, store.ErrNotFound)
	}

	// The read has to be on a goroutine of its own: Read blocks until the
	// host sends something, and this call also has to return the moment the
	// stream ends, which is what makes the host's next write fail and its
	// tail stop. The goroutine unblocks when the handler's own body is
	// closed on the way out.
	type chunk struct {
		data []byte
		err  error
	}
	done := make(chan struct{})
	defer close(done)
	reads := make(chan chunk)
	go func() {
		buf := make([]byte, streamReadSize)
		for {
			n, err := body.Read(buf)
			if n > 0 {
				data := make([]byte, n)
				copy(data, buf[:n])
				select {
				case reads <- chunk{data: data}:
				case <-done:
					return
				}
			}
			if err != nil {
				select {
				case reads <- chunk{err: err}:
				case <-done:
				}
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			s.EndStream(id, "the host's connection went away")
			return nil
		case <-ended:
			return nil
		case c := <-reads:
			if len(c.data) > 0 {
				if err := s.WriteStream(id, c.data); err != nil {
					return nil // the stream ended while this chunk was in flight
				}
			}
			if c.err != nil {
				s.EndStream(id, "the host finished streaming")
				return nil
			}
		}
	}
}

// TailUnitLogs starts following a unit's journal on a host and returns the
// id of the stream it will arrive on. It does not wait for the host: the
// caller is answered with somewhere to watch, and the first line turns up
// there once the agent has taken the command.
//
// Reading logs changes nothing, so it leaves no action event behind, exactly
// as [Service.UnitLogs] does not.
func (s *Service) TailUnitLogs(ctx context.Context, p model.Principal, host model.Host, unit string, q LogQuery) (string, error) {
	return s.tail(ctx, p, host, model.StreamUnitLogs, unit, q)
}

// TailContainerLogs is TailUnitLogs for a container's output.
func (s *Service) TailContainerLogs(ctx context.Context, p model.Principal, host model.Host, container string, q LogQuery) (string, error) {
	return s.tail(ctx, p, host, model.StreamContainerLogs, container, q)
}

// tail validates the request, opens the stream and queues the command that
// will fill it. The host is checked first, for the same reason runCommand
// checks it: a host that is not polling would leave the caller watching a
// stream nothing was ever going to write to.
func (s *Service) tail(ctx context.Context, p model.Principal, host model.Host,
	kind model.CommandKind, target string, q LogQuery) (string, error) {
	scope := ""
	if kind == model.StreamContainerLogs {
		var err error
		if scope, err = s.containerReach(ctx, p, host, target, false); err != nil {
			return "", err
		}
	}
	if !host.Online {
		return "", fmt.Errorf("%w: %s is not reporting", ErrHostUnreachable, host.Name)
	}
	lines := q.Lines
	if lines <= 0 {
		lines = defaultLogLines
	}
	if q.Since != "" {
		if _, err := ParseSince(q.Since, s.now()); err != nil {
			return "", fmt.Errorf("%w: %v", ErrInvalidSince, err)
		}
	}
	match := q.Match
	if len(match) > maxMatchSize {
		match = match[:maxMatchSize]
	}
	cmd, err := s.newCommand(kind, target, lines, q.Since, match)
	if err != nil {
		return "", err
	}
	// The organization is the principal's, never the path's -- the host was
	// resolved through the same principal, so the two agree by construction.
	cmd.StreamID = s.newStream(p.OrgID, host.ID, streamOptions{scope: scope})
	if err := s.queueOnly(host.ID, cmd); err != nil {
		return "", err
	}
	return cmd.StreamID, nil
}

// streamEnding is the channel that closes when the stream is over together
// with a func that says why, or nil for a stream this hub does not hold. A
// terminal waits on it: its stream is what the page watching it holds open, so
// the stream ending is the session ending, and what ended the stream is what
// the session's own event has to record.
func (s *Service) streamEnding(id string) (<-chan struct{}, func() string) {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	st := s.streams[id]
	if st == nil {
		return nil, nil
	}
	return st.ended, func() string {
		s.streamMu.Lock()
		defer s.streamMu.Unlock()
		return st.reason
	}
}

// streamForDeployment is where a deployment's build log is arriving, or ""
// when it is not arriving anywhere: the deploy has finished, or it is
// running on a different hub process from this one.
func (s *Service) streamForDeployment(deploymentID string) string {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	return s.deployStreams[deploymentID]
}
