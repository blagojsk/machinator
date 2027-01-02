// Package model holds the types shared by the agent, the hub and every client:
// what an agent reports, what the hub asks an agent to do, and the records the
// hub keeps. It has no dependencies and no behaviour beyond validation, so it
// can be imported from anywhere without dragging in storage or networking.
//
// The JSON tags are the wire format between agent and hub and the shape of the
// HTTP API and MCP tool results. Renaming or removing one is a breaking change.
package model

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// HostInfo is the static description of a machine. It travels with every
// report so a reinstalled or upgraded host corrects its own record.
type HostInfo struct {
	Hostname     string    `json:"hostname"`
	OS           string    `json:"os"`        // PRETTY_NAME from /etc/os-release
	Kernel       string    `json:"kernel"`    // release string from uname
	Arch         string    `json:"arch"`      // runtime.GOARCH
	CPUs         int       `json:"cpus"`      // logical CPUs
	MemTotal     uint64    `json:"mem_total"` // bytes
	BootTime     time.Time `json:"boot_time"`
	AgentVersion string    `json:"agent_version"`
}

// Sample is one measurement of a host. Counters (NetRx, NetTx) are cumulative
// since boot; rates are derived by whoever plots them.
type Sample struct {
	At         time.Time `json:"at"`
	CPUPercent float64   `json:"cpu_percent"` // 0..100 across all CPUs, over the interval since the previous sample
	MemUsed    uint64    `json:"mem_used"`    // bytes, excluding reclaimable cache and buffers
	MemTotal   uint64    `json:"mem_total"`
	SwapUsed   uint64    `json:"swap_used"`
	SwapTotal  uint64    `json:"swap_total"`
	DiskUsed   uint64    `json:"disk_used"` // root filesystem, bytes -- the "/" mount, kept beside Mounts so nothing that reads these two fields breaks
	DiskTotal  uint64    `json:"disk_total"`
	Load1      float64   `json:"load1"`
	Load5      float64   `json:"load5"`
	Load15     float64   `json:"load15"`
	NetRx      uint64    `json:"net_rx"` // bytes received since boot, every interface except lo
	NetTx      uint64    `json:"net_tx"`
	Mounts     []Mount   `json:"mounts"` // every mounted real filesystem, "/" included, sorted by path
}

// Mount is one mounted real filesystem's usage, read directly with statfs:
// not a rate, not cumulative, just what df would show at the moment of the
// sample.
type Mount struct {
	Path   string `json:"path"`   // mount point, e.g. "/" or "/data"
	FSType string `json:"fstype"` // e.g. "ext4", "xfs", "zfs"
	Total  uint64 `json:"total"`  // bytes
	Used   uint64 `json:"used"`
}

// MountSample is one measurement of a single mount's usage over time, as
// GET /api/hosts/{host}/mounts/{path}/metrics and the mount_usage tool's
// series return it. Path and FSType are not repeated here: the caller
// already named the one mount this series is about.
type MountSample struct {
	At    time.Time `json:"at"`
	Total uint64    `json:"total"`
	Used  uint64    `json:"used"`
}

// Tier names which table a metrics series was read from: raw samples, or one
// of the two rollups a background ticker builds from them. A caller
// comparing two windows needs this to know when it is comparing an average
// of ten-second samples against an average of hourly ones.
type Tier string

// The three tiers, oldest-resolution first. A read picks the finest one whose
// retention window still covers the requested since.
const (
	TierRaw Tier = "raw"
	Tier5m  Tier = "5m"
	Tier1h  Tier = "1h"
)

// Unit is the state of one systemd service unit.
type Unit struct {
	Name        string `json:"name"` // e.g. "nginx.service"
	Description string `json:"description"`
	LoadState   string `json:"load_state"`   // loaded, not-found, masked
	ActiveState string `json:"active_state"` // active, inactive, failed, activating, deactivating
	SubState    string `json:"sub_state"`    // running, exited, dead, ...
	// RestartsSince is how many times systemd restarted the unit since the last report the hub accepted.
	RestartsSince int `json:"restarts_since,omitempty"`
}

// Container is the state of one Docker container.
type Container struct {
	ID      string    `json:"id"`     // full 64-character id
	Name    string    `json:"name"`   // without the leading slash Docker adds
	Image   string    `json:"image"`  // as given to docker run, e.g. "nginx:1.27"
	State   string    `json:"state"`  // running, exited, paused, restarting, created, dead
	Status  string    `json:"status"` // Docker's human text, e.g. "Up 3 hours"
	Created time.Time `json:"created"`
	// Labels are the container's own Docker labels, whatever put them there --
	// docker compose, another deployment tool, or a plain docker run. They
	// travel with the container so the hub can group one an existing tool
	// already manages into the application it belongs to, without machinator
	// naming that tool. Empty, never nil, when the container carries none.
	Labels map[string]string `json:"labels"`
	// Health is Docker's own health status for the container: healthy, unhealthy, starting, or none when the
	// image declares no health check. Empty means not known: the container is not running or its inspect was
	// skipped. It is never read from Status.
	Health string `json:"health"`
	// ExitCode is the code an exited compose container exited with, nil when not known or not read.
	ExitCode *int `json:"exit_code"`
	// RestartPolicy is the name of the container's Docker restart policy (no, always, unless-stopped or
	// on-failure), read on the same inspect as Health or ExitCode. Empty means not known or not read; a running
	// container with none set carries RestartNo.
	RestartPolicy string `json:"restart_policy,omitempty"`
}

// ContainerInspect is what one inspect of a running container answers beside its sample: its health and its restart
// policy, both empty when the inspect failed.
type ContainerInspect struct {
	Health        string
	RestartPolicy string
}

// ContainerExit is what one inspect of an exited container answers: the code it exited with and its restart
// policy.
type ContainerExit struct {
	Code          int
	RestartPolicy string
}

// Finished reports whether the container has done its work: it exited with code 0 and its restart policy does not
// mean it is meant to be running, as a migration or a one-shot job does. A container with policy always or
// unless-stopped is meant to run, so one that exited, whatever its code, is not running and is not finished.
func (c Container) Finished() bool {
	if c.State != "exited" || c.ExitCode == nil || *c.ExitCode != 0 {
		return false
	}
	switch c.RestartPolicy {
	case "", string(RestartNo), string(RestartOnFailure):
		return true
	}
	return false
}

// The values Container.Health takes, besides the empty string.
const (
	HealthHealthy   = "healthy"
	HealthUnhealthy = "unhealthy"
	HealthStarting  = "starting"
	HealthNone      = "none"
)

// NormalizeContainerHealth answers s when it is one of the four health values and the empty string otherwise.
func NormalizeContainerHealth(s string) string {
	switch s {
	case HealthHealthy, HealthUnhealthy, HealthStarting, HealthNone:
		return s
	}
	return ""
}

