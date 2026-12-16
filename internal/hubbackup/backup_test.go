package hubbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const dumpBytes = "PGDMP the custom format dump of every organization"

func isDump(argv []string) bool {
	return len(argv) > 0 && strings.Contains(strings.Join(argv, " "), "pg_dump")
}
func isCheck(argv []string) bool { return strings.Contains(strings.Join(argv, " "), "--list") }

// goodDump makes the runner write a dump and accept the check.
func goodDump(h *harness) {
	h.runner.respond = func(argv []string, out io.Writer) (string, error) {
		if isDump(argv) {
			_, _ = io.WriteString(out, dumpBytes)
		}
		return "", nil
	}
}

func writeFile(t *testing.T, name string, size int) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBackupKeyAndLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, version, want string }{
		{"a release", "v1.9.0", "machinator-hub/hub-20261214T033007Z-v1.9.0.dump.enc"},
		{"a dirty build", "1.9.0+dirty", "machinator-hub/hub-20261214T033007Z-1.9.0_dirty.dump.enc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			goodDump(h)
			h.Version = tc.version
			if err := h.Backup(context.Background()); err != nil {
				t.Fatal(err)
			}
			body := h.store.objects[tc.want]
			if body == nil {
				t.Fatalf("no object %s in %v", tc.want, h.store.keys())
			}
			sum := sha256.Sum256(body)
			var put call
			for _, c := range h.store.calls {
				if c.method == "PUT" {
					put = c
				}
			}
			if put.sha != hex.EncodeToString(sum[:]) {
				t.Errorf("x-amz-content-sha256 = %s, want the body's %x", put.sha, sum)
			}
			if got := string(h.decrypt(t, tc.want)); got != dumpBytes {
				t.Errorf("the object decrypts to %q", got)
			}
			wantLine := "hub backup: " + tc.want + " (" + itoa(len(body)) + " bytes) uploaded\n"
			if h.out.String() != wantLine {
				t.Errorf("stdout = %q, want %q", h.out.String(), wantLine)
			}
			if names := h.spoolEntries(t); len(names) != 0 {
				t.Errorf("the spool holds %v", names)
			}
			if got := h.runner.calls[1].stdin; !bytes.Equal(got, []byte(dumpBytes)) {
				t.Errorf("the check read %q, want the plain dump", got)
			}
			if strings.Contains(h.allOutput(), testSecretKey) {
				t.Error("the secret access key is in an output or an argument")
			}
		})
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestBackupFailuresLeaveNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(h *harness)
		wantErr string
	}{
		{"a dump that fails halfway", func(h *harness) {
			h.runner.respond = func(argv []string, out io.Writer) (string, error) {
				if isDump(argv) {
					_, _ = io.WriteString(out, "PGDMP half")
					return "pg_dump: error: boom", errors.New("exit status 1")
				}
				return "", nil
			}
		}, "boom"},
		{"a check that fails", func(h *harness) {
			h.runner.respond = func(argv []string, out io.Writer) (string, error) {
				if isDump(argv) {
					_, _ = io.WriteString(out, dumpBytes)
				}
				if isCheck(argv) {
					return "pg_restore: error: not a dump", errors.New("exit status 1")
				}
				return "", nil
			}
		}, "does not list"},
		{"a refused upload", func(h *harness) {
			goodDump(h)
			h.store.fail = func(m, _ string) int {
				if m == "PUT" {
					return 403
				}
				return 0
			}
		}, "AccessDenied"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			tc.setup(h)
			err := h.Backup(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
			if len(h.store.keys()) != 0 {
				t.Errorf("objects were stored: %v", h.store.keys())
			}
			if names := h.spoolEntries(t); len(names) != 0 {
				t.Errorf("the spool holds %v", names)
			}
			if strings.Contains(err.Error()+h.allOutput(), testSecretKey) {
				t.Error("the secret access key leaked")
			}
		})
	}
	t.Run("the dump fails before the store is asked anything", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.runner.respond = func([]string, io.Writer) (string, error) { return "", errors.New("exit status 1") }
		_ = h.Backup(context.Background())
		if len(h.store.calls) != 0 {
			t.Errorf("the store saw %v", h.store.calls)
		}
	})
}

