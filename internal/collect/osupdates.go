package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const (
	// AptCheckPath is Ubuntu's own counter of pending and security updates, from update-notifier-common.
	AptCheckPath = "/usr/lib/update-notifier/apt-check"
	// DefaultStateDir is where the agent keeps OSUpdatesStateFile; the unit's StateDirectory makes it writable.
	DefaultStateDir = "/var/lib/machinator"
	// DefaultRunRoot is the root reboot-required and reboot-required.pkgs are read under.
	DefaultRunRoot = "/run"
	// DefaultProcRoot is the procfs root whose stat file gives the host's boot time.
	DefaultProcRoot = "/proc"
	// OSUpdatesStateFile holds the two first-seen times, in the state directory.
	OSUpdatesStateFile = "os-updates.json"

	osUpdatesInterval = time.Hour
	osUpdatesTimeout  = 60 * time.Second
	// osUpdatesStale is how many run intervals a result may age before the counts are reported unknown.
	osUpdatesStale = 3
)

// OSUpdatesOptions shapes OSUpdates. The zero value reads the real paths, once an hour, on the real clock.
type OSUpdatesOptions struct {
	StateDir string           // where OSUpdatesStateFile lives; empty means DefaultStateDir
	RunRoot  string           // root of reboot-required and reboot-required.pkgs; empty means DefaultRunRoot
	ProcRoot string           // procfs root, read for the boot time; empty means DefaultProcRoot
	AptCheck string           // path of apt-check; empty means AptCheckPath
	Interval time.Duration    // time between apt-check runs; <= 0 means one hour
	Now      func() time.Time // nil means time.Now
	Logger   *slog.Logger     // nil discards
}

// osUpdatesState is what OSUpdatesStateFile holds: when the agent first saw each cause.
type osUpdatesState struct {
	SecuritySince       *time.Time `json:"security_since"`
	RebootRequiredSince *time.Time `json:"reboot_required_since"`
}

// OSUpdates reports the operating system's update state. apt-check runs in a background goroutine and a report
// reads what it stored, so a report never waits on it; the reboot files are cheap and are read with each report,
// whether or not apt-check has ever succeeded.
type OSUpdates struct {
	run  Runner
	opts OSUpdatesOptions

	mu       sync.Mutex
	have     bool      // apt-check has succeeded and exists
	boot     time.Time // the host's boot time, zero when unreadable
	pending  int
	security int
	checked  time.Time
	state    osUpdatesState
}

// NewOSUpdates returns an OSUpdates that runs apt-check through r, shaped by o, and reads back the first-seen times
// a previous agent kept. Start begins the hourly runs.
func NewOSUpdates(r Runner, o OSUpdatesOptions) *OSUpdates {
	if o.StateDir == "" {
		o.StateDir = DefaultStateDir
	}
	if o.RunRoot == "" {
		o.RunRoot = DefaultRunRoot
	}
	if o.AptCheck == "" {
		o.AptCheck = AptCheckPath
	}
	if o.ProcRoot == "" {
		o.ProcRoot = DefaultProcRoot
	}
	if o.Interval <= 0 {
		o.Interval = osUpdatesInterval
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	u := &OSUpdates{run: r, opts: o}
	u.state = u.loadState()
	u.boot = u.readBootTime()
	return u
}

// Start runs apt-check now and then every interval in a goroutine that ends with ctx.
func (u *OSUpdates) Start(ctx context.Context) {
	go func() {
		u.Refresh(ctx)
		tick := time.NewTicker(u.opts.Interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				u.Refresh(ctx)
			}
		}
	}()
}

// Refresh runs apt-check once. A failed run keeps the last result and logs a warning; a host without apt-check
// forgets any result, so it reports nothing.
func (u *OSUpdates) Refresh(ctx context.Context) {
	if _, err := os.Stat(u.opts.AptCheck); err != nil {
		u.mu.Lock()
		u.have = false
		u.mu.Unlock()
		if !errors.Is(err, fs.ErrNotExist) {
			u.opts.Logger.Warn("agent: stat apt-check", "error", err)
		}
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, osUpdatesTimeout)
	defer cancel()
	out, err := u.run.Run(runCtx, u.opts.AptCheck)
	if err != nil {
		u.opts.Logger.Warn("agent: apt-check failed", "error", err)
		return
	}
	pending, security, err := parseAptCheck(out)
	if err != nil {
		u.opts.Logger.Warn("agent: apt-check output", "error", err)
		return
	}
	now := u.opts.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.have, u.pending, u.security, u.checked = true, pending, security, now
	changed := false
	switch {
	case security == 0 && u.state.SecuritySince != nil:
		u.state.SecuritySince, changed = nil, true
	case security > 0 && u.state.SecuritySince == nil:
		u.state.SecuritySince, changed = &now, true
	}
	if changed {
		u.saveState()
	}
}

