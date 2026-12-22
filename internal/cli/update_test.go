package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeUpdateHub answers the three endpoints host update and fleet update
// call: POST /api/hosts/{host}/update, GET /api/hosts, and GET
// /api/hosts/{host}. It records the bearer token every request carried, so
// a test can assert the flag reached the request rather than only that the
// command exited 0.
type fakeUpdateHub struct {
	mu          sync.Mutex
	tokensSeen  []string
	hosts       map[string]*model.Host // by name; AgentVersion mutated by handleUpdate to simulate a report landing later
	updateOK    bool
	updateError string
	reportDelay time.Duration // how long handleUpdate waits before bumping AgentVersion, simulating the agent's own restart
	// bareVersion, when set, is what a release binary actually reports:
	// a release binary's bare version lacks the "v" the requested version
	// was given with. Unset, handleUpdate just echoes the request back, as
	// the other fleet/host update tests rely on for simplicity.
	bareVersion bool
}

func newFakeUpdateHub(t *testing.T) (*fakeUpdateHub, string) {
	t.Helper()
	f := &fakeUpdateHub{hosts: map[string]*model.Host{}, updateOK: true}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/hosts", f.handleList)
	mux.HandleFunc("GET /api/hosts/{host}", f.handleGet)
	mux.HandleFunc("POST /api/hosts/{host}/update", f.handleUpdate)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeUpdateHub) seen(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokensSeen = append(f.tokensSeen, token)
}

func (f *fakeUpdateHub) addHost(name string, online bool, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts[name] = &model.Host{
		ID: name, Name: name, Online: online, Mode: model.ModeAgent, Info: model.HostInfo{AgentVersion: version},
	}
}

// addSSHHost is addHost for a host fleet update must never send self_update
// to: an SSH host has no agent, so it should never even reach handleUpdate.
func (f *fakeUpdateHub) addSSHHost(name string, online bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts[name] = &model.Host{ID: name, Name: name, Online: online, Mode: model.ModeSSH}
}

func (f *fakeUpdateHub) handleList(w http.ResponseWriter, r *http.Request) {
	f.seen(r.Header.Get("Authorization"))
	f.mu.Lock()
	hosts := make([]model.Host, 0, len(f.hosts))
	for _, h := range f.hosts {
		hosts = append(hosts, *h)
	}
	f.mu.Unlock()
	json.NewEncoder(w).Encode(hosts)
}

func (f *fakeUpdateHub) handleGet(w http.ResponseWriter, r *http.Request) {
	f.seen(r.Header.Get("Authorization"))
	f.mu.Lock()
	h, ok := f.hosts[r.PathValue("host")]
	var hostCopy model.Host
	if ok {
		hostCopy = *h
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		return
	}
	json.NewEncoder(w).Encode(hostCopy)
}

func (f *fakeUpdateHub) handleUpdate(w http.ResponseWriter, r *http.Request) {
	f.seen(r.Header.Get("Authorization"))
	var req struct{ Version string }
	json.NewDecoder(r.Body).Decode(&req)
	name := r.PathValue("host")

	if !f.updateOK {
		json.NewEncoder(w).Encode(model.CommandResult{ID: "x", OK: false, Error: f.updateError})
		return
	}
	json.NewEncoder(w).Encode(model.CommandResult{ID: "x", OK: true, Output: "updated; restarting"})

	if f.reportDelay >= 0 {
		go func() {
			time.Sleep(f.reportDelay)
			reported := req.Version
			if f.bareVersion {
				reported = model.NormalizeVersion(reported)
			}
			f.mu.Lock()
			if h, ok := f.hosts[name]; ok {
				h.Info.AgentVersion = reported
			}
			f.mu.Unlock()
		}()
	}
}

