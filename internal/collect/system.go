package collect

import (
	"os"
	"runtime"
)

// System is what a host says about itself that is not a file under /proc:
// its name, its kernel, its architecture, how many CPUs it has, and how full
// one of its filesystems is. Locally these come from the operating system
// this process runs on; in SSH mode they come from the machine at the other
// end of the connection, which is why they are a seam rather than calls to
// os, runtime and syscall in the middle of Host.
//
// Every method reports absence the way the rest of this package does: an
// empty string, a zero count, or ok false.
type System interface {
	Hostname() string
	Kernel() string
	// Arch is a GOARCH name -- "amd64", "arm64" -- because that is what
	// model.HostInfo.Arch has always carried.
	Arch() string
	CPUs() int
	// Usage reports a filesystem's total and used bytes. ok is false when
	// the path cannot be measured, which leaves the mount out of a report
	// rather than reporting it as an empty filesystem.
	Usage(path string) (total, used uint64, ok bool)
}

// LocalSystem is the System of the machine this process runs on: the agent's
// own, and the one every collector test uses.
type LocalSystem struct{}

// Hostname is the kernel's own name for this machine.
func (LocalSystem) Hostname() string {
	name, _ := os.Hostname()
	return name
}

// Kernel is the running kernel's release string.
func (LocalSystem) Kernel() string { return kernelRelease() }

// Arch is the architecture this binary was built for.
func (LocalSystem) Arch() string { return runtime.GOARCH }

// CPUs is how many logical CPUs this process can see.
func (LocalSystem) CPUs() int { return runtime.NumCPU() }

// Usage statfs's path.
func (LocalSystem) Usage(path string) (total, used uint64, ok bool) {
	return statfsUsage(path)
}
