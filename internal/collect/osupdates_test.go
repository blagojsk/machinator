package collect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// aptRunner answers apt-check with whatever out and err hold now, and counts the calls.
type aptRunner struct {
	mu    sync.Mutex
	out   string
	err   error
	calls int
	name  string
	args  []string
}

func (r *aptRunner) set(out string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.out, r.err = out, err
}

func (r *aptRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.name, r.args = name, args
	return []byte(r.out), r.err
}

func (r *aptRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// osFixture is an OSUpdates over scratch directories, a fake apt-check file and a clock the test moves.
type osFixture struct {
	t     *testing.T
	state string
	run   string
	proc  string
	apt   string
	r     *aptRunner
	now   time.Time
	logs  *bytes.Buffer
}

func newOSFixture(t *testing.T) *osFixture {
	t.Helper()
	dir := t.TempDir()
	f := &osFixture{
		t: t, state: filepath.Join(dir, "state"), run: filepath.Join(dir, "run"), proc: filepath.Join(dir, "proc"),
		apt: filepath.Join(dir, "apt-check"),
		r:   &aptRunner{}, now: time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC), logs: &bytes.Buffer{},
	}
	for _, d := range []string{f.state, f.run, f.proc} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.apt, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.boot(f.now.Add(-30 * 24 * time.Hour))
	return f
}

// boot writes the procfs stat file a collector made from now on reads the host's boot time from.
func (f *osFixture) boot(at time.Time) {
	f.t.Helper()
	body := fmt.Sprintf("cpu  1 2 3 4\nbtime %d\nprocesses 9\n", at.Unix())
	if err := os.WriteFile(filepath.Join(f.proc, "stat"), []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *osFixture) collector() *OSUpdates {
	return NewOSUpdates(f.r, OSUpdatesOptions{
		StateDir: f.state, RunRoot: f.run, ProcRoot: f.proc, AptCheck: f.apt,
		Now: func() time.Time { return f.now }, Logger: slog.New(slog.NewTextHandler(f.logs, nil)),
	})
}

func (f *osFixture) write(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.run, name), []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *osFixture) advance(d time.Duration) { f.now = f.now.Add(d) }

func ptr(t time.Time) *time.Time { return &t }

func intp(n int) *int { return &n }

func TestOSUpdatesCounts(t *testing.T) {
	tests := []struct {
		name         string
		out          string
		pkgs         string // reboot-required.pkgs; the reboot file exists when it is not "-"
		want         model.OSUpdates
		wantReboot   bool
		wantSecurity bool
	}{
		{
			name: "a kernel update is waiting", out: "12;5\n", pkgs: "linux-image-6.8.0-50-generic\n",
			want:       model.OSUpdates{Pending: intp(12), Security: intp(5), RebootPackages: []string{"linux-image-6.8.0-50-generic"}},
			wantReboot: true, wantSecurity: true,
		},
		{
			name: "no reboot", out: "3;0\n", pkgs: "-",
			want: model.OSUpdates{Pending: intp(3), Security: intp(0), RebootPackages: []string{}},
		},
		{
			name: "a reboot file with no package list", out: "0;0\n", pkgs: "",
			want:       model.OSUpdates{Pending: intp(0), Security: intp(0), RebootPackages: []string{}},
			wantReboot: true,
		},
		{
			name: "blank lines in the package list are skipped", out: "1;1", pkgs: "a\n\n  b \n",
			want:       model.OSUpdates{Pending: intp(1), Security: intp(1), RebootPackages: []string{"a", "b"}},
			wantReboot: true, wantSecurity: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOSFixture(t)
			f.r.set(tt.out, nil)
			if tt.pkgs != "-" {
				f.write("reboot-required", "*** System restart required ***\n")
				if tt.pkgs != "" {
					f.write("reboot-required.pkgs", tt.pkgs)
				}
			}
			c := f.collector()
			c.Refresh(context.Background())
			got := c.Current()
			if got == nil {
				t.Fatal("Current = nil, want a result")
			}
			want := tt.want
			want.CheckedAt = ptr(f.now)
			if tt.wantSecurity {
				want.SecuritySince = ptr(f.now)
			}
			if tt.wantReboot {
				want.RebootRequiredSince = ptr(f.now)
			}
			if !reflect.DeepEqual(*got, want) {
				t.Errorf("Current = %+v, want %+v", *got, want)
			}
			if f.r.name != f.apt || len(f.r.args) != 0 {
				t.Errorf("ran %q %v, want apt-check alone", f.r.name, f.r.args)
			}
		})
	}
}

