package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// A terminal is a shell on a host, or inside one of its containers, for a
// person signed in to the dashboard. It is the one capability in machinator
// that is deliberately not available to a token: there is no API route and no
// MCP tool for it, and Service refuses one here as well, so the refusal is a
// fact about the service and not about which doors happen to exist today.
//
// Both directions travel as requests the agent opens. The output is the same
// stream primitive a followed log uses — the agent's chunked POST, fanned out
// through the subscriber broker — and the input is a second request, a GET the
// hub answers with a body it writes keystrokes into as they are typed. The
// host opens no port for either.
//
// A session lives in this process's memory and nowhere else. Only its two
// events are stored: a terminal is meaningful while somebody is typing into
// it, and that person does not survive a hub restart either.

// The refusals a caller of this file distinguishes. Both wrap ErrForbidden, so
// a caller mapping it to a status needs no second list.
var (
	// ErrTerminalIsAPersons is returned when a token asks for a terminal. It
	// is not a missing scope: there is no scope that would grant it.
	ErrTerminalIsAPersons = fmt.Errorf(
		"%w: a terminal is a person's act — sign in to the dashboard", ErrForbidden)
	// ErrTerminalNeedsOperator is returned when the signed-in person may only
	// read: a shell is at least as much of an act as a restart is.
	ErrTerminalNeedsOperator = fmt.Errorf("%w: opening a terminal needs the operator role or above", ErrForbidden)
	// ErrTerminalUnavailable is returned when the host cannot carry one: an
	// SSH host has no agent to open the two requests a terminal is made of.
	ErrTerminalUnavailable = errors.New("a terminal needs an agent on the host")
	// ErrTerminalNotReading is returned when a keystroke arrives for a
	// terminal whose queue is full, which is a host that has stopped reading
	// its input rather than anything the person typing did wrong.
	ErrTerminalNotReading = errors.New("the terminal is not reading its input")
	// ErrTerminalAttached is returned when a second request tries to take one
	// terminal's input. An agent opens exactly one; a duplicate is answered
	// rather than left to race the first for keystrokes.
	ErrTerminalAttached = errors.New("the terminal's input is already being read")
)

// Terminal lifetime and limits, in one place. They are constants and not
// configuration: a shell nobody is typing into is a shell nobody should still
// have, and that is not a number a deployment should be able to raise.
const (
	// terminalIdle is how long a session may go without a keystroke before
	// the hub ends it.
	terminalIdle = 15 * time.Minute
	// terminalMax is how long one may last however busy it is.
	terminalMax = 2 * time.Hour
	// terminalStreamMax is the maximum on the stream carrying the output. It
	// is deliberately past terminalMax, so the two limits above are what end
	// a session and the reason recorded is theirs rather than the stream's.
	terminalStreamMax = terminalMax + time.Minute
	// terminalSweep is how often the limits are checked. A session is ended
	// within this of reaching one, the same relationship offline detection's
	// own ticker has to its threshold.
	terminalSweep = 30 * time.Second
	// terminalInputQueue is how many keystrokes may wait for a host that has
	// not read them yet. A person types lines; this is generous for that and
	// still bounded.
	terminalInputQueue = 64
	// maxTerminalInput bounds one send. A line typed into a form is nowhere
	// near it; a page trying to push a file through the input channel is
	// refused rather than relayed.
	maxTerminalInput = 4096
	// The pty's size. A terminal's far end is a scrolling pane rather than a
	// window somebody drags, so it is fixed here instead of being something a
	// caller chooses: what it decides is where the shell wraps a long line.
	terminalColumns = 120
	terminalRows    = 30
)

// The words a closed session's event carries, and what each one means.
const (
	terminalClosedByPerson = "closed"       // the page went away, or its Close button was pressed
	terminalClosedIdle     = "idle"         // no keystroke for terminalIdle
	terminalClosedMax      = "max"          // terminalMax reached
	terminalClosedOffline  = "host offline" // the host stopped reporting
	// terminalClosedRefused is what a session ends with when the host answered
	// the command that would have started it with a refusal -- it already has
	// as many streams as it allows, or it has no shell to run. The agent's own
	// words follow it, so the page says what the host said.
	terminalClosedRefused = "the host could not open it"
)

