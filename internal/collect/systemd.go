package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// Runner runs a program and returns its combined stdout and stderr. Systemd
// goes through it instead of calling os/exec directly so a test can hand it
// canned output without systemctl or journalctl installed.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// StreamRunner runs a program and copies its combined output into w as it
// arrives, returning when the program exits or ctx is done. It is Runner's
// follow half, kept apart because only the two tail collectors need it: a
// Runner that cannot stream still serves every other collector, and a tail
// asked of one says so with [ErrNoStreaming] rather than not compiling.
type StreamRunner interface {
	Stream(ctx context.Context, w io.Writer, name string, args ...string) error
}

// InteractiveRunner runs a program with its input read from in and its
// combined output copied into out as it arrives, returning when the program
// exits or ctx is done. It is Runner's conversational half, kept apart for
// the same reason StreamRunner is: only the terminal needs it, and a Runner
// that cannot hold both ends open still serves every other collector.
type InteractiveRunner interface {
	Interactive(ctx context.Context, env []string, in io.Reader, out io.Writer, name string, args ...string) error
}

// ErrNoStreaming is what a tail answers when the Runner underneath it cannot
// follow a program's output.
var ErrNoStreaming = errors.New("collect: this runner cannot follow a program's output")

// ErrNoTerminal is what a terminal answers when the Runner underneath it
// cannot hold a program's input and output open at once.
var ErrNoTerminal = errors.New("collect: this runner cannot open an interactive program")

// execWaitDelay bounds what happens after the context that killed a followed
// program is done: a child that inherited the output pipe and outlived its
// parent cannot hold ExecRunner.Stream open past it.
const execWaitDelay = 5 * time.Second

// ExecRunner is the Runner backed by os/exec.
type ExecRunner struct{}

// Run executes name with args and returns its combined stdout and stderr.
func (e ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return e.RunEnv(ctx, nil, name, args...)
}

// RunEnv executes name with args, this process's own environment and env on
// top of it, and returns its combined stdout and stderr. It is what
// internal/deploy reaches git through: an ssh key is named to git in
// GIT_SSH_COMMAND, which is a variable in the child's environment and never a
// string a shell parses.
func (ExecRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	return cmd.CombinedOutput()
}

// RunStream executes name with args, reading standard input from in and
// writing standard output to out -- either may be nil, which discards it --
// and returns what the program wrote to standard error.
//
// It is what internal/backup needs and Run cannot give it: a dump is
// gigabytes on standard output that has to be streamed rather than held in
// memory, and combining the two streams would splice a warning into the
// middle of it. One os/exec implementation still serves both seams, which is
// the whole point of its living here.
func (ExecRunner) RunStream(ctx context.Context, in io.Reader, out io.Writer, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = in
	cmd.Stdout = out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.Bytes(), err
}

// RunClean executes name with args and exactly env as its environment, none of this process's own, and returns its
// combined stdout and stderr. internal/deploy reaches `docker build` through it.
func (ExecRunner) RunClean(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append([]string{}, env...)
	return cmd.CombinedOutput()
}

// RunStdin is RunEnv with stdin written to the child's standard input. It is
// what internal/deploy reaches `docker login --password-stdin` through: a
// registry password on stdin is read by the process it is meant for, where an
// argument would sit in /proc for every process on the host to read.
func (ExecRunner) RunStdin(ctx context.Context, env []string, stdin string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.CombinedOutput()
}

// Stream executes name with args and copies its combined output into w until
// the program exits or ctx is done. Cancelling ctx is the ordinary way a
// follow ends: `journalctl -f` never exits on its own.
func (ExecRunner) Stream(ctx context.Context, w io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	// One writer for both, which os/exec recognises and serves with a single
	// pipe and a single copying goroutine — so nothing here has to serialise
	// two writers into one destination.
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.WaitDelay = execWaitDelay
	return cmd.Run()
}

// Interactive executes name with args, this process's own environment and env
// on top of it, its standard input read from in and its combined output
// copied into out, until the program exits or ctx is done. It is what a
// terminal's shell runs through.
//
// WaitDelay is what makes it return at all: in is a network stream that never
// reaches EOF on its own, and os/exec's Wait would otherwise block on the
// goroutine copying it long after the shell had gone.
func (ExecRunner) Interactive(ctx context.Context, env []string, in io.Reader, out io.Writer,
	name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = execWaitDelay
	return cmd.Run()
}

// Systemd talks to systemd through systemctl and journalctl.
type Systemd struct {
	run  Runner
	opts SystemdOptions

	mu       sync.Mutex
	lastRows []model.Unit
	lastSvcs map[string]bool
	unknown  []string
	read     bool
	failed   int
}