// Report is the full snapshot an agent sends on every interval. It is never
// a delta: the hub diffs consecutive reports to detect state changes.
type Report struct {
	Host             HostInfo          `json:"host"`
	Sample           Sample            `json:"sample"`
	Systemd          bool              `json:"systemd"` // false when systemctl is unavailable; Units is then empty
	Units            []Unit            `json:"units"`
	UnitsFailed      bool              `json:"units_failed,omitempty"` // Units is not a state: the hub keeps its snapshot
	Docker           bool              `json:"docker"`                 // false when the Docker socket is unavailable
	Containers       []Container       `json:"containers"`
	ContainerSamples []ContainerSample `json:"container_samples"` // one per running container; empty, never null, when Docker is absent
	Processes        []Process         `json:"processes"`         // top 20 by CPU and top 20 by RSS, deduped; empty, never null, when /proc is absent
	Listeners        []Listener        `json:"listeners"`         // every listening TCP socket and bound UDP socket; empty, never null, when /proc is absent

	// ContainersFailed means the Docker lookup failed, so Containers is no state: the hub keeps its snapshot.
	ContainersFailed bool `json:"containers_failed,omitempty"`

	// UnitsUnknown names unit rows the agent could not compute this time (a listed timer and its service when the
	// timers' lookup failed): the hub carries each named unit's previous row forward, and no other's, instead of
	// reading its absence as gone.
	UnitsUnknown []string `json:"units_unknown,omitempty"`
	// RestartsUnknown means the NRestarts read failed, so RestartsSince says nothing: the hub settles no unit.
	RestartsUnknown bool `json:"restarts_unknown,omitempty"`

	// OSUpdates is the operating system's update state; absent on a host that has no apt-check and in SSH mode.
	OSUpdates *OSUpdates `json:"os_updates,omitempty"`
	// Certificates is what each site the agent was told to watch serves: [], never omitted, from an agent with
	// none listed. null (nil) is a report that says nothing about certificates, from an older agent, an SSH host,
	// or an agent that has not looked up every entry once; the hub then leaves every certificate state alone.
	Certificates []Certificate `json:"certificates"`

	// Engines is one sample per engine target the agent holds; omitted while it holds none. EnginesRevision is the
	// revision of the configuration it holds, omitted while it holds none, so the hub can tell an agent that
	// restarted and lost it.
	Engines         []EngineSample `json:"engines,omitempty"`
	EnginesRevision string         `json:"engines_revision,omitempty"`
}

// OSUpdates is the update state of a host's operating system as its agent last read it. The two times are the
// agent's own first-seen times, kept across restarts, and null while their cause is gone. The counts and
// security_since are null while unknown: before apt-check first succeeds in this agent's life, and again once its
// last success is older than three run intervals. checked_at is null only before that first success.
type OSUpdates struct {
	Pending             *int       `json:"pending"`  // packages that can be upgraded; nil while unknown
	Security            *int       `json:"security"` // of Pending, those from a security pocket; nil while unknown
	SecuritySince       *time.Time `json:"security_since"`
	RebootRequiredSince *time.Time `json:"reboot_required_since"`
	RebootPackages      []string   `json:"reboot_packages"` // the packages that ask for the reboot; [], never null
	CheckedAt           *time.Time `json:"checked_at"`      // when apt-check last succeeded; nil before the first
}

// Certificate is the result of one handshake to a listed site: the leaf's expiry and why it did not verify.
type Certificate struct {
	Name string `json:"name"` // the DNS name asked for, sent as SNI and checked against the leaf
	// NotAfter is the served leaf's expiry; nil when no leaf was received.
	NotAfter *time.Time `json:"not_after"`
	// Error is why the handshake or the verification failed, empty when the chain verified.
	Error string `json:"error"`
}

// Process is one of the host's running processes, as the agent's process
// inventory reports it: not what units and containers deliberately run, but
// everything actually running, ranked by CPU and by memory.
type Process struct {
	PID        int       `json:"pid"`
	PPID       int       `json:"ppid"`
	User       string    `json:"user"`
	Command    string    `json:"command"` // the joined, truncated cmdline, or "[comm]" for a kernel thread
	CPUPercent float64   `json:"cpu_percent"`
	RSS        uint64    `json:"rss"` // bytes
	StartedAt  time.Time `json:"started_at"`
}

// Listener is one socket a process on the host is listening on: every TCP
// socket in the listening state and every UDP socket bound to a port,
// whether or not a unit or a container deliberately opened it.
type Listener struct {
	Proto   string `json:"proto"` // "tcp" or "udp"
	Address string `json:"address"`
	Port    int    `json:"port"`
	PID     int    `json:"pid"` // 0 when the owning process could not be determined
	Command string `json:"command"`
}

// ContainerSample is one measurement of a single container's resource use,
// gathered from the Docker stats API beside the plain state Container
// already carries.
type ContainerSample struct {
	ContainerID string    `json:"container_id"`
	Name        string    `json:"name"`
	At          time.Time `json:"at"`
	CPUPercent  float64   `json:"cpu_percent"` // 0..100 per CPU summed, the same figure `docker stats` shows
	MemUsed     uint64    `json:"mem_used"`    // bytes, excluding reclaimable page cache
	MemLimit    uint64    `json:"mem_limit"`
	NetRx       uint64    `json:"net_rx"` // bytes, summed over every network interface, cumulative since the container started
	NetTx       uint64    `json:"net_tx"`
	Restarts    int       `json:"restarts"` // Docker's own restart count for this container
	// RestartsSince is how many times Docker restarted the container since the last report the hub accepted.
	RestartsSince int `json:"restarts_since,omitempty"`
}

// CommandKind names an action the hub can ask an agent to perform. These
// constants are the entire vocabulary: there is deliberately no way to run an
// arbitrary command on a host.
type CommandKind string

const (
	RestartUnit      CommandKind = "restart_unit"
	UnitLogs         CommandKind = "unit_logs"
	RestartContainer CommandKind = "restart_container"
	ContainerLogs    CommandKind = "container_logs"
	// StartUnit, StopUnit, EnableUnit and DisableUnit run one systemctl verb
	// on a unit, and StartContainer and StopContainer one Docker call on a
	// container. Target is the unit or container name, and nothing else rides
	// along: the verb is the constant.
	StartUnit      CommandKind = "start_unit"
	StopUnit       CommandKind = "stop_unit"
	EnableUnit     CommandKind = "enable_unit"
	DisableUnit    CommandKind = "disable_unit"
	StartContainer CommandKind = "start_container"
	StopContainer  CommandKind = "stop_container"
	// StartStack, StopStack and RestartStack act on every container of one compose project, one Docker call each.
	// Target is the compose project name.
	StartStack          CommandKind = "start_stack"
	StopStack           CommandKind = "stop_stack"
	RestartStack        CommandKind = "restart_stack"
	DockerPrune         CommandKind = "docker_prune"
	DeployApplication   CommandKind = "deploy_application"
	RollbackApplication CommandKind = "rollback_application"
	// BuildApplication builds an application's image on a dedicated build
	// host and pushes it to that application's registry, so the hosts that
	// run it only ever pull. It carries the same Deploy spec the two kinds
	// above do, plus the repository to push to. What it may run is still the
	// three build shapes internal/deploy knows -- a Dockerfile, a generated
	// one for a static site, or a buildpack -- and never a command a request
	// supplied.
	BuildApplication CommandKind = "build_application"
	ConfigureProxy   CommandKind = "configure_proxy"
	// ConfigureEngines hands a host the whole of its engine configuration: which PostgreSQL and nginx instances to
	// read and how. Target is the constant EnginesTarget and the whole of it is in Engines, which the agent holds in
	// memory only.
	ConfigureEngines CommandKind = "configure_engines"
	// ConfigureTunnel asks a host with no public address to hold one
	// connection open so its own proxy can be reached from outside: a
	// cloudflared container, or an SSH reverse tunnel to a relay host.
	// Target is the constant TunnelTarget and the whole of it is in Tunnel.
	ConfigureTunnel CommandKind = "configure_tunnel"
	// ConfigureRelay asks a host that has a public address to accept those
	// tunnels: it writes the machinator-relay user's whole authorized_keys
	// from the keys the hub sends. Target is the constant RelayTarget.
	ConfigureRelay CommandKind = "configure_relay"
	// BackupDatabase and RestoreDatabase dump a managed database to an
	// object store and read one back. Both carry a Backup spec and never a
	// command a request supplied: what runs is the engine's own dump or
	// restore tool inside the database's container.
	BackupDatabase  CommandKind = "backup_database"
	RestoreDatabase CommandKind = "restore_database"
	// SaveDatabase has a Redis server write its snapshot to its volume and answer that it did. It carries a Backup
	// spec, like the two above.
	SaveDatabase CommandKind = "save_database"
	// RemoveDatabase takes one managed database's container, volume and directory off its host. Target is the
	// container's name and nothing else travels with it: every name the agent acts on is built from the id in it.
	RemoveDatabase CommandKind = "remove_database"
	// RemoveApplication brings one preview's compose project down with its volumes and deletes what a deploy left
	// for that application. It carries a Deploy spec holding the application's id, name, project, environment and
	// kind and nothing else; the agent works out the compose project name itself. The hub sends it for a preview
	// alone.
	RemoveApplication CommandKind = "remove_application"
	// SelfUpdate asks the agent to replace its own binary with a released
	// version. Target is the version, not a unit or container name, and is
	// validated with ValidVersion rather than ValidName.
	SelfUpdate CommandKind = "self_update"
	// RunApplicationTask runs one stored task inside the container of the
	// application it belongs to. Target is the task's id and the argv is in
	// Task, read out of the row that id names and never out of a request.
	// It is not, and must not become, a way to run a command on a host:
	// what runs is what an operator wrote down beforehand.
	RunApplicationTask CommandKind = "run_application_task"
	// StreamUnitLogs and StreamContainerLogs follow a unit's journal or a
	// container's output for as long as somebody is watching it, writing
	// each line into the stream StreamID names instead of accumulating one
	// answer. They read and change nothing, so they ask no more of a caller
	// than UnitLogs and ContainerLogs do.
	StreamUnitLogs      CommandKind = "stream_unit_logs"
	StreamContainerLogs CommandKind = "stream_container_logs"
	// OpenTerminal runs an interactive shell on the host, or inside one of
	// its containers, writing what it prints into the stream StreamID names
	// and reading the keystrokes the hub relays over a second request the
	// agent opens. It is not a way to run a command: it carries no argv, and
	// what the shell is asked to do is typed by a person watching the answer
	// come back. Service refuses it to a token outright, so the dashboard is
	// the only door to it.
	OpenTerminal CommandKind = "open_terminal"
)

