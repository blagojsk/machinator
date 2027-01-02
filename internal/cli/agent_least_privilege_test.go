package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// commandingHub answers an agent's first report with cmds and collects the results it posts until there is one for
// each, then ends the agent.
func commandingHub(t *testing.T, cmds []model.Command, args ...string) (map[string]model.CommandResult,
	model.Report, string) {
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
		all := append([]string{"agent", "--hub", srv.URL, "--token", "t", "--state-dir", t.TempDir()}, args...)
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
	return got, report, stderr.String()
}

// TestAgentActsOnNothing starts an agent with each setting that earlier releases read for acting, and with values those
// refused: it starts, says once which one it ignores, makes no directory, and refuses a restart.
func TestAgentActsOnNothing(t *testing.T) {
	const (
		monitor = "MACHINATOR_AGENT_MONITOR_ONLY"
		units   = "MACHINATOR_AGENT_ACT_UNITS"
		deploys = "MACHINATOR_AGENT_DEPLOY_ROOT"
		backups = "MACHINATOR_AGENT_BACKUP_ROOT"
	)
	missing := filepath.Join(t.TempDir(), "missing")
	tests := []struct {
		name string
		env  map[string]string
		args []string
		warn []string
	}{
		{"nothing set", nil, nil, nil},
		{"the switch on", map[string]string{monitor: "true"}, nil, nil},
		{"the switch empty", map[string]string{monitor: ""}, nil, nil},
		{"the switch off", map[string]string{monitor: "false"}, nil, []string{monitor}},
		{"the switch no bool", map[string]string{monitor: "maybe"}, nil, []string{monitor}},
		{"the flag on", nil, []string{"--monitor-only"}, nil},
		{"the flag off", nil, []string{"--monitor-only=false"}, []string{monitor}},
		{"the flag no bool", nil, []string{"--monitor-only=maybe"}, []string{monitor}},
		{"a unit named", map[string]string{monitor: "true", units: "named.service"}, nil, []string{units}},
		{"a glob", map[string]string{units: "shop*.service"}, nil, []string{units}},
		{"the units flag", nil, []string{"--act-units", "named.service"}, []string{units}},
		{"read-only docker alone", map[string]string{"MACHINATOR_AGENT_DOCKER_READ_ONLY": "true"}, nil, nil},
		{"the deploy root", map[string]string{deploys: missing}, nil, []string{deploys}},
		{"the deploy root's flag", nil, []string{"--deploy-root", missing}, []string{deploys}},
		{"the deploy root twice", map[string]string{deploys: "/x"}, []string{"--deploy-root", missing}, []string{deploys}},
		{"the deploy root no path", map[string]string{deploys: "::\t?"}, nil, []string{deploys}},
		{"the deploy root empty", map[string]string{deploys: ""}, nil, nil},
		{"the backup root", map[string]string{backups: missing}, nil, []string{backups}},
		{"the backup root's flag", nil, []string{"--backup-root", missing}, []string{backups}},
		{"the backup root no path", nil, []string{"--backup-root", "::\t?"}, []string{backups}},
		{"every one", map[string]string{monitor: "false", units: "a", deploys: missing, backups: missing}, nil,
			[]string{monitor, units, deploys, backups}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			got, _, stderr := commandingHub(t, []model.Command{
				{ID: "restart", Kind: "restart_unit", Target: "named.service"},
			}, append([]string{"--docker", ""}, tt.args...)...)
			if res := got["restart"]; res.OK || res.Error != model.ErrTextMonitorOnly {
				t.Errorf("restart = %+v, want the refusal", res)
			}
			for _, name := range []string{monitor, units, deploys, backups} {
				want := 0
				if slices.Contains(tt.warn, name) {
					want = 1
				}
				if n := strings.Count(stderr, name); n != want {
					t.Errorf("%s is named %d times, want %d:\n%s", name, n, want, stderr)
				}
			}
			if _, err := os.Stat(missing); !os.IsNotExist(err) {
				t.Errorf("%s was made (stat: %v)", missing, err)
			}
		})
	}
}

// TestAgentFlags pins every flag and variable of 1.0.0's agent: a unit an earlier install wrote may carry any of them.
func TestAgentFlags(t *testing.T) {
	_, _, usage := runCLI(t, "agent", "-h")
	for flag, variable := range map[string]string{
		"hub": "MACHINATOR_HUB_URL", "token": "MACHINATOR_AGENT_TOKEN", "interval": "MACHINATOR_AGENT_INTERVAL",
		"docker": "MACHINATOR_AGENT_DOCKER", "docker-read-only": "MACHINATOR_AGENT_DOCKER_READ_ONLY",
		"log-level": "MACHINATOR_LOG_LEVEL", "proc-root": "MACHINATOR_AGENT_PROC_ROOT",
		"etc-root": "MACHINATOR_AGENT_ETC_ROOT", "root": "MACHINATOR_AGENT_ROOT",
		"run-root": "MACHINATOR_AGENT_RUN_ROOT", "state-dir": "MACHINATOR_AGENT_STATE_DIR",
		"apt-check": "MACHINATOR_AGENT_APT_CHECK", "units": "MACHINATOR_AGENT_UNITS",
		"timers": "MACHINATOR_AGENT_TIMERS", "certs": "MACHINATOR_AGENT_CERTS",
		"deploy-root": "MACHINATOR_AGENT_DEPLOY_ROOT", "backup-root": "MACHINATOR_AGENT_BACKUP_ROOT",
		"monitor-only": "MACHINATOR_AGENT_MONITOR_ONLY", "act-units": "MACHINATOR_AGENT_ACT_UNITS",
	} {
		t.Run(flag, func(t *testing.T) {
			if !regexp.MustCompile(`(?m)^  -`+flag+`( |$)`).MatchString(usage) || !strings.Contains(usage, "("+variable+")") {
				t.Errorf("no --%s (%s) in:\n%s", flag, variable, usage)
			}
		})
	}
}

// TestAgentReopensNoRelayTunnel starts an agent over the state an earlier release left for its relay tunnel: the
// relay hears nothing from it.
func TestAgentReopensNoRelayTunnel(t *testing.T) {
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	dialed := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := relay.Accept()
			if err != nil {
				return
			}
			conn.Close()
			select {
			case dialed <- struct{}{}:
			default:
			}
		}
	}()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	state, err := json.Marshal(map[string]any{"spec": map[string]any{
		"provider": "relay", "enabled": true, "relay_address": "127.0.0.1", "relay_user": "machinator-relay",
		"relay_ssh_port": relay.Addr().(*net.TCPAddr).Port, "relay_socket": "/var/lib/machinator/relay/ab12cd34.sock",
		"private_key": string(pem.EncodeToMemory(block)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "tunnel"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tunnel", "relay.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	commandingHub(t, []model.Command{{ID: "logs", Kind: model.ContainerLogs, Target: "web"}},
		"--docker", "", "--deploy-root", root)
	select {
	case <-dialed:
		t.Error("the agent dialed the relay when it started")
	case <-time.After(200 * time.Millisecond):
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

	got, report, _ := commandingHub(t, []model.Command{{ID: "logs", Kind: model.ContainerLogs, Target: "web"}},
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
