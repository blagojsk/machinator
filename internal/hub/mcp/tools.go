package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Defaults for the parameters a tool lets a caller omit. They match the ones
// the API answers with, because the two are one contract described twice.
const (
	defaultMetricsSince      = "1h"
	defaultMetricsStep       = 60
	defaultEventsSince       = "24h"
	defaultCheckResultsSince = "24h"
	// containerStateRunning is the one Docker state that isn't "stopped" for
	// the purposes of get_host — restarting and paused are not running
	// either, but calling them stopped would tell an operator to bring up a
	// container that is already coming up.
	containerStateRunning = "running"
)

// toolset holds what every tool handler needs and nothing a handler could
// mutate: the service to call, the principal calls are made on behalf of when
// the request carries none of its own, and where to log the failures a client
// never sees the detail of. One toolset serves the one server NewServer builds
// it for, which over HTTP outlives many requests: each handler asks
// [toolset.caller] who made this one.
type toolset struct {
	svc       *hub.Service
	principal model.Principal
	log       *slog.Logger
	clock     Clock
	feed      Feed
	registry  *Registry
	server    *mcp.Server
}

// caller is the principal a call acts on behalf of -- which is where its
// organization comes from, since no tool takes one. Over HTTP it is the one
// authenticated for this request, so a demotion or a narrowed grant is seen by
// the next call of a session that is already open; a server with no HTTP
// request behind it acts as the principal it was built for.
func (t *toolset) caller(ctx context.Context) model.Principal {
	if p, ok := principalFromContext(ctx); ok {
		return p
	}
	return t.principal
}

// errForbidden is returned verbatim by an act tool's handler when the calling
// token lacks the act scope. Every act tool has exactly this failure mode
// and no other, so there is one message and one place it is spelled.
var errForbidden = errors.New("forbidden: token lacks act scope")

// requireAct is the first line of every act tool's handler. Checking here,
// before a single call to svc, is what makes the refusal reach a read-only
// token without also depending on whether the host or the unit it named
// exist.
func (t *toolset) requireAct(ctx context.Context) error {
	if !t.caller(ctx).Has(model.ScopeAct) {
		return errForbidden
	}
	return nil
}

// toolErr turns a Service error into what a handler returns to the SDK.
//
// The four errors a client is meant to read and act on come back as a plain
// Go error carrying exactly the text the table in the mcp spec promises:
// AddTool's wrapper turns a plain error into a CallToolResult with IsError
// true and that text as content, which is what lets a model see "not found"
// or "timed out" and decide what to do next instead of being handed a
// protocol failure it can't introspect. Anything else is a [*jsonrpc.Error],
// which the SDK relays as a protocol-level failure rather than a tool result,
// and is logged here because a handler that returns it never sees it again.
func (t *toolset) toolErr(err error, what string) error {
	if known := knownErr(err, what); known != nil {
		return known
	}
	t.log.Error("mcpserver: tool call failed", "what", what, "error", err)
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
}

// requestErr is toolErr for a Service call whose route answers every failure
// it has no sentinel for with 400 -- a blank name, a value out of range, a name
// already taken -- because all of them are about what the caller sent. The
// sentence Service wrote comes back as a tool error rather than a protocol
// failure, and a failure that is the hub's own is still left to toolErr.
func (t *toolset) requestErr(err error, what string) error {
	if known := knownErr(err, what); known != nil {
		return known
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNoSecretsKey) || errors.Is(err, store.ErrDecrypt) {
		return t.toolErr(err, what)
	}
	return errors.New(err.Error())
}

// knownErr is the tool error a sentinel Service returns becomes, or nil when
// err is not one of the sentinels a client is meant to read.
func knownErr(err error, what string) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("not found: %s", what)
	case errors.Is(err, model.ErrInvalidName):
		return errors.New("invalid name")
	case errors.Is(err, model.ErrInvalidVersion):
		return errors.New("invalid version")
	case errors.Is(err, hub.ErrInvalidSince), errors.Is(err, hub.ErrTokenRestricted),
		errors.Is(err, hub.ErrNeedsEveryProject), errors.Is(err, hub.ErrNeedsContainerProject):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrEnvironmentNeedsProject), errors.Is(err, hub.ErrServerNotRunning):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrIncidentSubjectRequired):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrIncidentSubjectAmbiguous):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrHostUnreachable):
		return errors.New("host unreachable: not reporting")
	case errors.Is(err, hub.ErrCommandTimeout):
		return errors.New("timed out waiting for the host")
	case errors.Is(err, store.ErrRunbookInFlight):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrReleasesUnavailable):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrNoHosts), errors.Is(err, hub.ErrNoOnlineHost),
		errors.Is(err, hub.ErrNothingToRollBackTo), errors.Is(err, hub.ErrNoStorageTarget),
		errors.Is(err, hub.ErrNotRestorable), errors.Is(err, hub.ErrRestoreInFlight),
		errors.Is(err, hub.ErrDatabaseRemoving), errors.Is(err, hub.ErrDatabaseCreating),
		errors.Is(err, hub.ErrStackReapplying):
		// The call named a real application or a real backup and asked
		// something of it that cannot be done yet. That is a result a model
		// can read and decide on, exactly as "not found" is, rather than a
		// protocol failure it cannot introspect -- the same four the API
		// answers 400 to and not 500.
		return errors.New(err.Error())
	case hub.IsPreviewConflict(err), hub.IsPreviewInvalid(err), errors.Is(err, hub.ErrPreviewDeploy):
		return errors.New(err.Error())
	case errors.Is(err, model.ErrInvalidSettings), errors.Is(err, model.ErrInvalidTask), errors.Is(err, model.ErrInvalidRunbook),
		errors.Is(err, model.ErrInvalidSnooze), errors.Is(err, model.ErrInvalidEngine):
		return errors.New(err.Error())
	case errors.Is(err, hub.ErrRegistryInvalid), errors.Is(err, hub.ErrRegistryInUse),
		errors.Is(err, hub.ErrBuildHostNeedsRegistry), errors.Is(err, hub.ErrBuildHostIsTarget),
		errors.Is(err, hub.ErrGitSourceInUse), errors.Is(err, hub.ErrGitSourceKind),
		errors.Is(err, hub.ErrTunnelInUse), errors.Is(err, hub.ErrTunnelProvider),
		errors.Is(err, hub.ErrRelayHost), errors.Is(err, hub.ErrNoTunnel),
		errors.Is(err, hub.ErrInvalidEnv), errors.Is(err, store.ErrCloudCredentialInUse):
		// The caller's own mistake, and one it can act on: a tool error
		// saying what was wrong, never the protocol error the default below
		// would make of it.
		return errors.New(err.Error())
	default:
		return nil
	}
}

