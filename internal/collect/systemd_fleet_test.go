package collect

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const (
	listKey  = "systemctl list-units --type=service --all --plain --no-legend --no-pager --output=json"
	timerKey = "systemctl show --timestamp=unix -p " +
		"Id,Description,LoadState,ActiveState,LastTriggerUSec,ActiveEnterTimestamp,Unit "
	serviceKey = "systemctl show --timestamp=unix -p Id,ActiveState,InactiveExitTimestamp "
)

// fleetNow is the instant the recorded timer fixtures were written against.
var fleetNow = time.Unix(1733900000, 0)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return b
}

func TestParseUnitGlobs(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []string
		wantErr string
	}{
		{"empty", "", nil, ""},
		{"two globs", "app-*.service, nginx.service,", []string{"app-*.service", "nginx.service"}, ""},
		{"a name as systemd prints it", `dev-a\x2db.service`, []string{`dev-a\\x2db.service`}, ""},
		{"a name doubled by hand", `dev-a\\x2db.service`, []string{`dev-a\\x2db.service`}, ""},
		{"bad glob", "nginx.service,app-[.service", nil, "app-["},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseUnitGlobs(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to name %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Fatalf("got %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

func TestUnitGlobMatchesEscapedName(t *testing.T) {
	const unit = `dev-a\x2db.service`
	for _, in := range []string{unit, `dev-a\\x2db.service`, `dev-*\x2d*.service`, "dev-*"} {
		globs, err := ParseUnitGlobs(in)
		if err != nil {
			t.Fatalf("ParseUnitGlobs(%q): %v", in, err)
		}
		if ok, _ := path.Match(globs[0], unit); !ok {
			t.Errorf("%q does not match %s", in, unit)
		}
	}
}

func TestParseTimers(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []TimerSpec
		wantErr string
	}{
		{"empty", "", nil, ""},
		{"bare name is 26h", "a.timer", []TimerSpec{{"a.timer", 26 * time.Hour}}, ""},
		{"duration and days", "a.timer=90m, b.timer=32d",
			[]TimerSpec{{"a.timer", 90 * time.Minute}, {"b.timer", 32 * 24 * time.Hour}}, ""},
		{"not a timer", "shop-backup=26h", nil, "shop-backup=26h"},
		{"service name", "a.service", nil, "a.service"},
		{"bad maxage", "a.timer=soon", nil, "a.timer=soon"},
		{"fractional days", "a.timer=1.5d", nil, "a.timer=1.5d"},
		{"zero", "a.timer=0s", nil, "a.timer=0s"},
		{"negative days", "a.timer=-2d", nil, "a.timer=-2d"},
		{"invalid name", "a b.timer", nil, "a b.timer"},
		{"duplicate", "a.timer,a.timer=1h", nil, "a.timer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseTimers(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to name %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || len(got) != len(tt.want) {
				t.Fatalf("got %v, %v, want %v", got, err, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("spec[%d] = %v, want %v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestSystemdUnitsAllowlist(t *testing.T) {
	tests := []struct {
		name  string
		globs []string
		want  []string
	}{
		{"no allowlist reports every unit", nil,
			[]string{"nginx.service", "fwupd.service", "app-api.service", "shop-backup.service"}},
		{"glob", []string{"app-*.service"}, []string{"app-api.service"}},
		{"two globs", []string{"nginx.service", "app-*.service"}, []string{"nginx.service", "app-api.service"}},
		{"nothing matches", []string{"zzz*"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{listKey: {output: readFixture(t, "timers_units.json")}}}
			s := NewSystemdWith(r, SystemdOptions{Units: tt.globs})
			units, err := s.Units(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, u := range units {
				got = append(got, u.Name)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("units = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSystemdAllowed(t *testing.T) {
	s := NewSystemdWith(&fakeRunner{}, SystemdOptions{
		Units:  []string{"app-*.service"},
		Timers: []TimerSpec{{Name: "shop-backup.timer", MaxAge: time.Hour}},
	})
	open := NewSystemd(&fakeRunner{})
	tests := []struct {
		name string
		s    *Systemd
		unit string
		want bool
	}{
		{"matching glob", s, "app-api.service", true},
		{"outside the allowlist", s, "fwupd.service", false},
		{"a listed timer", s, "shop-backup.timer", true},
		{"a listed timer's service", s, "shop-backup.service", true},
		{"no allowlist allows all", open, "fwupd.service", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.s.Allowed(tt.unit); got != tt.want {
				t.Errorf("Allowed(%q) = %v, want %v", tt.unit, got, tt.want)
			}
		})
	}
}

func TestSystemdRestarts(t *testing.T) {
	r := &fakeRunner{resp: map[string]fakeResp{
		"systemctl show -p Id,NRestarts nginx.service api.service gone.service": {
			output: readFixture(t, "show_nrestarts.txt")},
	}}
	s := NewSystemd(r)
	got, err := s.Restarts(context.Background(), []string{"nginx.service", "--now", "api.service", "gone.service"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"nginx.service": 0, "api.service": 7, "gone.service": 0}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d", k, got[k], v)
		}
	}
	if len(r.calls) != 1 {
		t.Errorf("systemctl ran %d times, want one call for every unit", len(r.calls))
	}

	t.Run("nothing valid runs nothing", func(t *testing.T) {
		r := &fakeRunner{}
		got, err := NewSystemd(r).Restarts(context.Background(), []string{"; reboot"})
		if err != nil || len(got) != 0 || len(r.calls) != 0 {
			t.Errorf("got %v, %v after %d calls, want nothing run", got, err, len(r.calls))
		}
	})
	t.Run("systemctl fails", func(t *testing.T) {
		r := &fakeRunner{resp: map[string]fakeResp{
			"systemctl show -p Id,NRestarts a.service": {err: errors.New("boom")},
		}}
		if _, err := NewSystemd(r).Restarts(context.Background(), []string{"a.service"}); err == nil {
			t.Error("err = nil, want the failure")
		}
	})
}

// TestSystemdTimerStates drives one recorded `systemctl show --timestamp=unix` capture per row of the state table,
// and a few more for the edges of a row.
func TestSystemdTimerStates(t *testing.T) {
	tests := []struct {
		fixture string
		want    model.Unit
	}{
		{"not_found", model.Unit{Name: "shop-backup.timer", LoadState: "not-found",
			ActiveState: "failed", SubState: "not-found"}},
		{"disabled", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "failed", SubState: "disabled"}},
		{"overrun", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "failed", SubState: "overrun"}},
		{"missed", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "failed", SubState: "missed"}},
		{"missed_never_triggered", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "failed", SubState: "missed"}},
		{"waiting", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "active", SubState: "waiting"}},
		{"waiting_never_triggered", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "active", SubState: "waiting"}},
		{"waiting_running_now", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "active", SubState: "waiting"}},
		{"service_failed", model.Unit{Name: "shop-backup.timer", Description: "Nightly backup of shop",
			LoadState: "loaded", ActiveState: "active", SubState: "waiting"}},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{
				listKey:                            {output: readFixture(t, "timers_units.json")},
				timerKey + "shop-backup.timer":     {output: readFixture(t, "timer_"+tt.fixture+"_timer.txt")},
				serviceKey + "shop-backup.service": {output: readFixture(t, "timer_"+tt.fixture+"_service.txt")},
			}}
			s := NewSystemdWith(r, SystemdOptions{
				Units:  []string{"app-*.service"},
				Timers: []TimerSpec{{Name: "shop-backup.timer", MaxAge: 26 * time.Hour}},
				Now:    func() time.Time { return fleetNow },
			})
			units, err := s.Units(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			byName := map[string]model.Unit{}
			for _, u := range units {
				byName[u.Name] = u
			}
			if got := byName["shop-backup.timer"]; got != tt.want {
				t.Errorf("timer row = %+v, want %+v", got, tt.want)
			}
			if _, ok := byName["shop-backup.service"]; !ok {
				t.Errorf("the timer's service is not reported: %v", byName)
			}
			if _, ok := byName["app-api.service"]; !ok {
				t.Errorf("an allowlisted unit is not reported: %v", byName)
			}
			if _, ok := byName["fwupd.service"]; ok {
				t.Errorf("a unit outside the allowlist is reported: %v", byName)
			}
		})
	}
}

