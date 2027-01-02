package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeHost is a HostCollector with fixed answers, standing in for
// collect.Host.
type fakeHost struct {
	info      model.HostInfo
	sample    model.Sample
	processes []model.Process
	listeners []model.Listener
}

var _ HostCollector = fakeHost{}

func (f fakeHost) Info(agentVersion string) model.HostInfo {
	info := f.info
	info.AgentVersion = agentVersion
	return info
}

func (f fakeHost) Sample(time.Time) model.Sample { return f.sample }

func (f fakeHost) Processes(time.Time) []model.Process { return f.processes }

func (f fakeHost) Listeners() []model.Listener { return f.listeners }

// fakeSystemd is a SystemdCollector that records every call it receives and
// returns canned answers, standing in for collect.Systemd.
type fakeSystemd struct {
	available  bool
	units      []model.Unit
	unitsErr   error
	restartOut string
	restartErr error
	logsOut    string
	logsErr    error

	// logged, when set, receives the target of every Logs call, so a test can wait for one without polling.
	logged chan string

	mu        sync.Mutex
	restarts  []string
	logCalls  []logCall
	tailCalls []logCall
	// verbOut and verbErr answer Start, Stop, Enable and Disable, and verbCalls records them as "<verb> <unit>".
	verbOut   string
	verbErr   error
	verbCalls []string
}

// logCall records every argument a test might want to assert Execute()
// forwarded to a collector's Logs or Tail. target is the unit name for a
// SystemdCollector and the container name or id for a DockerCollector.
type logCall struct {
	target       string
	lines        int
	since, match string
}

var _ SystemdCollector = (*fakeSystemd)(nil)

func (f *fakeSystemd) Available(context.Context) bool { return f.available }

func (f *fakeSystemd) Units(context.Context) ([]model.Unit, error) { return f.units, f.unitsErr }

func (f *fakeSystemd) Restart(_ context.Context, unit string) (string, error) {
	f.mu.Lock()
	f.restarts = append(f.restarts, unit)
	f.mu.Unlock()
	return f.restartOut, f.restartErr
}

func (f *fakeSystemd) logTargets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var units []string
	for _, call := range f.logCalls {
		units = append(units, call.target)
	}
	return units
}

func (f *fakeSystemd) verb(verb, unit string) (string, error) {
	f.mu.Lock()
	f.verbCalls = append(f.verbCalls, verb+" "+unit)
	f.mu.Unlock()
	return f.verbOut, f.verbErr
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

func (f *fakeSystemd) Logs(_ context.Context, unit string, lines int, since, match string) (string, error) {
	f.mu.Lock()
	f.logCalls = append(f.logCalls, logCall{target: unit, lines: lines, since: since, match: match})
	f.mu.Unlock()
	if f.logged != nil {
		select {
		case f.logged <- unit:
		default:
		}
	}
	return f.logsOut, f.logsErr
}

// Tail is the follow half of Logs. This fake has no stream to follow, so
// it records the call and ends at once, exactly as a unit with nothing
// more to say would.
func (f *fakeSystemd) Tail(_ context.Context, unit string, lines int, since, match string, _ io.Writer) error {
	f.mu.Lock()
	f.tailCalls = append(f.tailCalls, logCall{target: unit, lines: lines, since: since, match: match})
	f.mu.Unlock()
	return nil
}

func (f *fakeSystemd) restartCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.restarts)
}

// fakeDocker is a DockerCollector that records every call it receives and
// returns canned answers, standing in for collect.Docker.
type fakeDocker struct {
	available     bool
	containers    []model.Container
	containersErr error
	// stats maps a container id to the sample Stats returns for it; an id
	// with no entry gets statsErr, which defaults to nil (an empty
	// model.ContainerSample) when a test does not care about stats at all.
	stats    map[string]model.ContainerSample
	statsErr error
	// healths is the health Stats answers by container id; statsFail names ids whose Stats fails. exitCodes is what
	// ExitCode answers by id and exitFail names ids whose ExitCode fails; exitCalls records them.
	healths      map[string]string
	statsFail    map[string]bool
	exitCodes    map[string]int
	exitPolicies map[string]string
	runPolicies  map[string]string
	exitFail     map[string]bool
	exitCalls    []string
	// gate, when set, holds every Stats and ExitCode call until the test lets it go.
	gate       *callGate
	restartOut string
	restartErr error
	logsOut    string
	logsErr    error
	// pruneResults is what Prune returns verbatim; a test that wants a
	// specific kind to fail sets that kind's Error field on one of these
	// rather than reaching for a separate error field, the way collect.Docker
	// itself never fails Prune as a whole.
	pruneResults []model.PruneResult

	mu         sync.Mutex
	restarts   []string
	statCalls  []string
	logCalls   []logCall
	tailCalls  []logCall
	pruneCalls [][]model.PruneKind
	// verbOut and verbErr answer Start and Stop, and verbCalls records them as "<verb> <container>".
	verbOut   string
	verbErr   error
	verbCalls []string
	// stackCalls records StartStack, StopStack and RestartStack as "<verb> <project>"; verbOut and verbErr answer them.
	stackCalls []string
}

var _ DockerCollector = (*fakeDocker)(nil)

func (f *fakeDocker) Available(context.Context) bool { return f.available }

func (f *fakeDocker) Containers(context.Context) ([]model.Container, error) {
	return f.containers, f.containersErr
}

