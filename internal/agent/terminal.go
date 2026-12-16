package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/blagojsk/machinator/internal/model"
)

// TerminalOpener opens one interactive shell and holds both its ends open:
// what the shell prints goes to out, and what arrives on in is typed into it.
// collect.Terminal satisfies it — a pty on the host, or a Docker exec with a
// TTY for a container — and this package never imports internal/collect, so a
// test hands it a fake program instead.
//
// It returns when the shell exits, when ctx is done, or when a write to out
// fails, which is how it learns the hub has ended the session.
type TerminalOpener interface {
	Open(ctx context.Context, container string, columns, rows int, in io.Reader, out io.Writer) error
}

// TerminalInputOpener opens the channel a terminal's keystrokes arrive on.
// The agent's own is a GET the hub answers with a response body it writes
// keystrokes into as they are typed — outbound, like the stream carrying the
// output back, so a terminal opens no port on the host either.
type TerminalInputOpener interface {
	OpenInput(ctx context.Context, terminalID string) (io.ReadCloser, error)
}

// hubTerminals is the agent's TerminalInputOpener: one GET per terminal, on a
// client with no timeout of its own, for the reason a stream is opened on one
// — a session lasts for as long as somebody is typing into it.
type hubTerminals struct {
	hub  *hubClient
	http *http.Client
}

// newHubTerminals builds the opener over hub's own transport, so the input
// channel shares the connection pool every other request uses and differs
// only in having no deadline.
func newHubTerminals(hub *hubClient) *hubTerminals {
	var transport http.RoundTripper
	if hub.http != nil {
		transport = hub.http.Transport
	}
	return &hubTerminals{hub: hub, http: &http.Client{Transport: transport}}
}

// OpenInput starts GET /api/agent/terminals/{id}/input and returns the body
// the hub writes keystrokes into. The body ends when the hub ends the session,
// which closes the shell's own standard input and is one of the two ways a
// terminal is over.
func (t *hubTerminals) OpenInput(ctx context.Context, terminalID string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		t.hub.base+"/api/agent/terminals/"+url.PathEscape(terminalID)+"/input", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.hub.token)
	resp, err := t.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent: terminal %s: %w", terminalID, err)
	}
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, maxStreamResponse)) //nolint:errcheck // the body is an error message at most
		resp.Body.Close()                                                 //nolint:errcheck // nothing is read from it after this
		return nil, fmt.Errorf("agent: terminal %s: status %d", terminalID, resp.StatusCode)
	}
	return resp.Body, nil
}

// runTerminal runs one open_terminal command: the shell's output into the
// command's stream, and the hub's own answer to the input request as the
// shell's standard input. It produces the one line a streaming command's
// result carries, exactly as a tail does — a terminal is a stream with a way
// back.
func runTerminal(ctx context.Context, c Collectors, cmd model.Command) (string, error) {
	if c.Terminal == nil {
		return "", errors.New("a terminal is not available on this host")
	}
	if c.TerminalInput == nil {
		return "", errors.New("terminal input is not available on this agent")
	}
	spec := cmd.Terminal
	if spec == nil || spec.InputID == "" {
		return "", errors.New("no terminal in the command")
	}
	// Rejected here as well as on the hub, and rejected rather than
	// sanitised: this is the last check before a container name reaches the
	// Docker socket.
	if spec.Container != "" && !model.ValidName(spec.Container) {
		return "", fmt.Errorf("%w: %q", model.ErrInvalidName, spec.Container)
	}
	return runStream(ctx, c.Streams, cmd.StreamID, func(ctx context.Context, w io.Writer) error {
		input, err := c.TerminalInput.OpenInput(ctx, spec.InputID)
		if err != nil {
			return err
		}
		defer input.Close() //nolint:errcheck // the session is over; the hub has already ended its side or is about to
		return c.Terminal.Open(ctx, spec.Container, spec.Columns, spec.Rows, input, w)
	})
}