// orDefault returns s, or def when s is empty. Every "since" parameter in
// this package defaults to a window of history; an empty string handed
// straight to [hub.ParseSince] would instead mean "no lower bound", which is
// a different tool than the one the table in the mcp spec describes.
func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// noIn is the input for a tool that takes nothing: an empty object schema
// from a real Go type, the same as every other tool's, rather than the
// special-cased "any" the SDK offers.
type noIn struct{}

// hostIn is the argument every host-scoped tool starts with: the host to act
// on, by the id ResolveHost was given or the name it was added with.
type hostIn struct {
	Host string `json:"host" jsonschema:"the host's id or the name it was added with, as returned by list_hosts"`
}

const descStatus = "Return the fleet summary: how many hosts are online, how many units and containers are " +
	"down, how many checks are failing, and how many alerts are open. Call this first, before drilling into a " +
	"specific host, to see whether anything needs attention at all."

// status returns the fleet summary. It takes no meaningful input, so its In
// type is any rather than a struct: there is nothing for a client to get
// wrong here.
func (t *toolset) status(ctx context.Context, _ *mcp.CallToolRequest, _ any) (*mcp.CallToolResult, model.Status, error) {
	st, err := t.svc.Status(ctx, t.caller(ctx))
	if err != nil {
		return nil, model.Status{}, t.toolErr(err, "status")
	}
	return nil, st, nil
}

const descListHosts = "List every host machinator knows about, each with its latest resource sample. Use this to " +
	"find a host's id or name before calling any tool that takes one."

// listHosts returns every host, each with its latest sample.
func (t *toolset) listHosts(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Host, error) {
	hosts, err := t.svc.ListHosts(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "hosts")
	}
	return nil, hosts, nil
}

// hostDetail is get_host's structured result: the host record together with
// what is currently wrong on it, so a client that wants to know whether a
// host needs attention does not have to call list_units and list_containers
// as well.
type hostDetail struct {
	Host                   model.Host                    `json:"host"`
	FailedUnits            []model.Unit                  `json:"failed_units"`
	StoppedContainers      []model.Container             `json:"stopped_containers"`
	DiscoveredApplications []model.DiscoveredApplication `json:"discovered_applications"`
	Stacks                 []model.Stack                 `json:"stacks"`
}

const descGetHost = "Return one host's full record, its units in the failed active_state, its containers not in " +
	"the running state, the applications an existing deployment tool already manages on it, and its compose " +
	"stacks. Use this to see " +
	"everything currently wrong on a specific host in one call, once list_hosts or an event has pointed at it."

// getHost resolves host and reports what is currently wrong on it.
func (t *toolset) getHost(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, hostDetail, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, hostDetail{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	detail, stage, err := t.hostState(ctx, host)
	if err != nil {
		return nil, hostDetail{}, t.toolErr(err, fmt.Sprintf("%s for host %q", stage, in.Host))
	}
	return nil, detail, nil
}

// hostState reads what is currently wrong on host. When a read fails it names
// which one, for the caller to word the error.
func (t *toolset) hostState(ctx context.Context, host model.Host) (hostDetail, string, error) {
	failed, err := t.svc.Units(ctx, t.caller(ctx), host.ID, "failed")
	if err != nil {
		return hostDetail{}, "units", err
	}
	containers, err := t.svc.Containers(ctx, t.caller(ctx), host.ID, "")
	if err != nil {
		return hostDetail{}, "containers", err
	}
	stopped := make([]model.Container, 0, len(containers))
	for _, c := range containers {
		if c.State != containerStateRunning {
			stopped = append(stopped, c.Container)
		}
	}
	discovered, err := t.svc.DiscoveredApplications(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return hostDetail{}, "discovered applications", err
	}
	stacks, err := t.svc.Stacks(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return hostDetail{}, "stacks", err
	}
	return hostDetail{
		Host: host, FailedUnits: failed, StoppedContainers: stopped, DiscoveredApplications: discovered, Stacks: stacks,
	}, "", nil
}

// metricsIn is get_metrics' argument: the host, and how far back and how
// coarsely to look.
type metricsIn struct {
	Host        string `json:"host" jsonschema:"the host's id or name"`
	Since       string `json:"since,omitempty" jsonschema:"how far back to look: a Go duration such as 30m or 24h, a day count such as 7d, or an RFC 3339 time; defaults to 1h"`
	StepSeconds int    `json:"step_seconds,omitempty" jsonschema:"width in seconds of each averaged bucket; defaults to 60"`
}

const descGetMetrics = "Return a host's CPU, memory, disk, load and network samples since a point in time, " +
	"averaged into fixed-width buckets. Use this to see how a host's resource use has trended, not just its " +
	"latest value from get_host or list_hosts."

// tierResult is the CallToolResult a metrics tool answers with: the tier a
// series was read from -- raw samples, a 5-minute rollup or an hourly one --
// stated in the result's text content, because the structured output stays
// the plain array of samples the API itself returns and has nowhere else to
// carry it.
func tierResult(n int, tier model.Tier) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
		Text: fmt.Sprintf("%d samples, tier %s", n, tier),
	}}}
}

