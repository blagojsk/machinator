package sshmode

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// gatherFiles is every file a report reads that does not belong to one
// process. They are this package's own constants — a caller never names a
// path here — and the script below quotes each of them as a single word.
var gatherFiles = []string{
	"/proc/stat",
	"/proc/meminfo",
	"/proc/loadavg",
	"/proc/uptime",
	"/proc/mounts",
	"/proc/net/dev",
	"/proc/net/tcp",
	"/proc/net/tcp6",
	"/proc/net/udp",
	"/proc/net/udp6",
	"/etc/os-release",
	"/etc/passwd",
}

// The two roots a gathered file is sorted into, matching the two fs.FS
// collect.Host is built with. A record names its file as "<root>/<name>" —
// the name it has inside its filesystem, not the path it was read from, so
// nothing downstream has to know where the script looked.
const (
	procRoot = "proc"
	etcRoot  = "etc"
)

// dockerSocket is where the Docker daemon listens on the remote host. It is
// forwarded, never opened: the hub asks the SSH connection for a stream to
// this path and speaks HTTP down it.
const dockerSocket = "/var/run/docker.sock"

// The record headers the script emits. Everything but a file is one fixed
// word, so a header is either "f <path>" or one of these.
const (
	headerFile     = "f "
	headerFDs      = "fd"
	headerDF       = "df"
	headerHostname = "hostname"
	headerKernel   = "kernel"
	headerArch     = "arch"
	headerEnd      = "end"
)

// gatherScript is what one report costs on the remote host: a single exec
// request that reads everything internal/collect wants, rather than one
// request per file.
//
// The framing is a separator instead of a length prefix because /proc files
// stat as zero bytes: nothing can say how long one is before it has been
// read, and reading it twice would read two different moments. So each
// record is "<nonce> <header>\n<content>\n", and the parser splits on
// "\n<nonce> ". The newline the script prints after a file's content is the
// separator's own first byte, so what arrives between two separators is the
// file's bytes exactly — the NULs in /proc/<pid>/cmdline included. The nonce
// is 16 random bytes this gather rolled, which is what makes "content the
// separator cannot contain" a fact rather than a hope.
//
// POSIX sh and nothing beyond cat, ls, df and uname, because a host running
// busybox has to be able to answer it. It is run through /bin/sh explicitly:
// an exec request is handed to the account's login shell, and that is not
// always one that would understand this.
const gatherScript = `B='@@NONCE@@'
e() { printf '%s %s\n' "$B" "$1"; }
f() { if [ -r "$2" ]; then e "f $1"; cat "$2" 2>/dev/null; printf '\n'; fi; }
@@FILES@@
` + pidLoopScript + `e ` + headerFDs + `; ls -l /proc/[0-9]*/fd/ 2>/dev/null; printf '\n'
e ` + headerDF + `; df -Pk 2>/dev/null; printf '\n'
e ` + headerHostname + `; uname -n 2>/dev/null; printf '\n'
e ` + headerKernel + `; uname -r 2>/dev/null; printf '\n'
e ` + headerArch + `; uname -m 2>/dev/null; printf '\n'
e ` + headerEnd + `
`

// pidLoopScript is the /proc/<pid> portion of gatherScript, its own constant
// so a test can run just this fragment against a directory standing in for
// /proc, rather than the whole script's files, df and uname besides. SELF is
// the shell running the script itself, which /proc/[0-9]* always includes:
// without skipping it, every report would carry one process that exits the
// moment the script's last command finishes and is therefore already gone
// by the time the report is stored -- guaranteed to survive the top-20
// selection on a host with fewer than 20 processes, and able to displace a
// real one otherwise.
const pidLoopScript = `SELF=$$
for d in /proc/[0-9]*; do
p=${d##*/}
[ "$p" = "$SELF" ] && continue
f "proc/$p/stat" "$d/stat"
f "proc/$p/status" "$d/status"
f "proc/$p/cmdline" "$d/cmdline"
done
`

// snapshot is one gather's worth of a remote host: the two filesystems the
// collectors read through, and the facts that are not files in either.
type snapshot struct {
	proc  *memFS
	etc   *memFS
	facts facts
}

