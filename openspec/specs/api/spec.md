# The API

## Purpose

The API is machinator's HTTP surface: bearer-authenticated routes under `/api/*` and `/api/agent/*` that let an
API token read one organization's fleet and change what the hub keeps about it, and a host token report. Every
route is registered exactly once, in one table, and that same table renders the OpenAPI document that describes
the API to a client.

## Requirements

### Requirement: Bearer authentication and the two doors
The API SHALL use bearer authentication throughout. `/api/agent/*` MUST take a host token; every other route
under `/api/*` MUST take an API token whose scopes gate it.

#### Scenario: An agent route takes a host token
- **WHEN** a host calls a route under `/api/agent/*`
- **THEN** it authenticates with its host token, not an API token

#### Scenario: GET /version needs no bearer
- **WHEN** a client calls `GET /version`
- **THEN** the hub answers `{"version": "<version>"}` with no bearer token at all, which is how a deploy polls it

### Requirement: One credential per door, both ways, and every refusal is the same 401

The two lookups SHALL be separate functions and neither door SHALL ever call the other's: `/api/agent/*` resolves
its bearer token through `AuthenticateHost` alone, and everything else under `/api/*`, along with `/mcp`, resolves
it through `AuthenticateToken` alone. An API token presented as a host's, or a host token presented as a client's,
therefore SHALL NOT authenticate anything.

Every refusal SHALL be the same 401 with the same body, `{"error": "unauthorized"}` — a missing
`Authorization: Bearer` header, a malformed one, an unknown secret, and a secret meant for the other door are one
answer, because which half of it was wrong is not a caller's to learn. The one refusal that is not about the
credential at all is the lapsed subscription's 402, which authenticated perfectly well and is missing a payment.

`/mcp`'s 401 SHALL carry one header the others do not: a `WWW-Authenticate: Bearer` challenge naming where its
protected resource metadata lives — see the `mcp-oauth` spec — and it SHALL carry it only where
`MACHINATOR_HUB_PUBLIC_URL` is set. The body SHALL be the same `{"error": "unauthorized"}`, so the header adds
where to authenticate and says nothing about why this attempt failed. `/api/*` and `/api/agent/*` SHALL keep the
bare 401: neither is a protected resource a client negotiates for, and a challenge on the agent's door would
only invite a host to try something it cannot do.

#### Scenario: An API token is presented to an agent route
- **WHEN** a client presents a valid API token to a route under `/api/agent/*`
- **THEN** that route resolves it through the host lookup alone, finds no host
- **AND** the answer is 401 with the body `{"error": "unauthorized"}`

#### Scenario: A host token is presented to a client route or to /mcp
- **WHEN** a host presents its host token to a route under `/api/*` that is not `/api/agent/*`, or to `/mcp`
- **THEN** that door resolves it through the API-token lookup alone and answers 401

#### Scenario: A missing credential and a wrong one are indistinguishable
- **WHEN** a request carries no bearer header, a malformed one, or a secret nothing resolves
- **THEN** every one of them answers 401 with the body `{"error": "unauthorized"}`, saying no more than that

#### Scenario: Only /mcp's 401 carries a challenge
- **WHEN** an unauthenticated request reaches `/mcp` on a hub with `MACHINATOR_HUB_PUBLIC_URL` set, and
  another reaches a route under `/api/*`
- **THEN** the first answers 401 with a `WWW-Authenticate: Bearer` challenge and the same body
- **AND** the second answers 401 with no such header

### Requirement: Authentication yields an organization
The API SHALL resolve authentication to exactly one organization — the token's, or the host's — and every row a
request reads or writes MUST belong to that organization.

#### Scenario: A request is scoped to the caller's organization
- **WHEN** an API token or a host token authenticates a request
- **THEN** every row the request reads or writes belongs to that token's or host's organization

### Requirement: A resource in another organization answers 404
A `{host}`, `{unit}`, `{container}` or check that belongs to another organization SHALL answer 404, never 403, so
that its existence is not disclosed.

