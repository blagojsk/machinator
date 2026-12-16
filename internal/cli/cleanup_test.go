package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// reportOnline posts one minimal report with hostSecret, which is what
// brings a host online: cleanup run needs the host polling, and the store's
// SetHostOnline is not reachable from the CLI's own side of the wire.
func reportOnline(t *testing.T, base, hostSecret string) {
	t.Helper()
	body, err := json.Marshal(model.Report{
		Host:   model.HostInfo{Hostname: "web-1.example.com"},
		Sample: model.Sample{CPUPercent: 1, MemTotal: 100, DiskTotal: 100},
	})
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/agent/report", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+hostSecret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/agent/report: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/agent/report: status %d, body %s", resp.StatusCode, b)
	}
}

// answerOneCommand polls the host's long-poll once, in the background, and
// answers whatever it is handed with result -- the same shape a real agent
// running docker_prune would post back.
func answerOneCommand(t *testing.T, base, hostSecret string, result model.CommandResult) <-chan model.Command {
	t.Helper()
	seen := make(chan model.Command, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, base+"/api/agent/commands?wait=5", nil)
		req.Header.Set("Authorization", "Bearer "+hostSecret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("GET /api/agent/commands: %v", err)
			return
		}
		defer resp.Body.Close()
		var out struct {
			Commands []model.Command `json:"commands"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Errorf("decode commands: %v", err)
			return
		}
		if len(out.Commands) != 1 {
			t.Errorf("polled %d commands, want 1", len(out.Commands))
			return
		}
		cmd := out.Commands[0]
		result.ID = cmd.ID
		resultBody, _ := json.Marshal(result)
		resultReq, _ := http.NewRequest(http.MethodPost, base+"/api/agent/results", bytes.NewReader(resultBody))
		resultReq.Header.Set("Authorization", "Bearer "+hostSecret)
		resultReq.Header.Set("Content-Type", "application/json")
		resultResp, err := http.DefaultClient.Do(resultReq)
		if err != nil {
			t.Errorf("POST /api/agent/results: %v", err)
			return
		}
		resultResp.Body.Close()
		seen <- cmd
	}()
	return seen
}

// TestCleanupCommands drives add, list, run and remove against a real hub
// over HTTP, the way an operator's terminal would: host add and token
// create through the database-backed commands, cleanup through --hub and
// --token.
func TestCleanupCommands(t *testing.T) {
	dsn := storetest.DSN(t)

	code, stdout, stderr := runCLI(t, "host", "add", "web-1", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("host add: exit %d, stderr: %s", code, stderr)
	}
	hostSecret := secretOf(t, stdout)

	code, stdout, stderr = runCLI(t, "token", "create", "--name", "operator", "--scopes", "read,act", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("token create: exit %d, stderr: %s", code, stderr)
	}
	apiToken := secretOf(t, stdout)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done, _ := startHub(t, ctx, "hub", "--database-url", dsn, "--listen", "127.0.0.1:0")
	base := "http://" + addr
	t.Cleanup(func() { cancel(); waitExit(t, done) })

	reportOnline(t, base, hostSecret)

	code, stdout, stderr = runCLI(t, "cleanup", "add",
		"--hub", base, "--token", apiToken, "--host", "web-1", "--kinds", "images,volumes", "--every", "24h", "--when-disk-over", "85")
	if code != exitOK {
		t.Fatalf("cleanup add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "cleanup schedule") || !strings.Contains(stdout, "images,volumes") ||
		!strings.Contains(stdout, "every 24h") || !strings.Contains(stdout, "over 85%") {
		t.Errorf("cleanup add printed:\n%s", stdout)
	}
	// The id is the first number after "cleanup schedule ".
	fields := strings.Fields(stdout)
	if len(fields) < 3 {
		t.Fatalf("cleanup add printed too little:\n%s", stdout)
	}
	id := fields[2]
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		t.Fatalf("cleanup add did not print a schedule id:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "cleanup", "list", "--hub", base, "--token", apiToken)
	if code != exitOK {
		t.Fatalf("cleanup list: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "web-1") || !strings.Contains(stdout, "images,volumes") || !strings.Contains(stdout, "85%") {
		t.Errorf("cleanup list printed:\n%s", stdout)
	}

	seen := answerOneCommand(t, base, hostSecret, model.CommandResult{
		OK: true, Output: "images: 100 bytes reclaimed\nvolumes: 0 bytes reclaimed",
	})
	code, stdout, stderr = runCLI(t, "cleanup", "run", "--hub", base, "--token", apiToken, "--host", "web-1", "--kinds", "images,volumes")
	if code != exitOK {
		t.Fatalf("cleanup run: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "images: 100 bytes reclaimed") {
		t.Errorf("cleanup run printed:\n%s", stdout)
	}
	cmd := <-seen
	if cmd.Kind != model.DockerPrune || cmd.Target != "images:volumes" {
		t.Errorf("the agent was handed %+v, want a docker_prune of images:volumes", cmd)
	}

	// Removed without --host: cleanup remove has to find which host holds it.
	code, stdout, stderr = runCLI(t, "cleanup", "remove", id, "--hub", base, "--token", apiToken)
	if code != exitOK {
		t.Fatalf("cleanup remove: exit %d, stderr: %s", code, stderr)
	}
	if got := strings.TrimSpace(stdout); got != "removed "+id {
		t.Errorf("cleanup remove printed %q, want %q", got, "removed "+id)
	}

	code, stdout, stderr = runCLI(t, "cleanup", "list", "--hub", base, "--token", apiToken)
	if code != exitOK {
		t.Fatalf("cleanup list: exit %d, stderr: %s", code, stderr)
	}
	if strings.Contains(stdout, "web-1") {
		t.Errorf("cleanup list still shows the removed schedule's host:\n%s", stdout)
	}
}

// TestCleanupUsageErrors checks that a mistake in the invocation -- a
// missing flag, an --every that is not a whole number of hours -- is a
// usage error (exit 2), never a request against a hub that was never named.
func TestCleanupUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"add with no hub", []string{"cleanup", "add", "--token", "t", "--host", "h", "--kinds", "images", "--every", "24h"}},
		{"add with no token", []string{"cleanup", "add", "--hub", "http://x", "--host", "h", "--kinds", "images", "--every", "24h"}},
		{"add with no host", []string{"cleanup", "add", "--hub", "http://x", "--token", "t", "--kinds", "images", "--every", "24h"}},
		{"add with no kinds", []string{"cleanup", "add", "--hub", "http://x", "--token", "t", "--host", "h", "--every", "24h"}},
		{"add with no every", []string{"cleanup", "add", "--hub", "http://x", "--token", "t", "--host", "h", "--kinds", "images"}},
		{"add with a fractional every", []string{"cleanup", "add", "--hub", "http://x", "--token", "t", "--host", "h", "--kinds", "images", "--every", "90m"}},
		{"run with no kinds", []string{"cleanup", "run", "--hub", "http://x", "--token", "t", "--host", "h"}},
		{"unknown subcommand", []string{"cleanup", "frobnicate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Env vars a developer's shell might carry must not silently
			// supply what the test means to leave out.
			t.Setenv("MACHINATOR_HUB_URL", "")
			t.Setenv("MACHINATOR_API_TOKEN", "")
			code, _, stderr := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d (usage error); stderr: %s", code, exitUsage, stderr)
			}
		})
	}
}
