package agent

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
	"github.com/blagojsk/machinator/internal/update"
)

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
