package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// maxCommandWait caps what a long-poll may ask for. The agent asks for 25
// seconds; anything longer than this is a request holding a connection open for
// no reason, and a proxy in front of the hub would drop it anyway.
const maxCommandWait = 30 * time.Second

// hostQueue is one host's side of the broker: what is waiting to be collected,
// how a parked poller is woken, and where each command's result is delivered.
//
// All of it is in memory on purpose. A command is only meaningful while the
// caller that issued it is still waiting for the answer, and that caller does
// not survive a hub restart either.
type hostQueue struct {
	pending []model.Command
	// wake is never sent on, only closed and replaced. Closing is a broadcast:
	// every poller parked on this channel wakes, which matters because an agent
	// that restarted may have left a stale poll open behind the new one.
	wake    chan struct{}
	results map[string]chan model.CommandResult
}

// queue returns the host's queue, creating it on first use. The caller must
// hold s.mu.
func (s *Service) queue(hostID string) *hostQueue {
	q := s.hosts[hostID]
	if q == nil {
		q = &hostQueue{
			wake:    make(chan struct{}),
			results: make(map[string]chan model.CommandResult),
		}
		s.hosts[hostID] = q
	}
	return q
}

// WaitCommands hands an agent whatever is queued for it. When the queue is
// empty it parks until a command is queued or wait elapses, whichever comes
// first; wait is capped at 30 seconds. A poll that timed out returns an empty
// slice and no error, which is the ordinary case and not a failure. So does one
// that finds the hub stopping: the agent polls the next hub instead.
func (s *Service) WaitCommands(ctx context.Context, hostID string, wait time.Duration) ([]model.Command, error) {
	cmds, wake := s.drainOrWake(hostID)
	if len(cmds) > 0 {
		return cmds, nil
	}
	if wait <= 0 {
		return []model.Command{}, nil
	}
	if wait > maxCommandWait {
		wait = maxCommandWait
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-wake:
		// Possibly empty: several pollers wake together and the first one to
		// take the lock takes the command. An empty answer sends the agent
		// straight back into its next poll, which is what it wanted anyway.
		return s.drain(hostID), nil
	case <-s.stopping:
		return s.drain(hostID), nil
	case <-timer.C:
		return []model.Command{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// streamEndedByStop is why a stream ended that was live when the hub was told to stop.
const streamEndedByStop = "the hub is stopping"

// Stop ends every live stream and every request that only waits for something to happen, now and from here on. The
// hub calls it once it has stopped its own loops, which would otherwise poll without a pause.
func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		s.streamMu.Lock()
		for id := range s.streams {
			s.endStreamLocked(id, streamEndedByStop)
		}
		s.streamMu.Unlock()
		close(s.stopping)
	})
}

// Stopping is closed once Stop was called.
func (s *Service) Stopping() <-chan struct{} { return s.stopping }

// drainOrWake takes everything queued for a host and, in the same lock, the
// channel the next enqueue will close.
//
// The two have to come from one lock. A poller that read the queue and then
// took the channel would leave a gap an enqueue fits into: it closes the
// channel the poller has not taken yet and puts the next one in its place, so
// the poller parks on a channel that will not be closed again until some later
// command, and sleeps through the one already sitting in the queue behind it.
func (s *Service) drainOrWake(hostID string) ([]model.Command, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queue(hostID)
	if len(q.pending) == 0 {
		return []model.Command{}, q.wake
	}
	pending := q.pending
	q.pending = nil
	return pending, q.wake
}

// drain takes everything queued for a host and returns it, always as a non-nil
// slice: it is encoded straight into the agent's response, where an empty list
// is [] and never null.
func (s *Service) drain(hostID string) []model.Command {
	cmds, _ := s.drainOrWake(hostID)
	return cmds
}

// CompleteCommand delivers a result to whoever is waiting for it. An id nobody
// is waiting for is not an error: the caller may have given up on it seconds
// ago, and the agent posts its one result regardless.
func (s *Service) CompleteCommand(ctx context.Context, hostID string, res model.CommandResult) error {
	// A terminal is the one command whose refusal nobody is waiting for and
	// somebody is watching: it ends the session here, before the ordinary
	// delivery below, which finds nothing for it either way.
	s.endRefusedTerminal(ctx, res)
	s.mu.Lock()
	var ch chan model.CommandResult
	if q := s.hosts[hostID]; q != nil {
		ch = q.results[res.ID]
		delete(q.results, res.ID)
	}
	s.mu.Unlock()
	if ch == nil {
		s.log.Debug("hub: result for an unknown command", "host", hostID, "command", res.ID)
		return nil
	}
	// Buffered by one, so this never blocks even though the waiter is gone by
	// the time a slow agent answers.
	ch <- res
	return nil
}