#### Scenario: A host in another organization is not found
- **WHEN** a request names a `{host}`, `{unit}`, `{container}` or check that belongs to another organization
- **THEN** the API answers 404, never 403

### Requirement: The JSON contract shape
The API SHALL exchange JSON in and JSON out. An empty list MUST be returned as `[]`. Errors MUST be
`{"error": "<message>"}` paired with the response status. `{host}` in a path MUST accept a host id or its name.

#### Scenario: An empty listing is an empty array
- **WHEN** a listing endpoint has nothing to return
- **THEN** it answers `[]`, never `null`

#### Scenario: An error carries a message and a status
- **WHEN** a request fails
- **THEN** the body is `{"error": "<message>"}` and the response carries the matching status code

### Requirement: Hosted mode adds two 402 responses without replacing any
Two responses SHALL exist only in the hosted mode, and neither replaces one that existed. Adding a host past the
plan's limit MUST answer 402 with `{"error": "plan limit reached", "plan": "free", "host_limit": 2}` — the plan
and the limit beside the message, so a client meeting it can say what to do about it without a second request. A
credential whose organization has been disabled by a lapsed subscription MUST answer 402 with
`{"error": "subscription lapsed"}`, at authentication, so that every endpoint under `/api/*` and `/api/agent/*`
answers it the same way with no second gate downstream to forget. A self-hosted hub SHALL answer neither: the
limit is compared against nothing and `disabled_at` is a column nothing sets.

#### Scenario: A host add past the plan's limit is refused
- **WHEN** a hosted organization adds a host past its plan's host limit
- **THEN** the hub answers 402 with `{"error": "plan limit reached", "plan": "free", "host_limit": 2}`

#### Scenario: A lapsed subscription is refused at authentication
- **WHEN** a credential belongs to an organization disabled by a lapsed subscription
- **THEN** every endpoint under `/api/*` and `/api/agent/*` answers 402 with `{"error": "subscription lapsed"}`

#### Scenario: A self-hosted hub never answers either 402
- **WHEN** the hub is running self-hosted, not hosted
- **THEN** it never compares against a host limit and never checks `disabled_at`, so neither 402 response occurs

### Requirement: The billing webhook authenticates by its own signature
`POST /api/billing/webhook/{provider}` SHALL be the hosted mode's own route with no bearer token: the caller is
the payment provider, which authenticates by signing its body. It MUST sit outside the IP allowlist, exactly as
`/api/agent/*` does, MUST append its row only when the hub was started hosted, and `{provider}` MUST be the
configured provider's own id — anything else answers 404.

#### Scenario: An unconfigured provider id is not found
- **WHEN** `{provider}` in `POST /api/billing/webhook/{provider}` is not the hub's configured provider id
- **THEN** the hub answers 404

### Requirement: The streaming pair are both reads, and the connection is the watch
The two tail endpoints and `GET /api/streams/{id}` SHALL be the streaming pair, and both MUST be reads: following
a log needs no more authority than fetching one. A tail MUST answer 202 with the stream to watch and never wait
for the host — 503 when it is not reporting, 400 for a `since` that will not parse, 404 for a host in another
organization, exactly as the log endpoints answer. `GET /api/streams/{id}` SHALL be the one endpoint whose
response is not JSON: each frame's `data` is a JSON string of the text the host produced, and the last frame is
`event: end` whose data says what ended the stream. A stream in another organization, in a project the token does not
reach, or one that has already ended, MUST answer 404. **The
connection is the watch**: closing it ends the stream when nothing else is watching, which is what stops the
follow on the host. An idle stream MUST send an `event: ping` frame every 25 s so a proxy does not decide it is
dead.

#### Scenario: A tail on an offline host answers 503
- **WHEN** a client calls a tail endpoint for a host that is not reporting
- **THEN** the hub answers 503 without waiting for the host

