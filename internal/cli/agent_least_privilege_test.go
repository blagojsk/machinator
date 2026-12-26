package cli

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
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

func TestAgentDockerReadOnlyNeedsMonitorOnly(t *testing.T) {
	tests := []struct {
		name    string
		monitor string
		args    []string
		env     string
	}{
		{"variable, switch unset", "", nil, "true"},
		{"variable, switch off", "false", nil, "true"},
		{"flag, switch unset", "", []string{"--docker-read-only"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MACHINATOR_AGENT_MONITOR_ONLY", tt.monitor)
			t.Setenv("MACHINATOR_AGENT_DOCKER_READ_ONLY", tt.env)
			args := append([]string{"agent", "--hub", "http://127.0.0.1:8080", "--token", "t"}, tt.args...)
			code, _, stderr := runCLI(t, args...)
			if code != exitUsage || !strings.Contains(stderr, "MACHINATOR_AGENT_DOCKER_READ_ONLY") {
				t.Errorf("exit %d, stderr: %s", code, stderr)
			}
		})
	}
}

// TestAgentDockerReadOnlyWired proves the switch reaches the collector: a daemon on a real socket that answers like
// Docker's own is sent nothing but pings.
func TestAgentDockerReadOnlyWired(t *testing.T) {
	// A relative path: a Unix socket's name is capped near 100 bytes, which t.TempDir alone can pass.
	t.Chdir(t.TempDir())
	listener, err := net.Listen("unix", "d.sock")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	daemon := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte("[]"))
	})}
	go daemon.Serve(listener) //nolint:errcheck // Close below ends it
	defer daemon.Close()

	got, report := commandingHub(t, []model.Command{{ID: "logs", Kind: model.ContainerLogs, Target: "web"}},
		"--docker", "d.sock", "--monitor-only", "--docker-read-only")
	if report.Docker || len(report.Containers) != 0 {
		t.Errorf("report docker = %v with %d containers", report.Docker, len(report.Containers))
	}
	if res := got["logs"]; res.Error != "docker not available" {
		t.Errorf("container_logs = %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || slices.ContainsFunc(seen, func(p string) bool { return p != "/_ping" }) {
		t.Errorf("the socket was sent %q, want pings alone", seen)
	}
}

func TestEngineDial(t *testing.T) {
	tests := []struct {
		name     string
		socket   string
		readOnly bool
		dials    bool
	}{
		{"a socket", "/run/d.sock", false, true},
		{"behind the proxy", "/run/d.sock", true, false},
		{"no socket", "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := engineDial(tt.socket, tt.readOnly) != nil; got != tt.dials {
				t.Errorf("dials = %v, want %v", got, tt.dials)
			}
		})
	}
}