func (f *fakeDocker) Stats(_ context.Context, id string) (model.ContainerSample, model.ContainerInspect, error) {
	f.mu.Lock()
	f.statCalls = append(f.statCalls, id)
	f.mu.Unlock()
	f.gate.pass()
	if f.statsErr != nil || f.statsFail[id] {
		return model.ContainerSample{}, model.ContainerInspect{}, errors.New("stats failed")
	}
	// collect.Docker.Stats always fills in ContainerID itself; the fake does
	// the same so a caller does not have to repeat the id in every fixture.
	sample := f.stats[id]
	sample.ContainerID = id
	return sample, model.ContainerInspect{Health: f.healths[id], RestartPolicy: f.runPolicies[id]}, nil
}

func (f *fakeDocker) Exit(_ context.Context, id string) (model.ContainerExit, error) {
	f.mu.Lock()
	f.exitCalls = append(f.exitCalls, id)
	f.mu.Unlock()
	f.gate.pass()
	if f.exitFail[id] {
		return model.ContainerExit{}, errors.New("inspect failed")
	}
	return model.ContainerExit{Code: f.exitCodes[id], RestartPolicy: f.exitPolicies[id]}, nil
}

// callGate counts the calls in flight on a fakeDocker and holds each one until the test releases it, so a test can
// see how many run at once. A nil gate lets every call through.
type callGate struct {
	entered chan struct{}
	release chan struct{}
	now     atomic.Int32
	max     atomic.Int32
}

func newCallGate() *callGate {
	return &callGate{entered: make(chan struct{}, 64), release: make(chan struct{}, 64)}
}

func (g *callGate) pass() {
	if g == nil {
		return
	}
	n := g.now.Add(1)
	for {
		m := g.max.Load()
		if n <= m || g.max.CompareAndSwap(m, n) {
			break
		}
	}
	g.entered <- struct{}{}
	<-g.release
	g.now.Add(-1)
}

func (f *fakeDocker) Restart(_ context.Context, nameOrID string) (string, error) {
	f.mu.Lock()
	f.restarts = append(f.restarts, nameOrID)
	f.mu.Unlock()
	return f.restartOut, f.restartErr
}

func (f *fakeDocker) verb(verb, nameOrID string) (string, error) {
	f.mu.Lock()
	f.verbCalls = append(f.verbCalls, verb+" "+nameOrID)
	f.mu.Unlock()
	return f.verbOut, f.verbErr
}

func (f *fakeDocker) Start(_ context.Context, nameOrID string) (string, error) {
	return f.verb("start", nameOrID)
}
func (f *fakeDocker) Stop(_ context.Context, nameOrID string) (string, error) {
	return f.verb("stop", nameOrID)
}

func (f *fakeDocker) stack(verb, project string) (string, error) {
	f.mu.Lock()
	f.stackCalls = append(f.stackCalls, verb+" "+project)
	f.mu.Unlock()
	return f.verbOut, f.verbErr
}

func (f *fakeDocker) StartStack(_ context.Context, project string) (string, error) {
	return f.stack("start", project)
}
func (f *fakeDocker) StopStack(_ context.Context, project string) (string, error) {
	return f.stack("stop", project)
}
func (f *fakeDocker) RestartStack(_ context.Context, project string) (string, error) {
	return f.stack("restart", project)
}

func (f *fakeDocker) Logs(_ context.Context, nameOrID string, lines int, since, match string) (string, error) {
	f.mu.Lock()
	f.logCalls = append(f.logCalls, logCall{target: nameOrID, lines: lines, since: since, match: match})
	f.mu.Unlock()
	return f.logsOut, f.logsErr
}

// Tail is the follow half of Logs. This fake has no stream to follow, so
// it records the call and ends at once, exactly as a container with nothing
// more to say would.
func (f *fakeDocker) Tail(_ context.Context, nameOrID string, lines int, since, match string, _ io.Writer) error {
	f.mu.Lock()
	f.tailCalls = append(f.tailCalls, logCall{target: nameOrID, lines: lines, since: since, match: match})
	f.mu.Unlock()
	return nil
}

// Prune records the kinds it was asked to run and returns pruneResults
// verbatim, filling in Kind from the matching request when a test left it
// unset so a canned reclaimed figure need not repeat the kind it belongs to.
func (f *fakeDocker) Prune(_ context.Context, kinds []model.PruneKind) []model.PruneResult {
	f.mu.Lock()
	f.pruneCalls = append(f.pruneCalls, kinds)
	f.mu.Unlock()
	if f.pruneResults != nil {
		return f.pruneResults
	}
	out := make([]model.PruneResult, len(kinds))
	for i, k := range kinds {
		out[i] = model.PruneResult{Kind: k, Reclaimed: 100}
	}
	return out
}

// testConfig is the Config every test starts from: a short interval so the
// reporter's first tick arrives quickly, and a token the test hub checks for.
func testConfig(hubURL string) Config {
	return Config{
		HubURL:   hubURL,
		Token:    "test-token",
		Interval: 20 * time.Millisecond,
		Version:  "vtest",
	}
}

