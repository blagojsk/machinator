package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/agent"
	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/api"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/sshmode"
	"github.com/blagojsk/machinator/internal/hub/sshmode/sshtest"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/hub/uptime"
	"github.com/blagojsk/machinator/internal/hub/web"
	"github.com/blagojsk/machinator/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// e2eSecretsKey is this test's MACHINATOR_SECRETS_KEY: base64 of 32 bytes.
// A literal rather than a random one, because nothing here rotates it and a
// fixed value is one less thing to explain in a failure.
const e2eSecretsKey = "ZTJlLXNlY3JldHMta2V5LWZvci10ZXN0cy0zMmJ5dGU="

// getWithSession fetches one dashboard page as the signed-in viewer and
// returns its body.
func getWithSession(t *testing.T, url string, session *http.Cookie) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("NewRequest(%s): %v", url, err)
	}
	req.AddCookie(session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d, body %s", url, resp.StatusCode, body)
	}
	return string(body)
}

// postWithSession posts one dashboard form as the signed-in viewer and
// returns the status, without following the redirect a write answers with --
// which is itself what the assertion is about.
func postWithSession(t *testing.T, url string, session *http.Cookie) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		t.Fatalf("NewRequest(POST %s): %v", url, err)
	}
	req.AddCookie(session)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp.StatusCode
}

// postFormWithSession posts one dashboard form with values, as a browser does,
// and returns the status and the body -- which for the route that opens a
// terminal is the page the session is typed into.
func postFormWithSession(t *testing.T, target string, form url.Values, session *http.Cookie) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("NewRequest(POST %s): %v", target, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", target, err)
	}
	return resp.StatusCode, string(body)
}

// terminalIDPattern finds a terminal's id in the page that opened it: it is in
// the form's action, which is the only place the session is named.
var terminalIDPattern = regexp.MustCompile(`/ui/terminals/([0-9a-f]+)/input`)

// fakeHost is agent.HostCollector: a fixed HostInfo and a Sample whose disk
// figures a test can move. The mutex is not decoration -- the agent's
// reporter goroutine reads it on every Interval while the test's own
// goroutine calls setDiskPercent.
type fakeHost struct {
	mu        sync.Mutex
	diskUsed  uint64
	diskTotal uint64
}

func newFakeHost() *fakeHost {
	return &fakeHost{diskUsed: 10 << 30, diskTotal: 100 << 30}
}

// Info returns a fixed description of the fake machine, agentVersion and
// all: the hostname is what step 1 of the end-to-end test looks for on the
// host the API reports.
func (f *fakeHost) Info(agentVersion string) model.HostInfo {
	return model.HostInfo{
		Hostname:     "e2e-host.internal",
		OS:           "Ubuntu 24.04",
		Kernel:       "6.8.0-45-generic",
		Arch:         "amd64",
		CPUs:         4,
		MemTotal:     8 << 30,
		AgentVersion: agentVersion,
	}
}

// Sample returns one point-in-time measurement, with the disk figures the
// test currently has set.
func (f *fakeHost) Sample(now time.Time) model.Sample {
	f.mu.Lock()
	defer f.mu.Unlock()
	return model.Sample{
		At:         now,
		CPUPercent: 5,
		MemUsed:    2 << 30,
		MemTotal:   8 << 30,
		DiskUsed:   f.diskUsed,
		DiskTotal:  f.diskTotal,
		Load1:      0.1,
	}
}

// Processes returns none: no end-to-end test in this file exercises the
// process inventory, and agent.HostCollector needs a non-nil, empty slice
// exactly as a real host with no /proc would report one.
func (f *fakeHost) Processes(now time.Time) []model.Process { return []model.Process{} }

// Listeners returns none, for the same reason Processes does.
func (f *fakeHost) Listeners() []model.Listener { return []model.Listener{} }

// setDiskPercent moves how full the fake's root filesystem is, so the hub's
// disk_high / disk_normal threshold has something to cross.
func (f *fakeHost) setDiskPercent(percent float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diskUsed = uint64(float64(f.diskTotal) * percent / 100)
}

// fakeSystemd is agent.SystemdCollector: one unit, nginx.service, whose
// state a test flips, and Restart and Logs calls it records instead of
// running. The mutex guards it against the agent's reporter and executor
// goroutines racing the test's own.
type fakeSystemd struct {
	mu            sync.Mutex
	activeState   string
	subState      string
	restartCalls  []string
	verbCalls     []string
	restartOutput string
	logsCalls     []logCall
	tailCalls     []logCall
	logsOutput    string
}

// logCall is one call to a fake collector's Logs, recording every argument a
// test might want to assert the hub forwarded.
type logCall struct {
	lines        int
	since, match string
}

func newFakeSystemd() *fakeSystemd {
	return &fakeSystemd{
		activeState:   "active",
		subState:      "running",
		restartOutput: "Restarted nginx.service",
		logsOutput:    "-- Logs begin --\nnginx.service: started\n",
	}
}

func (f *fakeSystemd) Available(context.Context) bool { return true }

// Units reports the one unit this fake carries, in whatever state the test
// last set it to.
func (f *fakeSystemd) Units(context.Context) ([]model.Unit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []model.Unit{{
		Name:        "nginx.service",
		Description: "A high performance web server",
		LoadState:   "loaded",
		ActiveState: f.activeState,
		SubState:    f.subState,
	}}, nil
}

// setFailed flips nginx.service to the state the hub reads as a failure, or
// back to healthy, the way a real crash or restart would change what
// systemctl reports.
func (f *fakeSystemd) setFailed(failed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed {
		f.activeState, f.subState = "failed", "failed"
		return
	}
	f.activeState, f.subState = "active", "running"
}

// Restart records the call and returns the canned output; it never changes
// the unit's own state, so a test can tell a command reaching the host apart
// from the host actually recovering.
func (f *fakeSystemd) Restart(_ context.Context, unit string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restartCalls = append(f.restartCalls, unit)
	return f.restartOutput, nil
}

// verb records a start, stop, enable or disable as "<verb> <unit>" and, like Restart, leaves the unit's state alone.
func (f *fakeSystemd) verb(verb, unit string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verbCalls = append(f.verbCalls, verb+" "+unit)
	return verb + " " + unit, nil
}

func (f *fakeSystemd) Start(_ context.Context, unit string) (string, error) {
	return f.verb("start", unit)
}
func (f *fakeSystemd) Stop(_ context.Context, unit string) (string, error) {
	return f.verb("stop", unit)
}
func (f *fakeSystemd) Enable(_ context.Context, unit string) (string, error) {
	return f.verb("enable", unit)
}
func (f *fakeSystemd) Disable(_ context.Context, unit string) (string, error) {
	return f.verb("disable", unit)
}

// verbs returns a copy of every "<verb> <unit>" the fake was asked for, in order.
func (f *fakeSystemd) verbs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.verbCalls...)
}

// Logs records the requested arguments and returns the canned output.
func (f *fakeSystemd) Logs(_ context.Context, unit string, lines int, since, match string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logsCalls = append(f.logsCalls, logCall{lines: lines, since: since, match: match})
	return f.logsOutput, nil
}

// Tail is the follow half of Logs: it writes a line, then keeps writing one
// every so often until the context ends or the write fails, which is what
// `journalctl -f` does and what the whole streaming path has to carry.
func (f *fakeSystemd) Tail(ctx context.Context, unit string, lines int, since, match string, w io.Writer) error {
	f.mu.Lock()
	f.tailCalls = append(f.tailCalls, logCall{lines: lines, since: since, match: match})
	f.mu.Unlock()
	for n := 0; ; n++ {
		if _, err := fmt.Fprintf(w, "%s is following: line %d\n", unit, n); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// restarts returns a copy of every unit name Restart was called with, in
// order.
func (f *fakeSystemd) restarts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.restartCalls))
	copy(out, f.restartCalls)
	return out
}

// tailRequests returns a copy of every call Tail was made with, in order.
func (f *fakeSystemd) tailRequests() []logCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]logCall(nil), f.tailCalls...)
}

// logLineRequests returns a copy of every call Logs was made with, in order.
func (f *fakeSystemd) logLineRequests() []logCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]logCall, len(f.logsCalls))
	copy(out, f.logsCalls)
	return out
}

// fakeDocker is agent.DockerCollector: one container carrying the labels a
// compose-based deployment tool leaves on it, so the report the agent posts
// is what step 8a's discovered-applications check reads back through
// GET /api/hosts/{host}/discovered. Restart and Logs are never exercised
// here and just satisfy the interface; Prune always fails every kind it is
// asked for, which is what the runbook test's own second step relies on to
// prove a plan fails after its first step already ran.
//
// The compose project has two containers, and dbDown, when set, exits the second: that is how a test takes a stack
// from running to partial. The web container answers a Docker health check, healthy until webUnhealthy is set.
// While extras is set three more containers run: job, a one-off without a restart policy, and cache and queue, which
// have one.
type fakeDocker struct{ dbDown, webUnhealthy, extras *atomic.Bool }

func (fakeDocker) Available(context.Context) bool { return true }

func (d fakeDocker) Containers(context.Context) ([]model.Container, error) {
	dbState, dbStatus := "running", "Up 3 hours"
	if d.dbDown != nil && d.dbDown.Load() {
		dbState, dbStatus = "exited", "Exited (1) 2 seconds ago"
	}
	containers := []model.Container{
		{ID: "storefront-db", Name: "storefront-db", Image: "postgres:19", State: dbState, Status: dbStatus,
			Labels: map[string]string{
				"com.docker.compose.project": "storefront",
				"com.docker.compose.service": "db",
			}},
		{ID: "storefront-web", Name: "storefront-web", Image: "nginx:1.27", State: "running", Status: "Up 3 hours",
			Labels: map[string]string{
				"com.docker.compose.project": "storefront",
				"com.docker.compose.service": "web",
			}},
	}
	if d.extras != nil && d.extras.Load() {
		for _, name := range []string{"job", "cache", "queue"} {
			containers = append(containers, model.Container{ID: name, Name: name, Image: "alpine", State: "running",
				Status: "Up 3 seconds"})
		}
	}
	return containers, nil
}

func (d fakeDocker) Stats(_ context.Context, id string) (model.ContainerSample, model.ContainerInspect, error) {
	switch id {
	case "job":
		return model.ContainerSample{}, model.ContainerInspect{RestartPolicy: "no"}, nil
	case "cache", "queue":
		return model.ContainerSample{}, model.ContainerInspect{RestartPolicy: "always"}, nil
	case "storefront-db":
		return model.ContainerSample{}, model.ContainerInspect{}, nil
	}
	if d.webUnhealthy != nil && d.webUnhealthy.Load() {
		return model.ContainerSample{}, model.ContainerInspect{Health: model.HealthUnhealthy}, nil
	}
	return model.ContainerSample{}, model.ContainerInspect{Health: model.HealthHealthy}, nil
}

func (fakeDocker) Exit(context.Context, string) (model.ContainerExit, error) {
	return model.ContainerExit{Code: 1}, nil
}

func (fakeDocker) Restart(_ context.Context, nameOrID string) (string, error) {
	return "restarted " + nameOrID, nil
}

func (fakeDocker) Start(_ context.Context, nameOrID string) (string, error) {
	return "started " + nameOrID, nil
}

func (fakeDocker) Stop(_ context.Context, nameOrID string) (string, error) {
	return "stopped " + nameOrID, nil
}

func (fakeDocker) StartStack(_ context.Context, project string) (string, error) {
	return "started stack " + project, nil
}

func (fakeDocker) StopStack(_ context.Context, project string) (string, error) {
	return "stopped stack " + project, nil
}

func (fakeDocker) RestartStack(_ context.Context, project string) (string, error) {
	return "restarted stack " + project, nil
}

func (fakeDocker) Logs(context.Context, string, int, string, string) (string, error) {
	return "", nil
}

// Tail writes one line and returns: the streaming path has its own coverage
// through fakeSystemd, and this fake exists for the container inventory.
func (fakeDocker) Tail(_ context.Context, nameOrID string, _ int, _, _ string, w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s: nothing more\n", nameOrID)
	return err
}

func (fakeDocker) Prune(_ context.Context, kinds []model.PruneKind) []model.PruneResult {
	out := make([]model.PruneResult, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, model.PruneResult{Kind: k, Error: "prune not available in this fake"})
	}
	return out
}

// fakeTerminal is agent.TerminalOpener: the shell every other test of this
// path fakes with `cat`. It prints a prompt, echoes whatever is typed into it
// the way a pty's own echo does, and ends when the hub ends the session --
// which is what a real `script -qfc /bin/sh` looks like from the hub's side,
// without needing util-linux on whatever is running the suite.
type fakeTerminal struct {
	mu        sync.Mutex
	container string
	opened    bool
}

// Open writes the prompt, then copies its input to its output until the hub
// ends the session and the input channel closes with it.
func (f *fakeTerminal) Open(ctx context.Context, container string, _, _ int, in io.Reader, out io.Writer) error {
	f.mu.Lock()
	f.container = container
	f.opened = true
	f.mu.Unlock()
	if _, err := out.Write([]byte("e2e-shell $ ")); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, in)
		done <- err
	}()
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	}
}

// wasOpened reports whether a shell was asked for, and in which container.
func (f *fakeTerminal) wasOpened() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opened, f.container
}

// fakeDeployer is agent.DeployExecutor: it records the spec the hub sent and
// answers with whatever the test has set, so the end-to-end path under test
// is the hub's -- queue, command, result, row, event -- and not git's.
type fakeDeployer struct {
	mu          sync.Mutex
	deploys     []model.DeploySpec
	rollbacks   []model.DeploySpec
	builds      []model.DeploySpec
	tasks       []model.TaskSpec
	removed     []string
	removedApps []model.DeploySpec
	commit      string
	images      map[string]string
}

func newFakeDeployer() *fakeDeployer {
	return &fakeDeployer{commit: "1111111111111111111111111111111111111111", images: map[string]string{"web": "nginx@sha256:one"}}
}

func (f *fakeDeployer) Deploy(_ context.Context, spec model.DeploySpec, _ io.Writer) (string, string, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deploys = append(f.deploys, spec)
	return "$ docker compose -f compose.yml up -d\nstarted\n", f.commit, f.images, nil
}

func (f *fakeDeployer) Rollback(_ context.Context, spec model.DeploySpec, _ io.Writer) (string, string, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rollbacks = append(f.rollbacks, spec)
	return "$ docker compose -f compose.yml -f machinator.rollback.yml up -d\nstarted\n", spec.Commit, spec.ImageSet, nil
}

func (f *fakeDeployer) Build(_ context.Context, spec model.DeploySpec, _ io.Writer) (string, string, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builds = append(f.builds, spec)
	return "$ docker build -t " + spec.ImageRepository + "\n$ docker push\n", f.commit,
		map[string]string{spec.ApplicationName: spec.ImageRepository + "@sha256:built"}, nil
}

func (f *fakeDeployer) RemoveDatabase(_ context.Context, databaseID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, databaseID)
	return "$ docker rm --force --volumes " + model.DatabaseContainer(databaseID) + "\n", nil
}

func (f *fakeDeployer) RemoveApplication(_ context.Context, spec model.DeploySpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedApps = append(f.removedApps, spec)
	return "$ docker compose -p " + spec.ApplicationName + " down --volumes --remove-orphans\n", nil
}

// removals returns copies of every spec a remove_application was handed.
func (f *fakeDeployer) removals() []model.DeploySpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.DeploySpec(nil), f.removedApps...)
}

func (f *fakeDeployer) RunTask(_ context.Context, spec model.TaskSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, spec)
	return "ran " + strings.Join(spec.Argv, " ") + "\n", nil
}

// taskSpecs is what the agent was asked to run, copied under the lock so a
// test reads it while the agent is still running.
func (f *fakeDeployer) taskSpecs() []model.TaskSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.TaskSpec(nil), f.tasks...)
}

// next moves what the fake will report for the deploys after this one, the
// way a second commit would.
func (f *fakeDeployer) next(commit string, images map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commit, f.images = commit, images
}

// fakeProxy is agent.ProxyConfigurer: it records the whole route set the hub
// sent and answers with a canned log and hash, so the assertions can read
// what a real Caddyfile would have been rendered from.
type fakeProxy struct {
	mu    sync.Mutex
	specs []model.ProxySpec
}

func (f *fakeProxy) Configure(_ context.Context, spec model.ProxySpec) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, spec)
	return "$ docker run machinator-proxy\nstarted\n", "e2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee2ee", nil
}

// fakeTunnel is agent.TunnelConfigurer: it records every tunnel and every key
// set the hub sent, so the assertions can read what a real cloudflared
// container or authorized_keys file would have been built from. Nothing here
// dials a relay.
type fakeTunnel struct {
	mu      sync.Mutex
	tunnels []model.TunnelSpec
	relays  []model.RelaySpec
}

func (f *fakeTunnel) Configure(_ context.Context, spec model.TunnelSpec) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tunnels = append(f.tunnels, spec)
	return "$ docker run machinator-tunnel\nstarted\n", model.StackRevisionEnvFile, nil
}

func (f *fakeTunnel) ConfigureRelay(_ context.Context, spec model.RelaySpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relays = append(f.relays, spec)
	return "# wrote authorized_keys\n", nil
}

// latest is the newest route set the hub sent, and whether one has arrived.
// fakeEngines is agent.EnginesCollector: it holds the configuration it was sent and reads every nginx target it
// holds as answering with the same fixed counters.
type fakeEngines struct {
	mu   sync.Mutex
	spec model.EnginesSpec
}

func (f *fakeEngines) Configure(spec model.EnginesSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spec = spec
}

func (f *fakeEngines) Revision() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spec.Revision
}

func (f *fakeEngines) Collect(context.Context) []model.EngineSample {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []model.EngineSample
	for _, t := range f.spec.Targets {
		out = append(out, model.EngineSample{TargetID: t.ID, Kind: t.Kind, At: time.Now().UTC(), Present: true,
			Nginx: &model.NginxSample{ActiveConnections: 5, Requests: 42}})
	}
	return out
}

func (f *fakeEngines) targets() []model.EngineTargetSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.EngineTargetSpec(nil), f.spec.Targets...)
}

func (f *fakeProxy) latest() (model.ProxySpec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.specs) == 0 {
		return model.ProxySpec{}, false
	}
	return f.specs[len(f.specs)-1], true
}

// sent returns copies of every spec the fake was handed, deploys first.
func (f *fakeDeployer) sent() (deploys, rollbacks []model.DeploySpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	deploys = append(deploys, f.deploys...)
	rollbacks = append(rollbacks, f.rollbacks...)
	return deploys, rollbacks
}