func TestOSUpdatesAbsent(t *testing.T) {
	t.Run("apt-check does not exist", func(t *testing.T) {
		f := newOSFixture(t)
		if err := os.Remove(f.apt); err != nil {
			t.Fatal(err)
		}
		f.r.set("1;1", nil)
		c := f.collector()
		c.Refresh(context.Background())
		if got := c.Current(); got != nil {
			t.Errorf("Current = %+v, want nil", got)
		}
		if f.r.count() != 0 {
			t.Errorf("apt-check was run %d times, want 0", f.r.count())
		}
	})
	t.Run("apt-check goes away", func(t *testing.T) {
		f := newOSFixture(t)
		f.r.set("1;0", nil)
		c := f.collector()
		c.Refresh(context.Background())
		if err := os.Remove(f.apt); err != nil {
			t.Fatal(err)
		}
		c.Refresh(context.Background())
		if got := c.Current(); got != nil {
			t.Errorf("Current = %+v, want nil", got)
		}
	})
}

func TestOSUpdatesFailedRunKeepsTheLastResult(t *testing.T) {
	for _, tt := range []struct {
		name string
		out  string
		err  error
	}{
		{"a non-zero exit", "", errors.New("exit status 1")},
		{"output that is no counts", "E: could not open lock file", nil},
		{"a negative count", "-1;0", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newOSFixture(t)
			f.r.set("7;2", nil)
			c := f.collector()
			c.Refresh(context.Background())
			first := *c.Current()
			f.advance(time.Hour)
			f.r.set(tt.out, tt.err)
			c.Refresh(context.Background())
			got := c.Current()
			if got == nil || !reflect.DeepEqual(*got, first) {
				t.Errorf("Current = %+v, want the last result %+v", got, first)
			}
			if !strings.Contains(f.logs.String(), "level=WARN") {
				t.Errorf("no warning logged: %s", f.logs)
			}
		})
	}
}

func TestOSUpdatesTimesSurviveANewCollector(t *testing.T) {
	f := newOSFixture(t)
	f.r.set("4;2", nil)
	f.write("reboot-required", "")
	first := f.collector()
	first.Refresh(context.Background())
	first.Current() // a report: this is when the reboot file is first seen
	seen := f.now

	f.advance(50 * time.Hour)
	f.r.set("5;2", nil)
	second := f.collector()
	second.Refresh(context.Background())
	got := second.Current()
	if got == nil || got.SecuritySince == nil || !got.SecuritySince.Equal(seen) {
		t.Fatalf("SecuritySince = %v, want %v", got, seen)
	}
	if got.RebootRequiredSince == nil || !got.RebootRequiredSince.Equal(seen) {
		t.Errorf("RebootRequiredSince = %v, want %v", got.RebootRequiredSince, seen)
	}
}