// TerminalTarget is open_terminal's Target: the kind acts on the host itself
// or on one of its containers, and the container, where there is one, is in
// [TerminalSpec] rather than here. It is a constant for the same reason
// configure_proxy's "proxy" is — every kind has a target, and every target
// has to pass [ValidName].
const TerminalTarget = "terminal"

// AllCommandKinds lists every command kind, so a test or a gate can walk the whole vocabulary.
var AllCommandKinds = []CommandKind{
	RestartUnit, UnitLogs, RestartContainer, ContainerLogs, DockerPrune,
	DeployApplication, RollbackApplication, BuildApplication, ConfigureProxy, ConfigureEngines,
	ConfigureTunnel, ConfigureRelay, BackupDatabase, RestoreDatabase, SaveDatabase, RemoveDatabase,
	RemoveApplication,
	SelfUpdate, RunApplicationTask, StreamUnitLogs, StreamContainerLogs, OpenTerminal,
	StartUnit, StopUnit, EnableUnit, DisableUnit, StartContainer, StopContainer,
	StartStack, StopStack, RestartStack,
}

// Valid reports whether k is a known command kind.
func (k CommandKind) Valid() bool {
	return slices.Contains(AllCommandKinds, k)
}

// ReadOnly reports whether k only reads a host. The agent runs, and the hub queues, no other kind.
func (k CommandKind) ReadOnly() bool {
	switch k {
	case UnitLogs, ContainerLogs, StreamUnitLogs, StreamContainerLogs:
		return true
	}
	return false
}

// Streams reports whether k writes its output to a stream as it runs rather
// than returning it whole in its result. Such a command still produces
// exactly one result — how much it sent and why it ended — but produces it
// when the stream is over, which can be a long time after it started, so an
// agent runs it beside the queue rather than in it.
func (k CommandKind) Streams() bool {
	return k == StreamUnitLogs || k == StreamContainerLogs || k == OpenTerminal
}

// TerminalSpec is everything open_terminal needs and nothing any other kind
// reads: where the keystrokes come from, which container to enter, and how
// wide the screen watching it is.
type TerminalSpec struct {
	// InputID names this terminal on the hub. The agent opens
	// GET /api/agent/terminals/{input_id}/input with it and reads keystrokes
	// out of the response body for as long as the session lasts.
	InputID string `json:"input_id"`
	// Container is what the shell is opened inside, or "" for the host
	// itself. It is refused by ValidName on both sides before it is used,
	// exactly as a container name for any other kind is.
	Container string `json:"container,omitempty"`
	// Columns and Rows are the size of the screen on the other end: a pty
	// that does not know it wraps every long line in the wrong place.
	Columns int `json:"columns,omitempty"`
	Rows    int `json:"rows,omitempty"`
}

// PruneKind names a category of Docker resource a docker_prune command can
// reclaim space from.
type PruneKind string

const (
	PruneImages     PruneKind = "images"
	PruneContainers PruneKind = "containers"
	PruneVolumes    PruneKind = "volumes"
	PruneBuildCache PruneKind = "build-cache"
	PruneAll        PruneKind = "all" // every kind below, in PruneKinds' order
)

// PruneKinds is every specific kind PruneAll expands to, in the order a
// docker_prune command with Target "all" runs them.
var PruneKinds = []PruneKind{PruneImages, PruneContainers, PruneVolumes, PruneBuildCache}

// Valid reports whether k is a known prune kind.
func (k PruneKind) Valid() bool {
	switch k {
	case PruneImages, PruneContainers, PruneVolumes, PruneBuildCache, PruneAll:
		return true
	}
	return false
}

// PruneTarget builds a docker_prune command's Target from the kinds a
// cleanup should run: "all" alone when kinds names exactly that, or the
// requested kinds joined by ":" in PruneKinds' canonical order, deduplicated
// -- ":" rather than "," because Target still passes through ValidName, whose
// pattern excludes a comma but allows the colon "build-cache" already needs a
// hyphen for. It rejects an empty list, an unknown kind, and "all" combined
// with anything else, since "all" already means every one of them.
func PruneTarget(kinds []PruneKind) (string, error) {
	if len(kinds) == 0 {
		return "", Refused(errors.New("model: at least one prune kind is required"))
	}
	seen := make(map[PruneKind]bool, len(kinds))
	for _, k := range kinds {
		if !k.Valid() {
			return "", Refused(fmt.Errorf("model: %q is not a prune kind", k))
		}
		seen[k] = true
	}
	if seen[PruneAll] {
		if len(seen) > 1 {
			return "", Refused(errors.New(`model: "all" cannot be combined with other prune kinds`))
		}
		return string(PruneAll), nil
	}
	parts := make([]string, 0, len(seen))
	for _, k := range PruneKinds {
		if seen[k] {
			parts = append(parts, string(k))
		}
	}
	return strings.Join(parts, ":"), nil
}