// NewSystemd returns a Systemd that runs systemctl and journalctl through r
// and reports every service unit.
func NewSystemd(r Runner) *Systemd {
	return NewSystemdWith(r, SystemdOptions{})
}

// Available reports whether systemctl can be run.
func (s *Systemd) Available(ctx context.Context) bool {
	_, err := s.run.Run(ctx, "systemctl", "--version")
	return err == nil
}

// systemctlUnit is one element of `systemctl ... --output=json`'s array. The
// field names are systemctl's own, lowercase; model.Unit's are ours.
type systemctlUnit struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

// Units runs `systemctl list-units --type=service --all --plain --no-legend
// --no-pager --output=json` and maps the result. Once a timer lookup has worked, a failed one is no error: the
// plain service units are reported as usual, the last timer rows with them, and UnknownUnits names what could not be
// computed. Before the first success the first maxStartupFailures failed lookups are errors.
func (s *Systemd) Units(ctx context.Context) ([]model.Unit, error) {
	out, err := s.run.Run(ctx, "systemctl",
		"list-units", "--type=service", "--all", "--plain", "--no-legend", "--no-pager", "--output=json")
	if err != nil {
		return nil, fmt.Errorf("systemctl list-units: %w", err)
	}
	var raw []systemctlUnit
	if err := json.Unmarshal(bytes.TrimSpace(out), &raw); err != nil {
		return nil, fmt.Errorf("systemctl list-units: parse output: %w", err)
	}
	units := make([]model.Unit, 0, len(raw))
	props, services, err := s.readTimers(ctx)
	var timerRows []model.Unit
	if err == nil {
		timerRows = s.timerRows(props)
		s.remember(timerRows, services)
		s.setUnknown(nil)
	} else {
		// Right after a restart the agent does not know a timer's Unit= service, so a transient failure must not drop
		// it; a lookup that never works must not blank the snapshot forever.
		if s.startupFailure() {
			return nil, fmt.Errorf("timer lookup: %w", err)
		}
		var last map[string]bool
		timerRows, last = s.last()
		for svc := range last {
			services[svc] = true
		}
		msg := "agent: timer lookup failed; no timer rows to report"
		if len(timerRows) > 0 {
			msg = "agent: timer lookup failed; reporting the last timer rows"
		}
		s.opts.Logger.Warn(msg, "error", err)
		s.setUnknown(s.unknownNames(services))
	}
	for _, u := range raw {
		if !s.opts.listed(u.Unit) && !services[u.Unit] {
			continue
		}
		units = append(units, model.Unit{
			Name:        u.Unit,
			Description: u.Description,
			LoadState:   u.Load,
			ActiveState: u.Active,
			SubState:    u.Sub,
		})
	}
	return append(units, timerRows...), nil
}

// ErrOwnUnit is what Stop and Disable answer for the unit the agent runs in: either would end the agent before it
// answered.
var ErrOwnUnit = errors.New("refused: the agent's own unit")

const (
	verbRestart = "restart"
	verbStart   = "start"
	verbStop    = "stop"
	verbEnable  = "enable"
	verbDisable = "disable"
)

// Restart runs `systemctl restart <unit>`; output is the combined output,
// whether or not the restart succeeded.
func (s *Systemd) Restart(ctx context.Context, unit string) (output string, err error) {
	return s.verb(ctx, verbRestart, unit)
}

// Start runs `systemctl start <unit>`, with Restart's output rules.
func (s *Systemd) Start(ctx context.Context, unit string) (output string, err error) {
	return s.verb(ctx, verbStart, unit)
}

// Stop runs `systemctl stop <unit>`, with Restart's output rules. It does not disable the unit, and it refuses the
// unit the agent runs in with ErrOwnUnit.
func (s *Systemd) Stop(ctx context.Context, unit string) (output string, err error) {
	return s.verb(ctx, verbStop, unit)
}

// Enable runs `systemctl enable <unit>`, with Restart's output rules. It does not start the unit now.
func (s *Systemd) Enable(ctx context.Context, unit string) (output string, err error) {
	return s.verb(ctx, verbEnable, unit)
}

// Disable runs `systemctl disable <unit>`, with Restart's output rules. It does not stop a running unit, and it
// refuses the unit the agent runs in with ErrOwnUnit.
func (s *Systemd) Disable(ctx context.Context, unit string) (output string, err error) {
	return s.verb(ctx, verbDisable, unit)
}

