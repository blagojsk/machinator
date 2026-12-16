//go:build !linux && !darwin

package collect

// kernelRelease reports nothing on platforms machinator does not run agents
// on: there is no portable way to name the kernel, and every deployment
// target is linux or (for local development) darwin.
func kernelRelease() string {
	return ""
}