// useFastTimings replaces the package's failure-path pauses with
// millisecond ones for the duration of the test, so a test that exercises a
// retry or an error path does not wait on production timings.
func useFastTimings(t *testing.T) {
	t.Helper()
	origWait, origErr, origAuth, origClient, origRetry, origGrace :=
		pollWaitSeconds, pollErrorPause, pollAuthPause, pollClientPause, resultRetryPause, updateGraceTimeout
	pollWaitSeconds = 1
	pollErrorPause = 10 * time.Millisecond
	pollAuthPause = 10 * time.Millisecond
	pollClientPause = 10 * time.Millisecond
	resultRetryPause = 5 * time.Millisecond
	updateGraceTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		pollWaitSeconds, pollErrorPause, pollAuthPause, pollClientPause, resultRetryPause, updateGraceTimeout =
			origWait, origErr, origAuth, origClient, origRetry, origGrace
	})
}

// startAgent runs Run in the background and returns a cancel func and the
// channel its error arrives on.
func startAgent(cfg Config, c Collectors) (context.CancelFunc, chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, c) }()
	return cancel, done
}

// stopAgent cancels a running agent and fails the test if Run does not
// return promptly, or returns a non-nil error.
func stopAgent(t *testing.T, cancel context.CancelFunc, done chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// writeJSON encodes v as the handler's whole JSON response body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// blockUntilCancelled is a handler for /api/agent/commands that behaves like
// a real long-poll with nothing to deliver: it holds the request open until
// the client gives up, so the poller neither spins nor gets a false command.
func blockUntilCancelled(w http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

// sameHostInfo compares two HostInfo values field by field, using
// time.Time.Equal for BootTime: a JSON round trip does not preserve enough
// of time.Time's internal representation for == or reflect.DeepEqual to be
// reliable, even when the instant is identical.
func sameHostInfo(a, b model.HostInfo) bool {
	return a.Hostname == b.Hostname && a.OS == b.OS && a.Kernel == b.Kernel && a.Arch == b.Arch &&
		a.CPUs == b.CPUs && a.MemTotal == b.MemTotal && a.AgentVersion == b.AgentVersion &&
		a.BootTime.Equal(b.BootTime)
}

// sameSample compares two Sample values field by field, for the same reason
// sameHostInfo does not use == or reflect.DeepEqual.
func sameSample(a, b model.Sample) bool {
	return a.At.Equal(b.At) && a.CPUPercent == b.CPUPercent && a.MemUsed == b.MemUsed &&
		a.MemTotal == b.MemTotal && a.SwapUsed == b.SwapUsed && a.SwapTotal == b.SwapTotal &&
		a.DiskUsed == b.DiskUsed && a.DiskTotal == b.DiskTotal && a.Load1 == b.Load1 &&
		a.Load5 == b.Load5 && a.Load15 == b.Load15 && a.NetRx == b.NetRx && a.NetTx == b.NetTx
}

// sameContainers compares two Container slices field by field, again to
// sidestep the Created time.Time field in a plain == or DeepEqual.
func sameContainers(a, b []model.Container) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Name != b[i].Name || a[i].Image != b[i].Image ||
			a[i].State != b[i].State || a[i].Status != b[i].Status || !a[i].Created.Equal(b[i].Created) {
			return false
		}
	}
	return true
}