// getMetrics resolves host and returns its samples since the requested
// window, bucketed to the requested step.
func (t *toolset) getMetrics(ctx context.Context, _ *mcp.CallToolRequest, in metricsIn) (*mcp.CallToolResult, []model.Sample, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	since, err := hub.ParseSince(orDefault(in.Since, defaultMetricsSince), time.Now())
	if err != nil {
		return nil, nil, t.toolErr(err, "since")
	}
	step := in.StepSeconds
	if step <= 0 {
		step = defaultMetricsStep
	}
	samples, tier, err := t.svc.Metrics(ctx, t.caller(ctx), host.ID, since, time.Duration(step)*time.Second)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("metrics for host %q", in.Host))
	}
	return tierResult(len(samples), tier), samples, nil
}

const descMountUsage = "Return a host's latest usage for every mounted filesystem, not only the root. Use this " +
	"to see which mount is filling up before a disk_high event, whose subject is the mount's path, has to point " +
	"at one specifically."

// mountUsage resolves host and returns its latest per-mount disk usage.
func (t *toolset) mountUsage(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, []model.Mount, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	mounts, err := t.svc.MountUsage(ctx, t.caller(ctx), host.ID, time.Time{})
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("mounts for host %q", in.Host))
	}
	return nil, mounts, nil
}

const descListProcesses = "List a host's top processes by CPU and by memory use, from its last report. Use this " +
	"to see what is consuming resources outside of what units and containers deliberately run."

// listProcesses resolves host and returns its process inventory.
func (t *toolset) listProcesses(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, []model.Process, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	procs, err := t.svc.Processes(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("processes for host %q", in.Host))
	}
	return nil, procs, nil
}

const descListListeners = "List a host's listening TCP sockets and bound UDP sockets, from its last report. Use " +
	"this to see what is reachable on a host beyond what units and containers deliberately expose."

// listListeners resolves host and returns its listening sockets.
func (t *toolset) listListeners(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, []model.Listener, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	listeners, err := t.svc.Listeners(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("listeners for host %q", in.Host))
	}
	return nil, listeners, nil
}

// unitsIn is list_units' argument: the host, and an optional active_state to
// narrow to.
type unitsIn struct {
	Host  string `json:"host" jsonschema:"the host's id or name"`
	State string `json:"state,omitempty" jsonschema:"limit to this systemd active_state, e.g. failed or active; omit for every unit"`
}

const descListUnits = "List a host's systemd units, optionally filtered to one active_state. Use state=failed " +
	"to see exactly what is down on a host; omit it to see everything the host runs."

// listUnits resolves host and returns its units, optionally filtered.
func (t *toolset) listUnits(ctx context.Context, _ *mcp.CallToolRequest, in unitsIn) (*mcp.CallToolResult, []model.Unit, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	units, err := t.svc.Units(ctx, t.caller(ctx), host.ID, in.State)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("units for host %q", in.Host))
	}
	return nil, units, nil
}

// unitLogsIn is unit_logs' argument: which unit on which host, how many
// trailing lines, and how to narrow them.
type unitLogsIn struct {
	Host  string `json:"host" jsonschema:"the host's id or name"`
	Unit  string `json:"unit" jsonschema:"the systemd unit name, e.g. nginx.service"`
	Lines int    `json:"lines,omitempty" jsonschema:"how many trailing journal lines to fetch; defaults to 100"`
	Since string `json:"since,omitempty" jsonschema:"only lines at or after this time: a Go duration such as 30m or 2h, a day count such as 7d, or an RFC 3339 time; omit for no lower bound"`
	Match string `json:"match,omitempty" jsonschema:"only lines containing this text, case-insensitive; omit for every line"`
}

const descUnitLogs = "Fetch the last lines of a systemd unit's journal from the host, live. Narrow with since " +
	"and match to search further back than the trailing lines alone would reach. Use this to see why a unit " +
	"failed before deciding whether restart_unit is the right next step."

