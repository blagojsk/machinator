package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/api"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// remoteTestVersion is what every test hub in this file reports through
// GET /version, distinct from the CLI's own "dev" default so a test cannot
// be fooled by a coincidental match.
const remoteTestVersion = "v-remote-test"

// remoteTestHub is a hub reachable the way `mach remote` reaches a real
// one -- over HTTP, with an API token -- built from api.New over a real
// Service, the way the testing spec's rules ask for the remote CLI's own
// tests: an httptest server rather than a spawned `mach hub` process, since
// nothing here needs the ticker or the signal handling that comes with one.
type remoteTestHub struct {
	t          *testing.T
	server     *httptest.Server
	svc        *hub.Service
	org        *store.OrgStore
	host       model.Host
	hostSecret string
	readToken  string
	actToken   string
}

// newRemoteTestHub builds a store on a fresh database, a host, a read token
// and a read+act token, and serves api.New over httptest.
func newRemoteTestHub(t *testing.T) *remoteTestHub {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)

	svc := hub.New(st, hub.Config{
		CommandTimeout: 300 * time.Millisecond,
		LogsTimeout:    300 * time.Millisecond,
	}, nil)

	ctx := context.Background()
	host, hostSecret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	_, readSecret, err := org.CreateToken(ctx, "reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(reader): %v", err)
	}
	_, actSecret, err := org.CreateToken(ctx, "actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(actor): %v", err)
	}

	server := httptest.NewServer(api.New(svc, remoteTestVersion, nil))
	t.Cleanup(server.Close)

	return &remoteTestHub{
		t: t, server: server, svc: svc, org: org,
		host: host, hostSecret: hostSecret, readToken: readSecret, actToken: actSecret,
	}
}

func TestRemoteHostsAndHost(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	code, stdout, stderr := runCLI(t, "remote", "hosts", "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote hosts: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "web-1") || !strings.Contains(stdout, "yes") {
		t.Errorf("remote hosts printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "remote", "host", "web-1", "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote host: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "web-1") {
		t.Errorf("remote host printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "remote", "hosts", "--hub", h.server.URL, "--token", h.readToken, "--json")
	if code != exitOK {
		t.Fatalf("remote hosts --json: exit %d, stderr: %s", code, stderr)
	}
	var hosts []model.Host
	if err := json.Unmarshal([]byte(stdout), &hosts); err != nil {
		t.Fatalf("remote hosts --json did not print valid JSON: %v\n%s", err, stdout)
	}
	if len(hosts) != 1 || hosts[0].Name != "web-1" {
		t.Errorf("remote hosts --json = %+v, want one host named web-1", hosts)
	}
}

func TestRemoteOverview(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	code, stdout, stderr := runCLI(t, "remote", "overview", "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote overview: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "hosts online") {
		t.Errorf("remote overview printed:\n%s", stdout)
	}
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, "hosts online") && !strings.Contains(line, "1") {
			t.Errorf("hosts online line = %q, want it to carry 1", line)
		}
	}
}

func TestRemoteEvents(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	code, stdout, stderr := runCLI(t, "remote", "events", "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote events: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, model.EventHostOnline) {
		t.Errorf("remote events printed:\n%s, want it to include %s", stdout, model.EventHostOnline)
	}
}

// TestRemoteLogsPicksContainerByDefault checks that a target with no
// systemd-style suffix is read as a container, the default targetPath and
// looksLikeUnit apply without --unit.
func TestRemoteLogsPicksContainerByDefault(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	seen := answerOneCommand(t, h.server.URL, h.hostSecret, model.CommandResult{OK: true, Output: "container log lines"})
	code, stdout, stderr := runCLI(t, "remote", "logs", "web-1", "app",
		"--since", "30m", "--match", "error", "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote logs: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "container log lines") {
		t.Errorf("remote logs printed:\n%s", stdout)
	}
	cmd := <-seen
	if cmd.Kind != model.ContainerLogs || cmd.Target != "app" || cmd.Since != "30m" || cmd.Match != "error" {
		t.Errorf("the agent was handed %+v, want a container_logs of app since=30m match=error", cmd)
	}
}

// TestRemoteLogsReadsAUnit checks that a target with a systemd suffix is read as a unit, and that --unit does the
// same for one without.
func TestRemoteLogsReadsAUnit(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"by its suffix", []string{"app.service"}, "app.service"},
		{"by --unit", []string{"app", "--unit"}, "app"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newRemoteTestHub(t)
			reportOnline(t, h.server.URL, h.hostSecret)

			seen := answerOneCommand(t, h.server.URL, h.hostSecret,
				model.CommandResult{OK: true, Output: "unit log lines"})
			args := append([]string{"remote", "logs", "web-1"}, tt.args...)
			code, stdout, stderr := runCLI(t, append(args, "--hub", h.server.URL, "--token", h.readToken)...)
			if code != exitOK {
				t.Fatalf("remote logs: exit %d, stderr: %s", code, stderr)
			}
			if !strings.Contains(stdout, "unit log lines") {
				t.Errorf("remote logs printed:\n%s", stdout)
			}
			cmd := <-seen
			if cmd.Kind != model.UnitLogs || cmd.Target != tt.want {
				t.Errorf("the agent was handed %+v, want a unit_logs of %s", cmd, tt.want)
			}
		})
	}
}