// maxTerminalRefusal bounds how much of a host's refusal is quoted into the
// event and the stream's last frame: it is one sentence, not a log.
const maxTerminalRefusal = 200

// Terminal is one open session as a caller sees it: where its output arrives,
// and the id its keystrokes are sent to.
type Terminal struct {
	// ID names the session to the page that opened it and to the agent
	// reading its input. It is not the stream's id: the stream carries the
	// output and is watched like any other.
	ID       string
	StreamID string
	HostName string
	// Container is the container the shell is inside, or "" for the host
	// itself.
	Container string
}

// liveTerminal is one open session as the hub holds it.
type liveTerminal struct {
	id        string
	orgID     string
	hostID    string
	hostName  string
	container string
	actor     string
	// scope is what operating the session needs, recorded where it was opened.
	scope    string
	streamID string
	// commandID is the open_terminal command this session was queued as, so a
	// result saying the host refused it ends the session rather than leaving a
	// page waiting on a shell that was never started.
	commandID string
	// input is what a keystroke is put on and what the agent's own request
	// takes off. Buffered, so somebody typing while the host is between
	// reads is not made to wait for it.
	input chan []byte
	// attached is whether a request is reading input right now, so a second
	// one is refused instead of stealing keystrokes from the first.
	attached bool
	openedAt time.Time
	// lastInput moves on every keystroke and is what the idle limit measures.
	// A session with nobody typing into it is what idle means: output alone
	// does not keep one alive, or a shell running `top` would hold a host's
	// terminal open all week.
	lastInput time.Time
	ended     chan struct{}
}

// OpenTerminal opens a shell on host, or inside one of its containers when
// container is not empty, for the signed-in person p. It answers with where
// the output will arrive and where to send keystrokes, without waiting for the
// host: the page is given somewhere to watch, and the shell's first prompt
// turns up there once the agent has taken the command.
//
// It refuses a token outright, refuses a person who may only read, and refuses
// a host that is not an agent host or is not reporting — each before anything
// is queued, so nobody is left watching a session that will never start.
func (s *Service) OpenTerminal(ctx context.Context, p model.Principal, host model.Host, container string) (Terminal, error) {
	if err := terminalOpenerOf(p); err != nil {
		return Terminal{}, err
	}
	scope, err := s.containerReach(ctx, p, host, container, true)
	if err != nil {
		return Terminal{}, err
	}
	if err := refuseAct(); err != nil {
		return Terminal{}, err
	}
	if host.Mode == model.ModeSSH {
		return Terminal{}, fmt.Errorf("%w: %s is reached over SSH", ErrTerminalUnavailable, host.Name)
	}
	if !host.Online {
		return Terminal{}, fmt.Errorf("%w: %s is not reporting", ErrHostUnreachable, host.Name)
	}
	// Rejected before it is queued, and rejected rather than sanitised: a
	// container name reaches a Docker socket on the other end.
	if container != "" && !model.ValidName(container) {
		return Terminal{}, fmt.Errorf("%w: %q", model.ErrInvalidName, container)
	}

	cmd, err := s.newCommand(model.OpenTerminal, model.TerminalTarget, 0, "", "")
	if err != nil {
		return Terminal{}, err
	}
	now := s.now()
	t := &liveTerminal{
		id:        commandID(),
		orgID:     p.OrgID,
		hostID:    host.ID,
		hostName:  host.Name,
		container: container,
		scope:     scope,
		actor:     p.Actor(),
		input:     make(chan []byte, terminalInputQueue),
		openedAt:  now,
		lastInput: now,
		ended:     make(chan struct{}),
	}
	t.commandID = cmd.ID
	// The organization is the principal's, never the path's -- the host was
	// resolved through the same principal, so the two agree by construction.
	t.streamID = s.newStream(p.OrgID, host.ID, streamOptions{max: terminalStreamMax, terminal: true, scope: scope})
	cmd.StreamID = t.streamID
	cmd.Terminal = &model.TerminalSpec{
		InputID:   t.id,
		Container: container,
		Columns:   terminalColumns,
		Rows:      terminalRows,
	}

	s.terminalMu.Lock()
	s.terminals[t.id] = t
	s.terminalMu.Unlock()
	if err := s.queueOnly(host.ID, cmd); err != nil {
		return Terminal{}, err
	}

	// The page watching the output is what holds the stream open, so the
	// stream ending is the page going away -- there is nobody left to type.
	// Detached from the request for the same reason a deploy's goroutine is:
	// the caller is about to be answered and the session outlives it.
	go s.endTerminalWithStream(context.WithoutCancel(ctx), t.id, t.streamID)

	s.emit(ctx, p.OrgID, model.Event{
		At:       now,
		HostID:   host.ID,
		Kind:     model.EventTerminalOpened,
		Subject:  container,
		Message:  fmt.Sprintf("terminal opened %s by %s", terminalPlace(host.Name, container), t.actor),
		Severity: model.Info,
		Actor:    t.actor,
	})
	return Terminal{ID: t.id, StreamID: t.streamID, HostName: host.Name, Container: container}, nil
}

