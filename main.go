// Command machinator is application monitoring for a VPS fleet: one binary that
// runs as the hub, as the agent on each host, and as the management CLI. It also
// answers to `mach`, a shorter alias installed alongside it as a symlink.
//
//	machinator hub                     serve the API, MCP endpoint and dashboard
//	machinator agent --hub URL         report this host to a hub
//	machinator host add NAME           register a host and print its token
//	machinator token create ...        create an API token for a client
//
// main stays tiny: every decision lives in internal/cli so it can be tested
// without spawning a process.
package main

import (
	"os"
	"path/filepath"

	"github.com/blagojsk/machinator/v2/internal/cli"
)

func main() {
	// cli.Program follows the invoked name so usage and messages say "mach"
	// when that is the symlink the user typed.
	cli.Program = filepath.Base(os.Args[0])
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