// unitLogs resolves host and fetches the unit's trailing journal lines.
func (t *toolset) unitLogs(ctx context.Context, _ *mcp.CallToolRequest, in unitLogsIn) (*mcp.CallToolResult, model.CommandResult, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := t.svc.UnitLogs(ctx, host, in.Unit, hub.LogQuery{Lines: in.Lines, Since: in.Since, Match: in.Match})
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("unit %q on host %q", in.Unit, in.Host))
	}
	return nil, res, nil
}

// restartUnitIn is restart_unit's argument: which unit on which host.
type restartUnitIn struct {
	Host string `json:"host" jsonschema:"the host's id or name"`
	Unit string `json:"unit" jsonschema:"the systemd unit to restart, e.g. nginx.service"`
}

const descRestartUnit = "Restart a systemd unit on a host and record who asked for it. Requires the act scope. " +
	"Use this once unit_logs shows the failure is one a restart can clear, not as a way to find out whether it is."

// restartUnit checks the act scope, resolves host, and restarts the unit.
func (t *toolset) restartUnit(ctx context.Context, _ *mcp.CallToolRequest, in restartUnitIn) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := t.svc.RestartUnit(ctx, t.caller(ctx), host, in.Unit)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("unit %q on host %q", in.Unit, in.Host))
	}
	return nil, res, nil
}

// containersIn is list_containers' argument: the host, and an optional
// Docker state to narrow to.
type containersIn struct {
	Host  string `json:"host" jsonschema:"the host's id or name"`
	State string `json:"state,omitempty" jsonschema:"limit to this Docker state, e.g. exited or running; omit for every container"`
}

const descListContainers = "List a host's Docker containers, each with its latest CPU and memory reading, " +
	"optionally filtered to one state. Use state=exited to see exactly what has stopped on a host; omit it to see " +
	"everything the host runs."

// listContainers resolves host and returns its containers, each with its
// latest resource sample, optionally filtered.
func (t *toolset) listContainers(ctx context.Context, _ *mcp.CallToolRequest, in containersIn) (*mcp.CallToolResult, []hub.ContainerStatus, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	containers, err := t.svc.Containers(ctx, t.caller(ctx), host.ID, in.State)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("containers for host %q", in.Host))
	}
	return nil, containers, nil
}

const descListDiscoveredApplications = "List the applications an existing deployment tool already manages on a " +
	"host, grouped from the labels it left on its containers -- Docker Compose's own project label, or a custom " +
	"key the hub was configured with. Use this on a host reached over SSH or with the agent that another tool " +
	"already deploys to, to see its applications rather than bare containers."

// listDiscoveredApplications resolves host and returns the applications
// discovered on it.
func (t *toolset) listDiscoveredApplications(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, []model.DiscoveredApplication, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	discovered, err := t.svc.DiscoveredApplications(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("discovered applications for host %q", in.Host))
	}
	return nil, discovered, nil
}

// containerMetricsIn is container_metrics' argument: which container on
// which host, and how far back and how coarsely to look.
type containerMetricsIn struct {
	Host        string `json:"host" jsonschema:"the host's id or name"`
	Container   string `json:"container" jsonschema:"the container's name or id"`
	Since       string `json:"since,omitempty" jsonschema:"how far back to look: a Go duration such as 30m or 24h, a day count such as 7d, or an RFC 3339 time; defaults to 1h"`
	StepSeconds int    `json:"step_seconds,omitempty" jsonschema:"width in seconds of each averaged bucket; defaults to 60"`
}

const descContainerMetrics = "Return one container's CPU, memory, network and restart-count samples since a " +
	"point in time, averaged into fixed-width buckets. Use this to see how a container's resource use has " +
	"trended, not just its latest reading from list_containers."

// containerMetrics resolves host and returns the named container's samples
// since the requested window, bucketed to the requested step.
func (t *toolset) containerMetrics(ctx context.Context, _ *mcp.CallToolRequest, in containerMetricsIn) (*mcp.CallToolResult, []model.ContainerSample, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	since, err := hub.ParseSince(orDefault(in.Since, defaultMetricsSince), time.Now())
	if err != nil {
		return nil, nil, t.toolErr(err, "since")
	}
	step := in.StepSeconds
	if step <= 0 {
		step = defaultMetricsStep
	}
	samples, tier, err := t.svc.ContainerMetrics(ctx, t.caller(ctx), host.ID, in.Container, since,
		time.Duration(step)*time.Second)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("metrics for container %q on host %q", in.Container, in.Host))
	}
	return tierResult(len(samples), tier), samples, nil
}

// containerLogsIn is container_logs' argument: which container on which
// host, how many trailing lines, and how to narrow them.
type containerLogsIn struct {
	Host      string `json:"host" jsonschema:"the host's id or name"`
	Container string `json:"container" jsonschema:"the container's name or id"`
	Lines     int    `json:"lines,omitempty" jsonschema:"how many trailing log lines to fetch; defaults to 100"`
	Since     string `json:"since,omitempty" jsonschema:"only lines at or after this time: a Go duration such as 30m or 2h, a day count such as 7d, or an RFC 3339 time; omit for no lower bound"`
	Match     string `json:"match,omitempty" jsonschema:"only lines containing this text, case-insensitive; omit for every line"`
}

const descContainerLogs = "Fetch the last lines of a Docker container's combined stdout and stderr from the " +
	"host, live. Narrow with since and match to search further back than the trailing lines alone would reach. " +
	"Use this to see why a container exited before deciding whether restart_container is the right next step."

