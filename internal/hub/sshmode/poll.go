package sshmode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/internal/agent"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// pinHostKey stores a first-contact host key. It is a package variable
// rather than a direct call so a test can make the write fail without a
// database that can be told to -- the same reason internal/agent keeps its
// own failure-path timing in variables instead of Config fields.
var pinHostKey = func(ctx context.Context, st *store.Store, host model.Host, key string) error {
	return st.Org(host.OrgID).SetHostKey(ctx, host.ID, key)
}

// runHost holds one host's connection open for as long as it lasts, and
// reconnects with a capped backoff when it does not. A connection that never
// managed a report backs off further each time; one that reported and then
// dropped starts again from the beginning, because a dropped connection is
// not evidence that the host is unwell.
//
// A host that is unreachable is not marked offline here: it simply stops
// reporting, and the hub's own offline ticker draws the conclusion from that
// exactly as it does for an agent that stopped posting.
func (p *Poller) runHost(ctx context.Context, host model.Host) {
	backoff := initialBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		reported, refused := p.connectAndServe(ctx, &host)
		if ctx.Err() != nil || refused {
			return
		}
		if reported {
			backoff = initialBackoff
		} else {
			backoff = nextBackoff(backoff)
		}
		if !sleep(ctx, backoff) {
			return
		}
	}
}

// connectAndServe opens one connection, pins the host's key if nothing was
// pinned yet, and serves through it until it fails or ctx is done. It
// reports whether anything was ingested over it, and whether the host's key
// was refused — the one failure that is not worth retrying.
//
// host is a pointer because a first contact pins a key, and the retry after
// the connection eventually drops has to verify against it rather than
// accept whatever answers next.
func (p *Poller) connectAndServe(ctx context.Context, host *model.Host) (reported, refused bool) {
	client, key, err := dial(ctx, *host, p.dialTimeout)
	switch {
	case errors.Is(err, ErrHostKeyChanged):
		p.refuse(ctx, *host)
		return false, true
	case err != nil:
		if ctx.Err() == nil {
			p.log.Warn("sshmode: connect failed", "host", host.Name, "error", err)
		}
		return false, false
	}
	defer client.Close() //nolint:errcheck // the connection is being abandoned either way

	if host.SSHHostKey == "" {
		// A pin that failed to store is not a pin: serving the connection
		// anyway would leave the next reconnect trusting whatever key
		// answers, which is the one thing pinning exists to prevent. The
		// connection is closed by the deferred Close above, and the host
		// stays unmonitored until a later attempt manages to store the key.
		if err := pinHostKey(ctx, p.store, *host, key); err != nil {
			p.log.Error("sshmode: pin host key", "host", host.Name, "error", err)
			return false, false
		}
		host.SSHHostKey = key
		p.log.Info("sshmode: pinned host key", "host", host.Name, "key", key)
	}
	p.log.Info("sshmode: connected", "host", host.Name, "address", host.SSHAddress, "user", host.SSHUser)
	reported = p.serve(ctx, *host, client)
	p.log.Info("sshmode: disconnected", "host", host.Name)
	return reported, false
}

// serve runs the three loops one connection carries — the report interval,
// the wait on the command queue, and the executor that drains it — and
// returns when the reporter gives up on the connection or ctx is done.
func (p *Poller) serve(ctx context.Context, host model.Host, client *ssh.Client) bool {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A connection that dies is noticed here rather than by whichever call
	// happens to fail first, so the command loop parked on the queue stops
	// with the rest instead of waiting out its poll.
	go func() {
		client.Wait() //nolint:errcheck // every way this returns means the same thing here
		cancel()
	}()

	r := newRemote(client)
	collectors := r.collectors(&hubSink{fleet: p.fleet})
	commands := make(chan model.Command, commandQueueCapacity)

	// deliverMu makes each drain-then-enqueue below one indivisible step
	// relative to the other: report's Ingest and waitCommands' WaitCommands
	// both drain the same broker queue, and without this, whichever of the
	// two happens to reach the channel first decides the order regardless of
	// which actually drained first, reversing host actions despite the
	// per-host ordering "The hub" requires. commandWait, not p.interval,
	// bounds how long waitCommands may hold it, so report's own ticker is
	// never starved by more than that.
	var deliverMu sync.Mutex

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		p.waitCommands(sctx, host, commands, &deliverMu)
	}()
	go func() {
		defer wg.Done()
		p.execute(sctx, host, collectors, commands)
	}()

	reported := p.report(sctx, host, r, collectors, commands, &deliverMu)
	cancel()
	wg.Wait()
	return reported
}

