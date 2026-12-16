package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// newRemoteTestHub builds a store on a fresh database, a secrets key (a
// deploy resolves variables even when none are set), a host, a read token
// and a read+act token, and serves api.New over httptest.
func newRemoteTestHub(t *testing.T) *remoteTestHub {
	t.Helper()
	st, _, org := storetest.OrgFixture(t)

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	if err := st.UseSecretsKey(base64.StdEncoding.EncodeToString(key)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}

	svc := hub.New(st, hub.Config{
		CommandTimeout: 300 * time.Millisecond,
		LogsTimeout:    300 * time.Millisecond,
		DeployTimeout:  2 * time.Second,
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

func TestRemoteRestart(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	seen := answerOneCommand(t, h.server.URL, h.hostSecret, model.CommandResult{OK: true, Output: "restarted nginx"})
	code, stdout, stderr := runCLI(t, "remote", "restart", "web-1", "nginx.service",
		"--hub", h.server.URL, "--token", h.actToken)
	if code != exitOK {
		t.Fatalf("remote restart: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "restarted nginx") {
		t.Errorf("remote restart printed:\n%s", stdout)
	}
	cmd := <-seen
	if cmd.Kind != model.RestartUnit || cmd.Target != "nginx.service" {
		t.Errorf("the agent was handed %+v, want a restart_unit of nginx.service", cmd)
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

// TestRemoteLogsUnitFlag checks that --unit forces a target with no systemd
// suffix to be read as a unit rather than a container.
func TestRemoteLogsUnitFlag(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	seen := answerOneCommand(t, h.server.URL, h.hostSecret, model.CommandResult{OK: true, Output: "unit log lines"})
	code, stdout, stderr := runCLI(t, "remote", "logs", "web-1", "app", "--unit",
		"--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote logs --unit: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "unit log lines") {
		t.Errorf("remote logs --unit printed:\n%s", stdout)
	}
	cmd := <-seen
	if cmd.Kind != model.UnitLogs || cmd.Target != "app" {
		t.Errorf("the agent was handed %+v, want a unit_logs of app", cmd)
	}
}

// TestRemoteDeployAndDeployments sets up a project, environment and
// application directly on the store -- the CLI's own management commands
// would work here too, but the store is already in hand -- and drives the
// deploy and its history entirely over --hub and --token, the way an
// operator without a database connection would.
func TestRemoteDeployAndDeployments(t *testing.T) {
	h := newRemoteTestHub(t)
	ctx := context.Background()

	project, err := h.org.AddProject(ctx, "acme", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	envs, err := h.org.ListEnvironments(ctx, project.ID)
	if err != nil || len(envs) == 0 {
		t.Fatalf("ListEnvironments: %v, %+v", err, envs)
	}
	app, err := h.org.AddApplication(ctx, model.Application{
		ProjectID: project.ID, EnvironmentID: envs[0].ID, Name: "web",
		Kind: model.KindCompose, Source: model.SourceOf(model.KindCompose, "main"),
		Hosts: []string{h.host.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}

	code, stdout, stderr := runCLI(t, "remote", "deploy", "web",
		"--project", project.Name, "--env", envs[0].Name, "--hub", h.server.URL, "--token", h.actToken)
	if code != exitOK {
		t.Fatalf("remote deploy: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "web-1") || !strings.Contains(stdout, "queued") {
		t.Errorf("remote deploy printed:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "remote", "deployments", app.Name,
		"--project", project.Name, "--env", envs[0].Name, "--hub", h.server.URL, "--token", h.readToken)
	if code != exitOK {
		t.Fatalf("remote deployments: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "web-1") {
		t.Errorf("remote deployments printed:\n%s", stdout)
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

// TestRemoteRestartJSONFailsOnFailedCommand checks that --json still fails
// the process when the hub answers 200 with a CommandResult whose OK is
// false: the JSON is printed either way, but a caller scripting on the exit
// code must see the same failure the table output already reports.
func TestRemoteRestartJSONFailsOnFailedCommand(t *testing.T) {
	h := newRemoteTestHub(t)
	reportOnline(t, h.server.URL, h.hostSecret)

	answerOneCommand(t, h.server.URL, h.hostSecret, model.CommandResult{OK: false, Error: "no such unit"})
	code, stdout, stderr := runCLI(t, "remote", "restart", "web-1", "nginx.service",
		"--hub", h.server.URL, "--token", h.actToken, "--json")
	if code == exitOK {
		t.Fatalf("remote restart --json on a failed command: exit %d, want non-zero; stdout: %s", code, stdout)
	}
	if !strings.Contains(stdout, `"ok": false`) {
		t.Errorf("remote restart --json printed:\n%s, want the JSON body even though it failed", stdout)
	}
	if !strings.Contains(stderr, "no such unit") {
		t.Errorf("remote restart --json stderr = %q, want it to name the failure", stderr)
	}
}

// TestRemoteLogsJSONFailsOnFailedCommand is
// TestRemoteRestartJSONFailsOnFailedCommand for logs.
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
		{"restart with no target", []string{"remote", "restart", "web-1", "--hub", "http://x", "--token", "t"}},
		{"deploy with no project", []string{"remote", "deploy", "app", "--env", "e", "--hub", "http://x", "--token", "t"}},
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

// stacksStub is a hub that answers the stacks and cleanup routes with canned bodies, records the paths and the
// bearer of every request, and answers 404 for a host named "missing".
type stacksStub struct {
	url    string
	mu     sync.Mutex
	paths  []string
	bearer []string
}

func newStacksStub(t *testing.T, stacksBody, cleanupBody string) *stacksStub {
	t.Helper()
	s := &stacksStub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.bearer = append(s.bearer, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/hosts/web-1/stacks":
			fmt.Fprint(w, stacksBody)
		case "/api/hosts/web-1/cleanup":
			fmt.Fprint(w, cleanupBody)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"not found"}`)
		}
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
	const cleanup = `[{"id": 1, "host_id": "h1", "kinds": ["images", "containers"], "every_hours": 24,
  "when_disk_over": 85, "enabled": true}]`
	tests := []struct {
		name          string
		stacks, prune string
		args          []string
		wantCode      int
		want          []string
		wantPaths     []string
		wantStdout    string // exact, when set
		wantStderr    string
	}{
		{name: "the stacks and then the schedules", stacks: stacks, prune: cleanup, args: []string{"web-1"},
			want: []string{"PROJECT", "shop     discovered   partial  db,web", "blog     application  running  -",
				"images,containers every 24h or when the disk is over 85%"},
			wantPaths: []string{"/api/hosts/web-1/stacks", "/api/hosts/web-1/cleanup"}},
		{name: "an empty host", stacks: `[]`, prune: `[]`, args: []string{"web-1"},
			want:      []string{"no stacks", "no cleanup schedules"},
			wantPaths: []string{"/api/hosts/web-1/stacks", "/api/hosts/web-1/cleanup"}},
		{name: "json is the stacks body alone", stacks: "[\n  {\n    \"project\": \"shop\"\n  }\n]", prune: cleanup,
			args: []string{"web-1", "--json"}, wantStdout: "[\n  {\n    \"project\": \"shop\"\n  }\n]\n",
			wantPaths: []string{"/api/hosts/web-1/stacks"}},
		{name: "a host that is not there", stacks: stacks, prune: cleanup, args: []string{"missing"},
			wantCode: exitError, wantStderr: "not found", wantPaths: []string{"/api/hosts/missing/stacks"}},
		{name: "no host", stacks: stacks, prune: cleanup, args: nil, wantCode: exitUsage,
			wantStderr: "exactly one host", wantPaths: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hub := newStacksStub(t, tt.stacks, tt.prune)
			args := append([]string{"remote", "stacks"}, tt.args...)
			args = append(args, "--hub", hub.url, "--token", "tok")
			code, stdout, stderr := runCLI(t, args...)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d, stderr: %s", code, tt.wantCode, stderr)
			}
			if tt.wantStdout != "" && stdout != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout, tt.wantStdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout does not contain %q:\n%s", want, stdout)
				}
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
