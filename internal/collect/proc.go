package collect

import (
	"encoding/hex"
	"io/fs"
	"net"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The readers below take the /proc or /etc filesystem rather than a path to
// it, and name their files the way io/fs names them: relative, with forward
// slashes and no leading one. Locally that filesystem is os.DirFS over the
// real root; in SSH mode it is the snapshot one remote command gathered.

// readProcStat reads the first "cpu" line of /proc/stat and returns busy and
// total jiffies. ok is false when the file is missing or malformed, so a
// caller never has to distinguish "host is idle" from "could not read it".
func readProcStat(proc fs.FS) (busy, total uint64, ok bool) {
	data, err := fs.ReadFile(proc, "stat")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		// user nice system idle iowait irq softirq steal [guest guest_nice]
		if len(fields) < 9 || fields[0] != "cpu" {
			continue
		}
		values := make([]uint64, 8)
		for i := range values {
			v, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return 0, 0, false
			}
			values[i] = v
		}
		user, nice, system, idle, iowait, irq, softirq, steal := values[0], values[1], values[2], values[3], values[4], values[5], values[6], values[7]
		busy = user + nice + system + irq + softirq + steal
		total = busy + idle + iowait
		return busy, total, true
	}
	return 0, 0, false
}

// readMemInfo reads /proc/meminfo and returns MemTotal, MemAvailable,
// SwapTotal and SwapFree in bytes. A key that is absent — an old kernel
// without MemAvailable, for instance — reads back as 0.
func readMemInfo(proc fs.FS) (memTotal, memAvailable, swapTotal, swapFree uint64) {
	data, err := fs.ReadFile(proc, "meminfo")
	if err != nil {
		return 0, 0, 0, 0
	}
	values := make(map[string]uint64)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		n, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		values[key] = n * 1024 // meminfo reports kB regardless of the unit column
	}
	return values["MemTotal"], values["MemAvailable"], values["SwapTotal"], values["SwapFree"]
}

// readLoadAvg reads the three load averages from /proc/loadavg.
func readLoadAvg(proc fs.FS) (load1, load5, load15 float64) {
	data, err := fs.ReadFile(proc, "loadavg")
	if err != nil {
		return 0, 0, 0
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return 0, 0, 0
	}
	load1, _ = strconv.ParseFloat(fields[0], 64)
	load5, _ = strconv.ParseFloat(fields[1], 64)
	load15, _ = strconv.ParseFloat(fields[2], 64)
	return load1, load5, load15
}

// readNetDev reads /proc/net/dev and sums received and transmitted bytes
// across every interface except "lo": the loopback interface reflects
// traffic a host sends to itself, not the network activity a fleet operator
// wants to see.
func readNetDev(proc fs.FS) (rx, tx uint64) {
	data, err := fs.ReadFile(proc, "net/dev")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		iface, rest, found := strings.Cut(line, ":")
		if !found {
			continue // the two header lines carry no colon
		}
		iface = strings.TrimSpace(iface)
		if iface == "" || iface == "lo" {
			continue
		}
		fields := strings.Fields(rest)
		// Receive: bytes packets errs drop fifo frame compressed multicast
		// Transmit starts at the 9th field with its own bytes column.
		if len(fields) < 9 {
			continue
		}
		rxBytes, err1 := strconv.ParseUint(fields[0], 10, 64)
		txBytes, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		rx += rxBytes
		tx += txBytes
	}
	return rx, tx
}

// readUptime reads the first field of /proc/uptime, the seconds since boot.
func readUptime(proc fs.FS) (time.Duration, bool) {
	data, err := fs.ReadFile(proc, "uptime")
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(data))
	if len(fields) < 1 {
		return 0, false
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(seconds * float64(time.Second)), true
}

// readOSRelease reads PRETTY_NAME from /etc/os-release, unquoted.
func readOSRelease(etc fs.FS) string {
	data, err := fs.ReadFile(etc, "os-release")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		value, found := strings.CutPrefix(line, "PRETTY_NAME=")
		if !found {
			continue
		}
		return strings.Trim(value, `"`)
	}
	return ""
}