func TestSystemdTimerMaxAge(t *testing.T) {
	tests := []struct {
		name   string
		maxAge time.Duration
		want   string
	}{
		{"27h ago is within 28h", 28 * time.Hour, TimerWaiting},
		{"27h ago is past 26h", 26 * time.Hour, TimerMissed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{
				listKey:                            {output: []byte("[]")},
				timerKey + "shop-backup.timer":     {output: readFixture(t, "timer_missed_timer.txt")},
				serviceKey + "shop-backup.service": {output: readFixture(t, "timer_missed_service.txt")},
			}}
			s := NewSystemdWith(r, SystemdOptions{
				Timers: []TimerSpec{{Name: "shop-backup.timer", MaxAge: tt.maxAge}},
				Now:    func() time.Time { return fleetNow },
			})
			units, err := s.Units(context.Background())
			if err != nil || len(units) != 1 || units[0].SubState != tt.want {
				t.Errorf("got %+v, %v, want sub_state %s", units, err, tt.want)
			}
		})
	}
}

func TestSystemdTimerShowFails(t *testing.T) {
	tests := []struct {
		name string
		resp map[string]fakeResp
	}{
		{"the timers' call fails (systemd older than 248)", map[string]fakeResp{
			timerKey + "shop-backup.timer": {err: errors.New("Unknown --timestamp format")},
		}},
		{"the services' call fails", map[string]fakeResp{
			timerKey + "shop-backup.timer":     {output: readFixture(t, "timer_missed_timer.txt")},
			serviceKey + "shop-backup.service": {err: errors.New("boom")},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.resp[listKey] = fakeResp{output: readFixture(t, "timers_units.json")}
			var logs bytes.Buffer
			s := NewSystemdWith(&fakeRunner{resp: tt.resp}, SystemdOptions{
				Units:  []string{"app-*.service"},
				Timers: []TimerSpec{{Name: "shop-backup.timer", MaxAge: time.Hour}},
				Now:    func() time.Time { return fleetNow },
				Logger: slog.New(slog.NewTextHandler(&logs, nil)),
			})
			for attempt := 1; attempt <= maxStartupFailures; attempt++ {
				if _, err := s.Units(context.Background()); err == nil {
					t.Fatalf("attempt %d: Units error = nil, want one before any lookup has worked", attempt)
				}
			}
			units, err := s.Units(context.Background())
			if err != nil {
				t.Fatalf("attempt %d: Units: %v", maxStartupFailures+1, err)
			}
			if len(units) != 2 || units[0].Name != "app-api.service" || units[1].Name != "shop-backup.service" {
				t.Errorf("Units = %+v, want the plain service and the timer's service", units)
			}
			want := []string{"shop-backup.service", "shop-backup.timer"}
			if got := s.UnknownUnits(); !reflect.DeepEqual(got, want) {
				t.Errorf("UnknownUnits = %v, want %v", got, want)
			}
			if !strings.Contains(logs.String(), "level=WARN") || strings.Contains(logs.String(), "last timer rows") {
				t.Errorf("warning = %q, want one that reports no rows", logs.String())
			}
		})
	}
}