// terminalOpenerOf is the gate itself, in one place so both halves of it are
// one decision: a token may not open a terminal at all, and a signed-in person
// may only if their role is the one the dashboard's other writes need.
func terminalOpenerOf(p model.Principal) error {
	if p.User == nil {
		return ErrTerminalIsAPersons
	}
	switch p.Role {
	case model.RoleOwner, model.RoleAdmin, model.RoleOperator:
		return nil
	default:
		return ErrTerminalNeedsOperator
	}
}

// terminalPlace names where a session is, preposition and all, so the two
// events below read as sentences whether or not a container is involved: "on
// dev", or "in web on dev".
func terminalPlace(hostName, container string) string {
	if container == "" {
		return "on " + hostName
	}
	return fmt.Sprintf("in %s on %s", container, hostName)
}

// SendTerminalInput puts data on its way to the shell, exactly as given: a
// terminal is somebody typing, and what they type is theirs to decide. The
// caller is what decides a line ends with a newline.
//
// A terminal in another organization, or one that has ended, is
// [store.ErrNotFound]: a caller cannot learn from this that it exists.
func (s *Service) SendTerminalInput(_ context.Context, p model.Principal, id, data string) error {
	if err := terminalOpenerOf(p); err != nil {
		return err
	}
	if len(data) > maxTerminalInput {
		return fmt.Errorf("terminal %s: input is longer than %d bytes", id, maxTerminalInput)
	}
	s.terminalMu.Lock()
	t := s.terminals[id]
	if t == nil || t.orgID != p.OrgID || !mayReadScope(p, t.scope, true) {
		s.terminalMu.Unlock()
		return fmt.Errorf("terminal %q: %w", id, store.ErrNotFound)
	}
	input := t.input
	ended := t.ended
	s.terminalMu.Unlock()

	select {
	case input <- []byte(data):
		// Moved on only by a keystroke that was actually taken: a refusal
		// below is not somebody typing, and counting one would let a page
		// hammering a full queue hold a session open to the maximum.
		s.terminalMu.Lock()
		if again := s.terminals[id]; again == t {
			t.lastInput = s.now()
		}
		s.terminalMu.Unlock()
		return nil
	case <-ended:
		return fmt.Errorf("terminal %q: %w", id, store.ErrNotFound)
	default:
		return fmt.Errorf("terminal %s: %w", id, ErrTerminalNotReading)
	}
}

// TerminalInput is the agent's end of one session's keystrokes: whatever is
// typed into the terminal, on its way to the shell.
//
// It is attached and relayed in two steps for the same reason a stream is
// watched in two: the request carrying it answers before a single keystroke
// exists, so whether the terminal is this host's own has to be settled before
// the response is begun, not while it is being written.
type TerminalInput struct {
	svc      *Service
	id       string
	terminal *liveTerminal
	input    <-chan []byte
	ended    <-chan struct{}
	once     sync.Once
}