func TestRun_ReportShape(t *testing.T) {
	units := []model.Unit{{Name: "nginx.service", Description: "web", LoadState: "loaded", ActiveState: "active", SubState: "running"}}
	containers := []model.Container{{ID: "abc123", Name: "web", Image: "nginx:1.27", State: "running", Status: "Up 3 hours", Created: time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)}}
	containerStats := map[string]model.ContainerSample{"abc123": {CPUPercent: 5, MemUsed: 1024, MemLimit: 4096}}

	cases := []struct {
		name               string
		systemd            *fakeSystemd
		docker             *fakeDocker
		wantSystemdOn      bool
		wantDockerOn       bool
		wantUnits          []model.Unit
		wantUnitsFailed    bool
		wantContainers     []model.Container
		wantContainersFail bool
		wantContainerCount int
	}{
		{
			name:           "subsystems absent",
			wantUnits:      []model.Unit{},
			wantContainers: []model.Container{},
		},
		{
			name:               "subsystems available",
			systemd:            &fakeSystemd{available: true, units: units},
			docker:             &fakeDocker{available: true, containers: containers, stats: containerStats},
			wantSystemdOn:      true,
			wantDockerOn:       true,
			wantUnits:          units,
			wantContainers:     containers,
			wantContainerCount: 1,
		},
		{
			name:            "subsystems available but erroring",
			systemd:         &fakeSystemd{available: true, units: units, unitsErr: errors.New("boom")},
			docker:          &fakeDocker{available: true, containers: containers, containersErr: errors.New("boom")},
			wantSystemdOn:   true,
			wantDockerOn:    true,
			wantUnits:       []model.Unit{},
			wantUnitsFailed: true,
			wantContainers:  []model.Container{},

			wantContainersFail: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := fakeHost{
				info:      model.HostInfo{Hostname: "box1", OS: "Debian", Kernel: "6.1", Arch: "amd64", CPUs: 2, MemTotal: 4096, BootTime: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
				sample:    model.Sample{At: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), CPUPercent: 12.5, MemUsed: 100, MemTotal: 4096, Load1: 0.1},
				processes: []model.Process{{PID: 1, User: "root", Command: "init", CPUPercent: 0.5, RSS: 1024}},
				listeners: []model.Listener{{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 1, Command: "init"}},
			}

			// Guard against the classic Go gotcha: assigning a nil *fakeSystemd
			// to a SystemdCollector variable would produce a non-nil interface
			// wrapping a nil pointer, which is not the same as "absent".
			var systemd SystemdCollector
			if tc.systemd != nil {
				systemd = tc.systemd
			}
			var docker DockerCollector
			if tc.docker != nil {
				docker = tc.docker
			}

			bodies := make(chan []byte, 1)
			var gotAuth atomic.Value
			mux := http.NewServeMux()
			mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
				gotAuth.Store(r.Header.Get("Authorization"))
				b, _ := io.ReadAll(r.Body)
				select {
				case bodies <- b:
				default:
				}
				writeJSON(w, commandsResponse{Commands: []model.Command{}})
			})
			mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
			srv := httptest.NewServer(mux)
			defer srv.Close()

			cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: host, Systemd: systemd, Docker: docker})
			defer stopAgent(t, cancel, done)

			var body []byte
			select {
			case body = <-bodies:
			case <-time.After(2 * time.Second):
				t.Fatal("no report received")
			}

			if got := gotAuth.Load(); got != "Bearer test-token" {
				t.Errorf("Authorization = %q, want %q", got, "Bearer test-token")
			}
			if !strings.Contains(string(body), `"units":[]`) && tc.wantUnits != nil && len(tc.wantUnits) == 0 {
				t.Errorf("report body has no empty units array: %s", body)
			}
			if !strings.Contains(string(body), `"containers":[]`) && tc.wantContainers != nil && len(tc.wantContainers) == 0 {
				t.Errorf("report body has no empty containers array: %s", body)
			}

			var rep model.Report
			if err := json.Unmarshal(body, &rep); err != nil {
				t.Fatalf("decode report: %v", err)
			}
			if want := host.Info("vtest"); !sameHostInfo(rep.Host, want) {
				t.Errorf("Host = %+v, want %+v", rep.Host, want)
			}
			if !sameSample(rep.Sample, host.sample) {
				t.Errorf("Sample = %+v, want %+v", rep.Sample, host.sample)
			}
			if rep.Systemd != tc.wantSystemdOn {
				t.Errorf("Systemd = %v, want %v", rep.Systemd, tc.wantSystemdOn)
			}
			if rep.UnitsFailed != tc.wantUnitsFailed {
				t.Errorf("UnitsFailed = %v, want %v", rep.UnitsFailed, tc.wantUnitsFailed)
			}
			if rep.ContainersFailed != tc.wantContainersFail {
				t.Errorf("ContainersFailed = %v, want %v", rep.ContainersFailed, tc.wantContainersFail)
			}
			if rep.Docker != tc.wantDockerOn {
				t.Errorf("Docker = %v, want %v", rep.Docker, tc.wantDockerOn)
			}
			if rep.Units == nil {
				t.Error("Units is nil, want a non-nil (possibly empty) slice")
			}
			if rep.Containers == nil {
				t.Error("Containers is nil, want a non-nil (possibly empty) slice")
			}
			if len(rep.Units) != len(tc.wantUnits) {
				t.Errorf("Units = %+v, want %+v", rep.Units, tc.wantUnits)
			}
			if !sameContainers(rep.Containers, tc.wantContainers) {
				t.Errorf("Containers = %+v, want %+v", rep.Containers, tc.wantContainers)
			}
			if rep.ContainerSamples == nil {
				t.Error("ContainerSamples is nil, want a non-nil (possibly empty) slice")
			}
			if len(rep.ContainerSamples) != tc.wantContainerCount {
				t.Errorf("ContainerSamples = %+v, want %d entries", rep.ContainerSamples, tc.wantContainerCount)
			}
			if tc.wantContainerCount == 1 {
				cs := rep.ContainerSamples[0]
				if cs.ContainerID != "abc123" || cs.Name != "web" || cs.CPUPercent != 5 || cs.MemUsed != 1024 {
					t.Errorf("ContainerSamples[0] = %+v, want the id, name and fake's own sample", cs)
				}
			}
			if rep.Processes == nil {
				t.Error("Processes is nil, want a non-nil (possibly empty) slice")
			}
			if len(rep.Processes) != 1 || rep.Processes[0].PID != 1 || rep.Processes[0].Command != "init" {
				t.Errorf("Processes = %+v, want the fake's own process", rep.Processes)
			}
			if rep.Listeners == nil {
				t.Error("Listeners is nil, want a non-nil (possibly empty) slice")
			}
			if len(rep.Listeners) != 1 || rep.Listeners[0].Port != 443 || rep.Listeners[0].Command != "init" {
				t.Errorf("Listeners = %+v, want the fake's own listener", rep.Listeners)
			}
		})
	}
}

// TestSampleContainersSkipsFailures drives sampleContainers directly: a
// container Stats fails for is left out of the result rather than failing
// the whole report, and a stopped container is never asked for at all.
func TestSampleContainersSkipsFailures(t *testing.T) {
	containers := []model.Container{
		{ID: "ok1", Name: "web", State: containerStateRunning},
		{ID: "bad1", Name: "broken", State: containerStateRunning},
		{ID: "stopped1", Name: "old", State: "exited"},
	}
	docker := &fakeDocker{
		stats: map[string]model.ContainerSample{"ok1": {CPUPercent: 3}},
	}
	// fakeDocker.Stats only fails everything or nothing through statsErr, so
	// this test drives its two containers through separate calls instead of
	// wiring per-id errors: what matters here is that a genuinely failing
	// call does not abort the batch, which the "bad1" case below covers on
	// its own docker fake.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	samples, _, _ := sampleContainers(context.Background(), docker, containers, logger)
	if len(samples) != 2 {
		t.Fatalf("samples = %+v, want 2 (only the running containers)", samples)
	}
	byID := make(map[string]model.ContainerSample, len(samples))
	for _, s := range samples {
		byID[s.ContainerID] = s
	}
	if got, ok := byID["ok1"]; !ok || got.Name != "web" || got.CPUPercent != 3 {
		t.Errorf("samples[ok1] = %+v, ok=%v, want name web, cpu 3", got, ok)
	}
	if _, ok := byID["stopped1"]; ok {
		t.Error("a stopped container must never be sampled")
	}

	failing := &fakeDocker{statsErr: errors.New("boom")}
	empty, _, _ := sampleContainers(context.Background(), failing, containers[:2], logger)
	if len(empty) != 0 {
		t.Errorf("samples with every Stats call failing = %+v, want none", empty)
	}
}

