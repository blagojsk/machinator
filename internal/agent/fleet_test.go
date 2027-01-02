package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// countingSystemd is a SystemdCollector that is also a RestartCounter: its Nth Restarts call answers counts[N-1]
// (the last one repeats).
type countingSystemd struct {
	*fakeSystemd
	counts []map[string]int
	calls  atomic.Int32
}

func (c *countingSystemd) Restarts(_ context.Context, units []string) (map[string]int, error) {
	i := int(c.calls.Add(1)) - 1
	if i >= len(c.counts) {
		i = len(c.counts) - 1
	}
	return c.counts[i], nil
}

// failingRestartsSystemd is a SystemdCollector and RestartCounter whose Restarts read fails, and which names unknown
// units.
type failingRestartsSystemd struct {
	*fakeSystemd
	unknown []string
}

func (f *failingRestartsSystemd) Restarts(context.Context, []string) (map[string]int, error) {
	return nil, errors.New("boom")
}

func (f *failingRestartsSystemd) UnknownUnits() []string { return f.unknown }

func TestBuildReport_RestartsAndUnknownUnits(t *testing.T) {
	units := []model.Unit{{Name: "api.service", ActiveState: "active"}}
	tests := []struct {
		name         string
		systemd      SystemdCollector
		wantUnknown  bool
		wantNames    []string
		wantRestarts int
	}{
		{"a failed NRestarts read is unknown", &failingRestartsSystemd{
			fakeSystemd: &fakeSystemd{available: true, units: units}, unknown: []string{"b.timer", "b.service"}},
			true, []string{"b.timer", "b.service"}, 0},
		{"a read that works is known", &countingSystemd{
			fakeSystemd: &fakeSystemd{available: true, units: units},
			counts:      []map[string]int{{"api.service": 1}}}, false, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			rep, _ := buildReport(context.Background(), "vtest", Collectors{Host: fakeHost{}, Systemd: tt.systemd},
				logger, newRestartTracker())
			if rep.RestartsUnknown != tt.wantUnknown {
				t.Errorf("RestartsUnknown = %v, want %v", rep.RestartsUnknown, tt.wantUnknown)
			}
			if rep.UnitsFailed || len(rep.Units) != 1 || rep.Units[0].RestartsSince != tt.wantRestarts {
				t.Errorf("report = %+v, want the unit with no rise and units_failed false", rep)
			}
			if !reflect.DeepEqual(rep.UnitsUnknown, tt.wantNames) {
				t.Errorf("UnitsUnknown = %v, want %v", rep.UnitsUnknown, tt.wantNames)
			}
		})
	}
}

// sequencedDocker answers its Nth Stats call with restarts[N-1] (the last repeats): one container, one call per
// report.
type sequencedDocker struct {
	*fakeDocker
	restarts []int
	calls    atomic.Int32
}

func (d *sequencedDocker) Stats(_ context.Context, id string) (model.ContainerSample, model.ContainerInspect, error) {
	i := int(d.calls.Add(1)) - 1
	if i >= len(d.restarts) {
		i = len(d.restarts) - 1
	}
	return model.ContainerSample{ContainerID: id, Restarts: d.restarts[i]}, model.ContainerInspect{}, nil
}

// TestRun_RestartsSinceMovesOnlyOnAcceptedReports drives the reporter against a hub that fails its second post:
// the rise the failed report carried must be carried again by the next one, and counted once.
func TestRun_RestartsSinceMovesOnlyOnAcceptedReports(t *testing.T) {
	useFastTimings(t)

	var (
		mu      sync.Mutex
		posts   []model.Report
		reached = make(chan struct{})
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		var rep model.Report
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			t.Errorf("decode report: %v", err)
		}
		mu.Lock()
		posts = append(posts, rep)
		n := len(posts)
		mu.Unlock()
		if n == 5 {
			close(reached)
		}
		if n == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	systemd := &countingSystemd{
		fakeSystemd: &fakeSystemd{available: true, units: []model.Unit{{Name: "api.service"}, {Name: "backup.timer"}}},
		counts: []map[string]int{
			{"api.service": 4}, {"api.service": 5}, {"api.service": 5}, {"api.service": 5}, {"api.service": 5},
		},
	}
	docker := &sequencedDocker{
		fakeDocker: &fakeDocker{
			available:  true,
			containers: []model.Container{{ID: "c1", Name: "web", State: "running"}},
		},
		restarts: []int{3, 4, 4, 4, 6},
	}
	cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: fakeHost{}, Systemd: systemd, Docker: docker})
	defer stopAgent(t, cancel, done)

	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub did not receive five reports")
	}

	mu.Lock()
	defer mu.Unlock()
	wantUnit := []int{0, 1, 1, 0, 0}
	wantContainer := []int{0, 1, 1, 0, 2}
	for i := range wantUnit {
		if got := posts[i].Units[0].RestartsSince; got != wantUnit[i] {
			t.Errorf("report %d: unit restarts_since = %d, want %d", i+1, got, wantUnit[i])
		}
		if got := posts[i].Units[1].RestartsSince; got != 0 {
			t.Errorf("report %d: timer row restarts_since = %d, want 0", i+1, got)
		}
		if got := posts[i].ContainerSamples[0].RestartsSince; got != wantContainer[i] {
			t.Errorf("report %d: container restarts_since = %d, want %d", i+1, got, wantContainer[i])
		}
	}
}