// report gathers and ingests immediately, then again every interval, until
// a gather fails or ctx is done. It returns whether anything was reported at
// all, which is what decides the caller's backoff.
//
// A gather that fails ends the connection; an ingest that fails does not.
// The first is the transport saying it is finished, the second the store
// having a bad moment, and reconnecting would not help with the second.
//
// Each call to once is bounded by p.gatherTimeout, on a context derived from
// ctx rather than ctx itself: a remote process wedged in uninterruptible
// sleep -- a `cat /proc/<pid>/cmdline` that never returns -- would otherwise
// hold this goroutine, and the connection it belongs to, open forever. A
// gather that times out is read exactly like one that failed outright: it
// ends the connection, and the reconnect and backoff in runHost take it from
// there.
func (p *Poller) report(ctx context.Context, host model.Host, r *remote,
	collectors agent.Collectors, out chan<- model.Command, deliverMu *sync.Mutex) bool {
	once := func() bool {
		gctx, cancel := context.WithTimeout(ctx, p.gatherTimeout)
		defer cancel()
		if err := r.refresh(gctx); err != nil {
			if ctx.Err() == nil {
				p.log.Warn("sshmode: gather failed", "host", host.Name, "error", err)
			}
			return false
		}
		rep := agent.BuildReport(gctx, p.version, collectors, p.log)
		if gctx.Err() != nil {
			if ctx.Err() == nil {
				p.log.Warn("sshmode: gather timed out", "host", host.Name, "timeout", p.gatherTimeout)
			}
			return false
		}
		deliverMu.Lock()
		commands, err := p.fleet.Ingest(ctx, host, rep)
		if err != nil {
			deliverMu.Unlock()
			p.log.Warn("sshmode: ingest failed", "host", host.Name, "error", err)
			return true
		}
		leftover := enqueue(ctx, out, commands)
		deliverMu.Unlock()
		p.abandon(host, leftover)
		return true
	}

	if !once() {
		return false
	}
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-ticker.C:
			if !once() {
				return true
			}
		}
	}
}

// waitCommands parks on the host's queue and hands whatever arrives to the
// executor. It is the long-poll an agent holds open, made from the hub's
// side of the same broker. See serve's deliverMu for why WaitCommands and
// the enqueue that follows it run under the same lock as report's Ingest.
func (p *Poller) waitCommands(ctx context.Context, host model.Host, out chan<- model.Command, deliverMu *sync.Mutex) {
	for {
		if ctx.Err() != nil {
			return
		}
		deliverMu.Lock()
		commands, err := p.fleet.WaitCommands(ctx, host.ID, commandWait)
		if err != nil {
			deliverMu.Unlock()
			if ctx.Err() != nil {
				return
			}
			p.log.Warn("sshmode: wait for commands failed", "host", host.Name, "error", err)
			if !sleep(ctx, commandErrorPause) {
				return
			}
			continue
		}
		leftover := enqueue(ctx, out, commands)
		deliverMu.Unlock()
		p.abandon(host, leftover)
	}
}

// execute drains commands one at a time, in the order they arrive, so two
// restarts of the same unit never run concurrently on the same host.
//
// There is no dedupe window here as there is in the agent: both paths a
// command reaches this channel by drain the same in-memory queue, and a
// drained command is gone from it, so nothing can be handed over twice.
func (p *Poller) execute(ctx context.Context, host model.Host, collectors agent.Collectors, in <-chan model.Command) {
	var streaming sync.WaitGroup
	defer streaming.Wait()
	slots := make(chan struct{}, maxConcurrentStreams)
	for {
		select {
		case <-ctx.Done():
			// in is buffered, and Go's select does not favor ctx.Done() over
			// a value that is simultaneously ready: whatever is still
			// sitting here was already drained from the broker by report or
			// waitCommands before the connection went away, and abandoning
			// it silently would leave its caller with no result at all.
			p.abandon(host, drainBuffered(in))
			return
		case cmd := <-in:
			// A tail runs for as long as somebody watches it, and this loop
			// is the whole of this host's ordering: holding it for that
			// would stop every restart on the host until the last browser
			// tab closed. A stream changes nothing there, so it runs beside
			// the queue rather than in it, exactly as an agent runs one --
			// and still delivers exactly one result when it ends.
			if cmd.Kind.Streams() {
				p.startStream(ctx, host, collectors, cmd, &streaming, slots)
				continue
			}
			p.run(ctx, host, collectors, cmd)
		}
	}
}

