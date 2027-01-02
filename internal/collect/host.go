package collect

import (
	"io/fs"
	"sort"
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// Host reads host-level facts and metrics from procfs, /etc and the root
// filesystem. It keeps the previous CPU jiffie counts between calls to
// Sample so it can report a percentage, which is why the agent constructs
// one Host and reuses it for the life of the report loop rather than
// building a fresh one per report.
//
// It reaches nothing by path: /proc and /etc arrive as two fs.FS, and
// everything that is not a file arrives as a System. Locally both are the
// operating system's; in SSH mode both are the remote host's, which is what
// lets one set of parsers serve both modes.
type Host struct {
	proc     fs.FS
	etc      fs.FS
	rootPath string
	sys      System

	mu        sync.Mutex // guards the fields below, set from Sample's goroutine on every report
	prevBusy  uint64
	prevTotal uint64
	hasPrev   bool

	// prevProcTicks and prevProcSysTotal are Processes' own delta state,
	// kept separately from prevBusy/prevTotal above: Processes reads
	// /proc/stat on its own call rather than sharing Sample's reading, so a
	// report where the agent calls one and not the other never skews the
	// other's baseline.
	prevProcTicks    map[int]uint64
	prevProcSysTotal uint64
	hasProcPrev      bool
}

// NewHost returns a Host reading /proc through proc, /etc through etc, and
// everything that is not a file through sys. rootPath is the filesystem
// whose usage a Sample reports as its own -- normally "/" -- and is passed
// to sys.Usage rather than opened.
func NewHost(proc, etc fs.FS, rootPath string, sys System) *Host {
	return &Host{proc: proc, etc: etc, rootPath: rootPath, sys: sys}
}

// Info never fails: a file that cannot be read leaves its fields at their
// zero values. BootTime is derived from time.Now() minus the uptime in
// /proc/uptime at the moment of the call — Info, unlike Sample, is not given
// a "now", because BootTime is a fact about the host rather than a
// timestamped measurement.
func (h *Host) Info(agentVersion string) model.HostInfo {
	var bootTime time.Time
	if uptime, ok := readUptime(h.proc); ok {
		bootTime = time.Now().Add(-uptime)
	}

	memTotal, _, _, _ := readMemInfo(h.proc)

	return model.HostInfo{
		Hostname:     h.sys.Hostname(),
		OS:           readOSRelease(h.etc),
		Kernel:       h.sys.Kernel(),
		Arch:         h.sys.Arch(),
		CPUs:         h.sys.CPUs(),
		MemTotal:     memTotal,
		BootTime:     bootTime,
		AgentVersion: agentVersion,
	}
}

// Sample never fails. CPUPercent is the busy/total jiffies delta since the
// previous call, so the first call on a Host reports 0. Missing /proc files
// leave zero values.
func (h *Host) Sample(now time.Time) model.Sample {
	memTotal, memAvail, swapTotal, swapFree := readMemInfo(h.proc)
	load1, load5, load15 := readLoadAvg(h.proc)
	netRx, netTx := readNetDev(h.proc)
	diskTotal, diskUsed := diskUsage(h.sys, h.rootPath)

	return model.Sample{
		At:         now,
		CPUPercent: h.cpuPercent(),
		MemUsed:    saturatingSub(memTotal, memAvail),
		MemTotal:   memTotal,
		SwapUsed:   saturatingSub(swapTotal, swapFree),
		SwapTotal:  swapTotal,
		DiskUsed:   diskUsed,
		DiskTotal:  diskTotal,
		Load1:      load1,
		Load5:      load5,
		Load15:     load15,
		NetRx:      netRx,
		NetTx:      netTx,
		Mounts:     readMounts(h.proc, h.sys),
	}
}

// cpuPercent reads the current jiffie counters, compares them against the
// counters from the previous call, and remembers the new counters for next
// time — all under one lock, so two concurrent calls to Sample never see
// each other's half-updated state.
func (h *Host) cpuPercent() float64 {
	busy, total, ok := readProcStat(h.proc)

	h.mu.Lock()
	defer h.mu.Unlock()

	var percent float64
	if ok && h.hasPrev {
		deltaBusy := saturatingSub(busy, h.prevBusy)
		deltaTotal := saturatingSub(total, h.prevTotal)
		if deltaTotal > 0 {
			percent = float64(deltaBusy) / float64(deltaTotal) * 100
		}
	}
	if ok {
		h.prevBusy, h.prevTotal, h.hasPrev = busy, total, true
	}
	return percent
}

// saturatingSub returns a-b, or 0 if that would be negative. /proc's
// counters only grow within a boot, but a snapshot taken mid-write, or one
// read against a fixture that does not model a real host, can otherwise
// underflow a uint64 into a huge number instead of a small one.
func saturatingSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

// Processes reads every process under /proc and returns the union of the
// top 20 by CPU percent and the top 20 by resident memory, deduped. Ranking
// by CPU or RSS needs every process's own reading regardless of whether it
// makes either list, so this always scans the whole of /proc; the top-20
// selection only decides what is worth reporting, not what is worth reading.
//
// CPUPercent is the delta of a process's own utime+stime jiffies over the
// same interval implied by the delta of /proc/stat's own total jiffies:
// dividing one delta by the other cancels the tick unit out, exactly as
// Docker.cpuPercent divides against the container stats API's system usage,
// so nothing here has to know what a jiffy is worth in real time. The first
// call has no previous reading to diff against and reports 0 for everyone,
// like Sample's own CPUPercent.
func (h *Host) Processes(now time.Time) []model.Process {
	_, sysTotal, sysOK := readProcStat(h.proc)
	var bootTime time.Time
	if uptime, ok := readUptime(h.proc); ok {
		bootTime = now.Add(-uptime)
	}

	h.mu.Lock()
	prevTicks, prevSysTotal, hasPrev := h.prevProcTicks, h.prevProcSysTotal, h.hasProcPrev
	h.mu.Unlock()

	pids := listPIDs(h.proc)
	procs := make([]model.Process, 0, len(pids))
	ticks := make(map[int]uint64, len(pids))
	numCPU := float64(h.sys.CPUs())

	for _, pid := range pids {
		st, ok := readPIDStat(h.proc, pid)
		if !ok {
			continue // gone between listing /proc and reading its stat
		}
		rssKB, uid, ok := readPIDStatus(h.proc, pid)
		if !ok {
			continue
		}
		procTicks := st.utime + st.stime
		ticks[pid] = procTicks

		var cpuPercent float64
		if sysOK && hasPrev {
			deltaProc := saturatingSub(procTicks, prevTicks[pid])
			deltaSys := saturatingSub(sysTotal, prevSysTotal)
			if deltaSys > 0 {
				cpuPercent = float64(deltaProc) / float64(deltaSys) * numCPU * 100
			}
		}

		var startedAt time.Time
		if !bootTime.IsZero() {
			startedAt = bootTime.Add(time.Duration(float64(st.starttime) / clockTicksPerSecond * float64(time.Second)))
		}

		procs = append(procs, model.Process{
			PID:        pid,
			PPID:       st.ppid,
			User:       lookupUser(h.etc, uid),
			Command:    readCommand(h.proc, pid, st.comm),
			CPUPercent: cpuPercent,
			RSS:        rssKB * 1024,
			StartedAt:  startedAt,
		})
	}

	h.mu.Lock()
	h.prevProcTicks, h.prevProcSysTotal, h.hasProcPrev = ticks, sysTotal, sysOK
	h.mu.Unlock()

	return topByCPUAndRSS(procs)
}

// topByCPUAndRSS returns the union of procs' top 20 by CPUPercent and top 20
// by RSS, deduped by pid: the CPU-ranked processes first, in that order,
// then whichever of the RSS-ranked ones are not already in the result, in
// RSS order. Both rankings are stable, so processes tied at 0 -- every one of
// them, on a Processes call with no previous sample to diff against -- keep
// the order Processes read them in rather than shuffling from one call to
// the next.
func topByCPUAndRSS(procs []model.Process) []model.Process {
	byCPU := append([]model.Process(nil), procs...)
	sort.SliceStable(byCPU, func(i, j int) bool { return byCPU[i].CPUPercent > byCPU[j].CPUPercent })
	if len(byCPU) > topN {
		byCPU = byCPU[:topN]
	}
	byRSS := append([]model.Process(nil), procs...)
	sort.SliceStable(byRSS, func(i, j int) bool { return byRSS[i].RSS > byRSS[j].RSS })
	if len(byRSS) > topN {
		byRSS = byRSS[:topN]
	}

	seen := make(map[int]bool, len(byCPU)+len(byRSS))
	out := make([]model.Process, 0, len(byCPU)+len(byRSS))
	for _, p := range byCPU {
		seen[p.PID] = true
		out = append(out, p)
	}
	for _, p := range byRSS {
		if seen[p.PID] {
			continue
		}
		seen[p.PID] = true
		out = append(out, p)
	}
	return out
}

// Listeners reads every TCP socket in the LISTEN state and every UDP socket
// bound to a port from /proc/net/{tcp,tcp6,udp,udp6}, and names the
// process behind each one by matching its socket's inode against every
// process's open file descriptors. A missing net file, or no /proc at all,
// contributes no rows rather than an error, and a socket whose owner cannot
// be determined -- no permission to read another user's fd directory, most
// often -- comes back with PID 0 and an empty Command instead of failing the
// whole read.
func (h *Host) Listeners() []model.Listener {
	owners := listenerOwners(h.proc)

	specs := []struct {
		proto      string
		file       string
		listenOnly bool // TCP reports every socket in the file; only LISTEN ones are listeners
	}{
		{"tcp", "tcp", true},
		{"tcp", "tcp6", true},
		{"udp", "udp", false},
		{"udp", "udp6", false},
	}

	listeners := make([]model.Listener, 0)
	for _, spec := range specs {
		for _, sock := range readNetSockets(h.proc, spec.file) {
			if spec.listenOnly && sock.state != tcpListenState {
				continue
			}
			l := model.Listener{Proto: spec.proto, Address: sock.address, Port: sock.port, PID: owners[sock.inode]}
			if l.PID != 0 {
				l.Command = commandFor(h.proc, l.PID)
			}
			listeners = append(listeners, l)
		}
	}

	sort.Slice(listeners, func(i, j int) bool {
		a, b := listeners[i], listeners[j]
		if a.Proto != b.Proto {
			return a.Proto < b.Proto
		}
		if a.Address != b.Address {
			return a.Address < b.Address
		}
		return a.Port < b.Port
	})
	return listeners
}