// enqueue registers where cmd's result will be delivered, adds it to the host's
// queue and wakes every parked poller. The returned channel receives exactly
// one result, or nothing at all if the agent never answers.
func (s *Service) enqueue(hostID string, cmd model.Command) <-chan model.CommandResult {
	ch := make(chan model.CommandResult, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queue(hostID)
	q.results[cmd.ID] = ch
	s.queueLocked(q, cmd)
	return ch
}

// queueOnly adds cmd to the host's queue and wakes every parked poller,
// registering nowhere for its result. It is how a streaming command is sent:
// its result says how the stream ended, which is minutes after whoever
// started it was answered with the stream's own id, so there is nobody left
// to deliver it to. CompleteCommand already treats a result nobody waits for
// as ordinary.
func (s *Service) queueOnly(hostID string, cmd model.Command) error {
	if !cmd.Kind.ReadOnly() {
		return ErrMonitorOnly
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueLocked(s.queue(hostID), cmd)
	return nil
}

// queueLocked adds cmd to a host's queue and wakes every parked poller. The
// caller holds s.mu, which is what makes the append and the wake one step:
// a poller that woke between them would find nothing and park again on the
// channel this replaces.
func (s *Service) queueLocked(q *hostQueue, cmd model.Command) {
	q.pending = append(q.pending, cmd)
	close(q.wake)
	q.wake = make(chan struct{})
}

// withdraw drops the result channel of a command nobody is waiting for any more, so a host whose agent went away
// does not accumulate one per attempt, and takes the command back out of the host's queue when no agent has
// collected it yet. It reports whether it did: a command an agent already took cannot be called back.
func (s *Service) withdraw(hostID, commandID string) (withdrawn bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.hosts[hostID]
	if q == nil {
		return false
	}
	delete(q.results, commandID)
	for i, c := range q.pending {
		if c.ID == commandID {
			q.pending = append(q.pending[:i:i], q.pending[i+1:]...)
			return true
		}
	}
	return false
}

// errCallerLeft marks a command that was queued and whose caller went away before the answer.
var errCallerLeft = errors.New("caller left after the command was queued")

// errWithdrawn is joined to ErrCommandTimeout and errCallerLeft when the command was taken back out of the queue
// before any agent collected it: it will never run. Without it the agent may still run the command.
var errWithdrawn = errors.New("withdrawn before any agent took it")

// runCommand queues cmd for host and waits for the agent to answer. When the wait ends without an answer, the
// command is withdrawn from the queue if no agent has taken it, so an agent that comes back does not run what
// nobody is waiting for; the error then also matches errWithdrawn. Its errors are stored where members read them,
// so none may carry a cause.
//
// The unreachable check comes first and reads the host record the caller
// resolved a moment ago: a host that is not polling would take the command and
// never run it, and the caller would learn that only from the timeout.
func (s *Service) runCommand(ctx context.Context, host model.Host, cmd model.Command, timeout time.Duration) (model.CommandResult, error) {
	if !cmd.Kind.ReadOnly() {
		return model.CommandResult{}, ErrMonitorOnly
	}
	if !host.Online {
		return model.CommandResult{}, fmt.Errorf("%w: %s is not reporting", ErrHostUnreachable, host.Name)
	}
	ch := s.enqueue(host.ID, cmd)

	// A timer rather than time.After: this select is left three ways, and two
	// of them would leave an After channel alive until it fired.
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res, nil
	case <-timer.C:
		err := fmt.Errorf("%w: %s on %s", ErrCommandTimeout, cmd.Kind, host.Name)
		if s.withdraw(host.ID, cmd.ID) {
			err = fmt.Errorf("%w: %w", err, errWithdrawn)
		}
		return model.CommandResult{}, err
	case <-ctx.Done():
		err := fmt.Errorf("%w: %w", errCallerLeft, ctx.Err())
		if s.withdraw(host.ID, cmd.ID) {
			err = fmt.Errorf("%w: %w", err, errWithdrawn)
		}
		return model.CommandResult{}, err
	}
}

// newCommand validates the target and stamps the command. A name that fails
// model.ValidName is rejected here, before anything is queued, so the string
// never reaches a host at all. since and match are the log kinds' own
// options. Every other kind is refused, here and again where a command is queued.
func (s *Service) newCommand(kind model.CommandKind, target string, lines int, since, match string) (model.Command, error) {
	if !kind.ReadOnly() {
		return model.Command{}, ErrMonitorOnly
	}
	if !model.ValidName(target) {
		return model.Command{}, fmt.Errorf("%w: %q", model.ErrInvalidName, target)
	}
	return model.Command{
		ID:       commandID(),
		Kind:     kind,
		Target:   target,
		Lines:    lines,
		Since:    since,
		Match:    match,
		IssuedAt: s.now(),
	}, nil
}

// newSelfUpdateCommand validates version and stamps a self_update command. A
// version that fails model.ValidVersion is rejected here, before anything is
// queued, the same way newCommand rejects an invalid unit or container name
// -- an agent has no way to answer a request it cannot even parse -- but
// against model.ValidVersion rather than model.ValidName, since a version
// like "v0.3.1" is not a unit or a container name and a caller reading the
// error should not have to guess which check refused it.
func (s *Service) newSelfUpdateCommand(version string) (model.Command, error) {
	if err := refuseAct(); err != nil {
		return model.Command{}, err
	}
	if !model.ValidVersion(version) {
		return model.Command{}, fmt.Errorf("%w: %q", model.ErrInvalidVersion, version)
	}
	return model.Command{
		ID:       commandID(),
		Kind:     model.SelfUpdate,
		Target:   version,
		IssuedAt: s.now(),
	}, nil
}

// commandID returns 16 hex characters of randomness. It identifies a result on
// the way back and nothing else — it is not a secret, but a counter would
// collide across a hub restart while a command was still in flight.
func commandID() string {
	var b [8]byte
	// Since Go 1.24 crypto/rand.Read cannot fail: it panics rather than return
	// an error, so there is no error to handle here.
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
