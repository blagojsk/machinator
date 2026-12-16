package collect

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestHostInfo(t *testing.T) {
	h := NewHost(os.DirFS("testdata/proc"), os.DirFS("testdata/etc"), "/", LocalSystem{})
	info := h.Info("v1.2.3")

	if want := "Ubuntu 22.04.3 LTS"; info.OS != want {
		t.Errorf("OS = %q, want %q", info.OS, want)
	}
	if want := uint64(16384000) * 1024; info.MemTotal != want {
		t.Errorf("MemTotal = %d, want %d", info.MemTotal, want)
	}
	if info.Arch != runtime.GOARCH {
		t.Errorf("Arch = %q, want %q", info.Arch, runtime.GOARCH)
	}
	if info.CPUs != runtime.NumCPU() {
		t.Errorf("CPUs = %d, want %d", info.CPUs, runtime.NumCPU())
	}
	if info.AgentVersion != "v1.2.3" {
		t.Errorf("AgentVersion = %q, want %q", info.AgentVersion, "v1.2.3")
	}

	wantUptime := time.Duration(100000.5 * float64(time.Second))
	wantBoot := time.Now().Add(-wantUptime)
	if diff := info.BootTime.Sub(wantBoot); diff < -5*time.Second || diff > 5*time.Second {
		t.Errorf("BootTime = %v, want close to %v", info.BootTime, wantBoot)
	}
}

func TestHostInfoMissingRoot(t *testing.T) {
	h := NewHost(os.DirFS("testdata/no-such-proc"), os.DirFS("testdata/no-such-etc"), "/no/such/root", LocalSystem{})
	info := h.Info("v1")

	if info.OS != "" {
		t.Errorf("OS = %q, want empty", info.OS)
	}
	if info.MemTotal != 0 {
		t.Errorf("MemTotal = %d, want 0", info.MemTotal)
	}
	if !info.BootTime.IsZero() {
		t.Errorf("BootTime = %v, want zero", info.BootTime)
	}
	if info.AgentVersion != "v1" {
		t.Errorf("AgentVersion = %q, want %q", info.AgentVersion, "v1")
	}
}

func TestSampleMetrics(t *testing.T) {
	h := NewHost(os.DirFS("testdata/proc"), os.DirFS("testdata/etc"), "/", LocalSystem{})
	s := h.Sample(time.Now())

	wantMemTotal := uint64(16384000) * 1024
	wantMemAvail := uint64(10240000) * 1024
	if s.MemTotal != wantMemTotal {
		t.Errorf("MemTotal = %d, want %d", s.MemTotal, wantMemTotal)
	}
	if want := wantMemTotal - wantMemAvail; s.MemUsed != want {
		t.Errorf("MemUsed = %d, want %d", s.MemUsed, want)
	}

	wantSwapTotal := uint64(2097152) * 1024
	wantSwapFree := uint64(1048576) * 1024
	if s.SwapTotal != wantSwapTotal {
		t.Errorf("SwapTotal = %d, want %d", s.SwapTotal, wantSwapTotal)
	}
	if want := wantSwapTotal - wantSwapFree; s.SwapUsed != want {
		t.Errorf("SwapUsed = %d, want %d", s.SwapUsed, want)
	}

	if s.Load1 != 0.52 || s.Load5 != 0.58 || s.Load15 != 0.59 {
		t.Errorf("load = %v/%v/%v, want 0.52/0.58/0.59", s.Load1, s.Load5, s.Load15)
	}

	wantRx := uint64(987654321 + 1000000)
	wantTx := uint64(123456789 + 500000)
	if s.NetRx != wantRx {
		t.Errorf("NetRx = %d, want %d (lo must be excluded)", s.NetRx, wantRx)
	}
	if s.NetTx != wantTx {
		t.Errorf("NetTx = %d, want %d (lo must be excluded)", s.NetTx, wantTx)
	}

	// "/" is a real filesystem on the machine running the test, so the exact
	// numbers are not fixture-controlled; only their presence is.
	if s.DiskTotal == 0 {
		t.Error("DiskTotal = 0, want a real filesystem size")
	}

	// testdata/proc/mounts names "/" (a real path on the machine running the
	// test) as ext4, plus several paths that do not exist here (the fixture
	// is shared with TestParseMounts, which never statfs's anything); only
	// "/" survives readMounts's statfs step.
	if len(s.Mounts) != 1 || s.Mounts[0].Path != "/" || s.Mounts[0].FSType != "ext4" {
		t.Errorf("Mounts = %+v, want exactly one entry for \"/\" (ext4)", s.Mounts)
	}
	if s.Mounts[0].Total == 0 {
		t.Error("Mounts[0].Total = 0, want a real filesystem size")
	}
}