// startStream runs one streaming command beside the queue, or refuses it
// when this host already has as many open as it allows. Either way exactly
// one result is delivered, which is what a refusal owes whoever is waiting
// on the stream that will now carry nothing.
func (p *Poller) startStream(ctx context.Context, host model.Host, collectors agent.Collectors,
	cmd model.Command, streaming *sync.WaitGroup, slots chan struct{}) {
	select {
	case slots <- struct{}{}:
	default:
		p.abandonWith(host, cmd, fmt.Sprintf("this host already has %d streams open", maxConcurrentStreams))
		return
	}
	streaming.Add(1)
	go func() {
		defer streaming.Done()
		defer func() { <-slots }()
		p.run(ctx, host, collectors, cmd)
	}()
}

// run executes one command and delivers its result. Every command produces
// exactly one, a failure included, so there is one place that posts it
// whether the command ran in the queue or beside it.
func (p *Poller) run(ctx context.Context, host model.Host, collectors agent.Collectors, cmd model.Command) {
	// nil: SSH mode carries no self-updater, the same as a real agent built
	// with no executable path to swap -- there is no process on the other
	// end of this connection to replace.
	result := agent.Execute(ctx, collectors, cmd, nil)
	if err := p.fleet.CompleteCommand(ctx, host.ID, result); err != nil {
		p.log.Warn("sshmode: deliver result failed",
			"host", host.Name, "command", cmd.ID, "error", err)
	}
}

// drainBuffered takes whatever is sitting in in without blocking.
func drainBuffered(in <-chan model.Command) []model.Command {
	var cmds []model.Command
	for {
		select {
		case cmd := <-in:
			cmds = append(cmds, cmd)
		default:
			return cmds
		}
	}
}

// abandonWith completes one command with a result naming why it never ran.
func (p *Poller) abandonWith(host model.Host, cmd model.Command, reason string) {
	result := model.CommandResult{ID: cmd.ID, Error: reason, FinishedAt: time.Now()}
	if err := p.fleet.CompleteCommand(context.Background(), host.ID, result); err != nil {
		p.log.Warn("sshmode: deliver result failed", "host", host.Name, "command", cmd.ID, "error", err)
	}
}

// abandon completes every command in cmds with a result naming why, rather
// than leaving each one's caller to time out with none at all: every
// command here has already been drained from the broker -- by Ingest, by
// WaitCommands, or by enqueue giving up mid-batch -- so this is the only
// place left that can honor "every command produces exactly one result,
// a failure included" once the connection it arrived over is gone.
func (p *Poller) abandon(host model.Host, cmds []model.Command) {
	for _, cmd := range cmds {
		// context.Background rather than ctx: ctx is why this command was
		// abandoned in the first place, and CompleteCommand's own lookup is
		// in-memory and never blocks on it.
		p.abandonWith(host, cmd, "SSH connection closed before this command could run")
	}
}

// enqueue hands each command to the executor, blocking until there is room
// rather than dropping one that does not fit. It returns whatever it could
// not deliver -- always empty unless ctx ended first -- so the caller can
// complete each one with a result instead of losing it outright.
//
// By the time commands reaches here it is already gone from the broker --
// WaitCommands and Ingest both drain it there under the service lock -- so a
// full local channel is not a queue with somewhere else to put the overflow.
// Blocking costs nothing a slow executor was not already going to cost: the
// command waits here instead of waiting in the channel. ctx is what stops
// the wait once the connection it arrived over is gone and there is no
// executor left to catch up to.
func enqueue(ctx context.Context, out chan<- model.Command, commands []model.Command) []model.Command {
	for i, cmd := range commands {
		select {
		case out <- cmd:
		case <-ctx.Done():
			return commands[i:]
		}
	}
	return nil
}