#### Scenario: An ended or foreign stream is not found
- **WHEN** a client calls `GET /api/streams/{id}` for a stream that has already ended or belongs to another
  organization
- **THEN** the hub answers 404

#### Scenario: Closing the connection stops the follow
- **WHEN** the last client watching a stream closes its connection
- **THEN** the stream ends, which is what stops the follow on the host

### Requirement: since and match parse consistently, and mount metrics take path as a query parameter
`since` SHALL accept a Go duration (`30m`, `24h`), a day count (`7d`) or an RFC 3339 time; one a logs endpoint
cannot parse MUST answer 400. `match` SHALL be a case-insensitive substring; on a logs endpoint it narrows
`output` to the lines containing it, keeping the last `lines` that match. Mount metrics MUST take their mount's
path as the query parameter `path`, never a URL segment: `"/"`, the mount worth asking about most often, is
exactly the one value `net/http`'s `ServeMux` can never route as a `{path}` segment, since a decoded segment of
`"/"` collides with the wildcard's own trailing-slash bookkeeping — every other path works as a segment too, but
the query parameter is the one shape that always does.

#### Scenario: An unparsable since is refused
- **WHEN** a logs endpoint receives a `since` value that is neither a Go duration, a day count, nor an RFC 3339
  time
- **THEN** the hub answers 400

#### Scenario: Mount metrics for the root mount use a query parameter
- **WHEN** a client requests mount metrics for the root mount
- **THEN** it passes `path=/` as a query parameter, never as a URL segment

### Requirement: Every metrics endpoint answers an array with its tier in a header
Every metrics endpoint SHALL answer with the same array it always has — `[]` rather than `null` when empty,
never an object wrapping it — and MUST set `X-Machinator-Tier` to `"raw"`, `"5m"` or `"1h"`, naming which table
the series came from, chosen by how far back `since` reaches. A window inside the raw retention window MUST read
raw samples; beyond it, the 5-minute rollup; beyond that, the hourly one, coarser than `step` ever forces it
finer than the rollup's own bucket width.

#### Scenario: A far-back window reads the hourly rollup
- **WHEN** a metrics request's `since` reaches beyond both the raw retention window and the 5-minute rollup
- **THEN** the response is read from the hourly rollup and `X-Machinator-Tier` answers `"1h"`

### Requirement: The events export streams from the store, and since defaults to no lower bound
`since` on `GET /api/events/export` SHALL be the one exception to its own default elsewhere: empty means no
lower bound rather than the 24 hours `/api/events` falls back to, because an export that named no window is
asking for everything the retention window has not pruned yet. `format` MUST be `jsonl` (the default, one JSON
`Event` per line) or `csv` (a header row, then one row per event); an unrecognised value MUST answer 400. Rows
MUST be written to the response as they are read from the store rather than collected first, so an export is not
a memory allocation proportional to how much history it names.

#### Scenario: An export with no since exports everything retained
- **WHEN** a client calls `GET /api/events/export` without a `since` parameter
- **THEN** the export has no lower bound, covering everything the retention window has not pruned

#### Scenario: An unrecognised format is refused
- **WHEN** `GET /api/events/export` is called with a `format` other than `jsonl` or `csv`
- **THEN** the hub answers 400

### Requirement: Route registration lives in one table, tested against the mux
Registration SHALL live in one table, `internal/hub/api/table.go`: each entry carries its method, its pattern,
its handler, a one-line summary, the door it needs — `agent`, `read`, `act` or `none` — its path, query and
header parameters, and the Go type of its JSON response and, where it takes one, its request body. `New` MUST
build the mux from the table and nowhere else, so every route is spelled exactly once. A test MUST assert the
table and the mux agree with each other — every entry answers something other than 404 to a method it does not
serve, and a path the table does not name is a plain 404.

#### Scenario: An unnamed path is a plain 404
- **WHEN** a request names a path the route table does not list
- **THEN** the mux answers a plain 404