// fakeGitHub is GitHub for the preview steps: the installation token exchange, the open pull request listing and the
// single read of one. What it lists is the test's to change while the hub polls it.
type fakeGitHub struct {
	mu sync.Mutex
	// open is the listing, as the JSON objects of pull requests; single is what a read of one number answers.
	open   []string
	single map[int]string
	// tokens counts the token exchanges: a poll mints one per source per cycle.
	tokens int
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/access_tokens"):
		g.tokens++
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_e2e_installation_token"}`))
	case r.URL.Path == "/repos/acme/shop/pulls":
		if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte("[]"))
			return
		}
		_, _ = w.Write([]byte("[" + strings.Join(g.open, ",") + "]"))
	case strings.HasPrefix(r.URL.Path, "/repos/acme/shop/pulls/"):
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/repos/acme/shop/pulls/"))
		body, ok := g.single[n]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	default:
		http.NotFound(w, r)
	}
}

func (g *fakeGitHub) set(open []string, single map[int]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open, g.single = open, single
}

// pullObject is a pull request as GitHub sends it, from a branch of acme/shop itself.
func pullObject(number int, state, branch, commit string) string {
	return fmt.Sprintf(`{"number":%d,"state":%q,"head":{"ref":%q,"sha":%q,"repo":{"full_name":"acme/shop"}},`+
		`"base":{"ref":"main","repo":{"full_name":"acme/shop"}}}`, number, state, branch, commit)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// postGitHubEvent posts a webhook the way GitHub does: the event's name in a header and the body signed.
func postGitHubEvent(t *testing.T, target, event, secret string, body []byte) (int, []byte) {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest(POST %s): %v", target, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the answer of %s: %v", target, err)
	}
	return resp.StatusCode, got
}

// fakeBackuper is agent.BackupExecutor: it records the spec it was handed and
// answers as a host with a dump behind it would. Nothing here runs Docker or
// reaches an object store -- what is under test is the whole path from an
// HTTP request through the hub, the command channel and back into the row.
type fakeBackuper struct {
	mu       sync.Mutex
	backups  []model.BackupSpec
	restores []model.BackupSpec
	// failRestore, when set, is the text a restore fails with, and leakLog, when set, is a line every backup log
	// carries: the second is how a test shows it would notice a password in a log.
	failRestore string
	leakLog     string
}

// backupSize is what the fake reports having written, so the row's own
// size_bytes has something exact to be checked against.
const backupSize int64 = 4096

func (f *fakeBackuper) Backup(_ context.Context, spec model.BackupSpec) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.backups = append(f.backups, spec)
	return "$ docker exec ... pg_dump\n# wrote " + spec.Key + "\n" + f.leakLog, backupSize, nil
}

func (f *fakeBackuper) Restore(_ context.Context, spec model.BackupSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restores = append(f.restores, spec)
	if f.failRestore != "" {
		return "$ docker run ...\n", errors.New(f.failRestore)
	}
	return "$ docker run ...\n# the restored copy answered\n", nil
}

func (f *fakeBackuper) Save(context.Context, model.BackupSpec) (string, error) { return "OK\n", nil }

// sent returns copies of every spec the fake was handed, backups first.
func (f *fakeBackuper) sent() (backups, restores []model.BackupSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	backups = append(backups, f.backups...)
	restores = append(restores, f.restores...)
	return backups, restores
}

// webhookRecorder stands in for Slack, Discord or ntfy: it decodes every
// POST as an alert.Payload and remembers it in order.
type webhookRecorder struct {
	mu       sync.Mutex
	payloads []alert.Payload
}

func (w *webhookRecorder) handle(rw http.ResponseWriter, r *http.Request) {
	var p alert.Payload
	_ = json.NewDecoder(r.Body).Decode(&p)
	w.mu.Lock()
	w.payloads = append(w.payloads, p)
	w.mu.Unlock()
	rw.WriteHeader(http.StatusOK)
}

func (w *webhookRecorder) snapshot() []alert.Payload {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]alert.Payload, len(w.payloads))
	copy(out, w.payloads)
	return out
}

// bearerRoundTripper adds one header to every request, standing in for how
// an MCP client or an agent is actually configured against a hub: a bearer
// token and nothing else.
type bearerRoundTripper struct {
	token string
}

func (rt bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+rt.token)
	return http.DefaultTransport.RoundTrip(req)
}

// doRequest sends one request, bearing token when it is not empty, and
// returns the status and the whole body. Every HTTP assertion in this file
// goes through it, which is what keeps each step reading like a client and
// not like a handler test reaching past its own front door.
func doRequest(t *testing.T, method, url, token string, body []byte) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, url, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body from %s %s: %v", method, url, err)
	}
	return resp.StatusCode, got
}

// postSigned is doRequest for the one endpoint that carries no bearer token:
// a deploy webhook, whose credential is the signature over its own body.
func postSigned(t *testing.T, url, signature string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest(POST %s): %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body from POST %s: %v", url, err)
	}
	return resp.StatusCode, got
}

// signIn drives the dashboard's own sign-in form -- POST /login with the
// email and password fields it reads -- and returns the session cookie it
// sets, the way a browser would carry it into the next request.
func signIn(t *testing.T, baseURL, email, password string) *http.Cookie {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.PostForm(baseURL+"/login", url.Values{"email": {email}, "password": {password}})
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /login: status %d, body %s", resp.StatusCode, body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "machinator_session" {
			return c
		}
	}
	t.Fatal("POST /login: no session cookie in the response")
	return nil
}

