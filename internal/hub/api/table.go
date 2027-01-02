package api

import (
	"net/http"
	"reflect"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// door names the credential an endpoint's own middleware requires: which
// bearer it accepts, and which scope beyond that. agent is a host token;
// read and act are an API token, act additionally checked with
// requireScope; none is /version and the payment webhook, the only two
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

// headerParam is a required HTTP header.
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
	// the two tails, whose every field has a default -- so the document's
	// requestBody.required says so instead of claiming every field-having
	// Request is one the caller must send.
	BodyOptional bool
	// Response is the Go type encoded into the body, and nil when the
	// response carries none (a 204). ResponseContentType defaults to
	// "application/json" the same way.
	Response            reflect.Type
	ResponseContentType string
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
			Method: http.MethodGet, Pattern: "/api/streams/{id}", Handler: a.streamEvents,
			Summary: "Watch a live stream: its lines as Server-Sent Events, until it ends.", Door: doorRead,
			Params:              []param{pathParam("id", "the stream's id, from the tail that started it")},
			ResponseContentType: "text/event-stream",
			ResponseText: "Server-Sent Events. Each frame's data is a JSON string of the text the host produced; " +
				"an event: end frame, whose data says what ended it, is the last one. " +
				"Closing the connection ends the stream when nothing else is watching it.",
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
			Method: http.MethodGet, Pattern: "/api/projects", Handler: a.listProjects,
			Summary: "Every project.", Door: doorRead,
			Response: reflect.TypeOf([]model.Project{}),
		},
		{
			Method: http.MethodGet, Pattern: "/api/projects/{project}", Handler: a.getProject,
			Summary: "One project, by id or name.", Door: doorRead,
			Params:   []param{pathParam("project", "the project's id or name")},
			Response: reflect.TypeOf(model.Project{}),
		},
		{
			Method: http.MethodDelete, Pattern: "/api/projects/{project}", Handler: a.deleteProject,
			Summary: "Remove a project and every record of the hub under it.", Door: doorAct,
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
			Method: http.MethodGet, Pattern: "/api/projects/{project}/environments/{env}", Handler: a.getEnvironment,
			Summary: "One environment, by id or name.", Door: doorRead,
			Params: []param{
				pathParam("project", "the project's id or name"),
				pathParam("env", "the environment's id or name"),
			},
			Response: reflect.TypeOf(model.Environment{}),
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
			Method: http.MethodGet, Pattern: "/api/applications", Handler: a.listAllApplications,
			Summary: "Every application, optionally filtered by project, environment or host.", Door: doorRead,
			Params: []param{
				queryParam("project", "string", "limit to one project, by id or name", false),
				queryParam("environment", "string", "limit to one environment, by id or name (needs project)", false),
				queryParam("host", "string", "limit to applications that run on one host, by id or name", false),
			},
			Response: reflect.TypeOf([]model.Application{}),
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
