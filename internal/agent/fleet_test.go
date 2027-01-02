package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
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
			res := Execute(context.Background(), c, model.Command{ID: "1", Kind: tt.kind, Target: tt.target})
			if res.Error != tt.wantError {
				t.Errorf("error = %q, want %q", res.Error, tt.wantError)
			}
			if tt.wantError != "" && (len(systemd.logCalls) != 0 || len(systemd.tailCalls) != 0) {
				t.Error("a unit outside the allowlist was read")
			}
		})
	}
}

// kindsOf100 is every command kind of 1.0.0 and whether an agent runs it, written out as the strings a hub sends, so
// that the list holds when a kind's constant goes. The last two are no kind of any release.
var kindsOf100 = map[string]bool{
	"unit_logs":             true,
	"container_logs":        true,
	"stream_unit_logs":      true,
	"stream_container_logs": true,

	"restart_unit":         false,
	"start_unit":           false,
	"stop_unit":            false,
	"enable_unit":          false,
	"disable_unit":         false,
	"restart_container":    false,
	"start_container":      false,
	"stop_container":       false,
	"start_stack":          false,
	"stop_stack":           false,
	"restart_stack":        false,
	"docker_prune":         false,
	"deploy_application":   false,
	"rollback_application": false,
	"build_application":    false,
	"remove_application":   false,
	"run_application_task": false,
	"configure_proxy":      false,
	"configure_engines":    false,
	"configure_tunnel":     false,
	"configure_relay":      false,
	"backup_database":      false,
	"restore_database":     false,
	"save_database":        false,
	"remove_database":      false,
	"self_update":          false,
	"open_terminal":        false,

	"made_up": false,
	"":        false,
}

// TestEveryKindButTheLogsIsRefused walks every kind through the three ways a command starts -- the queue, the streams
// that run beside it, and Execute, which SSH mode calls itself -- and counts one result each. The target is one that
// ValidName rejects for a refused kind: the refusal comes before anything in the command is looked at.
func TestEveryKindButTheLogsIsRefused(t *testing.T) {
	const refusal = "refused: this agent is monitor-only"
	quiet := slog.New(slog.DiscardHandler)

	// posted runs start against a hub that records every result.
	posted := func(t *testing.T, start func(hub *hubClient, got func() int)) []model.CommandResult {
		t.Helper()
		var mu sync.Mutex
		var results []model.CommandResult
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var res model.CommandResult
			if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
				t.Error(err)
			}
			mu.Lock()
			results = append(results, res)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		start(&hubClient{http: srv.Client(), base: srv.URL, token: "t", logger: quiet}, func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(results)
		})
		mu.Lock()
		defer mu.Unlock()
		return results
	}

	ways := []struct {
		name string
		run  func(t *testing.T, c Collectors, cmd model.Command, refused bool) []model.CommandResult
	}{
		{"execute", func(_ *testing.T, c Collectors, cmd model.Command, _ bool) []model.CommandResult {
			return []model.CommandResult{Execute(context.Background(), c, cmd)}
		}},
		{"queue", func(t *testing.T, c Collectors, cmd model.Command, _ bool) []model.CommandResult {
			return posted(t, func(hub *hubClient, got func() int) {
				ctx, cancel := context.WithCancel(context.Background())
				in := make(chan model.Command, 2)
				done := make(chan struct{})
				go func() { defer close(done); runExecutor(ctx, hub, c, in) }()
				in <- cmd
				for deadline := time.Now().Add(5 * time.Second); got() == 0 && time.Now().Before(deadline); {
					time.Sleep(time.Millisecond)
				}
				// The same id again is a command the hub handed over twice, which owes no second result.
				in <- cmd
				for deadline := time.Now().Add(5 * time.Second); len(in) != 0 && time.Now().Before(deadline); {
					time.Sleep(time.Millisecond)
				}
				cancel()
				<-done
			})
		}},
		{"stream", func(t *testing.T, c Collectors, cmd model.Command, refused bool) []model.CommandResult {
			return posted(t, func(hub *hubClient, _ func() int) {
				// A refused kind is told so even where no stream is free.
				slots := make(chan struct{}, 1)
				if refused {
					slots <- struct{}{}
				}
				var streaming sync.WaitGroup
				startStream(context.Background(), hub, c, cmd, &streaming, slots)
				streaming.Wait()
			})
		}},
	}
	for kind, runs := range kindsOf100 {
		for _, way := range ways {
			t.Run(way.name+"/"+kind, func(t *testing.T) {
				systemd, docker := &fakeSystemd{available: true}, &fakeDocker{available: true}
				c := Collectors{Host: fakeHost{}, Systemd: systemd, Docker: docker, Streams: discardStreams{}}
				cmd := model.Command{ID: "c1", Kind: model.CommandKind(kind), Target: "web; true", StreamID: "s1"}
				if runs {
					cmd.Target = "web"
				}
				results := way.run(t, c, cmd, !runs)
				if len(results) != 1 {
					t.Fatalf("%d results, want exactly 1: %+v", len(results), results)
				}
				res := results[0]
				if res.ID != "c1" || res.FinishedAt.IsZero() {
					t.Errorf("result = %+v, want the command's id and a time", res)
				}
				reads := len(systemd.logCalls) + len(systemd.tailCalls) + len(docker.logCalls) + len(docker.tailCalls)
				if runs {
					if !res.OK || res.Error != "" || reads != 1 {
						t.Errorf("result = %+v after %d reads, want it run once", res, reads)
					}
					return
				}
				if res.OK || res.Error != refusal || res.Output != "" || reads != 0 {
					t.Errorf("result = %+v after %d reads, want %q alone", res, reads, refusal)
				}
			})
		}
	}
}

