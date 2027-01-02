package cli

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/update"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestInContainer(t *testing.T) {
	t.Run("env var set", func(t *testing.T) {
		t.Setenv("MACHINATOR_IN_CONTAINER", "1")
		if !inContainer() {
			t.Error("inContainer() = false, want true with MACHINATOR_IN_CONTAINER=1")
		}
	})
	t.Run("neither signal present", func(t *testing.T) {
		t.Setenv("MACHINATOR_IN_CONTAINER", "")
		// /.dockerenv is not something a test can fake portably, but on any
		// machine this test itself runs on outside a container, its absence
		// is exactly the case this asserts.
		if _, err := os.Stat("/.dockerenv"); err == nil {
			t.Skip("this machine has /.dockerenv; inContainer() would report true correctly")
		}
		if inContainer() {
			t.Error("inContainer() = true, want false with no signal present")
		}
	})
}

func TestCheckHubUpdateMarkerNoMarker(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}

	hadMarker, err := checkHubUpdateMarker(exe, discardLogger())
	if err != nil {
		t.Fatalf("checkHubUpdateMarker: %v", err)
	}
	if hadMarker {
		t.Error("hadMarker = true, want false with no marker file")
	}
}

func TestCheckHubUpdateMarkerCountsFailures(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("new binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	if err := os.WriteFile(exe+".prev", []byte("old binary"), 0o755); err != nil {
		t.Fatalf("write .prev: %v", err)
	}
	paths := update.PathsFor(exe)
	if err := update.WriteMarker(paths.Marker, update.Marker{OldVersion: "v0.1.0", At: time.Now()}); err != nil {
		t.Fatalf("WriteMarker: %v", err)
	}

	// Attempts 1 through hubUpdateMaxFailures proceed: the marker survives
	// with an incremented count, and exe is left alone.
	for i := 1; i <= hubUpdateMaxFailures; i++ {
		hadMarker, err := checkHubUpdateMarker(exe, discardLogger())
		if err != nil {
			t.Fatalf("attempt %d: checkHubUpdateMarker: %v", i, err)
		}
		if !hadMarker {
			t.Fatalf("attempt %d: hadMarker = false, want true", i)
		}
		m, ok, rerr := update.ReadMarker(paths.Marker)
		if rerr != nil || !ok {
			t.Fatalf("attempt %d: ReadMarker: ok=%v err=%v", i, ok, rerr)
		}
		if m.Failures != i {
			t.Errorf("attempt %d: failures = %d, want %d", i, m.Failures, i)
		}
	}
	if got, err := os.ReadFile(exe); err != nil || string(got) != "new binary" {
		t.Errorf("exe = %q (err %v), want it untouched through %d tolerated attempts", got, err, hubUpdateMaxFailures)
	}

	// One more attempt is the one past the limit: Rollback runs and this
	// call reports an error.
	hadMarker, err := checkHubUpdateMarker(exe, discardLogger())
	if err == nil {
		t.Fatal("checkHubUpdateMarker succeeded past the failure limit, want an error")
	}
	if !hadMarker {
		t.Error("hadMarker = false on the rollback attempt, want true")
	}
	got, rerr := os.ReadFile(exe)
	if rerr != nil || string(got) != "old binary" {
		t.Errorf("exe after rollback = %q (err %v), want the restored binary", got, rerr)
	}
	if _, ok, _ := update.ReadMarker(paths.Marker); ok {
		t.Error("marker still present after rollback")
	}
}

func TestWatchHubUpdateHealthNoMarkerIsANoOp(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	// No marker, no *store.Store or *hub.Service needed: watchHubUpdateHealth
	// returns as soon as ReadMarker reports nothing to watch, before it ever
	// touches either.
	watchHubUpdateHealth(ctx, nil, nil, exe, discardLogger())
}

func TestRunHubUpdateInContainerPrintsComposeCommands(t *testing.T) {
	t.Setenv("MACHINATOR_IN_CONTAINER", "1")
	code, stdout, stderr := runCLI(t, "hub", "update")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr = %q", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "docker compose") {
		t.Errorf("stdout = %q, want it to print the compose commands", stdout)
	}
}

func TestRunHubUpdateInContainerWithVersionPinsIt(t *testing.T) {
	t.Setenv("MACHINATOR_IN_CONTAINER", "1")
	code, stdout, stderr := runCLI(t, "hub", "update", "--version", "v0.3.1")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr = %q", code, exitOK, stderr)
	}
	if strings.Count(stdout, "MACHINATOR_VERSION=0.3.1 ") != 2 {
		t.Errorf("stdout = %q, want the image's tag, which has no v, in both commands", stdout)
	}
}

// TestRunHubUpdateInContainerRejectsInvalidVersion is what would let an
// operator copy-paste something other than a version into their own shell:
// --version is checked before the container branch ever prints it into the
// compose command it suggests, so a value shaped like shell syntax is
// refused rather than echoed back.
func TestRunHubUpdateInContainerRejectsInvalidVersion(t *testing.T) {
	t.Setenv("MACHINATOR_IN_CONTAINER", "1")
	code, stdout, stderr := runCLI(t, "hub", "update", "--version", "v0.3.1; rm -rf /")
	if code != exitError {
		t.Fatalf("exit code = %d, want %d; stdout = %q", code, exitError, stdout)
	}
	if strings.Contains(stdout, "rm -rf") {
		t.Errorf("stdout = %q, the invalid version reached the printed command", stdout)
	}
	if !strings.Contains(stderr, "not a valid version") {
		t.Errorf("stderr = %q, want it to name the invalid version", stderr)
	}
}
