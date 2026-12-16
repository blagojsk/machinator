package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
	"github.com/blagojsk/machinator/internal/update"
)

// releaseServer answers GET /api/agent/release/{version}/{arch} with data,
// setting model.ReleaseSHA256Header to sha256hex -- or, when sha256hex is
// "", to something wrong on purpose, so a test can drive the checksum
// mismatch path without corrupting the body itself.
func releaseServer(mux *http.ServeMux, data []byte, sha256hex string) {
	mux.HandleFunc("/api/agent/release/", func(w http.ResponseWriter, r *http.Request) {
		if sha256hex != "" {
			w.Header().Set(model.ReleaseSHA256Header, sha256hex)
		} else {
			w.Header().Set(model.ReleaseSHA256Header, "0000000000000000000000000000000000000000000000000000000000000000")
		}
		w.Write(data)
	})
}

// selfUpdateHub builds the report/commands/results endpoints every
// self-update test needs, with the self_update command delivered on the
// first report and nothing after. It returns the mux so the caller adds the
// release endpoint, and channels for the posted result and for every report
// call.
func selfUpdateHub(t *testing.T, cmd model.Command) (mux *http.ServeMux, results chan model.CommandResult, reportOK *bool) {
	t.Helper()
	var reportCalls int32
	ok := true
	mux = http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reportCalls++
		if reportCalls == 1 {
			writeJSON(w, commandsResponse{Commands: []model.Command{cmd}})
			return
		}
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	results = make(chan model.CommandResult, 1)
	mux.HandleFunc("/api/agent/results", func(w http.ResponseWriter, r *http.Request) {
		var res model.CommandResult
		json.NewDecoder(r.Body).Decode(&res)
		select {
		case results <- res:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux, results, &ok
}

func TestRun_SelfUpdateSuccess(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}

	newData := []byte("new binary contents")
	sum := update.SHA256Hex(newData)
	cmd := model.Command{ID: "cmd-update", Kind: model.SelfUpdate, Target: "v0.3.1", IssuedAt: time.Now()}

	mux, results, _ := selfUpdateHub(t, cmd)
	releaseServer(mux, newData, sum)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.ExePath = exe
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, Collectors{Host: host}) }()

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}
	if !res.OK {
		t.Fatalf("result = %+v, want ok", res)
	}

	// The swap already happened; Run has nothing left to do and returns on
	// its own, without the test cancelling anything.
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after a successful self-update")
	}

	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read exe: %v", err)
	}
	if string(got) != "new binary contents" {
		t.Errorf("exe content = %q, want the downloaded binary", got)
	}
	prev, err := os.ReadFile(exe + ".prev")
	if err != nil {
		t.Fatalf("read .prev: %v", err)
	}
	if string(prev) != "old binary" {
		t.Errorf(".prev content = %q, want the original binary", prev)
	}
	if _, _, err := update.ReadMarker(update.PathsFor(exe).Marker); err != nil {
		t.Fatalf("ReadMarker: %v", err)
	}
}

func TestRun_SelfUpdateChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}

	cmd := model.Command{ID: "cmd-bad-update", Kind: model.SelfUpdate, Target: "v0.3.1", IssuedAt: time.Now()}
	mux, results, _ := selfUpdateHub(t, cmd)
	// releaseServer is handed no matching checksum, so the SHA-256 header
	// never agrees with the body -- exactly what a corrupted download from
	// the hub would look like.
	releaseServer(mux, []byte("new binary contents"), "")
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.ExePath = exe
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cancel, done := startAgent(cfg, Collectors{Host: host})
	defer stopAgent(t, cancel, done)

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}
	if res.OK {
		t.Error("result OK = true, want false for a checksum mismatch")
	}

	// Nothing on disk changed: the binary is exactly what it was.
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read exe: %v", err)
	}
	if string(got) != "old binary" {
		t.Errorf("exe content = %q, want the original, untouched", got)
	}
}

