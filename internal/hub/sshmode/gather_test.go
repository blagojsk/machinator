package sshmode

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/v2/internal/hub/sshmode/sshtest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The fixture's own numbers, so an assertion says what it is checking rather
// than repeating a product of two constants.
const (
	fixtureMemTotalKB = 16384000
	fixtureMemAvailKB = 10240000
	fixtureRootKB     = 41943040
	fixtureRootUsedKB = 20971520
)

// fakeHostRecord is the host row that points at f.
func fakeHostRecord(t *testing.T, f *sshtest.Host, pin string) model.Host {
	t.Helper()
	address, _, found := strings.Cut(f.Addr, ":")
	if !found {
		t.Fatalf("address %q has no port", f.Addr)
	}
	return model.Host{
		ID: "aaaa1111", OrgID: "00000000", Name: "web-1", Mode: model.ModeSSH,
		SSHAddress: address, SSHUser: "deploy", SSHPort: f.Port,
		SSHKeyPath: f.ClientKeyPath, SSHHostKey: pin,
	}
}

// connect dials the fake host and closes the connection when the test ends.
func connect(t *testing.T, f *sshtest.Host, pin string) *ssh.Client {
	t.Helper()
	client, _, err := dial(t.Context(), fakeHostRecord(t, f, pin), 10*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestGather(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	snap, err := gather(t.Context(), connect(t, f, ""))
	if err != nil {
		t.Fatalf("gather: %v", err)
	}

	t.Run("facts", func(t *testing.T) {
		if snap.facts.hostname != "web-1.example.net" {
			t.Errorf("hostname = %q, want web-1.example.net", snap.facts.hostname)
		}
		if snap.facts.kernel != "6.8.0-45-generic" {
			t.Errorf("kernel = %q, want 6.8.0-45-generic", snap.facts.kernel)
		}
		if snap.facts.arch != "arm64" {
			t.Errorf("arch = %q, want arm64 (uname says aarch64)", snap.facts.arch)
		}
		if snap.facts.cpus != 1 {
			t.Errorf("cpus = %d, want 1", snap.facts.cpus)
		}
		root, ok := snap.facts.usage["/"]
		if !ok {
			t.Fatalf("no usage for /, got %v", snap.facts.usage)
		}
		if root.total != fixtureRootKB*1024 || root.used != fixtureRootUsedKB*1024 {
			t.Errorf("usage / = %+v, want total %d used %d", root, fixtureRootKB*1024, fixtureRootUsedKB*1024)
		}
	})

	t.Run("files", func(t *testing.T) {
		for _, name := range []string{"stat", "meminfo", "loadavg", "uptime", "mounts", "net/dev", "net/tcp", "1000/stat"} {
			if _, err := fs.ReadFile(snap.proc, name); err != nil {
				t.Errorf("proc %s: %v", name, err)
			}
		}
		release, err := fs.ReadFile(snap.etc, "os-release")
		if err != nil {
			t.Fatalf("etc os-release: %v", err)
		}
		if !strings.Contains(string(release), "Ubuntu 22.04.3 LTS") {
			t.Errorf("os-release = %q, want it to name Ubuntu 22.04.3 LTS", release)
		}
	})

	t.Run("cmdline keeps its NULs", func(t *testing.T) {
		// The one file a report reads that is not text. It is what the
		// framing exists for: a length prefix is impossible against /proc,
		// and anything line-oriented would lose the separators.
		cmdline, err := fs.ReadFile(snap.proc, "1000/cmdline")
		if err != nil {
			t.Fatalf("read cmdline: %v", err)
		}
		if want := 3; strings.Count(string(cmdline), "\x00") != want {
			t.Errorf("cmdline = %q, want %d NUL separators", cmdline, want)
		}
	})

	t.Run("descriptors", func(t *testing.T) {
		target, err := fs.ReadLink(snap.proc, "1000/fd/3")
		if err != nil {
			t.Fatalf("readlink 1000/fd/3: %v", err)
		}
		if target != "socket:[10001]" {
			t.Errorf("1000/fd/3 -> %q, want socket:[10001]", target)
		}
		entries, err := fs.ReadDir(snap.proc, "1000/fd")
		if err != nil {
			t.Fatalf("readdir 1000/fd: %v", err)
		}
		if len(entries) < 4 {
			t.Errorf("1000/fd has %d entries, want the fixture's four", len(entries))
		}
	})
}

func TestGatherOnADeadConnection(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	client := connect(t, f, "")
	client.Close()
	if _, err := gather(t.Context(), client); err == nil {
		t.Fatal("gather over a closed connection returned no error")
	}
}

func TestParseGather(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	record := func(header, content string) string {
		return nonce + " " + header + "\n" + content + "\n"
	}

	t.Run("content survives whatever it contains", func(t *testing.T) {
		// A file that ends without a newline, one that contains NULs, and
		// one whose own text spells the nonce without the separator around
		// it: all three are what a length prefix would have handled and a
		// weaker separator would not.
		body := "a\x00b\x00c"
		stream := record("f proc/stat", "cpu  1 2 3 4 5 6 7 8\ncpu0 1 2 3 4 5 6 7 8") +
			record("f proc/1/cmdline", body) +
			record("f etc/os-release", "PRETTY_NAME=\"nonce "+nonce+" inside\"") +
			nonce + " end\n"

		snap, err := parseGather([]byte(stream), nonce)
		if err != nil {
			t.Fatalf("parseGather: %v", err)
		}
		got, err := fs.ReadFile(snap.proc, "1/cmdline")
		if err != nil {
			t.Fatalf("read cmdline: %v", err)
		}
		if string(got) != body {
			t.Errorf("cmdline = %q, want %q", got, body)
		}
		release, err := fs.ReadFile(snap.etc, "os-release")
		if err != nil {
			t.Fatalf("read os-release: %v", err)
		}
		if !strings.Contains(string(release), nonce) {
			t.Errorf("os-release = %q, want the nonce kept as content", release)
		}
		if snap.facts.cpus != 1 {
			t.Errorf("cpus = %d, want 1", snap.facts.cpus)
		}
	})

	t.Run("a truncated stream is an error", func(t *testing.T) {
		stream := record("f proc/stat", "cpu  1 2 3 4 5 6 7 8")
		if _, err := parseGather([]byte(stream), nonce); err == nil {
			t.Fatal("a stream with no end record parsed without error")
		}
	})

	t.Run("something else entirely is an error", func(t *testing.T) {
		if _, err := parseGather([]byte("bash: cat: command not found\n"), nonce); err == nil {
			t.Fatal("a stream with no record at all parsed without error")
		}
	})

	t.Run("a preamble before the first record is discarded", func(t *testing.T) {
		// A login shell with an unguarded echo in .bashrc, or a message of
		// the day some sshd configurations still print for a non-interactive
		// exec, writes ahead of anything the script prints. None of it can
		// contain the nonce, so it must not stop the stream from parsing.
		preambles := []string{
			"",
			"Welcome to Ubuntu 22.04 LTS\n",
			"bash: warning: setlocale: LC_ALL: cannot change locale\nlast login: Tue\n",
		}
		for _, preamble := range preambles {
			stream := preamble +
				record("f proc/stat", "cpu  1 2 3 4 5 6 7 8\ncpu0 1 2 3 4 5 6 7 8") +
				nonce + " end\n"
			snap, err := parseGather([]byte(stream), nonce)
			if err != nil {
				t.Fatalf("parseGather with preamble %q: %v", preamble, err)
			}
			if snap.facts.cpus != 1 {
				t.Errorf("preamble %q: cpus = %d, want 1", preamble, snap.facts.cpus)
			}
		}
	})
}

func TestParseDF(t *testing.T) {
	const out = `Filesystem     1024-blocks      Used Available Capacity Mounted on
/dev/sda1         41943040  20971520  18874368      53% /
/dev/sdb1        209715200  10485760 199229440       5% /mnt/my backup
tmpfs                 1024         0      1024       0%
`
	usage := parseDF(out)
	if got, want := usage["/"], (space{total: 41943040 * 1024, used: 20971520 * 1024}); got != want {
		t.Errorf("usage / = %+v, want %+v", got, want)
	}
	if _, ok := usage["/mnt/my backup"]; !ok {
		t.Errorf("a mount point with a space in it was lost: %v", usage)
	}
	if len(usage) != 2 {
		t.Errorf("usage has %d entries, want 2 -- the short row names no mount", len(usage))
	}
}

func TestParseFDListing(t *testing.T) {
	const listing = `/proc/1/fd/:
total 0
lrwx------ 1 root root 64 May  1 10:00 0 -> /dev/null
lrwx------ 1 root root 64 May  1 10:00 3 -> socket:[10001]

/proc/4242/fd/:
total 0
lrwx------ 1 root root 64 May  1 10:00 7 -> socket:[10002]

/proc/self/fd/:
lrwx------ 1 root root 64 May  1 10:00 1 -> socket:[99999]
`
	links := parseFDListing(listing)
	want := map[string]string{
		"1/fd/0":    "/dev/null",
		"1/fd/3":    "socket:[10001]",
		"4242/fd/7": "socket:[10002]",
	}
	if len(links) != len(want) {
		t.Errorf("links = %v, want %v", links, want)
	}
	for name, target := range want {
		if links[name] != target {
			t.Errorf("links[%q] = %q, want %q", name, links[name], target)
		}
	}
}

func TestGoArch(t *testing.T) {
	tests := []struct{ machine, want string }{
		{"x86_64", "amd64"},
		{"aarch64", "arm64"},
		{"armv7l", "arm"},
		{"i686", "386"},
		{"riscv64", "riscv64"},
	}
	for _, tt := range tests {
		t.Run(tt.machine, func(t *testing.T) {
			if got := goArch(tt.machine); got != tt.want {
				t.Errorf("goArch(%q) = %q, want %q", tt.machine, got, tt.want)
			}
		})
	}
}

func TestCountCPUs(t *testing.T) {
	tests := []struct {
		name string
		stat string
		want int
	}{
		{"one", "cpu  1 2\ncpu0 1 2\nintr 3\n", 1},
		{"four", "cpu  1 2\ncpu0 1 2\ncpu1 1 2\ncpu2 1 2\ncpu3 1 2\n", 4},
		{"none", "intr 3\nctxt 4\n", 0},
		{"empty", "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := countCPUs([]byte(tt.stat)); got != tt.want {
				t.Errorf("countCPUs = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestPidLoopScriptExcludesItself is the case a review caught: /proc/[0-9]*
// always includes the shell currently running the gather script, which has
// already exited by the time the report is stored. pidLoopScript's "/proc/"
// is absolute, the same way it has to be for a real exec request whose
// working directory is whatever the account's login shell starts in, so a
// plain "cd" into a fixture directory does not redirect it -- the pattern
// stays literal and the loop matches nothing. This substitutes the fixture
// directory for "/proc/" the same way sshtest rewrites a whole gather
// script, and adds a directory for the shell's own $$ before the loop runs,
// standing in for the process still running when a real /proc's loop
// reaches it.
func TestPidLoopScriptExcludesItself(t *testing.T) {
	dir := t.TempDir()
	procDir := filepath.Join(dir, "proc")
	for _, pid := range []string{"111", "222"} {
		if err := os.MkdirAll(filepath.Join(procDir, pid), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", pid, err)
		}
	}

	script := `mkdir -p ` + shellQuote(procDir) + `/$$
f() { echo "seen $1"; }
` + strings.Replace(pidLoopScript, "/proc/", shellQuote(procDir)+"/", 1)

	out, err := exec.Command("/bin/sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("sh: %v\n%s", err, out)
	}
	got := string(out)
	for _, pid := range []string{"111", "222"} {
		if want := "seen proc/" + pid + "/stat"; !strings.Contains(got, want) {
			t.Errorf("output missing %q, got %q", want, got)
		}
	}
	// Three f calls (stat, status, cmdline) for each of the two fixture pids,
	// and none for the shell's own -- any more than 6 means the self-skip
	// let something through.
	if n := strings.Count(got, "seen proc/"); n != 6 {
		t.Errorf("the loop visited %d files, want exactly 6\noutput:\n%s", n, got)
	}
}

// TestSwapFSBeforeFirstGather checks the one moment a collector can read
// through a connection that has gathered nothing: absence, not a panic.
func TestSwapFSBeforeFirstGather(t *testing.T) {
	var s swapFS
	if _, err := fs.ReadFile(&s, "stat"); err == nil {
		t.Fatal("reading before the first gather returned no error")
	}
	entries, err := fs.ReadDir(&s, ".")
	if err != nil {
		t.Fatalf("readdir before the first gather: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("readdir = %v, want none", entries)
	}
}
