package cli

import (
	"runtime/debug"
	"strings"
)

// version is what machinator answers as its own, from Go's VCS stamping.
var version = buildVersion(debug.ReadBuildInfo())

// buildVersion is the main module's version without its leading "v", which is how a release tag is compared to it,
// and "dev" for a build Go stamped nothing on: go run, go test, -buildvcs=false.
func buildVersion(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}