func (s *Systemd) verb(ctx context.Context, verb, unit string) (string, error) {
	if !model.ValidName(unit) {
		return "", fmt.Errorf("%s %q: %w", verb, unit, model.ErrInvalidName)
	}
	if (verb == verbStop || verb == verbDisable) && s.isOwnUnit(unit) {
		return "", ErrOwnUnit
	}
	out, err := s.run.Run(ctx, "systemctl", verb, unit)
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w", verb, unit, err)
	}
	return string(out), nil
}

// isOwnUnit reports whether unit is the one the cgroup file at opts.CgroupPath says this process runs in, with or
// without its .service suffix. An empty path, an unreadable file or a cgroup that names no service means no.
func (s *Systemd) isOwnUnit(unit string) bool {
	if s.opts.CgroupPath == "" {
		return false
	}
	data, err := os.ReadFile(s.opts.CgroupPath)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		cg, ok := strings.CutPrefix(line, "0::")
		if !ok {
			continue
		}
		for _, part := range strings.Split(cg, "/") {
			if name, ok := strings.CutSuffix(part, ".service"); ok && name != "" {
				return name == strings.TrimSuffix(unit, ".service")
			}
		}
	}
	return false
}

// Logs runs `journalctl -u <unit> [--since <value>] -n <lines> --no-pager
// -o short-iso`. lines <= 0 means 100; lines above 5000 are capped at 5000.
// When opts.Match is set, up to 5000 lines are fetched regardless of lines
// so a sparse match still finds something, and the result is filtered to
// the last matching lines in Go — opts.Match is never handed to journalctl,
// whose --grep takes a regex and this is a caller-supplied string.
func (s *Systemd) Logs(ctx context.Context, unit string, lines int, opts LogOptions) (string, error) {
	if !model.ValidName(unit) {
		return "", fmt.Errorf("logs %q: %w", unit, model.ErrInvalidName)
	}
	args := []string{"-u", unit}
	if since := journalctlSince(opts.Since); since != "" {
		args = append(args, "--since", since)
	}
	args = append(args, "-n", strconv.Itoa(logFetchLines(lines, opts.Match)), "--no-pager", "-o", "short-iso")
	out, err := s.run.Run(ctx, "journalctl", args...)
	if err != nil {
		return string(out), fmt.Errorf("logs %s: %w", unit, err)
	}
	return matchLines(string(out), opts.Match, lines), nil
}

// Tail runs `journalctl -u <unit> -f [--since <value>] -n <lines> --no-pager
// -o short-iso` and writes each line to w as it arrives, until the context
// is done or the connection to w fails. lines is the tail printed before the
// follow begins; opts.Match filters what is written, in Go, exactly as it
// does for Logs — journalctl's own --grep is a regex and this is a
// caller-supplied string.
//
// It returns when journalctl exits, which under -f is when ctx kills it: a
// caller that stops reading cancels the context to end the follow.
func (s *Systemd) Tail(ctx context.Context, unit string, lines int, opts LogOptions, w io.Writer) error {
	if !model.ValidName(unit) {
		return fmt.Errorf("tail %q: %w", unit, model.ErrInvalidName)
	}
	streamer, ok := s.run.(StreamRunner)
	if !ok {
		return fmt.Errorf("tail %s: %w", unit, ErrNoStreaming)
	}
	args := []string{"-u", unit, "-f"}
	if since := journalctlSince(opts.Since); since != "" {
		args = append(args, "--since", since)
	}
	// clampLines, not logFetchLines: a follow's match filters what is on its
	// way to the reader rather than a fetched block, so the tail before it
	// is the tail the caller asked for whether or not a match is set.
	args = append(args, "-n", strconv.Itoa(clampLines(lines)), "--no-pager", "-o", "short-iso")

	filter := NewLineFilter(w, opts.Match)
	err := streamer.Stream(ctx, filter, "journalctl", args...)
	// Flushed whichever way the follow ended: a line journalctl had printed
	// without its newline is still a line somebody was waiting to see.
	if ferr := filter.Flush(); err == nil {
		err = ferr
	}
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("tail %s: %w", unit, err)
	}
	return nil
}

// journalctlSince turns a LogOptions.Since value into journalctl's --since
// argument. An RFC 3339 value names an absolute instant, which journalctl
// parses natively, so it is passed through unchanged. Anything else is a
// duration or day count, and journalctl has no bare form for that — only
// systemd.time(7)'s relative-timestamp syntax, where a leading "-" means
// "this long before now" — so it is passed as "-<value>", after stripping
// any "-" the caller already supplied: "-30m" and "30m" name the same
// window, and looking forward from now is never a valid answer to a
// request for logs.
func journalctlSince(since string) string {
	if since == "" {
		return ""
	}
	if _, err := time.Parse(time.RFC3339, since); err == nil {
		return since
	}
	return "-" + strings.TrimPrefix(since, "-")
}
