package update

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// newExe writes a fake binary at dir/machinator with content and returns its
// path, standing in for the running binary a real Apply would touch.
func newExe(t *testing.T, dir, content string) string {
	t.Helper()
	exe := filepath.Join(dir, "machinator")
	if err := os.WriteFile(exe, []byte(content), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	return exe
}

func TestApplySwapsAndMarks(t *testing.T) {
	dir := t.TempDir()
	exe := newExe(t, dir, "old binary")
	paths := PathsFor(exe)

	newData := []byte("new binary")
	sum := SHA256Hex(newData)
	before := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	if err := Apply(paths, newData, sum, "v0.1.0", before); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	got, err := os.ReadFile(paths.Exe)
	if err != nil {
		t.Fatalf("read exe: %v", err)
	}
	if string(got) != "new binary" {
		t.Errorf("exe content = %q, want %q", got, "new binary")
	}
	prev, err := os.ReadFile(paths.Prev)
	if err != nil {
		t.Fatalf("read prev: %v", err)
	}
	if string(prev) != "old binary" {
		t.Errorf("prev content = %q, want %q", prev, "old binary")
	}
	if _, err := os.Stat(paths.New); !os.IsNotExist(err) {
		t.Errorf(".new left behind: %v", err)
	}

	m, ok, err := ReadMarker(paths.Marker)
	if err != nil || !ok {
		t.Fatalf("ReadMarker: ok=%v err=%v", ok, err)
	}
	if m.OldVersion != "v0.1.0" || !m.At.Equal(before) {
		t.Errorf("marker = %+v, want old_version v0.1.0 at %v", m, before)
	}

	// The mode is carried over from the binary Apply replaced.
	info, err := os.Stat(paths.Exe)
	if err != nil {
		t.Fatalf("stat exe: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want 0755", info.Mode().Perm())
	}
}

func TestApplyRejectsBadChecksum(t *testing.T) {
	dir := t.TempDir()
	exe := newExe(t, dir, "old binary")
	paths := PathsFor(exe)

	err := Apply(paths, []byte("new binary"), "0000000000000000000000000000000000000000000000000000000000000000", "v0.1.0", time.Now())
	if err == nil {
		t.Fatal("Apply succeeded with a bad checksum, want an error")
	}

	// Nothing was touched: the binary is exactly what it was, and no marker
	// or leftover .new exists.
	got, rerr := os.ReadFile(exe)
	if rerr != nil || string(got) != "old binary" {
		t.Errorf("exe content = %q (err %v), want the original untouched", got, rerr)
	}
	if _, err := os.Stat(paths.New); !os.IsNotExist(err) {
		t.Errorf(".new was left behind after a rejected checksum")
	}
	if _, ok, _ := ReadMarker(paths.Marker); ok {
		t.Error("a marker was written despite the checksum failing")
	}
}

// TestApplyRestoresExeOnMarkerWriteFailure covers the window after both
// renames have already succeeded: paths.Exe is the new binary, and only the
// marker write is left. Forcing that write to fail -- here, by making
// paths.Marker a directory so os.WriteFile refuses it -- must leave Apply's
// caller with the same guarantee a failed second rename gives: the original
// binary back in place, not the new one running with nothing to catch it.
func TestApplyRestoresExeOnMarkerWriteFailure(t *testing.T) {
	dir := t.TempDir()
	exe := newExe(t, dir, "old binary")
	paths := PathsFor(exe)
	if err := os.Mkdir(paths.Marker, 0o755); err != nil {
		t.Fatalf("mkdir marker: %v", err)
	}

	newData := []byte("new binary")
	err := Apply(paths, newData, SHA256Hex(newData), "v0.1.0", time.Now())
	if err == nil {
		t.Fatal("Apply succeeded despite an unwritable marker path, want an error")
	}

	got, rerr := os.ReadFile(exe)
	if rerr != nil || string(got) != "old binary" {
		t.Errorf("exe content = %q (err %v), want the original restored", got, rerr)
	}
	if _, err := os.Stat(paths.Prev); !os.IsNotExist(err) {
		t.Error(".prev still present after Apply restored it")
	}
}

func TestRollbackRestoresPrev(t *testing.T) {
	dir := t.TempDir()
	exe := newExe(t, dir, "old binary")
	paths := PathsFor(exe)
	newData := []byte("bad new binary")
	if err := Apply(paths, newData, SHA256Hex(newData), "v0.1.0", time.Now()); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if err := Rollback(paths); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read exe: %v", err)
	}
	if string(got) != "old binary" {
		t.Errorf("exe content after rollback = %q, want the original", got)
	}
	if _, ok, _ := ReadMarker(paths.Marker); ok {
		t.Error("marker still present after rollback")
	}
	if _, err := os.Stat(paths.Prev); !os.IsNotExist(err) {
		t.Error(".prev still present after rollback")
	}

	// A second rollback, with nothing left to restore, is not an error.
	if err := Rollback(paths); err != nil {
		t.Errorf("second Rollback: %v, want nil", err)
	}
}

func TestMarkerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "update.pending")

	if _, ok, err := ReadMarker(path); ok || err != nil {
		t.Fatalf("ReadMarker on a missing file: ok=%v err=%v, want ok=false err=nil", ok, err)
	}

	want := Marker{OldVersion: "v0.2.0", Failures: 2, At: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)}
	if err := WriteMarker(path, want); err != nil {
		t.Fatalf("WriteMarker: %v", err)
	}
	got, ok, err := ReadMarker(path)
	if err != nil || !ok {
		t.Fatalf("ReadMarker: ok=%v err=%v", ok, err)
	}
	if got.OldVersion != want.OldVersion || got.Failures != want.Failures || !got.At.Equal(want.At) {
		t.Errorf("ReadMarker = %+v, want %+v", got, want)
	}

	if err := RemoveMarker(path); err != nil {
		t.Fatalf("RemoveMarker: %v", err)
	}
	if _, ok, _ := ReadMarker(path); ok {
		t.Error("marker still present after RemoveMarker")
	}
	// Removing an already-absent marker is not an error.
	if err := RemoveMarker(path); err != nil {
		t.Errorf("RemoveMarker on an absent marker: %v, want nil", err)
	}
}