func ptr(n int) *int { return &n }

// TestBuildReportContainerHealth drives BuildReport: health and exit codes reach the reported containers, and
// the bound on calls in flight holds for running and exited containers together.
func TestBuildReportContainerHealth(t *testing.T) {
	compose := map[string]string{composeProjectLabel: "shop-ab12cd34"}
	build := func(docker *fakeDocker) []model.Container {
		t.Helper()
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		rep := BuildReport(context.Background(), "vtest", Collectors{Host: fakeHost{}, Docker: docker}, logger)
		return rep.Containers
	}
	byName := func(cs []model.Container) map[string]model.Container {
		out := make(map[string]model.Container, len(cs))
		for _, c := range cs {
			out[c.Name] = c
		}
		return out
	}

	tests := []struct {
		name       string
		containers []model.Container
		docker     *fakeDocker
		wantHealth map[string]string
		wantExit   map[string]*int
		wantPolicy map[string]string
		wantNoCall []string // ids Stats and ExitCode must never be called for
	}{
		{
			name:       "an unhealthy container is reported so",
			containers: []model.Container{{ID: "a", Name: "a", State: "running"}},
			docker:     &fakeDocker{healths: map[string]string{"a": "unhealthy"}},
			wantHealth: map[string]string{"a": "unhealthy"},
		},
		{
			name:       "a failed Stats leaves the health empty",
			containers: []model.Container{{ID: "a", Name: "a", State: "running"}},
			docker:     &fakeDocker{statsFail: map[string]bool{"a": true}},
			wantHealth: map[string]string{"a": ""},
		},
		{
			name:       "none is reported none",
			containers: []model.Container{{ID: "a", Name: "a", State: "running"}},
			docker:     &fakeDocker{healths: map[string]string{"a": "none"}},
			wantHealth: map[string]string{"a": "none"},
		},
		{
			name: "a running container carries its restart policy, and one whose inspect failed carries none",
			containers: []model.Container{
				{ID: "a", Name: "a", State: "running"}, {ID: "b", Name: "b", State: "running"},
			},
			docker: &fakeDocker{statsFail: map[string]bool{"b": true},
				runPolicies: map[string]string{"a": "no", "b": "always"}},
			wantPolicy: map[string]string{"a": "no", "b": ""},
		},
		{
			name: "a stopped container has no health and is never asked",
			containers: []model.Container{
				{ID: "a", Name: "a", State: "exited"},
			},
			docker:     &fakeDocker{healths: map[string]string{"a": "healthy"}},
			wantHealth: map[string]string{"a": ""},
			wantNoCall: []string{"a"},
		},
		{
			name: "an exited compose container carries its exit code",
			containers: []model.Container{
				{ID: "m0", Name: "m0", State: "exited", Labels: compose},
				{ID: "m1", Name: "m1", State: "exited", Labels: compose},
			},
			docker:   &fakeDocker{exitCodes: map[string]int{"m0": 0, "m1": 1}},
			wantExit: map[string]*int{"m0": ptr(0), "m1": ptr(1)},
		},
		{
			name: "an exited compose container carries its restart policy from the same inspect",
			containers: []model.Container{
				{ID: "m0", Name: "m0", State: "exited", Labels: compose},
				{ID: "m1", Name: "m1", State: "exited", Labels: compose},
			},
			docker: &fakeDocker{exitCodes: map[string]int{"m0": 0, "m1": 0},
				exitPolicies: map[string]string{"m0": "always", "m1": "no"}},
			wantExit:   map[string]*int{"m0": ptr(0), "m1": ptr(0)},
			wantPolicy: map[string]string{"m0": "always", "m1": "no"},
		},
		{
			name: "an exited container without a compose label is never inspected",
			containers: []model.Container{
				{ID: "plain", Name: "plain", State: "exited"},
			},
			docker:     &fakeDocker{exitCodes: map[string]int{"plain": 3}},
			wantExit:   map[string]*int{"plain": nil},
			wantNoCall: []string{"plain"},
		},
		{
			name: "a failed exit-code inspect leaves it nil",
			containers: []model.Container{
				{ID: "m0", Name: "m0", State: "exited", Labels: compose},
			},
			docker:   &fakeDocker{exitFail: map[string]bool{"m0": true}},
			wantExit: map[string]*int{"m0": nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			docker := tt.docker
			docker.available, docker.containers = true, tt.containers
			got := byName(build(docker))
			for name, want := range tt.wantHealth {
				if got[name].Health != want {
					t.Errorf("%s health = %q, want %q", name, got[name].Health, want)
				}
			}
			for name, want := range tt.wantExit {
				if !reflect.DeepEqual(got[name].ExitCode, want) {
					t.Errorf("%s exit code = %v, want %v", name, got[name].ExitCode, want)
				}
			}
			for name, want := range tt.wantPolicy {
				if got[name].RestartPolicy != want {
					t.Errorf("%s restart policy = %q, want %q", name, got[name].RestartPolicy, want)
				}
			}
			for _, id := range tt.wantNoCall {
				for _, called := range append(docker.statCalls, docker.exitCalls...) {
					if called == id {
						t.Errorf("%s was inspected, want no call", id)
					}
				}
			}
		})
	}

	t.Run("running and exited inspects together never exceed four in flight", func(t *testing.T) {
		var containers []model.Container
		for i := 0; i < 6; i++ {
			containers = append(containers, model.Container{ID: fmt.Sprintf("r%d", i), Name: fmt.Sprintf("r%d", i), State: "running"})
		}
		for i := 0; i < 4; i++ {
			containers = append(containers, model.Container{
				ID: fmt.Sprintf("x%d", i), Name: fmt.Sprintf("x%d", i), State: "exited", Labels: compose,
			})
		}
		gate := newCallGate()
		docker := &fakeDocker{available: true, containers: containers, gate: gate}
		done := make(chan struct{})
		go func() {
			defer close(done)
			build(docker)
		}()
		for i := 0; i < containerStatsConcurrency; i++ {
			<-gate.entered
		}
		for i := containerStatsConcurrency; i < len(containers); i++ {
			gate.release <- struct{}{}
			<-gate.entered
		}
		for i := 0; i < containerStatsConcurrency; i++ {
			gate.release <- struct{}{}
		}
		<-done
		if got := gate.max.Load(); got != containerStatsConcurrency {
			t.Errorf("most calls in flight = %d, want exactly %d", got, containerStatsConcurrency)
		}
	})
}