func TestRunHostUpdate(t *testing.T) {
	f, url := newFakeUpdateHub(t)
	f.addHost("web-1", true, "v0.1.0")

	code, stdout, stderr := runCLI(t, "host", "update", "web-1", "--version", "v0.3.1", "--hub", url, "--token", "secret-token")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr = %q", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "web-1") || !strings.Contains(stdout, "updated; restarting") {
		t.Errorf("stdout = %q, want it to name the host and the agent's output", stdout)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for _, tok := range f.tokensSeen {
		if tok != "Bearer secret-token" {
			t.Errorf("Authorization = %q, want %q", tok, "Bearer secret-token")
		}
	}
}

func TestRunHostUpdateAgentRefused(t *testing.T) {
	f, url := newFakeUpdateHub(t)
	f.addHost("web-1", true, "v0.1.0")
	f.updateOK = false
	f.updateError = "checksum mismatch"

	code, _, stderr := runCLI(t, "host", "update", "web-1", "--version", "v0.3.1", "--hub", url, "--token", "t")
	if code != exitError {
		t.Fatalf("exit code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "checksum mismatch") {
		t.Errorf("stderr = %q, want it to mention the agent's own error", stderr)
	}
}

func TestRunHostUpdateRequiresFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"no hub", []string{"host", "update", "web-1", "--version", "v0.3.1", "--token", "t"}},
		{"no token", []string{"host", "update", "web-1", "--version", "v0.3.1", "--hub", "http://x"}},
		{"no version", []string{"host", "update", "web-1", "--hub", "http://x", "--token", "t"}},
		{"no host", []string{"host", "update", "--version", "v0.3.1", "--hub", "http://x", "--token", "t"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, _ := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Errorf("exit code = %d, want %d", code, exitUsage)
			}
		})
	}
}

// TestRunFleetUpdate drives the whole batching and waiting loop: two online
// hosts get updated and, after a short simulated delay, report the new
// version; one offline host is never touched at all.
func TestRunFleetUpdate(t *testing.T) {
	orig := fleetPollInterval
	fleetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { fleetPollInterval = orig })

	f, url := newFakeUpdateHub(t)
	f.addHost("web-1", true, "v0.1.0")
	f.addHost("web-2", true, "v0.1.0")
	f.addHost("web-3", false, "v0.1.0") // offline: fleet update must skip it
	f.reportDelay = 20 * time.Millisecond

	code, stdout, stderr := runCLI(t, "fleet", "update", "--version", "v0.3.1", "--hub", url, "--token", "t", "--org", "acme")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr = %q, stdout = %q", code, exitOK, stderr, stdout)
	}
	if !strings.Contains(stdout, "2 online host(s) in acme") {
		t.Errorf("stdout = %q, want it to count 2 online hosts in acme", stdout)
	}
	if !strings.Contains(stdout, "web-1: updated") || !strings.Contains(stdout, "web-2: updated") {
		t.Errorf("stdout = %q, want both online hosts confirmed updated", stdout)
	}
	if strings.Contains(stdout, "web-3") {
		t.Errorf("stdout = %q, must never mention the offline host", stdout)
	}
}

// TestRunFleetUpdateSkipsSSHHosts is the case a review caught: an SSH host
// has no agent, so self_update is one of the kinds it refuses outright.
// Before this, "online" selected every online host regardless of mode, so
// a fleet with even one SSH host among its agent hosts would always report
// a failure, however many agent hosts actually confirmed the new version.
func TestRunFleetUpdateSkipsSSHHosts(t *testing.T) {
	orig := fleetPollInterval
	fleetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { fleetPollInterval = orig })

	f, url := newFakeUpdateHub(t)
	f.addHost("web-1", true, "v0.1.0")
	f.addSSHHost("web-2", true)
	f.reportDelay = 20 * time.Millisecond

	code, stdout, stderr := runCLI(t, "fleet", "update", "--version", "v0.3.1", "--hub", url, "--token", "t", "--org", "acme")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr = %q, stdout = %q", code, exitOK, stderr, stdout)
	}
	if !strings.Contains(stdout, "1 online host(s) in acme") {
		t.Errorf("stdout = %q, want it to count 1 online host in acme, excluding the SSH host", stdout)
	}
	if !strings.Contains(stdout, "web-1: updated") {
		t.Errorf("stdout = %q, want the agent host confirmed updated", stdout)
	}
	if !strings.Contains(stdout, "skipped 1 SSH host(s)") {
		t.Errorf("stdout = %q, want it to say one SSH host was skipped", stdout)
	}
	if strings.Contains(stdout, "web-2") {
		t.Errorf("stdout = %q, must never mention the SSH host by name: it was never sent an update", stdout)
	}
}