func TestSampleMissingRoot(t *testing.T) {
	h := NewHost(os.DirFS("testdata/no-such-proc"), os.DirFS("testdata/etc"), "/no/such/root", LocalSystem{})
	s := h.Sample(time.Now())

	if s.CPUPercent != 0 {
		t.Errorf("CPUPercent = %v, want 0", s.CPUPercent)
	}
	if s.MemTotal != 0 || s.MemUsed != 0 {
		t.Errorf("mem = %d/%d, want 0/0", s.MemUsed, s.MemTotal)
	}
	if s.Load1 != 0 || s.Load5 != 0 || s.Load15 != 0 {
		t.Errorf("load = %v/%v/%v, want 0/0/0", s.Load1, s.Load5, s.Load15)
	}
	if s.NetRx != 0 || s.NetTx != 0 {
		t.Errorf("net = %d/%d, want 0/0", s.NetRx, s.NetTx)
	}
	if s.DiskTotal != 0 || s.DiskUsed != 0 {
		t.Errorf("disk = %d/%d, want 0/0", s.DiskUsed, s.DiskTotal)
	}
	if len(s.Mounts) != 0 {
		t.Errorf("Mounts = %+v, want none when there is no /proc to read", s.Mounts)
	}
}

// TestParseMounts drives the pure parsing and filtering logic against
// testdata/proc/mounts without touching statfs at all, so every case --
// virtual filesystems skipped, fuse.zfs kept, a bind-mounted device deduped
// -- is asserted independently of what happens to exist on the machine
// running the test.
func TestParseMounts(t *testing.T) {
	data, err := os.ReadFile("testdata/proc/mounts")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	got := parseMounts(data)

	want := []mountCandidate{
		{device: "fuse.zfs", path: "/pool/data", fstype: "fuse.zfs"},
		{device: "/dev/sda1", path: "/", fstype: "ext4"},
		{device: "/dev/sda2", path: "/data", fstype: "xfs"}, // /data-bind is the same device and must not appear
		{device: "/dev/sdb1", path: "/mnt/backup", fstype: "btrfs"},
	}
	if len(got) != len(want) {
		t.Fatalf("parseMounts = %+v, want %d candidates", got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidate %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseMountsEmpty(t *testing.T) {
	if got := parseMounts(nil); len(got) != 0 {
		t.Errorf("parseMounts(nil) = %+v, want none", got)
	}
}

// TestSampleCPUPercent drives one Host through two reports, the second
// against a rewritten /proc/stat, and checks the reported delta. The first
// call has no history to compare against and must report 0.
func TestSampleCPUPercent(t *testing.T) {
	procDir := filepath.Join(t.TempDir(), "proc")
	if err := copyDir(t, "testdata/proc", procDir); err != nil {
		t.Fatalf("copyDir: %v", err)
	}
	h := NewHost(os.DirFS(procDir), os.DirFS("testdata/etc"), "/", LocalSystem{})

	first := h.Sample(time.Now())
	if first.CPUPercent != 0 {
		t.Errorf("first CPUPercent = %v, want 0", first.CPUPercent)
	}

	// user nice system idle iowait irq softirq steal, chosen so the busy
	// and total deltas over the first fixture are easy to hand-check:
	// busy2 = 200+300+400+20+30+10 = 960, total2 = 960+500+60 = 1520
	// vs busy1 = 635, total1 = 1085 -> delta busy 325, delta total 435.
	const stat2 = "cpu  200 300 400 500 60 20 30 10 0 0\n"
	if err := os.WriteFile(filepath.Join(procDir, "stat"), []byte(stat2), 0o600); err != nil {
		t.Fatalf("rewrite stat: %v", err)
	}

	second := h.Sample(time.Now())
	want := 325.0 / 435.0 * 100
	if math.Abs(second.CPUPercent-want) > 1e-9 {
		t.Errorf("second CPUPercent = %v, want %v", second.CPUPercent, want)
	}
}

// copyDir recursively copies src into dst so a test can mutate a fixture
// tree without touching the checked-in testdata. A symlink -- the fd
// fixtures under testdata/proc/<pid>/fd, standing in for /proc's own
// socket:[inode] entries -- is recreated as a symlink with the same target
// rather than read: several of those targets name no real file at all, and
// os.ReadFile on one would fail the copy instead of preserving it.
func copyDir(t *testing.T, src, dst string) error {
	t.Helper()
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case d.Type()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o600)
		}
	})
}
