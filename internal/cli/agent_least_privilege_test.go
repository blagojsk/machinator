package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

func TestAgentActUnitsRefused(t *testing.T) {
	tests := []struct {
		name    string
		list    string
		monitor string
		want    []string
	}{
		{"a glob", "shop*.service", "true", []string{"shop*.service"}},
		{"not a service", "shop.timer", "true", []string{"shop.timer"}},
		{"no suffix", "a.service,shop", "true", []string{`"shop"`}},
		{"an invalid name", "-shop.service", "true", []string{"-shop.service"}},
		{"without the switch", "shop.service", "", []string{"MACHINATOR_AGENT_ACT_UNITS", "shop.service"}},
		{"with the switch off", "shop.service", "false", []string{"MACHINATOR_AGENT_ACT_UNITS", "shop.service"}},
	}
	for _, tt := range tests {
		for _, how := range []string{"variable", "flag"} {
			t.Run(tt.name+"/"+how, func(t *testing.T) {
				t.Setenv("MACHINATOR_AGENT_MONITOR_ONLY", tt.monitor)
				args := []string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t"}
				if how == "flag" {
					args = append(args, "--act-units", tt.list)
				} else {
					t.Setenv("MACHINATOR_AGENT_ACT_UNITS", tt.list)
				}
				code, stdout, stderr := runCLI(t, args...)
				if code != exitUsage {
					t.Fatalf("exit %d, want %d; stdout: %s stderr: %s", code, exitUsage, stdout, stderr)
				}
				for _, want := range tt.want {
					if !strings.Contains(stderr, want) {
						t.Errorf("stderr does not name %q:\n%s", want, stderr)
					}
				}
			})
		}
	}
}

// commandingHub answers an agent's first report with cmds and collects the results it posts until there is one for
// each, then ends the agent.
func commandingHub(t *testing.T, cmds []model.Command, args ...string) (map[string]model.CommandResult,
	model.Report) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reports := make(chan model.Report, 1)
	results := make(chan model.CommandResult, len(cmds))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agent/report":
			var rep model.Report
			if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
				t.Error(err)
			}
			select {
			case reports <- rep:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"commands": cmds})
		case "/api/agent/results":
			var res model.CommandResult
			if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
				t.Error(err)
			}
			results <- res
			w.WriteHeader(http.StatusNoContent)
		default:
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	done := make(chan int, 1)
	var stderr strings.Builder
	go func() {
		all := append([]string{"agent", "--hub", srv.URL, "--token", "t", "--state-dir", t.TempDir(),
			"--deploy-root", t.TempDir(), "--backup-root", t.TempDir()}, args...)
		done <- run(ctx, all, strings.NewReader(""), &strings.Builder{}, &stderr)
	}()
	got := map[string]model.CommandResult{}
	var report model.Report
	select {
	case report = <-reports:
	case code := <-done:
		t.Fatalf("agent exited %d: %s", code, stderr.String())
	case <-ctx.Done():
		t.Fatal("no report")
	}
	for len(got) < len(cmds) {
		select {
		case res := <-results:
			got[res.ID] = res
		case <-ctx.Done():
			t.Fatalf("%d of %d results", len(got), len(cmds))
		}
	}
	cancel()
	<-done
	return got, report
}

// TestAgentActUnitsWired proves the flag reaches the agent: the named unit's restart is handed to systemctl, which
// has no such unit, and another's is refused.
func TestAgentActUnitsWired(t *testing.T) {
	got, _ := commandingHub(t, []model.Command{
		{ID: "named", Kind: model.RestartUnit, Target: "machinator-test-absent.service"},
		{ID: "other", Kind: model.RestartUnit, Target: "machinator-test-other.service"},
	}, "--docker", "", "--monitor-only", "--act-units", "machinator-test-absent.service")
	if res := got["named"]; res.Error == model.ErrTextMonitorOnly {
		t.Errorf("the named unit was refused: %+v", res)
	}
	if res := got["other"]; res.Error != model.ErrTextMonitorOnly {
		t.Errorf("another unit = %+v, want the monitor-only refusal", res)
	}
}
