package sshmode

import (
	"errors"
	"io"
	"io/fs"
	"slices"
	"sync"
	"testing"
	"testing/fstest"
)

// buildFixture returns the files and links a small remote /proc-shaped
// snapshot would gather: two pid directories, one of them ("1234") with an
// fd directory that exists only because of the symlinks under it.
func buildFixture() (map[string][]byte, map[string]string) {
	files := map[string][]byte{
		"stat":         []byte("cpu 10 20 30 40 0 0 0 0\n"),
		"meminfo":      []byte("MemTotal: 1024 kB\n"),
		"os-release":   []byte("PRETTY_NAME=\"Test Linux\"\n"),
		"passwd":       []byte("root:x:0:0:root:/root:/bin/sh\n"),
		"1234/stat":    []byte("1234 (worker) S 1 1234 1234 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 5000\n"),
		"1234/status":  []byte("VmRSS:\t1024 kB\nUid:\t0\t0\t0\t0\n"),
		"1234/cmdline": []byte("worker\x00--flag\x00"),
		"5678/stat":    []byte("5678 (idle) S 1 5678 5678 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 6000\n"),
	}
	links := map[string]string{
		"1234/fd/0": "/dev/null",
		"1234/fd/3": "socket:[12345]",
	}
	return files, links
}

func TestMemFSReadFile(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	tests := []struct {
		name    string
		path    string
		want    []byte
		wantErr error
	}{
		{name: "present file", path: "meminfo", want: files["meminfo"]},
		{name: "absent file", path: "nonexistent", wantErr: fs.ErrNotExist},
		{name: "invalid name", path: "/meminfo", wantErr: fs.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fsys.ReadFile(tt.path)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ReadFile(%q) error = %v, want errors.Is(_, %v)", tt.path, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReadFile(%q) unexpected error: %v", tt.path, err)
			}
			if string(got) != string(tt.want) {
				t.Fatalf("ReadFile(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestMemFSReadDirRoot(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	entries, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatalf(`ReadDir(".") error: %v`, err)
	}
	want := []struct {
		name  string
		isDir bool
	}{
		{"1234", true},
		{"5678", true},
		{"meminfo", false},
		{"os-release", false},
		{"passwd", false},
		{"stat", false},
	}
	if len(entries) != len(want) {
		t.Fatalf(`ReadDir(".") returned %d entries, want %d: %v`, len(entries), len(want), entries)
	}
	for i, w := range want {
		if entries[i].Name() != w.name || entries[i].IsDir() != w.isDir {
			t.Errorf("entries[%d] = %q IsDir=%v, want %q IsDir=%v", i, entries[i].Name(), entries[i].IsDir(), w.name, w.isDir)
		}
	}
}

func TestMemFSReadDirFromLinkOnly(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	entries, err := fsys.ReadDir("1234/fd")
	if err != nil {
		t.Fatalf(`ReadDir("1234/fd") error: %v`, err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
		if e.IsDir() {
			t.Errorf("entry %q reported as a directory, want a symlink", e.Name())
		}
	}
	want := []string{"0", "3"}
	if !slices.Equal(names, want) {
		t.Fatalf(`ReadDir("1234/fd") names = %v, want %v`, names, want)
	}
}

func TestMemFSReadLink(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	target, err := fsys.ReadLink("1234/fd/3")
	if err != nil {
		t.Fatalf(`ReadLink("1234/fd/3") error: %v`, err)
	}
	if target != "socket:[12345]" {
		t.Fatalf(`ReadLink("1234/fd/3") = %q, want %q`, target, "socket:[12345]")
	}

	if _, err := fsys.ReadLink("stat"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf(`ReadLink("stat") error = %v, want errors.Is(_, fs.ErrInvalid)`, err)
	}
}

func TestMemFSOpenIndependentReaders(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	f, err := fsys.Open("meminfo")
	if err != nil {
		t.Fatalf(`Open("meminfo") error: %v`, err)
	}
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != string(files["meminfo"]) {
		t.Fatalf("ReadAll = %q, want %q", got, files["meminfo"])
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Two concurrent Opens of the same path must read independently: a
	// shared offset across them would be a bug, and this is what makes
	// the check worth running under -race.
	var wg sync.WaitGroup
	results := make([][]byte, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rf, err := fsys.Open("meminfo")
			if err != nil {
				t.Errorf(`Open("meminfo") error: %v`, err)
				return
			}
			defer rf.Close()
			data, err := io.ReadAll(rf)
			if err != nil {
				t.Errorf("ReadAll: %v", err)
				return
			}
			results[i] = data
		}(i)
	}
	wg.Wait()
	for i, got := range results {
		if string(got) != string(files["meminfo"]) {
			t.Errorf("goroutine %d read %q, want %q", i, got, files["meminfo"])
		}
	}
}

func TestMemFSStat(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	tests := []struct {
		name     string
		path     string
		wantSize int64
		wantMode fs.FileMode
		wantDir  bool
	}{
		{name: "file", path: "meminfo", wantSize: int64(len(files["meminfo"])), wantMode: 0, wantDir: false},
		{name: "directory", path: "1234", wantSize: 0, wantMode: fs.ModeDir, wantDir: true},
		{name: "link", path: "1234/fd/3", wantSize: 0, wantMode: fs.ModeSymlink, wantDir: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := fsys.Stat(tt.path)
			if err != nil {
				t.Fatalf("Stat(%q) error: %v", tt.path, err)
			}
			if info.Size() != tt.wantSize {
				t.Errorf("Size() = %d, want %d", info.Size(), tt.wantSize)
			}
			if info.Mode() != tt.wantMode {
				t.Errorf("Mode() = %v, want %v", info.Mode(), tt.wantMode)
			}
			if info.IsDir() != tt.wantDir {
				t.Errorf("IsDir() = %v, want %v", info.IsDir(), tt.wantDir)
			}

			// Lstat is documented to report exactly what Stat does, since
			// every link here names something outside this filesystem.
			linfo, err := fsys.Lstat(tt.path)
			if err != nil {
				t.Fatalf("Lstat(%q) error: %v", tt.path, err)
			}
			if linfo.Size() != info.Size() || linfo.Mode() != info.Mode() || linfo.IsDir() != info.IsDir() {
				t.Errorf("Lstat(%q) = %v/%v/%v, want the same as Stat: %v/%v/%v",
					tt.path, linfo.Size(), linfo.Mode(), linfo.IsDir(), info.Size(), info.Mode(), info.IsDir())
			}
		})
	}
}

func TestMemFSEmpty(t *testing.T) {
	fsys := newMemFS(nil, nil)

	entries, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatalf(`ReadDir(".") error: %v`, err)
	}
	if len(entries) != 0 {
		t.Fatalf(`ReadDir(".") = %v, want no entries`, entries)
	}

	info, err := fsys.Stat(".")
	if err != nil {
		t.Fatalf(`Stat(".") error: %v`, err)
	}
	if !info.IsDir() {
		t.Fatalf(`Stat(".").IsDir() = false, want true`)
	}
}