func TestRun_ExecutesReportCommands(t *testing.T) {
	systemd := &fakeSystemd{available: true, logsOut: "a line", logged: make(chan string, 1)}
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cmd := model.Command{ID: "cmd-1", Kind: model.UnitLogs, Target: "nginx.service", IssuedAt: time.Now()}

	var reportCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if atomic.AddInt32(&reportCalls, 1) == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)

	results := make(chan model.CommandResult, 1)
	mux.HandleFunc("/api/agent/results", func(w http.ResponseWriter, r *http.Request) {
		var res model.CommandResult
		json.NewDecoder(r.Body).Decode(&res)
		select {
		case results <- res:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: host, Systemd: systemd})
	defer stopAgent(t, cancel, done)

	select {
	case <-systemd.logged:
	case <-time.After(2 * time.Second):
		t.Fatal("Logs was not called")
	}

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}

	if res.ID != cmd.ID {
		t.Errorf("result ID = %q, want %q", res.ID, cmd.ID)
	}
	if !res.OK {
		t.Errorf("result OK = false, want true (error %q)", res.Error)
	}
	if res.Output != "a line" {
		t.Errorf("result Output = %q, want %q", res.Output, "a line")
	}
	if res.FinishedAt.IsZero() {
		t.Error("result FinishedAt is zero, want the time execute finished")
	}
	if got := systemd.logTargets(); len(got) != 1 || got[0] != "nginx.service" {
		t.Errorf("Logs called with %v, want [nginx.service]", got)
	}
}

func TestRun_DedupeAcrossReportAndPoll(t *testing.T) {
	systemd := &fakeSystemd{available: true, logsOut: "ok", logged: make(chan string, 8)}
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cmd := model.Command{ID: "cmd-race", Kind: model.UnitLogs, Target: "svc.service", IssuedAt: time.Now()}

	var reportCalls, pollCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if atomic.AddInt32(&reportCalls, 1) == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	// The first poll delivers the same command the first report already
	// carried; every poll after that behaves like an ordinary empty
	// long-poll so the loop does not spin.
	mux.HandleFunc("/api/agent/commands", func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&pollCalls, 1) == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		<-r.Context().Done()
	})
	results := make(chan model.CommandResult, 8)
	mux.HandleFunc("/api/agent/results", func(w http.ResponseWriter, r *http.Request) {
		var res model.CommandResult
		json.NewDecoder(r.Body).Decode(&res)
		results <- res
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: host, Systemd: systemd})
	defer stopAgent(t, cancel, done)

	select {
	case <-systemd.logged:
	case <-time.After(2 * time.Second):
		t.Fatal("Logs was not called")
	}
	// Give a wrongly-not-deduped second delivery time to arrive and run
	// before checking that only one execution happened.
	time.Sleep(150 * time.Millisecond)

	if n := len(systemd.logTargets()); n != 1 {
		t.Fatalf("Logs called %d times, want 1", n)
	}
	if n := len(results); n != 1 {
		t.Fatalf("results posted = %d, want 1", n)
	}
}

func TestRun_InvalidTarget(t *testing.T) {
	systemd := &fakeSystemd{available: true}
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cmd := model.Command{ID: "cmd-bad", Kind: model.UnitLogs, Target: "not a valid target!", IssuedAt: time.Now()}

	var reportCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if atomic.AddInt32(&reportCalls, 1) == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	results := make(chan model.CommandResult, 1)
	mux.HandleFunc("/api/agent/results", func(w http.ResponseWriter, r *http.Request) {
		var res model.CommandResult
		json.NewDecoder(r.Body).Decode(&res)
		select {
		case results <- res:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: host, Systemd: systemd})
	defer stopAgent(t, cancel, done)

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}

	if res.OK {
		t.Error("OK = true, want false for an invalid target")
	}
	if res.Error != "invalid target" {
		t.Errorf("Error = %q, want %q", res.Error, "invalid target")
	}
	if n := len(systemd.logTargets()); n != 0 {
		t.Errorf("Logs called %d times, want 0", n)
	}
}