// TestReportKeys pins the keys of an encoded report: those an agent of 1.0.0 that holds no engine target sends.
func TestReportKeys(t *testing.T) {
	systemd := &failingRestartsSystemd{unknown: []string{"b.timer"},
		fakeSystemd: &fakeSystemd{available: true, units: []model.Unit{{Name: "api.service"}}}}
	docker := &fakeDocker{available: true, containers: []model.Container{{ID: "c1", Name: "web", State: "running"}}}
	full := Collectors{Host: fakeHost{}, Systemd: systemd, Docker: docker, Certs: &hangingCerts{},
		OSUpdates: fakeOSUpdates{&model.OSUpdates{}}}
	tests := []struct {
		name string
		c    Collectors
		want []string
	}{
		{"everything there", full, []string{"certificates", "container_samples", "containers", "docker", "host",
			"listeners", "os_updates", "processes", "restarts_unknown", "sample", "systemd", "units", "units_unknown"}},
		{"nothing there", Collectors{Host: fakeHost{}}, []string{"certificates", "container_samples", "containers",
			"docker", "host", "listeners", "processes", "sample", "systemd", "units"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep, _ := buildReport(context.Background(), "vtest", tt.c, slog.New(slog.DiscardHandler), newRestartTracker())
			body, err := json.Marshal(rep)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, tt.want) {
				t.Errorf("keys = %q, want %q", keys, tt.want)
			}
			for _, key := range []string{"units", "containers", "container_samples", "processes", "listeners"} {
				if string(got[key]) == "null" {
					t.Errorf("%s is null, want a list", key)
				}
			}
		})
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

// TestRefusesACommandOfTheFirstRelease hands the agent an act as a hub of 1.0.0 encoded it, every field set: what the
// agent does not know of it stops neither the decoding nor the refusal.
func TestRefusesACommandOfTheFirstRelease(t *testing.T) {
	cmd, err := os.ReadFile(filepath.Join("..", "model", "testdata", "command_1.0.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/agent/report", "/api/agent/commands"} {
		t.Run(path, func(t *testing.T) {
			useFastTimings(t)
			results := make(chan model.CommandResult, 1)
			var handed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/agent/results":
					var res model.CommandResult
					if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
						t.Error(err)
					}
					results <- res
					w.WriteHeader(http.StatusNoContent)
				case r.URL.Path == path && handed.CompareAndSwap(false, true):
					writeJSON(w, map[string][]json.RawMessage{"commands": {cmd}})
				case r.URL.Path == "/api/agent/commands":
					blockUntilCancelled(w, r)
				default:
					writeJSON(w, commandsResponse{Commands: []model.Command{}})
				}
			}))
			defer srv.Close()
			cancel, done := startAgent(testConfig(srv.URL), Collectors{Host: fakeHost{}})
			defer stopAgent(t, cancel, done)
			select {
			case res := <-results:
				if res.ID != "id" || res.OK || res.Error != "refused: this agent is monitor-only" {
					t.Errorf("result = %+v, want the refusal", res)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no result was posted")
			}
		})
	}
}
