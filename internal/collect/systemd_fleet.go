package collect

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// DefaultTimerMaxAge is how old a listed timer's last run may be when its entry names no age.
const DefaultTimerMaxAge = 26 * time.Hour

// Sub-states a listed timer's row carries. They are this package's own words, not systemd's.
const (
	TimerNotFound = "not-found"
	TimerDisabled = "disabled"
	TimerOverrun  = "overrun"
	TimerMissed   = "missed"
	TimerWaiting  = "waiting"
)

// TimerSpec is one entry of the agent's timer list: a timer that must run, and how long it may go without.
type TimerSpec struct {
	Name   string
	MaxAge time.Duration
}

// SystemdOptions narrows and extends what Systemd reports. The zero value reports every service unit.
type SystemdOptions struct {
	// Units are path.Match globs; when set, only matching service units are reported.
	Units []string
	// Timers are the timers that must run; each is reported as one unit row, and its service always is too.
	Timers []TimerSpec
	// Now is the clock the timer states are decided by; nil means time.Now.
	Now func() time.Time
	// Logger receives the warning for a failed timer lookup; nil discards it.
	Logger *slog.Logger
	// CgroupPath is the file naming the unit this process runs in, /proc/self/cgroup; Stop and Disable refuse that
	// unit. Empty means no check, which is what SSH mode wants: its collectors act on another machine.
	CgroupPath string
}

// NewSystemdWith returns a Systemd that runs systemctl and journalctl through r, shaped by o.
func NewSystemdWith(r Runner, o SystemdOptions) *Systemd {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Systemd{run: r, opts: o}
}

// escapedByte finds a doubled backslash, or the single one systemd writes before a byte's two hex digits.
var escapedByte = regexp.MustCompile(`\\\\|\\x[0-9a-f]{2}`)

