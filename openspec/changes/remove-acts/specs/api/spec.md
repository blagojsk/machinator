## ADDED Requirements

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

## MODIFIED Requirements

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

## REMOVED Requirements

### Requirement: The route table is the API's contract

**Reason**: the routes that act are gone, and a scenario with them.

**Migration**: "The route table is what the API serves" takes its place.

### Requirement: A deploy answers 202 with queued rows, never an outcome

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The application hook is uniform and outside the allowlist

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: remove the webhook at the forge. Its address answers 404.

### Requirement: A domain's host and redirect_to resolve through Service, and tls defaults to true

**Reason**: machinator only monitors; domains and the proxy are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Domain and proxy endpoints answer immediately, and the outcome is an event

**Reason**: machinator only monitors; domains and the proxy are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The wildcard endpoint reads and writes the host's own setting

**Reason**: machinator only monitors; wildcard domains serve deploys, and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The tunnel endpoint answers a bad account synchronously

**Reason**: machinator only monitors; tunnels are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A database's connection_url is given once, at creation

**Reason**: machinator only monitors; managed databases are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A database, backup, verification and restore all answer before the work is done

**Reason**: machinator only monitors; managed databases are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An application's body carries source_id, base_dir, watch_paths, registry_id and build_host_id

**Reason**: an application can no longer be created or changed.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The GitHub hook mirrors the application hook's contract

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: remove the webhook at GitHub. Its address answers 404.

### Requirement: A command endpoint reports the tool's own failure at 200, offline at 503, and a missed deadline at 504

**Reason**: the log endpoints are the only ones left that ask a host.

**Migration**: "A log endpoint reports the tool's own failure at 200, offline at 503, and a missed deadline at
504" takes its place.

### Requirement: The release and version endpoints answer 400, 404 or 503

**Reason**: the agent's download of a release is gone with the update from the hub.

**Migration**: "The releases endpoint answers 503 without a release source" takes its place.

### Requirement: A refusal shows only its own text, and no answer shows the cause of a failure

**Reason**: no provider is called any more, so there is no outage of one to answer.

**Migration**: "A refusal shows only its own text, and a failure shows no cause" takes its place.