// TestMemFSThroughIOFSHelpers drives memFS through the generic io/fs
// functions rather than its own methods, since that is how the /proc parsers
// in internal/collect actually reach it.
func TestMemFSThroughIOFSHelpers(t *testing.T) {
	files, links := buildFixture()
	fsys := newMemFS(files, links)

	data, err := fs.ReadFile(fsys, "meminfo")
	if err != nil || string(data) != string(files["meminfo"]) {
		t.Fatalf("fs.ReadFile = %q, %v, want %q, nil", data, err, files["meminfo"])
	}

	entries, err := fs.ReadDir(fsys, "1234")
	if err != nil {
		t.Fatalf("fs.ReadDir error: %v", err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	want := []string{"cmdline", "fd", "stat", "status"}
	if !slices.Equal(names, want) {
		t.Fatalf(`fs.ReadDir("1234") names = %v, want %v`, names, want)
	}

	target, err := fs.ReadLink(fsys, "1234/fd/3")
	if err != nil || target != "socket:[12345]" {
		t.Fatalf("fs.ReadLink = %q, %v, want %q, nil", target, err, "socket:[12345]")
	}

	info, err := fs.Stat(fsys, "1234/fd")
	if err != nil || !info.IsDir() {
		t.Fatalf(`fs.Stat("1234/fd") = %v, %v, want a directory`, info, err)
	}
}

// TestMemFSAgainstFSTest runs the standard library's own filesystem
// consistency check. fstest.TestFS opens every entry it finds through
// ReadDir, including symlinks, and expects Open to follow them -- which this
// filesystem deliberately never does -- so this fixture carries only regular
// files, not the links used elsewhere in this file.
func TestMemFSAgainstFSTest(t *testing.T) {
	files := map[string][]byte{
		"stat":         []byte("cpu 10 20 30 40 0 0 0 0\n"),
		"meminfo":      []byte("MemTotal: 1024 kB\n"),
		"1234/stat":    []byte("1234 (worker) S 1 1234 1234 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 5000\n"),
		"1234/status":  []byte("VmRSS:\t1024 kB\n"),
		"1234/cmdline": []byte("worker\x00--flag\x00"),
	}
	fsys := newMemFS(files, nil)

	if err := fstest.TestFS(fsys, "stat", "meminfo", "1234/stat", "1234/status", "1234/cmdline"); err != nil {
		t.Fatal(err)
	}
}