// containerLogs resolves host and fetches the container's trailing log
// lines.
func (t *toolset) containerLogs(ctx context.Context, _ *mcp.CallToolRequest, in containerLogsIn) (*mcp.CallToolResult, model.CommandResult, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := t.svc.ContainerLogs(ctx, t.caller(ctx), host, in.Container,
		hub.LogQuery{Lines: in.Lines, Since: in.Since, Match: in.Match})
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("container %q on host %q", in.Container, in.Host))
	}
	return nil, res, nil
}

// restartContainerIn is restart_container's argument: which container on
// which host.
type restartContainerIn struct {
	Host      string `json:"host" jsonschema:"the host's id or name"`
	Container string `json:"container" jsonschema:"the container's name or id to restart"`
}

const descRestartContainer = "Restart a Docker container on a host and record who asked for it. Requires the " +
	"act scope. Use this once container_logs shows the failure is one a restart can clear, not as a way to find " +
	"out whether it is."

// restartContainer checks the act scope, resolves host, and restarts the
// container.
func (t *toolset) restartContainer(ctx context.Context, _ *mcp.CallToolRequest, in restartContainerIn) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := t.svc.RestartContainer(ctx, t.caller(ctx), host, in.Container)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("container %q on host %q", in.Container, in.Host))
	}
	return nil, res, nil
}

// unitVerbIn is the argument of the four unit lifecycle tools: which unit on which host.
type unitVerbIn struct {
	Host string `json:"host" jsonschema:"the host's id or name"`
	Unit string `json:"unit" jsonschema:"the systemd unit, e.g. nginx.service"`
}

// containerVerbIn is the argument of the two container lifecycle tools: which container on which host.
type containerVerbIn struct {
	Host      string `json:"host" jsonschema:"the host's id or name"`
	Container string `json:"container" jsonschema:"the container's name or id"`
}

const (
	descStartUnit = "Start a systemd unit on a host and record who asked for it. Requires the act scope. " +
		"It does not change whether the unit starts at boot; enable_unit does."
	descStopUnit = "Stop a running systemd unit on a host and record who asked for it. Requires the act scope. " +
		"An enabled unit comes back at the next boot: stopping does not disable it, so call disable_unit as " +
		"well to keep it down."
	descEnableUnit = "Enable a systemd unit so it starts at boot, and record who asked for it. Requires the act " +
		"scope. It does not start the unit now; start_unit does."
	descDisableUnit = "Disable a systemd unit so it no longer starts at boot, and record who asked for it. " +
		"Requires the act scope. A unit that is running keeps running: call stop_unit as well to stop it now."
	descStartContainer = "Start a stopped Docker container on a host and record who asked for it. Requires the " +
		"act scope. A container that is already running answers ok."
	descStopContainer = "Stop a running Docker container on a host, after a 10 second grace period, and record " +
		"who asked for it. Requires the act scope. A container that is already stopped answers ok; a stopped " +
		"container still raises container_exited."
)

// unitVerb is the body the four unit lifecycle tools share: the act scope first, then the host, then act.
func (t *toolset) unitVerb(ctx context.Context, in unitVerbIn, act func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error)) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := act(ctx, t.caller(ctx), host, in.Unit)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("unit %q on host %q", in.Unit, in.Host))
	}
	return nil, res, nil
}

// containerVerb is unitVerb for the two container lifecycle tools.
func (t *toolset) containerVerb(ctx context.Context, in containerVerbIn, act func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error)) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := act(ctx, t.caller(ctx), host, in.Container)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("container %q on host %q", in.Container, in.Host))
	}
	return nil, res, nil
}

func (t *toolset) startUnit(ctx context.Context, _ *mcp.CallToolRequest, in unitVerbIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.unitVerb(ctx, in, t.svc.StartUnit)
}

func (t *toolset) stopUnit(ctx context.Context, _ *mcp.CallToolRequest, in unitVerbIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.unitVerb(ctx, in, t.svc.StopUnit)
}

func (t *toolset) enableUnit(ctx context.Context, _ *mcp.CallToolRequest, in unitVerbIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.unitVerb(ctx, in, t.svc.EnableUnit)
}

func (t *toolset) disableUnit(ctx context.Context, _ *mcp.CallToolRequest, in unitVerbIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.unitVerb(ctx, in, t.svc.DisableUnit)
}

func (t *toolset) startContainer(ctx context.Context, _ *mcp.CallToolRequest, in containerVerbIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.containerVerb(ctx, in, t.svc.StartContainer)
}

func (t *toolset) stopContainer(ctx context.Context, _ *mcp.CallToolRequest, in containerVerbIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.containerVerb(ctx, in, t.svc.StopContainer)
}

// eventsIn is list_events' argument: every filter is optional, which is what
// makes the zero value "the newest events, whatever they are about".
type eventsIn struct {
	Host  string `json:"host,omitempty" jsonschema:"limit to this host's id or name; omit for every host"`
	Kind  string `json:"kind,omitempty" jsonschema:"limit to this event kind, e.g. unit_failed, container_exited or check_down; omit for every kind"`
	Since string `json:"since,omitempty" jsonschema:"how far back to look: a Go duration, a day count such as 7d, or an RFC 3339 time; defaults to 24h"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum events to return, newest first; defaults to 100"`
}