#### Scenario: A wrong method on a known path is not a 404
- **WHEN** a request uses a method a table entry does not serve, on that entry's own path
- **THEN** the mux answers something other than 404 for it

### Requirement: GET /api/openapi.json renders the OpenAPI 3.1 document from the same table
`GET /api/openapi.json` SHALL be the OpenAPI 3.1 document rendered from the same table, behind the read door like
every other non-agent `/api/*` route — "one credential per door, both ways" makes no exception for a client that
does not hold one yet — rather than unauthenticated. `info` MUST carry the hub's own build version, `servers` the
single relative `"/"`, `paths` one operation per entry with its parameters and a `security` requirement built from
its door, and `components.schemas` the model types the table references, produced by a small hand-written
reflector — no library — that reads json tags, turns a slice into an array and a struct into a named schema
referenced by `$ref`, `time.Time` into a `date-time` string, and a pointer into an optional field. A request
struct's own `required` list MUST come only from an explicit `api:"required"` tag on the fields its handler truly
rejects a request for missing — never from a bare field lacking `omitempty`, since a field a handler defaults,
`POST /api/checks`'s own `interval_seconds` among them, is not one a caller had to send — while every other
struct, a response or an internal contract such as `Report` or `CommandResult`, still falls back to `omitempty`
and a pointer. A response streamed as one JSON document per line rather than one, the events export's own
`application/x-ndjson`, MUST say so in its schema's own `description`, since OpenAPI 3.1 has no schema for a
repeating byte stream, beside `text/csv`, the export's other media type, described the same way. A test MUST
decode the document and check every table entry has an operation, every `$ref` it carries resolves to a schema
that exists, and two requests for it produce identical bytes. Generated clients are what the document is for; none
ships here.

#### Scenario: The OpenAPI document needs the read scope
- **WHEN** a client without any API token calls `GET /api/openapi.json`
- **THEN** the hub refuses it the same way it refuses any other non-agent `/api/*` route without a token

#### Scenario: A defaulted field is never required
- **WHEN** a request field is defaulted by its handler rather than rejected when missing, such as `POST
  /api/checks`'s `interval_seconds`
- **THEN** the generated schema's `required` list does not name it

#### Scenario: The document is stable across requests
- **WHEN** the same client requests `GET /api/openapi.json` twice
- **THEN** the two responses are identical byte for byte

### Requirement: A host carries its last reported OS update state

`Host`, as `GET /api/hosts`, `GET /api/hosts/{host}` and the `get_host` and `list_hosts` tools return it, SHALL carry
`os_updates`: the last `os_updates` the host reported since the hub started (`pending`, `security`,
`security_since`, `reboot_required_since`, `reboot_packages`, `checked_at`), or `null` when none, as for a host in
SSH mode. `pending`, `security`, `security_since` and `checked_at` are `null` while the agent does not know them. The
key is added; no key is renamed or removed.

#### Scenario: A host that reported
- **WHEN** a host's last report carried `os_updates` with `security` 2
- **THEN** `GET /api/hosts/{host}` returns `os_updates.security` 2

### Requirement: Snooze routes

The API SHALL serve:

| Route | Scope | Returns |
| --- | --- | --- |
| `GET /api/snoozes` | read | `[Snooze]`, active ones first, then those that ended in the last seven days, `[]` when none |
| `POST /api/snoozes` | act | the created `Snooze` (201) |
| `DELETE /api/snoozes/{id}` | act | 204; the alerts it held are decided again |

The body of `POST /api/snoozes` SHALL carry `level` (`org`, `host` or `subject`), `host` (an id or a name; for
`host`, and for `subject` except a check), `subject` (for `subject`), `mode` (`snooze` or `unsnooze`, default
`snooze`), `until` (RFC 3339) or `for` (a Go duration), `reason` and `min_severity` (`warning` or
`critical`; `info` is refused, since it would hold nothing); exactly one of `until` and `for` is required.

