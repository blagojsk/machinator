package hubbackup

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

const pass = "test-passphrase-not-a-secret"

func dumpKeyAt(stamp string) string { return "machinator-hub/hub-" + stamp + "-v1.9.0.dump.enc" }

func TestRestore(t *testing.T) {
	t.Parallel()
	older, middle, newest := dumpKeyAt("20261212T033007Z"), dumpKeyAt("20261213T033007Z"), dumpKeyAt("20261214T033007Z")
	seed := func(h *harness) {
		h.store.put(t, older, pass, []byte("PGDMP older"))
		h.store.put(t, middle, pass, []byte("PGDMP middle"))
		h.store.put(t, newest, pass, []byte("PGDMP newest"))
		h.store.put(t, "machinator-hub/hub-20261214T033007Z-v1.9.0.file-.env.enc", pass, []byte("A=1\n"))
		h.store.put(t, "machinator-hub/hub-20261213T033007Z-v1.9.0.file-.env.enc", pass, []byte("A=0\n"))
		h.store.calls = nil
	}
	tests := []struct {
		name        string
		key, file   string
		pass        string
		prep        func(h *harness)
		wantOut     string
		wantStderr  string
		wantErr     string
		wantNoCalls bool
	}{
		{name: "the newest of three", wantOut: "PGDMP newest", wantStderr: newest},
		{name: "a named key", key: middle, wantOut: "PGDMP middle"},
		{name: "a file of the newest stamp", file: ".env", wantOut: "A=1\n", wantStderr: newest},
		{name: "a file of a named dump", key: middle, file: ".env", wantOut: "A=0\n"},
		{
			name: "a key outside the prefix", key: "other/hub-20261214T033007Z-v1.dump.enc",
			wantErr: "outside the prefix", wantNoCalls: true,
		},
		{name: "a key that names no object", key: dumpKeyAt("20200101T000000Z"), wantErr: "NoSuchKey"},
		{name: "a file that does not exist", file: "nothing", wantErr: "NoSuchKey"},
		{name: "a file name that is not one", file: "../x", wantErr: "not the base name", wantNoCalls: true},
		{name: "a wrong passphrase writes nothing", pass: "another", wantErr: "does not decrypt to a dump"},
		{name: "a file under a wrong passphrase writes nothing", pass: "another", file: ".env", wantErr: "damaged"},
		{
			name: "a dump cut short in the bucket", key: middle, wantOut: "PGDMP middle", wantErr: "damaged",
			prep: func(h *harness) { h.store.objects[middle] = h.store.objects[middle][:len(h.store.objects[middle])-4] },
		},
		{
			name: "an empty prefix", wantErr: "no dump", prep: func(h *harness) { h.store.objects = map[string][]byte{} },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			seed(h)
			if tc.prep != nil {
				tc.prep(h)
			}
			if tc.pass != "" {
				// A key file with another passphrase than the one the objects were encrypted under.
				h.Config = withPass(t, h.Config, tc.pass)
			}
			var out bytes.Buffer
			err := h.Restore(context.Background(), tc.key, tc.file, &out)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.name == "a dump cut short in the bucket" {
				// Bytes may be written before the damage is found, but the command fails.
				return
			}
			if out.String() != tc.wantOut {
				t.Errorf("stdout = %q, want %q", out.String(), tc.wantOut)
			}
			if tc.wantStderr != "" && !strings.Contains(h.errw.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want it to name %s", h.errw.String(), tc.wantStderr)
			}
			if tc.wantNoCalls && len(h.store.calls) != 0 {
				t.Errorf("the store was asked: %v", h.store.calls)
			}
			if len(h.runner.calls) != 0 {
				t.Errorf("a program ran: %v", h.runner.names())
			}
		})
	}
}