// ParsePruneTarget is PruneTarget's inverse, expanding a docker_prune
// command's Target back into the kinds to run: "all" expands to every kind
// in PruneKinds; anything else is the colon-joined kinds PruneTarget built.
// ok is false for a target PruneTarget would never have produced, which is
// what lets the agent refuse one it does not recognise instead of guessing.
func ParsePruneTarget(target string) (kinds []PruneKind, ok bool) {
	if target == string(PruneAll) {
		return PruneKinds, true
	}
	parts := strings.Split(target, ":")
	out := make([]PruneKind, 0, len(parts))
	seen := make(map[PruneKind]bool, len(parts))
	for _, p := range parts {
		k := PruneKind(p)
		if !k.Valid() || k == PruneAll || seen[k] {
			return nil, false
		}
		seen[k] = true
		out = append(out, k)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// PruneResult is one kind's outcome from a docker_prune command: how many
// bytes Docker reclaimed, or the error that kind alone failed with. A
// docker_prune command keeps running the kinds after it once one fails, so
// one unsupported endpoint -- build cache needs BuildKit, which not every
// daemon has -- never blocks the others.
type PruneResult struct {
	Kind      PruneKind `json:"kind"`
	Reclaimed uint64    `json:"reclaimed_bytes"`
	Error     string    `json:"error,omitempty"`
}

// Command is one action for an agent. Target is a unit name for the unit
// kinds, a container name or id for the container kinds, a
// PruneTarget-built string for docker_prune, and a version for SelfUpdate.
// Since and Match apply to the log kinds only.
type Command struct {
	ID     string      `json:"id"`
	Kind   CommandKind `json:"kind"`
	Target string      `json:"target"`
	Lines  int         `json:"lines,omitempty"` // log kinds only
	// Since is a duration ("30m", "2h"), a day count ("7d"), or an RFC 3339
	// time; "" means no lower bound. A collector turns it into whatever its
	// own tool's --since or since= expects.
	Since string `json:"since,omitempty"`
	// Match is a case-insensitive substring every returned line must
	// contain; "" means every line. Never passed to a shell or to
	// journalctl's --grep, which is a regex and this is caller-supplied.
	Match string `json:"match,omitempty"`
	// Deploy is everything the three deploy kinds need and nothing any other
	// kind reads: the repository, the compose file, the variables that
	// become the application's .env, and, for a rollback, the image set and
	// commit to go back to. It is nil for every other kind.
	Deploy *DeploySpec `json:"deploy,omitempty"`
	// Proxy is configure_proxy's own and nil for every other kind: the
	// host's whole route set and the ACME email, which is a snapshot and
	// never a change.
	Proxy *ProxySpec `json:"proxy,omitempty"`
	// Engines is configure_engines' own and nil for every other kind: the host's whole engine configuration,
	// a connection URL included, which the command is the only place to carry and the agent keeps in memory.
	Engines *EnginesSpec `json:"engines,omitempty"`
	// Tunnel is configure_tunnel's own and nil for every other kind: which
	// way this host is reached from outside, and the credential it needs to
	// hold that connection open.
	Tunnel *TunnelSpec `json:"tunnel,omitempty"`
	// Relay is configure_relay's own and nil for every other kind: every
	// public key the relay's machinator-relay user should accept, which is a
	// snapshot and never a change.
	Relay *RelaySpec `json:"relay,omitempty"`
	// Backup is everything the two backup kinds need and nothing any other
	// kind reads: which container to dump or restore, the credential to do
	// it with, and the object store to write to or read from. It is nil for
	// every other kind.
	Backup *BackupSpec `json:"backup,omitempty"`
	// Task is everything RunApplicationTask needs and nothing any other kind
	// reads: which application's compose project to reach into, which
	// service, and the argv the stored task holds. It is nil for every other
	// kind.
	Task *TaskSpec `json:"task,omitempty"`
	// Terminal is OpenTerminal's own and nil for every other kind: where the
	// keystrokes come from, which container to enter, and how wide the screen
	// watching it is. It carries no argv, because what the shell runs is
	// typed by a person and never sent from here.
	Terminal *TerminalSpec `json:"terminal,omitempty"`
	// StreamID names the stream this command's output is written to as it
	// runs: every kind [CommandKind.Streams] reports true for carries it
	// always, the two deploy kinds carry it whenever the hub wants the build
	// log live, and no other kind reads it.
	// An agent that predates it simply runs the deploy without one, exactly
	// as it always did.
	StreamID string    `json:"stream_id,omitempty"`
	IssuedAt time.Time `json:"issued_at"`
}

// CommandResult is what the agent sends back once a command has run. Every
// command produces exactly one result, including the ones that failed.
type CommandResult struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Output string `json:"output"` // log lines, or the tool's combined stdout and stderr
	Error  string `json:"error,omitempty"`
	// Commit is what the deploy kinds checked out, and empty for every other
	// kind: the two deploy kinds are the only ones whose result says
	// something about the host beyond whether the tool succeeded.
	Commit string `json:"commit,omitempty"`
	// ImageSet is what the deploy kinds brought up: service name to image
	// reference with its digest, which is what a rollback pins back to.
	ImageSet map[string]string `json:"image_set,omitempty"`
	// ConfigHash is the SHA-256 of the Caddyfile a configure_proxy command
	// rendered, and empty for every other kind: it is what says whether two
	// hosts are serving the same route set without shipping the file back.
	ConfigHash string `json:"config_hash,omitempty"`
	// SizeBytes is how big the object a backup_database wrote is, and 0 for
	// every other kind. The key it was written under is the one the command
	// named, so it is not repeated here.
	SizeBytes int64 `json:"size_bytes,omitempty"`
	// StackRevision is what a configure_tunnel command answers when it ran a Cloudflare connector: the revision
	// of the way it was started, StackRevisionEnvFile for this agent. An agent that does not know it leaves it
	// out, and the hub reads that as StackRevisionCommandLine.
	StackRevision int       `json:"stack_revision,omitempty"`
	FinishedAt    time.Time `json:"finished_at"`
}

// The revisions of a Redis database's or a Cloudflare tunnel's stack. A stack at StackRevisionCommandLine was
// started with its secret on the command line, and is listed for the platform operator to re-apply.
const (
	StackRevisionCommandLine = 1
	StackRevisionEnvFile     = 2
)

// ErrTextMonitorOnly is the error of the result an agent answers a command it refuses with. Hubs of earlier releases
// match it, so it never changes.
const ErrTextMonitorOnly = "refused: this agent is monitor-only"

// ErrDockerUnavailable is what a collector answers when it will not use the socket it has; a command's result then
// reads as on a host with no Docker.
var ErrDockerUnavailable = errors.New("docker not available")

// UnknownKindText is the error of the result an agent answers a command kind it was not built with.
func UnknownKindText(kind CommandKind) string { return unknownKindPrefix + string(kind) }

const unknownKindPrefix = "unknown command kind "

// IsMonitorOnlyRefusal reports whether a result's error is a monitor-only agent's refusal.
func IsMonitorOnlyRefusal(errText string) bool { return errText == ErrTextMonitorOnly }

// IsUnknownKindRefusal reports whether a result's error is an agent saying it does not know the command kind.
func IsUnknownKindRefusal(errText string) bool { return strings.HasPrefix(errText, unknownKindPrefix) }

// Mode is how the hub reaches a host. There are two, and everything
// downstream of a report is the same for both.
type Mode string

const (
	// ModeAgent is a host running the agent, which connects out to the hub.
	ModeAgent Mode = "agent"
	// ModeSSH is a host the hub connects out to over SSH, running the same
	// collectors itself. It has no host token.
	ModeSSH Mode = "ssh"
)

// Valid reports whether m is a known mode.
func (m Mode) Valid() bool {
	return m == ModeAgent || m == ModeSSH
}

// Host is a machine the hub knows about, as the API and MCP present it.
//
// Mode is what says whether the SSH fields mean anything: on an agent host
// they are empty, SSHPort excepted, which reads back as the 22 its column
// defaults to and describes nothing. None of them is a secret on an SSH host
// either — SSHKeyPath names a private key on the hub's own filesystem
// without carrying it, and SSHHostKey is the remote host's public key,
// pinned on first contact, which is public by definition.
type Host struct {
	ID        string    `json:"id"`     // short random id assigned when the host is added
	OrgID     string    `json:"org_id"` // the organization that owns it
	Name      string    `json:"name"`   // chosen when the host is added; the agent's own hostname is in Info
	Mode      Mode      `json:"mode"`
	Info      HostInfo  `json:"info"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Online    bool      `json:"online"` // reported within the offline threshold
	Latest    *Sample   `json:"latest,omitempty"`
	// ProxyEnabled and ProxyEmail are the proxy on this host: whether the
	// hub drives one, and the address a certificate authority is given for
	// the account. See "Proxy".
	ProxyEnabled bool   `json:"proxy_enabled"`
	ProxyEmail   string `json:"proxy_email"`
	// TunnelID names the tunnel credential this host is reached through, and
	// is empty for a host with a public address of its own. TunnelHostname is
	// the public name that tunnel serves, and TunnelProviderID the provider's
	// own id for it -- empty for a relay, which has none. See "Proxy".
	TunnelID         string `json:"tunnel_id"`
	TunnelHostname   string `json:"tunnel_hostname"`
	TunnelProviderID string `json:"tunnel_provider_id"`
	// WildcardDomain is the domain whose DNS wildcard, "*.<this>", the
	// operator has pointed at this host, empty for a host with none. It is
	// what gives every application deployed here an instant address at
	// "<application>-<environment>.<this>" before a custom domain is set.
	// See "Proxy".
	WildcardDomain string `json:"wildcard_domain"`
	SSHAddress     string `json:"ssh_address"` // the name or address the hub connects to
	SSHUser        string `json:"ssh_user"`
	SSHPort        int    `json:"ssh_port"`
	SSHKeyPath     string `json:"ssh_key_path"` // where the hub reads its private key at connect time
	SSHHostKey     string `json:"ssh_host_key"` // the pinned public key, one authorized_keys line; empty until first contact
	// OSUpdates is the last update state the host reported since the hub started; null when none, as in SSH mode.
	OSUpdates *OSUpdates `json:"os_updates"`
}

// Severity grades an event.
type Severity string

const (
	Info     Severity = "info"
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

// Rank orders severities from least to most urgent. It is what makes a
// route's MinSeverity a floor: an event clears it when the event's own rank
// is at least the route's.
func (s Severity) Rank() int {
	switch s {
	case Critical:
		return 2
	case Warning:
		return 1
	default:
		return 0
	}
}

// Event kinds. Every state change the hub detects is one of these, and each
// "down" kind has a matching "up" kind so alerts can be resolved —
// host_key_changed being the exception, because nothing resolves it but a
// person deciding the new key is the right one.
const (
	EventHostOnline         = "host_online"
	EventHostOffline        = "host_offline"
	EventUnitFailed         = "unit_failed"
	EventUnitRecovered      = "unit_recovered"
	EventContainerExited    = "container_exited"
	EventContainerRecovered = "container_recovered"
	// EventContainerRemoved is a running container that is gone and that nothing was meant to restart. It opens no
	// alert.
	EventContainerRemoved = "container_removed"
	// EventContainerUnhealthy is raised for a container whose Docker health check fails; EventContainerHealthy
	// resolves it.
	EventContainerUnhealthy = "container_unhealthy"
	EventContainerHealthy   = "container_healthy"
	// EventStackDegraded is raised for a compose stack that leaves running; EventStackRecovered resolves it.
	EventStackDegraded  = "stack_degraded"
	EventStackRecovered = "stack_recovered"
	// EventUnitRestarted is raised for a unit systemd restarted since the last report; EventUnitSteady
	// resolves it once the unit has gone a quiet window without another restart.
	EventUnitRestarted = "unit_restarted"
	EventUnitSteady    = "unit_steady"
	// EventContainerRestarted and EventContainerSteady are the same pair for Docker's restart policy.
	EventContainerRestarted = "container_restarted"
	EventContainerSteady    = "container_steady"
	// EventTimersUnknown is raised for a host whose agent has been unable to read its timers for a quiet window;
	// EventTimersKnown resolves it once a report names no unknown unit.
	EventTimersUnknown = "timers_unknown"
	EventTimersKnown   = "timers_known"
	// EventUpdatesPending is raised for a host whose security updates have waited past the window;
	// EventUpdatesApplied resolves it. EventRebootPending and EventRebootDone are the same pair for a required reboot.
	EventUpdatesPending = "updates_pending"
	EventUpdatesApplied = "updates_applied"
	EventRebootPending  = "reboot_pending"
	EventRebootDone     = "reboot_done"
	// EventCertExpiring is raised for a verified certificate within the hub's warning window of its not_after;
	// EventCertRenewed resolves it. EventCertInvalid is raised for a certificate that failed its handshake or its
	// verification or has expired; EventCertValid resolves it. Two pairs, because an alert never escalates.
	EventCertExpiring      = "cert_expiring"
	EventCertRenewed       = "cert_renewed"
	EventCertInvalid       = "cert_invalid"
	EventCertValid         = "cert_valid"
	EventDiskHigh          = "disk_high"
	EventDiskNormal        = "disk_normal"
	EventCheckDown         = "check_down"
	EventCheckUp           = "check_up"
	EventListenerOpened    = "listener_opened"
	EventListenerClosed    = "listener_closed"
	EventHostKeyChanged    = "host_key_changed"
	EventCleanupRan        = "cleanup_ran"
	EventCleanupFailed     = "cleanup_failed"
	EventAction            = "action"
	EventDeploySucceeded   = "deploy_succeeded"
	EventDeployFailed      = "deploy_failed"
	EventProxyConfigured   = "proxy_configured"
	EventProxyFailed       = "proxy_failed"
	EventTunnelConfigured  = "tunnel_configured"
	EventTunnelFailed      = "tunnel_failed"
	EventServerProvisioned = "server_provisioned"
	EventServerFailed      = "server_failed"
	EventServerDeleted     = "server_deleted"
	EventServerRebooted    = "server_rebooted"
	// The hosted mode's pair, raised on the organization rather than on a
	// host: a subscription that started paying, and one that stopped. They
	// are events because alerting only ever consumes events, and a fleet
	// going dark for a billing reason is worth routing like any other.
	EventSubscriptionActivated = "subscription_activated"
	EventSubscriptionLapsed    = "subscription_lapsed"
	// EventAgentUpdated fires when a report's HostInfo.AgentVersion differs
	// from the version the host last reported: a self_update command
	// completed and the agent restarted into the new binary.
	EventAgentUpdated = "agent_updated"
	// EventHubUpdated fires once a hub self-update, applied by `mach hub
	// update`, has stayed up long enough to be called healthy. It is
	// recorded into every organization the hub holds, since the update is
	// the whole hub's and belongs to no tenant more than another.
	EventHubUpdated      = "hub_updated"
	EventRuleFired       = "rule_fired"
	EventRuleCleared     = "rule_cleared"
	EventBackupSucceeded = "backup_succeeded"
	EventBackupFailed    = "backup_failed"
	// EventTaskSucceeded and EventTaskFailed record one run of an
	// application's scheduled task, with the task's own output in the
	// message. Neither is in the alerting vocabulary: a task is an act that
	// ended, not a state that resolves itself, exactly as a deploy is.
	EventTaskSucceeded = "task_succeeded"
	EventTaskFailed    = "task_failed"
	// EventRunbookPending records a run of a runbook waiting for a person to
	// allow it, with the steps it would take in the message. It is a warning
	// and not info because it is the one event somebody has to act on for
	// anything further to happen, and a route is how they hear about it.
	EventRunbookPending = "runbook_pending"
	// EventRunbookDecided is what resolves a pending run's alert: a person
	// approved or rejected it, and nobody has to be told about it again. It
	// is the "up" kind runbook_pending is paired with in alerting, which is
	// the only reason a decision is an event of its own beside the action
	// that records who made it.
	EventRunbookDecided = "runbook_decided"
	// EventRunbookSucceeded and EventRunbookFailed record how a run ended,
	// the failed one naming the step it stopped at. Neither is in the
	// alerting vocabulary, for the reason a task's and a deploy's are not: a
	// run is an act that ended, not a state that resolves itself.
	EventRunbookSucceeded = "runbook_succeeded"
	EventRunbookFailed    = "runbook_failed"
	// EventNotificationFailed is a notifier's own event, raised when a channel
	// refuses a delivery. Subject is the channel's name; it is never paired
	// with a resolving kind, since a delivery is not retried and there is
	// nothing to recover from.
	EventNotificationFailed = "notification_failed"
	// EventTerminalOpened and EventTerminalClosed record one web terminal
	// session: who opened it, on which host, inside which container if any,
	// and -- on the close -- what ended it. Both carry the person as the
	// actor, which is what makes them the record of the act, exactly as
	// cleanup_ran is for a cleanup somebody asked for. Subject is the
	// container, or "" for a shell on the host itself. Neither is in the
	// alerting vocabulary: a session is an act that ended, not a state that
	// resolves itself.
	EventTerminalOpened = "terminal_opened"
	EventTerminalClosed = "terminal_closed"
	// EventTwoFactorLocked records that wrong codes locked a person's second
	// step. Subject is their email. It is a warning, written in every
	// organization the person belongs to, and in no alerting pair: a lock
	// ends by itself.
	EventTwoFactorLocked = "two_factor_locked"
	// EventPreviewRemoved records a preview taken off its host, EventPreviewRemovalFailed one that could not be
	// (a warning, written on the first failure and every sixtieth after), and EventPreviewSkipped a pull request
	// left without a preview because the application already has its most. None is in the alerting vocabulary.
	EventPreviewRemoved       = "preview_removed"
	EventPreviewRemovalFailed = "preview_removal_failed"
	EventPreviewSkipped       = "preview_skipped"
)

// Event is something that happened: a state change, a threshold crossing, or
// an action someone took through the API or MCP.
type Event struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	HostID   string    `json:"host_id,omitempty"`
	Kind     string    `json:"kind"`
	Subject  string    `json:"subject"` // unit name, container name, check name, mount path, or "" for host- or organization-level
	Message  string    `json:"message"`
	Severity Severity  `json:"severity"`
	Actor    string    `json:"actor,omitempty"` // token name, for EventAction, EventCleanupRan and EventCleanupFailed
}

