package sshmode

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// runner is collect.Runner over an SSH connection: systemctl and journalctl
// run on the remote host, through a session of their own, and their combined
// output comes back the way os/exec's CombinedOutput would hand it over.
type runner struct {
	client *ssh.Client
}

// Run executes name with args on the remote host and returns its combined
// stdout and stderr. A non-zero exit is an error, exactly as it is for
// collect.ExecRunner, which is what collect.Systemd.Available reads as
// "systemctl is not here".
func (r runner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	var out combined
	err := runSession(ctx, r.client, shellCommand(name, args...), &out, &out)
	return out.Bytes(), err
}

// Stream runs name with args on the remote host and copies its combined
// output into w as it arrives, returning when the command exits or ctx is
// done. It is what collect.Systemd.Tail follows a journal through: the same
// session a Run uses, with the streams copied out rather than buffered.
func (r runner) Stream(ctx context.Context, w io.Writer, name string, args ...string) error {
	// One writer, two SSH streams copied on goroutines of their own: unlike
	// os/exec, golang.org/x/crypto/ssh has no way to give both ends the same
	// destination, so the lock is what keeps two lines from interleaving
	// mid-line.
	sw := &syncWriter{w: w}
	return runSession(ctx, r.client, shellCommand(name, args...), sw, sw)
}

// syncWriter serialises the writes of an SSH session's two output streams
// into one destination.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// combined is the one buffer a command's stdout and stderr both land in. It
// carries a lock because an SSH session copies the two streams on separate
// goroutines, where os/exec's own CombinedOutput copies them in sequence and
// can hand both ends the same bare buffer.
type combined struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *combined) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *combined) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Bytes()
}

// runSession runs one command in its own SSH session and copies its streams
// into stdout and stderr. A cancelled context closes the session, which is
// what stops a journalctl that has decided to take longer than the command
// timeout allows.
func runSession(ctx context.Context, cl *ssh.Client, command string, stdout, stderr io.Writer) error {
	session, err := boundedOpen(ctx, cl.NewSession)
	if err != nil {
		return fmt.Errorf("sshmode: open session: %w", err)
	}
	defer session.Close() //nolint:errcheck // a session closed twice reports that it was; the run's own error is the one that matters
	session.Stdout = stdout
	session.Stderr = stderr

	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// Close first, then wait: Run only returns once the remote end has
		// hung up, and reading the buffers before it does would race the
		// goroutine still copying into them.
		session.Close() //nolint:errcheck // the context's own error is what the caller is told about
		<-done
		return ctx.Err()
	}
}

// boundedOpen runs open, which blocks until the peer answers a channel-open
// request -- ssh.Client.NewSession and ssh.Client.Dial both do this, and
// neither takes a context of its own. A peer that never answers would
// otherwise block the caller forever, before runSession's own ctx.Done
// select is ever reached.
//
// Giving up on ctx does not cancel open itself -- the underlying protocol
// has no way to interrupt a channel-open request in flight. The goroutine
// behind it is left running and closes whatever it eventually gets, but it
// is not leaked forever: it unblocks as soon as cl's connection is closed,
// which is exactly what a caller that gave up on this attempt does next.
func boundedOpen[T io.Closer](ctx context.Context, open func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := open()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		go func() {
			if r := <-done; r.err == nil {
				r.v.Close() //nolint:errcheck // abandoned the moment it opened; nothing to act on
			}
		}()
		var zero T
		return zero, ctx.Err()
	}
}

// shellCommand renders a program and its arguments as the one string an SSH
// exec request carries. There is no argv on the wire: the remote end hands
// the string to a shell, so every argument is quoted as a single word here
// rather than trusted to contain nothing a shell would read.
func shellCommand(name string, args ...string) string {
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, shellQuote(name))
	for _, a := range args {
		quoted = append(quoted, shellQuote(a))
	}
	return strings.Join(quoted, " ")
}

// shellQuote wraps s in single quotes, which suspend every meaning a shell
// gives a character except the closing quote itself — and that one is
// escaped the only way it can be, by leaving the quotes, spelling it, and
// going back in.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