func TestOSUpdatesTimesClearWhenTheCauseGoes(t *testing.T) {
	f := newOSFixture(t)
	f.r.set("4;2", nil)
	f.write("reboot-required", "")
	c := f.collector()
	c.Refresh(context.Background())
	if got := c.Current(); got.SecuritySince == nil || got.RebootRequiredSince == nil {
		t.Fatalf("times = %+v, want both set", got)
	}

	f.advance(time.Hour)
	f.r.set("0;0", nil)
	if err := os.Remove(filepath.Join(f.run, "reboot-required")); err != nil {
		t.Fatal(err)
	}
	c.Refresh(context.Background())
	got := c.Current()
	if got.SecuritySince != nil || got.RebootRequiredSince != nil {
		t.Errorf("times = %v and %v, want both null", got.SecuritySince, got.RebootRequiredSince)
	}
	data, err := os.ReadFile(filepath.Join(f.state, OSUpdatesStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"security_since":null,"reboot_required_since":null}`; string(data) != want {
		t.Errorf("state file = %s, want %s", data, want)
	}
	// And a new collector reads those cleared times back as cleared.
	again := f.collector()
	f.r.set("2;1", nil)
	f.advance(time.Hour)
	again.Refresh(context.Background())
	if s := again.Current().SecuritySince; s == nil || !s.Equal(f.now) {
		t.Errorf("SecuritySince = %v, want the new first sighting %v", s, f.now)
	}
}

func TestOSUpdatesRebootFileMtimeMovingKeepsTheTime(t *testing.T) {
	f := newOSFixture(t)
	f.r.set("1;0", nil)
	f.write("reboot-required", "")
	f.write("reboot-required.pkgs", "linux-image-a\n")
	c := f.collector()
	c.Refresh(context.Background())
	c.Current()
	first := f.now

	f.advance(72 * time.Hour)
	f.write("reboot-required.pkgs", "linux-image-a\nlibc6\n")
	later := f.now
	for _, name := range []string{"reboot-required", "reboot-required.pkgs"} {
		if err := os.Chtimes(filepath.Join(f.run, name), later, later); err != nil {
			t.Fatal(err)
		}
	}
	got := c.Current()
	if got.RebootRequiredSince == nil || !got.RebootRequiredSince.Equal(first) {
		t.Errorf("RebootRequiredSince = %v, want %v", got.RebootRequiredSince, first)
	}
	if want := []string{"linux-image-a", "libc6"}; !reflect.DeepEqual(got.RebootPackages, want) {
		t.Errorf("RebootPackages = %v, want %v", got.RebootPackages, want)
	}
}

func TestOSUpdatesUnwritableStateKeepsTimesInMemory(t *testing.T) {
	f := newOSFixture(t)
	// A state "directory" under a regular file can be neither read nor written.
	f.state = filepath.Join(f.apt, "state")
	f.r.set("4;2", nil)
	f.write("reboot-required", "")
	c := f.collector()
	c.Refresh(context.Background())
	seen := f.now

	f.advance(time.Hour)
	f.r.set("5;2", nil)
	c.Refresh(context.Background())
	got := c.Current()
	if got.SecuritySince == nil || !got.SecuritySince.Equal(seen) || got.RebootRequiredSince == nil {
		t.Errorf("times = %v and %v, want both kept from %v", got.SecuritySince, got.RebootRequiredSince, seen)
	}
	if !strings.Contains(f.logs.String(), "kept in memory") {
		t.Errorf("no warning about the state file: %s", f.logs)
	}
}

func TestOSUpdatesCorruptStateStartsAFreshClock(t *testing.T) {
	f := newOSFixture(t)
	if err := os.WriteFile(filepath.Join(f.state, OSUpdatesStateFile), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.r.set("1;1", nil)
	c := f.collector()
	c.Refresh(context.Background())
	if s := c.Current().SecuritySince; s == nil || !s.Equal(f.now) {
		t.Errorf("SecuritySince = %v, want %v", s, f.now)
	}
	if !strings.Contains(f.logs.String(), "level=WARN") {
		t.Errorf("no warning logged: %s", f.logs)
	}
}

// TestOSUpdatesRebootWithoutAptCheckResult checks that the reboot state is reported, and its clock kept, while
// apt-check has not succeeded: before its first run ends and while every run fails.
func TestOSUpdatesRebootWithoutAptCheckResult(t *testing.T) {
	tests := []struct {
		name string
		run  func(c *OSUpdates)
	}{
		{"before the first run", func(*OSUpdates) {}},
		{"a first run that fails", func(c *OSUpdates) { c.Refresh(context.Background()) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOSFixture(t)
			f.r.set("", errors.New("exit status 100"))
			f.write("reboot-required", "")
			f.write("reboot-required.pkgs", "linux-image-a\n")
			c := f.collector()
			tt.run(c)
			got := c.Current()
			if got == nil {
				t.Fatal("Current = nil, want the reboot state")
			}
			want := model.OSUpdates{RebootRequiredSince: ptr(f.now), RebootPackages: []string{"linux-image-a"}}
			if !reflect.DeepEqual(*got, want) {
				t.Errorf("Current = %+v, want %+v", *got, want)
			}

			f.advance(time.Hour)
			if err := os.Remove(filepath.Join(f.run, "reboot-required")); err != nil {
				t.Fatal(err)
			}
			if got := c.Current(); got == nil || got.RebootRequiredSince != nil {
				t.Errorf("Current after the flag went = %+v, want a null reboot time", got)
			}
		})
	}
}

func TestOSUpdatesRebootTimeOlderThanBootIsDropped(t *testing.T) {
	tests := []struct {
		name     string
		boot     time.Duration // the host's boot time, relative to the persisted time
		flag     bool          // reboot-required exists when the new collector starts
		wantKept bool
		wantNull bool
	}{
		{"the host booted after it and the flag is gone", time.Hour, false, false, true},
		{"the host booted after it and the flag is back", time.Hour, true, false, false},
		{"the host booted before it", -time.Hour, true, true, false},
		{"the host booted before it and the flag is gone", -time.Hour, false, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOSFixture(t)
			f.write("reboot-required", "")
			first := f.collector()
			first.Current() // the flag is first seen now
			seen := f.now

			f.advance(2 * time.Hour)
			f.boot(seen.Add(tt.boot))
			if !tt.flag {
				if err := os.Remove(filepath.Join(f.run, "reboot-required")); err != nil {
					t.Fatal(err)
				}
			}
			f.r.set("", errors.New("apt-check cannot run yet")) // the first run after the boot has not succeeded
			c := f.collector()
			c.Refresh(context.Background())
			got := c.Current()
			if got == nil {
				t.Fatal("Current = nil, want the reboot state")
			}
			switch {
			case tt.wantNull:
				if got.RebootRequiredSince != nil {
					t.Errorf("RebootRequiredSince = %v, want null", got.RebootRequiredSince)
				}
			case tt.wantKept:
				if got.RebootRequiredSince == nil || !got.RebootRequiredSince.Equal(seen) {
					t.Errorf("RebootRequiredSince = %v, want the persisted %v", got.RebootRequiredSince, seen)
				}
			default:
				if got.RebootRequiredSince == nil || !got.RebootRequiredSince.Equal(f.now) {
					t.Errorf("RebootRequiredSince = %v, want a fresh %v", got.RebootRequiredSince, f.now)
				}
			}
		})
	}
}

func TestOSUpdatesUnreadableBootTimeKeepsTheRebootTime(t *testing.T) {
	f := newOSFixture(t)
	f.write("reboot-required", "")
	f.collector().Current()
	seen := f.now

	f.advance(time.Hour)
	if err := os.Remove(filepath.Join(f.proc, "stat")); err != nil {
		t.Fatal(err)
	}
	got := f.collector().Current()
	if got == nil || got.RebootRequiredSince == nil || !got.RebootRequiredSince.Equal(seen) {
		t.Errorf("Current = %+v, want the persisted reboot time %v", got, seen)
	}
	if !strings.Contains(f.logs.String(), "level=WARN") {
		t.Errorf("no warning about the boot time: %s", f.logs)
	}
}

// TestOSUpdatesStaleCountsAreUnknown checks that counts older than three run intervals are dropped from the report,
// that the clock behind them is kept, and that the next success brings both back.
func TestOSUpdatesStaleCountsAreUnknown(t *testing.T) {
	f := newOSFixture(t)
	f.r.set("4;2", nil)
	c := f.collector()
	c.Refresh(context.Background())
	seen := f.now
	f.r.set("", errors.New("exit status 100"))

	f.advance(3 * time.Hour)
	if got := c.Current(); got.Security == nil || got.SecuritySince == nil {
		t.Errorf("at three intervals Current = %+v, want the counts still reported", got)
	}

	f.advance(time.Second)
	c.Refresh(context.Background())
	got := c.Current()
	if got == nil {
		t.Fatal("Current = nil, want a report with unknown counts")
	}
	if got.Pending != nil || got.Security != nil || got.SecuritySince != nil {
		t.Errorf("counts = %v, %v, %v, want all null once stale", got.Pending, got.Security, got.SecuritySince)
	}
	if got.CheckedAt == nil || !got.CheckedAt.Equal(seen) {
		t.Errorf("CheckedAt = %v, want the last success %v", got.CheckedAt, seen)
	}

	f.advance(time.Hour)
	f.r.set("5;2", nil)
	c.Refresh(context.Background())
	got = c.Current()
	if got.Security == nil || *got.Security != 2 || got.SecuritySince == nil || !got.SecuritySince.Equal(seen) {
		t.Errorf("after recovery Current = %+v, want security 2 since the first sighting %v", got, seen)
	}
}

func TestOSUpdatesStartRunsInTheBackground(t *testing.T) {
	f := newOSFixture(t)
	f.r.set("2;1", nil)
	c := NewOSUpdates(f.r, OSUpdatesOptions{
		StateDir: f.state, RunRoot: f.run, ProcRoot: f.proc, AptCheck: f.apt, Interval: 10 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	c.Start(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for f.r.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if f.r.count() < 3 {
		t.Fatalf("apt-check ran %d times, want the first and two ticks", f.r.count())
	}
	if got := c.Current(); got == nil || got.Security == nil || *got.Security != 1 {
		t.Errorf("Current = %+v, want security 1", got)
	}
}

func TestParseAptCheck(t *testing.T) {
	tests := []struct {
		in       string
		pending  int
		security int
		ok       bool
	}{
		{"12;5\n", 12, 5, true},
		{"0;0", 0, 0, true},
		{"note on a line\n3;1\n", 3, 1, true},
		{"", 0, 0, false},
		{"12", 0, 0, false},
		{"a;b", 0, 0, false},
		{"1;2;3", 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			p, s, err := parseAptCheck([]byte(tt.in))
			if (err == nil) != tt.ok || p != tt.pending || s != tt.security {
				t.Errorf("parseAptCheck(%q) = %d, %d, %v", tt.in, p, s, err)
			}
		})
	}
}