// Check is an HTTP uptime probe the hub runs on a schedule.
type Check struct {
	ID              int64  `json:"id"`
	OrgID           string `json:"org_id"` // the organization that owns it
	Name            string `json:"name"`
	URL             string `json:"url"`
	IntervalSeconds int    `json:"interval_seconds"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	ExpectStatus    int    `json:"expect_status"` // 0 means any 2xx
	Enabled         bool   `json:"enabled"`
	// ApplicationID is the application the check counts against, empty when it is bound to none.
	ApplicationID string `json:"application_id"`
}

// CheckResult is one probe of a check.
type CheckResult struct {
	CheckID   int64     `json:"check_id"`
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	Status    int       `json:"status"` // HTTP status, 0 when the request failed
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

// The metrics a threshold alert rule may watch. This is the whole vocabulary:
// a rule's metric column is checked against it wherever a rule is created,
// and the evaluator recognises no other name.
const (
	MetricCPUPercent     = "cpu_percent"
	MetricMemoryPercent  = "memory_percent"
	MetricDiskMaxPercent = "disk_max_percent"
	MetricLoad1          = "load1"
)

// The comparisons a threshold alert rule may make.
const (
	OpGreaterThan = "gt"
	OpLessThan    = "lt"
)

// AlertRule is a threshold on one of a host's metrics: once Op(value,
// Threshold) has held for ForSeconds, the evaluator fires it; once it stops
// holding, the evaluator clears it. A rule with no HostID watches every host
// in its organization.
type AlertRule struct {
	ID         string    `json:"id"`
	OrgID      string    `json:"org_id"` // the organization that owns it
	Name       string    `json:"name"`
	HostID     string    `json:"host_id,omitempty"` // "" means every host in the organization
	Metric     string    `json:"metric"`            // cpu_percent, memory_percent, disk_max_percent or load1
	Op         string    `json:"op"`                // gt or lt
	Threshold  float64   `json:"threshold"`
	ForSeconds int       `json:"for_seconds"` // 0 fires on the first breach
	Severity   Severity  `json:"severity"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
}