func TestRestartTrackerAnnotate(t *testing.T) {
	report := func(unit, container int) model.Report {
		return model.Report{
			Units:            []model.Unit{{Name: "api.service"}},
			ContainerSamples: []model.ContainerSample{{Name: "web", Restarts: container}},
		}
	}
	counts := func(n int) map[string]int { return map[string]int{"api.service": n} }

	type step struct {
		unit, container int
		commit          bool
		wantUnit        int
		wantContainer   int
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"first sight is a baseline", []step{{4, 3, true, 0, 0}}},
		{"a rise is reported", []step{{4, 3, true, 0, 0}, {6, 5, true, 2, 2}}},
		{"an uncommitted report moves nothing",
			[]step{{4, 3, true, 0, 0}, {5, 4, false, 1, 1}, {5, 4, true, 1, 1}, {5, 4, true, 0, 0}}},
		{"a lower count is a new baseline", []step{{4, 3, true, 0, 0}, {0, 0, true, 0, 0}, {1, 1, true, 1, 1}}},
		{"an uncommitted first sight stays first sight", []step{{4, 3, false, 0, 0}, {9, 9, true, 0, 0}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := newRestartTracker()
			for i, s := range tt.steps {
				rep := report(s.unit, s.container)
				commit := tr.annotate(&rep, counts(s.unit))
				if rep.Units[0].RestartsSince != s.wantUnit || rep.ContainerSamples[0].RestartsSince != s.wantContainer {
					t.Errorf("step %d: restarts_since = %d, %d, want %d, %d", i,
						rep.Units[0].RestartsSince, rep.ContainerSamples[0].RestartsSince, s.wantUnit, s.wantContainer)
				}
				if s.commit {
					commit()
				}
			}
		})
	}
}

// allowlistSystemd is a SystemdCollector whose agent only knows app units.
type allowlistSystemd struct{ *fakeSystemd }

func (allowlistSystemd) Allowed(unit string) bool { return unit == "app-api.service" }

func TestExecute_UnitAllowlist(t *testing.T) {
	tests := []struct {
		name      string
		kind      model.CommandKind
		target    string
		wantError string
	}{
		{"logs inside", model.UnitLogs, "app-api.service", ""},
		{"logs outside", model.UnitLogs, "fwupd.service", "unit not in this agent's allowlist"},
		{"stream outside", model.StreamUnitLogs, "fwupd.service", "unit not in this agent's allowlist"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			systemd := &fakeSystemd{available: true, logsOut: "line"}
			c := Collectors{Host: fakeHost{}, Systemd: allowlistSystemd{systemd}}
			res := Execute(context.Background(), c, model.Command{ID: "1", Kind: tt.kind, Target: tt.target}, nil)
			if res.Error != tt.wantError {
				t.Errorf("error = %q, want %q", res.Error, tt.wantError)
			}
			if tt.wantError != "" && (len(systemd.logCalls) != 0 || len(systemd.tailCalls) != 0) {
				t.Error("a unit outside the allowlist was read")
			}
		})
	}
}

// monitorOnlyKinds is every command kind this test knows about, and whether a monitor-only agent runs it. It is
// written out beside model.AllCommandKinds so a new kind fails here until somebody decides which side it is on.
var monitorOnlyKinds = map[model.CommandKind]bool{
	model.RestartUnit:         false,
	model.UnitLogs:            true,
	model.RestartContainer:    false,
	model.ContainerLogs:       true,
	model.DockerPrune:         false,
	model.DeployApplication:   false,
	model.RollbackApplication: false,
	model.BuildApplication:    false,
	model.ConfigureProxy:      false,
	model.ConfigureTunnel:     false,
	model.ConfigureEngines:    false,
	model.ConfigureRelay:      false,
	model.BackupDatabase:      false,
	model.RestoreDatabase:     false,
	model.SaveDatabase:        false,
	model.RemoveDatabase:      false,
	model.RemoveApplication:   false,
	model.SelfUpdate:          false,
	model.RunApplicationTask:  false,
	model.StreamUnitLogs:      true,
	model.StreamContainerLogs: true,
	model.OpenTerminal:        false,
	model.StartUnit:           false,
	model.StopUnit:            false,
	model.EnableUnit:          false,
	model.DisableUnit:         false,
	model.StartContainer:      false,
	model.StopContainer:       false,
	model.StartStack:          false,
	model.StopStack:           false,
	model.RestartStack:        false,
}