func TestBackupSecondRunInTheSameSecond(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	goodDump(h)
	if err := os.MkdirAll(h.Config.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(h.Config.Dir, "hub-20261214T033007Z-v1.9.0.dump.enc.part")
	if err := os.WriteFile(part, []byte("the first run's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.Backup(context.Background()); err == nil {
		t.Fatal("the second run in one second succeeded")
	}
	if b, _ := os.ReadFile(part); string(b) != "the first run's" {
		t.Errorf("the first run's spool file was disturbed: %q", b)
	}
	if len(h.runner.calls) != 0 {
		t.Errorf("a program ran: %v", h.runner.names())
	}
}

func TestBackupFiles(t *testing.T) {
	t.Parallel()
	dumpKey := "machinator-hub/hub-20261214T033007Z-v1.9.0.dump.enc"
	t.Run("a file arrives beside the dump", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		goodDump(h)
		env := filepath.Join(t.TempDir(), ".env")
		if err := os.WriteFile(env, []byte("MACHINATOR_SECRETS_KEY=abc\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.Config.Files = env
		if err := h.Backup(context.Background()); err != nil {
			t.Fatal(err)
		}
		key := "machinator-hub/hub-20261214T033007Z-v1.9.0.file-.env.enc"
		if got := string(h.decrypt(t, key)); got != "MACHINATOR_SECRETS_KEY=abc\n" {
			t.Errorf("the file decrypts to %q", got)
		}
		if h.store.count("PUT") != 2 {
			t.Errorf("%d PUTs, want 2", h.store.count("PUT"))
		}
		if h.store.calls[0].key != dumpKey {
			t.Errorf("the first PUT is %s, want the dump", h.store.calls[0].key)
		}
		if names := h.spoolEntries(t); len(names) != 0 {
			t.Errorf("the spool holds %v", names)
		}
	})
	t.Run("an empty list sends one PUT", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		goodDump(h)
		if err := h.Backup(context.Background()); err != nil {
			t.Fatal(err)
		}
		if h.store.count("PUT") != 1 {
			t.Errorf("%d PUTs, want 1", h.store.count("PUT"))
		}
	})
	for _, tc := range []struct {
		name  string
		files func(t *testing.T) string
		pass  []byte
		want  string
	}{
		{"a missing file", func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") }, nil, "absent"},
		{"a file of 1 MiB", func(t *testing.T) string { return writeFile(t, "ok", 1<<20) }, nil, ""},
		{"a file of 1 MiB and a byte", func(t *testing.T) string { return writeFile(t, "big", 1<<20+1) }, nil, "larger"},
		{
			"a compare that fails", func(t *testing.T) string { return writeFile(t, "f", 10) },
			[]byte("other"), "does not decrypt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			goodDump(h)
			h.Config.Files = tc.files(t)
			h.comparePass = tc.pass
			err := h.Backup(context.Background())
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if len(h.runner.calls) != 0 || len(h.store.calls) != 0 {
				t.Errorf("a program ran or the store was asked: %v %v", h.runner.names(), h.store.calls)
			}
			if names := h.spoolEntries(t); len(names) != 0 {
				t.Errorf("the spool holds %v", names)
			}
		})
	}
	t.Run("a refused file PUT fails the run after the dump's PUT", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		goodDump(h)
		h.Config.Files = writeFile(t, "f", 10)
		h.store.fail = func(m, key string) int {
			if m == "PUT" && strings.Contains(key, ".file-") {
				return 403
			}
			return 0
		}
		if err := h.Backup(context.Background()); err == nil {
			t.Fatal("the run succeeded")
		}
		if _, ok := h.store.objects[dumpKey]; !ok {
			t.Error("the dump was not PUT first")
		}
	})
}

func TestPrune(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	old := testClock.Add(-40 * day).Format(stampLayout)
	recent := testClock.Add(-2 * day).Format(stampLayout)
	tests := []struct {
		name  string
		clock time.Time
		keep  string
		seed  []string
		want  []string // what the bucket holds afterwards, besides this run's own dump
	}{
		{
			"only own old objects", testClock, "744h",
			[]string{
				"machinator-hub/hub-" + old + "-v1.dump.enc", "machinator-hub/hub-" + old + "-v1.file-.env.enc",
				"machinator-hub/hub-" + recent + "-v1.dump.enc", "machinator-hub/notes.txt", "other/hub-" + old + "-v1.dump.enc",
			},
			[]string{
				"machinator-hub/hub-" + recent + "-v1.dump.enc", "machinator-hub/notes.txt",
				"other/hub-" + old + "-v1.dump.enc",
			},
		},
		{
			"a clock a year ahead never deletes what this run wrote", testClock.Add(365 * day), "744h", nil, nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			goodDump(h)
			h.Now = func() time.Time { return tc.clock }
			h.Config.Keep = tc.keep
			for _, k := range tc.seed {
				h.store.objects[k] = []byte("x")
			}
			if err := h.Backup(context.Background()); err != nil {
				t.Fatal(err)
			}
			own := "machinator-hub/hub-" + tc.clock.Format(stampLayout) + "-v1.9.0.dump.enc"
			want := append([]string{own}, tc.want...)
			got := h.store.keys()
			if strings.Join(sorted(got), ",") != strings.Join(sorted(want), ",") {
				t.Errorf("bucket holds\n%v\nwant\n%v", got, want)
			}
		})
	}
	t.Run("a refused delete does not fail the run", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		goodDump(h)
		k := "machinator-hub/hub-" + old + "-v1.dump.enc"
		h.store.objects[k] = []byte("x")
		h.store.fail = func(m, _ string) int {
			if m == "DELETE" {
				return 403
			}
			return 0
		}
		if err := h.Backup(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(h.errw.String(), "hub backup: could not prune "+k) {
			t.Errorf("stderr = %q", h.errw.String())
		}
	})
	t.Run("a failed listing fails the run after the PUT", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		goodDump(h)
		h.store.fail = func(m, key string) int {
			if m == "GET" && key == "" {
				return 403
			}
			return 0
		}
		if err := h.Backup(context.Background()); err == nil {
			t.Fatal("the run succeeded")
		}
		if h.store.count("PUT") != 1 {
			t.Errorf("%d PUTs, want 1", h.store.count("PUT"))
		}
	})
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