// diskUsage asks sys for rootPath's total and used bytes.
func diskUsage(sys System, rootPath string) (total, used uint64) {
	total, used, _ = sys.Usage(rootPath)
	return total, used
}

// statfsUsage statfs's path and returns its total and used bytes. It is
// LocalSystem.Usage's whole implementation, and the one place in this
// package that asks the kernel this process runs on anything. Statfs_t's
// field types differ between linux and darwin (Bsize is int64 on one, uint32
// on the other), so every field is converted through uint64 explicitly
// rather than relied on to already match. ok is false when the path cannot
// be statfs'd — gone, or not readable by this process.
func statfsUsage(path string) (total, used uint64, ok bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, false
	}
	blocks := uint64(stat.Blocks)
	free := uint64(stat.Bfree)
	blockSize := uint64(stat.Bsize)
	return blocks * blockSize, (blocks - free) * blockSize, true
}

// realFilesystems is what collect.Host.Sample considers a real disk worth
// reporting a mount for. Everything else -- proc, sysfs, tmpfs, devtmpfs,
// cgroup/cgroup2, overlay, squashfs, nsfs, autofs and every fuse.* virtual
// filesystem -- is memory-backed or synthetic and has nothing an operator
// would call disk usage. fuse.zfs is the one fuse.* exception: it backs a
// real ZFS pool exposed through FUSE rather than a kernel module.
var realFilesystems = map[string]bool{
	"ext4":     true,
	"xfs":      true,
	"btrfs":    true,
	"zfs":      true,
	"f2fs":     true,
	"vfat":     true,
	"exfat":    true,
	"ntfs":     true,
	"fuse.zfs": true,
}

// mountCandidate is one real-filesystem line read from /proc/mounts, before
// statfs has filled in its usage.
type mountCandidate struct {
	device string
	path   string
	fstype string
}

// parseMounts reads /proc/mounts's text and keeps only the lines
// realFilesystems names, deduped by device: the same filesystem mounted at
// two paths -- a bind mount, most often -- is one filesystem's usage, not
// two, and the first path it is seen at (the order /proc/mounts already
// lists them in) is the one kept. It never touches the filesystem itself,
// which is what makes it testable against a fixture with no real statfs
// behind it.
func parseMounts(data []byte) []mountCandidate {
	seen := make(map[string]bool)
	candidates := make([]mountCandidate, 0)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		device, path, fstype := fields[0], fields[1], fields[2]
		if !realFilesystems[fstype] || seen[device] {
			continue
		}
		seen[device] = true
		candidates = append(candidates, mountCandidate{device: device, path: path, fstype: fstype})
	}
	return candidates
}

// readMounts reads /proc/mounts and measures every real filesystem it
// names, sorted by path. A candidate sys cannot measure -- gone since
// /proc/mounts was read, or not readable by this process -- is left out
// rather than reported with zeros, which would read as an empty filesystem
// instead of one this collector could not measure. A missing mounts file
// (no /proc, as on the darwin development build) reports absence: an empty,
// non-nil slice, never an error.
func readMounts(proc fs.FS, sys System) []model.Mount {
	data, err := fs.ReadFile(proc, "mounts")
	if err != nil {
		return []model.Mount{}
	}
	candidates := parseMounts(data)
	mounts := make([]model.Mount, 0, len(candidates))
	for _, c := range candidates {
		total, used, ok := sys.Usage(c.path)
		if !ok {
			continue
		}
		mounts = append(mounts, model.Mount{Path: c.path, FSType: c.fstype, Total: total, Used: used})
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].Path < mounts[j].Path })
	return mounts
}

// Tunables for the process and listener inventory below. clockTicksPerSecond
// is USER_HZ, the unit /proc's own starttime field counts in: sysconf's
// _SC_CLK_TCK is 100 on every architecture machinator targets, and reading it
// portably without cgo would need a dependency this package does not take, so
// it is a constant rather than a syscall. It is used only to turn starttime
// into a wall-clock instant; every CPU-percent computation below is a ratio
// of two tick counts and never needs to know what a tick is worth.
const (
	clockTicksPerSecond = 100
	maxCommandLength    = 200
	topN                = 20
	tcpListenState      = 0x0A // TCP_LISTEN, from include/net/tcp_states.h
)

