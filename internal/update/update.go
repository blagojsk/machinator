// Package update is the file-swap half of self-update, shared by the agent
// and by `mach hub update`: given a new binary's bytes and its expected
// SHA-256, write it beside the one currently running, keep the old one, swap
// the two atomically, and leave a marker recording what to do if the swap
// turns out to have been a mistake.
//
// Nothing here decides where the bytes come from -- that is the agent's own
// hub client, or the CLI's GitHub client -- and nothing here decides when a
// swap was a mistake, either; ReadMarker and the Rollback it names are for
// whoever starts next to answer that on its own terms, a report that never
// arrives or a process that never stays up.
package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Paths bundles the paths beside one binary that a self-update touches, all
// derived from the binary's own path so nothing here has to be told about a
// directory separately.
type Paths struct {
	Exe    string // the running binary itself, from os.Executable()
	New    string // Exe + ".new": written and verified before Exe is touched
	Prev   string // Exe + ".prev": Exe's previous content, kept for Rollback
	Marker string // Exe's directory + "update.pending": present exactly while a swap has not yet been confirmed healthy
}

// markerName is fixed rather than derived from Exe's own name: the file next
// to `machinator` is `update.pending`, not `machinator.update.pending`, so
// it reads the same beside every binary this package ever updates.
const markerName = "update.pending"

// PathsFor derives every path an update to exe touches.
func PathsFor(exe string) Paths {
	return Paths{
		Exe:    exe,
		New:    exe + ".new",
		Prev:   exe + ".prev",
		Marker: filepath.Join(filepath.Dir(exe), markerName),
	}
}

// Marker is the small JSON file Apply leaves beside a binary it just
// replaced. Whoever starts next reads it to decide whether this start is a
// post-update one that still has to prove itself.
type Marker struct {
	// OldVersion is what was running before the swap: the version a healthy
	// start's log line and event name it moved on from. Rollback restores
	// Prev's actual bytes; this string is never used to reconstruct them.
	OldVersion string `json:"old_version"`
	// Failures counts starts since the swap that did not confirm healthy.
	// The agent never needs more than one -- a single failed report is
	// enough to roll back -- but the hub's own process can exit for reasons
	// a single start can't tell apart from a bad update, so it gets a few
	// tries before Rollback.
	Failures int       `json:"failures,omitempty"`
	At       time.Time `json:"at"`
}

// ErrChecksumMismatch is returned by Apply when data's SHA-256 does not
// match the checksum it was asked to verify against.
var ErrChecksumMismatch = errors.New("update: checksum mismatch")

// Apply verifies data against wantSHA256Hex, writes it to paths.New, moves
// the binary currently at paths.Exe to paths.Prev, puts the new one in its
// place, and writes a Marker naming oldVersion.
//
// All of it or none, as far as paths.Exe is concerned: the checksum is
// checked before anything is written, and paths.New is written and
// completed before the first rename touches paths.Exe at all, so a failure
// up to that point leaves paths.Exe exactly as it was. A failure on the
// second rename -- paths.New into paths.Exe's place -- or on the marker
// write just after it is the one window that cannot be made atomic on every
// filesystem; either failure puts paths.Prev back before Apply returns, so
// the caller is left with the binary it started with rather than with
// neither, and never with the new one running unmarked.
func Apply(paths Paths, data []byte, wantSHA256Hex, oldVersion string, now time.Time) error {
	if got := SHA256Hex(data); got != wantSHA256Hex {
		return fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, got, wantSHA256Hex)
	}

	mode := os.FileMode(0o755)
	if info, err := os.Stat(paths.Exe); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.WriteFile(paths.New, data, mode); err != nil {
		return fmt.Errorf("update: write %s: %w", paths.New, err)
	}

	if err := os.Rename(paths.Exe, paths.Prev); err != nil {
		_ = os.Remove(paths.New)
		return fmt.Errorf("update: move %s aside: %w", paths.Exe, err)
	}
	if err := os.Rename(paths.New, paths.Exe); err != nil {
		_ = os.Rename(paths.Prev, paths.Exe) // best effort: leave the host with the binary it had, not with neither
		return fmt.Errorf("update: move %s into place: %w", paths.Exe, err)
	}

	if err := WriteMarker(paths.Marker, Marker{OldVersion: oldVersion, At: now}); err != nil {
		// The swap above already succeeded: paths.Exe is the new binary and
		// paths.Prev still holds the old one. Left as it is, the process
		// would report this as a failed update yet keep running -- and
		// restart, later, straight into the new binary with no marker to
		// catch a bad one. Restoring paths.Prev here, the same best-effort
		// way the second rename's own failure does above, is what keeps a
		// reported failure and what actually happens next in agreement.
		_ = os.Rename(paths.Prev, paths.Exe)
		return fmt.Errorf("update: write marker: %w", err)
	}
	return nil
}

// Rollback restores paths.Prev over paths.Exe and removes the marker and any
// leftover paths.New, for a swap a caller has decided was a mistake. A
// missing Prev is not an error: nothing to roll back to means nothing left
// to do, which is what a second Rollback call sees.
func Rollback(paths Paths) error {
	if _, err := os.Stat(paths.Prev); err == nil {
		if err := os.Rename(paths.Prev, paths.Exe); err != nil {
			return fmt.Errorf("update: restore %s: %w", paths.Exe, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update: stat %s: %w", paths.Prev, err)
	}
	_ = os.Remove(paths.New)
	return RemoveMarker(paths.Marker)
}

// ReadMarker reads the marker at path. A missing marker is not an error: it
// reports false, which is what an ordinary start with no update in flight
// looks like.
func ReadMarker(path string) (Marker, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Marker{}, false, nil
		}
		return Marker{}, false, fmt.Errorf("update: read marker: %w", err)
	}
	var m Marker
	if err := json.Unmarshal(data, &m); err != nil {
		return Marker{}, false, fmt.Errorf("update: parse marker: %w", err)
	}
	return m, true, nil
}

// WriteMarker writes m to path, replacing whatever was there.
func WriteMarker(path string, m Marker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("update: encode marker: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("update: write marker: %w", err)
	}
	return nil
}

// RemoveMarker deletes the marker at path. A marker that is already gone is
// not an error: confirming health twice must be as harmless as confirming it
// once.
func RemoveMarker(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update: remove marker: %w", err)
	}
	return nil
}

// SHA256Hex is the hex SHA-256 of data, the form both a checksums.txt line
// and model.ReleaseSHA256Header carry it in.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
