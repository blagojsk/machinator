package collect

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeRunner is a Runner driven by canned responses keyed on the exact
// command line, so a test both supplies output and, by checking calls,
// verifies the arguments Systemd built.
type fakeRunner struct {
	calls []fakeCall
	resp  map[string]fakeResp
}

type fakeCall struct {
	name string
	args []string
}

type fakeResp struct {
	output []byte
	err    error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, fakeCall{name: name, args: append([]string(nil), args...)})
	key := strings.Join(append([]string{name}, args...), " ")
	r, ok := f.resp[key]
	if !ok {
		return nil, fmt.Errorf("fakeRunner: no response configured for %q", key)
	}
	return r.output, r.err
}

func TestSystemdAvailable(t *testing.T) {
	tests := []struct {
		name string
		resp fakeResp
		want bool
	}{
		{"systemctl responds", fakeResp{output: []byte("systemd 255")}, true},
		{"systemctl missing", fakeResp{err: errors.New("exec: not found")}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{"systemctl --version": tt.resp}}
			s := NewSystemd(r)
			if got := s.Available(context.Background()); got != tt.want {
				t.Errorf("Available() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSystemdUnits(t *testing.T) {
	fixture, err := os.ReadFile("testdata/systemctl_units.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	key := "systemctl list-units --type=service --all --plain --no-legend --no-pager --output=json"
	r := &fakeRunner{resp: map[string]fakeResp{key: {output: fixture}}}
	s := NewSystemd(r)

	units, err := s.Units(context.Background())
	if err != nil {
		t.Fatalf("Units() error = %v", err)
	}
	want := []model.Unit{
		{Name: "nginx.service", Description: "nginx web server", LoadState: "loaded", ActiveState: "active", SubState: "running"},
		{Name: "machinator-agent.service", Description: "machinator agent", LoadState: "loaded", ActiveState: "failed", SubState: "failed"},
	}
	if len(units) != len(want) {
		t.Fatalf("got %d units, want %d: %+v", len(units), len(want), units)
	}
	for i := range want {
		if units[i] != want[i] {
			t.Errorf("unit[%d] = %+v, want %+v", i, units[i], want[i])
		}
	}
}

func TestSystemdUnitsRunError(t *testing.T) {
	key := "systemctl list-units --type=service --all --plain --no-legend --no-pager --output=json"
	r := &fakeRunner{resp: map[string]fakeResp{key: {err: errors.New("boom")}}}
	s := NewSystemd(r)

	if _, err := s.Units(context.Background()); err == nil {
		t.Fatal("Units() error = nil, want an error")
	}
}

func TestSystemdRestart(t *testing.T) {
	r := &fakeRunner{resp: map[string]fakeResp{
		"systemctl restart nginx.service": {output: []byte("done")},
	}}
	s := NewSystemd(r)

	out, err := s.Restart(context.Background(), "nginx.service")
	if err != nil {
		t.Fatalf("Restart() error = %v", err)
	}
	if out != "done" {
		t.Errorf("output = %q, want %q", out, "done")
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(r.calls))
	}
	if got := r.calls[0]; got.name != "systemctl" || !equalArgs(got.args, []string{"restart", "nginx.service"}) {
		t.Errorf("call = %+v, want systemctl [restart nginx.service]", got)
	}
}

func TestSystemdRestartFailure(t *testing.T) {
	r := &fakeRunner{resp: map[string]fakeResp{
		"systemctl restart nginx.service": {output: []byte("Job failed"), err: errors.New("exit status 1")},
	}}
	s := NewSystemd(r)

	out, err := s.Restart(context.Background(), "nginx.service")
	if err == nil {
		t.Fatal("Restart() error = nil, want an error")
	}
	if out != "Job failed" {
		t.Errorf("output = %q, want the command's output even on failure", out)
	}
}

func TestSystemdRestartInvalidName(t *testing.T) {
	r := &fakeRunner{resp: map[string]fakeResp{}}
	s := NewSystemd(r)

	_, err := s.Restart(context.Background(), "; rm -rf /")
	if !errors.Is(err, model.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("calls = %d, want 0: an invalid name must never run anything", len(r.calls))
	}
}

func TestSystemdLogs(t *testing.T) {
	tests := []struct {
		name      string
		lines     int
		wantLines string
	}{
		{"default", 0, "100"},
		{"explicit", 50, "50"},
		{"capped", 100000, "5000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := "journalctl -u nginx.service -n " + tt.wantLines + " --no-pager -o short-iso"
			r := &fakeRunner{resp: map[string]fakeResp{key: {output: []byte("log line")}}}
			s := NewSystemd(r)

			out, err := s.Logs(context.Background(), "nginx.service", tt.lines, LogOptions{})
			if err != nil {
				t.Fatalf("Logs() error = %v", err)
			}
			if out != "log line" {
				t.Errorf("out = %q, want %q", out, "log line")
			}
		})
	}
}

func TestSystemdLogsInvalidName(t *testing.T) {
	r := &fakeRunner{resp: map[string]fakeResp{}}
	s := NewSystemd(r)

	_, err := s.Logs(context.Background(), "bad name!", 10, LogOptions{})
	if !errors.Is(err, model.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("calls = %d, want 0: an invalid name must never run anything", len(r.calls))
	}
}

// TestSystemdLogsSince checks the --since argument journalctl is given for
// every form LogOptions.Since accepts: empty (no --since at all), a
// duration or day count (turned into journalctl's relative-timestamp
// syntax, sign-normalised), and an RFC 3339 instant (passed through as
// journalctl parses it natively).
func TestSystemdLogsSince(t *testing.T) {
	tests := []struct {
		name string
		in   string
		key  string // the exact journalctl command line this since produces
	}{
		{"empty means no --since", "", "journalctl -u nginx.service -n 100 --no-pager -o short-iso"},
		{"duration", "30m", "journalctl -u nginx.service --since -30m -n 100 --no-pager -o short-iso"},
		{"already signed", "-30m", "journalctl -u nginx.service --since -30m -n 100 --no-pager -o short-iso"},
		{"hours", "2h", "journalctl -u nginx.service --since -2h -n 100 --no-pager -o short-iso"},
		{"day count", "7d", "journalctl -u nginx.service --since -7d -n 100 --no-pager -o short-iso"},
		{
			"RFC 3339 passed through", "2024-01-02T03:04:05Z",
			"journalctl -u nginx.service --since 2024-01-02T03:04:05Z -n 100 --no-pager -o short-iso",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{resp: map[string]fakeResp{tt.key: {output: []byte("log line")}}}
			s := NewSystemd(r)

			out, err := s.Logs(context.Background(), "nginx.service", 0, LogOptions{Since: tt.in})
			if err != nil {
				t.Fatalf("Logs() error = %v; the fake had no response for the command it expected, meaning "+
					"Logs built different arguments than %q", err, tt.key)
			}
			if out != "log line" {
				t.Errorf("out = %q, want %q", out, "log line")
			}
		})
	}
}

// TestSystemdLogsMatch checks that a match filter pulls the full 5000-line
// cap from journalctl regardless of how many lines were asked for, then
// keeps only the matching lines, case-insensitively, trimmed to the last N.
func TestSystemdLogsMatch(t *testing.T) {
	key := "journalctl -u nginx.service -n 5000 --no-pager -o short-iso"
	output := "2024-01-01 INFO starting\n2024-01-01 ERROR disk full\n2024-01-01 INFO steady\n2024-01-01 error retrying\n"
	r := &fakeRunner{resp: map[string]fakeResp{key: {output: []byte(output)}}}
	s := NewSystemd(r)

	out, err := s.Logs(context.Background(), "nginx.service", 1, LogOptions{Match: "error"})
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	// Two lines match "error" case-insensitively; lines asked for 1, so only
	// the last of the two survives.
	if want := "2024-01-01 error retrying"; out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
}

func equalArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSystemdLifecycleVerbs(t *testing.T) {
	verbs := map[string]func(*Systemd, string) (string, error){
		"start":   func(s *Systemd, u string) (string, error) { return s.Start(context.Background(), u) },
		"stop":    func(s *Systemd, u string) (string, error) { return s.Stop(context.Background(), u) },
		"enable":  func(s *Systemd, u string) (string, error) { return s.Enable(context.Background(), u) },
		"disable": func(s *Systemd, u string) (string, error) { return s.Disable(context.Background(), u) },
	}
	for verb, call := range verbs {
		key := "systemctl " + verb + " nginx.service"
		tests := []struct {
			name      string
			unit      string
			resp      fakeResp
			wantOut   string
			wantErr   error
			wantAnErr bool
			wantCalls int
		}{
			{"it works", "nginx.service", fakeResp{output: []byte("done")}, "done", nil, false, 1},
			{"it fails", "nginx.service", fakeResp{output: []byte("Job failed"), err: errors.New("exit status 1")},
				"Job failed", nil, true, 1},
			{"an invalid name", "--force", fakeResp{}, "", model.ErrInvalidName, true, 0},
		}
		for _, tt := range tests {
			t.Run(verb+" "+tt.name, func(t *testing.T) {
				r := &fakeRunner{resp: map[string]fakeResp{key: tt.resp}}
				out, err := call(NewSystemd(r), tt.unit)
				if out != tt.wantOut {
					t.Errorf("output = %q, want %q", out, tt.wantOut)
				}
				if (err != nil) != tt.wantAnErr || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
					t.Errorf("err = %v, want error %t (%v)", err, tt.wantAnErr, tt.wantErr)
				}
				if len(r.calls) != tt.wantCalls {
					t.Fatalf("calls = %d, want %d", len(r.calls), tt.wantCalls)
				}
				if tt.wantCalls == 1 {
					want := []string{verb, "nginx.service"}
					if got := r.calls[0]; got.name != "systemctl" || !equalArgs(got.args, want) {
						t.Errorf("call = %+v, want systemctl %v", got, want)
					}
				}
			})
		}
	}
}