// pollUntil GETs url with token every 20ms, decoding a 200 body as T, until
// cond reports true or timeout elapses. It is the one shape every polling
// assertion in this file needs: the hub's own goroutines -- ingest, the
// checker, the notifier -- run concurrently with the test, so nothing here
// waits on a fixed sleep for something that might land sooner or later.
func pollUntil[T any](t *testing.T, url, token string, timeout time.Duration, cond func(T) bool) T {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastBody []byte
	for time.Now().Before(deadline) {
		status, body := doRequest(t, http.MethodGet, url, token, nil)
		if status == http.StatusOK {
			var v T
			if err := json.Unmarshal(body, &v); err == nil {
				lastBody = body
				if cond(v) {
					return v
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out polling %s; last body = %s", url, lastBody)
	var zero T
	return zero
}

// waitForProxySpec waits until the agent has been sent at least n route
// sets and returns the newest. Configuring a proxy runs on a goroutine the
// request that asked for it does not wait on, so this is the deadline every
// assertion about one goes through.
func waitForProxySpec(t *testing.T, p *fakeProxy, n int, timeout time.Duration) model.ProxySpec {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		count := len(p.specs)
		p.mu.Unlock()
		if count >= n {
			spec, _ := p.latest()
			return spec
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the agent was sent fewer than %d route sets inside %s", n, timeout)
	return model.ProxySpec{}
}

// waitForTunnelSpec waits until the agent has been sent at least n tunnels and
// returns the newest. Configuring a tunnel runs on a goroutine the request
// that asked for it does not wait on, exactly as a proxy's does.
func waitForTunnelSpec(t *testing.T, f *fakeTunnel, n int, timeout time.Duration) model.TunnelSpec {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		count := len(f.tunnels)
		var newest model.TunnelSpec
		if count > 0 {
			newest = f.tunnels[count-1]
		}
		f.mu.Unlock()
		if count >= n {
			return newest
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the agent was sent fewer than %d tunnel(s) inside %s", n, timeout)
	return model.TunnelSpec{}
}

// fakeTunnelProvider is hub/tunnel.Provider: the Cloudflare account the hub
// would have created a tunnel in, recorded rather than reached. Nothing in
// this test talks to Cloudflare, which is also why the tunnels spec and the
// change verify-cloudflare-tunnel say the provider is unverified against a
// real account.
type fakeTunnelProvider struct {
	mu       sync.Mutex
	names    []string
	ingress  [][]tunnel.Ingress
	dns      [][]string
	deleted  []string
	dnsGone  [][]string
	tunnelID string
	token    string
}

func newFakeTunnelProvider() *fakeTunnelProvider {
	return &fakeTunnelProvider{tunnelID: "cf-tunnel-e2e", token: "cf-connector-token"}
}

func (f *fakeTunnelProvider) CreateTunnel(_ context.Context, name string) (tunnel.Tunnel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, name)
	return tunnel.Tunnel{ID: f.tunnelID, Name: name, Token: f.token}, nil
}

func (f *fakeTunnelProvider) TunnelToken(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token, nil
}

func (f *fakeTunnelProvider) SetIngress(_ context.Context, _ string, rules []tunnel.Ingress) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ingress = append(f.ingress, rules)
	return nil
}

func (f *fakeTunnelProvider) SetDNS(_ context.Context, _ string, hostnames []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dns = append(f.dns, hostnames)
	return nil
}

func (f *fakeTunnelProvider) DeleteDNS(_ context.Context, hostnames []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dnsGone = append(f.dnsGone, hostnames)
	return nil
}

func (f *fakeTunnelProvider) DeleteTunnel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	return nil
}

// calls is what this provider was asked for, copied under the lock.
func (f *fakeTunnelProvider) calls() (names, deleted []string, ingress [][]tunnel.Ingress, dns, dnsGone [][]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...), append([]string(nil), f.deleted...),
		append([][]tunnel.Ingress(nil), f.ingress...),
		append([][]string(nil), f.dns...), append([][]string(nil), f.dnsGone...)
}

// waitForWebhook blocks until the recorder holds at least n payloads or
// timeout elapses, failing the test on timeout. The notifier posts from
// whatever goroutine called Service.Emit, so this is a poll, not a sleep.
func waitForWebhook(t *testing.T, rec *webhookRecorder, n int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(rec.snapshot()) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d webhook payload(s); got %d", n, len(rec.snapshot()))
}

// fakeCloudProvider stands in for a real Hetzner or DigitalOcean account for
// step 16's cloud provisioning: a create call answers immediately with a
// running server and an address, so the ticker's own polling is not part of
// what this test waits on.
type fakeCloudProvider struct {
	mu      sync.Mutex
	nextID  int
	servers map[string]cloud.Server

	rebooted  []string // provider ids RebootServer was called with
	rebootErr error
}

func newFakeCloudProvider() *fakeCloudProvider {
	return &fakeCloudProvider{servers: map[string]cloud.Server{}}
}

func (f *fakeCloudProvider) CreateServer(_ context.Context, req cloud.CreateRequest) (cloud.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	s := cloud.Server{ID: strconv.Itoa(f.nextID), Name: req.Name, Status: "running", IPv4: "203.0.113.50"}
	f.servers[s.ID] = s
	return s, nil
}

func (f *fakeCloudProvider) GetServer(_ context.Context, id string) (cloud.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.servers[id]
	if !ok {
		return cloud.Server{}, &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
	}
	return s, nil
}

func (f *fakeCloudProvider) DeleteServer(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.servers, id)
	return nil
}

// RebootServer records the provider id it was asked to reboot.
func (f *fakeCloudProvider) RebootServer(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rebooted = append(f.rebooted, id)
	return f.rebootErr
}

func (f *fakeCloudProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return []cloud.Option{{ID: "fsn1", Name: "Falkenstein"}},
		[]cloud.Option{{ID: "cx22", Name: "CX22"}},
		[]cloud.Option{{ID: "ubuntu-24.04", Name: "Ubuntu 24.04"}}, nil
}

// mustToken creates an API token in org and returns its secret, the one
// moment a caller ever sees it.
func mustToken(t *testing.T, org *store.OrgStore, name string, scopes ...model.Scope) string {
	t.Helper()
	_, secret, err := org.CreateToken(context.Background(), name, scopes, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(%q): %v", name, err)
	}
	return secret
}

// TestEndToEnd wires exactly what the CLI wires -- a store, a Service, a
// notifier, a checker, an sshmode.Poller, the API, MCP and the dashboard
// behind one mux and one httptest server -- and a real agent.Run against it
// with fake collectors, then drives the numbered scenario from the task
// through real HTTP: a report brings a host online, a unit failing opens an
// alert and rings the webhook, a restart issued through the API reaches the
// fake and leaves an action event, recovery resolves the alert, logs and
// disk thresholds round out the API surface, a check is created and probed
// once, an MCP client lists tools and is refused an action without the act
// scope, the dashboard answers behind a session sign-in, a second
// organization never sees the first's host, cloud provisioning against a
// fake provider creates a host and then removes it again, and a second host
// reached over SSH instead of the agent lands in the same ingest as the first.
func TestEndToEnd(t *testing.T) {
	// EnsureDefaultWebhookChannel creates its channel in store.DefaultOrgID
	// only, so this test acts in that same organization -- storetest.Open
	// applies every migration, 002_organizations.sql included, which is what
	// leaves "default" there before a single AddOrganization call.
	st := storetest.Open(t)
	orgID := store.DefaultOrgID
	org := st.Org(orgID)
	// A hub that will hold variables needs its key before it serves anything,
	// which is what step 12 exercises through the real HTTP path.
	if err := st.UseSecretsKey(e2eSecretsKey); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}

	webhook := &webhookRecorder{}
	webhookServer := httptest.NewServer(http.HandlerFunc(webhook.handle))
	t.Cleanup(webhookServer.Close)

	if err := alert.EnsureDefaultWebhookChannel(context.Background(), st, webhookServer.URL); err != nil {
		t.Fatalf("EnsureDefaultWebhookChannel: %v", err)
	}
	notifier, err := alert.New(st, alert.Config{})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	smtpServer := startFakeSMTP(t)
	mailer, err := alert.NewMailer("smtp://" + smtpServer.addr + "?from=hub@e2e.test")
	if err != nil {
		t.Fatalf("alert.NewMailer: %v", err)
	}
	cloudProvider := newFakeCloudProvider()
	tunnelProvider := newFakeTunnelProvider()
	fakeGH := &fakeGitHub{single: map[int]string{}}
	githubServer := httptest.NewServer(http.HandlerFunc(fakeGH.serve))
	t.Cleanup(githubServer.Close)
	svc := hub.New(st, hub.Config{
		GitHubAPIBase:   githubServer.URL,
		PreviewInterval: 200 * time.Millisecond,
		OfflineAfter:    2 * time.Second,
		CommandTimeout:  5 * time.Second,
		LogsTimeout:     5 * time.Second,
		// A placeholder: step 16's fake provider never dials it, and the
		// cloud-init it would reach a real agent with is exercised directly
		// by internal/hub's own provisioning tests.
		PublicURL: "https://hub.e2e.test",
		Mailer:    mailer,
		CloudProviders: func(model.CloudProvider, string) (cloud.Provider, error) {
			return cloudProvider, nil
		},
		TunnelProviders: func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error) {
			return tunnelProvider, nil
		},
	}, notifier)
	// ReloadEvery is shrunk well below its 30s default so the checker picks
	// up the check step 7 creates without that step waiting on the default
	// itself; every other timing in this test comes from the components'
	// own real defaults.
	checker := uptime.New(st, svc, uptime.Config{ReloadEvery: 20 * time.Millisecond})
	// Interval and ReloadEvery are shrunk the same way checker's is, so the
	// SSH host steps below do not wait out the poller's real 10s/1m defaults.
	// GatherTimeout is set explicitly and generously rather than left to
	// default off Interval: a real gather against the fixture spawns several
	// subprocesses, which under -race and a busy machine can take longer
	// than twice 50ms even though it is nowhere near actually stuck.
	sshPoller := sshmode.New(st, svc, sshmode.Config{
		Interval:      50 * time.Millisecond,
		GatherTimeout: 10 * time.Second,
		ReloadEvery:   50 * time.Millisecond,
		Version:       "v-e2e",
	})

	mux := http.NewServeMux()
	apiHandler := api.New(svc, "v-e2e", nil)
	mux.Handle("/api/", apiHandler)
	mux.Handle("/version", apiHandler)
	mux.Handle("/mcp", mcpserver.Handler(svc, "v-e2e", nil))
	dashboard, err := web.New(svc, "v-e2e", nil, nil)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	mux.Handle("/", dashboard)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); _ = svc.Run(ctx) }()
	go func() { defer wg.Done(); _ = checker.Run(ctx) }()
	go func() { defer wg.Done(); _ = sshPoller.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})

	readToken := mustToken(t, org, "reader", model.ScopeRead)
	actToken := mustToken(t, org, "actor", model.ScopeRead, model.ScopeAct)

	host, hostSecret, err := org.AddHost(context.Background(), "e2e-web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	fakeH := newFakeHost()
	fakeS := newFakeSystemd()
	fakeD := newFakeDeployer()
	fakeP := &fakeProxy{}
	fakeT := &fakeTunnel{}
	fakeTerm := &fakeTerminal{}
	fakeB := &fakeBackuper{}
	fakeE := &fakeEngines{}
	var dbDown, webUnhealthy, extras atomic.Bool

	agentCtx, agentCancel := context.WithCancel(context.Background())
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- agent.Run(agentCtx, agent.Config{
			HubURL:   server.URL,
			Token:    hostSecret,
			Interval: 50 * time.Millisecond,
			Version:  "agent-e2e",
		}, agent.Collectors{
			Host: fakeH, Systemd: fakeS, Deploy: fakeD, Proxy: fakeP,
			Docker: fakeDocker{dbDown: &dbDown, webUnhealthy: &webUnhealthy, extras: &extras},
			Tunnel: fakeT, Terminal: fakeTerm, Backup: fakeB, Engines: fakeE,
		})
	}()
	t.Cleanup(func() {
		agentCancel()
		select {
		case <-agentDone:
		case <-time.After(5 * time.Second):
			t.Error("agent.Run did not return after cancel")
		}
	})

	// 1. The agent's first report brings the host online.
	hosts := pollUntil[[]model.Host](t, server.URL+"/api/hosts", readToken, 10*time.Second, func(hs []model.Host) bool {
		for _, h := range hs {
			if h.Name == host.Name {
				return h.Online && h.Latest != nil
			}
		}
		return false
	})
	var online model.Host
	for _, h := range hosts {
		if h.Name == host.Name {
			online = h
		}
	}
	if online.Info.Hostname != "e2e-host.internal" {
		t.Errorf("Info.Hostname = %q, want %q", online.Info.Hostname, "e2e-host.internal")
	}
	if online.Latest == nil {
		t.Fatal("no latest sample on the online host")
	}

	// 2. nginx.service fails: the hub emits unit_failed and the webhook
	// fires once, critical, unresolved.
	fakeS.setFailed(true)
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=unit_failed", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })
	waitForWebhook(t, webhook, 1, 5*time.Second)
	payloads := webhook.snapshot()
	if len(payloads) != 1 {
		t.Fatalf("webhook received %d payload(s), want 1: %+v", len(payloads), payloads)
	}
	if payloads[0].Resolved {
		t.Errorf("payloads[0].Resolved = true, want false")
	}
	if !strings.Contains(payloads[0].Text, "[CRITICAL]") {
		t.Errorf("payloads[0].Text = %q, want it to contain %q", payloads[0].Text, "[CRITICAL]")
	}

	// 3. Restart nginx.service through the API with the act token: 200, ok,
	// the fake's output, and an action event naming the token.
	status, body := doRequest(t, http.MethodPost,
		server.URL+"/api/hosts/"+host.Name+"/units/nginx.service/restart", actToken, nil)
	if status != http.StatusOK {
		t.Fatalf("restart status = %d, body = %s", status, body)
	}
	var restartResult model.CommandResult
	if err := json.Unmarshal(body, &restartResult); err != nil {
		t.Fatalf("decode restart result: %v", err)
	}
	if !restartResult.OK || restartResult.Output != "Restarted nginx.service" {
		t.Errorf("restart result = %+v, want ok with the fake's output", restartResult)
	}
	if got := fakeS.restarts(); len(got) != 1 || got[0] != "nginx.service" {
		t.Errorf("fake Restart calls = %v, want [nginx.service]", got)
	}
	actionEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })
	if actionEvents[0].Actor != "actor" {
		t.Errorf("action event actor = %q, want %q", actionEvents[0].Actor, "actor")
	}

	// 4. nginx.service recovers: the hub emits unit_recovered and the
	// webhook resolves the alert with a second payload.
	fakeS.setFailed(false)
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=unit_recovered", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })
	waitForWebhook(t, webhook, 2, 5*time.Second)
	payloads = webhook.snapshot()
	if len(payloads) != 2 {
		t.Fatalf("webhook received %d payload(s), want 2: %+v", len(payloads), payloads)
	}
	if !payloads[1].Resolved {
		t.Errorf("payloads[1].Resolved = false, want true")
	}

	// 5. Logs: ok true, the fake's canned output, and the fake saw the
	// requested line count, since and match, forwarded all the way from the
	// API's query string through the command broker.
	status, body = doRequest(t, http.MethodGet,
		server.URL+"/api/hosts/"+host.Name+"/units/nginx.service/logs?lines=20&since=30m&match=started",
		readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("logs status = %d, body = %s", status, body)
	}
	var logsResult model.CommandResult
	if err := json.Unmarshal(body, &logsResult); err != nil {
		t.Fatalf("decode logs result: %v", err)
	}
	if !logsResult.OK || logsResult.Output != fakeS.logsOutput {
		t.Errorf("logs result = %+v, want ok with the fake's canned output %q", logsResult, fakeS.logsOutput)
	}
	want := logCall{lines: 20, since: "30m", match: "started"}
	if got := fakeS.logLineRequests(); len(got) != 1 || got[0] != want {
		t.Errorf("fake Logs calls = %+v, want [%+v]", got, want)
	}

	// 6. Disk crosses the threshold and comes back.
	fakeH.setDiskPercent(95)
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=disk_high", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })
	fakeH.setDiskPercent(50)
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=disk_normal", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })

	// 7. A check: create it against an httptest target answering 200, and
	// poll until its first probe lands.
	var checkStatus atomic.Int32
	checkStatus.Store(http.StatusOK)
	checkTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(checkStatus.Load()))
	}))
	t.Cleanup(checkTarget.Close)

	checkBody, err := json.Marshal(map[string]any{
		"name": "e2e-check", "url": checkTarget.URL, "interval_seconds": 10, "timeout_seconds": 2,
	})
	if err != nil {
		t.Fatalf("marshal check body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/checks", actToken, checkBody)
	if status != http.StatusCreated {
		t.Fatalf("create check status = %d, body = %s", status, body)
	}
	var createdCheck model.Check
	if err := json.Unmarshal(body, &createdCheck); err != nil {
		t.Fatalf("decode created check: %v", err)
	}

	pollUntil[[]hub.CheckStatus](t, server.URL+"/api/checks", readToken, 10*time.Second, func(cs []hub.CheckStatus) bool {
		for _, c := range cs {
			if c.ID == createdCheck.ID {
				return c.Latest != nil && c.Latest.OK
			}
		}
		return false
	})
	// Deviation from the task's step 7: driving the target to 500 and
	// polling for check_down would need a second, real probe, and the
	// store enforces a 10s floor on IntervalSeconds (store.minCheckInterval)
	// that this check cannot be created below. internal/hub/uptime's own
	// tests reach that transition in milliseconds through intervalFor, an
	// unexported package variable this package has no way to reach, and
	// TestCheckDownUpTransition already proves the transition directly.
	// Paying a real ten-plus seconds here to prove it a second time, over
	// HTTP, is the wrong trade against "well under a minute" for the whole
	// suite, so this step stops at creation and the first probe landing.

	// 8. MCP: 155 tools, list_hosts finds the host, and restart_unit is
	// refused for a read-only token.
	mcpTransport := &mcp.StreamableClientTransport{
		Endpoint:   server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearerRoundTripper{token: readToken}},
	}
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-test-client", Version: "v0.0.0"}, nil)
	mcpSession, err := mcpClient.Connect(context.Background(), mcpTransport, nil)
	if err != nil {
		t.Fatalf("mcp client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = mcpSession.Close() })

	tools, err := mcpSession.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools.Tools) != 155 {
		t.Errorf("len(tools) = %d, want 155", len(tools.Tools))
	}

	listHostsRes, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_hosts"})
	if err != nil {
		t.Fatalf("CallTool(list_hosts): %v", err)
	}
	if listHostsRes.IsError {
		t.Fatalf("list_hosts: IsError, content = %v", listHostsRes.Content)
	}
	var mcpHosts []model.Host
	structured, err := json.Marshal(listHostsRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal list_hosts structured content: %v", err)
	}
	if err := json.Unmarshal(structured, &mcpHosts); err != nil {
		t.Fatalf("unmarshal list_hosts structured content: %v", err)
	}
	found := false
	for _, h := range mcpHosts {
		if h.Name == host.Name {
			found = true
		}
	}
	if !found {
		t.Errorf("list_hosts = %+v, want %q among them", mcpHosts, host.Name)
	}

	restartRes, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "restart_unit",
		Arguments: map[string]any{"host": host.Name, "unit": "nginx.service"},
	})
	if err != nil {
		t.Fatalf("CallTool(restart_unit): %v", err)
	}
	if !restartRes.IsError {
		t.Fatalf("restart_unit with a read-only token: IsError = false, want true")
	}
	if len(restartRes.Content) == 0 {
		t.Fatal("restart_unit error content is empty")
	}
	if tc, ok := restartRes.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, "forbidden") {
		t.Errorf("restart_unit content = %v, want text containing %q", restartRes.Content, "forbidden")
	}

	// 8b. An act token stops the unit over MCP against the real agent, and the event log names the token.
	actTransport := &mcp.StreamableClientTransport{
		Endpoint:   server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearerRoundTripper{token: actToken}},
	}
	actSession, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-act-client", Version: "v0.0.0"}, nil).
		Connect(context.Background(), actTransport, nil)
	if err != nil {
		t.Fatalf("mcp act client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = actSession.Close() })
	stopRes, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "stop_unit",
		Arguments: map[string]any{"host": host.Name, "unit": "nginx.service"},
	})
	if err != nil {
		t.Fatalf("CallTool(stop_unit): %v", err)
	}
	if stopRes.IsError {
		t.Fatalf("stop_unit with an act token: IsError, content = %v", stopRes.Content)
	}
	if got := fakeS.verbs(); len(got) != 1 || got[0] != "stop nginx.service" {
		t.Errorf("fake verbs = %v, want [stop nginx.service]", got)
	}
	stopEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action", readToken, 10*time.Second,
		func(es []model.Event) bool {
			return len(es) > 0 && strings.HasPrefix(es[0].Message, "stop of nginx.service")
		})
	if stopEvents[0].Actor != "actor" {
		t.Errorf("stop action event actor = %q, want %q", stopEvents[0].Actor, "actor")
	}

	// 8d. Project access: an invitation is accepted over HTTP, the new member is granted one project over MCP, the
	// event log names each step's actor, and a token restricted to another project cannot see the first.
	e2eCtx := context.Background()
	_, _, delivery, err := svc.CreateInvitationAs(e2eCtx, orgID, "e2e-operator", "newbie@e2e.test", model.RoleViewer)
	if err != nil || !delivery.Sent {
		t.Fatalf("CreateInvitationAs: %+v, %v", delivery, err)
	}
	mails := smtpServer.messages()
	if len(mails) != 1 {
		t.Fatalf("the SMTP server received %d messages, want 1", len(mails))
	}
	linkMatch := regexp.MustCompile(`(?m)^https://hub\.e2e\.test(/invite/[0-9a-zA-Z_-]+)\r?$`).FindStringSubmatch(mails[0])
	if linkMatch == nil || !strings.Contains(mails[0], "newbie@e2e.test") {
		t.Fatalf("no invitation link to newbie@e2e.test in the message:\n%s", mails[0])
	}
	invitePath := linkMatch[1]
	if page, err := http.Get(server.URL + invitePath); err != nil || page.StatusCode != http.StatusOK {
		t.Fatalf("the emailed link does not open the accept page: %v, %v", page, err)
	} else {
		page.Body.Close()
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	acceptResp, err := noRedirect.PostForm(server.URL+invitePath,
		url.Values{"name": {"Newbie"}, "password": {"correct horse battery"}})
	if err != nil {
		t.Fatalf("accept the invitation: %v", err)
	}
	acceptResp.Body.Close()
	if acceptResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("accepting the invitation = %d, want 303", acceptResp.StatusCode)
	}
	if m, err := st.MemberByEmailOrID(e2eCtx, orgID, "newbie@e2e.test"); err != nil {
		t.Fatalf("the invited person is not a member: %v", err)
	} else if ms, err := st.MembershipsForUser(e2eCtx, m.ID); err != nil || len(ms) != 1 || ms[0].Role != model.RoleViewer {
		t.Fatalf("memberships = %+v, %v; want one as viewer", ms, err)
	}
	shop, err := org.AddProject(e2eCtx, "access-shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	blog, err := org.AddProject(e2eCtx, "access-blog", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	grantRes, err := actSession.CallTool(e2eCtx, &mcp.CallToolParams{
		Name: "grant_project_access", Arguments: map[string]any{"project": "access-shop", "user": "newbie@e2e.test", "role": "viewer"},
	})
	if err != nil || grantRes.IsError {
		t.Fatalf("grant_project_access: %v, %+v", err, grantRes)
	}
	_, restrictedSecret, err := org.CreateToken(e2eCtx, "restricted", []model.Scope{model.ScopeRead}, time.Time{}, blog.ID)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if status, _ := doRequest(t, http.MethodGet, server.URL+"/api/projects/"+shop.Name, restrictedSecret, nil); status != http.StatusNotFound {
		t.Errorf("a token restricted to another project read the first = %d, want 404", status)
	}
	wantActions := map[string]string{
		"invited newbie@e2e.test as viewer; email sent":     "e2e-operator",
		"newbie@e2e.test accepted the invitation as viewer": "newbie@e2e.test",
		"granted viewer on access-shop to newbie@e2e.test":  "actor",
	}
	for _, e := range pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action&limit=200", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 }) {
		if actor, ok := wantActions[e.Message]; ok && e.Actor == actor {
			delete(wantActions, e.Message)
		}
	}
	if len(wantActions) != 0 {
		t.Errorf("action events missing or naming another actor: %v", wantActions)
	}

	// 8c. The catalogue mirrors the routes: an act token creates a check and deletes it over MCP, and the
	// route that reads the organization answers what get_organization does.
	madeRes, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "create_check",
		Arguments: map[string]any{"name": "mcp-made", "url": checkTarget.URL},
	})
	if err != nil || madeRes.IsError {
		t.Fatalf("create_check: %v, %+v", err, madeRes)
	}
	var madeCheck model.Check
	madeRaw, _ := json.Marshal(madeRes.StructuredContent)
	if err := json.Unmarshal(madeRaw, &madeCheck); err != nil || madeCheck.ID == 0 {
		t.Fatalf("create_check answered %s, %v", madeRaw, err)
	}
	deleted, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "delete_check", Arguments: map[string]any{"id": madeCheck.ID},
	})
	if err != nil || deleted.IsError {
		t.Fatalf("delete_check: %v, %+v", err, deleted)
	}
	for _, c := range pollUntil[[]hub.CheckStatus](t, server.URL+"/api/checks", readToken, 5*time.Second,
		func([]hub.CheckStatus) bool { return true }) {
		if c.Name == "mcp-made" {
			t.Errorf("check %q is still listed after delete_check", c.Name)
		}
	}
	orgTool, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_organization"})
	if err != nil || orgTool.IsError {
		t.Fatalf("get_organization: %v, %+v", err, orgTool)
	}
	orgStatus, orgBody := doRequest(t, "GET", server.URL+"/api/organization", readToken, nil)
	if orgStatus != http.StatusOK {
		t.Fatalf("GET /api/organization = %d, body = %s", orgStatus, orgBody)
	}
	var fromRoute, fromTool any
	orgToolRaw, _ := json.Marshal(orgTool.StructuredContent)
	if err := json.Unmarshal(orgBody, &fromRoute); err != nil {
		t.Fatalf("decode the route: %v", err)
	}
	if err := json.Unmarshal(orgToolRaw, &fromTool); err != nil || !reflect.DeepEqual(fromRoute, fromTool) {
		t.Errorf("get_organization = %s, the route answers %s", orgToolRaw, orgBody)
	}

	// 8e. Engine metrics: an act token sets an nginx target over MCP, the agent is sent configure_engines and holds
	// the target, its next report carries a sample, engine_metrics answers it, and the event log names the token.
	setRes, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "set_engine",
		Arguments: map[string]any{"host": host.Name, "kind": "nginx", "name": "web"},
	})
	if err != nil || setRes.IsError {
		t.Fatalf("set_engine: %v, %+v", err, setRes)
	}
	engineDeadline := time.Now().Add(10 * time.Second)
	for len(fakeE.targets()) != 1 {
		if time.Now().After(engineDeadline) {
			t.Fatal("the agent was never sent configure_engines")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := fakeE.targets()[0]; got.Name != "web" || got.Kind != model.EngineKindNginx || got.URL != model.DefaultNginxStatusURL {
		t.Errorf("the agent holds %+v, want the nginx target with the default URL", got)
	}
	var engineSamples []model.EngineSample
	for {
		metricsRes, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "engine_metrics", Arguments: map[string]any{"host": host.Name, "engine": "web", "step_seconds": 1},
		})
		if err != nil || metricsRes.IsError {
			t.Fatalf("engine_metrics: %v, %+v", err, metricsRes)
		}
		raw, _ := json.Marshal(metricsRes.StructuredContent)
		engineSamples = nil
		if err := json.Unmarshal(raw, &engineSamples); err != nil {
			t.Fatalf("engine_metrics answered %s: %v", raw, err)
		}
		if len(engineSamples) > 0 && engineSamples[len(engineSamples)-1].Present {
			break
		}
		if time.Now().After(engineDeadline) {
			t.Fatalf("engine_metrics never answered a present sample; last answer %s", raw)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last := engineSamples[len(engineSamples)-1]; last.Nginx == nil || last.Nginx.Requests != 42 {
		t.Errorf("engine_metrics sample = %+v, want the fake's counters", last)
	}
	engineEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action", readToken, 10*time.Second,
		func(es []model.Event) bool {
			for _, e := range es {
				if strings.HasPrefix(e.Message, "engine web (nginx) set on") {
					return true
				}
			}
			return false
		})
	for _, e := range engineEvents {
		if strings.HasPrefix(e.Message, "engine web (nginx) set on") && e.Actor != "actor" {
			t.Errorf("engine action event actor = %q, want %q", e.Actor, "actor")
		}
	}

	// 8a. Managed-host awareness: the fake agent's one container carries
	// Docker Compose's own project label, so the hub groups it into a
	// discovered application instead of showing it bare.
	discovered := pollUntil[[]model.DiscoveredApplication](t, server.URL+"/api/hosts/"+host.Name+"/discovered",
		readToken, 5*time.Second, func(apps []model.DiscoveredApplication) bool { return len(apps) > 0 })
	if len(discovered) != 1 || discovered[0].Name != "storefront" || discovered[0].Source != "compose" {
		t.Fatalf("discovered = %+v, want one application named storefront, source compose", discovered)
	}
	if len(discovered[0].Containers) != 2 || discovered[0].State != model.StackRunning {
		t.Errorf("discovered[0] = %+v, want the two storefront containers and a running state", discovered[0])
	}

	// 8d. Stacks: the fake agent's two containers of one compose project are one stack, running. An act token
	// stops it over MCP and the event log names the token; then one container exits and the stack degrades.
	stacksRes, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "list_stacks", Arguments: map[string]any{"host": host.Name},
	})
	if err != nil || stacksRes.IsError {
		t.Fatalf("list_stacks: %v, %+v", err, stacksRes)
	}
	var stacks []model.Stack
	stacksRaw, _ := json.Marshal(stacksRes.StructuredContent)
	if err := json.Unmarshal(stacksRaw, &stacks); err != nil || len(stacks) != 1 ||
		stacks[0].Project != "storefront" || stacks[0].State != model.StackRunning ||
		stacks[0].Owner != model.StackOwnerDiscovered {
		t.Fatalf("list_stacks answered %s (%v), want storefront, running, discovered", stacksRaw, err)
	}
	stackStop, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "stop_stack", Arguments: map[string]any{"host": host.Name, "stack": "storefront"},
	})
	if err != nil || stackStop.IsError {
		t.Fatalf("stop_stack with an act token: %v, %+v", err, stackStop)
	}
	stackEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action", readToken, 10*time.Second,
		func(es []model.Event) bool {
			return len(es) > 0 && strings.HasPrefix(es[0].Message, "stop of stack storefront")
		})
	if stackEvents[0].Actor != "actor" || stackEvents[0].Subject != "storefront" {
		t.Errorf("stop_stack action event = %+v, want actor %q on storefront", stackEvents[0], "actor")
	}
	dbDown.Store(true)
	degraded := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=stack_degraded", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })
	if degraded[0].Subject != "storefront" || !strings.Contains(degraded[0].Message, "db not running") {
		t.Errorf("stack_degraded = %+v, want storefront naming db", degraded[0])
	}

	// 8e. Application health: the web container reports a Docker health check, the check bound to an application
	// is listed with its application_id, and the container turning unhealthy is one container_unhealthy event
	// that list_containers over /mcp carries as health.
	principal := model.Principal{OrgID: orgID, Token: &model.Token{Name: "e2e"}, Reach: model.ReachAll()}
	healthProject, err := svc.AddProject(context.Background(), principal, "health-shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	healthEnv, err := svc.ResolveEnvironment(context.Background(), principal, healthProject.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	healthApp, err := svc.AddApplication(context.Background(), principal, model.Application{
		ProjectID: healthProject.ID, EnvironmentID: healthEnv.ID, Name: "web", Kind: model.KindCompose,
		Hosts: []string{host.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	boundRes, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "create_check",
		Arguments: map[string]any{"name": "bound", "url": checkTarget.URL, "application": healthApp.ID},
	})
	if err != nil || boundRes.IsError {
		t.Fatalf("create_check with an application: %v, %+v", err, boundRes)
	}
	var bound model.Check
	boundRaw, _ := json.Marshal(boundRes.StructuredContent)
	if err := json.Unmarshal(boundRaw, &bound); err != nil || bound.ApplicationID != healthApp.ID {
		t.Fatalf("create_check answered %s (%v), want application_id %q", boundRaw, err, healthApp.ID)
	}
	boundListed := pollUntil[[]hub.CheckStatus](t, server.URL+"/api/checks", readToken, 5*time.Second,
		func(cs []hub.CheckStatus) bool {
			for _, c := range cs {
				if c.Name == "bound" {
					return true
				}
			}
			return false
		})
	for _, c := range boundListed {
		if c.Name == "bound" && c.ApplicationID != healthApp.ID {
			t.Errorf("listed check %q has application_id %q, want %q", c.Name, c.ApplicationID, healthApp.ID)
		}
	}
	containerHealth := func() string {
		res, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "list_containers", Arguments: map[string]any{"host": host.Name},
		})
		if err != nil || res.IsError {
			t.Fatalf("list_containers: %v, %+v", err, res)
		}
		var cs []model.Container
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, &cs); err != nil {
			t.Fatalf("list_containers answered %s: %v", raw, err)
		}
		for _, c := range cs {
			if c.Name == "storefront-web" {
				return c.Health
			}
		}
		return "absent"
	}
	for deadline := time.Now().Add(10 * time.Second); containerHealth() != model.HealthHealthy; {
		if time.Now().After(deadline) {
			t.Fatalf("list_containers never carried health %q for storefront-web", model.HealthHealthy)
		}
		time.Sleep(50 * time.Millisecond)
	}
	webUnhealthy.Store(true)
	unhealthy := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=container_unhealthy", readToken,
		10*time.Second, func(es []model.Event) bool { return len(es) > 0 })
	if unhealthy[0].Subject != "storefront-web" {
		t.Errorf("container_unhealthy = %+v, want storefront-web", unhealthy[0])
	}
	for deadline := time.Now().Add(10 * time.Second); containerHealth() != model.HealthUnhealthy; {
		if time.Now().After(deadline) {
			t.Fatalf("list_containers never carried health %q for storefront-web", model.HealthUnhealthy)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The application is only here for the binding: deleting it leaves the check unbound and later steps unchanged.
	if err := svc.DeleteApplication(context.Background(), principal, healthApp.ID); err != nil {
		t.Fatalf("DeleteApplication: %v", err)
	}

	// 8f. Two containers are removed while they run: the one-off opens no alert, the other's is closed over the API
	// and heard, and an alert whose container is still down is refused.
	extras.Store(true)
	pollUntil[[]model.Container](t, server.URL+"/api/hosts/"+host.Name+"/containers", readToken, 10*time.Second,
		func(cs []model.Container) bool {
			return slices.ContainsFunc(cs, func(c model.Container) bool { return c.Name == "cache" })
		})
	extras.Store(false)
	oneOff := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=container_removed", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 })
	if oneOff[0].Subject != "job" {
		t.Errorf("container_removed = %+v, want job", oneOff[0])
	}
	exited := map[string]int64{}
	pollUntil[[]model.Alert](t, server.URL+"/api/alerts", readToken, 10*time.Second, func(as []model.Alert) bool {
		for _, a := range as {
			if a.Kind == model.EventContainerExited {
				exited[a.Subject] = a.ID
			}
		}
		return exited["cache"] != 0 && exited["queue"] != 0
	})
	if exited["job"] != 0 || exited["storefront-db"] == 0 {
		t.Errorf("container_exited alerts = %v, want cache, queue and storefront-db", exited)
	}
	closeURL := func(subject string) string { return fmt.Sprintf("%s/api/alerts/%d/close", server.URL, exited[subject]) }
	status, body = doRequest(t, http.MethodPost, closeURL("storefront-db"), actToken, nil)
	if status != http.StatusConflict || !strings.Contains(string(body), "the problem is still there") {
		t.Errorf("closing an alert that stands = %d %s, want 409", status, body)
	}
	if status, body = doRequest(t, http.MethodPost, closeURL("cache"), actToken, nil); status != http.StatusOK {
		t.Errorf("closing the gone container's alert = %d %s, want 200", status, body)
	}
	if !slices.ContainsFunc(webhook.snapshot(), func(p alert.Payload) bool {
		return p.Resolved && strings.Contains(p.Text, "cache") && strings.Contains(p.Text, "closed by actor")
	}) {
		t.Errorf("the webhook was not told that cache's alert is closed: %+v", webhook.snapshot())
	}

	// 9. AI operations: fleet_overview names the host over the real HTTP
	// path, and an alert rule created through /api/alert-rules shows up on
	// GET /api/alert-rules/{id} -- the evaluator's own firing is a hub-level
	// test (TestEvaluateAlertRulesFiresAndClears) and the manual drive in
	// CLAUDE.md, not a 30-second wait added to every run of this suite.
	overviewStatus, overviewBody := doRequest(t, "GET", server.URL+"/api/overview", readToken, nil)
	if overviewStatus != http.StatusOK {
		t.Fatalf("GET /api/overview: status %d, body %s", overviewStatus, overviewBody)
	}
	var overview hub.FleetOverview
	if err := json.Unmarshal(overviewBody, &overview); err != nil {
		t.Fatalf("unmarshal /api/overview: %v", err)
	}
	overviewNamesHost := false
	for _, row := range overview.Hosts {
		if row.Name == host.Name {
			overviewNamesHost = true
		}
	}
	if !overviewNamesHost {
		t.Errorf("fleet overview = %+v, want %q among its hosts", overview.Hosts, host.Name)
	}

	ruleBody, err := json.Marshal(map[string]any{
		"name": "e2e-high-cpu", "host": host.Name, "metric": "cpu_percent", "op": "gt", "threshold": 90, "severity": "warning",
	})
	if err != nil {
		t.Fatalf("marshal alert rule body: %v", err)
	}
	createStatus, createBody := doRequest(t, "POST", server.URL+"/api/alert-rules", actToken, ruleBody)
	if createStatus != http.StatusCreated {
		t.Fatalf("POST /api/alert-rules: status %d, body %s", createStatus, createBody)
	}
	var createdRule model.AlertRule
	if err := json.Unmarshal(createBody, &createdRule); err != nil {
		t.Fatalf("unmarshal created alert rule: %v", err)
	}
	if createdRule.HostID != host.ID {
		t.Errorf("created rule host_id = %q, want %q", createdRule.HostID, host.ID)
	}

	getStatus, getBody := doRequest(t, "GET", server.URL+"/api/alert-rules/"+createdRule.ID, readToken, nil)
	if getStatus != http.StatusOK {
		t.Fatalf("GET /api/alert-rules/%s: status %d, body %s", createdRule.ID, getStatus, getBody)
	}

	deleteStatus, deleteBody := doRequest(t, "DELETE", server.URL+"/api/alert-rules/"+createdRule.ID, actToken, nil)
	if deleteStatus != http.StatusNoContent {
		t.Fatalf("DELETE /api/alert-rules/%s: status %d, body %s", createdRule.ID, deleteStatus, deleteBody)
	}

	// 10. The dashboard, behind a session sign-in, mentions the host. There is
	// no shared password any more: a visitor is a user with a membership, so
	// one of each is created here rather than reusing an API token.
	viewer, viewerPassword, err := st.CreateUser(context.Background(), store.NewUser{Email: "viewer@e2e.test", Name: "E2E Viewer"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.AddMembership(context.Background(), orgID, viewer.ID, model.RoleViewer); err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	session := signIn(t, server.URL, viewer.Email, viewerPassword)

	dashboardReq, err := http.NewRequest(http.MethodGet, server.URL+"/", nil)
	if err != nil {
		t.Fatalf("NewRequest(/): %v", err)
	}
	dashboardReq.AddCookie(session)
	dashboardResp, err := http.DefaultClient.Do(dashboardReq)
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer dashboardResp.Body.Close()
	dashboardBody, err := io.ReadAll(dashboardResp.Body)
	if err != nil {
		t.Fatalf("read dashboard body: %v", err)
	}
	if dashboardResp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard status = %d, want 200", dashboardResp.StatusCode)
	}
	if !strings.Contains(string(dashboardBody), host.Name) {
		t.Errorf("dashboard body does not mention %q", host.Name)
	}

	// 11. A second organization is a hard boundary, not only a filter: its
	// own token gets 404 for the first organization's host over the real
	// HTTP path -- the same answer a host that never existed gets -- and its
	// /api/hosts holds nothing where the first organization's holds one.
	otherOrg, err := st.AddOrganization(context.Background(), "e2e-org-2")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherToken := mustToken(t, st.Org(otherOrg.ID), "other-reader", model.ScopeRead)

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/hosts/"+host.Name, otherToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET /api/hosts/%s with a second organization's token: status %d, body %s", host.Name, status, body)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/hosts", otherToken, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/hosts with a second organization's token: status %d, body %s", status, body)
	}
	var otherHosts []model.Host
	if err := json.Unmarshal(body, &otherHosts); err != nil {
		t.Fatalf("decode hosts: %v", err)
	}
	if len(otherHosts) != 0 {
		t.Errorf("a second organization's /api/hosts = %+v, want none of the first organization's host", otherHosts)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/hosts", readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/hosts with the first organization's token: status %d, body %s", status, body)
	}
	var ownHosts []model.Host
	if err := json.Unmarshal(body, &ownHosts); err != nil {
		t.Fatalf("decode hosts: %v", err)
	}
	found = false
	for _, h := range ownHosts {
		if h.Name == host.Name {
			found = true
		}
	}
	if !found {
		t.Errorf("the first organization's /api/hosts = %+v, want %q among them", ownHosts, host.Name)
	}

	// 12. /version answers with no bearer at all — a deploy polls it before any
	// token exists on the box being rolled out.
	versionStatus, versionBody := doRequest(t, http.MethodGet, server.URL+"/version", "", nil)
	if versionStatus != http.StatusOK {
		t.Fatalf("GET /version status = %d, want 200", versionStatus)
	}
	var versionOut struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(versionBody, &versionOut); err != nil {
		t.Fatalf("decode /version: %v", err)
	}
	if versionOut.Version != "v-e2e" {
		t.Errorf("version = %q, want %q", versionOut.Version, "v-e2e")
	}

	// 13. The hierarchy and its variables, over the same HTTP path: a project
	// with its two environments, an application on the host the agent has
	// been reporting as, an organization variable the application inherits,
	// an application variable that overrides it, and a secret that the
	// resolved endpoint redacts even for the act token that asked.
	projectBody, err := json.Marshal(map[string]any{"name": "e2e-shop", "description": "the storefront"})
	if err != nil {
		t.Fatalf("marshal project body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/projects", actToken, projectBody)
	if status != http.StatusCreated {
		t.Fatalf("create project status = %d, body = %s", status, body)
	}
	// The dashboard viewer reaches the project through a grant, as a member below admin does.
	shopProject, err := org.ProjectByName(context.Background(), "e2e-shop")
	if err != nil {
		t.Fatalf("ProjectByName: %v", err)
	}
	if _, _, err := org.SetGrant(context.Background(), shopProject.ID, viewer.ID, model.RoleViewer); err != nil {
		t.Fatalf("SetGrant: %v", err)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/projects/e2e-shop/environments", readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("list environments status = %d, body = %s", status, body)
	}
	var environments []model.Environment
	if err := json.Unmarshal(body, &environments); err != nil {
		t.Fatalf("decode environments: %v", err)
	}
	if len(environments) != 2 {
		t.Fatalf("a new project has %d environments, want production and staging: %+v", len(environments), environments)
	}

	appBody, err := json.Marshal(map[string]any{
		"name": "storefront", "kind": "compose",
		"source": map[string]any{
			"kind": "compose", "ref": "release",
			"url": "https://example.test/acme/shop.git", "path": "compose.yml",
		},
		"hosts": []string{host.Name},
	})
	if err != nil {
		t.Fatalf("marshal application body: %v", err)
	}
	const appsPath = "/api/projects/e2e-shop/environments/production/applications"
	status, body = doRequest(t, http.MethodPost, server.URL+appsPath, actToken, appBody)
	if status != http.StatusCreated {
		t.Fatalf("create application status = %d, body = %s", status, body)
	}
	var createdApp model.Application
	if err := json.Unmarshal(body, &createdApp); err != nil {
		t.Fatalf("decode created application: %v", err)
	}
	// The request named the host by name; the row holds its id.
	if len(createdApp.Hosts) != 1 || createdApp.Hosts[0] != host.ID {
		t.Errorf("application hosts = %v, want [%s]", createdApp.Hosts, host.ID)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/applications?host="+host.Name, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("applications on host status = %d, body = %s", status, body)
	}
	var onHost []model.Application
	if err := json.Unmarshal(body, &onHost); err != nil {
		t.Fatalf("decode applications on host: %v", err)
	}
	if len(onHost) != 1 || onHost[0].ID != createdApp.ID {
		t.Errorf("applications on %q = %+v, want the one just created", host.Name, onHost)
	}

	for _, v := range []map[string]any{
		{"scope": "organization", "name": "LOG_LEVEL", "value": "info"},
		{"scope": "organization", "name": "API_URL", "value": "https://api.e2e.test"},
		{"scope": "application", "scope_id": createdApp.ID, "name": "LOG_LEVEL", "value": "debug"},
		{"scope": "application", "scope_id": createdApp.ID, "name": "TOKEN", "value": "e2e-s3cret", "secret": true},
	} {
		variableBody, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal variable body: %v", err)
		}
		status, body = doRequest(t, http.MethodPut, server.URL+"/api/variables", actToken, variableBody)
		if status != http.StatusOK {
			t.Fatalf("set variable %v status = %d, body = %s", v["name"], status, body)
		}
	}

	status, body = doRequest(t, http.MethodGet,
		server.URL+appsPath+"/storefront/variables/resolved", actToken, nil)
	if status != http.StatusOK {
		t.Fatalf("resolved variables status = %d, body = %s", status, body)
	}
	if strings.Contains(string(body), "e2e-s3cret") {
		t.Fatalf("the resolved endpoint returned a secret's value: %s", body)
	}
	var resolved []model.ResolvedVariable
	if err := json.Unmarshal(body, &resolved); err != nil {
		t.Fatalf("decode resolved variables: %v", err)
	}
	resolvedValues := map[string]string{}
	for _, r := range resolved {
		resolvedValues[r.Name] = r.Value
	}
	if resolvedValues["LOG_LEVEL"] != "debug" {
		t.Errorf("LOG_LEVEL = %q, want debug: the application scope overrides the organization's", resolvedValues["LOG_LEVEL"])
	}
	if resolvedValues["API_URL"] != "https://api.e2e.test" {
		t.Errorf("API_URL = %q, want the organization's value inherited", resolvedValues["API_URL"])
	}
	if resolvedValues["TOKEN"] != model.Redacted {
		t.Errorf("TOKEN = %q, want %q", resolvedValues["TOKEN"], model.Redacted)
	}

	// The dashboard shows the same hierarchy and the same redaction.
	projectsPage := getWithSession(t, server.URL+"/projects", session)
	for _, want := range []string{"e2e-shop", "production", "storefront", host.Name} {
		if !strings.Contains(projectsPage, want) {
			t.Errorf("the projects page does not mention %q", want)
		}
	}
	if strings.Contains(projectsPage, "e2e-s3cret") {
		t.Error("the projects page shows a secret's value")
	}

	// 14. Deploys, over the same HTTP path an operator uses: a deploy is
	// queued and answered before it has run, the agent carries it out, the
	// row records what came back, a second deploy moves the image set, a
	// rollback puts the first one back, and a signed webhook does the same
	// thing with no token at all.
	const deployPath = appsPath + "/storefront/deploy"
	status, body = doRequest(t, http.MethodPost, server.URL+deployPath, actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, want 202; body %s", status, body)
	}
	var queued []model.Deployment
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode queued deployments: %v", err)
	}
	if len(queued) != 1 || queued[0].Status != model.DeploymentQueued {
		t.Fatalf("deploy answered %+v, want one queued row for the one host", queued)
	}

	first := pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })
	if first.Status != model.DeploymentSucceeded {
		t.Fatalf("the deployment is %q, log %q", first.Status, first.Log)
	}
	if first.Commit != fakeD.commit || first.ImageSet["web"] != "nginx@sha256:one" {
		t.Errorf("the deployment recorded commit %q and images %v, want the agent's", first.Commit, first.ImageSet)
	}
	if !strings.Contains(first.Log, "docker compose") {
		t.Errorf("the build log is %q, want the agent's output", first.Log)
	}
	deploys, _ := fakeD.sent()
	if len(deploys) != 1 {
		t.Fatalf("the agent ran %d deploys, want 1", len(deploys))
	}
	// The variables reached the host in clear, secret included: they have to
	// become the application's .env, and nothing on a host can open a
	// ciphertext the hub sealed.
	if deploys[0].Variables["TOKEN"] != "e2e-s3cret" || deploys[0].Variables["LOG_LEVEL"] != "debug" {
		t.Errorf("the agent was sent %v, want the resolved variables in clear", deploys[0].Variables)
	}
	if deploys[0].Project != "e2e-shop" || deploys[0].Environment != "production" ||
		deploys[0].Source.URL != "https://example.test/acme/shop.git" || deploys[0].Source.Ref != "release" {
		t.Errorf("the agent was sent %+v, want the application's own project, environment and source", deploys[0])
	}

	fakeD.next("2222222222222222222222222222222222222222", map[string]string{"web": "nginx@sha256:two"})
	status, body = doRequest(t, http.MethodPost, server.URL+deployPath, actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("second deploy status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode queued deployments: %v", err)
	}
	second := pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })
	if second.ImageSet["web"] != "nginx@sha256:two" {
		t.Fatalf("the second deployment recorded %v, want the moved image set", second.ImageSet)
	}
	if second.Number <= first.Number {
		t.Errorf("the second deployment is number %d, want it above %d", second.Number, first.Number)
	}

	status, body = doRequest(t, http.MethodPost, server.URL+appsPath+"/storefront/rollback", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("rollback status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode queued rollback: %v", err)
	}
	rolled := pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })
	if rolled.Kind != model.RollbackKind || rolled.ImageSet["web"] != "nginx@sha256:one" {
		t.Fatalf("the rollback is %+v, want the first deployment's image set back", rolled)
	}
	_, rollbacks := fakeD.sent()
	if len(rollbacks) != 1 || rollbacks[0].ImageSet["web"] != "nginx@sha256:one" {
		t.Errorf("the agent was sent %+v, want one rollback pinning the first image set", rollbacks)
	}

	// 14b. Resources and progress over MCP, against the real agent: the fleet document reads, a
	// subscription to the host is told when the agent next reports, and a deploy that carries a progress
	// token sends a running and a finished notification before it answers.
	var pmu sync.Mutex
	var seenProgress []string
	seenUpdates := make(chan string, 64)
	liveSession, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-live-client", Version: "v0.0.0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
			pmu.Lock()
			defer pmu.Unlock()
			seenProgress = append(seenProgress, r.Params.Message)
		},
		ResourceUpdatedHandler: func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) {
			seenUpdates <- r.Params.URI
		},
	}).Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearerRoundTripper{token: actToken}},
	}, nil)
	if err != nil {
		t.Fatalf("mcp live client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = liveSession.Close() })
	fleetDoc, err := liveSession.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "machinator://fleet"})
	if err != nil || len(fleetDoc.Contents) != 1 || !strings.Contains(fleetDoc.Contents[0].Text, host.Name) {
		t.Fatalf("read machinator://fleet = %+v, %v; want a document naming %q", fleetDoc, err, host.Name)
	}
	hostURI := "machinator://hosts/" + host.Name
	if err := liveSession.Subscribe(context.Background(), &mcp.SubscribeParams{URI: hostURI}); err != nil {
		t.Fatalf("Subscribe(%s): %v", hostURI, err)
	}
	select {
	case uri := <-seenUpdates:
		if uri != hostURI {
			t.Errorf("told %q changed, want %q", uri, hostURI)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("no resources/updated for %s after the agent's next report", hostURI)
	}

	fakeD.next("3333333333333333333333333333333333333333", map[string]string{"web": "nginx@sha256:three"})
	progressParams := &mcp.CallToolParams{
		Name: "deploy_application",
		Arguments: map[string]any{
			"project": "e2e-shop", "environment": "production", "application": "storefront",
		},
	}
	progressParams.SetProgressToken("e2e-progress")
	deployed, err := liveSession.CallTool(context.Background(), progressParams)
	if err != nil || deployed.IsError {
		t.Fatalf("deploy_application with a progress token: %v, %+v", err, deployed)
	}
	pmu.Lock()
	gotProgress := append([]string(nil), seenProgress...)
	pmu.Unlock()
	if len(gotProgress) < 2 || !strings.HasSuffix(gotProgress[0], ": running") ||
		!strings.HasSuffix(gotProgress[len(gotProgress)-1], ": succeeded") {
		t.Errorf("progress = %v, want at least a running and a succeeded notification", gotProgress)
	}

	// The deploy hook: a secret shown once, and a request carrying no bearer
	// token at all that deploys because its body is signed.
	status, body = doRequest(t, http.MethodPost, server.URL+appsPath+"/storefront/hook", actToken, nil)
	if status != http.StatusCreated {
		t.Fatalf("create hook status = %d, body %s", status, body)
	}
	var hook struct {
		Path   string `json:"path"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(body, &hook); err != nil {
		t.Fatalf("decode hook: %v", err)
	}
	if hook.Secret == "" || hook.Path != "/api/hooks/"+createdApp.ID {
		t.Fatalf("hook = %+v, want a secret and the application's own path", hook)
	}
	hookBody := []byte(`{"ref":"refs/heads/release"}`)
	mac := hmac.New(sha256.New, []byte(hook.Secret))
	mac.Write(hookBody)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	status, body = postSigned(t, server.URL+hook.Path, signature, hookBody)
	if status != http.StatusAccepted {
		t.Fatalf("signed hook status = %d, want 202; body %s", status, body)
	}
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode hook deployments: %v", err)
	}
	if len(queued) != 1 || queued[0].Actor != "hook" {
		t.Fatalf("the hook queued %+v, want one row whose actor is hook", queued)
	}
	pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })

	// A signature under a secret nobody issued is the same 404 an
	// application nobody holds gets: the endpoint says nothing about what
	// exists.
	badMAC := hmac.New(sha256.New, []byte("not the secret"))
	badMAC.Write(hookBody)
	status, _ = postSigned(t, server.URL+hook.Path, "sha256="+hex.EncodeToString(badMAC.Sum(nil)), hookBody)
	if status != http.StatusNotFound {
		t.Errorf("a wrongly signed hook = %d, want 404", status)
	}
	status, _ = postSigned(t, server.URL+"/api/hooks/00000000", signature, hookBody)
	if status != http.StatusNotFound {
		t.Errorf("a hook for an application nobody holds = %d, want 404", status)
	}

	// 14b. Build packs: a registry the hub holds, an application built from
	// a Dockerfile on the host that runs it, and a build host refused
	// without one. The password reaches the agent and nothing else.
	const registryPassword = "e2e-registry-token"
	registryBody, err := json.Marshal(map[string]any{
		"name": "e2e-registry", "server": "registry.e2e.test",
		"username": "acme", "password": registryPassword,
	})
	if err != nil {
		t.Fatalf("marshal registry body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/registries", actToken, registryBody)
	if status != http.StatusCreated {
		t.Fatalf("create registry status = %d, body %s", status, body)
	}
	var registry model.Registry
	if err := json.Unmarshal(body, &registry); err != nil {
		t.Fatalf("decode created registry: %v", err)
	}
	if strings.Contains(string(body), registryPassword) {
		t.Error("the created registry carries its password back")
	}
	status, body = doRequest(t, http.MethodGet, server.URL+"/api/registries", readToken, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "registry.e2e.test") {
		t.Fatalf("list registries status = %d, body %s", status, body)
	}
	if strings.Contains(string(body), registryPassword) {
		t.Error("the registry listing shows a password")
	}

	builtBody, err := json.Marshal(map[string]any{
		"name": "builder", "kind": string(model.KindDockerfile),
		"source": map[string]any{
			"url": "https://example.test/acme/shop.git", "ref": "main",
			"dockerfile": "services/api/Dockerfile", "context": "services/api",
		},
		"hosts": []string{host.Name}, "registry_id": registry.Name,
	})
	if err != nil {
		t.Fatalf("marshal built application body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+appsPath, actToken, builtBody)
	if status != http.StatusCreated {
		t.Fatalf("create built application status = %d, body %s", status, body)
	}
	var builtApp model.Application
	if err := json.Unmarshal(body, &builtApp); err != nil {
		t.Fatalf("decode built application: %v", err)
	}
	if builtApp.RegistryID != registry.ID {
		t.Errorf("the application's registry = %q, want %q: the body named it by name", builtApp.RegistryID, registry.ID)
	}

	// A build-time variable is what a build is given; a run-time one is not.
	for _, v := range []map[string]any{
		{"scope": "application", "scope_id": builtApp.ID, "name": "VERSION", "value": "1.4", "build_time": true},
		{"scope": "application", "scope_id": builtApp.ID, "name": "RUNTIME_ONLY", "value": "yes"},
	} {
		variableBody, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal variable body: %v", err)
		}
		status, body = doRequest(t, http.MethodPut, server.URL+"/api/variables", actToken, variableBody)
		if status != http.StatusOK {
			t.Fatalf("set variable %v status = %d, body %s", v["name"], status, body)
		}
	}

	before := len(mustSlice(fakeD.sent()))
	status, body = doRequest(t, http.MethodPost, server.URL+appsPath+"/builder/deploy", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("deploy the built application status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode queued build deployments: %v", err)
	}
	built := pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })
	if built.Status != model.DeploymentSucceeded {
		t.Fatalf("the built application's deployment is %q, log %q", built.Status, built.Log)
	}
	sentDeploys := mustSlice(fakeD.sent())
	if len(sentDeploys) <= before {
		t.Fatalf("the agent ran %d deploys, want one more than %d", len(sentDeploys), before)
	}
	spec := sentDeploys[len(sentDeploys)-1]
	if spec.Kind != model.KindDockerfile {
		t.Errorf("the agent was sent kind %q, want %q", spec.Kind, model.KindDockerfile)
	}
	if spec.Source.Dockerfile != "services/api/Dockerfile" || spec.Source.Context != "services/api" {
		t.Errorf("the agent was sent %+v, want the application's own build fields", spec.Source)
	}
	if spec.BuildArgs["VERSION"] != "1.4" {
		t.Errorf("build args = %v, want the build-time variable", spec.BuildArgs)
	}
	if _, ok := spec.BuildArgs["RUNTIME_ONLY"]; ok {
		t.Errorf("build args = %v, want no run-time variable in them", spec.BuildArgs)
	}
	if spec.Registry == nil || spec.Registry.Password != registryPassword {
		t.Fatalf("the agent was sent registry %+v, want the credential in clear", spec.Registry)
	}

	// A build host with nowhere to push is refused before anything is
	// written, and a registry an application still names cannot be removed.
	refusedBody, err := json.Marshal(map[string]any{
		"name": "no-registry", "kind": string(model.KindDockerfile),
		"source": map[string]any{"url": "https://example.test/acme/shop.git"},
		"hosts":  []string{host.Name}, "build_host_id": host.Name,
	})
	if err != nil {
		t.Fatalf("marshal refused application body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+appsPath, actToken, refusedBody)
	if status != http.StatusBadRequest {
		t.Fatalf("a build host with no registry = %d, want 400; body %s", status, body)
	}
	status, body = doRequest(t, http.MethodDelete, server.URL+"/api/registries/"+registry.ID, actToken, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("removing a registry in use = %d, want 400; body %s", status, body)
	}

	// Runtime settings and a task: the settings travel with the next deploy,
	// and running a task by id reaches the application's own container with
	// the argv the task was written down with.
	settingsPath := appsPath + "/storefront/settings"
	settingsBody := []byte(`{"services":{"web":{"restart":"always","memory":536870912,` +
		`"labels":{"e2e.owner":"platform"},"healthcheck":{"test":["curl","-f","http://localhost/"]}}}}`)
	status, body = doRequest(t, http.MethodPut, server.URL+settingsPath, actToken, settingsBody)
	if status != http.StatusOK {
		t.Fatalf("set settings status = %d, body %s", status, body)
	}
	status, body = doRequest(t, http.MethodGet, server.URL+settingsPath, readToken, nil)
	if status != http.StatusOK || !strings.Contains(string(body), "unless") && !strings.Contains(string(body), "always") {
		t.Fatalf("get settings status = %d, body %s", status, body)
	}

	tasksPath := appsPath + "/storefront/tasks"
	status, body = doRequest(t, http.MethodPost, server.URL+tasksPath, actToken,
		[]byte(`{"name":"list","service":"web","argv":["ls","/"],"schedule":"every 15m"}`))
	if status != http.StatusCreated {
		t.Fatalf("create task status = %d, body %s", status, body)
	}
	var task model.ApplicationTask
	if err := json.Unmarshal(body, &task); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+tasksPath+"/"+task.ID+"/run", actToken, nil)
	if status != http.StatusOK {
		t.Fatalf("run task status = %d, body %s", status, body)
	}
	var taskResult model.CommandResult
	if err := json.Unmarshal(body, &taskResult); err != nil {
		t.Fatalf("decode task result: %v", err)
	}
	if !taskResult.OK || !strings.Contains(taskResult.Output, "ls /") {
		t.Fatalf("task result = %+v, want the agent's own output", taskResult)
	}
	specs := fakeD.taskSpecs()
	if len(specs) != 1 || strings.Join(specs[0].Argv, " ") != "ls /" || specs[0].Service != "web" {
		t.Fatalf("the agent ran %+v, want the stored argv in the named service", specs)
	}

	// A run is an event, with what the task printed in it.
	status, body = doRequest(t, http.MethodGet, server.URL+"/api/events?kind=task_succeeded", readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("events status = %d, body %s", status, body)
	}
	var taskEvents []model.Event
	if err := json.Unmarshal(body, &taskEvents); err != nil {
		t.Fatalf("decode events: %v", err)
	}
	if len(taskEvents) != 1 || strings.Contains(taskEvents[0].Message, "ls /") ||
		!strings.Contains(taskEvents[0].Message, "succeeded") {
		t.Fatalf("task events = %+v, want one that says it succeeded and nothing of what the task printed", taskEvents)
	}

	// The next deploy carries the settings to the host.
	status, body = doRequest(t, http.MethodPost, server.URL+deployPath, actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("deploy after settings status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode queued deployments: %v", err)
	}
	pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })
	deploys, _ = fakeD.sent()
	last := deploys[len(deploys)-1]
	if got := last.Settings.Services["web"]; got.Restart != model.RestartAlways || got.Memory != 536870912 {
		t.Errorf("the agent was sent %+v, want the application's runtime settings", last.Settings)
	}

	// The dashboard shows the history and the log behind the same session.
	deploymentPage := getWithSession(t, server.URL+"/deployments/"+first.ID, session)
	for _, want := range []string{"storefront", "succeeded", "nginx@sha256:one"} {
		if !strings.Contains(deploymentPage, want) {
			t.Errorf("the deployment page does not mention %q", want)
		}
	}

	// 15. The proxy, over the same HTTP paths an operator uses: turning it on
	// sends the host a route set, adding a domain sends a new one, and a
	// redirect travels as the domain it points at rather than as its id --
	// the agent knows nothing about ids.
	proxyPath := "/api/hosts/" + host.Name + "/proxy"
	status, body = doRequest(t, http.MethodPost, server.URL+proxyPath, actToken,
		[]byte(`{"enabled": true, "email": "ops@e2e.test"}`))
	if status != http.StatusOK {
		t.Fatalf("enable proxy status = %d, body %s", status, body)
	}
	var proxyState model.ProxyState
	if err := json.Unmarshal(body, &proxyState); err != nil {
		t.Fatalf("decode proxy state: %v", err)
	}
	if !proxyState.Enabled || proxyState.Email != "ops@e2e.test" || len(proxyState.Routes) != 0 {
		t.Fatalf("proxy state = %+v, want it on, with the email and no routes yet", proxyState)
	}

	domainsPath := appsPath + "/storefront/domains"
	for _, d := range []string{
		`{"domain": "shop.e2e.test", "host": "` + host.Name + `", "service": "web", "port": 8080}`,
		`{"domain": "www.e2e.test", "host": "` + host.Name + `", "redirect_to": "shop.e2e.test"}`,
	} {
		status, body = doRequest(t, http.MethodPost, server.URL+domainsPath, actToken, []byte(d))
		if status != http.StatusCreated {
			t.Fatalf("add domain %s status = %d, body %s", d, status, body)
		}
	}

	// Configuring a proxy is detached from the request that asked for it, so
	// this is what the agent has been sent rather than what the call
	// returned.
	// Three route sets so far: one for turning the proxy on, and one for each
	// domain. Every change sends the host the whole set again.
	proxySpec := waitForProxySpec(t, fakeP, 3, 10*time.Second)
	if !proxySpec.Enabled || proxySpec.Email != "ops@e2e.test" {
		t.Errorf("the agent was sent %+v, want the proxy on with the email", proxySpec)
	}
	routes := map[string]model.ProxyRoute{}
	for _, r := range proxySpec.Routes {
		routes[r.Domain] = r
	}
	if got := routes["shop.e2e.test"]; got.Service != "web" || got.Port != 8080 || !got.TLS ||
		got.Project != "e2e-shop-production-storefront-"+createdApp.ID {
		t.Errorf("shop.e2e.test travelled as %+v, want the service, the port and the compose project", got)
	}
	if got := routes["www.e2e.test"]; got.RedirectTo != "shop.e2e.test" {
		t.Errorf("www.e2e.test travelled as %+v, want it redirecting to the domain, not to an id", got)
	}

	// The outcome is an event, not a response.
	events := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=proxy_configured", readToken,
		10*time.Second, func(es []model.Event) bool { return len(es) > 0 })
	if events[0].Severity != model.Info || !strings.Contains(events[0].Message, host.Name) {
		t.Errorf("proxy_configured = %+v, want an info event naming the host", events[0])
	}

	status, body = doRequest(t, http.MethodGet, server.URL+domainsPath, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("list domains status = %d, body %s", status, body)
	}
	var listed []model.Domain
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatalf("decode domains: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("domains = %+v, want the two just added", listed)
	}

	// The dashboard shows them behind the same session as every other page.
	projectsPage = getWithSession(t, server.URL+"/projects", session)
	for _, want := range []string{"shop.e2e.test", "www.e2e.test"} {
		if !strings.Contains(projectsPage, want) {
			t.Errorf("the projects page does not mention %q", want)
		}
	}
	hostPage := getWithSession(t, server.URL+"/hosts/"+host.Name, session)
	if !strings.Contains(hostPage, "ops@e2e.test") {
		t.Error("the host page does not show the proxy's certificate account address")
	}

	status, body = doRequest(t, http.MethodDelete, server.URL+domainsPath+"/www.e2e.test", actToken, nil)
	if status != http.StatusNoContent {
		t.Fatalf("remove domain status = %d, body %s", status, body)
	}
	proxySpec = waitForProxySpec(t, fakeP, 4, 10*time.Second)
	if len(proxySpec.Routes) != 1 || proxySpec.Routes[0].Domain != "shop.e2e.test" {
		t.Errorf("after the removal the agent was sent %+v, want the one remaining route", proxySpec.Routes)
	}

	// 15a. A host with no public address of its own, over the same HTTP paths
	// an operator uses: a Cloudflare credential, the tunnel attached to the
	// host the agent is reporting as, and the connector token reaching that
	// agent as a command. The provider is the fake wired into svc's Config
	// above, so nothing here talks to Cloudflare -- which is also what the
	// tunnels spec and the change verify-cloudflare-tunnel mean by the
	// provider being unverified.
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/tunnel-credentials", actToken,
		[]byte(`{"provider": "cloudflare", "name": "cf", "account_id": "acct", `+
			`"zone_id": "zone", "token": "cf-api-token"}`))
	if status != http.StatusCreated {
		t.Fatalf("add tunnel credential status = %d, body %s", status, body)
	}
	if strings.Contains(string(body), "cf-api-token") {
		t.Errorf("the created credential carries its own token: %s", body)
	}

	tunnelPath := "/api/hosts/" + host.Name + "/tunnel"
	status, body = doRequest(t, http.MethodPost, server.URL+tunnelPath, actToken, []byte(`{"credential": "cf"}`))
	if status != http.StatusOK {
		t.Fatalf("attach tunnel status = %d, body %s", status, body)
	}
	var tunnelState model.TunnelState
	if err := json.Unmarshal(body, &tunnelState); err != nil {
		t.Fatalf("decode tunnel state: %v", err)
	}
	if !tunnelState.Attached || tunnelState.Provider != model.CloudflareTunnel ||
		tunnelState.CredentialName != "cf" || tunnelState.Hostname != "shop.e2e.test" {
		t.Fatalf("tunnel state = %+v, want it attached to the cloudflare credential, serving the host's domain",
			tunnelState)
	}

	// What the provider was asked for happened inside the request: a wrong
	// account id is an error an operator reads, not an event they find later.
	names, _, ingress, dnsWritten, _ := tunnelProvider.calls()
	if len(names) != 1 || !strings.Contains(names[0], host.Name) {
		t.Fatalf("the provider created %v, want one tunnel named after the host", names)
	}
	if len(ingress) != 1 || len(ingress[0]) != 1 ||
		ingress[0][0].Hostname != "shop.e2e.test" || ingress[0][0].Service != tunnel.ProxyService {
		t.Fatalf("the provider was given the ingress %+v, want the host's domain pointed at its own proxy", ingress)
	}
	if len(dnsWritten) != 1 || len(dnsWritten[0]) != 1 || dnsWritten[0][0] != "shop.e2e.test" {
		t.Fatalf("the provider wrote DNS for %v, want the host's one domain", dnsWritten)
	}

	// The host is told separately, on a goroutine the request did not wait on,
	// and the connector token it is told is the provider's own.
	tunnelSpec := waitForTunnelSpec(t, fakeT, 1, 10*time.Second)
	if !tunnelSpec.Enabled || tunnelSpec.Provider != model.CloudflareTunnel ||
		tunnelSpec.Token != tunnelProvider.token {
		t.Errorf("the agent was sent %+v, want the cloudflare tunnel on with the connector token", tunnelSpec)
	}
	if len(tunnelSpec.Hostnames) != 1 || tunnelSpec.Hostnames[0] != "shop.e2e.test" {
		t.Errorf("the agent was told it serves %v, want the host's one domain", tunnelSpec.Hostnames)
	}

	// And it reads back the same way everywhere: over the API, through MCP,
	// and on the host's own page.
	status, body = doRequest(t, http.MethodGet, server.URL+tunnelPath, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("get tunnel status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &tunnelState); err != nil {
		t.Fatalf("decode tunnel state: %v", err)
	}
	if !tunnelState.Attached || tunnelState.CredentialID == "" {
		t.Errorf("tunnel state = %+v, want it attached, naming the credential", tunnelState)
	}

	listTunnelsRes, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_tunnels"})
	if err != nil {
		t.Fatalf("CallTool(list_tunnels): %v", err)
	}
	if listTunnelsRes.IsError {
		t.Fatalf("list_tunnels: IsError, content = %v", listTunnelsRes.Content)
	}
	var listing model.TunnelListing
	structured, err = json.Marshal(listTunnelsRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal list_tunnels structured content: %v", err)
	}
	if err := json.Unmarshal(structured, &listing); err != nil {
		t.Fatalf("unmarshal list_tunnels structured content: %v", err)
	}
	if len(listing.Credentials) != 1 || listing.Credentials[0].Name != "cf" {
		t.Fatalf("list_tunnels credentials = %+v, want the one that was added", listing.Credentials)
	}
	if len(listing.Hosts) != 1 || listing.Hosts[0].HostID != host.ID || !listing.Hosts[0].Attached {
		t.Fatalf("list_tunnels hosts = %+v, want the attached host", listing.Hosts)
	}
	if strings.Contains(string(structured), "cf-api-token") {
		t.Errorf("list_tunnels carries the account token: %s", structured)
	}

	hostPage = getWithSession(t, server.URL+"/hosts/"+host.Name, session)
	for _, want := range []string{"cloudflare tunnel cf", "shop.e2e.test"} {
		if !strings.Contains(hostPage, want) {
			t.Errorf("the host page does not mention %q", want)
		}
	}

	// Detaching takes the host's own connector down first and then gives the
	// provider back what it was holding.
	status, body = doRequest(t, http.MethodDelete, server.URL+tunnelPath, actToken, nil)
	if status != http.StatusNoContent {
		t.Fatalf("detach tunnel status = %d, body %s", status, body)
	}
	tunnelSpec = waitForTunnelSpec(t, fakeT, 2, 10*time.Second)
	if tunnelSpec.Enabled {
		t.Errorf("the agent was sent %+v, want the tunnel off", tunnelSpec)
	}
	providerDeadline := time.Now().Add(10 * time.Second)
	for {
		_, deleted, _, _, dnsGone := tunnelProvider.calls()
		if len(deleted) == 1 && deleted[0] == tunnelProvider.tunnelID && len(dnsGone) == 1 {
			break
		}
		if !time.Now().Before(providerDeadline) {
			t.Fatalf("the provider was not asked to delete the tunnel and its records: %v, %v", deleted, dnsGone)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The account credential outlives one host's tunnel: it serves a fleet.
	status, body = doRequest(t, http.MethodGet, server.URL+"/api/tunnel-credentials", readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("list tunnel credentials status = %d, body %s", status, body)
	}
	var credentials []model.TunnelCredential
	if err := json.Unmarshal(body, &credentials); err != nil {
		t.Fatalf("decode tunnel credentials: %v", err)
	}
	if len(credentials) != 1 || credentials[0].Name != "cf" {
		t.Fatalf("tunnel credentials = %+v, want the account still there", credentials)
	}

	// How the host took both commands arrived as events, not as responses.
	events = pollUntil[[]model.Event](t, server.URL+"/api/events?kind=tunnel_configured", readToken,
		10*time.Second, func(es []model.Event) bool { return len(es) >= 2 })
	if events[0].Severity != model.Info || !strings.Contains(events[0].Message, host.Name) {
		t.Errorf("tunnel_configured = %+v, want an info event naming the host", events[0])
	}

	// 15b. Wildcard domains and instant addresses, over the same HTTP paths:
	// giving the host a wildcard domain and letting the deploy already
	// exercised above finish again gives storefront an address of its own,
	// without disturbing the real domain it already had.
	wildcardPath := "/api/hosts/" + host.Name + "/wildcard"
	status, body = doRequest(t, http.MethodPost, server.URL+wildcardPath, actToken,
		[]byte(`{"domain": "apps.e2e-web-1.e2e.test"}`))
	if status != http.StatusOK {
		t.Fatalf("set wildcard status = %d, body %s", status, body)
	}
	var wildcard struct {
		Domain string `json:"domain"`
	}
	if err := json.Unmarshal(body, &wildcard); err != nil {
		t.Fatalf("decode wildcard: %v", err)
	}
	if wildcard.Domain != "apps.e2e-web-1.e2e.test" {
		t.Fatalf("wildcard = %+v, want the domain just set", wildcard)
	}
	status, body = doRequest(t, http.MethodGet, server.URL+wildcardPath, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("get wildcard status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &wildcard); err != nil {
		t.Fatalf("decode wildcard: %v", err)
	}
	if wildcard.Domain != "apps.e2e-web-1.e2e.test" {
		t.Fatalf("get wildcard = %+v, want what was just set", wildcard)
	}

	fakeD.next("3333333333333333333333333333333333333333", map[string]string{"web": "nginx@sha256:three"})
	status, body = doRequest(t, http.MethodPost, server.URL+deployPath, actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("third deploy status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &queued); err != nil {
		t.Fatalf("decode queued deployments: %v", err)
	}
	pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+queued[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })

	// The instant address travels to the agent the same way any other domain
	// does, alongside the real one that was already there.
	proxySpec = waitForProxySpec(t, fakeP, 5, 10*time.Second)
	wantInstant := "storefront-production.apps.e2e-web-1.e2e.test"
	routes = map[string]model.ProxyRoute{}
	for _, r := range proxySpec.Routes {
		routes[r.Domain] = r
	}
	if _, ok := routes["shop.e2e.test"]; !ok {
		t.Errorf("the agent was sent %+v, want the real domain still among the routes", proxySpec.Routes)
	}
	if got := routes[wantInstant]; got.Service != "storefront" || got.Port != model.InstantPort {
		t.Errorf("%s travelled as %+v, want the application's own name on port %d", wantInstant, got, model.InstantPort)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+domainsPath, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("list domains after the wildcard status = %d, body %s", status, body)
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatalf("decode domains: %v", err)
	}
	var instant model.Domain
	found = false
	for _, d := range listed {
		if d.Domain == wantInstant {
			instant, found = d, true
		}
	}
	if !found {
		t.Fatalf("domains = %+v, want the instant address %q among them", listed, wantInstant)
	}
	if !instant.Instant {
		t.Errorf("the instant address = %+v, want Instant true", instant)
	}

	hostPage = getWithSession(t, server.URL+"/hosts/"+host.Name, session)
	if !strings.Contains(hostPage, wantInstant) {
		t.Errorf("the host page does not mention the instant address %q", wantInstant)
	}

	// 16. Cloud provisioning, over the same HTTP path, against the fake
	// provider wired into svc's Config above: a credential, a server
	// provisioned on it (immediately "running" -- the fake answers with no
	// delay, so this step does not wait on the 30s ticker), and a delete
	// that removes the host it created.
	credBody, err := json.Marshal(map[string]any{"provider": "hetzner", "name": "e2e-prod", "token": "e2e-provider-token"})
	if err != nil {
		t.Fatalf("marshal credential body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/cloud/credentials", actToken, credBody)
	if status != http.StatusCreated {
		t.Fatalf("create cloud credential status = %d, body = %s", status, body)
	}
	var credential model.CloudCredential
	if err := json.Unmarshal(body, &credential); err != nil {
		t.Fatalf("decode cloud credential: %v", err)
	}
	if strings.Contains(string(body), "e2e-provider-token") {
		t.Fatalf("the created credential returned its token: %s", body)
	}

	serverBody, err := json.Marshal(map[string]any{
		"credential": credential.ID, "name": "e2e-cloud-1", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("marshal cloud server body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/cloud/servers", actToken, serverBody)
	if status != http.StatusCreated {
		t.Fatalf("provision cloud server status = %d, body = %s", status, body)
	}
	var cloudServer model.CloudServer
	if err := json.Unmarshal(body, &cloudServer); err != nil {
		t.Fatalf("decode cloud server: %v", err)
	}
	if cloudServer.HostID == "" {
		t.Fatal("provisioned server has no host_id")
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/hosts/"+cloudServer.HostID, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("get the provisioned host status = %d, body = %s", status, body)
	}

	status, body = doRequest(t, http.MethodDelete, server.URL+"/api/cloud/servers/"+cloudServer.ID, actToken, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete cloud server status = %d, body = %s", status, body)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/hosts/"+cloudServer.HostID, readToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("get the deleted server's host status = %d, want 404, body = %s", status, body)
	}

	status, body = doRequest(t, http.MethodGet, server.URL+"/api/cloud/servers/"+cloudServer.ID, readToken, nil)
	if status != http.StatusOK {
		t.Fatalf("get the deleted cloud server status = %d, body = %s", status, body)
	}
	if err := json.Unmarshal(body, &cloudServer); err != nil {
		t.Fatalf("decode deleted cloud server: %v", err)
	}
	if cloudServer.Status != model.CloudServerDeleted {
		t.Fatalf("deleted server status = %q, want %q", cloudServer.Status, model.CloudServerDeleted)
	}

	// 16b. A server placed in a project and an environment, read back over MCP, and rebooted over MCP: the provider
	// is asked once with its own id, and the action and server_rebooted events name what happened.
	placedBody, err := json.Marshal(map[string]any{
		"credential": credential.ID, "name": "e2e-cloud-2", "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
		"project": "access-shop", "environment": "production",
	})
	if err != nil {
		t.Fatalf("marshal placed cloud server body: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/cloud/servers", actToken, placedBody)
	if status != http.StatusCreated {
		t.Fatalf("provision placed cloud server status = %d, body = %s", status, body)
	}
	var placed model.CloudServer
	if err := json.Unmarshal(body, &placed); err != nil {
		t.Fatalf("decode placed cloud server: %v", err)
	}
	if placed.ProjectID != shop.ID || placed.EnvironmentID == "" {
		t.Fatalf("placed server = project %q environment %q, want project %q and an environment",
			placed.ProjectID, placed.EnvironmentID, shop.ID)
	}
	getPlaced, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_cloud_server", Arguments: map[string]any{"server": "e2e-cloud-2"},
	})
	if err != nil || getPlaced.IsError {
		t.Fatalf("CallTool(get_cloud_server): %v, %+v", err, getPlaced)
	}
	if text := getPlaced.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, shop.ID) ||
		!strings.Contains(text, placed.EnvironmentID) {
		t.Errorf("get_cloud_server = %s, want both placement ids", text)
	}
	// The fake answers running at once, but the ticker has not run; the row is creating until it does.
	if err := org.SetCloudServerStatus(e2eCtx, placed.ID, model.CloudServerRunning, "203.0.113.50"); err != nil {
		t.Fatalf("SetCloudServerStatus: %v", err)
	}
	rebootRes, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "reboot_server", Arguments: map[string]any{"server": "e2e-cloud-2"},
	})
	if err != nil || rebootRes.IsError {
		t.Fatalf("CallTool(reboot_server): %v, %+v", err, rebootRes)
	}
	cloudProvider.mu.Lock()
	rebooted := append([]string(nil), cloudProvider.rebooted...)
	cloudProvider.mu.Unlock()
	if len(rebooted) != 1 || rebooted[0] != placed.ProviderID {
		t.Errorf("provider reboots = %v, want [%s]", rebooted, placed.ProviderID)
	}
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action&limit=200", readToken, 10*time.Second,
		func(events []model.Event) bool {
			for _, e := range events {
				if strings.Contains(e.Message, "cloud server e2e-cloud-2 reboot requested by") {
					return true
				}
			}
			return false
		})
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=server_rebooted", readToken, 10*time.Second,
		func(events []model.Event) bool {
			return len(events) == 1 && strings.Contains(events[0].Message, "cloud server e2e-cloud-2 reboot accepted")
		})

	// 17. Managed databases, over the same HTTP path an operator uses: a
	// storage target, a database brought up through the deploy path, its
	// connection URL shown once and revealed once more, a backup, a
	// verification and a restore -- each answered before the host has done
	// the work, and each finished by the agent on the other end.
	const targetSecret = "e2e-storage-secret"
	targetBody := []byte(`{"name":"e2e-offsite","endpoint":"https://s3.example.test","region":"eu-central-1",` +
		`"bucket":"e2e-dumps","access_key_id":"AKIAE2E","secret_access_key":"` + targetSecret + `","path_style":true}`)
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/storage-targets", actToken, targetBody)
	if status != http.StatusCreated {
		t.Fatalf("create storage target = %d, want 201; body %s", status, body)
	}
	if strings.Contains(string(body), targetSecret) {
		t.Errorf("the storage target response carries the secret access key: %s", body)
	}

	const databasesPath = "/api/projects/e2e-shop/environments/production/databases"
	dbBody := []byte(`{"name":"orders","engine":"postgresql","host":"` + host.Name + `"}`)
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath, actToken, dbBody)
	if status != http.StatusCreated {
		t.Fatalf("create database = %d, want 201; body %s", status, body)
	}
	var created struct {
		model.Database
		ConnectionURL string `json:"connection_url"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode the created database: %v", err)
	}
	if created.Status != model.DatabaseCreating {
		t.Errorf("the database answered %q, want %q", created.Status, model.DatabaseCreating)
	}
	if !strings.HasPrefix(created.ConnectionURL, "postgresql://orders:") {
		t.Fatalf("connection url = %q, want a postgresql URL for orders", created.ConnectionURL)
	}
	password := strings.TrimSuffix(strings.TrimPrefix(created.ConnectionURL, "postgresql://orders:"), "@")
	if at := strings.Index(password, "@"); at >= 0 {
		password = password[:at]
	}

	running := pollUntil[[]model.Database](t, server.URL+databasesPath, readToken, 10*time.Second,
		func(dbs []model.Database) bool {
			return len(dbs) == 1 && dbs[0].Status != model.DatabaseCreating
		})
	if running[0].Status != model.DatabaseRunning {
		t.Fatalf("the database is %q, want running", running[0].Status)
	}

	// The database went out as a deploy carrying a compose file the hub
	// wrote, with the password in the variables that become the .env rather
	// than in the compose file itself.
	deploys, _ = fakeD.sent()
	var dbDeploy model.DeploySpec
	for _, d := range deploys {
		if d.ApplicationID == created.ID {
			dbDeploy = d
		}
	}
	if dbDeploy.Compose == "" {
		t.Fatalf("no deploy carried the database's compose file; the agent saw %d deploys", len(deploys))
	}
	for _, want := range []string{
		"image: \"postgres:19-alpine\"",
		"container_name: \"" + model.DatabaseContainer(created.ID) + "\"",
		"name: \"" + model.DatabaseVolume(created.ID) + "\"",
		"${MACHINATOR_DATABASE_PASSWORD}",
	} {
		if !strings.Contains(dbDeploy.Compose, want) {
			t.Errorf("the generated compose file does not carry %q:\n%s", want, dbDeploy.Compose)
		}
	}
	if strings.Contains(dbDeploy.Compose, password) {
		t.Errorf("the generated compose file carries the password in clear:\n%s", dbDeploy.Compose)
	}
	if dbDeploy.Variables["MACHINATOR_DATABASE_PASSWORD"] != password {
		t.Errorf("the deploy's variables = %v, want the database's own password", dbDeploy.Variables)
	}

	// A listing never carries the URL, a plain read carries an empty one, and
	// revealing it takes the act scope.
	status, body = doRequest(t, http.MethodGet, server.URL+databasesPath, readToken, nil)
	if status != http.StatusOK || strings.Contains(string(body), password) {
		t.Errorf("the database listing = %d, body %s: it must not carry the password", status, body)
	}
	status, body = doRequest(t, http.MethodGet, server.URL+databasesPath+"/orders", readToken, nil)
	if status != http.StatusOK || strings.Contains(string(body), password) {
		t.Errorf("reading one database = %d, body %s: it must not carry the password", status, body)
	}
	status, _ = doRequest(t, http.MethodGet, server.URL+databasesPath+"/orders?reveal=true", readToken, nil)
	if status != http.StatusForbidden {
		t.Errorf("revealing with a read-only token = %d, want 403", status)
	}
	status, body = doRequest(t, http.MethodGet, server.URL+databasesPath+"/orders?reveal=true", actToken, nil)
	if status != http.StatusOK || !strings.Contains(string(body), password) {
		t.Fatalf("revealing with the act token = %d, body %s", status, body)
	}

	// The backup: queued, carried out by the agent, and recorded.
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath+"/orders/backup", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("backup = %d, want 202; body %s", status, body)
	}
	var queuedBackup model.Backup
	if err := json.Unmarshal(body, &queuedBackup); err != nil {
		t.Fatalf("decode the queued backup: %v", err)
	}
	if queuedBackup.Status != model.BackupRunning {
		t.Errorf("the backup answered %q, want %q", queuedBackup.Status, model.BackupRunning)
	}
	backups := pollUntil[[]model.Backup](t, server.URL+databasesPath+"/orders/backups", readToken, 10*time.Second,
		func(bs []model.Backup) bool { return len(bs) == 1 && bs[0].Status != model.BackupRunning })
	if backups[0].Status != model.BackupSucceeded {
		t.Fatalf("the backup is %q, log %q", backups[0].Status, backups[0].Log)
	}
	if backups[0].SizeBytes != backupSize {
		t.Errorf("the backup recorded %d bytes, want the agent's %d", backups[0].SizeBytes, backupSize)
	}
	sentBackups, _ := fakeB.sent()
	if len(sentBackups) != 1 {
		t.Fatalf("the agent ran %d backups, want 1", len(sentBackups))
	}
	// The target's own credential travels in clear, exactly as an
	// application's variables do: the agent signs its own request and cannot
	// open a ciphertext the hub sealed.
	if sentBackups[0].Storage.SecretAccessKey != targetSecret || sentBackups[0].Storage.Bucket != "e2e-dumps" {
		t.Errorf("the agent was sent %+v, want the storage target in clear", sentBackups[0].Storage)
	}
	if sentBackups[0].Container != model.DatabaseContainer(created.ID) || sentBackups[0].Key != backups[0].Key {
		t.Errorf("the agent was sent %+v, want the database's container and the row's key", sentBackups[0])
	}
	if sentBackups[0].Password != password {
		t.Error("the agent was sent a different password from the one the connection url carries")
	}

	// The verification: the same dump into a scratch container, and the row
	// moves to verified only because the copy answered.
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/backups/"+backups[0].ID+"/verify", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("verify = %d, want 202; body %s", status, body)
	}
	verified := pollUntil[[]model.Backup](t, server.URL+databasesPath+"/orders/backups", readToken, 10*time.Second,
		func(bs []model.Backup) bool { return len(bs) == 1 && bs[0].Status == model.BackupVerified })
	if verified[0].Status != model.BackupVerified {
		t.Fatalf("the backup is %q, want verified", verified[0].Status)
	}
	_, restores := fakeB.sent()
	if len(restores) != 1 || !restores[0].Verify {
		t.Fatalf("the agent was sent %+v, want one restore with verify set", restores)
	}

	// The restore: the same command with the flag off, which is what makes
	// the real restore one that has already been shown to work.
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/backups/"+backups[0].ID+"/restore", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("restore = %d, want 202; body %s", status, body)
	}
	realRestore := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if _, rs := fakeB.sent(); len(rs) == 2 && !rs[1].Verify {
			realRestore = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !realRestore {
		t.Error("the agent never received a restore with verify unset")
	}

	// An application in the same environment now deploys with the database's
	// connection URL, without anyone having wired one up.
	status, body = doRequest(t, http.MethodPost, server.URL+deployPath, actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("deploy after the database = %d, want 202; body %s", status, body)
	}
	var afterDatabase []model.Deployment
	if err := json.Unmarshal(body, &afterDatabase); err != nil {
		t.Fatalf("decode the queued deployments: %v", err)
	}
	pollUntil[model.Deployment](t, server.URL+"/api/deployments/"+afterDatabase[0].ID, readToken,
		10*time.Second, func(d model.Deployment) bool { return d.Status.Done() })
	deploys, _ = fakeD.sent()
	last = deploys[len(deploys)-1]
	if got := last.Variables["DATABASE_URL_ORDERS"]; !strings.HasPrefix(got, "postgresql://orders:") {
		t.Errorf("the application was deployed with DATABASE_URL_ORDERS = %q, want the database's connection url", got)
	}

	// And a model sees the database through MCP, with no URL anywhere in it.
	listDatabasesRes, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_databases"})
	if err != nil {
		t.Fatalf("CallTool(list_databases): %v", err)
	}
	if listDatabasesRes.IsError {
		t.Fatalf("list_databases: IsError, content = %v", listDatabasesRes.Content)
	}
	mcpDatabases, err := json.Marshal(listDatabasesRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal list_databases structured content: %v", err)
	}
	if !strings.Contains(string(mcpDatabases), `"name":"orders"`) {
		t.Errorf("list_databases = %s, want the database among them", mcpDatabases)
	}
	if strings.Contains(string(mcpDatabases), password) {
		t.Errorf("list_databases carries the password: %s", mcpDatabases)
	}

	// 17b. A Redis database's password is in no event and no backup log: it is created, backed up and fails a
	// restore, and everything the hub wrote about it is read back. Every collector here is a fake, so this is all
	// the test can carry; the command lines are the audit test's and the Docker tests'.
	redisBody := []byte(`{"name":"cache","engine":"redis","host":"` + host.Name + `"}`)
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath, actToken, redisBody)
	if status != http.StatusCreated {
		t.Fatalf("create redis database = %d, want 201; body %s", status, body)
	}
	var redisCreated struct {
		model.Database
		ConnectionURL string `json:"connection_url"`
	}
	if err := json.Unmarshal(body, &redisCreated); err != nil {
		t.Fatalf("decode the created redis database: %v", err)
	}
	redisURL, err := url.Parse(redisCreated.ConnectionURL)
	if err != nil {
		t.Fatalf("parse the redis connection url: %v", err)
	}
	redisPassword, _ := redisURL.User.Password()
	if len(redisPassword) < 16 {
		t.Fatalf("the redis connection url %q carries no generated password", redisCreated.ConnectionURL)
	}
	pollUntil[[]model.Database](t, server.URL+databasesPath, readToken, 10*time.Second,
		func(dbs []model.Database) bool {
			for _, d := range dbs {
				if d.ID == redisCreated.ID {
					return d.Status != model.DatabaseCreating
				}
			}
			return false
		})
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath+"/cache/backup", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("redis backup = %d, want 202; body %s", status, body)
	}
	redisBackups := pollUntil[[]model.Backup](t, server.URL+databasesPath+"/cache/backups", readToken, 10*time.Second,
		func(bs []model.Backup) bool { return len(bs) == 1 && bs[0].Status != model.BackupRunning })
	fakeB.mu.Lock()
	fakeB.failRestore = "backup: redis did not answer OK"
	fakeB.mu.Unlock()
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/backups/"+redisBackups[0].ID+"/restore", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("redis restore = %d, want 202; body %s", status, body)
	}
	pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action&limit=1000", readToken, 10*time.Second,
		func(es []model.Event) bool {
			for _, e := range es {
				if e.Subject == "cache" && strings.Contains(e.Message, "failed") {
					return true
				}
			}
			return false
		})
	var written []byte
	for _, path := range []string{"/api/events?limit=1000", databasesPath + "/cache/backups"} {
		status, body = doRequest(t, http.MethodGet, server.URL+path, readToken, nil)
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d", path, status)
		}
		written = append(written, body...)
	}
	if !strings.Contains(string(written), "cache") {
		t.Fatal("the events and backups read back say nothing about the database")
	}
	if strings.Contains(string(written), redisPassword) {
		t.Error("the redis database's password is in an event or a backup log")
	}

	// 17c. A MariaDB database over the same path: created with its own image and root password variable, backed up as
	// mariadb, and destroyed, which the agent sees as one remove_database naming the container.
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath, actToken,
		[]byte(`{"name":"ledger","engine":"mariadb","host":"`+host.Name+`"}`))
	if status != http.StatusCreated {
		t.Fatalf("create mariadb database = %d, want 201; body %s", status, body)
	}
	var mariaCreated struct {
		model.Database
		ConnectionURL string `json:"connection_url"`
	}
	if err := json.Unmarshal(body, &mariaCreated); err != nil {
		t.Fatalf("decode the created mariadb database: %v", err)
	}
	if !strings.HasPrefix(mariaCreated.ConnectionURL, "mysql://root:") {
		t.Errorf("the mariadb connection url = %q, want a mysql:// url for root", mariaCreated.ConnectionURL)
	}
	pollUntil[[]model.Database](t, server.URL+databasesPath, readToken, 10*time.Second,
		func(dbs []model.Database) bool {
			for _, d := range dbs {
				if d.ID == mariaCreated.ID {
					return d.Status == model.DatabaseRunning
				}
			}
			return false
		})
	deploys, _ = fakeD.sent()
	var mariaDeploy model.DeploySpec
	for _, d := range deploys {
		if d.ApplicationID == mariaCreated.ID {
			mariaDeploy = d
		}
	}
	for _, want := range []string{"image: \"mariadb:11.8\"", `MARIADB_ROOT_PASSWORD: "${MACHINATOR_DATABASE_PASSWORD}"`} {
		if !strings.Contains(mariaDeploy.Compose, want) {
			t.Errorf("the mariadb compose file does not carry %q:\n%s", want, mariaDeploy.Compose)
		}
	}
	sentBefore, _ := fakeB.sent()
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath+"/ledger/backup", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("mariadb backup = %d, want 202; body %s", status, body)
	}
	pollUntil[[]model.Backup](t, server.URL+databasesPath+"/ledger/backups", readToken, 10*time.Second,
		func(bs []model.Backup) bool { return len(bs) == 1 && bs[0].Status != model.BackupRunning })
	sentAfter, _ := fakeB.sent()
	if len(sentAfter) != len(sentBefore)+1 || sentAfter[len(sentAfter)-1].Engine != model.EngineMariaDB {
		t.Errorf("the agent was not sent a mariadb backup: %+v", sentAfter)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+databasesPath+"/ledger/destroy", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("destroy = %d, want 202; body %s", status, body)
	}
	pollUntil[[]model.Database](t, server.URL+databasesPath, readToken, 10*time.Second,
		func(dbs []model.Database) bool {
			for _, d := range dbs {
				if d.ID == mariaCreated.ID {
					return false
				}
			}
			return true
		})
	fakeD.mu.Lock()
	removed := append([]string(nil), fakeD.removed...)
	fakeD.mu.Unlock()
	if len(removed) != 1 || removed[0] != mariaCreated.ID {
		t.Errorf("the agent removed %v, want the one mariadb database %s", removed, mariaCreated.ID)
	}

	// 18. Runbooks: a plan an AI operator wrote and asked to run, a person's
	// approval through the dashboard, and the steps carried out in order on
	// the real host through the real agent.
	//
	// Deviation: the fake agent's own Docker collector always fails a
	// prune (see fakeDocker.Prune), so the third step fails on the host.
	// That is the stop-at-the-first-failure path end to end -- the restart
	// before it is what proves a step reached the host, and the result
	// recorded for the cleanup is what the host itself said.
	restartsBefore := len(fakeS.restarts())
	verbsBefore := len(fakeS.verbs())
	runbookBody := []byte(`{"name": "site-down", "description": "when the storefront stops answering",
		"steps": [{"kind": "restart_unit", "host": "` + host.Name + `", "unit": "nginx.service"},
		          {"kind": "stop_unit", "host": "` + host.Name + `", "unit": "nginx.service"},
		          {"kind": "run_cleanup", "host": "` + host.Name + `", "kinds": ["images"]}]}`)
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/runbooks", actToken, runbookBody)
	if status != http.StatusCreated {
		t.Fatalf("POST /api/runbooks: status %d, body %s", status, body)
	}
	var runbook model.Runbook
	if err := json.Unmarshal(body, &runbook); err != nil {
		t.Fatalf("decode runbook: %v", err)
	}
	// Neither step said anything about approval, so both ask for it.
	for i, step := range runbook.Steps {
		if !step.NeedsApproval {
			t.Errorf("step %d does not need approval; a plan that did not mention it must", i+1)
		}
	}

	status, body = doRequest(t, http.MethodPost, server.URL+"/api/runbooks/"+runbook.ID+"/run", actToken, nil)
	if status != http.StatusAccepted {
		t.Fatalf("POST /api/runbooks/%s/run: status %d, body %s", runbook.ID, status, body)
	}
	var runbookRun model.RunbookRun
	if err := json.Unmarshal(body, &runbookRun); err != nil {
		t.Fatalf("decode runbook run: %v", err)
	}
	if runbookRun.Status != model.RunPendingApproval {
		t.Fatalf("run status = %q, want %q", runbookRun.Status, model.RunPendingApproval)
	}

	// The token that asked for the run cannot allow it. That is the gate:
	// an AI operator proposes, a person decides.
	status, body = doRequest(t, http.MethodPost,
		server.URL+"/api/runbook-runs/"+runbookRun.ID+"/approve", actToken, nil)
	if status != http.StatusForbidden {
		t.Fatalf("POST approve with a token: status %d, body %s", status, body)
	}
	if got := len(fakeS.restarts()) + len(fakeS.verbs()); got != restartsBefore+verbsBefore {
		t.Fatalf("the host was asked to act before anyone approved: %d calls, want %d",
			got, restartsBefore+verbsBefore)
	}

	// A person signs in and approves through the dashboard, which is one of
	// the two doors that work.
	operator, operatorPassword, err := st.CreateUser(context.Background(),
		store.NewUser{Email: "operator@e2e.test", Name: "E2E Operator"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.AddMembership(context.Background(), orgID, operator.ID, model.RoleOperator); err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	operatorSession := signIn(t, server.URL, operator.Email, operatorPassword)
	// A viewer may look at the page and may not decide on it.
	if got := postWithSession(t, server.URL+"/runbook-runs/"+runbookRun.ID+"/approve", session); got != http.StatusForbidden {
		t.Fatalf("approve as a viewer: status %d, want 403", got)
	}
	if got := postWithSession(t, server.URL+"/runbook-runs/"+runbookRun.ID+"/approve", operatorSession); got != http.StatusSeeOther {
		t.Fatalf("approve as an operator: status %d, want 303", got)
	}

	finishedRun := pollUntil[model.RunbookRun](t, server.URL+"/api/runbook-runs/"+runbookRun.ID, readToken,
		20*time.Second, func(r model.RunbookRun) bool {
			return r.Status == model.RunSucceeded || r.Status == model.RunFailed
		})
	if finishedRun.ApprovedBy != operator.Email {
		t.Errorf("approved_by = %q, want the person who allowed it", finishedRun.ApprovedBy)
	}
	if finishedRun.Status != model.RunFailed || len(finishedRun.Results) != 3 {
		t.Fatalf("run = %+v, want it failed after all three steps ran", finishedRun)
	}
	if !finishedRun.Results[0].OK || !strings.Contains(finishedRun.Results[0].Output, "Restarted nginx.service") {
		t.Errorf("first result = %+v, want the restart the host answered with", finishedRun.Results[0])
	}
	if !finishedRun.Results[1].OK || finishedRun.Results[1].Step.Kind != model.StepStopUnit {
		t.Errorf("second result = %+v, want the stop the host carried out", finishedRun.Results[1])
	}
	if finishedRun.Results[2].OK || !strings.Contains(finishedRun.Results[2].Output, "prune not available in this fake") {
		t.Errorf("third result = %+v, want the cleanup the host refused", finishedRun.Results[2])
	}
	if got := fakeS.verbs(); len(got) != verbsBefore+1 || got[len(got)-1] != "stop nginx.service" {
		t.Errorf("verbs = %v, want exactly one more, stop nginx.service", got)
	}
	if got := fakeS.restarts(); len(got) != restartsBefore+1 || got[len(got)-1] != "nginx.service" {
		t.Errorf("restarts = %v, want exactly one more, of nginx.service", got)
	}

	// Both ends of the run are in the event log the same sink writes.
	runbookEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=runbook_failed", readToken,
		10*time.Second, func(events []model.Event) bool { return len(events) == 1 })
	if !strings.Contains(runbookEvents[0].Message, "run_cleanup") {
		t.Errorf("runbook_failed message = %q, want the step it stopped at", runbookEvents[0].Message)
	}
	pending := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=runbook_pending", readToken,
		10*time.Second, func(events []model.Event) bool { return len(events) == 1 })
	if pending[0].Severity != model.Warning {
		t.Errorf("runbook_pending severity = %q, want warning", pending[0].Severity)
	}

	// The dashboard page is the other half of the person's door.
	runbooksPage := getWithSession(t, server.URL+"/runbooks", operatorSession)
	if !strings.Contains(runbooksPage, runbook.Name) {
		t.Errorf("the runbooks page does not mention %q", runbook.Name)
	}

	// The alerts page: the operator closes what step 8f left of the gone containers, and reads why the other stays.
	closePath := func(subject string) string { return fmt.Sprintf("/alerts/%d/close", exited[subject]) }
	alertsPage := getWithSession(t, server.URL+"/alerts", operatorSession)
	for _, subject := range []string{"queue", "storefront-db"} {
		if !strings.Contains(alertsPage, subject) || !strings.Contains(alertsPage, `action="`+closePath(subject)+`"`) {
			t.Errorf("the alerts page does not offer to close %s", subject)
		}
	}
	if got := postWithSession(t, server.URL+closePath("queue"), session); got != http.StatusForbidden {
		t.Errorf("a viewer's close = %d, want 403", got)
	}
	status, refusal := postFormWithSession(t, server.URL+closePath("storefront-db"), nil, operatorSession)
	if status != http.StatusConflict || !strings.Contains(refusal, "Not closed: the problem is still there") {
		t.Errorf("closing an alert that stands on the page = %d %s, want 409 with the reason", status, refusal)
	}
	if got := postWithSession(t, server.URL+closePath("queue"), operatorSession); got != http.StatusSeeOther {
		t.Errorf("an operator's close = %d, want 303", got)
	}
	if strings.Contains(getWithSession(t, server.URL+"/alerts", operatorSession), closePath("queue")) {
		t.Error("the alerts page still lists the closed alert")
	}

	// 19. Deviation: offline detection is not exercised here. The hub's
	// offline ticker (internal/hub.offlineInterval) is a 15s package-level
	// constant, not a Config field, so nothing outside internal/hub can
	// shrink it, and internal/hub.TestCheckOffline already drives the same
	// path directly with a mocked clock. Waiting out 15 real seconds here,
	// on top of everything above, would be the single most expensive
	// assertion in the suite for a path already covered. The agent is still
	// stopped cleanly, through the same t.Cleanup every other resource in
	// this test uses.

	// 20. SSH mode reaches the same ingest agent mode does. A second host,
	// registered with AddSSHHost rather than AddHost, comes online through
	// sshPoller instead of through agent.Run, and /api/hosts shows both
	// side by side -- one mode each -- the one assertion in this file that
	// proves both ways of reaching a host land in the same place.
	sshHost := sshtest.New(t, sshtest.Options{})
	sshRecord, err := org.AddSSHHost(context.Background(), "e2e-ssh-1", "deploy", "127.0.0.1",
		sshHost.Port, sshHost.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}

	hosts = pollUntil[[]model.Host](t, server.URL+"/api/hosts", readToken, 10*time.Second, func(hs []model.Host) bool {
		for _, h := range hs {
			if h.Name == sshRecord.Name {
				return h.Online && h.Latest != nil
			}
		}
		return false
	})
	var sshOnline, agentOnline model.Host
	for _, h := range hosts {
		switch h.Name {
		case sshRecord.Name:
			sshOnline = h
		case host.Name:
			agentOnline = h
		}
	}
	if sshOnline.Mode != model.ModeSSH {
		t.Errorf("ssh host Mode = %q, want %q", sshOnline.Mode, model.ModeSSH)
	}
	if agentOnline.Mode != model.ModeAgent {
		t.Errorf("agent host Mode = %q, want %q", agentOnline.Mode, model.ModeAgent)
	}

	// 21. The SSH host's units come back through the same endpoint the
	// agent host's did in step 3, and the fixture reports two. Polled
	// rather than asked once: ingest writes in a transaction per step and
	// the sample lands several steps before the unit snapshot, so step 20's
	// own condition does not yet promise these are there.
	sshUnits := pollUntil[[]model.Unit](t, server.URL+"/api/hosts/"+sshRecord.Name+"/units",
		readToken, 10*time.Second, func(us []model.Unit) bool { return len(us) == 2 })
	if len(sshUnits) != 2 {
		t.Errorf("ssh host units = %+v, want the fixture's two", sshUnits)
	}

	// 22. Restarting a unit on the SSH host travels the same command queue
	// step 3 exercised for the agent host: 200, ok, the fixture recorded
	// the restart, and an action event names the token.
	status, body = doRequest(t, http.MethodPost,
		server.URL+"/api/hosts/"+sshRecord.Name+"/units/nginx.service/restart", actToken, nil)
	if status != http.StatusOK {
		t.Fatalf("restart status = %d, body = %s", status, body)
	}
	var sshRestartResult model.CommandResult
	if err := json.Unmarshal(body, &sshRestartResult); err != nil {
		t.Fatalf("decode restart result: %v", err)
	}
	if !sshRestartResult.OK {
		t.Errorf("restart result = %+v, want ok", sshRestartResult)
	}
	if got := sshHost.Restarted(t); !slices.Contains(got, "nginx.service") {
		t.Errorf("fixture restarts = %v, want nginx.service among them", got)
	}
	sshActionEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action", readToken, 10*time.Second,
		func(es []model.Event) bool { return len(es) > 0 && es[0].HostID == sshRecord.ID })
	if sshActionEvents[0].Actor != "actor" {
		t.Errorf("ssh host action event actor = %q, want %q", sshActionEvents[0].Actor, "actor")
	}

	// 23. MCP sees the same mode the API did in step 20: get_host on the
	// SSH host answers ssh.
	getHostRes, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_host",
		Arguments: map[string]any{"host": sshRecord.Name},
	})
	if err != nil {
		t.Fatalf("CallTool(get_host): %v", err)
	}
	if getHostRes.IsError {
		t.Fatalf("get_host: IsError, content = %v", getHostRes.Content)
	}
	var sshHostDetail struct {
		Host struct {
			Mode model.Mode `json:"mode"`
		} `json:"host"`
	}
	sshHostDetailJSON, err := json.Marshal(getHostRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal get_host structured content: %v", err)
	}
	if err := json.Unmarshal(sshHostDetailJSON, &sshHostDetail); err != nil {
		t.Fatalf("unmarshal get_host structured content: %v", err)
	}
	if sshHostDetail.Host.Mode != model.ModeSSH {
		t.Errorf("get_host mode = %q, want %q", sshHostDetail.Host.Mode, model.ModeSSH)
	}

	// 24. A live log tail travels the whole system on one stream: the API
	// starts it, the agent opens its own outbound request and writes lines
	// into it, and the Server-Sent Events route relays them to the caller
	// while the follow is still running. Letting go ends the stream, which
	// is what stops the follow on the host.
	status, body = doRequest(t, http.MethodPost,
		server.URL+"/api/hosts/"+host.Name+"/units/nginx.service/tail", readToken,
		[]byte(`{"lines": 5}`))
	if status != http.StatusAccepted {
		t.Fatalf("tail status = %d, body = %s", status, body)
	}
	var started struct {
		StreamID string `json:"stream_id"`
	}
	if err := json.Unmarshal(body, &started); err != nil {
		t.Fatalf("decode tail response: %v", err)
	}
	if started.StreamID == "" {
		t.Fatal("tail answered with no stream id")
	}

	streamCtx, endStream := context.WithCancel(context.Background())
	streamReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet,
		server.URL+"/api/streams/"+started.StreamID, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	streamReq.Header.Set("Authorization", "Bearer "+readToken)
	streamResp, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		endStream()
		t.Fatalf("GET /api/streams: %v", err)
	}
	if streamResp.StatusCode != http.StatusOK {
		streamResp.Body.Close()
		endStream()
		t.Fatalf("GET /api/streams: status %d", streamResp.StatusCode)
	}
	frames := bufio.NewReader(streamResp.Body)
	deadline := time.Now().Add(15 * time.Second)
	seen := false
	for !seen && time.Now().Before(deadline) {
		line, err := frames.ReadString('\n')
		if err != nil {
			break
		}
		if strings.Contains(line, "nginx.service is following") {
			seen = true
		}
	}
	if !seen {
		streamResp.Body.Close()
		endStream()
		t.Fatal("no line from the agent's follow reached the stream")
	}

	// Letting go of the last watch ends the stream; the agent's own request
	// comes back and its follow stops.
	endStream()
	streamResp.Body.Close()
	if got := fakeS.tailRequests(); len(got) == 0 || got[0].lines != 5 {
		t.Errorf("the agent's tail was asked for %+v, want one call with 5 lines", got)
	}

	// 23. A web terminal travels the same system in both directions: a person
	// opens one from the host page, the agent opens the stream carrying the
	// output and a second request carrying the keystrokes, what is typed into
	// the page reaches the shell and what the shell prints comes back. Nothing
	// here is reachable with a token: the two dashboard routes and the host's
	// own endpoint are the whole of it.
	// The host's own shell needs a reach of every project, so it is an owner's and not an operator's.
	shellOwner, shellPassword, err := st.CreateUser(context.Background(),
		store.NewUser{Email: "shell-owner@e2e.test", Name: "E2E Owner"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.AddMembership(context.Background(), orgID, shellOwner.ID, model.RoleOwner); err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	terminalSession := signIn(t, server.URL, shellOwner.Email, shellPassword)
	status, terminalPage := postFormWithSession(t, server.URL+"/hosts/"+host.Name+"/terminal", url.Values{}, terminalSession)
	if status != http.StatusOK {
		t.Fatalf("open a terminal: status = %d, body = %s", status, terminalPage)
	}
	named := terminalIDPattern.FindStringSubmatch(terminalPage)
	if named == nil {
		t.Fatalf("the terminal page names no session; body: %s", terminalPage)
	}
	terminalID := named[1]
	terminalStream := regexp.MustCompile(`/ui/stream\?stream=([0-9a-f]+)`).FindStringSubmatch(terminalPage)
	if terminalStream == nil {
		t.Fatalf("the terminal page watches no stream; body: %s", terminalPage)
	}

	// The page's own connection, opened exactly as the layout does: it is both
	// the feed the output arrives on and what holds the session open, so
	// letting go of it is what ends the shell on the host.
	terminalCtx, endTerminal := context.WithCancel(context.Background())
	defer endTerminal()
	terminalReq, err := http.NewRequestWithContext(terminalCtx, http.MethodGet,
		server.URL+"/ui/stream?stream="+terminalStream[1], nil)
	if err != nil {
		t.Fatalf("NewRequest(/ui/stream): %v", err)
	}
	terminalReq.AddCookie(terminalSession)
	terminalResp, err := http.DefaultClient.Do(terminalReq)
	if err != nil {
		t.Fatalf("GET /ui/stream: %v", err)
	}
	defer terminalResp.Body.Close()
	if terminalResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/stream: status %d", terminalResp.StatusCode)
	}
	terminalFrames := bufio.NewReader(terminalResp.Body)

	// waitForFrame reads until a frame carries want, so each assertion below
	// says which half of the terminal did not arrive.
	waitForFrame := func(want string) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			line, err := terminalFrames.ReadString('\n')
			if err != nil {
				t.Fatalf("reading the terminal's frames while waiting for %q: %v", want, err)
			}
			if strings.Contains(line, want) {
				return
			}
		}
		t.Fatalf("no frame carrying %q arrived", want)
	}
	waitForFrame("e2e-shell")

	if status, body := postFormWithSession(t, server.URL+"/ui/terminals/"+terminalID+"/input",
		url.Values{"line": {"uptime"}}, terminalSession); status != http.StatusNoContent {
		t.Fatalf("send a line: status = %d, body = %s", status, body)
	}
	// The fake shell echoes what is typed into it, which is what a pty does:
	// seeing it come back proves the keystrokes reached the host over its own
	// request and the output came back over the stream.
	waitForFrame("uptime")

	if opened, container := fakeTerm.wasOpened(); !opened || container != "" {
		t.Errorf("the host was asked for a terminal in %q, want one on the host itself", container)
	}

	openedEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=terminal_opened", readToken,
		10*time.Second, func(events []model.Event) bool { return len(events) == 1 })
	if openedEvents[0].Actor != shellOwner.Email {
		t.Errorf("terminal_opened actor = %q, want the person who opened it", openedEvents[0].Actor)
	}

	if status, body := postFormWithSession(t, server.URL+"/ui/terminals/"+terminalID+"/close",
		url.Values{}, terminalSession); status != http.StatusNoContent {
		t.Fatalf("close the terminal: status = %d, body = %s", status, body)
	}
	waitForFrame(`"end":true`)
	closedEvents := pollUntil[[]model.Event](t, server.URL+"/api/events?kind=terminal_closed", readToken,
		10*time.Second, func(events []model.Event) bool { return len(events) == 1 })
	if !strings.Contains(closedEvents[0].Message, "closed") {
		t.Errorf("terminal_closed message = %q, want it to say what ended the session", closedEvents[0].Message)
	}

	// There is no door for a token, in either direction: the dashboard's own
	// routes are not under /api/*, and the host's endpoint takes a host token.
	if status, _ := doRequest(t, http.MethodPost, server.URL+"/api/hosts/"+host.Name+"/terminal", actToken, nil); status != http.StatusNotFound {
		t.Errorf("POST /api/hosts/{host}/terminal with an act token: status = %d, want 404", status)
	}
	if status, _ := doRequest(t, http.MethodGet,
		server.URL+"/api/agent/terminals/"+terminalID+"/input", actToken, nil); status != http.StatusUnauthorized {
		t.Errorf("the agent's terminal endpoint with an API token: status = %d, want 401", status)
	}

	// 26. Previews, over the same HTTP and MCP paths an operator and an agent use: an owner turns them on with
	// set_preview_settings, a signed pull_request event creates one and deploys it at the head commit, the list shows
	// its address, and the closed event takes it away again. Then the same with no webhook at all: GitHub lists an
	// open pull request, the poll creates the preview, and once GitHub says it is closed the poll removes it.
	keyPEM, err := os.ReadFile("../hub/api/testdata/github-app.pem")
	if err != nil {
		t.Fatalf("read the app key: %v", err)
	}
	const hookSecret = "e2e-preview-hook-secret"
	status, body = doRequest(t, http.MethodPost, server.URL+"/api/git-sources", actToken, mustJSON(t, map[string]any{
		"name": "e2e-forge", "kind": "github_app", "app_id": "123456", "installation_id": "789",
		"private_key": string(keyPEM), "webhook_secret": hookSecret,
	}))
	if status != http.StatusCreated {
		t.Fatalf("create the GitHub App source: status %d, body %s", status, body)
	}
	var forge model.GitSource
	if err := json.Unmarshal(body, &forge); err != nil {
		t.Fatalf("decode the source: %v", err)
	}
	status, body = doRequest(t, http.MethodPost, server.URL+appsPath, actToken, mustJSON(t, map[string]any{
		"name": "gallery", "kind": "compose", "hosts": []string{host.Name}, "source_id": forge.ID,
		"source": map[string]any{
			"kind": "compose", "ref": "main", "url": "https://github.com/acme/shop.git", "path": "compose.yml",
		},
	}))
	if status != http.StatusCreated {
		t.Fatalf("create the previewed application: status %d, body %s", status, body)
	}
	callActTool := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := actSession.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("CallTool(%s): %v", name, err)
		}
		return res
	}
	enabled := callActTool("set_preview_settings", map[string]any{
		"project": "e2e-shop", "environment": "production", "application": "gallery",
		"enabled": true, "host": host.Name, "max_count": 2,
	})
	if enabled.IsError {
		t.Fatalf("set_preview_settings: %v", enabled.Content)
	}
	previewsURL := server.URL + "/api/previews"
	hookURL := server.URL + api.GitHubHookPath + forge.ID
	head := strings.Repeat("a", 40)
	fakeGH.set([]string{pullObject(21, "open", "feature-x", head)}, map[int]string{21: pullObject(21, "open", "feature-x", head)})
	opened := []byte(`{"action":"opened","repository":{"full_name":"acme/shop"},"pull_request":` +
		pullObject(21, "open", "feature-x", head) + `}`)
	if status, body := postGitHubEvent(t, hookURL, "pull_request", hookSecret, opened); status != http.StatusAccepted {
		t.Fatalf("the opened event: status %d, body %s", status, body)
	}
	openedList := pollUntil[[]model.Preview](t, previewsURL, readToken, 20*time.Second, func(ps []model.Preview) bool {
		return len(ps) == 1 && ps[0].URL != ""
	})
	pr21 := openedList[0]
	if pr21.Kind != model.PreviewPullRequest || pr21.Number != 21 || pr21.Commit != head ||
		pr21.Status != model.PreviewActive || !strings.Contains(pr21.URL, ".apps.e2e-web-1.e2e.test") {
		t.Errorf("the preview of pull request 21 is %+v", pr21)
	}
	var pr21Deploy model.DeploySpec
	for _, spec := range mustSlice(fakeD.sent()) {
		if spec.ApplicationName == pr21.Name {
			pr21Deploy = spec
		}
	}
	if pr21Deploy.ApplicationName == "" || pr21Deploy.Environment != "preview" || pr21Deploy.Ref != head {
		t.Errorf("the agent was sent %+v for the preview, want it in the preview environment at the head commit", pr21Deploy)
	}

	fakeGH.set(nil, map[int]string{21: pullObject(21, "closed", "feature-x", head)})
	closedBody := []byte(`{"action":"closed","repository":{"full_name":"acme/shop"},"pull_request":` +
		pullObject(21, "closed", "feature-x", head) + `}`)
	if status, body := postGitHubEvent(t, hookURL, "pull_request", hookSecret, closedBody); status != http.StatusAccepted {
		t.Fatalf("the closed event: status %d, body %s", status, body)
	}
	pollUntil[[]model.Preview](t, previewsURL, readToken, 20*time.Second, func(ps []model.Preview) bool {
		return len(ps) == 0
	})
	if removed := fakeD.removals(); len(removed) != 1 || removed[0].ApplicationName != pr21.Name ||
		removed[0].Environment != "preview" || len(removed[0].Variables) != 0 {
		t.Errorf("the agent was asked to remove %+v, want the preview alone and no variable", removed)
	}

	// The same with no webhook: the poll finds the open pull request, and later the closed one.
	const poll = 22
	fakeGH.set([]string{pullObject(poll, "open", "polled", strings.Repeat("b", 40))},
		map[int]string{poll: pullObject(poll, "open", "polled", strings.Repeat("b", 40))})
	polled := pollUntil[[]model.Preview](t, previewsURL, readToken, 20*time.Second, func(ps []model.Preview) bool {
		return len(ps) == 1 && ps[0].Number == poll && ps[0].URL != ""
	})
	fakeGH.set(nil, map[int]string{poll: pullObject(poll, "closed", "polled", strings.Repeat("b", 40))})
	pollUntil[[]model.Preview](t, previewsURL, readToken, 20*time.Second, func(ps []model.Preview) bool {
		return len(ps) == 0
	})
	if removed := fakeD.removals(); len(removed) != 2 || removed[1].ApplicationName != polled[0].Name {
		t.Errorf("the agent was asked to remove %+v, want the polled preview second", removed)
	}
	fakeGH.mu.Lock()
	minted := fakeGH.tokens
	fakeGH.mu.Unlock()
	if minted == 0 {
		t.Errorf("the poll never exchanged a token")
	}
	for _, e := range pollUntil[[]model.Event](t, server.URL+"/api/events?kind=action", readToken, 10*time.Second,
		func([]model.Event) bool { return true }) {
		if strings.Contains(e.Message, "ghs_e2e_installation_token") || strings.Contains(e.Message, hookSecret) {
			t.Errorf("an event holds a secret: %+v", e)
		}
	}
}

// mustSlice is the deploys half of fakeDeployer.sent, so a step that only
// cares about what was deployed reads one value rather than discarding the
// rollbacks at every call site.
func mustSlice(deploys, _ []model.DeploySpec) []model.DeploySpec { return deploys }
