//go:build darwin

package collect

import "syscall"

// kernelRelease reads the running kernel's release string from the
// kern.osrelease sysctl — darwin has no uname(2) release field to read the
// way linux does.
func kernelRelease() string {
	release, err := syscall.Sysctl("kern.osrelease")
	if err != nil {
		return ""
	}
	return release
}