func TestShowTimestamp(t *testing.T) {
	tests := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"@1733800000", 1733800000, true},
		{"@1733800000.5", 1733800000, true},
		{"", 0, false},
		{"n/a", 0, false},
		{"@0", 0, false},
		{"@x", 0, false},
		{"Mon 2024-12-10 04:00:00 UTC", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok := showTimestamp(tt.in)
			if ok != tt.ok || (ok && got.Unix() != tt.want) {
				t.Errorf("showTimestamp(%q) = %v, %v", tt.in, got, ok)
			}
		})
	}
}

// TestSystemdTimerStatesRealOutput reads `systemctl show --timestamp=unix` as systemd 259 printed it on a scratch
// machine, in systemd's own property order rather than the order -p asked for.
func TestSystemdTimerStatesRealOutput(t *testing.T) {
	enabled := time.Unix(1796902486, 0)
	tests := []struct {
		name, fixture string
		now           time.Time
		want          string
	}{
		{"never triggered, enabled an hour ago", "active", enabled.Add(time.Hour), "waiting"},
		{"never triggered, enabled two days ago", "active", enabled.Add(48 * time.Hour), "missed"},
		{"stopped", "stopped", enabled.Add(time.Hour), "disabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{
				listKey:                    {output: []byte("[]")},
				timerKey + "job.timer":     {output: readFixture(t, "timer_systemd259_"+tt.fixture+"_timer.txt")},
				serviceKey + "job.service": {output: readFixture(t, "timer_systemd259_service.txt")},
			}}
			s := NewSystemdWith(r, SystemdOptions{
				Timers: []TimerSpec{{Name: "job.timer", MaxAge: 26 * time.Hour}},
				Now:    func() time.Time { return tt.now },
			})
			units, err := s.Units(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var got string
			for _, u := range units {
				if u.Name == "job.timer" {
					got = u.SubState
				}
			}
			if got != tt.want {
				t.Errorf("job.timer sub_state = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSystemdTimerShowFailsAfterSuccess(t *testing.T) {
	tests := []struct {
		name string
		fail string
	}{
		{"the timers' call fails", timerKey + "shop-backup.timer"},
		{"the services' call fails", serviceKey + "shop-backup.service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{
				listKey:                            {output: readFixture(t, "timers_units.json")},
				timerKey + "shop-backup.timer":     {output: readFixture(t, "timer_missed_timer.txt")},
				serviceKey + "shop-backup.service": {output: readFixture(t, "timer_missed_service.txt")},
			}}
			s := NewSystemdWith(r, SystemdOptions{
				Units:  []string{"app-*.service"},
				Timers: []TimerSpec{{Name: "shop-backup.timer", MaxAge: time.Hour}},
				Now:    func() time.Time { return fleetNow },
			})
			timerRow := func() model.Unit {
				t.Helper()
				units, err := s.Units(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				for _, u := range units {
					if u.Name == "shop-backup.timer" {
						return u
					}
				}
				t.Fatal("no timer row reported")
				return model.Unit{}
			}
			first := timerRow()
			if got := s.UnknownUnits(); len(got) != 0 {
				t.Errorf("UnknownUnits after a good lookup = %v, want none", got)
			}
			r.resp[tt.fail] = fakeResp{err: errors.New("boom")}
			if got := timerRow(); got != first {
				t.Errorf("timer row after a failed show = %+v, want the last one %+v", got, first)
			}
			if got := s.UnknownUnits(); len(got) != 2 {
				t.Errorf("UnknownUnits after a failed show = %v, want the timer and its service", got)
			}
		})
	}
}

func TestSystemdAllowedTimerUnit(t *testing.T) {
	timer := strings.Replace(string(readFixture(t, "timer_waiting_timer.txt")),
		"Unit=shop-backup.service", "Unit=other-job.service", 1)
	r := &fakeRunner{resp: map[string]fakeResp{
		listKey:                          {output: readFixture(t, "timers_units.json")},
		timerKey + "shop-backup.timer":   {output: []byte(timer)},
		serviceKey + "other-job.service": {output: readFixture(t, "timer_waiting_service.txt")},
	}}
	s := NewSystemdWith(r, SystemdOptions{
		Units:  []string{"app-*.service"},
		Timers: []TimerSpec{{Name: "shop-backup.timer", MaxAge: time.Hour}},
		Now:    func() time.Time { return fleetNow },
	})
	if s.Allowed("other-job.service") {
		t.Error("other-job.service allowed before any timer lookup")
	}
	if _, err := s.Units(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Allowed("other-job.service") {
		t.Error("the service named by the timer's Unit= is not allowed")
	}
	if s.Allowed("fwupd.service") {
		t.Error("an unrelated unit is allowed")
	}
}