// updateAgentIn is update_agent's argument: which host, and which version.
type updateAgentIn struct {
	Host    string `json:"host" jsonschema:"the host's id or name"`
	Version string `json:"version" jsonschema:"the release version to update the agent to, e.g. v0.3.1"`
}

const descUpdateAgent = "Update a host's agent to a released version and record who asked for it. Requires the " +
	"act scope. The agent restarts once the download and swap succeed; its new version shows up on the host's " +
	"next report, as an agent_updated event."

// updateAgent checks the act scope, resolves host, and asks its agent to
// update to in.Version.
func (t *toolset) updateAgent(ctx context.Context, _ *mcp.CallToolRequest, in updateAgentIn) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := t.svc.UpdateAgent(ctx, t.caller(ctx), host, in.Version)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("update host %q to %q", in.Host, in.Version))
	}
	return nil, res, nil
}

const descListEvents = "List the fleet's event log, newest first: state changes, threshold crossings and " +
	"actions taken, optionally filtered by host and kind. Use this to see what has happened recently, or to " +
	"confirm a restart was recorded."

// listEvents resolves host, when one was given, and returns the filtered
// event log.
func (t *toolset) listEvents(ctx context.Context, _ *mcp.CallToolRequest, in eventsIn) (*mcp.CallToolResult, []model.Event, error) {
	filter := store.EventFilter{Kind: in.Kind, Limit: in.Limit}
	if in.Host != "" {
		host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
		}
		filter.HostID = host.ID
	}
	since, err := hub.ParseSince(orDefault(in.Since, defaultEventsSince), time.Now())
	if err != nil {
		return nil, nil, t.toolErr(err, "since")
	}
	filter.Since = since
	events, err := t.svc.Events(ctx, t.caller(ctx), filter)
	if err != nil {
		return nil, nil, t.toolErr(err, "events")
	}
	return nil, events, nil
}

const descListChecks = "List every HTTP uptime check together with its most recent probe. Use this to see " +
	"which checks are currently down before looking at any one check's history."

// listChecks returns every check with its latest result.
func (t *toolset) listChecks(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []hub.CheckStatus, error) {
	checks, err := t.svc.Checks(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "checks")
	}
	return nil, checks, nil
}

// checkResultsIn is check_results' argument: which check, and how far back.
type checkResultsIn struct {
	Check string `json:"check" jsonschema:"the check's id or name, as returned by list_checks"`
	Since string `json:"since,omitempty" jsonschema:"how far back to look: a Go duration, a day count such as 7d, or an RFC 3339 time; defaults to 24h"`
}

const descCheckResults = "Return one check's probe history since a point in time, oldest first. Use this to see " +
	"how long a check has been down, or how flaky it has been, once list_checks has pointed at it."

const descListCleanup = "List a host's Docker cleanup schedules, each with its kinds, how often it runs, its " +
	"disk threshold if it has one, and when it last ran. Use this before run_cleanup to see what is already " +
	"scheduled, or to explain why disk usage dropped on its own."

// listCleanup resolves host and returns its cleanup schedules.
func (t *toolset) listCleanup(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, []model.CleanupSchedule, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	schedules, err := t.svc.ListCleanupSchedules(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("cleanup schedules for host %q", in.Host))
	}
	return nil, schedules, nil
}

// runCleanupIn is run_cleanup's argument: the host, and which kinds of
// Docker resource to prune -- "all", or any of images, containers, volumes
// and build-cache.
type runCleanupIn struct {
	Host  string   `json:"host" jsonschema:"the host's id or name"`
	Kinds []string `json:"kinds" jsonschema:"what to prune: \"all\", or any of images, containers, volumes, build-cache"`
}

const descRunCleanup = "Run a Docker cleanup on a host right now, over the given kinds, and record who asked for " +
	"it. Requires the act scope. Use this when disk_high has pointed at a host and list_cleanup shows nothing " +
	"scheduled soon enough on its own."

// runCleanup checks the act scope, resolves host, and runs a docker_prune
// command over kinds. An unrecognised kind is returned as a plain error
// rather than through toolErr, the way requireAct's own refusal is: it is a
// mistake in the call, not a failure the log needs to see.
func (t *toolset) runCleanup(ctx context.Context, _ *mcp.CallToolRequest, in runCleanupIn) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	kinds := make([]model.PruneKind, len(in.Kinds))
	for i, k := range in.Kinds {
		kinds[i] = model.PruneKind(k)
	}
	if _, err := model.PruneTarget(kinds); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := t.svc.RunCleanup(ctx, t.caller(ctx), host, kinds)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("cleanup on host %q", in.Host))
	}
	return nil, res, nil
}

// checkResults resolves check and returns its probes since the requested
// window.
func (t *toolset) checkResults(ctx context.Context, _ *mcp.CallToolRequest, in checkResultsIn) (*mcp.CallToolResult, []model.CheckResult, error) {
	check, err := t.svc.ResolveCheck(ctx, t.caller(ctx), in.Check)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("check %q", in.Check))
	}
	since, err := hub.ParseSince(orDefault(in.Since, defaultCheckResultsSince), time.Now())
	if err != nil {
		return nil, nil, t.toolErr(err, "since")
	}
	results, err := t.svc.CheckResults(ctx, t.caller(ctx), check.ID, since)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("results for check %q", in.Check))
	}
	return nil, results, nil
}