// Current is the last stored result with the reboot files read now, or nil on a host without apt-check. The reboot
// state is reconciled on every call, so it is reported even before apt-check first succeeds or while it keeps
// failing; the counts and security_since are nil until a run has succeeded and again once the last success is
// older than three intervals, which the hub reads as unknown and leaves its updates alert as it is.
func (u *OSUpdates) Current() *model.OSUpdates {
	if _, err := os.Stat(u.opts.AptCheck); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			u.opts.Logger.Warn("agent: stat apt-check", "error", err)
		}
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.opts.Now()
	pkgs, since := u.reconcileReboot(now)
	out := &model.OSUpdates{RebootRequiredSince: since, RebootPackages: pkgs}
	if !u.have {
		return out
	}
	checked := u.checked
	out.CheckedAt = &checked
	if now.Sub(u.checked) <= osUpdatesStale*u.opts.Interval {
		pending, security := u.pending, u.security
		out.Pending, out.Security = &pending, &security
		out.SecuritySince = copyTime(u.state.SecuritySince)
	}
	return out
}

// reconcileReboot brings reboot_required_since in line with the files and the boot time, and returns the packages
// and the time. A persisted time from before the host booted belongs to a reboot that has since happened, so it is
// dropped; a flag that is still, or again, there then starts a fresh clock. The caller holds u.mu.
func (u *OSUpdates) reconcileReboot(now time.Time) (pkgs []string, since *time.Time) {
	pkgs, required := u.readReboot()
	changed := false
	if t := u.state.RebootRequiredSince; t != nil && !u.boot.IsZero() && t.Before(u.boot) {
		u.state.RebootRequiredSince, changed = nil, true
	}
	switch {
	case !required && u.state.RebootRequiredSince != nil:
		u.state.RebootRequiredSince, changed = nil, true
	case required && u.state.RebootRequiredSince == nil:
		u.state.RebootRequiredSince, changed = &now, true
	}
	if changed {
		u.saveState()
	}
	return pkgs, copyTime(u.state.RebootRequiredSince)
}

// readBootTime is the btime line of the procfs stat file, zero when it cannot be read.
func (u *OSUpdates) readBootTime() time.Time {
	data, err := os.ReadFile(filepath.Join(u.opts.ProcRoot, "stat"))
	if err != nil {
		u.opts.Logger.Warn("agent: read boot time; a reboot is not noticed across an agent restart", "error", err)
		return time.Time{}
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			if secs, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(secs, 0)
			}
		}
	}
	u.opts.Logger.Warn("agent: no btime in the procfs stat file; a reboot is not noticed across an agent restart")
	return time.Time{}
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

// readReboot says whether reboot-required exists and lists the packages in reboot-required.pkgs, [] when none.
func (u *OSUpdates) readReboot() (pkgs []string, required bool) {
	pkgs = []string{}
	if _, err := os.Stat(filepath.Join(u.opts.RunRoot, "reboot-required")); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			u.opts.Logger.Warn("agent: stat reboot-required", "error", err)
		}
		return pkgs, false
	}
	data, err := os.ReadFile(filepath.Join(u.opts.RunRoot, "reboot-required.pkgs"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			u.opts.Logger.Warn("agent: read reboot-required.pkgs", "error", err)
		}
		return pkgs, true
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			pkgs = append(pkgs, line)
		}
	}
	return pkgs, true
}

func (u *OSUpdates) statePath() string { return filepath.Join(u.opts.StateDir, OSUpdatesStateFile) }

// loadState reads the first-seen times; a missing file is a first run, any other failure a warning and a fresh clock.
func (u *OSUpdates) loadState() osUpdatesState {
	var st osUpdatesState
	data, err := os.ReadFile(u.statePath())
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			u.opts.Logger.Warn("agent: read os-updates state; the times start now", "error", err)
		}
		return st
	}
	if err := json.Unmarshal(data, &st); err != nil {
		u.opts.Logger.Warn("agent: parse os-updates state; the times start now", "error", err)
		return osUpdatesState{}
	}
	return st
}

// saveState writes the times through a temporary file, so a crash never leaves half of one. A failure is a warning:
// the times stay in memory and a restart of the agent restarts the clock.
func (u *OSUpdates) saveState() {
	data, err := json.Marshal(u.state)
	if err == nil {
		err = writeFileAtomic(u.statePath(), data)
	}
	if err != nil {
		u.opts.Logger.Warn("agent: write os-updates state; the times are kept in memory", "error", err)
	}
}

func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone after the rename; the cleanup of a failed write
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// parseAptCheck reads apt-check's "pending;security" line, which it prints on standard error.
func parseAptCheck(out []byte) (pending, security int, err error) {
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	line := strings.TrimSpace(string(lines[len(lines)-1]))
	p, s, ok := strings.Cut(line, ";")
	if ok {
		pending, err = strconv.Atoi(p)
		if err == nil {
			security, err = strconv.Atoi(s)
		}
	}
	if !ok || err != nil || pending < 0 || security < 0 {
		return 0, 0, fmt.Errorf("unexpected apt-check output %q", line)
	}
	return pending, security, nil
}