// ChannelKind names a notification channel's transport.
type ChannelKind string

const (
	ChannelWebhook  ChannelKind = "webhook"
	ChannelSlack    ChannelKind = "slack"
	ChannelDiscord  ChannelKind = "discord"
	ChannelTelegram ChannelKind = "telegram"
	ChannelEmail    ChannelKind = "email"
)

// channelConfigFields is the config keys each kind requires, the whole of
// what the hub spec's alerting requirement promises a channel of that kind
// needs to send anything: webhook and slack and discord post JSON to a URL,
// telegram calls the bot API with a token and a chat, email goes out through
// the hub's own SMTP settings and needs only an address to send to.
var channelConfigFields = map[ChannelKind][]string{
	ChannelWebhook:  {"url"},
	ChannelSlack:    {"webhook_url"},
	ChannelDiscord:  {"webhook_url"},
	ChannelTelegram: {"bot_token", "chat_id"},
	ChannelEmail:    {"to"},
}

// channelSecretFields is the subset of each kind's config that Redacted
// hides: a webhook URL or a bot token is a bearer credential in disguise,
// while telegram's chat_id and email's to are addresses, not secrets.
var channelSecretFields = map[ChannelKind][]string{
	ChannelWebhook:  {"url"},
	ChannelSlack:    {"webhook_url"},
	ChannelDiscord:  {"webhook_url"},
	ChannelTelegram: {"bot_token"},
}

// Valid reports whether k is a known channel kind.
func (k ChannelKind) Valid() bool {
	_, ok := channelConfigFields[k]
	return ok
}

// Channel is a configured notification destination: a name, a transport
// kind, and the per-kind fields Config holds. Config's secrets — a webhook
// URL, a bot token — are stored as given (encrypting them at rest is part
// of the change security-hardening) and never logged; Redacted is what an
// API or MCP response shows
// instead of the real value.
type Channel struct {
	ID        int64             `json:"id"`
	OrgID     string            `json:"org_id"` // the organization that owns it
	Name      string            `json:"name"`
	Kind      ChannelKind       `json:"kind"`
	Config    map[string]string `json:"config"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"created_at"`
}

// ValidateConfig reports whether c.Kind is known and c.Config carries every
// field that kind requires. It is checked once, when a channel is created —
// after that, Config is only ever read.
func (c Channel) ValidateConfig() error {
	fields, ok := channelConfigFields[c.Kind]
	if !ok {
		return Refused(fmt.Errorf("unknown channel kind %q", c.Kind))
	}
	for _, field := range fields {
		if strings.TrimSpace(c.Config[field]) == "" {
			return Refused(fmt.Errorf("channel kind %q requires config field %q", c.Kind, field))
		}
	}
	return nil
}

// Redacted returns a copy of c with every secret field in Config replaced by
// "<redacted>", safe to encode into an API response or a tool result. c
// itself is never modified, so a caller that reads a redacted copy can never
// write the placeholder back over the real value.
func (c Channel) Redacted() Channel {
	fields := channelSecretFields[c.Kind]
	if len(fields) == 0 || len(c.Config) == 0 {
		return c
	}
	cfg := make(map[string]string, len(c.Config))
	for k, v := range c.Config {
		cfg[k] = v
	}
	for _, field := range fields {
		if _, ok := cfg[field]; ok {
			cfg[field] = "<redacted>"
		}
	}
	c.Config = cfg
	return c
}

// Route sends an event to a channel: an event matches when its kind equals
// Kind (or Kind is "", matching every kind), its host equals HostID (or
// HostID is "", matching every host), and its severity is at or above
// MinSeverity.
type Route struct {
	ID          int64    `json:"id"`
	OrgID       string   `json:"org_id"` // the organization that owns it
	ChannelID   int64    `json:"channel_id"`
	Kind        string   `json:"kind,omitempty"`    // an event kind such as unit_failed; "" matches every kind
	HostID      string   `json:"host_id,omitempty"` // a host id; "" matches every host
	MinSeverity Severity `json:"min_severity"`
}

