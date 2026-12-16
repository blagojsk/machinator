// Package collect is the agent's only window onto a host. It has three
// collectors — Host, Systemd and Docker — and each reads through a seam it
// is given rather than through a path of its own: Host takes /proc and /etc
// as two fs.FS and everything that is not a file as a System, Systemd takes
// a Runner, and Docker takes a Dial. Locally all four are the operating
// system this process runs on, and a test feeds them fixtures; in SSH mode
// the hub hands them a remote host, so one set of parsers serves both ways
// of reaching a machine.
//
// A collector that finds nothing reports absence, never an error: a false
// Available, a zero-valued field, an empty slice. A host that runs neither
// systemd nor Docker is not a failure, and internal/agent relies on that to
// decide which parts of a report to fill in.
package collect