A `Snooze` SHALL carry `id`, `level`, `host_id`, `subject`, `mode`, `until`, `reason`, `min_severity`, `created_by`,
`created_at`, `active` and `held`: the open alerts it currently holds, each with `kind`, `host_id`, `subject`,
`severity` and `opened_at`, and `[]` when it holds none. A snooze of another organization SHALL answer 404.

#### Scenario: Without act
- **WHEN** a read-only token posts to `/api/snoozes`
- **THEN** it answers 403 and nothing is stored

#### Scenario: A snooze lists what it holds
- **WHEN** `GET /api/snoozes` is read while a host snooze holds an open `unit_failed` alert
- **THEN** that snooze's `held` carries the alert's `kind`, `host_id`, `subject`, `severity` and `opened_at`

### Requirement: Alert routes

The API SHALL serve:

| Route | Scope | Returns |
| --- | --- | --- |
| `GET /api/alerts` | read | `[Alert]`, the open ones, oldest first, `[]` when none |
| `POST /api/alerts/{id}/close` | act | the closed `Alert` (200) |

An `Alert` SHALL carry `id`, `kind`, `host_id` (empty for an alert that belongs to no host), `subject`, `severity`,
`message`, `opened_at`, `resolved_at` (`null` while it is open) and `held_by` (the id of the snooze that held its
opening notification, empty when none did). A close SHALL take no body. It SHALL answer 409 with the refusal's text
while the alert's problem is still there, the hub cannot tell yet, or the alert waits on a decision, 404 for an id that
is not the organization's, and the alert as it is for one already resolved. See the `hub` requirement "An open alert is
closed by hand only once its problem is gone".

#### Scenario: Without act
- **WHEN** a read-only token posts to `/api/alerts/7/close`
- **THEN** it answers 403 and the alert stays open

#### Scenario: The problem is still there
- **WHEN** the alert is a `check_down` whose check still fails
- **THEN** the close answers 409 with an `error` that starts with `the problem is still there`

#### Scenario: Another organization's alert
- **WHEN** a token closes an alert of another organization
- **THEN** it answers 404 and that alert stays open

### Requirement: The route table is what the API serves
Every route the API serves, its door (`agent`, `read`, `act` or `none`), and what it returns SHALL be exactly as
follows. With the snooze and the alert routes of their own requirements below and `GET /api/openapi.json`, that is 73
routes, the billing webhook, which a hosted hub alone has, included:

