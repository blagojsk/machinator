package agent

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// catTerminal is a TerminalOpener that behaves like `cat` with a prompt: it
// writes a fixed prompt of its own, unprompted, then echoes whatever arrives
// on in until the copy ends or ctx is done. That is the whole of what the
// terminal path needs a shell to do -- print something nobody typed, and
// echo back what somebody did -- so no real pty or shell is needed to test it.
type catTerminal struct {
	prompt string

	mu        sync.Mutex
	opened    bool
	container string
	columns   int
	rows      int
}

func (c *catTerminal) Open(ctx context.Context, container string, columns, rows int, in io.Reader, out io.Writer) error {
	c.mu.Lock()
	c.opened = true
	c.container = container
	c.columns = columns
	c.rows = rows
	c.mu.Unlock()

	if _, err := out.Write([]byte(c.prompt)); err != nil {
		return err
	}

	copyDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, in)
		copyDone <- err
	}()

	select {
	case err := <-copyDone:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestOpenTerminalTimeoutOutlastsTheHub pins the promise that the agent's own
// bound on a terminal is a backstop for a hub that went away, not the
// ordinary way a session ends: it must outlast the hub's own two-hour
// maximum, or the agent would cut off somebody still typing before the hub
// ever would.
func TestOpenTerminalTimeoutOutlastsTheHub(t *testing.T) {
	if got := timeoutFor(model.OpenTerminal); got != terminalTimeout {
		t.Errorf("timeoutFor(OpenTerminal) = %v, want terminalTimeout (%v)", got, terminalTimeout)
	}
	if terminalTimeout <= 2*time.Hour {
		t.Errorf("terminalTimeout = %v, want more than 2h", terminalTimeout)
	}
}