// StatusPage is a public status page: a title and description, and an
// ordered list of checks shown at /status/{slug} with no authentication.
type StatusPage struct {
	ID          int64     `json:"id"`
	OrgID       string    `json:"org_id"` // the organization that owns it
	Slug        string    `json:"slug"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Enabled     bool      `json:"enabled"`
	Checks      []int64   `json:"checks"` // check ids, in the order the page shows them
	CreatedAt   time.Time `json:"created_at"`
}

// CleanupSchedule is a host's own Docker cleanup policy: run a docker_prune
// command over Kinds every EveryHours, or as soon as the root filesystem
// crosses WhenDiskOver percent, whichever comes first -- never more often
// than once an hour either way. WhenDiskOver 0 means the disk never
// triggers this schedule on its own, the way Check's ExpectStatus 0 means
// "any 2xx" rather than carrying a pointer for the same absence.
type CleanupSchedule struct {
	ID           int64       `json:"id"`
	OrgID        string      `json:"org_id"` // the organization that owns it
	HostID       string      `json:"host_id"`
	Kinds        []PruneKind `json:"kinds"`
	EveryHours   int         `json:"every_hours"`
	WhenDiskOver int         `json:"when_disk_over,omitempty"` // percent; 0 means disk never triggers this schedule
	Enabled      bool        `json:"enabled"`
	LastRun      time.Time   `json:"last_run"` // the zero time if it has never run
}

// Scope is a permission carried by an API token.
type Scope string

const (
	ScopeRead Scope = "read" // list, get, logs, metrics, events
	ScopeAct  Scope = "act"  // restart, create and delete checks
)

// Token is an API credential as presented to clients. The secret is never
// stored or shown again after creation; the hub keeps only its hash.
type Token struct {
	ID        int64     `json:"id"`
	OrgID     string    `json:"org_id"` // the organization the token acts in
	Name      string    `json:"name"`
	Scopes    []Scope   `json:"scopes"`
	ProjectID string    `json:"project_id"` // the one project it is restricted to; "" when it is not
	CreatedAt time.Time `json:"created_at"`
	LastUsed  time.Time `json:"last_used"`
	ExpiresAt time.Time `json:"expires_at"` // the zero time means never
	RevokedAt time.Time `json:"revoked_at"` // the zero time means still live

	// ClientName, ConsentedBy and RefreshExpiresAt are empty for a static token. A grant a person consented to
	// carries the name its client registered under, that person's email and when its refresh secret stops working;
	// ClientID and UserID name the rows they come from.
	ClientName       string    `json:"client"`
	ConsentedBy      string    `json:"consented_by"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	ClientID         string    `json:"-"`
	UserID           string    `json:"-"`
}

// The lives of what an OAuth grant is made of.
const (
	// OAuthCodeLife is how long an authorization code can be exchanged.
	OAuthCodeLife = 60 * time.Second
	// OAuthAccessLife is how long an access secret authenticates.
	OAuthAccessLife = time.Hour
	// OAuthRefreshLife is how long a refresh secret works.
	OAuthRefreshLife = 30 * 24 * time.Hour
)

// OAuthClient is a public client that registered itself: no secret, only the redirect URIs it may be sent back to.
type OAuthClient struct {
	ID           string    `json:"client_id"`
	Name         string    `json:"client_name"`
	RedirectURIs []string  `json:"redirect_uris"`
	CreatedAt    time.Time `json:"created_at"`
	LastUsed     time.Time `json:"last_used"`
}

