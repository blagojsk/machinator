//go:build linux

package collect

import "syscall"

// kernelRelease reads the running kernel's release string with uname(2).
func kernelRelease() string {
	var uts syscall.Utsname
	if err := syscall.Uname(&uts); err != nil {
		return ""
	}
	return utsToString(uts.Release)
}

// utsToString converts a syscall.Utsname field to a Go string. The array
// element type is int8 on some linux architectures and uint8 (byte) on
// others, so this is generic over both instead of picking one and breaking
// the other build.
func utsToString[T int8 | uint8](field [65]T) string {
	buf := make([]byte, 0, len(field))
	for _, c := range field {
		if c == 0 {
			break
		}
		buf = append(buf, byte(c))
	}
	return string(buf)
}