// AttachTerminalInput takes the session's input channel for host. The host's
// own token is what authenticates it: a terminal that is not this host's own,
// in this host's own organization, is [store.ErrNotFound], so a host cannot
// learn from this that one exists. A second request for a terminal already
// being read is [ErrTerminalAttached] rather than a second reader racing the
// first for keystrokes.
//
// Close must be called for every attach that succeeded.
func (s *Service) AttachTerminalInput(host model.Host, id string) (*TerminalInput, error) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	t := s.terminals[id]
	if t == nil || t.orgID != host.OrgID || t.hostID != host.ID {
		return nil, fmt.Errorf("terminal %q: %w", id, store.ErrNotFound)
	}
	if t.attached {
		return nil, fmt.Errorf("terminal %s: %w", id, ErrTerminalAttached)
	}
	t.attached = true
	return &TerminalInput{svc: s, id: id, terminal: t, input: t.input, ended: t.ended}, nil
}

// Relay writes keystrokes into w as they are typed, until the terminal ends or
// ctx is done. w is expected to reach the host as it is written: the caller
// flushes, and this only decides what goes out and when.
func (in *TerminalInput) Relay(ctx context.Context, w io.Writer) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-in.ended:
			return
		case data := <-in.input:
			if _, err := w.Write(data); err != nil {
				// The host is gone. The stream carrying the output is what
				// ends the session; there is nothing to end here.
				return
			}
		}
	}
}

// Close gives the input channel back, so an agent that reconnected after
// losing the connection is not refused its own terminal.
func (in *TerminalInput) Close() {
	in.once.Do(func() {
		in.svc.terminalMu.Lock()
		defer in.svc.terminalMu.Unlock()
		if in.svc.terminals[in.id] == in.terminal {
			in.terminal.attached = false
		}
	})
}

// CloseTerminal ends a session because the person watching it said so. One
// that has already ended is not an error: a Close button and a page closing
// race each other, and neither is wrong.
func (s *Service) CloseTerminal(ctx context.Context, p model.Principal, id string) error {
	if err := terminalOpenerOf(p); err != nil {
		return err
	}
	s.terminalMu.Lock()
	t := s.terminals[id]
	mine := t != nil && t.orgID == p.OrgID && mayReadScope(p, t.scope, true)
	s.terminalMu.Unlock()
	if t != nil && !mine {
		return nil // what an ended or unknown id answers: nothing is ended, and nothing says it is live
	}
	s.endTerminalBy(ctx, id, terminalClosedByPerson, p.Actor())
	return nil
}

// endTerminal ends one session, tells its watchers why through the stream, and
// records the event. Ending one that has already ended does nothing at all:
// the sweep, the page and the host all race to end a terminal and none of them
// is wrong.
func (s *Service) endTerminal(ctx context.Context, id, reason string) {
	s.endTerminalBy(ctx, id, reason, "")
}

// endTerminalBy is endTerminal for the one ending somebody else can ask for: a
// person pressing Close. closedBy names them when they are not the person
// whose session it is, so the event does not read as though the one who opened
// it was the one who ended it.
func (s *Service) endTerminalBy(ctx context.Context, id, reason, closedBy string) {
	s.terminalMu.Lock()
	t := s.terminals[id]
	if t == nil {
		s.terminalMu.Unlock()
		return
	}
	delete(s.terminals, id)
	close(t.ended)
	s.terminalMu.Unlock()

	// The stream is ended with the same words, so the page says why at the
	// bottom of the output rather than simply stopping. A stream that has
	// already ended -- the page closing is exactly that -- ignores this.
	s.EndStream(t.streamID, reason)
	closed := "closed"
	if closedBy != "" && closedBy != t.actor {
		closed = "closed by " + closedBy
	}
	s.emit(ctx, t.orgID, model.Event{
		At:      s.now(),
		HostID:  t.hostID,
		Kind:    model.EventTerminalClosed,
		Subject: t.container,
		Message: fmt.Sprintf("terminal %s opened by %s %s: %s",
			terminalPlace(t.hostName, t.container), t.actor, closed, reason),
		Severity: model.Info,
		// The person whose session it was, whoever ended it: the actor is who
		// had a shell on the host, which is what an audit of the event log
		// looks for.
		Actor: t.actor,
	})
	s.log.Info("hub: terminal closed", "terminal", id, "host", t.hostName, "actor", t.actor, "reason", reason)
}

