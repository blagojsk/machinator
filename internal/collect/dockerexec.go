package collect

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/internal/model"
)

// ErrNoSuchContainer is what an exec into a container that is not on the host comes back as. It is not a failure of
// the daemon: a collector reads it as the engine being absent.
var ErrNoSuchContainer = errors.New("no such container")

// maxExecOutput bounds how much of one exec's output is read.
const maxExecOutput = 1 << 20

// maxExecStderr bounds how much of a failed exec's stderr an error carries.
const maxExecStderr = 500

// ExecCommand runs argv inside a container without a terminal and returns what it wrote to stdout. The argv goes to
// the daemon as separate values and no shell reads it. A non-zero exit is an error carrying the exit code and what
// the command wrote to stderr; a container that is not there is ErrNoSuchContainer.
func (d *Docker) ExecCommand(ctx context.Context, nameOrID string, argv []string) (string, error) {
	if !model.ValidName(nameOrID) {
		return "", fmt.Errorf("exec %q: %w", nameOrID, model.ErrInvalidName)
	}
	if len(argv) == 0 {
		return "", fmt.Errorf("exec %s: no command", nameOrID)
	}
	if d.base == "" {
		return "", errors.New("docker: no socket configured")
	}
	body, err := d.postJSON(ctx, "/containers/"+nameOrID+"/exec", execCreate{
		AttachStdout: true, AttachStderr: true, Cmd: argv,
	})
	if errors.Is(err, errDockerNotFound) {
		return "", fmt.Errorf("exec %s: %w", nameOrID, ErrNoSuchContainer)
	}
	if err != nil {
		return "", fmt.Errorf("exec %s: %w", nameOrID, err)
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("exec %s: the daemon created no exec", nameOrID)
	}
	stdout, stderr, err := d.startExec(ctx, created.ID)
	if err != nil {
		return "", fmt.Errorf("exec %s: %w", nameOrID, err)
	}
	inspected, err := d.getBody(ctx, "/exec/"+created.ID+"/json", "")
	if err != nil {
		return "", fmt.Errorf("exec %s: %w", nameOrID, err)
	}
	var state struct {
		ExitCode int `json:"ExitCode"`
	}
	if err := json.Unmarshal(inspected, &state); err != nil {
		return "", fmt.Errorf("exec %s: parse exit code: %w", nameOrID, err)
	}
	if state.ExitCode != 0 {
		message := strings.TrimSpace(stderr)
		if len(message) > maxExecStderr {
			message = message[:maxExecStderr]
		}
		return "", fmt.Errorf("exec %s: exited %d: %s", nameOrID, state.ExitCode, message)
	}
	return stdout, nil
}

// startExec starts a created exec and reads its multiplexed output to the end.
func (d *Docker) startExec(ctx context.Context, execID string) (stdout, stderr string, err error) {
	encoded, err := json.Marshal(execStart{})
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.base+"/exec/"+execID+"/start", bytes.NewReader(encoded))
	if err != nil {
		return "", "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // the body is read to its end below
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxExecOutput))
	if err != nil {
		return "", "", fmt.Errorf("read output: %w", err)
	}
	if err := statusError("", resp.StatusCode, data); err != nil {
		return "", "", err
	}
	stdout, stderr = demuxStreams(data)
	return stdout, stderr, nil
}

// demuxStreams is demux with the two streams kept apart: frame type 1 is stdout and 2 is stderr.
func demuxStreams(data []byte) (stdout, stderr string) {
	var out, errOut bytes.Buffer
	for len(data) >= dockerFrameHeader {
		stream := data[0]
		size := binary.BigEndian.Uint32(data[4:8])
		data = data[dockerFrameHeader:]
		if uint64(len(data)) < uint64(size) {
			size = uint32(len(data))
		}
		if stream == 2 {
			errOut.Write(data[:size])
		} else {
			out.Write(data[:size])
		}
		data = data[size:]
	}
	return out.String(), errOut.String()
}
