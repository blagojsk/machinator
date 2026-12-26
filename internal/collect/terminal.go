package collect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/blagojsk/machinator/internal/model"
)

// The terminal's whole vocabulary. A shell, and nothing a caller chose: what
// the person on the other end asks of it is typed into the shell's own input,
// which is why nothing here takes a program, an argument or a command string.
const (
	// terminalShell is the shell every terminal runs, on the host and inside
	// a container alike. /bin/sh rather than a login shell: it is the one
	// thing a Debian host and an Alpine container both have.
	terminalShell = "/bin/sh"
	// ptyProgram is util-linux's script(1), used for the one thing it does
	// that a pipe cannot: give the shell a pty, so a program that asks
	// whether it is talking to a terminal gets the same answer it would over
	// ssh. -q is no start and done notices, -f flushes after every write so a
	// line reaches the hub as it is printed, and /dev/null is the typescript
	// file it would otherwise leave on the host.
	ptyProgram = "script"
	// terminalTerm is TERM for the shell. "dumb" is deliberate: a terminal
	// whose far end is a scrolling pane in a browser cannot act on a cursor
	// movement, and a shell told so mostly does not send one. The hub strips
	// what still arrives.
	terminalTerm = "dumb"
)

// Terminal opens one interactive shell on this host, or inside one of its
// containers. It is the seam internal/agent reaches a terminal through, for
// the reason every other collector is one: the host's own shell runs through
// a Runner and a container's through the Docker socket, and a test hands it
// neither.
//
// Nothing here decides who may open one -- that is the hub's, and a person's
// role -- and nothing here takes a command. A terminal is a shell and the
// keystrokes of whoever is watching it.
type Terminal struct {
	run    Runner
	docker *Docker
}

// NewTerminal returns a Terminal that runs the host's shell through r and a
// container's through docker. A nil docker means this host has no Docker, so
// a terminal asked for a container says so; an r that is not an
// [InteractiveRunner] means the same for the host itself.
func NewTerminal(r Runner, docker *Docker) *Terminal {
	return &Terminal{run: r, docker: docker}
}

// Open runs the shell and holds both its ends open: what it prints goes to
// out, and what arrives on in is typed into it, until the shell exits, ctx is
// done, or a write to out fails. container is "" for a shell on the host
// itself and a container name otherwise, rejected by [model.ValidName] before
// it is used. columns and rows are the size of the screen watching it; zero
// leaves the pty its own default.
func (t *Terminal) Open(ctx context.Context, container string, columns, rows int, in io.Reader, out io.Writer) error {
	if container != "" {
		if t.docker == nil {
			return errors.New("collect: docker is not available on this host")
		}
		return t.docker.Exec(ctx, container, columns, rows, in, out)
	}
	runner, ok := t.run.(InteractiveRunner)
	if !ok {
		return fmt.Errorf("terminal: %w", ErrNoTerminal)
	}
	env := []string{"TERM=" + terminalTerm}
	if columns > 0 {
		env = append(env, "COLUMNS="+strconv.Itoa(columns))
	}
	if rows > 0 {
		env = append(env, "LINES="+strconv.Itoa(rows))
	}
	// script's -c argument is handed to a shell by script itself, which is
	// why it is this constant and never anything a request carried: the whole
	// point of the kind is that the program is fixed.
	return runner.Interactive(ctx, env, in, out, ptyProgram, "-qfc", terminalShell, "/dev/null")
}

// execCreate is the body of POST /containers/{id}/exec, named as Docker's API
// names its fields. ConsoleSize is the pty's size and is left out when nobody
// said what it should be.
type execCreate struct {
	AttachStdin  bool     `json:"AttachStdin"`
	AttachStdout bool     `json:"AttachStdout"`
	AttachStderr bool     `json:"AttachStderr"`
	Tty          bool     `json:"Tty"`
	Cmd          []string `json:"Cmd"`
	ConsoleSize  *[2]int  `json:"ConsoleSize,omitempty"` // rows, then columns, in Docker's own order
}

// execStart is the body of POST /exec/{id}/start.
type execStart struct {
	Detach bool `json:"Detach"`
	Tty    bool `json:"Tty"`
}

// maxExecError bounds how much of a failed exec's response is read: it is one
// JSON message saying what was wrong.
const maxExecError = 4096