func TestRun_SelfUpdateNotConfigured(t *testing.T) {
	cmd := model.Command{ID: "cmd-noexe", Kind: model.SelfUpdate, Target: "v0.3.1", IssuedAt: time.Now()}
	mux, results, _ := selfUpdateHub(t, cmd)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// ExePath is left empty: self-update has nothing to swap.
	cfg := testConfig(srv.URL)
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cancel, done := startAgent(cfg, Collectors{Host: host})
	defer stopAgent(t, cancel, done)

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}
	if res.OK {
		t.Error("result OK = true, want false when no ExePath is configured")
	}
	if !strings.Contains(res.Error, "not configured") {
		t.Errorf("error = %q, want it to mention that self-update is not configured", res.Error)
	}
}

func TestRun_SelfUpdateInvalidVersion(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	cmd := model.Command{ID: "cmd-badver", Kind: model.SelfUpdate, Target: "not-a-version", IssuedAt: time.Now()}
	mux, results, _ := selfUpdateHub(t, cmd)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.ExePath = exe
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cancel, done := startAgent(cfg, Collectors{Host: host})
	defer stopAgent(t, cancel, done)

	var res model.CommandResult
	select {
	case res = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("result was not posted")
	}
	if res.OK {
		t.Error("result OK = true, want false for an invalid version")
	}
}

// TestRun_UpdateMarkerRollback drives the startup side of self-update: a
// marker left beside the binary, and a hub that never lets a report
// succeed. Run must restore the previous binary and return an error once
// updateGraceTimeout (shortened by useFastTimings) elapses.
func TestRun_UpdateMarkerRollback(t *testing.T) {
	useFastTimings(t)

	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("bad new binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	if err := os.WriteFile(exe+".prev", []byte("good old binary"), 0o755); err != nil {
		t.Fatalf("write .prev: %v", err)
	}
	if err := update.WriteMarker(update.PathsFor(exe).Marker, update.Marker{OldVersion: "v0.1.0", At: time.Now()}); err != nil {
		t.Fatalf("WriteMarker: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusInternalServerError) // never succeeds
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.ExePath = exe
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, Collectors{Host: host}) }()

	select {
	case err := <-done:
		if err == nil {
			t.Error("Run returned nil, want an error describing the rollback")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not roll back and return within the grace period")
	}

	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read exe: %v", err)
	}
	if string(got) != "good old binary" {
		t.Errorf("exe content after rollback = %q, want the restored binary", got)
	}
	if _, ok, _ := update.ReadMarker(update.PathsFor(exe).Marker); ok {
		t.Error("marker still present after rollback")
	}
}

// TestRun_UpdateMarkerConfirmedHealthy checks the other half: a marker
// present, and a hub that accepts the very first report. The marker must be
// gone, and Run keeps running rather than exiting.
func TestRun_UpdateMarkerConfirmedHealthy(t *testing.T) {
	useFastTimings(t)

	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("new binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	if err := update.WriteMarker(update.PathsFor(exe).Marker, update.Marker{OldVersion: "v0.1.0", At: time.Now()}); err != nil {
		t.Fatalf("WriteMarker: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/report", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		writeJSON(w, commandsResponse{Commands: []model.Command{}})
	})
	mux.HandleFunc("/api/agent/commands", blockUntilCancelled)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.ExePath = exe
	host := fakeHost{info: model.HostInfo{Hostname: "box1"}}
	cancel, done := startAgent(cfg, Collectors{Host: host})

	// Give the reporter and the watchdog time to meet: the first report
	// succeeds well within the shortened grace period.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok, _ := update.ReadMarker(update.PathsFor(exe).Marker); !ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok, _ := update.ReadMarker(update.PathsFor(exe).Marker); ok {
		t.Error("marker still present after a successful report")
	}
	stopAgent(t, cancel, done)
}

// TestFetchReleaseRejectsMissingHeader checks that a hub answering with no
// checksum header at all is treated as a failure, not as an unverified
// download: fetchRelease's whole point is that the agent never writes bytes
// it has not checked.
func TestFetchReleaseRejectsMissingHeader(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/release/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("some bytes"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	hub := &hubClient{
		http:   http.DefaultClient,
		base:   srv.URL,
		token:  "t",
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if _, _, err := hub.fetchRelease(context.Background(), "v0.3.1", runtime.GOARCH); err == nil {
		t.Error("fetchRelease succeeded with no checksum header, want an error")
	}
}