// endTerminalWithStream ends the session once its stream is over. The stream is
// what the page holds open, so this is how closing the page -- or the host
// finishing, or the stream reaching its own maximum -- ends the shell on the
// other side. It returns without doing anything when the terminal ended first,
// which is every other way one ends.
func (s *Service) endTerminalWithStream(ctx context.Context, id, streamID string) {
	s.terminalMu.Lock()
	t := s.terminals[id]
	s.terminalMu.Unlock()
	if t == nil {
		return
	}
	ended, why := s.streamEnding(streamID)
	if ended == nil {
		// The stream went in the moment between opening it and this: there is
		// nowhere for the output to arrive, so there is no session either.
		s.endTerminal(ctx, id, terminalClosedByPerson)
		return
	}
	select {
	case <-ended:
		s.endTerminal(ctx, id, terminalReasonFor(why()))
	case <-t.ended:
	}
}

// terminalReasonFor turns what ended the stream into what ended the session.
// The last watcher letting go is a person closing the page, which is the
// ordinary way one ends; anything else -- the host's own connection going
// away, a stream nobody came for, the stream's own maximum -- is the host or
// the hub ending it, and the event says so in the stream's own words rather
// than blaming somebody who did nothing.
func terminalReasonFor(streamReason string) string {
	if streamReason == "" || streamReason == streamEndedByWatchers {
		return terminalClosedByPerson
	}
	return streamReason
}

// endRefusedTerminal ends the session whose open_terminal command the host
// answered with a refusal. Nothing waits on a streaming command's result --
// the caller was answered with a stream id minutes earlier -- so this is the
// one place a refusal reaches the person watching: without it the page would
// sit there saying "open" until the idle limit, with nothing on the other end.
//
// A result that succeeded is not this: a terminal's own result arrives when
// the session is already over.
func (s *Service) endRefusedTerminal(ctx context.Context, res model.CommandResult) {
	if res.OK {
		return
	}
	s.terminalMu.Lock()
	var id string
	for tid, t := range s.terminals {
		if t.commandID == res.ID {
			id = tid
			break
		}
	}
	s.terminalMu.Unlock()
	if id == "" {
		return
	}
	reason := terminalClosedRefused
	if refusal := strings.TrimSpace(res.Error); refusal != "" {
		if len(refusal) > maxTerminalRefusal {
			refusal = refusal[:maxTerminalRefusal]
		}
		reason += ": " + refusal
	}
	s.endTerminal(ctx, id, reason)
}

// expireTerminals ends every session that has reached one of its limits: no
// keystroke for terminalIdle, terminalMax since it opened, or a host that has
// stopped reporting. It runs from the service's own ticker and measures with
// the clock the service was given, so a test reaches a limit by moving that
// clock rather than by waiting.
func (s *Service) expireTerminals(ctx context.Context) {
	now := s.now()
	type expiring struct {
		id     string
		orgID  string
		hostID string
		reason string
	}
	var due []expiring
	s.terminalMu.Lock()
	for id, t := range s.terminals {
		switch {
		case now.Sub(t.openedAt) >= terminalMax:
			due = append(due, expiring{id: id, reason: terminalClosedMax})
		case now.Sub(t.lastInput) >= terminalIdle:
			due = append(due, expiring{id: id, reason: terminalClosedIdle})
		default:
			due = append(due, expiring{id: id, orgID: t.orgID, hostID: t.hostID})
		}
	}
	s.terminalMu.Unlock()

	for _, e := range due {
		if e.reason == "" {
			// Not out of time. The host is the remaining question, and it is
			// a store read, which is why it happens outside the lock.
			host, err := s.st.Org(e.orgID).HostByID(ctx, e.hostID)
			if err != nil {
				s.log.Error("hub: terminal host", "terminal", e.id, "error", err)
				continue
			}
			if host.Online {
				continue
			}
			e.reason = terminalClosedOffline
		}
		s.endTerminal(ctx, e.id, e.reason)
	}
}
