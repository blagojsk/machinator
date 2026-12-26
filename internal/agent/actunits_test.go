package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestMonitorOnlyActUnits walks every command kind through the queued and the streaming path of a monitor-only agent
// that may act on svc.service: only start, stop and restart of that unit reach systemd.
func TestMonitorOnlyActUnits(t *testing.T) {
	acting := map[model.CommandKind]string{
		model.RestartUnit: "restart", model.StartUnit: "start", model.StopUnit: "stop",
	}
	targets := []struct {
		name, unit string
		named      bool
	}{
		{"named unit", "svc.service", true},
		{"another unit", "nginx.service", false},
		{"prefix of the named unit", "svc", false},
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	paths := map[string]func(t *testing.T, c Collectors, cmd model.Command) []model.CommandResult{
		"execute": func(_ *testing.T, c Collectors, cmd model.Command) []model.CommandResult {
			return []model.CommandResult{Execute(context.Background(), c, cmd, nil)}
		},
		"stream": func(t *testing.T, c Collectors, cmd model.Command) []model.CommandResult {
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
			hub := &hubClient{http: srv.Client(), base: srv.URL, token: "t", logger: quiet}
			var streaming sync.WaitGroup
			startStream(context.Background(), hub, c, cmd, &streaming, make(chan struct{}, 1))
			streaming.Wait()
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(results)
		},
	}

	for path, run := range paths {
		for _, target := range targets {
			for _, kind := range model.AllCommandKinds {
				t.Run(path+"/"+target.name+"/"+string(kind), func(t *testing.T) {
					c, systemd, docker, term := monitorOnlyCollectors()
					c.ActUnits = []string{"svc.service"}
					cmd := monitorOnlyCommand(kind)
					if kind != model.DockerPrune {
						cmd.Target = target.unit
					}
					results := run(t, c, cmd)
					if len(results) != 1 {
						t.Fatalf("%d results, want exactly 1", len(results))
					}
					verb, isVerb := acting[kind]
					wantRun := isVerb && target.named
					logKind := monitorOnlyKinds[kind]
					if refused := results[0].Error == errMonitorOnly; refused == (wantRun || logKind) {
						t.Errorf("error = %q, refused = %v", results[0].Error, refused)
					}
					var ran []string
					for _, unit := range systemd.restartTargets() {
						ran = append(ran, "restart "+unit)
					}
					ran = append(ran, systemd.verbCalls...)
					var want []string
					if wantRun {
						want = []string{verb + " " + target.unit}
					}
					if !slices.Equal(ran, want) {
						t.Errorf("systemd ran %q, want %q", ran, want)
					}
					if len(docker.restarts) != 0 || len(docker.pruneCalls) != 0 || len(docker.verbCalls) != 0 ||
						len(docker.stackCalls) != 0 || term.opened {
						t.Error("something other than a unit verb ran")
					}
				})
			}
		}
	}
}