// ParseUnitGlobs splits a comma-separated list of path.Match globs and refuses one that is malformed. A unit's name is
// taken as systemd prints it: the backslash of an escaped byte, as in dev-a\x2db.service, stands for itself, where
// path.Match alone would read it as an escape and match nothing.
func ParseUnitGlobs(list string) ([]string, error) {
	var globs []string
	for _, g := range strings.Split(list, ",") {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		given := g
		g = escapedByte.ReplaceAllStringFunc(g, func(m string) string {
			if m == `\\` {
				return m
			}
			return `\` + m
		})
		if _, err := path.Match(g, ""); err != nil {
			return nil, fmt.Errorf("unit glob %q: %w", given, err)
		}
		globs = append(globs, g)
	}
	return globs, nil
}

// ParseActUnits splits a comma-separated list of the exact unit names a monitor-only agent may act on. A name that
// model.ValidName refuses, a glob among them, or one that is not a service is an error naming it.
func ParseActUnits(list string) ([]string, error) {
	var units []string
	for _, u := range strings.Split(list, ",") {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if !model.ValidName(u) || !strings.HasSuffix(u, ".service") {
			return nil, fmt.Errorf("%q is not an exact unit name ending in .service", u)
		}
		units = append(units, u)
	}
	return units, nil
}

// ParseTimers splits a comma-separated list of name.timer=maxage entries. A bare name means DefaultTimerMaxAge.
func ParseTimers(list string) ([]TimerSpec, error) {
	var specs []TimerSpec
	seen := map[string]bool{}
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, age, hasAge := strings.Cut(entry, "=")
		if !strings.HasSuffix(name, ".timer") || !model.ValidName(name) {
			return nil, fmt.Errorf("timer %q: the name must be a valid unit name ending in .timer", entry)
		}
		if seen[name] {
			return nil, fmt.Errorf("timer %q is listed twice", name)
		}
		seen[name] = true
		maxAge := DefaultTimerMaxAge
		if hasAge {
			var err error
			if maxAge, err = parseMaxAge(age); err != nil {
				return nil, fmt.Errorf("timer %q: %w", entry, err)
			}
		}
		specs = append(specs, TimerSpec{Name: name, MaxAge: maxAge})
	}
	return specs, nil
}

func parseMaxAge(s string) (time.Duration, error) {
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 || n > 3650 {
			return 0, fmt.Errorf("maxage %q is not a whole number of days", s)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("maxage %q is not a duration or a number of days like 3d", s)
		}
	}
	if d <= 0 {
		return 0, fmt.Errorf("maxage %q must be positive", s)
	}
	return d, nil
}

// listed reports whether a service unit passes the allowlist; with no allowlist every unit does.
func (o SystemdOptions) listed(unit string) bool {
	if len(o.Units) == 0 {
		return true
	}
	for _, g := range o.Units {
		if ok, _ := path.Match(g, unit); ok {
			return true
		}
	}
	return false
}

// Allowed reports whether this agent may show the logs of unit: it passes the allowlist, or it is a listed timer
// or the service of one, as the last timer lookup resolved it.
func (s *Systemd) Allowed(unit string) bool {
	if s.opts.listed(unit) {
		return true
	}
	if _, svcs := s.last(); svcs[unit] {
		return true
	}
	for _, t := range s.opts.Timers {
		if unit == t.Name || unit == timerService(t.Name) {
			return true
		}
	}
	return false
}

// remember keeps the rows and service names of the last timer lookup that worked.
func (s *Systemd) remember(rows []model.Unit, svcs map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastRows = rows
	s.lastSvcs = svcs
	s.read = true
}

// maxStartupFailures is how many failed timer lookups, before any has worked, Units reports as an error.
const maxStartupFailures = 3

// startupFailure counts a failed timer lookup and reports whether it is one of the first maxStartupFailures with no
// lookup having worked since the agent started.
func (s *Systemd) startupFailure() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read {
		return false
	}
	s.failed++
	return s.failed <= maxStartupFailures
}

// setUnknown keeps the names the last Units call could not compute.
func (s *Systemd) setUnknown(names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unknown = names
}

// UnknownUnits names the unit rows the last Units call could not compute: every listed timer and its service
// when the timers' lookup failed, none otherwise. It is read after Units, and sorted.
func (s *Systemd) UnknownUnits() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.unknown...)
}

// unknownNames is the listed timers and the services, sorted, a failed lookup left unknown.
func (s *Systemd) unknownNames(services map[string]bool) []string {
	set := map[string]bool{}
	for _, t := range s.opts.Timers {
		set[t.Name] = true
	}
	for svc := range services {
		set[svc] = true
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// last returns the rows and service names of the last timer lookup that worked: none before the first.
func (s *Systemd) last() ([]model.Unit, map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Unit(nil), s.lastRows...), s.lastSvcs
}

func timerService(timer string) string {
	return strings.TrimSuffix(timer, ".timer") + ".service"
}

// Restarts reads NRestarts for the units, in one `systemctl show` call. A name model.ValidName refuses is left out.
func (s *Systemd) Restarts(ctx context.Context, units []string) (map[string]int, error) {
	args := []string{"show", "-p", "Id,NRestarts"}
	for _, u := range units {
		if model.ValidName(u) {
			args = append(args, u)
		}
	}
	if len(args) == 3 {
		return map[string]int{}, nil
	}
	out, err := s.run.Run(ctx, "systemctl", args...)
	if err != nil {
		return nil, fmt.Errorf("systemctl show NRestarts: %w", err)
	}
	counts := map[string]int{}
	for _, block := range parseShow(string(out)) {
		n, err := strconv.Atoi(block["NRestarts"])
		if block["Id"] == "" || err != nil || n < 0 {
			continue
		}
		counts[block["Id"]] = n
	}
	return counts, nil
}

// parseShow splits `systemctl show` output into one Key=Value map per blank-line-separated block.
func parseShow(out string) []map[string]string {
	var blocks []map[string]string
	cur := map[string]string{}
	flush := func() {
		if len(cur) > 0 {
			blocks = append(blocks, cur)
			cur = map[string]string{}
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			cur[k] = v
		}
	}
	flush()
	return blocks
}

// showTimestamp reads a `--timestamp=unix` value: "@1733800000", with an optional fraction, or empty and "n/a"
// when unset.
func showTimestamp(v string) (time.Time, bool) {
	v = strings.TrimSpace(v)
	rest, ok := strings.CutPrefix(v, "@")
	if !ok {
		return time.Time{}, false
	}
	secs, frac, _ := strings.Cut(rest, ".")
	sec, err := strconv.ParseInt(secs, 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}, false
	}
	var nsec int64
	if frac != "" {
		if len(frac) > 9 {
			frac = frac[:9]
		}
		n, err := strconv.ParseInt(frac+strings.Repeat("0", 9-len(frac)), 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		nsec = n
	}
	return time.Unix(sec, nsec), true
}

// timerProps is what the two `systemctl show` calls read for one listed timer.
type timerProps struct {
	spec    TimerSpec
	timer   map[string]string
	service map[string]string
	svcName string
}

// readTimers runs the timers' `systemctl show` call, then their services', and returns what they read together
// with the set of service names that must be reported whatever the allowlist says. When either call fails it
// returns the error, with the services as far as they are known, so no timer is ever reported missed, or gone, for
// a lookup that did not work.
func (s *Systemd) readTimers(ctx context.Context) (props []timerProps, services map[string]bool, err error) {
	if len(s.opts.Timers) == 0 {
		return nil, map[string]bool{}, nil
	}
	services = map[string]bool{}
	for _, t := range s.opts.Timers {
		services[timerService(t.Name)] = true
	}
	args := []string{"show", "--timestamp=unix", "-p",
		"Id,Description,LoadState,ActiveState,LastTriggerUSec,ActiveEnterTimestamp,Unit"}
	for _, t := range s.opts.Timers {
		args = append(args, t.Name)
	}
	out, err := s.run.Run(ctx, "systemctl", args...)
	if err != nil {
		return nil, services, fmt.Errorf("systemctl show of the listed timers failed: %w", err)
	}
	byID := map[string]map[string]string{}
	for _, b := range parseShow(string(out)) {
		byID[b["Id"]] = b
	}
	props = make([]timerProps, len(s.opts.Timers))
	svcArgs := []string{"show", "--timestamp=unix", "-p", "Id,ActiveState,InactiveExitTimestamp"}
	var svcNames []string
	for i, t := range s.opts.Timers {
		props[i] = timerProps{spec: t, timer: byID[t.Name]}
		svc := props[i].timer["Unit"]
		if !model.ValidName(svc) {
			svc = timerService(t.Name)
		}
		props[i].svcName = svc
		services[svc] = true
		svcNames = append(svcNames, svc)
	}
	out, err = s.run.Run(ctx, "systemctl", append(svcArgs, svcNames...)...)
	if err != nil {
		return nil, services, fmt.Errorf("systemctl show of the timers' services failed: %w", err)
	}
	svcByID := map[string]map[string]string{}
	for _, b := range parseShow(string(out)) {
		svcByID[b["Id"]] = b
	}
	for i := range props {
		props[i].service = svcByID[props[i].svcName]
	}
	return props, services, nil
}

// timerRows maps each listed timer onto one unit row.
func (s *Systemd) timerRows(props []timerProps) []model.Unit {
	now := s.opts.Now()
	rows := make([]model.Unit, 0, len(props))
	for _, p := range props {
		active, sub := timerState(now, p.spec.MaxAge, p.timer, p.service)
		load := p.timer["LoadState"]
		if load == "" {
			load = TimerNotFound
		}
		rows = append(rows, model.Unit{
			Name: p.spec.Name, Description: p.timer["Description"],
			LoadState: load, ActiveState: active, SubState: sub,
		})
	}
	return rows
}

// timerState decides a listed timer's row by the first condition that holds. timer and service are `systemctl
// show` blocks; either may be nil when systemctl said nothing about it.
func timerState(now time.Time, maxAge time.Duration, timer, service map[string]string) (active, sub string) {
	switch {
	case timer["LoadState"] != "loaded":
		return "failed", TimerNotFound
	case timer["ActiveState"] != "active":
		return "failed", TimerDisabled
	}
	if service["ActiveState"] == "activating" {
		if left, ok := showTimestamp(service["InactiveExitTimestamp"]); ok && now.Sub(left) > maxAge {
			return "failed", TimerOverrun
		}
	}
	last, ok := showTimestamp(timer["LastTriggerUSec"])
	if !ok {
		last, ok = showTimestamp(timer["ActiveEnterTimestamp"])
	}
	if ok && now.Sub(last) > maxAge {
		return "failed", TimerMissed
	}
	return "active", TimerWaiting
}