// TestRunFleetUpdateAcrossVersionPrefix is TestRunFleetUpdate with what a
// release binary actually reports: its bare version carries
// no "v", however the requested version was spelled, unlike the plain fake
// above which echoes the request back unchanged. fleet update's own
// "did it take?" poll has to look past that or it would wait out the full
// timeout on every real update and call it a failure.
func TestRunFleetUpdateAcrossVersionPrefix(t *testing.T) {
	orig := fleetPollInterval
	fleetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { fleetPollInterval = orig })

	f, url := newFakeUpdateHub(t)
	f.addHost("web-1", true, "0.1.0")
	f.reportDelay = 20 * time.Millisecond
	f.bareVersion = true

	code, stdout, stderr := runCLI(t, "fleet", "update", "--version", "v0.3.1", "--hub", url, "--token", "t")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr = %q, stdout = %q", code, exitOK, stderr, stdout)
	}
	if !strings.Contains(stdout, "web-1: updated") {
		t.Errorf("stdout = %q, want web-1 confirmed updated despite its bare reported version", stdout)
	}
}

// TestRunFleetUpdateFromAnUnreleasedAgent is an agent built off a tag: its old version does not count as the new
// one, and the release it reports afterwards does.
func TestRunFleetUpdateFromAnUnreleasedAgent(t *testing.T) {
	orig := fleetPollInterval
	fleetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { fleetPollInterval = orig })

	for _, old := range []string{"0.3.1+dirty", "0.3.1-0.20261222101500-0123456789ab"} {
		t.Run(old, func(t *testing.T) {
			f, url := newFakeUpdateHub(t)
			f.addHost("web-1", true, old)
			f.reportDelay = 20 * time.Millisecond
			f.bareVersion = true

			code, stdout, stderr := runCLI(t, "fleet", "update", "--version", "v0.3.1", "--hub", url, "--token", "t")
			if code != exitOK || !strings.Contains(stdout, "web-1: updated") {
				t.Errorf("exit %d, stdout = %q, stderr = %q, want web-1 updated", code, stdout, stderr)
			}
		})
	}
}

// TestRunFleetUpdateReportTimeout checks that a host whose agent never
// reports the new version is named as a failure and the command exits
// non-zero, rather than hanging or silently succeeding.
func TestRunFleetUpdateReportTimeout(t *testing.T) {
	origTimeout, origPoll := fleetReportTimeout, fleetPollInterval
	fleetReportTimeout = 30 * time.Millisecond
	fleetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { fleetReportTimeout, fleetPollInterval = origTimeout, origPoll })

	f, url := newFakeUpdateHub(t)
	f.addHost("web-1", true, "v0.1.0")
	f.reportDelay = time.Hour // never arrives within the shortened timeout

	code, stdout, _ := runCLI(t, "fleet", "update", "--version", "v0.3.1", "--hub", url, "--token", "t")
	if code != exitError {
		t.Fatalf("exit code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stdout, "web-1: did not report v0.3.1") {
		t.Errorf("stdout = %q, want it to name web-1 as not having reported", stdout)
	}
}

func TestRunFleetUpdateRequiresFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"no hub", []string{"fleet", "update", "--version", "v0.3.1", "--token", "t"}},
		{"no token", []string{"fleet", "update", "--version", "v0.3.1", "--hub", "http://x"}},
		{"no version", []string{"fleet", "update", "--hub", "http://x", "--token", "t"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, _ := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Errorf("exit code = %d, want %d", code, exitUsage)
			}
		})
	}
}
