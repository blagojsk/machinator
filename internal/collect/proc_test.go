package collect

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// TestProcesses drives Host.Processes against the three-pid fixture: two
// ordinary processes (1000 nginx, 3000 sidecar) and a kernel thread (2000
// kthreadd) with no cmdline. The first call has no previous sample to diff
// against, so every CPUPercent is 0, exactly as Sample's own CPUPercent is
// on a Host's first call.
func TestProcesses(t *testing.T) {
	h := NewHost(os.DirFS("testdata/proc"), os.DirFS("testdata/etc"), "/", LocalSystem{})
	procs := h.Processes(time.Now())

	if len(procs) != 3 {
		t.Fatalf("Processes = %+v, want 3 (1000, 2000, 3000)", procs)
	}

	byID := map[int]int{}
	for i, p := range procs {
		byID[p.PID] = i
	}

	i, ok := byID[1000]
	if !ok {
		t.Fatal("pid 1000 (nginx) not found")
	}
	n := procs[i]
	if n.PPID != 1 {
		t.Errorf("nginx PPID = %d, want 1", n.PPID)
	}
	if n.User != "www-data" {
		t.Errorf("nginx User = %q, want %q (uid 33 resolved through testdata/etc/passwd)", n.User, "www-data")
	}
	if want := "nginx: master process /usr/sbin/nginx -g daemon off;"; n.Command != want {
		t.Errorf("nginx Command = %q, want %q", n.Command, want)
	}
	if n.CPUPercent != 0 {
		t.Errorf("nginx CPUPercent = %v, want 0 on the first sample", n.CPUPercent)
	}
	if want := uint64(8192 * 1024); n.RSS != want {
		t.Errorf("nginx RSS = %d, want %d (8192 kB)", n.RSS, want)
	}
	// starttime is 12345 ticks (at 100/s) after boot, and boot is
	// uptime-before-now -- both derived the same way TestHostInfo checks
	// BootTime, so the assertion allows the same few seconds of slack for
	// however long the test itself takes to run.
	uptime := time.Duration(100000.5 * float64(time.Second))
	wantStarted := time.Now().Add(-uptime).Add(123450 * time.Millisecond)
	if diff := n.StartedAt.Sub(wantStarted); diff < -5*time.Second || diff > 5*time.Second {
		t.Errorf("nginx StartedAt = %v, want close to %v", n.StartedAt, wantStarted)
	}

	j, ok := byID[2000]
	if !ok {
		t.Fatal("pid 2000 (kthreadd) not found")
	}
	k := procs[j]
	if k.PPID != 0 {
		t.Errorf("kthreadd PPID = %d, want 0", k.PPID)
	}
	if k.User != "root" {
		t.Errorf("kthreadd User = %q, want %q (uid 0)", k.User, "root")
	}
	if want := "[kthreadd]"; k.Command != want {
		t.Errorf("kthreadd Command = %q, want %q (empty cmdline falls back to bracketed comm)", k.Command, want)
	}
	if k.RSS != 0 {
		t.Errorf("kthreadd RSS = %d, want 0", k.RSS)
	}

	if _, ok := byID[3000]; !ok {
		t.Fatal("pid 3000 (sidecar) not found")
	}
}

func TestProcessesMissingRoot(t *testing.T) {
	h := NewHost(os.DirFS("testdata/no-such-proc"), os.DirFS("testdata/etc"), "/no/such/root", LocalSystem{})
	procs := h.Processes(time.Now())
	if procs == nil {
		t.Fatal("Processes = nil, want a non-nil empty slice when /proc is absent")
	}
	if len(procs) != 0 {
		t.Errorf("Processes = %+v, want none", procs)
	}
}

// TestProcessesCPUPercent drives one Host through two calls to Processes,
// the second against a rewritten system /proc/stat and a rewritten
// /proc/1000/stat, and checks the reported delta -- the per-process
// equivalent of TestSampleCPUPercent.
func TestProcessesCPUPercent(t *testing.T) {
	procDir := filepath.Join(t.TempDir(), "proc")
	if err := copyDir(t, "testdata/proc", procDir); err != nil {
		t.Fatalf("copyDir: %v", err)
	}
	h := NewHost(os.DirFS(procDir), os.DirFS("testdata/etc"), "/", LocalSystem{})

	first := h.Processes(time.Now())
	for _, p := range first {
		if p.CPUPercent != 0 {
			t.Fatalf("first CPUPercent for pid %d = %v, want 0", p.PID, p.CPUPercent)
		}
	}

	// The same rewritten system total TestSampleCPUPercent uses: busy2=960,
	// total2=1520 against the fixture's total1=1085, a delta of 435 ticks.
	const stat2 = "cpu  200 300 400 500 60 20 30 10 0 0\n"
	if err := os.WriteFile(filepath.Join(procDir, "stat"), []byte(stat2), 0o600); err != nil {
		t.Fatalf("rewrite stat: %v", err)
	}
	// nginx's own utime+stime moves from 500+200=700 to 900+300=1200, a delta
	// of 500 ticks.
	const nginxStat2 = "1000 (nginx) S 1 1000 1000 0 -1 4194560 100 0 0 0 900 300 0 0 20 0 1 0 12345 123456789 4567\n"
	if err := os.WriteFile(filepath.Join(procDir, "1000", "stat"), []byte(nginxStat2), 0o600); err != nil {
		t.Fatalf("rewrite pid 1000 stat: %v", err)
	}

	second := h.Processes(time.Now())
	var got float64
	found := false
	for _, p := range second {
		if p.PID == 1000 {
			got = p.CPUPercent
			found = true
		}
	}
	if !found {
		t.Fatal("pid 1000 missing from the second Processes call")
	}
	want := 500.0 / 435.0 * float64(runtime.NumCPU()) * 100
	if diff := got - want; diff < -1e-6 || diff > 1e-6 {
		t.Errorf("second CPUPercent = %v, want %v", got, want)
	}
}

