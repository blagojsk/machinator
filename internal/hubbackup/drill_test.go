package hubbackup

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDrill(t *testing.T) {
	t.Parallel()
	hoursAgo := func(n int) string { return testClock.Add(-time.Duration(n) * time.Hour).Format(stampLayout) }
	okCount := func(argv []string, out io.Writer) (string, error) {
		if toolOf(argv) == "psql" {
			_, _ = io.WriteString(out, "12\n")
		}
		return "", nil
	}
	failOn := func(word string) func([]string, io.Writer) (string, error) {
		return func(argv []string, out io.Writer) (string, error) {
			if toolOf(argv) == word {
				return "", errors.New("exit status 1")
			}
			return okCount(argv, out)
		}
	}
	tests := []struct {
		name      string
		stamp     string
		files     string
		respond   func([]string, io.Writer) (string, error)
		wantErr   string
		wantProgs []string // the program of each command, in order
		wantLine  string
		cancel    bool
	}{
		{
			name: "a good dump", stamp: hoursAgo(6), respond: okCount,
			wantProgs: []string{"dropdb", "createdb", "pg_restore", "psql", "dropdb"},
			wantLine:  "hub restore-drill: machinator-hub/hub-" + hoursAgo(6) + "-v1.9.0.dump.enc restored with 12 tables\n",
		},
		{name: "a dump of 50 hours", stamp: hoursAgo(50), respond: okCount, wantErr: "50h0m0s old"},
		{
			name: "a missing file object", stamp: hoursAgo(6), files: "/etc/.env", respond: okCount,
			wantErr: ".file-.env.enc",
		},
		{
			name: "createdb fails", stamp: hoursAgo(6), respond: failOn("createdb"), wantErr: "createdb",
			wantProgs: []string{"dropdb", "createdb", "dropdb"},
		},
		{
			name: "pg_restore fails", stamp: hoursAgo(6), respond: failOn("pg_restore"), wantErr: "pg_restore",
			wantProgs: []string{"dropdb", "createdb", "pg_restore", "dropdb"},
		},
		{
			name: "the count fails", stamp: hoursAgo(6), respond: failOn("psql"), wantErr: "psql",
			wantProgs: []string{"dropdb", "createdb", "pg_restore", "psql", "dropdb"},
		},
		{
			name: "a count of zero", stamp: hoursAgo(6), wantErr: "no table",
			respond: func(argv []string, out io.Writer) (string, error) {
				if toolOf(argv) == "psql" {
					_, _ = io.WriteString(out, "0\n")
				}
				return "", nil
			},
			wantProgs: []string{"dropdb", "createdb", "pg_restore", "psql", "dropdb"},
		},
		{
			name: "a final dropdb that fails", stamp: hoursAgo(6), wantErr: "dropdb",
			respond: func() func([]string, io.Writer) (string, error) {
				n := 0
				return func(argv []string, out io.Writer) (string, error) {
					if toolOf(argv) == "dropdb" {
						if n++; n == 2 {
							return "", errors.New("exit status 1")
						}
					}
					return okCount(argv, out)
				}
			}(),
			wantProgs: []string{"dropdb", "createdb", "pg_restore", "psql", "dropdb"},
		},
		{
			name: "a cancelled context still drops", stamp: hoursAgo(6), cancel: true, wantErr: "canceled",
			wantProgs: []string{"dropdb", "createdb", "pg_restore", "dropdb"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.store.put(t, dumpKeyAt(tc.stamp), pass, []byte("PGDMP dump"))
			h.Config.Files = tc.files
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.runner.respond = tc.respond
			if tc.cancel {
				h.runner.respond = func(argv []string, out io.Writer) (string, error) {
					if toolOf(argv) == "pg_restore" {
						cancel()
						return "", ctx.Err()
					}
					return okCount(argv, out)
				}
			}
			err := h.Drill(ctx)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.wantProgs == nil {
				tc.wantProgs = []string{}
			}
			var progs []string
			for _, c := range h.runner.calls {
				progs = append(progs, toolOf(c.argv))
			}
			if strings.Join(progs, ",") != strings.Join(tc.wantProgs, ",") {
				t.Errorf("programs = %v, want %v", progs, tc.wantProgs)
			}
			if h.out.String() != tc.wantLine {
				t.Errorf("stdout = %q, want %q", h.out.String(), tc.wantLine)
			}
			if _, err := os.Stat(h.Config.Dir); err == nil {
				t.Errorf("the drill created %s", h.Config.Dir)
			}
		})
	}
}

// toolOf is the PostgreSQL program of a compose command: the word after the service name.
func toolOf(argv []string) string {
	for i, a := range argv {
		if a == "db" && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return argv[0]
}

func TestDrillFeedsTheDecryptedDumpToPgRestore(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.store.put(t, dumpKeyAt(testClock.Add(-time.Hour).Format(stampLayout)), pass, []byte("PGDMP the dump"))
	h.runner.respond = func(argv []string, out io.Writer) (string, error) {
		if toolOf(argv) == "psql" {
			_, _ = io.WriteString(out, "3\n")
		}
		return "", nil
	}
	if err := h.Drill(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := string(h.runner.calls[2].stdin); got != "PGDMP the dump" {
		t.Errorf("pg_restore read %q", got)
	}
}

func TestDrillWithAWrongPassphraseStillDrops(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.store.put(t, dumpKeyAt(testClock.Add(-time.Hour).Format(stampLayout)), "another", []byte("PGDMP the dump"))
	err := h.Drill(context.Background())
	if err == nil || !strings.Contains(err.Error(), "does not decrypt") {
		t.Fatalf("error = %v", err)
	}
	last := h.runner.names()[len(h.runner.calls)-1]
	if !strings.Contains(last, "dropdb") {
		t.Errorf("the last command was %s", last)
	}
}

func TestDrillRefusesTheScratchDatabaseAsTheHubs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.Config.Database = "machinator_drill"
	if err := h.Drill(context.Background()); err == nil || len(h.runner.calls) != 0 {
		t.Fatalf("error = %v, programs %v", err, h.runner.names())
	}
}