func TestRun_NilDockerCollector(t *testing.T) {
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cmd := model.Command{ID: "cmd-nodocker", Kind: model.ContainerLogs, Target: "web", IssuedAt: time.Now()}

	var reportCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if atomic.AddInt32(&reportCalls, 1) == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	results := make(chan model.CommandResult, 1)
	mux.HandleFunc("/api/agent/results", func(w http.ResponseWriter, r *http.Request) {
		var res model.CommandResult
		json.NewDecoder(r.Body).Decode(&res)
		select {
		case results <- res:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Collectors.Docker is left nil: the host has no Docker socket at all.
	cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: host})
	defer stopAgent(t, cancel, done)

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}

	if res.OK {
		t.Error("OK = true, want false when Docker is unavailable")
	}
	if res.Error != "docker not available" {
		t.Errorf("Error = %q, want %q", res.Error, "docker not available")
	}
}

func TestRun_ResultRetry(t *testing.T) {
	useFastTimings(t)

	systemd := &fakeSystemd{available: true, restartOut: "ok"}
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cmd := model.Command{ID: "cmd-retry", Kind: model.RestartUnit, Target: "svc.service", IssuedAt: time.Now()}

	var reportCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if atomic.AddInt32(&reportCalls, 1) == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)

	var attempts int32
	accepted := make(chan struct{})
	mux.HandleFunc("/api/agent/results", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if n := atomic.AddInt32(&attempts, 1); n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		close(accepted) // reached only once: the executor stops retrying after this
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: host, Systemd: systemd})
	defer stopAgent(t, cancel, done)

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatalf("result was never accepted (attempts so far: %d)", atomic.LoadInt32(&attempts))
	}

	if n := atomic.LoadInt32(&attempts); n != 3 {
		t.Errorf("attempts = %d, want 3 (fail, fail, succeed)", n)
	}
}

func TestRun_CancelWhilePolling(t *testing.T) {
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	polling := make(chan struct{})
	var pollEntered int32

	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", func(w http.ResponseWriter, r *http.Request) {
		if atomic.CompareAndSwapInt32(&pollEntered, 0, 1) {
			close(polling)
		}
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.Interval = time.Hour // only the poller matters here; keep the reporter from ticking again
	cancel, done := startAgent(cfg, Collectors{Host: host})

	select {
	case <-polling:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("poller never reached the hub")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return promptly after cancel")
	}
}

func TestRun_ConfigValidation(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}

	cases := []struct {
		name string
		cfg  Config
		c    Collectors
	}{
		{name: "empty HubURL", cfg: Config{HubURL: "", Token: "tok"}, c: Collectors{Host: host}},
		{name: "empty Token", cfg: Config{HubURL: srv.URL, Token: ""}, c: Collectors{Host: host}},
		{name: "nil Host", cfg: Config{HubURL: srv.URL, Token: "tok"}, c: Collectors{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := Run(ctx, tc.cfg, tc.c); err == nil {
				t.Error("Run returned nil error, want a configuration error")
			}
		})
	}

	if n := atomic.LoadInt32(&requests); n != 0 {
		t.Errorf("hub received %d requests, want 0", n)
	}
}

// TestExecute_LogsForwardSinceAndMatch checks that execute passes a log
// command's Since and Match straight through to the collector, for both
// the unit and the container kind — the one thing execute does with them
// beyond picking which collector to call.
func TestExecute_LogsForwardSinceAndMatch(t *testing.T) {
	tests := []struct {
		name string
		kind model.CommandKind
	}{
		{"unit logs", model.UnitLogs},
		{"container logs", model.ContainerLogs},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			systemd := &fakeSystemd{available: true, logsOut: "unit output"}
			docker := &fakeDocker{available: true, logsOut: "container output"}
			c := Collectors{Host: fakeHost{}, Systemd: systemd, Docker: docker}

			cmd := model.Command{
				ID: "cmd-1", Kind: tt.kind, Target: "nginx.service",
				Lines: 42, Since: "30m", Match: "error",
			}
			result := Execute(context.Background(), c, cmd, nil)
			if !result.OK {
				t.Fatalf("result = %+v, want ok", result)
			}

			var got []logCall
			switch tt.kind {
			case model.UnitLogs:
				got = systemd.logCalls
				if result.Output != "unit output" {
					t.Errorf("output = %q, want the systemd fake's canned output", result.Output)
				}
			case model.ContainerLogs:
				got = docker.logCalls
				if result.Output != "container output" {
					t.Errorf("output = %q, want the docker fake's canned output", result.Output)
				}
			}
			want := logCall{target: "nginx.service", lines: 42, since: "30m", match: "error"}
			if len(got) != 1 || got[0] != want {
				t.Errorf("collector saw %+v, want [%+v]", got, want)
			}
		})
	}
}