// pidStat is the handful of /proc/<pid>/stat fields Processes and Listeners
// need.
type pidStat struct {
	comm      string
	ppid      int
	utime     uint64
	stime     uint64
	starttime uint64 // ticks since boot
}

// listPIDs lists the numeric entries of /proc, each of them one running
// process. A /proc that cannot be read (no /proc at all, as on the darwin
// development build) yields none, never an error.
func listPIDs(proc fs.FS) []int {
	entries, err := fs.ReadDir(proc, ".")
	if err != nil {
		return nil
	}
	pids := make([]int, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// readPIDStat reads and parses /proc/<pid>/stat. ok is false when the
// process is gone or the file is malformed, which a caller reads as "leave
// this pid out" rather than an error: a process exiting mid-scan is ordinary.
func readPIDStat(proc fs.FS, pid int) (pidStat, bool) {
	data, err := fs.ReadFile(proc, strconv.Itoa(pid)+"/stat")
	if err != nil {
		return pidStat{}, false
	}
	return parsePIDStat(data)
}

// parsePIDStat splits the line on comm's own parentheses before splitting
// the rest on whitespace: comm is whatever a process named itself, which can
// contain spaces or even parentheses of its own, and it is the one field in
// this file that is not simply the next token.
func parsePIDStat(data []byte) (pidStat, bool) {
	line := string(data)
	open := strings.IndexByte(line, '(')
	shut := strings.LastIndexByte(line, ')')
	if open < 0 || shut < open {
		return pidStat{}, false
	}
	comm := line[open+1 : shut]
	// state ppid pgrp session tty_nr tpgid flags minflt cminflt majflt
	// cmajflt utime stime cutime cstime priority nice num_threads
	// itrealvalue starttime ... -- state is fields[0], so utime, stime and
	// starttime sit eleven, twelve and nineteen fields further along.
	fields := strings.Fields(line[shut+1:])
	if len(fields) < 20 {
		return pidStat{}, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return pidStat{}, false
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	starttime, err3 := strconv.ParseUint(fields[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return pidStat{}, false
	}
	return pidStat{comm: comm, ppid: ppid, utime: utime, stime: stime, starttime: starttime}, true
}

// readPIDStatus reads a process's resident memory and owning uid from
// /proc/<pid>/status. ok is false when the process is gone, exactly as for
// readPIDStat.
func readPIDStatus(proc fs.FS, pid int) (rssKB uint64, uid int, ok bool) {
	data, err := fs.ReadFile(proc, strconv.Itoa(pid)+"/status")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "VmRSS":
			rssKB, _ = strconv.ParseUint(fields[1], 10, 64)
		case "Uid":
			// The real uid is the first of the four Uid fields; the others
			// are effective, saved and filesystem, which is not who a
			// process is running as for the purposes of this inventory.
			if u, err := strconv.Atoi(fields[1]); err == nil {
				uid = u
			}
		}
	}
	return rssKB, uid, true
}

// readCommand reads /proc/<pid>/cmdline and joins its NUL-separated
// arguments with spaces, cut at maxCommandLength. A kernel thread has no
// cmdline at all, and reports its bracketed comm instead -- the same
// convention ps and top use.
func readCommand(proc fs.FS, pid int, comm string) string {
	data, err := fs.ReadFile(proc, strconv.Itoa(pid)+"/cmdline")
	if err != nil || len(data) == 0 {
		return "[" + comm + "]"
	}
	args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	cmd := strings.Join(args, " ")
	if len(cmd) > maxCommandLength {
		cmd = cmd[:maxCommandLength]
	}
	return cmd
}

// lookupUser resolves uid to a name through /etc/passwd, falling back to
// the uid itself when the file is unreadable or names no such uid -- a
// container's agent, most often, where the passwd database the process
// belongs to is not the one machinator reads.
func lookupUser(etc fs.FS, uid int) string {
	data, err := fs.ReadFile(etc, "passwd")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Split(line, ":")
			if len(fields) < 3 {
				continue
			}
			if id, err := strconv.Atoi(fields[2]); err == nil && id == uid {
				return fields[0]
			}
		}
	}
	return strconv.Itoa(uid)
}

