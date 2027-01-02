package api

import (
	"net/http"
	"reflect"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// door names the credential an endpoint's own middleware requires: which
// bearer it accepts, and which scope beyond that. agent is a host token;
// read and act are an API token, act additionally checked with
// requireScope; none is /version and the deploy webhook, the only two
// endpoints with no bearer at all.
type door string

const (
	doorAgent door = "agent"
	doorRead  door = door(model.ScopeRead)
	doorAct   door = door(model.ScopeAct)
	doorNone  door = "none"
)

// param is one path, query or header parameter an endpoint takes. Type is
// the OpenAPI schema type its value is documented as -- "string", "integer"
// or "boolean" -- never reflected, since a path, query or header value is
// always a string on the wire and what it means is a fact about the
// endpoint, not its Go type.
type param struct {
	Name        string
	In          string // "path", "query" or "header"
	Type        string
	Required    bool
	Description string
}

// pathParam is a required path segment. Every path segment New registers is
// required by construction -- the mux would not have matched otherwise --
// so there is no separate optional form.
func pathParam(name, description string) param {
	return param{Name: name, In: "path", Type: "string", Required: true, Description: description}
}

// pathParamInt is pathParam for a segment parsed as a bare integer id,
// rather than the id-or-name lookups most of the API accepts.
func pathParamInt(name, description string) param {
	return param{Name: name, In: "path", Type: "integer", Required: true, Description: description}
}

// queryParam is one query string parameter.
func queryParam(name, typ, description string, required bool) param {
	return param{Name: name, In: "query", Type: typ, Required: required, Description: description}
}

// headerParam is a required HTTP header -- the deploy webhook's own
// signature being the one case so far. Unlike a path or query parameter, a
// header's absence is never optional here: nothing today reads one it does
// not also require.
func headerParam(name, description string) param {
	return param{Name: name, In: "header", Type: "string", Required: true, Description: description}
}

// endpoint is one row of the hub's route table: everything New needs to
// register it on the mux, and everything the OpenAPI document needs to
// describe it. A path is spelled once, here, and both New and
// openAPIDocument read it from nowhere else.
type endpoint struct {
	Method  string
	Pattern string
	Handler http.HandlerFunc
	Summary string
	Door    door
	Params  []param
	// Request is the Go type decoded from the body, and nil when there is
	// none. RequestContentType defaults to "application/json" when Request
	// is set and RequestContentType is left empty.
	Request            reflect.Type
	RequestContentType string
	// BodyOptional marks a Request whose handler accepts no body at all --
	// the rollback endpoint's own default to the previous succeeded
	// deployment being the one case so far -- so the document's
	// requestBody.required says so instead of claiming every field-having
	// Request is one the caller must send.
	BodyOptional bool
	// Response is the Go type encoded into the body, and nil when the
	// response carries none (a 204) or the body is not reflected at all --
	// ResponseBinary's own case. ResponseContentType defaults to
	// "application/json" the same way.
	Response            reflect.Type
	ResponseContentType string
	// ResponseBinary marks a response whose body is raw bytes rather than
	// JSON -- the agent's own release download -- described with OpenAPI's
	// own idiom for one, "type": "string", "format": "binary", rather than
	// reflected from a Go type that does not exist for "some bytes".
	ResponseBinary bool
	// ResponseText marks a response whose body is a stream of text rather
	// than JSON -- Server-Sent Events, so far -- and is the words describing
	// it: OpenAPI 3.1 has a schema for a string and none for a sequence of
	// frames, so the schema is the first and its description the second.
	ResponseText string
	// StreamDescription marks a response streamed as one JSON document per
	// line rather than a single one -- the events export's own ndjson --
	// and is the words carrying that fact: OpenAPI 3.1 has no schema shape
	// for "this shape, repeated for as many lines as there are," so the
	// schema's own description says so instead of the schema itself.
	StreamDescription string
	// AltResponseContentType and AltResponseDescription name a second media
	// type the same response can come back as, described as a bare string
	// with its own explanation rather than Response's own schema, which
	// names the first media type's shape and not the second's -- the events
	// export's csv beside its default ndjson being the one case so far.
	AltResponseContentType string
	AltResponseDescription string
	// ResponseHeaders names every header the response carries beyond
	// Content-Type, header name to what it means -- the release download's
	// own X-Machinator-Sha256 being the one case so far.
	ResponseHeaders map[string]string
	// Status is the success status the operation answers with. Zero means
	// 200, which is every endpoint below that does not create, queue or
	// delete something.
	Status int
}

// table is every endpoint in the api spec's table, one entry per row, in the
// same order. routes registers the mux from it; openAPIDocument describes
// it. Neither reads a path from anywhere else.
func (a *api) table() []endpoint {
	eps := []endpoint{
		{
			Method: http.MethodGet, Pattern: "/version", Handler: a.getVersion,
			Summary: "The hub's build version.", Door: doorNone,
			Response: reflect.TypeOf(versionResponse{}),
		},

		{
			Method: http.MethodPost, Pattern: "/api/agent/report", Handler: a.agentReport,
			Summary: "An agent's full snapshot of itself.", Door: doorAgent,
			Request: reflect.TypeOf(model.Report{}), Response: reflect.TypeOf(commandsResponse{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/agent/commands", Handler: a.agentCommands,
			Summary: "The agent's long poll for queued commands.", Door: doorAgent,
			Params: []param{
				queryParam("wait", "integer", "how long to hold the poll open, in seconds, up to 30; default 25", false),
			},
			Response: reflect.TypeOf(commandsResponse{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/agent/results", Handler: a.agentResults,
			Summary: "The one result every command produces.", Door: doorAgent,
			Request: reflect.TypeOf(model.CommandResult{}), Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/agent/streams/{id}", Handler: a.agentStream,
			Summary:            "A host's own end of a live stream: a request body it writes into until the stream ends.",
			Door:               doorAgent,
			Params:             []param{pathParam("id", "the stream's id, from the command that started it")},
			RequestContentType: "text/plain", Request: reflect.TypeOf(""),
			StreamDescription: "The stream's lines, written as they are produced, for as long as the stream lasts.",
			Status:            http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/agent/terminals/{id}/input", Handler: a.agentTerminalInput,
			Summary:             "A host's own end of a web terminal: a response body the hub writes keystrokes into.",
			Door:                doorAgent,
			Params:              []param{pathParam("id", "the terminal's id, from the command that opened it")},
			ResponseContentType: "application/octet-stream",
			ResponseText: "The keystrokes somebody types into the terminal, written as they arrive, " +
				"for as long as the session lasts. The response ends when the hub ends the session, " +
				"which closes the shell's own standard input.",
		},
		{
			Method: http.MethodGet, Pattern: "/api/agent/release/{version}/{arch}", Handler: a.agentRelease,
			Summary: "The agent binary for a release and architecture, streamed.", Door: doorAgent,
			Params: []param{
				pathParam("version", "the release's tag, e.g. v0.4.0"),
				pathParam("arch", "amd64 or arm64"),
			},
			ResponseContentType: "application/octet-stream", ResponseBinary: true,
			ResponseHeaders: map[string]string{model.ReleaseSHA256Header: "the binary's SHA-256, hex-encoded"},
		},

		{
			Method: http.MethodGet, Pattern: "/api/status", Handler: a.status,
			Summary: "The fleet summary.", Door: doorRead,
			Response: reflect.TypeOf(model.Status{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/organization", Handler: a.organization,
			Summary: "The caller's own organization, its plan and what it is using.", Door: doorRead,
			Response: reflect.TypeOf(hub.OrganizationView{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/releases", Handler: a.listReleases,
			Summary: "Every release the hub knows about, with the running one marked.", Door: doorRead,
			Response: reflect.TypeOf([]model.Release{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts", Handler: a.listHosts,
			Summary: "Every host, each with its latest sample.", Door: doorRead,
			Response: reflect.TypeOf([]model.Host{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}", Handler: a.getHost,
			Summary: "One host, by id or name.", Door: doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf(model.Host{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/metrics", Handler: a.hostMetrics,
			Summary: "A host's sample series over a window.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				queryParam("since", "string", "a duration (30m), a day count (7d) or an RFC 3339 time; default 1h", false),
				queryParam("step", "integer", "how many seconds each point averages; default 60", false),
			},
			Response: reflect.TypeOf([]model.Sample{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/units", Handler: a.hostUnits,
			Summary: "A host's systemd units.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				queryParam("state", "string", "an active_state to filter on, e.g. failed; default every unit", false),
			},
			Response: reflect.TypeOf([]model.Unit{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/units/{unit}/logs", Handler: a.unitLogs,
			Summary: "A unit's journal, filtered on the host.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
				queryParam("lines", "integer", "how many lines to keep, newest first; default 100", false),
				queryParam("since", "string", "a duration, a day count or an RFC 3339 time; default no lower bound", false),
				queryParam("match", "string", "a case-insensitive substring every returned line must contain", false),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/units/{unit}/tail", Handler: a.tailUnitLogs,
			Summary: "Start following a unit's journal; the lines arrive on GET /api/streams/{id}.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
			},
			Request: reflect.TypeOf(tailRequest{}), BodyOptional: true,
			Response: reflect.TypeOf(streamResponse{}), Status: http.StatusAccepted,
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/units/{unit}/restart", Handler: a.restartUnit,
			Summary: "Restart a systemd unit.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/units/{unit}/start", Handler: a.startUnit,
			Summary: "Start a systemd unit.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/units/{unit}/stop", Handler: a.stopUnit,
			Summary: "Stop a systemd unit; an enabled one comes back at the next boot.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/units/{unit}/enable", Handler: a.enableUnit,
			Summary: "Enable a systemd unit at boot; it is not started now.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/units/{unit}/disable", Handler: a.disableUnit,
			Summary: "Disable a systemd unit at boot; a running one keeps running.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("unit", "the systemd unit's name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/containers", Handler: a.hostContainers,
			Summary: "A host's Docker containers, each with its latest resource sample.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				queryParam("state", "string", "a state to filter on, e.g. exited; default every container", false),
			},
			Response: reflect.TypeOf([]hub.ContainerStatus{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/containers/{container}/logs", Handler: a.containerLogs,
			Summary: "A container's log output, filtered on the host.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("container", "the container's name or id"),
				queryParam("lines", "integer", "how many lines to keep, newest first; default 100", false),
				queryParam("since", "string", "a duration, a day count or an RFC 3339 time; default no lower bound", false),
				queryParam("match", "string", "a case-insensitive substring every returned line must contain", false),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/containers/{container}/tail", Handler: a.tailContainerLogs,
			Summary: "Start following a container's output; the lines arrive on GET /api/streams/{id}.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("container", "the container's name or id"),
			},
			Request: reflect.TypeOf(tailRequest{}), BodyOptional: true,
			Response: reflect.TypeOf(streamResponse{}), Status: http.StatusAccepted,
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/containers/{container}/restart", Handler: a.restartContainer,
			Summary: "Restart a Docker container.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("container", "the container's name or id"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/containers/{container}/start", Handler: a.startContainer,
			Summary: "Start a Docker container.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("container", "the container's name or id"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/containers/{container}/stop", Handler: a.stopContainer,
			Summary: "Stop a Docker container.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("container", "the container's name or id"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/containers/{container}/metrics", Handler: a.containerMetrics,
			Summary: "A container's resource sample series over a window.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("container", "the container's name or id"),
				queryParam("since", "string", "a duration (30m), a day count (7d) or an RFC 3339 time; default 1h", false),
				queryParam("step", "integer", "how many seconds each point averages; default 60", false),
			},
			Response: reflect.TypeOf([]model.ContainerSample{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/engines", Handler: a.listEngines,
			Summary:  "A host's engine targets, each with its newest sample and never a connection URL.",
			Door:     doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.EngineTarget{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/engines", Handler: a.setEngine,
			Summary: "Set an engine target by name: 201 when it is new, 200 when it replaces how a target of the " +
				"same kind is reached. A postgresql target names exactly one of a managed database and a " +
				"connection URL that needs only pg_monitor; an nginx target names no database, and with no URL " +
				"http://127.0.0.1/nginx_status is probed and may simply be refused. A URL is never shown again.",
			Door:    doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(engineRequest{}), Response: reflect.TypeOf(model.EngineTarget{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/hosts/{host}/engines/{engine}", Handler: a.removeEngine,
			Summary: "Remove an engine target and its series.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("engine", "the target's name"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/engines/{engine}/metrics", Handler: a.engineMetrics,
			Summary: "An engine target's sample series over a window.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("engine", "the target's name"),
				queryParam("since", "string", "a duration (30m), a day count (7d) or an RFC 3339 time; default 1h", false),
				queryParam("step", "integer", "how many seconds each point averages; default 60", false),
			},
			Response:        reflect.TypeOf([]model.EngineSample{}),
			ResponseHeaders: map[string]string{tierHeader: "the tier the samples were read from: raw, 5m or 1h"},
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/discovered", Handler: a.hostDiscovered,
			Summary: "Applications on this host that machinator did not deploy: containers grouped by the labels " +
				"another tool leaves on them, and the systemd services the hub was told are applications.",
			Door:     doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.DiscoveredApplication{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/stacks", Handler: a.hostStacks,
			Summary:  "The compose projects on this host, each with its owner, its state and its containers.",
			Door:     doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.Stack{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/stacks/{stack}", Handler: a.hostStack,
			Summary: "One compose project on this host.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("stack", "the compose project name"),
			},
			Response: reflect.TypeOf(model.Stack{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/stacks/{stack}/start", Handler: a.startStack,
			Summary: "Start every container of a compose project, in no dependency order.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("stack", "the compose project name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/stacks/{stack}/stop", Handler: a.stopStack,
			Summary: "Stop every container of a compose project and remove none; a cleanup schedule's prune removes " +
				"a stopped stack's containers and, in an all run, their volumes, and a stopped application comes back " +
				"at its next deploy.",
			Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("stack", "the compose project name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/stacks/{stack}/restart", Handler: a.restartStack,
			Summary: "Restart every container of a compose project, in no dependency order.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParam("stack", "the compose project name"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/mounts", Handler: a.hostMounts,
			Summary: "A host's mounted filesystems and their latest usage.", Door: doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.Mount{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/mounts/metrics", Handler: a.mountMetrics,
			Summary: "One mount's usage series over a window.", Door: doorRead,
			Params: []param{
				pathParam("host", "the host's id or name"),
				queryParam("path", "string", "the mount's path, e.g. / or /data; required", true),
				queryParam("since", "string", "a duration (30m), a day count (7d) or an RFC 3339 time; default 1h", false),
				queryParam("step", "integer", "how many seconds each point averages; default 60", false),
			},
			Response: reflect.TypeOf([]model.MountSample{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/update", Handler: a.updateAgent,
			Summary: "Ask a host's agent to self-update to a version.", Door: doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(updateRequest{}), Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/processes", Handler: a.hostProcesses,
			Summary: "A host's top processes by CPU and by memory, from its last report.", Door: doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.Process{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/listeners", Handler: a.hostListeners,
			Summary: "A host's listening sockets, from its last report.", Door: doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.Listener{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/cleanup", Handler: a.listCleanupSchedules,
			Summary: "A host's Docker cleanup schedules.", Door: doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf([]model.CleanupSchedule{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/cleanup", Handler: a.createCleanupSchedule,
			Summary: "Add a Docker cleanup schedule to a host.", Door: doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(cleanupRequest{}), Response: reflect.TypeOf(model.CleanupSchedule{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/hosts/{host}/cleanup/{id}", Handler: a.deleteCleanupSchedule,
			Summary: "Remove a cleanup schedule.", Door: doorAct,
			Params: []param{
				pathParam("host", "the host's id or name"),
				pathParamInt("id", "the cleanup schedule's id"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/cleanup/run", Handler: a.runCleanup,
			Summary: "Run a Docker cleanup on a host now.", Door: doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(cleanupRunRequest{}), Response: reflect.TypeOf(model.CommandResult{}),
		},

		{
			Method: http.MethodGet, Pattern: "/api/streams/{id}", Handler: a.streamEvents,
			Summary: "Watch a live stream: its lines as Server-Sent Events, until it ends.", Door: doorRead,
			Params:              []param{pathParam("id", "the stream's id, from the tail that started it")},
			ResponseContentType: "text/event-stream",
			ResponseText: "Server-Sent Events. Each frame's data is a JSON string of the text the host produced; " +
				"an event: end frame, whose data says what ended it, is the last one. " +
				"Closing the connection ends the stream when nothing else is watching it. " +
				"A web terminal's stream is not among them: that one is a person's, and a token asking for it " +
				"is answered 404.",
		},

		{
			Method: http.MethodGet, Pattern: "/api/events", Handler: a.listEvents,
			Summary: "The organization's event log, newest first.", Door: doorRead,
			Params: []param{
				queryParam("host", "string", "limit to one host, by id or name", false),
				queryParam("kind", "string", "limit to one event kind, e.g. unit_failed", false),
				queryParam("since", "string", "a duration, a day count or an RFC 3339 time; default 24h", false),
				queryParam("limit", "integer", "how many to return, newest first; default 100", false),
			},
			Response: reflect.TypeOf([]model.Event{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/events/export", Handler: a.exportEvents,
			Summary: "The organization's event log, oldest first, streamed as jsonl or csv.", Door: doorRead,
			Params: []param{
				queryParam("since", "string", "a duration, a day count or an RFC 3339 time; default no lower bound", false),
				queryParam("format", "string", "jsonl (default, one Event per line) or csv", false),
			},
			Response: reflect.TypeOf(model.Event{}), ResponseContentType: "application/x-ndjson",
			StreamDescription: "One Event object per line, oldest first: OpenAPI 3.1 has no schema for a " +
				"byte stream, so this names the shape of one line, repeated for as many events as match.",
			AltResponseContentType: "text/csv",
			AltResponseDescription: "The same export as a header row (id,at,host_id,kind,subject,message," +
				"severity,actor) then one row per event, oldest first.",
		},

		{
			Method: http.MethodGet, Pattern: "/api/checks", Handler: a.listChecks,
			Summary: "Every check with its latest result.", Door: doorRead,
			Response: reflect.TypeOf([]hub.CheckStatus{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/checks", Handler: a.createCheck,
			Summary: "Add an HTTP uptime check.", Door: doorAct,
			Request: reflect.TypeOf(checkRequest{}), Response: reflect.TypeOf(model.Check{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/checks/{id}", Handler: a.deleteCheck,
			Summary: "Remove a check.", Door: doorAct,
			Params: []param{pathParamInt("id", "the check's numeric id")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/checks/{id}/results", Handler: a.checkResults,
			Summary: "A check's probe history.", Door: doorRead,
			Params: []param{
				pathParam("id", "the check's id or name"),
				queryParam("since", "string", "a duration, a day count or an RFC 3339 time; default 24h", false),
			},
			Response: reflect.TypeOf([]model.CheckResult{}),
		},

		{
			Method: http.MethodGet, Pattern: "/api/channels", Handler: a.listChannels,
			Summary: "Every notification channel, redacted.", Door: doorRead,
			Response: reflect.TypeOf([]model.Channel{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/channels", Handler: a.createChannel,
			Summary: "Add a notification channel.", Door: doorAct,
			Request: reflect.TypeOf(channelRequest{}), Response: reflect.TypeOf(model.Channel{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/channels/{id}", Handler: a.deleteChannel,
			Summary: "Remove a channel and every route on it.", Door: doorAct,
			Params: []param{pathParamInt("id", "the channel's id")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/channels/{id}/test", Handler: a.testChannel,
			Summary: "Send a test notification straight to a channel.", Door: doorAct,
			Params:   []param{pathParamInt("id", "the channel's id")},
			Response: reflect.TypeOf(hub.ChannelTestResult{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/alerts", Handler: a.listAlerts,
			Summary: "Every open alert, oldest first.", Door: doorRead,
			Response: reflect.TypeOf([]model.Alert{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/alerts/{id}/close", Handler: a.closeAlert,
			Summary: "Close an open alert whose problem is gone; refused while the hub still sees it.", Door: doorAct,
			Params:   []param{pathParamInt("id", "the alert's id")},
			Response: reflect.TypeOf(model.Alert{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/snoozes", Handler: a.listSnoozes,
			Summary: "Every snooze, active ones first, each with the alerts it holds.", Door: doorRead,
			Response: reflect.TypeOf([]model.Snooze{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/snoozes", Handler: a.createSnooze,
			Summary: "Hold notifications for an organization, a host or a subject until a time.", Door: doorAct,
			Request: reflect.TypeOf(snoozeRequest{}), Response: reflect.TypeOf(model.Snooze{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/snoozes/{id}", Handler: a.deleteSnooze,
			Summary: "Remove a snooze; the alerts it held are decided again.", Door: doorAct,
			Params: []param{pathParam("id", "the snooze's id")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/routes", Handler: a.listRoutes,
			Summary: "Every notification route.", Door: doorRead,
			Response: reflect.TypeOf([]model.Route{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/routes", Handler: a.createRoute,
			Summary: "Add a notification route.", Door: doorAct,
			Request: reflect.TypeOf(routeRequest{}), Response: reflect.TypeOf(model.Route{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/routes/{id}", Handler: a.deleteRoute,
			Summary: "Remove a route.", Door: doorAct,
			Params: []param{pathParamInt("id", "the route's id")},
			Status: http.StatusNoContent,
		},

		{
			Method: http.MethodGet, Pattern: "/api/status-pages", Handler: a.listStatusPages,
			Summary: "Every status page, enabled and disabled alike.", Door: doorRead,
			Response: reflect.TypeOf([]model.StatusPage{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/status-pages", Handler: a.createStatusPage,
			Summary: "Add a status page.", Door: doorAct,
			Request: reflect.TypeOf(statusPageRequest{}), Response: reflect.TypeOf(model.StatusPage{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodPut, Pattern: "/api/status-pages/{id}", Handler: a.updateStatusPage,
			Summary: "Replace a status page's fields and check list.", Door: doorAct,
			Params:  []param{pathParamInt("id", "the status page's id")},
			Request: reflect.TypeOf(statusPageRequest{}), Response: reflect.TypeOf(model.StatusPage{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/status-pages/{id}", Handler: a.deleteStatusPage,
			Summary: "Remove a status page.", Door: doorAct,
			Params: []param{pathParamInt("id", "the status page's id")},
			Status: http.StatusNoContent,
		},

		{
			Method: http.MethodGet, Pattern: "/api/overview", Handler: a.overview,
			Summary: "The fleet-wide summary an AI operator starts from.", Door: doorRead,
			Response: reflect.TypeOf(hub.FleetOverview{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/incidents/summary", Handler: a.incidentSummary,
			Summary: "Everything known about one host or check over a window.", Door: doorRead,
			Params: []param{
				queryParam("host", "string", "the host's id or name; exactly one of host and check is required", false),
				queryParam("check", "string", "the check's id or name; exactly one of host and check is required", false),
				queryParam("since", "string", "a duration (30m), a day count (7d) or an RFC 3339 time; default 1h", false),
			},
			Response: reflect.TypeOf(hub.IncidentSummary{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/anomalies", Handler: a.anomalies,
			Summary: "Hosts whose recent metrics stray from their own baseline.", Door: doorRead,
			Params: []param{
				queryParam("host", "string", "limit to one host, by id or name; default every host", false),
				queryParam("since", "string", "a duration (30m), a day count (7d) or an RFC 3339 time; default 1h", false),
			},
			Response: reflect.TypeOf([]hub.Anomaly{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/alert-rules", Handler: a.listAlertRules,
			Summary: "Every alert rule.", Door: doorRead,
			Response: reflect.TypeOf([]model.AlertRule{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/alert-rules", Handler: a.createAlertRule,
			Summary: "Add a threshold alert rule.", Door: doorAct,
			Request: reflect.TypeOf(alertRuleRequest{}), Response: reflect.TypeOf(model.AlertRule{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/alert-rules/{id}", Handler: a.getAlertRule,
			Summary: "One alert rule.", Door: doorRead,
			Params:   []param{pathParam("id", "the alert rule's id")},
			Response: reflect.TypeOf(model.AlertRule{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/alert-rules/{id}", Handler: a.deleteAlertRule,
			Summary: "Remove an alert rule.", Door: doorAct,
			Params: []param{pathParam("id", "the alert rule's id")},
			Status: http.StatusNoContent,
		},

		{
			Method: http.MethodGet, Pattern: "/api/runbooks", Handler: a.listRunbooks,
			Summary: "Every runbook, with its steps.", Door: doorRead,
			Response: reflect.TypeOf([]model.Runbook{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/runbooks", Handler: a.createRunbook,
			Summary: "Write down a runbook: an ordered plan of act operations.", Door: doorAct,
			Request: reflect.TypeOf(runbookRequest{}), Response: reflect.TypeOf(model.Runbook{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/runbooks/{id}", Handler: a.getRunbook,
			Summary: "One runbook, by id or name.", Door: doorRead,
			Params:   []param{pathParam("id", "the runbook's id or name")},
			Response: reflect.TypeOf(model.Runbook{}),
		},
		{
			Method: http.MethodPut, Pattern: "/api/runbooks/{id}", Handler: a.updateRunbook,
			Summary: "Replace a runbook's name, description and steps, whole.", Door: doorAct,
			Params:  []param{pathParam("id", "the runbook's id or name")},
			Request: reflect.TypeOf(runbookRequest{}), Response: reflect.TypeOf(model.Runbook{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/runbooks/{id}", Handler: a.deleteRunbook,
			Summary: "Remove a runbook, and the record of its runs with it.", Door: doorAct,
			Params: []param{pathParam("id", "the runbook's id or name")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/runbooks/{id}/run", Handler: a.runRunbook,
			Summary:  "Ask for one run of a runbook; it waits for a person unless no step needs approval.",
			Door:     doorAct,
			Params:   []param{pathParam("id", "the runbook's id or name")},
			Response: reflect.TypeOf(model.RunbookRun{}), Status: http.StatusAccepted,
		},
		{
			Method: http.MethodGet, Pattern: "/api/runbook-runs", Handler: a.listRunbookRuns,
			Summary: "Runs of the organization's runbooks, newest first.", Door: doorRead,
			Params: []param{
				queryParam("runbook", "string", "narrow to one runbook, by id or name", false),
				queryParam("limit", "integer", "how many to return; 100 by default", false),
			},
			Response: reflect.TypeOf([]model.RunbookRun{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/runbook-runs/{id}", Handler: a.getRunbookRun,
			Summary: "One run, with every executed step's own result.", Door: doorRead,
			Params:   []param{pathParam("id", "the run's id")},
			Response: reflect.TypeOf(model.RunbookRun{}),
		},
		{
			// doorRead, and it still answers 403 to every token that reaches
			// it: approving is a person's act, and Service refuses a token
			// whatever scope it carries. The endpoint exists so that a client
			// asking is told so rather than left to guess -- the dashboard
			// and the management CLI are the doors that work.
			Method: http.MethodPost, Pattern: "/api/runbook-runs/{id}/approve", Handler: a.approveRunbookRun,
			Summary:  "Allow a waiting run. Always 403 for an API token: approving is a person's act.",
			Door:     doorRead,
			Params:   []param{pathParam("id", "the run's id")},
			Response: reflect.TypeOf(model.RunbookRun{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/runbook-runs/{id}/reject", Handler: a.rejectRunbookRun,
			Summary:  "Refuse a waiting run. Always 403 for an API token, under the same rule.",
			Door:     doorRead,
			Params:   []param{pathParam("id", "the run's id")},
			Response: reflect.TypeOf(model.RunbookRun{}),
		},

		{
			Method: http.MethodGet, Pattern: "/api/projects", Handler: a.listProjects,
			Summary: "Every project.", Door: doorRead,
			Response: reflect.TypeOf([]model.Project{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/projects", Handler: a.createProject,
			Summary: "Add a project, with its production and staging environments.", Door: doorAct,
			Request: reflect.TypeOf(projectRequest{}), Response: reflect.TypeOf(model.Project{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/projects/{project}", Handler: a.getProject,
			Summary: "One project, by id or name.", Door: doorRead,
			Params:   []param{pathParam("project", "the project's id or name")},
			Response: reflect.TypeOf(model.Project{}),
		},
		{
			Method: http.MethodPut, Pattern: "/api/projects/{project}", Handler: a.updateProject,
			Summary: "Rename a project or change its description.", Door: doorAct,
			Params:  []param{pathParam("project", "the project's id or name")},
			Request: reflect.TypeOf(projectRequest{}), Response: reflect.TypeOf(model.Project{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/projects/{project}", Handler: a.deleteProject,
			Summary: "Remove a project, its environments, applications, tags and variables.", Door: doorAct,
			Params: []param{pathParam("project", "the project's id or name")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/projects/{project}/environments", Handler: a.listEnvironments,
			Summary: "A project's environments.", Door: doorRead,
			Params:   []param{pathParam("project", "the project's id or name")},
			Response: reflect.TypeOf([]model.Environment{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/projects/{project}/environments", Handler: a.createEnvironment,
			Summary: "Add an environment to a project.", Door: doorAct,
			Params:  []param{pathParam("project", "the project's id or name")},
			Request: reflect.TypeOf(environmentRequest{}), Response: reflect.TypeOf(model.Environment{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/projects/{project}/environments/{env}", Handler: a.getEnvironment,
			Summary: "One environment, by id or name.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Response: reflect.TypeOf(model.Environment{}),
		},
		{
			Method: http.MethodPut, Pattern: "/api/projects/{project}/environments/{env}", Handler: a.updateEnvironment,
			Summary: "Rename an environment.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Request: reflect.TypeOf(environmentRequest{}), Response: reflect.TypeOf(model.Environment{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/projects/{project}/environments/{env}", Handler: a.deleteEnvironment,
			Summary: "Remove an environment.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/projects/{project}/environments/{env}/applications",
			Handler: a.listApplications,
			Summary: "An environment's applications.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Response: reflect.TypeOf([]model.Application{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/projects/{project}/environments/{env}/applications",
			Handler: a.createApplication,
			Summary: "Add an application to an environment.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Request: reflect.TypeOf(applicationRequest{}), Response: reflect.TypeOf(model.Application{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/projects/{project}/environments/{env}/applications/{app}",
			Handler: a.getApplication,
			Summary: "One application, by id or name.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf(model.Application{}),
		},
		{
			Method: http.MethodPut, Pattern: "/api/projects/{project}/environments/{env}/applications/{app}",
			Handler: a.updateApplication,
			Summary: "Replace an application's fields wholesale.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(applicationRequest{}), Response: reflect.TypeOf(model.Application{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/projects/{project}/environments/{env}/applications/{app}",
			Handler: a.deleteApplication,
			Summary: "Remove an application.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/settings",
			Handler: a.getApplicationSettings,
			Summary: "An application's runtime settings, per compose service.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf(model.RuntimeSettings{}),
		},
		{
			Method:  http.MethodPut,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/settings",
			Handler: a.setApplicationSettings,
			Summary: "Replace an application's runtime settings wholesale.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(model.RuntimeSettings{}), Response: reflect.TypeOf(model.RuntimeSettings{}),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/tasks",
			Handler: a.listApplicationTasks,
			Summary: "An application's scheduled tasks.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf([]model.ApplicationTask{}),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/tasks",
			Handler: a.createApplicationTask,
			Summary: "Add a scheduled task to an application.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(taskRequest{}), Response: reflect.TypeOf(model.ApplicationTask{}),
			Status: http.StatusCreated,
		},
		{
			Method:  http.MethodDelete,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/tasks/{id}",
			Handler: a.deleteApplicationTask,
			Summary: "Remove a scheduled task.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
				pathParam("id", "the task's id"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/tasks/{id}/run",
			Handler: a.runApplicationTask,
			Summary: "Run a scheduled task now, the way its own schedule would.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
				pathParam("id", "the task's id"),
			},
			Response: reflect.TypeOf(model.CommandResult{}),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/variables/resolved",
			Handler: a.resolvedVariables,
			Summary: "An application's variables, the four scopes merged, secrets redacted.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf([]model.ResolvedVariable{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/applications", Handler: a.listAllApplications,
			Summary: "Every application, optionally filtered by project, environment or host.", Door: doorRead,
			Params: []param{
				queryParam("project", "string", "limit to one project, by id or name", false),
				queryParam("environment", "string", "limit to one environment, by id or name (needs project)", false),
				queryParam("host", "string", "limit to applications that run on one host, by id or name", false),
			},
			Response: reflect.TypeOf([]model.Application{}),
		},

		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/deploy",
			Handler: a.deployApplication,
			Summary: "Queue a deploy of an application to every host it runs on.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf([]model.Deployment{}), Status: http.StatusAccepted,
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/rollback",
			Handler: a.rollbackApplication,
			Summary: "Queue a rollback to an earlier deployment's image set.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(rollbackRequest{}), BodyOptional: true,
			Response: reflect.TypeOf([]model.Deployment{}), Status: http.StatusAccepted,
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/deployments",
			Handler: a.listDeployments,
			Summary: "An application's deployments, newest first, no build log.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
				queryParam("limit", "integer", "how many to return, newest first; default 100", false),
			},
			Response: reflect.TypeOf([]model.Deployment{}),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/hook",
			Handler: a.createHook,
			Summary: "Create or rotate an application's deploy webhook secret.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf(hookResponse{}), Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/deployments/{id}", Handler: a.getDeployment,
			Summary: "One deployment, by id, the build log included.", Door: doorRead,
			Params:   []param{pathParam("id", "the deployment's id")},
			Response: reflect.TypeOf(model.Deployment{}),
		},

		// Previews: a short-lived copy of an application per pull request or branch. Read through the project like any
		// application; the settings are an owner's or an admin's to write.
		{
			Method: http.MethodGet, Pattern: "/api/previews", Handler: a.listPreviews,
			Summary: "The previews the caller reaches, narrowed by project, environment and application.", Door: doorRead,
			Params: []param{
				queryParam("project", "string", "a project's id or name", false),
				queryParam("environment", "string", "an environment's id or name; needs project", false),
				queryParam("application", "string", "an application's id or name; needs project and environment", false),
			},
			Response: reflect.TypeOf([]model.Preview{}),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/previews/settings",
			Handler: a.getPreviewSettings,
			Summary: "An application's preview settings; the defaults, disabled, for one that has none.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf(model.PreviewSettings{}),
		},
		{
			Method:  http.MethodPut,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/previews/settings",
			Handler: a.setPreviewSettings,
			Summary: "Change an application's preview settings; an owner or an admin that reaches every project.",
			Door:    doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(previewSettingsRequest{}), Response: reflect.TypeOf(model.PreviewSettings{}),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/previews",
			Handler: a.createPreview,
			Summary: "Create a preview of a pull request, or of a branch with a label, and queue its deploy.",
			Door:    doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(previewRequest{}), Response: reflect.TypeOf(model.Preview{}),
			Status: http.StatusAccepted,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/previews/{id}", Handler: a.deletePreview,
			Summary:  "Ask for a preview to be removed from its host; it is removing until the host has answered.",
			Door:     doorAct,
			Params:   []param{pathParam("id", "the preview's id")},
			Response: reflect.TypeOf(model.Preview{}), Status: http.StatusAccepted,
		},

		// Git sources: the credentials the hub holds for a repository. The
		// listing and the read return the public key and never the private
		// material, which is not on the record they encode at all.
		{
			Method: http.MethodGet, Pattern: "/api/git-sources", Handler: a.listGitSources,
			Summary: "Every git source, the private half never included.", Door: doorRead,
			Response: reflect.TypeOf([]model.GitSource{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/git-sources", Handler: a.createGitSource,
			Summary: "Add a git source: a generated deploy key, or a GitHub App installation.", Door: doorAct,
			Request: reflect.TypeOf(gitSourceRequest{}), Response: reflect.TypeOf(model.GitSource{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/git-sources/{id}", Handler: a.getGitSource,
			Summary: "One git source, by id.", Door: doorRead,
			Params:   []param{pathParam("id", "the git source's id")},
			Response: reflect.TypeOf(model.GitSource{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/git-sources/{id}", Handler: a.deleteGitSource,
			Summary: "Remove a git source, refusing while an application still clones with it.", Door: doorAct,
			Params: []param{pathParam("id", "the git source's id")},
			Status: http.StatusNoContent,
		},

		// Registries: the credentials the hub holds for an image registry.
		// There is no read that returns a password, here or anywhere else --
		// the record these encode has no field for one.
		{
			Method: http.MethodGet, Pattern: "/api/registries", Handler: a.listRegistries,
			Summary: "Every image registry, the password never included.", Door: doorRead,
			Response: reflect.TypeOf([]model.Registry{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/registries", Handler: a.createRegistry,
			Summary: "Add an image registry credential, sealed at rest and shown again nowhere.", Door: doorAct,
			Request: reflect.TypeOf(registryRequest{}), Response: reflect.TypeOf(model.Registry{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/registries/{id}", Handler: a.deleteRegistry,
			Summary: "Remove a registry, refusing while an application still reaches an image with it.", Door: doorAct,
			Params: []param{pathParam("id", "the registry's id")},
			Status: http.StatusNoContent,
		},

		// Project access: who may reach which project. Granting is for a principal that reaches every project.
		{
			Method: http.MethodGet, Pattern: "/api/project-members", Handler: a.listProjectMembers,
			Summary: "Every project grant of the organization, narrowed by project.", Door: doorRead,
			Params:   []param{queryParam("project", "string", "a project's name or id", false)},
			Response: reflect.TypeOf([]model.ProjectMember{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/projects/{project}/members", Handler: a.grantProjectAccess,
			Summary: "Give a member a role on a project: 201 for a new grant, 200 when it replaced one.", Door: doorAct,
			Params:  []param{pathParam("project", "the project's name or id")},
			Request: reflect.TypeOf(grantRequest{}), Response: reflect.TypeOf(model.ProjectMember{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/projects/{project}/members/{user}", Handler: a.revokeProjectAccess,
			Summary: "Take a member's grant on a project away.", Door: doorAct,
			Params: []param{pathParam("project", "the project's name or id"), pathParam("user", "the member's email or id")},
			Status: http.StatusNoContent,
		},

		// The two endpoints under /api/ with no bearer token: a deploy webhook
		// is authenticated by the signature over its own body, under the
		// application's secret or the git source's. The more specific pattern
		// takes the pushes, so "github" is never read as an application id.
		{
			Method: http.MethodPost, Pattern: HookPath + "{application_id}", Handler: a.deployHook,
			Summary: "A deploy webhook: no bearer, verified by X-Hub-Signature-256.", Door: doorNone,
			Params: []param{
				pathParam("application_id", "the application's id"),
				headerParam(hub.HookSignatureHeader(), "the body signed with the application's webhook "+
					"secret: \"sha256=\" and the hex-encoded HMAC-SHA256"),
			},
			Request: reflect.TypeOf(map[string]any{}), RequestContentType: "application/json",
			Response: reflect.TypeOf([]model.Deployment{}), Status: http.StatusAccepted,
		},
		{
			Method: http.MethodPost, Pattern: GitHubHookPath + "{source}", Handler: a.githubHook,
			Summary: "A GitHub App's push webhook: no bearer, verified by X-Hub-Signature-256.", Door: doorNone,
			Params: []param{
				pathParam("source", "the git source's id"),
				headerParam(hub.HookSignatureHeader(), "the body signed with the git source's own webhook "+
					"secret: \"sha256=\" and the hex-encoded HMAC-SHA256"),
			},
			Request: reflect.TypeOf(map[string]any{}), RequestContentType: "application/json",
			Response: reflect.TypeOf([]model.Deployment{}), Status: http.StatusAccepted,
		},

		// The proxy. A domain hangs off the application it serves; the proxy
		// itself hangs off the host that runs it, because one host serves
		// every application that named a domain on it.
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/domains",
			Handler: a.listDomains,
			Summary: "An application's domains.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Response: reflect.TypeOf([]model.Domain{}),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/domains",
			Handler: a.createDomain,
			Summary: "Add or replace a domain on one of the application's hosts.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
			},
			Request: reflect.TypeOf(domainRequest{}), Response: reflect.TypeOf(model.Domain{}),
			Status: http.StatusCreated,
		},
		{
			Method:  http.MethodDelete,
			Pattern: "/api/projects/{project}/environments/{env}/applications/{app}/domains/{id}",
			Handler: a.deleteDomain,
			Summary: "Remove a domain.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("app", "the application's id or name"),
				pathParam("id", "the domain's id or the domain itself"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/proxy", Handler: a.getProxy,
			Summary:  "Whether the hub drives a proxy on a host, its ACME email, and the routes it is serving.",
			Door:     doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf(model.ProxyState{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/proxy", Handler: a.setProxy,
			Summary: "Turn a host's proxy on or off.", Door: doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(proxyRequest{}), Response: reflect.TypeOf(model.ProxyState{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/wildcard", Handler: a.getWildcard,
			Summary:  "The domain whose DNS wildcard a host answers instant addresses under.",
			Door:     doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf(wildcardBody{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/wildcard", Handler: a.setWildcard,
			Summary: "Set or clear the wildcard domain a host answers instant addresses under.", Door: doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(wildcardBody{}), Response: reflect.TypeOf(wildcardBody{}),
		},

		// Tunnels. A credential hangs off the organization; the tunnel itself
		// hangs off the host it puts in front of the internet, because one
		// host is behind NAT while the next has an address of its own.
		{
			Method: http.MethodGet, Pattern: "/api/tunnel-credentials", Handler: a.listTunnelCredentials,
			Summary:  "Every tunnel credential, never its token or its private key.",
			Door:     doorRead,
			Response: reflect.TypeOf([]model.TunnelCredential{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/tunnel-credentials", Handler: a.createTunnelCredential,
			Summary: "Add a tunnel provider credential. A relay's key is generated by attaching it instead.",
			Door:    doorAct,
			Request: reflect.TypeOf(tunnelCredentialRequest{}), Response: reflect.TypeOf(model.TunnelCredential{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/tunnel-credentials/{id}", Handler: a.deleteTunnelCredential,
			Summary: "Remove a tunnel credential, refused while a host is still reached through it.", Door: doorAct,
			Params: []param{pathParam("id", "the credential's id or name")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodGet, Pattern: "/api/hosts/{host}/tunnel", Handler: a.getTunnel,
			Summary:  "Whether a host is reached through a tunnel, which way, and the names it carries.",
			Door:     doorRead,
			Params:   []param{pathParam("host", "the host's id or name")},
			Response: reflect.TypeOf(model.TunnelState{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/hosts/{host}/tunnel", Handler: a.setTunnel,
			Summary: "Put a host with no public address behind a tunnel or a relay.", Door: doorAct,
			Params:  []param{pathParam("host", "the host's id or name")},
			Request: reflect.TypeOf(tunnelRequest{}), Response: reflect.TypeOf(model.TunnelState{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/hosts/{host}/tunnel", Handler: a.deleteTunnel,
			Summary: "Stop reaching a host through a tunnel, at the provider and on the host.", Door: doorAct,
			Params: []param{pathParam("host", "the host's id or name")},
			Status: http.StatusNoContent,
		},

		// Managed databases. A database lives inside an environment, exactly
		// as an application does, and {db} takes an id or a name like every
		// other resource in a path. A backup is read and acted on by its own
		// id: it is what a backup answered with, and following it should not
		// mean remembering which environment it came from.
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/databases",
			Handler: a.listDatabases,
			Summary: "An environment's managed databases.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Response: reflect.TypeOf([]model.Database{}),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/databases",
			Handler: a.createDatabase,
			Summary: "Add a managed database (postgresql, mysql, mariadb or redis) and queue the deploy that brings it up.",
			Door:    doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Request: reflect.TypeOf(databaseRequest{}), Response: reflect.TypeOf(databaseResponse{}),
			Status: http.StatusCreated,
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}",
			Handler: a.getDatabase,
			Summary: "One database, by id or name.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
				queryParam("reveal", "boolean", "also fetch the connection url; requires the act scope", false),
			},
			Response: reflect.TypeOf(databaseResponse{}),
		},
		{
			Method:  http.MethodDelete,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}",
			Handler: a.deleteDatabase,
			Summary: "Remove a database's record, its schedule and its backup history.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}/destroy",
			Handler: a.destroyDatabase,
			Summary: "Remove a database's container and volume from its host, then its record. This cannot be " +
				"undone; the backup objects in the bucket stay.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
			},
			Response: reflect.TypeOf(databaseResponse{}), Status: http.StatusAccepted,
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}/backup",
			Handler: a.backupDatabase,
			Summary: "Back up a database now.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
			},
			Request: reflect.TypeOf(backupRequest{}), BodyOptional: true,
			Response: reflect.TypeOf(model.Backup{}), Status: http.StatusAccepted,
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}/backups",
			Handler: a.listBackups,
			Summary: "A database's backups, newest first.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
				queryParam("limit", "integer", "how many to return, newest first; default 100", false),
			},
			Response: reflect.TypeOf([]model.Backup{}),
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}/schedule",
			Handler: a.getSchedule,
			Summary: "A database's backup schedule.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
			},
			Response: reflect.TypeOf(model.BackupSchedule{}),
		},
		{
			Method:  http.MethodPost,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}/schedule",
			Handler: a.setSchedule,
			Summary: "Replace a database's backup schedule; it has one.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
			},
			Request: reflect.TypeOf(scheduleRequest{}), Response: reflect.TypeOf(model.BackupSchedule{}),
			Status: http.StatusCreated,
		},
		{
			Method:  http.MethodDelete,
			Pattern: "/api/projects/{project}/environments/{env}/databases/{db}/schedule",
			Handler: a.deleteSchedule,
			Summary: "Stop backing up a database on a schedule.", Door: doorAct,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
				pathParam("db", "the database's id or name"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/backups/{id}/verify", Handler: a.verifyBackup,
			Summary:  "Restore a backup into a scratch container and check it answers; the real database is untouched.",
			Door:     doorAct,
			Params:   []param{pathParam("id", "the backup's id")},
			Response: reflect.TypeOf(model.Backup{}), Status: http.StatusAccepted,
		},
		{
			Method: http.MethodPost, Pattern: "/api/backups/{id}/restore", Handler: a.restoreBackup,
			Summary: "Verify a backup into a scratch container, then put it back for real.", Door: doorAct,
			Params:   []param{pathParam("id", "the backup's id")},
			Response: reflect.TypeOf(model.Backup{}), Status: http.StatusAccepted,
		},
		{
			Method: http.MethodGet, Pattern: "/api/storage-targets", Handler: a.listStorageTargets,
			Summary: "Every storage target backups are written to, never its secret access key.", Door: doorRead,
			Response: reflect.TypeOf([]model.StorageTarget{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/storage-targets", Handler: a.createStorageTarget,
			Summary: "Add an S3-compatible storage target.", Door: doorAct,
			Request: reflect.TypeOf(storageTargetRequest{}), Response: reflect.TypeOf(model.StorageTarget{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/storage-targets/{id}", Handler: a.deleteStorageTarget,
			Summary: "Remove a storage target no backup and no schedule still names.", Door: doorAct,
			Params: []param{pathParam("id", "the storage target's id")},
			Status: http.StatusNoContent,
		},

		{
			Method: http.MethodGet, Pattern: "/api/tags", Handler: a.listTags,
			Summary: "Tags, optionally filtered by kind, target or the tag itself.", Door: doorRead,
			Params: []param{
				queryParam("tag", "string", "limit to one tag value", false),
				queryParam("kind", "string", "limit to one kind: project, environment, application or host", false),
				queryParam("target", "string", "limit to one target id", false),
			},
			Response: reflect.TypeOf([]model.Tag{}),
		},
		{
			Method: http.MethodPut, Pattern: "/api/tags/{kind}/{id}/{tag}", Handler: a.setTag,
			Summary: "Set a tag on a target. 204 whether or not it was already there.", Door: doorAct,
			Params: []param{
				pathParam("kind", "project, environment, application or host"),
				pathParam("id", "the target's id"),
				pathParam("tag", "the tag value"),
			},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/tags/{kind}/{id}/{tag}", Handler: a.unsetTag,
			Summary: "Remove a tag from a target.", Door: doorAct,
			Params: []param{
				pathParam("kind", "project, environment, application or host"),
				pathParam("id", "the target's id"),
				pathParam("tag", "the tag value"),
			},
			Status: http.StatusNoContent,
		},

		{
			Method: http.MethodGet, Pattern: "/api/variables", Handler: a.listVariables,
			Summary: "Variables, every secret's value redacted.", Door: doorRead,
			Params: []param{
				queryParam("scope", "string", "organization, project, environment or application", false),
				queryParam("id", "string", "the scope's target id; \"\" for the organization scope", false),
			},
			Response: reflect.TypeOf([]model.Variable{}),
		},
		{
			Method: http.MethodPut, Pattern: "/api/variables", Handler: a.setVariable,
			Summary: "Set a variable at a scope; idempotent.", Door: doorAct,
			Request: reflect.TypeOf(variableRequest{}), Response: reflect.TypeOf(model.Variable{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/variables/{id}", Handler: a.deleteVariable,
			Summary: "Remove a variable.", Door: doorAct,
			Params: []param{pathParam("id", "the variable's id")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/variables/import", Handler: a.importVariables,
			Summary: "Bulk import variables from a .env file body.", Door: doorAct,
			Params: []param{
				queryParam("scope", "string", "organization, project, environment or application; required", true),
				queryParam("id", "string", "the scope's target id; \"\" for the organization scope", false),
				queryParam("secret", "boolean", "mark every imported variable secret; default false", false),
				queryParam("build_time", "boolean", "mark every imported variable build-time; default false", false),
			},
			Request: reflect.TypeOf(""), RequestContentType: "text/plain",
			Response: reflect.TypeOf([]model.Variable{}),
		},

		{
			Method: http.MethodGet, Pattern: "/api/cloud/credentials", Handler: a.listCloudCredentials,
			Summary: "Every cloud provider credential, never its token.", Door: doorRead,
			Response: reflect.TypeOf([]model.CloudCredential{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/cloud/credentials", Handler: a.createCloudCredential,
			Summary: "Add a cloud provider credential.", Door: doorAct,
			Request: reflect.TypeOf(cloudCredentialRequest{}), Response: reflect.TypeOf(model.CloudCredential{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodDelete, Pattern: "/api/cloud/credentials/{id}", Handler: a.deleteCloudCredential,
			Summary: "Remove a cloud credential.", Door: doorAct,
			Params: []param{pathParam("id", "the credential's id or name")},
			Status: http.StatusNoContent,
		},
		{
			Method:  http.MethodGet,
			Pattern: "/api/cloud/credentials/{id}/options", Handler: a.cloudCredentialOptions,
			Summary: "The regions, sizes and images a credential's own provider will accept.", Door: doorRead,
			Params:   []param{pathParam("id", "the credential's id or name")},
			Response: reflect.TypeOf(cloudOptionsResponse{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/cloud/servers", Handler: a.listCloudServers,
			Summary: "Every server the hub has provisioned at a cloud provider.", Door: doorRead,
			Response: reflect.TypeOf([]model.CloudServer{}),
		},
		{
			Method: http.MethodPost, Pattern: "/api/cloud/servers", Handler: a.createCloudServer,
			Summary: "Provision a server at a cloud provider, with the agent installed by cloud-init.", Door: doorAct,
			Request: reflect.TypeOf(cloudServerRequest{}), Response: reflect.TypeOf(model.CloudServer{}),
			Status: http.StatusCreated,
		},
		{
			Method: http.MethodGet, Pattern: "/api/cloud/servers/{id}", Handler: a.getCloudServer,
			Summary: "One cloud server, by id or name.", Door: doorRead,
			Params:   []param{pathParam("id", "the server's id or name")},
			Response: reflect.TypeOf(model.CloudServer{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/cloud/servers/{id}", Handler: a.deleteCloudServer,
			Summary: "Delete a cloud server, at the provider and in the hub.", Door: doorAct,
			Params: []param{pathParam("id", "the server's id or name")},
			Status: http.StatusNoContent,
		},
		{
			Method: http.MethodPost, Pattern: "/api/cloud/servers/{id}/reboot", Handler: a.rebootCloudServer,
			Summary: "Ask a running server's provider for a soft reboot.", Door: doorAct,
			Params:   []param{pathParam("id", "the server's id or name")},
			Response: reflect.TypeOf(model.CloudServer{}), Status: http.StatusAccepted,
		},

		{
			Method: http.MethodGet, Pattern: openAPIPath, Handler: a.getOpenAPI,
			Summary: "This OpenAPI document.", Door: doorRead,
		},
	}
	// The hosted mode's one route, and the only entry in this table that
	// depends on how the hub was started: appended rather than listed above
	// so a self-hosted hub's table -- and its OpenAPI document -- never
	// names a path api.New leaves unregistered. It asks the service rather
	// than taking a parameter of its own, so the API, MCP and the dashboard
	// cannot disagree about which mode they are in.
	if a.svc.Hosted() {
		eps = append(eps, endpoint{
			Method: http.MethodPost, Pattern: "/api/billing/webhook/{provider}", Handler: a.billingWebhook,
			Summary: "The payment provider's own webhook: no bearer, verified by its signature header.",
			Door:    doorNone,
			Params: []param{
				pathParam("provider", "the payment provider's own id, e.g. agentaos"),
				headerParam("x-agentaos-signature", "the body signed with the provider's webhook secret; "+
					"the header name and the signature's own shape are the provider's, not this route's"),
			},
			Request: reflect.TypeOf(map[string]any{}), RequestContentType: "application/json",
			Status: http.StatusNoContent,
		})
	}
	return eps
}

// wrap applies an endpoint's door to its handler: the credential its scope
// needs, and, for act, the scope check on top of it. This is the one place
// registration and enforcement meet, so a door named in the table is a door
// actually checked at the mux.
func (a *api) wrap(ep endpoint) http.HandlerFunc {
	switch ep.Door {
	case doorNone:
		return ep.Handler
	case doorAgent:
		return a.requireHost(ep.Handler)
	case doorAct:
		return a.requireToken(requireScope(model.ScopeAct, ep.Handler))
	default: // doorRead: any authenticated token, the same as every read endpoint has always taken.
		return a.requireToken(ep.Handler)
	}
}
