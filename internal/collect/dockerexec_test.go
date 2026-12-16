package collect

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func muxFrame(stream byte, payload string) []byte {
	header := make([]byte, 8)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	return append(header, payload...)
}

// execServer answers the three exec endpoints. exit is the exit code the inspect answers with, and created records
// the body of the create request.
func execServer(t *testing.T, exit int, stdout, stderr string, created *map[string]any, requests *atomic.Int32) *Docker {
	t.Helper()
	return newTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/containers/machinator-db-0a1b2c3d/exec":
			body, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(body, created); err != nil {
				t.Errorf("create body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Id":"exec1"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/exec/exec1/start":
			w.Write(muxFrame(1, stdout))
			w.Write(muxFrame(2, stderr))
		case r.Method == http.MethodGet && r.URL.Path == "/exec/exec1/json":
			json.NewEncoder(w).Encode(map[string]any{"ExitCode": exit, "Running": false})
		case strings.HasPrefix(r.URL.Path, "/containers/"):
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"No such container"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
}

func TestDockerExecCommand(t *testing.T) {
	argv := []string{"psql", "-X", "-At", "-c", "SELECT 1; touch /tmp/x"}
	t.Run("the create body is the argv element for element and stdout is demultiplexed", func(t *testing.T) {
		var created map[string]any
		var requests atomic.Int32
		d := execServer(t, 0, "1\x1f2\n", "a notice\n", &created, &requests)
		out, err := d.ExecCommand(context.Background(), "machinator-db-0a1b2c3d", argv)
		if err != nil {
			t.Fatalf("ExecCommand: %v", err)
		}
		if out != "1\x1f2\n" {
			t.Errorf("stdout = %q, want the stdout frame alone", out)
		}
		var cmd []string
		for _, v := range created["Cmd"].([]any) {
			cmd = append(cmd, v.(string))
		}
		if !slices.Equal(cmd, argv) {
			t.Errorf("Cmd = %q, want %q", cmd, argv)
		}
		if created["Tty"] != false || created["AttachStdout"] != true || created["AttachStdin"] != false {
			t.Errorf("create body = %v, want no tty and no stdin", created)
		}
	})

	t.Run("a non-zero exit is an error carrying stderr", func(t *testing.T) {
		var created map[string]any
		var requests atomic.Int32
		d := execServer(t, 2, "", "FATAL: password authentication failed\n", &created, &requests)
		_, err := d.ExecCommand(context.Background(), "machinator-db-0a1b2c3d", argv)
		if err == nil || !strings.Contains(err.Error(), "exited 2") ||
			!strings.Contains(err.Error(), "password authentication failed") {
			t.Errorf("err = %v, want the exit code and stderr", err)
		}
	})

	t.Run("a missing container is ErrNoSuchContainer", func(t *testing.T) {
		var created map[string]any
		var requests atomic.Int32
		d := execServer(t, 0, "", "", &created, &requests)
		_, err := d.ExecCommand(context.Background(), "machinator-db-ffffffff", argv)
		if !errors.Is(err, ErrNoSuchContainer) {
			t.Errorf("err = %v, want ErrNoSuchContainer", err)
		}
	})

	t.Run("an invalid name makes no request", func(t *testing.T) {
		var created map[string]any
		var requests atomic.Int32
		d := execServer(t, 0, "", "", &created, &requests)
		for _, name := range []string{"", "-x", "a b", "a;b"} {
			if _, err := d.ExecCommand(context.Background(), name, argv); err == nil {
				t.Errorf("ExecCommand(%q) succeeded", name)
			}
		}
		if _, err := d.ExecCommand(context.Background(), "machinator-db-0a1b2c3d", nil); err == nil {
			t.Error("an empty argv succeeded")
		}
		if n := requests.Load(); n != 0 {
			t.Errorf("%d requests reached the daemon, want 0", n)
		}
	})
}