// OAuthCode is what a person's consent wrote down: the authorization code's row, without the code itself, which is
// stored only as its SHA-256.
type OAuthCode struct {
	ClientID      string
	OrgID         string
	UserID        string
	Scopes        []Scope
	RedirectURI   string
	CodeChallenge string
	Resource      string
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

// Has reports whether the token carries scope s.
func (t Token) Has(s Scope) bool {
	for _, have := range t.Scopes {
		if have == s {
			return true
		}
	}
	return false
}

// Organization is the tenant: every host, token, check, event and alert
// belongs to exactly one, and nothing crosses from one to another.
type Organization struct {
	ID        string    `json:"id"` // eight hex characters, assigned when it is created
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// PlanID is the plan whose host limit applies to it, `free` on a hub
	// that has never been a hosted one.
	PlanID string `json:"plan_id"`
	// DisabledAt is when a lapsed subscription closed the organization's
	// doors, or the zero time while it is open. The rows stay; only the
	// doors close, so paying again brings the fleet back rather than
	// rebuilding it.
	DisabledAt time.Time `json:"disabled_at"`
}

// Disabled reports whether this organization's subscription has lapsed.
func (o Organization) Disabled() bool { return !o.DisabledAt.IsZero() }

// Plan is one tier of the hosted product: what it costs and how many hosts it
// allows. Plans are the same for every organization, so the table carries no
// org_id and no row-level security -- see the hosted-mode spec.
type Plan struct {
	ID   string `json:"id"`   // slug: free, starter, fleet
	Name string `json:"name"` // what the billing page calls it
	// HostLimit is how many hosts the plan allows; 0 means unlimited.
	HostLimit int `json:"host_limit"`
	// PriceMinor is the per-month price in the currency's minor units, which
	// is the one arithmetic-free way to keep money in a database. It becomes
	// a payments.Money only at the provider boundary.
	PriceMinor int    `json:"price_minor"`
	Currency   string `json:"currency"`
	// ProviderPlanRef is the payment link the provider sells this plan
	// through, empty while nobody has created one.
	ProviderPlanRef string `json:"provider_plan_ref"`
	Active          bool   `json:"active"`
	SortOrder       int    `json:"sort_order"`
}

// Unlimited reports whether this plan allows any number of hosts.
func (p Plan) Unlimited() bool { return p.HostLimit <= 0 }

// Subscription is one organization's current standing with the payment
// provider. There is at most one row per organization: a subscription that
// ends is updated, never appended to, and the event log is the history.
type Subscription struct {
	OrgID  string `json:"org_id"`
	PlanID string `json:"plan_id"`
	// Status is payments.SubscriptionStatus's vocabulary -- ACTIVE, TRIALING,
	// PAST_DUE, CANCELLED, EXPIRED, PAUSED, INCOMPLETE, UNKNOWN -- as the
	// provider last reported it. It is a string here because internal/model
	// is what every layer shares and the payment SPI is not.
	Status string `json:"status"`
	// Provider is the adapter that reported it, matching payments.Provider's
	// own ID.
	Provider string `json:"provider"`
	// ProviderRef is the provider's identifier for the subscription, empty
	// between a completed checkout and the first event that names one.
	ProviderRef string `json:"provider_ref"`
	// CustomerRef is the provider's identifier for the subscriber -- for the
	// adapter machinator ships, the email the checkout was opened with. It is
	// what binds the provider's first subscription webhook, which carries no
	// metadata of ours, to the organization that started the checkout.
	CustomerRef       string    `json:"customer_ref"`
	CurrentPeriodEnd  time.Time `json:"current_period_end"`
	CancelAtPeriodEnd bool      `json:"cancel_at_period_end"`
	// ObservedAt is when what this row says was true at the provider -- an
	// event's occurredAt, a snapshot's observedAt -- and the zero time while
	// nothing has said. Delivery is unordered, so a fact observed before this
	// one is dropped rather than applied.
	ObservedAt time.Time `json:"observed_at"`
	// PendingPlanID is a plan change the provider scheduled for the end of the
	// paid period, empty when none is waiting. It moves into PlanID once
	// PendingAt has passed.
	PendingPlanID string    `json:"pending_plan_id"`
	PendingAt     time.Time `json:"pending_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CheckoutAttempt is one visit to a payment provider's hosted checkout: which
// organization started it, which plan for, and how far it got.
//
// It exists so that starting a checkout cannot damage the subscription an
// organization is already paying for. The attempt is written before the
// browser is redirected, and the subscription row is replaced only once the
// provider has confirmed the subscription the checkout produced.
type CheckoutAttempt struct {
	ID     string `json:"id"`
	OrgID  string `json:"org_id"`
	PlanID string `json:"plan_id"`
	// Provider is the adapter it was opened through, matching
	// payments.Provider's own ID.
	Provider string `json:"provider"`
	// CheckoutRef is the provider's handle for the checkout, empty until the
	// provider has answered with one.
	CheckoutRef string `json:"checkout_ref"`
	// CustomerRef is who it was opened for, which is what the provider's
	// first subscription event finds the attempt by.
	CustomerRef string    `json:"customer_ref"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

// The four states a checkout attempt passes through, spelled the way the
// table's own CHECK constraint holds them.
const (
	// CheckoutAttemptOpen is redirected, with nothing heard back. An
	// abandoned checkout stays here, which is the whole record of it.
	CheckoutAttemptOpen = "open"
	// CheckoutAttemptPaid is a completed checkout that is not a subscription
	// yet: the organization already holds one the provider has named, and the
	// replacement waits for the new subscription's own event.
	CheckoutAttemptPaid = "paid"
	// CheckoutAttemptCompleted is promoted into the subscriptions table.
	CheckoutAttemptCompleted = "completed"
	// CheckoutAttemptFailed is one the provider refused to start, so no
	// browser ever went anywhere.
	CheckoutAttemptFailed = "failed"
)

// ErrPlanLimit is what every refusal to add a host past a plan's limit wraps.
// The API answers it with 402 and the CLI prints it; both test it with
// errors.Is and never by reading the message.
var ErrPlanLimit = errors.New("plan limit reached")

// PlanLimitError names the plan that refused and the limit it holds, so the
// 402 can say which without the caller looking the plan up again.
type PlanLimitError struct {
	Plan      string
	HostLimit int
}

func (e *PlanLimitError) Error() string {
	return fmt.Sprintf("plan limit reached: %s allows %d hosts", e.Plan, e.HostLimit)
}

// Unwrap is what makes errors.Is(err, ErrPlanLimit) the way this is tested.
func (e *PlanLimitError) Unwrap() error { return ErrPlanLimit }

// Role is what a member may do inside one organization. It is not a scope: a
// scope is what an API token carries, a role is what a person has.
type Role string

const (
	RoleOwner    Role = "owner"    // everything, including the organization itself
	RoleAdmin    Role = "admin"    // members, hosts, tokens and checks
	RoleOperator Role = "operator" // restart a unit or a container
	RoleViewer   Role = "viewer"   // read
)

// Roles is every role, strongest first — the order the CLI lists them in and
// the order a role picker offers them.
var Roles = []Role{RoleOwner, RoleAdmin, RoleOperator, RoleViewer}

// MayAct reports whether a member holding r may hold the act scope: every role but viewer.
func (r Role) MayAct() bool { return r.Valid() && r != RoleViewer }

// Valid reports whether r is one of the four roles.
func (r Role) Valid() bool {
	for _, known := range Roles {
		if r == known {
			return true
		}
	}
	return false
}

// User is a person who signs in to the dashboard. IsAdmin is the platform
// operator, which is not a role in any organization: it sees every
// organization and belongs to none of them by virtue of it.
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"` // lower-cased; the name they sign in with
	Name      string    `json:"name"`
	IsAdmin   bool      `json:"is_admin"`
	Active    bool      `json:"active"` // a user is deactivated, never deleted
	CreatedAt time.Time `json:"created_at"`
	// TwoFactor is whether a TOTP second factor is enabled. It is off the
	// wire: no API route and no MCP tool reveals whether a person has one.
	TwoFactor bool `json:"-"`
}

// Membership is one user's role in one organization.
type Membership struct {
	OrgID     string    `json:"org_id"`
	UserID    string    `json:"user_id"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// Invitation is an offer of a membership, addressed to an email and accepted
// with a secret that is shown once. Nothing sends one yet.
type Invitation struct {
	ID         string    `json:"id"`
	OrgID      string    `json:"org_id"`
	Email      string    `json:"email"`
	Role       Role      `json:"role"`
	ExpiresAt  time.Time `json:"expires_at"`
	AcceptedAt time.Time `json:"accepted_at"` // the zero time while it is outstanding
}

// Principal is who a request is made on behalf of and, above all, which
// organization it acts in. Exactly one of Token and User is set: a token for
// the API and MCP, a user for the dashboard.
//
// It is built by the hub's authentication and by nothing else, which is the
// whole point: every organization-scoped call takes a Principal, so the
// organization can only ever come from a presented credential and never from
// a path, a query or a body.
type Principal struct {
	OrgID string
	Token *Token
	User  *User
	Role  Role // the user's role in OrgID; empty for a token
	// Reach is which projects of OrgID the principal may see, and at what
	// role. It is set where the principal is built, and its zero value
	// reaches nothing.
	Reach Reach `json:"-"`
}

// Actor names who took an action, for the event that records it: the token's
// name, or the user's email.
func (p Principal) Actor() string {
	switch {
	case p.Token != nil:
		return p.Token.Name
	case p.User != nil:
		return p.User.Email
	}
	return ""
}

// Has reports whether the principal carries scope s. A dashboard user carries
// none: the dashboard is read-only, so nothing there needs one yet.
func (p Principal) Has(s Scope) bool {
	return p.Token != nil && p.Token.Has(s)
}

// Status is the fleet summary shown on the dashboard and returned by
// GET /api/status and the MCP status tool.
type Status struct {
	Hosts            int `json:"hosts"`
	HostsOnline      int `json:"hosts_online"`
	UnitsFailed      int `json:"units_failed"`
	ContainersExited int `json:"containers_exited"` // containers that are not running
	ChecksDown       int `json:"checks_down"`
	OpenAlerts       int `json:"open_alerts"`
}

// Release is one published machinator version, as GET /api/releases lists
// them. Current marks the one the hub answering the request is itself
// running; at most one entry ever carries it.
type Release struct {
	Version string `json:"version"`
	Current bool   `json:"current"`
}

// ErrInvalidName is returned for a unit or container name that could not be
// safe to hand to a tool.
var ErrInvalidName = errors.New("invalid name")

// Names systemd and Docker accept are strictly narrower than this, but this is
// the boundary that matters: nothing here can be mistaken for a flag, a path
// segment, or shell syntax.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:-]{0,255}$`)

// ValidName reports whether s is safe to use as a unit or container name in a
// command. Reject before use; do not sanitise.
func ValidName(s string) bool {
	return namePattern.MatchString(s)
}

// ErrInvalidVersion is returned for a self_update target that ValidVersion
// refuses.
var ErrInvalidVersion = errors.New("invalid version")

// versionPattern is a release tag: an optional "v", then three dot-separated
// numbers. Nothing here is ever a flag, a path segment or shell syntax
// either, but it is checked on its own rather than folded into ValidName
// because a version is not a unit or a container name and a caller reading
// ErrInvalidVersion should not have to guess which check refused it.
var versionPattern = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

// ValidVersion reports whether s is shaped like a release tag machinator
// publishes: an optional leading "v", then major.minor.patch. Reject before
// use; do not sanitise.
func ValidVersion(s string) bool {
	return versionPattern.MatchString(s)
}

// NormalizeVersion strips a version string's optional leading "v", so a
// release tag ("v0.3.1", what GitHub and a caller of self_update both use)
// and the same version as a running machinator reports of itself ("0.3.1",
// Go's stamp without its "v") compare
// equal. Callers comparing a requested version against a reported one
// should normalize both sides with this rather than compare the raw
// strings.
func NormalizeVersion(s string) string {
	return strings.TrimPrefix(s, "v")
}

// ReleaseSHA256Header is the response header the hub sets on
// GET /api/agent/release/{version}/{arch}, carrying the hex SHA-256 of the
// exact bytes in the body. The agent verifies its download against it before
// ever writing them to disk; the hub has already verified the same bytes
// against the release's own checksums file before computing it.
const ReleaseSHA256Header = "X-Machinator-Sha256"

// StackKind says which kind of stack a StackToReapply is.
type StackKind string

// The stacks that can be started again.
const (
	StackDatabase StackKind = "database"
	StackTunnel   StackKind = "tunnel"
)

// StackToReapply is one Redis database or one Cloudflare tunnel still started with a secret on its command line,
// with where it runs and what that host's agent last said. ID is the database's id, or the host's for a tunnel.
type StackToReapply struct {
	Kind         StackKind `json:"kind"`
	OrgID        string    `json:"org_id"`
	OrgName      string    `json:"org_name"`
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	HostID       string    `json:"host_id"`
	HostName     string    `json:"host_name"`
	AgentVersion string    `json:"agent_version"`
	Online       bool      `json:"online"`
	LastSeen     time.Time `json:"last_seen"`
}