| Method and path | Scope | Returns |
|---|---|---|
| `GET /version` | none | `{"version": "<version>"}` — no bearer at all; a deploy polls it |
| `POST /api/agent/report` | host | `{"commands": [Command]}` — queued commands, drained |
| `GET /api/agent/commands?wait=<s>` | host | `{"commands": [Command]}` after a command arrives or the wait (max 30) elapses |
| `POST /api/agent/results` | host | 204 |
| `POST /api/agent/streams/{id}` | host | 204 — a chunked request body the host writes a stream's lines into |
| `GET /api/status` | read | `Status` |
| `GET /api/organization` | read | `OrganizationView` — `{id, name, plan_id, host_limit, hosts_used, subscription_status, disabled}`; present in both modes, and a self-hosted hub answers plan `free`, `host_limit` 0 and `subscription_status` `"none"` |
| `GET /api/releases` | read | `[Release]`, newest first, with the running one marked `current` |
| `GET /api/hosts` | read | `[Host]` with latest sample; each carries `mode` and, for an SSH host, its `ssh_*` fields |
| `GET /api/hosts/{host}` | read | `Host` |
| `GET /api/hosts/{host}/metrics?since=1h&step=60` | read | `[Sample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |
| `GET /api/hosts/{host}/mounts` | read | `[Mount]`, latest usage per mount |
| `GET /api/hosts/{host}/mounts/metrics?path=/&since=1h&step=60` | read | `[MountSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier`; `path` is a query parameter, not a URL segment (see below) |
| `GET /api/hosts/{host}/processes` | read | `[Process]`, top 20 by CPU and top 20 by RSS from the last report |
| `GET /api/hosts/{host}/listeners` | read | `[Listener]` from the last report |
| `GET /api/hosts/{host}/units?state=failed` | read | `[Unit]` |
| `GET /api/hosts/{host}/units/{unit}/logs?lines=100&since=&match=` | read | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/tail` | read | `{"stream_id": "..."}` (202); body optional `{"since","match","lines"}` |
| `GET /api/hosts/{host}/containers?state=exited` | read | `[Container]`, each with its latest resource sample |
| `GET /api/hosts/{host}/containers/{container}/logs?lines=100&since=&match=` | read; the container's project must be reachable, and a container with no project needs every project | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/tail` | read; the same project reach as the logs | `{"stream_id": "..."}` (202); the same body |
| `GET /api/hosts/{host}/containers/{container}/metrics?since=1h&step=60` | read | `[ContainerSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |
| `GET /api/hosts/{host}/stacks` | read | `[Stack]`, `[]` when the host has none |
| `GET /api/hosts/{host}/stacks/{stack}` | read | `Stack`; 404 for a project name that is not on that host |
| `GET /api/hosts/{host}/discovered` | read | `[DiscoveredApplication]` — see the `discovered-applications` spec |
| `GET /api/streams/{id}` | read | `text/event-stream`: the stream's lines, then one `event: end` frame; a stream of a container in a project the token does not reach answers 404 |
| `GET /api/events?host=&kind=&since=24h&limit=100` | read | `[Event]`, newest first |
| `GET /api/events/export?since=&format=jsonl\|csv` | read | the organization's event log, oldest first, streamed as it is read from the store |
| `GET /api/checks` | read | `[Check]` with each one's latest result |
| `POST /api/checks` | act | the created `Check` (201); body's optional `application`, an application id in the caller's organization, 404 for any other |
| `DELETE /api/checks/{id}` | act | 204 |
| `GET /api/checks/{id}/results?since=24h` | read | `[CheckResult]` |
| `GET /api/channels` | read | `[Channel]`, secrets redacted |
| `POST /api/channels` | act | the created `Channel`, redacted (201) |
| `DELETE /api/channels/{id}` | act | 204, and every route on it |
| `POST /api/channels/{id}/test` | act | `{"ok": true}` or `{"ok": false, "error": "..."}` |
| `GET /api/routes` | read | `[Route]` |
| `POST /api/routes` | act | the created `Route` (201) |
| `DELETE /api/routes/{id}` | act | 204 |
| `GET /api/status-pages` | read | `[StatusPage]`, enabled and disabled alike |
| `POST /api/status-pages` | act | the created `StatusPage` (201); body `{slug, title, description, checks: [id]}` |
| `PUT /api/status-pages/{id}` | act | the replaced `StatusPage`; same body as POST, wholesale, no partial update |
| `DELETE /api/status-pages/{id}` | act | 204 |
| `GET /api/projects` | read | `[Project]` |
| `GET /api/projects/{project}` | read | `Project` |
| `DELETE /api/projects/{project}` | act | 204; its environments, applications, tags and variables go with it |
| `GET /api/project-members` | read | `[ProjectMember]`; the query `project` narrows it to one project |
| `POST /api/projects/{project}/members` | act | body `user` (an email or a user id) and `role`; the `ProjectMember`, 201 when created and 200 when the role was replaced; needs a reach of every project |
| `DELETE /api/projects/{project}/members/{user}` | act | 204; 404 when there is no such grant; needs a reach of every project |
| `GET /api/projects/{project}/environments` | read | `[Environment]` |
| `GET /api/projects/{project}/environments/{env}` | read | `Environment` |
| `DELETE /api/projects/{project}/environments/{env}` | act | 204 |
| `GET /api/projects/{project}/environments/{env}/applications` | read | `[Application]` |
| `GET /api/projects/{project}/environments/{env}/applications/{app}` | read | `Application` |
| `DELETE /api/projects/{project}/environments/{env}/applications/{app}` | act | 204 |
| `GET /api/applications?project=&environment=&host=` | read | `[Application]`, the flat view |
| `GET /api/tags?tag=&kind=&target=` | read | `[Tag]` |
| `PUT /api/tags/{kind}/{id}/{tag}` | act | 204, whether or not it was already there |
| `DELETE /api/tags/{kind}/{id}/{tag}` | act | 204; a tag that was not there is 404 |
| `GET /api/overview` | read | `FleetOverview` — see the `ai-operations` spec |
| `GET /api/incidents/summary?host=&check=&since=1h` | read; containers the caller may not read are skipped | `IncidentSummary` — one of `host` or `check` is required |
| `GET /api/anomalies?host=&since=1h` | read | `[Anomaly]` |
| `GET /api/alert-rules` | read | `[AlertRule]` |
| `POST /api/alert-rules` | act | the created `AlertRule` (201); body `{name, host, metric, op, threshold, for_seconds, severity}` |
| `GET /api/alert-rules/{id}` | read | `AlertRule` |
| `DELETE /api/alert-rules/{id}` | act | 204 |
| `POST /api/billing/webhook/{provider}` | none | 204; hosted mode only, verified by the provider's signature |

#### Scenario: A tail answers before the log follows
- **WHEN** a client calls `POST /api/hosts/{host}/units/{unit}/tail` or the container equivalent
- **THEN** the hub answers 202 with `{"stream_id": "..."}` before any log line has arrived

#### Scenario: The organization endpoint answers in both modes
- **WHEN** `GET /api/organization` is called against a self-hosted hub
- **THEN** it answers plan `free`, `host_limit` 0 and `subscription_status` `"none"`, the same body the
  `get_organization` tool answers, so no tool reads what the API does not

### Requirement: A log endpoint reports the tool's own failure at 200, offline at 503, and a missed deadline at 504

A logs request SHALL answer 200 with `ok` false and `error` set when the tool itself failed on the host; it MUST answer
503 when the host is offline and 504 when the host did not deliver a result inside the command timeout. A host that is
not polling is the usual reason for either.

#### Scenario: A failed tool still answers 200
- **WHEN** a logs command fails on the host itself
- **THEN** the endpoint answers 200 with `{"ok": false, "error": "..."}`, not an error status

#### Scenario: An offline host answers 503 without waiting
- **WHEN** a logs endpoint is called for a host that is not reporting
- **THEN** the hub answers 503 inside the command timeout, never waiting past it

#### Scenario: A host that never answers times out at 504
- **WHEN** a host takes a logs command and never answers within the command timeout
- **THEN** the endpoint answers 504

### Requirement: The releases endpoint answers 503 without a release source

`GET /api/releases` SHALL answer 503 when the service has no release source. `machinator hub` always gives it one, so a
hub answers 500 `internal error` when GitHub does not answer, and logs the cause.

#### Scenario: A service without a release source
- **WHEN** the API is served over a service that was given no release source
- **THEN** `GET /api/releases` answers 503

### Requirement: A refusal shows only its own text, and a failure shows no cause
A route whose request can be refused SHALL answer a refusal of the caller's input with 400, unless the refusal has
a status of its own. Any other error that has no status of its own MUST answer 500 with `{"error": "internal
error"}` and MUST be logged with its cause. A refusal says what is wrong with the request: it MUST NOT carry the
cause of a failure or a token. The contract is the status and these rules. The wording of a refusal is not part of
it and MAY change.

#### Scenario: A refused value
- **WHEN** an alert rule is created with a metric that does not exist
- **THEN** the hub answers 400 with a text that names the metric

#### Scenario: A failure that is not the caller's
- **WHEN** the database fails while a channel is being created
- **THEN** the hub answers 500 `internal error` and logs the cause