// TestRemoteOpenAPI checks that the document is fetched the same way as
// every other subcommand, --hub and --token both: the document sits behind
// the read door like any other non-agent /api/* route.
func TestRemoteOpenAPI(t *testing.T) {
	h := newRemoteTestHub(t)

	code, stdout, stderr := runCLI(t, "remote", "openapi", "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote openapi: exit %d, stderr: %s", code, stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("remote openapi did not print valid JSON: %v\n%s", err, stdout)
	}
	if doc["openapi"] != "3.1.0" {
		t.Errorf("openapi = %v, want 3.1.0", doc["openapi"])
	}
}

// TestRemoteLogsJSONFailsOnFailedCommand checks that --json still fails the process when the hub answers 200 with a
// CommandResult whose OK is false: the JSON is printed either way, but a caller scripting on the exit code must see
// the same failure the table output already reports.
func TestRemoteLogsJSONFailsOnFailedCommand(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	answerOneCommand(t, h.server.URL, h.hostSecret, model.CommandResult{OK: false, Error: "no such container"})
	code, stdout, stderr := runCLI(t, "remote", "logs", "web-1", "app",
		"--hub", h.server.URL, "--token", h.readToken, "--json")
	if code == exitOK {
		t.Fatalf("remote logs --json on a failed command: exit %d, want non-zero; stdout: %s", code, stdout)
	}
	if !strings.Contains(stdout, `"ok": false`) {
		t.Errorf("remote logs --json printed:\n%s, want the JSON body even though it failed", stdout)
	}
	if !strings.Contains(stderr, "no such container") {
		t.Errorf("remote logs --json stderr = %q, want it to name the failure", stderr)
	}
}

// TestRemoteTimeoutFlagOverridesDefault checks that --timeout really reaches
// the HTTP client: against a server that never answers, the CLI gives up
// around the small timeout given rather than waiting out
// defaultRemoteTimeout, which this test would rather not sit through.
func TestRemoteTimeoutFlagOverridesDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	start := time.Now()
	code, _, stderr := runCLI(t, "remote", "hosts", "--hub", server.URL, "--token", "t", "--timeout", "1")
	elapsed := time.Since(start)
	if code == exitOK {
		t.Fatalf("remote hosts with --timeout 1 against a 3s-slow server: exit %d, want a client error", code)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("remote hosts took %s, want it to give up near the 1s --timeout, not wait out the server; stderr: %s",
			elapsed, stderr)
	}
}