// TestListeners drives Host.Listeners against the fixture's four
// /proc/net/* files and its two owning processes, checking that a LISTEN
// socket is kept, an ESTABLISHED one is not, every UDP socket is kept
// regardless of its state, and each socket's inode resolves to the pid
// whose fd names it -- or to PID 0 when no fd does.
func TestListeners(t *testing.T) {
	h := NewHost(os.DirFS("testdata/proc"), os.DirFS("testdata/etc"), "/", LocalSystem{})
	listeners := h.Listeners()

	byKey := make(map[string]int) // "proto address port" -> index
	for i, l := range listeners {
		byKey[l.Proto+" "+l.Address+" "+strconv.Itoa(l.Port)] = i
	}

	tests := []struct {
		key         string
		wantPID     int
		wantCommand string
	}{
		{"tcp 0.0.0.0 80", 1000, "nginx: master process /usr/sbin/nginx -g daemon off;"},
		{"tcp 127.0.0.1 8080", 3000, "/usr/local/bin/sidecar --port 8080"},
		{"tcp :: 443", 0, ""},
		{"udp 0.0.0.0 68", 1000, "nginx: master process /usr/sbin/nginx -g daemon off;"},
		{"udp 127.0.0.1 53", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			i, ok := byKey[tt.key]
			if !ok {
				t.Fatalf("no listener %q among %+v", tt.key, listeners)
			}
			l := listeners[i]
			if l.PID != tt.wantPID {
				t.Errorf("PID = %d, want %d", l.PID, tt.wantPID)
			}
			if l.Command != tt.wantCommand {
				t.Errorf("Command = %q, want %q", l.Command, tt.wantCommand)
			}
		})
	}

	// The established connection on port 50000 must never appear: only a
	// LISTEN-state TCP socket is a listener.
	for _, l := range listeners {
		if l.Port == 50000 {
			t.Errorf("established connection on port 50000 must be excluded, got %+v", l)
		}
	}
}

func TestListenersMissingRoot(t *testing.T) {
	h := NewHost(os.DirFS("testdata/no-such-proc"), os.DirFS("testdata/etc"), "/no/such/root", LocalSystem{})
	listeners := h.Listeners()
	if listeners == nil {
		t.Fatal("Listeners = nil, want a non-nil empty slice when /proc is absent")
	}
	if len(listeners) != 0 {
		t.Errorf("Listeners = %+v, want none", listeners)
	}
}

// TestListenersPermissionDenied copies the fixture tree and strips every
// permission from pid 3000's fd directory, the way a real /proc looks to an
// agent that is not root and cannot read another user's open files. The
// socket it owns must still be reported -- absence of an owner is not
// absence of the listener -- just with PID 0 and no command, and the read
// overall must not fail.
// deniedFS refuses to list one directory, as the kernel does for everyone but root and the process's own user. A file
// mode would not do: the test may run as root.
type deniedFS struct {
	fs.ReadLinkFS
	dir string
}

func (d deniedFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == d.dir {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrPermission}
	}
	return fs.ReadDir(d.ReadLinkFS, name)
}

func TestListenersPermissionDenied(t *testing.T) {
	procDir := filepath.Join(t.TempDir(), "proc")
	if err := copyDir(t, "testdata/proc", procDir); err != nil {
		t.Fatalf("copyDir: %v", err)
	}

	h := NewHost(deniedFS{os.DirFS(procDir).(fs.ReadLinkFS), "3000/fd"}, os.DirFS("testdata/etc"), "/", LocalSystem{})
	listeners := h.Listeners()

	for _, l := range listeners {
		if l.Proto == "tcp" && l.Address == "127.0.0.1" && l.Port == 8080 {
			if l.PID != 0 {
				t.Errorf("PID = %d, want 0 once pid 3000's fd directory cannot be read", l.PID)
			}
			if l.Command != "" {
				t.Errorf("Command = %q, want empty", l.Command)
			}
			return
		}
	}
	t.Fatalf("listener on 127.0.0.1:8080 not found among %+v", listeners)
}