// Exec runs a shell inside a container with a pty and copies the two
// directions between it and in and out, until the shell exits, ctx is done or
// the connection fails.
//
// It is the one Docker call that does not go through this type's own
// net/http client. `POST /exec/{id}/start` stops being a request once the
// daemon has answered it -- the connection becomes the terminal, in both
// directions at once -- and a client that owns its connections has nowhere to
// hand one back. So the request is written to the connection the same Dial
// seam opens and the response is read off it with net/http's own reader,
// which is still the Engine API over HTTP and still the only place the socket
// is reached from.
func (d *Docker) Exec(ctx context.Context, nameOrID string, columns, rows int, in io.Reader, out io.Writer) error {
	if !model.ValidName(nameOrID) {
		return fmt.Errorf("exec %q: %w", nameOrID, model.ErrInvalidName)
	}
	if d.base == "" || d.dial == nil {
		return errors.New("docker: no socket configured")
	}
	create := execCreate{
		AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true,
		Cmd: []string{terminalShell},
	}
	if columns > 0 && rows > 0 {
		create.ConsoleSize = &[2]int{rows, columns}
	}
	body, err := d.postJSON(ctx, "/containers/"+nameOrID+"/exec", create)
	if err != nil {
		return fmt.Errorf("exec %s: %w", nameOrID, err)
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		return fmt.Errorf("exec %s: parse response: %w", nameOrID, err)
	}
	if created.ID == "" {
		return fmt.Errorf("exec %s: the daemon created no exec", nameOrID)
	}
	return d.attachExec(ctx, nameOrID, created.ID, in, out)
}

// attachExec starts one created exec and copies both directions until it is
// over.
func (d *Docker) attachExec(ctx context.Context, nameOrID, execID string, in io.Reader, out io.Writer) error {
	start, err := json.Marshal(execStart{Tty: true})
	if err != nil {
		return fmt.Errorf("exec %s: %w", nameOrID, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		d.base+"/exec/"+execID+"/start", bytes.NewReader(start))
	if err != nil {
		return fmt.Errorf("exec %s: build request: %w", nameOrID, err)
	}
	req.Header.Set("Content-Type", "application/json")
	// The two headers that ask the daemon for the connection rather than a
	// body. A daemon that answers 200 instead of 101 hands over the same
	// stream without them, which is why both statuses are accepted below.
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")

	if err := d.confirmProxy(ctx); err != nil {
		return fmt.Errorf("exec %s: %w", nameOrID, err)
	}
	conn, err := d.dial(ctx)
	if err != nil {
		return fmt.Errorf("exec %s: dial: %w", nameOrID, err)
	}
	defer conn.Close() //nolint:errcheck // the terminal is over; there is nothing left to report about its connection
	if err := req.Write(conn); err != nil {
		return fmt.Errorf("exec %s: send request: %w", nameOrID, err)
	}
	buffered := bufio.NewReader(conn)
	resp, err := http.ReadResponse(buffered, req)
	if err != nil {
		return fmt.Errorf("exec %s: read response: %w", nameOrID, err)
	}
	defer resp.Body.Close() //nolint:errcheck // as above
	// A 101 carries no body at all, so nothing was taken off buffered and the
	// stream starts there; a 200 raw stream is the body itself, read from the
	// same place through it.
	stream := io.Reader(buffered)
	switch resp.StatusCode {
	case http.StatusSwitchingProtocols:
	case http.StatusOK:
		stream = resp.Body
	default:
		message, _ := io.ReadAll(io.LimitReader(resp.Body, maxExecError))
		return fmt.Errorf("exec %s: %w", nameOrID, statusError(nameOrID, resp.StatusCode, message))
	}

	// The keystrokes go on a goroutine of their own and are never waited for:
	// in is the hub's own response body, which does not end until the hub
	// ends the session, and by then the copy below has already returned.
	go func() {
		io.Copy(conn, in) //nolint:errcheck // a failed copy ends the terminal through the read half below
	}()

	copied := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, stream)
		copied <- err
	}()
	select {
	case <-ctx.Done():
		// Closing is what unblocks the copy above: a read on a hijacked
		// connection has no deadline of its own.
		return nil
	case err := <-copied:
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("exec %s: %w", nameOrID, err)
		}
		return nil
	}
}

// postJSON posts v as JSON to path and returns the body of a 2xx response. It
// exists beside do because the exec endpoints are the only ones that send a
// body, and the daemon requires the content type to be named for them.
func (d *Docker) postJSON(ctx context.Context, path string, v any) ([]byte, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.base+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.send(req)
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // the body is read below, or is an error message nobody re-reads
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if err := statusError("", resp.StatusCode, body); err != nil {
		return nil, err
	}
	return body, nil
}