// TestRemoteUsageErrors checks that a mistake in the invocation -- a missing
// --hub or --token, an unknown subcommand -- is a usage error (exit 2),
// never a request against a hub that was never named.
func TestRemoteUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"hosts with no hub", []string{"remote", "hosts", "--token", "t"}},
		{"hosts with no token", []string{"remote", "hosts", "--hub", "http://x"}},
		{"logs with no target", []string{"remote", "logs", "web-1", "--hub", "http://x", "--token", "t"}},
		{"openapi with no hub", []string{"remote", "openapi"}},
		{"openapi with no token", []string{"remote", "openapi", "--hub", "http://x"}},
		{"unknown subcommand", []string{"remote", "frobnicate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MACHINATOR_HUB_URL", "")
			t.Setenv("MACHINATOR_API_TOKEN", "")
			code, _, stderr := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d (usage error); stderr: %s", code, exitUsage, stderr)
			}
		})
	}
}

// stacksStub is a hub that answers the stacks route with a canned body, records the paths and the bearer of every
// request, and answers 404 for anything else, a host named "missing" included.
type stacksStub struct {
	url    string
	mu     sync.Mutex
	paths  []string
	bearer []string
}

func newStacksStub(t *testing.T, stacksBody string) *stacksStub {
	t.Helper()
	s := &stacksStub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.bearer = append(s.bearer, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/hosts/web-1/stacks" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"not found"}`)
			return
		}
		fmt.Fprint(w, stacksBody)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func TestRemoteStacks(t *testing.T) {
	const stacks = `[
  {"host_id": "h1", "project": "shop", "environment": "", "owner": "discovered", "state": "partial",
   "services": ["db", "web"], "containers": []},
  {"host_id": "h1", "project": "blog", "environment": "", "owner": "application", "state": "running",
   "services": [], "containers": []}
]`
	tests := []struct {
		name       string
		stacks     string
		args       []string
		wantCode   int
		wantPaths  []string
		wantStdout string
		wantStderr string
	}{
		{name: "the stacks", stacks: stacks, args: []string{"web-1"},
			wantStdout: "PROJECT  OWNER        STATE    SERVICES\n" +
				"shop     discovered   partial  db,web\n" +
				"blog     application  running  -\n",
			wantPaths: []string{"/api/hosts/web-1/stacks"}},
		{name: "an empty host", stacks: `[]`, args: []string{"web-1"}, wantStdout: "no stacks\n",
			wantPaths: []string{"/api/hosts/web-1/stacks"}},
		{name: "json is the stacks body", stacks: "[\n  {\n    \"project\": \"shop\"\n  }\n]",
			args: []string{"web-1", "--json"}, wantStdout: "[\n  {\n    \"project\": \"shop\"\n  }\n]\n",
			wantPaths: []string{"/api/hosts/web-1/stacks"}},
		{name: "a host that is not there", stacks: stacks, args: []string{"missing"},
			wantCode: exitError, wantStderr: "not found", wantPaths: []string{"/api/hosts/missing/stacks"}},
		{name: "no host", stacks: stacks, wantCode: exitUsage, wantStderr: "exactly one host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hub := newStacksStub(t, tt.stacks)
			args := append([]string{"remote", "stacks"}, tt.args...)
			args = append(args, "--hub", hub.url, "--token", "tok")
			code, stdout, stderr := runCLI(t, args...)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d, stderr: %s", code, tt.wantCode, stderr)
			}
			if stdout != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout, tt.wantStdout)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.wantStderr)
			}
			if !slices.Equal(hub.paths, tt.wantPaths) {
				t.Errorf("requests = %v, want %v", hub.paths, tt.wantPaths)
			}
			for _, b := range hub.bearer {
				if b != "Bearer tok" {
					t.Errorf("Authorization = %q, want the bearer token", b)
				}
			}
		})
	}
}

// reportOnline posts one minimal report with hostSecret, which is what
// brings a host online: a log read needs the host polling, and the store's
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