func monitorOnlyCollectors() (Collectors, *fakeSystemd, *fakeDocker, *catTerminal) {
	systemd := &fakeSystemd{available: true}
	docker := &fakeDocker{available: true}
	term := &catTerminal{prompt: "$ "}
	return Collectors{
		Host: fakeHost{}, Systemd: systemd, Docker: docker, Deploy: &fakeDeploy{},
		Terminal: term, MonitorOnly: true,
	}, systemd, docker, term
}

func monitorOnlyCommand(kind model.CommandKind) model.Command {
	cmd := model.Command{
		ID: "cmd-" + string(kind), Kind: kind, Target: "svc.service", StreamID: "s1",
		Deploy: &model.DeploySpec{}, Task: &model.TaskSpec{}, Proxy: &model.ProxySpec{},
	}
	if kind == model.DockerPrune {
		cmd.Target = "images"
	}
	return cmd
}

// TestMonitorOnlyRefusesEveryKindButLogs walks every command kind through both ways an agent starts one -- Execute
// for the queue, startStream for the streams that run beside it -- and counts one result each.
func TestMonitorOnlyRefusesEveryKindButLogs(t *testing.T) {
	if len(monitorOnlyKinds) != len(model.AllCommandKinds) {
		t.Fatalf("this test lists %d kinds, model.AllCommandKinds has %d", len(monitorOnlyKinds), len(model.AllCommandKinds))
	}
	for _, kind := range model.AllCommandKinds {
		if _, ok := monitorOnlyKinds[kind]; !ok {
			t.Fatalf("kind %q is not in the monitor-only table", kind)
		}
	}

	check := func(t *testing.T, kind model.CommandKind, res model.CommandResult, systemd *fakeSystemd,
		docker *fakeDocker, term *catTerminal) {
		t.Helper()
		refused := res.Error == errMonitorOnly
		if refused == monitorOnlyKinds[kind] {
			t.Errorf("kind %q: error = %q, refused = %v, want refused = %v", kind, res.Error, refused, !monitorOnlyKinds[kind])
		}
		if refused {
			if res.OK || res.Output != "" || res.ID != "cmd-"+string(kind) {
				t.Errorf("kind %q: refusal = %+v, want only the ID and the error", kind, res)
			}
			if systemd.restartCount() != 0 || len(docker.restarts) != 0 || len(docker.pruneCalls) != 0 || term.opened ||
				len(systemd.verbCalls) != 0 || len(docker.verbCalls) != 0 || len(docker.stackCalls) != 0 {
				t.Errorf("kind %q was refused but something ran", kind)
			}
		}
	}

	for _, kind := range model.AllCommandKinds {
		t.Run("execute/"+string(kind), func(t *testing.T) {
			c, systemd, docker, term := monitorOnlyCollectors()
			res := Execute(context.Background(), c, monitorOnlyCommand(kind), nil)
			check(t, kind, res, systemd, docker, term)
		})
		t.Run("stream/"+string(kind), func(t *testing.T) {
			var mu sync.Mutex
			var results []model.CommandResult
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var res model.CommandResult
				_ = json.NewDecoder(r.Body).Decode(&res)
				mu.Lock()
				results = append(results, res)
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
			hub := &hubClient{http: srv.Client(), base: srv.URL, token: "t", logger: quiet}

			c, systemd, docker, term := monitorOnlyCollectors()
			var streaming sync.WaitGroup
			startStream(context.Background(), hub, c, monitorOnlyCommand(kind), &streaming, make(chan struct{}, 1))
			streaming.Wait()

			mu.Lock()
			defer mu.Unlock()
			if len(results) != 1 {
				t.Fatalf("kind %q: %d results posted, want exactly 1", kind, len(results))
			}
			check(t, kind, results[0], systemd, docker, term)
		})
	}
}

func TestMonitorOffRunsEverything(t *testing.T) {
	c, systemd, _, _ := monitorOnlyCollectors()
	c.MonitorOnly = false
	res := Execute(context.Background(), c, monitorOnlyCommand(model.RestartUnit), nil)
	if !res.OK || systemd.restartCount() != 1 {
		t.Errorf("result = %+v after %d restarts, want a restart to have run", res, systemd.restartCount())
	}
}

// fakeOSUpdates answers Current with a canned state.
type fakeOSUpdates struct{ state *model.OSUpdates }

func (f fakeOSUpdates) Current() *model.OSUpdates { return f.state }

func TestBuildReport_OSUpdates(t *testing.T) {
	state := &model.OSUpdates{Pending: new(12), Security: new(5), RebootPackages: []string{"linux-image-6.8.0-50-generic"}}
	tests := []struct {
		name string
		c    OSUpdatesCollector
		want *model.OSUpdates
	}{
		{"a collector with a result", fakeOSUpdates{state}, state},
		{"a collector with none yet", fakeOSUpdates{}, nil},
		{"no collector, as in SSH mode", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := BuildReport(context.Background(), "vtest",
				Collectors{Host: fakeHost{}, OSUpdates: tt.c}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if !reflect.DeepEqual(rep.OSUpdates, tt.want) {
				t.Errorf("OSUpdates = %+v, want %+v", rep.OSUpdates, tt.want)
			}
		})
	}
}