// facts is collect.System's answers for one gather.
type facts struct {
	hostname string
	kernel   string
	arch     string
	cpus     int
	usage    map[string]space
}

// space is one filesystem's size as df reported it.
type space struct {
	total uint64
	used  uint64
}

// gather runs the script once and turns what comes back into a snapshot. An
// error here means the session failed or the stream was cut short, both of
// which the caller reads as "this connection is finished" — never as a host
// that has nothing to report, which is an empty snapshot and not an error.
func gather(ctx context.Context, cl *ssh.Client) (*snapshot, error) {
	nonce, err := newNonce()
	if err != nil {
		return nil, err
	}
	script := strings.Replace(gatherScript, "@@NONCE@@", nonce, 1)
	script = strings.Replace(script, "@@FILES@@", fileLines(), 1)

	var out bytes.Buffer
	// Only stdout: a permission error on one /proc entry writes to stderr,
	// and mixing that into the stream would put text between two separators
	// that no file put there.
	if err := runSession(ctx, cl, shellCommand("/bin/sh", "-c", script), &out, io.Discard); err != nil {
		return nil, fmt.Errorf("sshmode: gather: %w", err)
	}
	return parseGather(out.Bytes(), nonce)
}

// fileLines is gatherFiles as the script's own calls, one per line: the
// name the file has inside its filesystem, then the path to read it from.
func fileLines() string {
	var b strings.Builder
	for _, p := range gatherFiles {
		b.WriteString("f " + shellQuote(strings.TrimPrefix(p, "/")) + " " + shellQuote(p) + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// newNonce rolls this gather's record separator.
func newNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("sshmode: nonce: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// parseGather splits the stream into records and builds the snapshot. The
// first record need not start at byte 0: a login shell with an unguarded
// echo in .bashrc or /etc/ssh/sshrc writes its own text ahead of anything
// the script prints, and that preamble cannot contain the nonce by
// construction, so the first occurrence of "<nonce> " is unambiguously the
// script's own first record and everything before it is discarded. The
// stream still has to end with the "end" record: a session the remote host
// killed halfway through would otherwise be read as a host whose processes
// had all disappeared, and the hub would diff a truncated report against a
// whole one.
func parseGather(stream []byte, nonce string) (*snapshot, error) {
	prefix := []byte(nonce + " ")
	start := bytes.Index(stream, prefix)
	if start < 0 {
		return nil, fmt.Errorf("sshmode: gather: no record found in %d bytes", len(stream))
	}
	records := bytes.Split(stream[start+len(prefix):], []byte("\n"+nonce+" "))

	procFiles := make(map[string][]byte)
	etcFiles := make(map[string][]byte)
	links := make(map[string]string)
	f := facts{usage: make(map[string]space)}
	ended := false

	for _, record := range records {
		head, content, _ := bytes.Cut(record, []byte("\n"))
		header := string(head)
		switch {
		case strings.HasPrefix(header, headerFile):
			root, name, found := strings.Cut(strings.TrimPrefix(header, headerFile), "/")
			if !found {
				continue
			}
			switch root {
			case procRoot:
				procFiles[name] = content
			case etcRoot:
				etcFiles[name] = content
			}
		case header == headerFDs:
			for name, target := range parseFDListing(string(content)) {
				links[name] = target
			}
		case header == headerDF:
			f.usage = parseDF(string(content))
		case header == headerHostname:
			f.hostname = firstLine(content)
		case header == headerKernel:
			f.kernel = firstLine(content)
		case header == headerArch:
			f.arch = goArch(firstLine(content))
		case header == headerEnd:
			ended = true
		}
	}
	if !ended {
		return nil, fmt.Errorf("sshmode: gather: the stream ended before the host did")
	}
	f.cpus = countCPUs(procFiles["stat"])
	return &snapshot{
		proc:  newMemFS(procFiles, links),
		etc:   newMemFS(etcFiles, nil),
		facts: f,
	}, nil
}

// firstLine is a one-line command's output without its newline.
func firstLine(content []byte) string {
	line, _, _ := bytes.Cut(content, []byte("\n"))
	return strings.TrimSpace(string(line))
}

// countCPUs counts /proc/stat's per-CPU lines. It is where an SSH host's CPU
// count comes from, because runtime.NumCPU would count the hub's.
func countCPUs(stat []byte) int {
	n := 0
	for _, line := range strings.Split(string(stat), "\n") {
		name, _, _ := strings.Cut(line, " ")
		// "cpu" alone is every CPU's counters added up, and the numbered
		// lines beneath it are the CPUs themselves.
		index, ok := strings.CutPrefix(name, "cpu")
		if !ok || index == "" {
			continue
		}
		if _, err := strconv.Atoi(index); err == nil {
			n++
		}
	}
	return n
}

// unameArch maps what `uname -m` calls an architecture to what GOARCH calls
// it, because model.HostInfo.Arch has always been a GOARCH name and an agent
// host reports one. A machine this does not name reports what it called
// itself, which is more useful than an empty string.
var unameArch = map[string]string{
	"x86_64":  "amd64",
	"amd64":   "amd64",
	"aarch64": "arm64",
	"arm64":   "arm64",
	"armv6l":  "arm",
	"armv7l":  "arm",
	"i386":    "386",
	"i486":    "386",
	"i586":    "386",
	"i686":    "386",
}

func goArch(machine string) string {
	if arch, ok := unameArch[machine]; ok {
		return arch
	}
	return machine
}

// parseFDListing turns one `ls -l` over every process's fd directory into
// the symlinks collect.Host.Listeners reads to name a socket's owner, keyed
// by their path inside the /proc filesystem.
//
// ls is what makes this one command instead of one readlink per descriptor,
// and its long format is the same on coreutils and busybox in the two places
// this depends on: a directory's listing is introduced by its own path
// followed by a colon, and a symlink's row carries " -> " between its name
// and its target.
func parseFDListing(listing string) map[string]string {
	links := make(map[string]string)
	pid := ""
	for _, line := range strings.Split(listing, "\n") {
		left, target, found := strings.Cut(line, " -> ")
		if !found {
			// Every line that is not a symlink's row is either a header,
			// which changes whose descriptors follow, or noise between two
			// listings. A header this cannot read a pid out of -- /proc/self,
			// most often -- must still end the previous process's rows, or
			// its descriptors would be attributed to that one.
			if p, ok := fdListingHeader(line); ok {
				pid = p
			}
			continue
		}
		if pid == "" {
			continue
		}
		fields := strings.Fields(left)
		if len(fields) == 0 {
			continue
		}
		links[pid+"/fd/"+fields[len(fields)-1]] = target
	}
	return links
}

// fdListingHeader reads the pid out of a "/proc/123/fd/:" line. It reports
// whether the line introduces a directory at all, and the pid separately —
// a header for a directory with no numbered process behind it changes whose
// rows follow just as much as one with.
func fdListingHeader(line string) (pid string, header bool) {
	dir, ok := strings.CutSuffix(strings.TrimSpace(line), ":")
	if !ok {
		return "", false
	}
	dir, ok = strings.CutSuffix(strings.TrimSuffix(dir, "/"), "/fd")
	if !ok {
		return "", false
	}
	pid = path.Base(dir)
	if _, err := strconv.Atoi(pid); err != nil {
		return "", true
	}
	return pid, true
}

// parseDF turns `df -Pk` into what statfs answers locally: one filesystem's
// total and used bytes, keyed by where it is mounted. -P is what guarantees
// one line per filesystem however long its device name is, and -k what makes
// the two counts 1024-byte blocks rather than something the environment
// decides.
//
// df's Used column is total minus free, reserved blocks included, which is
// the same figure collect's own statfs computes — not the Available column,
// which excludes what only root may use.
func parseDF(out string) map[string]space {
	usage := make(map[string]space)
	for i, line := range strings.Split(out, "\n") {
		if i == 0 {
			continue // the header names the columns
		}
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		blocks, err1 := strconv.ParseUint(fields[1], 10, 64)
		used, err2 := strconv.ParseUint(fields[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		// A mount point with spaces in it comes back unescaped, so
		// everything after the capacity column is the path.
		mount := strings.Join(fields[5:], " ")
		usage[mount] = space{total: blocks * 1024, used: used * 1024}
	}
	return usage
}
