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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/internal/model"
	"github.com/blagojsk/machinator/internal/tunnel"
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
	return got, report, stderr.String()
}

// TestAgentActsOnNothing starts an agent with each setting that once let it act, and with values those refused: it
// starts, says which one it ignores, and refuses a restart.
func TestAgentActsOnNothing(t *testing.T) {
	const monitor, units = "MACHINATOR_AGENT_MONITOR_ONLY", "MACHINATOR_AGENT_ACT_UNITS"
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			got, _, stderr := commandingHub(t, []model.Command{
				{ID: "restart", Kind: model.RestartUnit, Target: "named.service"},
			}, append([]string{"--docker", ""}, tt.args...)...)
			if res := got["restart"]; res.OK || res.Error != model.ErrTextMonitorOnly {
				t.Errorf("restart = %+v, want the refusal", res)
			}
			for _, name := range []string{monitor, units} {
				want := 0
				if slices.Contains(tt.warn, name) {
					want = 1
				}
				if n := strings.Count(stderr, name); n != want {
					t.Errorf("%s is named %d times, want %d:\n%s", name, n, want, stderr)
				}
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
	state, err := json.Marshal(map[string]any{"spec": model.TunnelSpec{
		Provider: model.RelayTunnel, Enabled: true, RelayAddress: "127.0.0.1", RelayUser: model.RelayUser,
		RelaySSHPort: relay.Addr().(*net.TCPAddr).Port, RelaySocket: model.RelaySocketPath("ab12cd34"),
		PrivateKey: string(pem.EncodeToMemory(block)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, tunnel.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, tunnel.Dir, tunnel.StateName), state, 0o600); err != nil {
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