func TestSystemdRefusesItsOwnUnit(t *testing.T) {
	tests := []struct {
		name    string
		cgroup  string
		verb    string
		unit    string
		refused bool
	}{
		{"stop with suffix", "agent_unit", "stop", "machinator-agent.service", true},
		{"stop without suffix", "agent_unit", "stop", "machinator-agent", true},
		{"disable with suffix", "agent_unit", "disable", "machinator-agent.service", true},
		{"disable without suffix", "agent_unit", "disable", "machinator-agent", true},
		{"start is not refused", "agent_unit", "start", "machinator-agent.service", false},
		{"enable is not refused", "agent_unit", "enable", "machinator-agent.service", false},
		{"restart is not refused", "agent_unit", "restart", "machinator-agent.service", false},
		{"another unit", "agent_unit", "stop", "nginx.service", false},
		{"an agent in another unit", "other_unit", "stop", "machinator-agent.service", false},
		{"an agent in a container scope", "container_scope", "stop", "machinator-agent.service", false},
		{"an empty file", "empty", "stop", "machinator-agent.service", false},
		{"a missing file", "missing", "stop", "machinator-agent.service", false},
		{"no path", "", "stop", "machinator-agent.service", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if tt.cgroup != "" {
				path = "testdata/cgroup/" + tt.cgroup
			}
			key := "systemctl " + tt.verb + " " + tt.unit
			r := &fakeRunner{resp: map[string]fakeResp{key: {output: []byte("ok")}}}
			s := NewSystemdWith(r, SystemdOptions{CgroupPath: path})
			verbs := map[string]func(context.Context, string) (string, error){
				"start": s.Start, "stop": s.Stop, "enable": s.Enable, "disable": s.Disable, "restart": s.Restart,
			}
			_, err := verbs[tt.verb](context.Background(), tt.unit)
			if tt.refused {
				if !errors.Is(err, ErrOwnUnit) || err.Error() != "refused: the agent's own unit" {
					t.Errorf("err = %v, want ErrOwnUnit", err)
				}
				if len(r.calls) != 0 {
					t.Errorf("calls = %d, want 0: systemctl must not run", len(r.calls))
				}
				return
			}
			if err != nil || len(r.calls) != 1 {
				t.Errorf("err = %v, calls = %d, want it run once", err, len(r.calls))
			}
		})
	}
}