// fakeDeploy is agent.DeployExecutor: it records the spec it was handed and
// answers with whatever the test set, so the executor's own contract -- one
// result per command, carrying the log either way -- is what is under test
// rather than anything git or Docker does.
type fakeDeploy struct {
	mu          sync.Mutex
	deploys     []model.DeploySpec
	rollbacks   []model.DeploySpec
	builds      []model.DeploySpec
	tasks       []model.TaskSpec
	removed     []string
	removedApps []model.DeploySpec

	log    string
	commit string
	images map[string]string
	output string
	err    error
}

func (f *fakeDeploy) Deploy(_ context.Context, spec model.DeploySpec, _ io.Writer) (string, string, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deploys = append(f.deploys, spec)
	return f.log, f.commit, f.images, f.err
}

func (f *fakeDeploy) Rollback(_ context.Context, spec model.DeploySpec, _ io.Writer) (string, string, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rollbacks = append(f.rollbacks, spec)
	return f.log, f.commit, f.images, f.err
}

func (f *fakeDeploy) Build(_ context.Context, spec model.DeploySpec, _ io.Writer) (string, string, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builds = append(f.builds, spec)
	return f.log, f.commit, f.images, f.err
}

func (f *fakeDeploy) RunTask(_ context.Context, spec model.TaskSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, spec)
	return f.output, f.err
}

func (f *fakeDeploy) RemoveDatabase(_ context.Context, databaseID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, databaseID)
	return f.output, f.err
}

func (f *fakeDeploy) RemoveApplication(_ context.Context, spec model.DeploySpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedApps = append(f.removedApps, spec)
	return f.output, f.err
}

func TestTimeoutForDeployIsLongerThanACommand(t *testing.T) {
	// A deploy clones a repository and pulls images; the 25 seconds a restart
	// gets would fail every real one.
	if timeoutFor(model.DeployApplication) <= timeoutFor(model.RestartUnit) {
		t.Errorf("a deploy is bounded at %s, a restart at %s: a deploy needs the longer one",
			timeoutFor(model.DeployApplication), timeoutFor(model.RestartUnit))
	}
	if timeoutFor(model.RollbackApplication) != timeoutFor(model.DeployApplication) {
		t.Error("a rollback is bounded differently from a deploy")
	}
}

// TestTimeoutForConfigureProxy checks that a configure_proxy command is
// bounded by proxyTimeout rather than the 25-second commandTimeout every
// other kind gets: the first one on a host pulls the Caddy image, which the
// hub is deliberately not waiting on inside a request.
func TestTimeoutForConfigureProxy(t *testing.T) {
	if got, want := timeoutFor(model.ConfigureProxy), proxyTimeout; got != want {
		t.Errorf("timeoutFor(ConfigureProxy) = %s, want proxyTimeout %s", got, want)
	}
	if timeoutFor(model.ConfigureProxy) == commandTimeout {
		t.Error("configure_proxy must not use the 25-second command timeout")
	}
}

func TestTimeoutForBackupIsLongerThanACommand(t *testing.T) {
	// A dump moves a whole database over the network; the 25 seconds a
	// restart gets would fail every real one.
	if timeoutFor(model.BackupDatabase) <= timeoutFor(model.RestartUnit) {
		t.Errorf("a backup is bounded at %s, a restart at %s: a backup needs the longer one",
			timeoutFor(model.BackupDatabase), timeoutFor(model.RestartUnit))
	}
	if timeoutFor(model.SaveDatabase) != timeoutFor(model.BackupDatabase) {
		t.Error("a save is bounded differently from a backup")
	}
	if timeoutFor(model.RestoreDatabase) != timeoutFor(model.BackupDatabase) {
		t.Error("a restore is bounded differently from a backup")
	}
}

// TestPollSurvivesAStoppingHub covers an agent whose parked poll a stopping hub answers with nothing: it polls again
// without spinning while the hub is away, and is parked once more when the hub is back.
func TestPollSurvivesAStoppingHub(t *testing.T) {
	useFastTimings(t)
	pollErrorPause = 50 * time.Millisecond

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	var dials atomic.Int32
	parked := make(chan struct{}, 8)
	stopping := make(chan struct{})
	hub := func(stop <-chan struct{}) *http.Server {
		return &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			parked <- struct{}{}
			select {
			case <-stop:
				writeJSON(w, commandsResponse{Commands: []model.Command{}})
			case <-r.Context().Done():
			}
		})}
	}
	first := hub(stopping)
	first.RegisterOnShutdown(func() { close(stopping) })
	go func() { _ = first.Serve(ln) }()

	ctx, cancel := context.WithCancel(context.Background())
	client := &hubClient{base: "http://" + addr, logger: slog.New(slog.DiscardHandler), http: &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dials.Add(1)
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}},
	}}
	done := make(chan struct{})
	go func() { defer close(done); runPoller(ctx, client, make(chan model.Command, 1)) }()
	defer func() { cancel(); <-done }()

	waitParked := func(when string) {
		t.Helper()
		select {
		case <-parked:
		case <-time.After(5 * time.Second):
			t.Fatalf("no poll %s", when)
		}
	}
	waitParked("before the stop")
	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	before := dials.Load()
	time.Sleep(300 * time.Millisecond)
	if n := dials.Load() - before; n < 1 || n > 10 {
		t.Errorf("the agent tried %d times in 300 ms, want a try about every 50 ms", n)
	}

	if ln, err = net.Listen("tcp", addr); err != nil {
		t.Fatal(err)
	}
	second := hub(nil)
	go func() { _ = second.Serve(ln) }()
	defer second.Close()
	waitParked("after the hub came back")
}