const descGetOrganization = "Return the organization this token acts in: its name, the plan it is on, how many " +
	"hosts that plan allows against how many are in use, the subscription's status, and whether the " +
	"organization has been disabled for a lapsed subscription. Call it before adding a host to see whether " +
	"there is room, and when a write is refused with a payment required."

// getOrganization returns the caller's own organization. It is registered in
// both modes, so a client's tool catalogue does not tell it how the hub it is
// talking to was started; a self-hosted hub answers with a host limit of 0 --
// unlimited, because nothing there enforces one -- and "none" for a
// subscription that does not exist.
func (t *toolset) getOrganization(
	ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, hub.OrganizationView, error) {
	org, err := t.svc.Organization(ctx, t.caller(ctx))
	if err != nil {
		return nil, hub.OrganizationView{}, t.toolErr(err, "organization")
	}
	return nil, org, nil
}

const descListChannels = "List every notification channel, its kind and whether it is enabled. Secrets in a " +
	"channel's config are redacted. Use this to find a channel's id or name before calling test_channel."

// listChannels returns every channel, redacted.
func (t *toolset) listChannels(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Channel, error) {
	channels, err := t.svc.ListChannels(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "channels")
	}
	out := make([]model.Channel, len(channels))
	for i, c := range channels {
		out[i] = c.Redacted()
	}
	return nil, out, nil
}

// testChannelIn is test_channel's argument: which channel.
type testChannelIn struct {
	Channel string `json:"channel" jsonschema:"the channel's id or name, as returned by list_channels"`
}

const descTestChannel = "Deliver a test notification directly to one channel, bypassing every route. Requires " +
	"the act scope. Use this to confirm a channel's config works right after creating it, without waiting for a " +
	"real event to match one of its routes."

// testChannel checks the act scope, resolves channel, and delivers a test
// notification to it.
func (t *toolset) testChannel(ctx context.Context, _ *mcp.CallToolRequest, in testChannelIn) (*mcp.CallToolResult, hub.ChannelTestResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, hub.ChannelTestResult{}, err
	}
	ch, err := t.svc.ResolveChannel(ctx, t.caller(ctx), in.Channel)
	if err != nil {
		return nil, hub.ChannelTestResult{}, t.toolErr(err, fmt.Sprintf("channel %q", in.Channel))
	}
	res, err := t.svc.TestChannel(ctx, t.caller(ctx), ch.ID)
	if err != nil {
		return nil, hub.ChannelTestResult{}, t.toolErr(err, fmt.Sprintf("channel %q", in.Channel))
	}
	return nil, res, nil
}

const descListStatusPages = "List every public status page, enabled and disabled alike, each with its slug, " +
	"title and the checks it shows. Use this to find a page's slug before pointing someone at " +
	"https://<hub>/status/<slug>, the page itself, which needs no token to view."

// listStatusPages returns every status page. It is the admin view -- the
// same one GET /api/status-pages answers -- and not the aggregated public
// page a browser sees at /status/{slug}: a token calling this tool is
// managing pages, not reading one.
func (t *toolset) listStatusPages(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.StatusPage, error) {
	pages, err := t.svc.ListStatusPages(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "status pages")
	}
	return nil, pages, nil
}

const descFleetOverview = "Answer the fleet-wide question in one call: every host's current CPU, memory, disk " +
	"and load, its failed units and down containers, which checks are currently down and since when, and how " +
	"many events of each severity landed in the last hour. Call this first, before list_hosts or list_events, to " +
	"see whether anything needs attention at all."

// fleetOverview returns the fleet-wide summary.
func (t *toolset) fleetOverview(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, hub.FleetOverview, error) {
	overview, err := t.svc.FleetOverview(ctx, t.caller(ctx))
	if err != nil {
		return nil, hub.FleetOverview{}, t.toolErr(err, "fleet overview")
	}
	return nil, overview, nil
}

// incidentSummaryIn is incident_summary's argument: exactly one of host and
// check, and how far back to look.
type incidentSummaryIn struct {
	Host  string `json:"host,omitempty" jsonschema:"the host's id or name; exactly one of host or check is required"`
	Check string `json:"check,omitempty" jsonschema:"the check's id or name; exactly one of host or check is required"`
	Since string `json:"since,omitempty" jsonschema:"how far back the window starts: a Go duration such as 30m or 24h, a day count such as 7d, or an RFC 3339 time; defaults to 1h"`
}

const descIncidentSummary = "Assemble everything known about one host or one check over a window of time: its " +
	"events, and for a host, its resource use, its failed units and down containers, and the trailing log lines " +
	"of each. Use this once fleet_overview or an event has pointed at a specific host or check, instead of " +
	"calling get_host, get_metrics and unit_logs separately."

// incidentSummary resolves since and assembles the summary for whichever of
// host and check was given.
func (t *toolset) incidentSummary(ctx context.Context, _ *mcp.CallToolRequest, in incidentSummaryIn) (*mcp.CallToolResult, hub.IncidentSummary, error) {
	since, err := hub.ParseSince(orDefault(in.Since, defaultMetricsSince), time.Now())
	if err != nil {
		return nil, hub.IncidentSummary{}, t.toolErr(err, "since")
	}
	summary, err := t.svc.IncidentSummary(ctx, t.caller(ctx), in.Host, in.Check, since)
	if err != nil {
		return nil, hub.IncidentSummary{}, t.toolErr(err, "incident summary")
	}
	return nil, summary, nil
}