// commandFor reads one pid's command the same way Processes does, for
// Listeners' own use: a socket's owner is named by its process's command,
// not only its pid. A pid that is gone by the time this runs -- the socket
// closed between reading /proc/net/tcp and reading this -- reports "".
func commandFor(proc fs.FS, pid int) string {
	st, ok := readPIDStat(proc, pid)
	if !ok {
		return ""
	}
	return readCommand(proc, pid, st.comm)
}

// socketInode is one open file descriptor's socket inode, read from a
// /proc/<pid>/fd entry's symlink target.
func socketInode(target string) (uint64, bool) {
	inner, ok := strings.CutPrefix(target, "socket:[")
	if !ok {
		return 0, false
	}
	inner, ok = strings.CutSuffix(inner, "]")
	if !ok {
		return 0, false
	}
	inode, err := strconv.ParseUint(inner, 10, 64)
	return inode, err == nil
}

// listenerOwners maps a socket's inode to the pid holding it open, by
// scanning every process's file descriptors for one whose target names that
// inode. A pid whose fd directory cannot be read -- not running as root,
// most often, or a process that exited between the two reads -- contributes
// nothing rather than an error: the sockets it owns simply come back with
// PID 0.
func listenerOwners(proc fs.FS) map[uint64]int {
	owners := make(map[uint64]int)
	for _, pid := range listPIDs(proc) {
		fdDir := strconv.Itoa(pid) + "/fd"
		entries, err := fs.ReadDir(proc, fdDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			target, err := fs.ReadLink(proc, fdDir+"/"+e.Name())
			if err != nil {
				continue
			}
			if inode, ok := socketInode(target); ok {
				owners[inode] = pid
			}
		}
	}
	return owners
}

// netSocket is one row of /proc/net/{tcp,tcp6,udp,udp6}, before it is turned
// into a model.Listener.
type netSocket struct {
	address string
	port    int
	state   int64
	inode   uint64
}

// readNetSockets reads /proc/net/<file> and parses every row. A file that
// cannot be read (no /proc, or this protocol's family disabled) yields
// none, never an error, matching every other absence in this package.
func readNetSockets(proc fs.FS, file string) []netSocket {
	data, err := fs.ReadFile(proc, "net/"+file)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 2 {
		return nil
	}
	sockets := make([]netSocket, 0, len(lines)-1)
	for _, line := range lines[1:] { // the header line names no socket
		// sl local_address rem_address st tx_queue:rx_queue tr:tm->when
		// retrnsmt uid timeout inode ...
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		address, port, ok := parseHexAddr(fields[1])
		if !ok {
			continue
		}
		state, err := strconv.ParseInt(fields[3], 16, 64)
		if err != nil {
			continue
		}
		inode, err := strconv.ParseUint(fields[9], 10, 64)
		if err != nil {
			continue
		}
		sockets = append(sockets, netSocket{address: address, port: port, state: state, inode: inode})
	}
	return sockets
}

// parseHexAddr splits /proc/net/tcp's "<hex address>:<hex port>" column into
// a dotted or colon-separated address and a decimal port.
func parseHexAddr(s string) (address string, port int, ok bool) {
	ipHex, portHex, found := strings.Cut(s, ":")
	if !found {
		return "", 0, false
	}
	p, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return "", 0, false
	}
	ip, ok := parseHexIP(ipHex)
	if !ok {
		return "", 0, false
	}
	return ip, int(p), true
}

// parseHexIP decodes /proc/net/tcp's address encoding: the address's bytes,
// four at a time, each group stored in host (little-endian) order rather
// than the network byte order net.IP expects -- so each 4-byte group is
// reversed before net.IP reads it, independently of the groups around it,
// which is what makes this correct for a 4-byte IPv4 address and a 16-byte
// IPv6 one alike.
func parseHexIP(hexStr string) (string, bool) {
	raw, err := hex.DecodeString(hexStr)
	if err != nil || len(raw) == 0 || len(raw)%4 != 0 {
		return "", false
	}
	swapped := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		swapped[i], swapped[i+1], swapped[i+2], swapped[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	return net.IP(swapped).String(), true
}