// anomaliesIn is anomalies' argument: an optional host, and how far back the
// window being compared against baseline starts.
type anomaliesIn struct {
	Host  string `json:"host,omitempty" jsonschema:"limit to this host's id or name; omit for every host"`
	Since string `json:"since,omitempty" jsonschema:"how far back the window starts: a Go duration such as 30m or 24h, or a day count such as 7d; defaults to 1h"`
}

const descAnomalies = "Find metrics that are currently far from their own normal range: for each host and each " +
	"of cpu_percent, memory_percent, disk_max_percent and load1, compare the mean over the window against the " +
	"mean and standard deviation of the same metric's hourly history over the preceding week, and report every " +
	"one at least 3 standard deviations away. Use this to surface a drift or a spike nothing has alerted on yet."

// anomalies resolves host, when one was given, and scores every metric on
// every host it covers.
func (t *toolset) anomalies(ctx context.Context, _ *mcp.CallToolRequest, in anomaliesIn) (*mcp.CallToolResult, []hub.Anomaly, error) {
	since, err := hub.ParseSince(orDefault(in.Since, defaultMetricsSince), time.Now())
	if err != nil {
		return nil, nil, t.toolErr(err, "since")
	}
	found, err := t.svc.Anomalies(ctx, t.caller(ctx), in.Host, since)
	if err != nil {
		return nil, nil, t.toolErr(err, "anomalies")
	}
	return nil, found, nil
}

const descListAlertRules = "List every threshold alert rule: the metric, comparison and threshold it watches, " +
	"which host it covers (or every host, when it names none), and whether it is enabled. Use this to see what " +
	"is already being watched before create_alert_rule adds another one."

// listAlertRules returns every alert rule.
func (t *toolset) listAlertRules(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.AlertRule, error) {
	rules, err := t.svc.ListAlertRules(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "alert rules")
	}
	return nil, rules, nil
}

// createAlertRuleIn is create_alert_rule's argument.
type createAlertRuleIn struct {
	Name       string  `json:"name" jsonschema:"a name for the rule, unique in the organization"`
	Host       string  `json:"host,omitempty" jsonschema:"limit the rule to this host's id or name; omit to watch every host in the organization"`
	Metric     string  `json:"metric" jsonschema:"cpu_percent, memory_percent, disk_max_percent, load1, or an engine metric such as postgresql.connections_used_percent or nginx.waiting"`
	Op         string  `json:"op" jsonschema:"gt or lt"`
	Threshold  float64 `json:"threshold"`
	ForSeconds int     `json:"for_seconds,omitempty" jsonschema:"how long the condition must hold before the rule fires; 0 fires on the first breach"`
	Severity   string  `json:"severity" jsonschema:"info, warning or critical -- the severity the rule_fired event carries"`
}

const descCreateAlertRule = "Create a threshold alert rule: once its metric crosses its threshold and stays " +
	"there for for_seconds, the hub emits a rule_fired event, and a rule_cleared one once it stops. Requires the " +
	"act scope and records who created it."

// createAlertRule checks the act scope and creates the rule.
func (t *toolset) createAlertRule(ctx context.Context, _ *mcp.CallToolRequest, in createAlertRuleIn) (*mcp.CallToolResult, model.AlertRule, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.AlertRule{}, err
	}
	created, err := t.svc.CreateAlertRule(ctx, t.caller(ctx), model.AlertRule{
		Name:       in.Name,
		Metric:     in.Metric,
		Op:         in.Op,
		Threshold:  in.Threshold,
		ForSeconds: in.ForSeconds,
		Severity:   model.Severity(in.Severity),
		Enabled:    true,
	}, in.Host)
	if err != nil {
		return nil, model.AlertRule{}, t.requestErr(err, fmt.Sprintf("alert rule %q", in.Name))
	}
	return nil, created, nil
}

// deleteAlertRuleIn is delete_alert_rule's argument: the rule to remove.
type deleteAlertRuleIn struct {
	ID string `json:"id" jsonschema:"the alert rule's id, as returned by list_alert_rules"`
}

const descDeleteAlertRule = "Delete an alert rule. Requires the act scope and records who removed it."

// deleteAlertRule checks the act scope and deletes the rule.
func (t *toolset) deleteAlertRule(ctx context.Context, _ *mcp.CallToolRequest, in deleteAlertRuleIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteAlertRule(ctx, t.caller(ctx), in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("alert rule %q", in.ID))
	}
	return nil, struct{}{}, nil
}

// getAlertRuleIn is get_alert_rule's argument.
type getAlertRuleIn struct {
	ID string `json:"id" jsonschema:"the alert rule's id, as list_alert_rules returns it"`
}

const descGetAlertRule = "Return one alert rule: what it watches, the threshold, how long it must hold and how " +
	"severe a breach is."

// getAlertRule returns one alert rule.
func (t *toolset) getAlertRule(ctx context.Context, _ *mcp.CallToolRequest, in getAlertRuleIn) (*mcp.CallToolResult, model.AlertRule, error) {
	rule, err := t.svc.AlertRuleByID(ctx, t.caller(ctx), in.ID)
	if err != nil {
		return nil, model.AlertRule{}, t.toolErr(err, fmt.Sprintf("alert rule %q", in.ID))
	}
	return nil, rule, nil
}
