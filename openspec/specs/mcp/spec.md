# MCP

## Purpose

MCP is the `/mcp` endpoint AI agents talk to: a catalogue of tools thin over `Service`, authenticated and scoped
exactly like the API, that lets an AI operator do anything a person can through the API and nothing more.

## Requirements

### Requirement: /mcp serves MCP over streamable HTTP with the API's own bearer tokens
`/mcp` SHALL serve the Model Context Protocol over streamable HTTP with the same bearer tokens as the API — which
are organization-scoped, so a tool sees one organization's fleet and a host or check outside it is "not found".

#### Scenario: A host outside the token's organization is not found
- **WHEN** a tool call names a host or check that belongs to another organization
- **THEN** the tool answers "not found"

### Requirement: Every call acts on the principal authenticated for that request, and a session belongs to its token

A session outlives the request that opened it, so a call SHALL act on the principal the hub authenticated for the
request that carries it and never on the one the session opened with: a member demoted, or a project grant
revoked, while a session is open SHALL be seen by that session's next call. A request on a session SHALL be
refused when the token it presents is not the token that opened the session, however valid that token is.

#### Scenario: A demotion reaches an open session
- **WHEN** an operator's grant opens a session and calls an act tool, the member is then made a viewer, and the
  same session calls the act tool again
- **THEN** the second call answers the tool error `forbidden: token lacks act scope`

#### Scenario: Another token cannot use the session
- **WHEN** a request on a session carries the secret of a token other than the one that opened it
- **THEN** the request is refused and no tool is called

### Requirement: Scopes are checked per tool at call time, never by hiding a tool

Every token SHALL see the same catalogue: what `tools/list` returns MUST NOT vary by scope, so a read-only token
sees every act tool a token with `act` sees. A tool that acts SHALL check the scope itself, as the first line of
its own handler and before any call to `Service`, and SHALL refuse with the tool error
`forbidden: token lacks act scope` — one message, spelled in one place, since every act tool has exactly this
failure mode and no other.

Checking at call time rather than at catalogue time is what makes the refusal an answer a model can read: a hidden
tool teaches a caller that a capability does not exist, while a refusal that says why teaches it to ask for a
token that has the scope. Checking before `Service` is also what keeps the refusal independent of whether the
host or the unit the call named exists.

#### Scenario: A read-only token sees the whole catalogue
- **WHEN** a token without the `act` scope lists the tools
- **THEN** it is offered the same catalogue an `act` token is offered, act tools included

#### Scenario: An act tool refuses a read-only token and says why
- **WHEN** a token without the `act` scope calls a tool that acts
- **THEN** the call answers the tool error `forbidden: token lacks act scope`
- **AND** the refusal does not depend on whether the host, unit or container it named exists

### Requirement: Tools are thin over Service and mirror the API's JSON
The tools SHALL be thin over `Service` and return structured content that mirrors the API's JSON, `mode` on a
host included — SSH mode added a key, never a tool, because reaching a host differently is not something to ask
for differently.

#### Scenario: SSH mode is a key, not a new tool
- **WHEN** a host is reached over SSH mode rather than the agent
- **THEN** the same tools describe it, distinguished only by the `mode` key in their output, not by a separate
  tool

### Requirement: get_metrics and container_metrics keep a bare array and state their tier in text
`get_metrics` and `container_metrics` SHALL be the one exception to mirroring: their structured output MUST stay
the bare array of samples, and the tier it was read from MUST be stated in the result's text content instead
(e.g. "24 samples, tier 5m"), since a tool's output shape is a contract exactly like the API's.

#### Scenario: A metrics tool states its tier in text, not structured content
- **WHEN** `get_metrics` or `container_metrics` answers
- **THEN** the structured content is the bare array of samples and the text content names the tier it was read
  from, for example "24 samples, tier 5m"

### Requirement: The tool table is MCP's contract
The catalogue SHALL hold exactly 62 tools, and every one of them, its scope and its input SHALL be exactly as
follows:

| Tool | Scope | Input |
|---|---|---|
| `status` | read | — |
| `list_releases` | read | —; newest first, with the running one marked `current` |
| `list_hosts` | read | — |
| `get_host` | read | `host` |
| `get_metrics` | read | `host`, `since` (default `1h`), `step_seconds` (default 60) |
| `mount_usage` | read | `host` |
| `mount_metrics` | read | `host`, `path` (the mount's path, e.g. `/` or `/data`), `since` (default `1h`), `step_seconds` (default 60) |
| `list_processes` | read | `host` |
| `list_listeners` | read | `host` |
| `list_units` | read | `host`, `state` (optional) |
| `unit_logs` | read | `host`, `unit`, `lines` (default 100), `since` (optional), `match` (optional) |
| `list_containers` | read | `host`, `state` (optional) |
| `list_discovered_applications` | read | `host` |
| `container_metrics` | read | `host`, `container`, `since` (default `1h`), `step_seconds` (default 60) |
| `container_logs` | read | `host`, `container`, `lines` (default 100), `since` (optional), `match` (optional); the container's project must be reachable, a container with no project needs every project |
| `list_stacks` | read | `host`; the host's compose stacks, `[]` when it has none |
| `get_stack` | read | `host`, `stack` (the compose project name) |
| `list_events` | read | `host` (optional), `kind` (optional), `since` (default `24h`), `limit` (default 100) |
| `export_events` | read | `since` (optional; no lower bound when omitted), `cursor` (optional; the previous page's `next_cursor`, wins over `since`), `format` (`jsonl` or `csv`, default `jsonl`), `limit` (default 1000, at most 5000); one page of the organization's event log, oldest first — see "export_events answers one bounded page" |
| `list_checks` | read | — |
| `create_check` | act | `name`, `url`, and, all optional, `interval_seconds`, `timeout_seconds`, `expect_status`, `enabled`, `application` (an application id in the token's organization, or `not found`) |
| `delete_check` | act | `id` |
| `check_results` | read | `check` (id or name), `since` (default `24h`) |
| `list_channels` | read | — |
| `create_channel` | act | `name`, `kind`, `config` (optional), `enabled` (optional); the stored channel answers redacted |
| `delete_channel` | act | `id`; every alert route on it goes with it |
| `test_channel` | act | `channel` (id or name) |
| `list_routes` | read | —; the alert routes, never the channels' own secrets |
| `create_route` | act | `channel_id`, `min_severity`, `kind` (optional), `host_id` (optional) |
| `delete_route` | act | `id` |
| `list_status_pages` | read | — |
| `create_status_page` | act | `slug`, `title`, `description` (optional), `checks` (optional; check ids in the order the page shows them), `enabled` (optional; default true) |
| `update_status_page` | act | `id`, `slug`, `title`, `description` (optional), `checks` (optional), `enabled` (optional; default true); replaces it whole |
| `delete_status_page` | act | `id` |
| `list_projects` | read | —; each project with its environments and tags |
| `get_project` | read | `project` |
| `delete_project` | act | `project`; its environments, applications, tags and variables go with it |
| `list_project_members` | read | `project` (optional); the grants of one project or of all, each with its member's email and role |
| `grant_project_access` | act | `project`, `user` (an email or a user id), `role` (`admin`, `operator` or `viewer`); needs a reach of every project |
| `revoke_project_access` | act | `project`, `user`; needs a reach of every project |
| `list_environments` | read | `project` |
| `get_environment` | read | `project`, `environment` |
| `delete_environment` | act | `project`, `environment` |
| `list_applications` | read | `project` (optional), `environment` (optional), `host` (optional) |
| `get_application` | read | `project`, `environment`, `application` |
| `delete_application` | act | `project`, `environment`, `application` |
| `list_tags` | read | `tag` (optional), `kind` (optional), `target` (optional) |
| `set_tag` | act | `kind`, `id`, `tag`; the same answer whether or not it was already there |
| `remove_tag` | act | `kind`, `id`, `tag` |
| `get_organization` | read | — |
| `fleet_overview` | read | — |
| `incident_summary` | read | `host` or `check` (one required), `since` (default `1h`); containers the caller may not read are skipped |
| `anomalies` | read | `host` (optional), `since` (default `1h`) |
| `list_alert_rules` | read | — |
| `get_alert_rule` | read | `id` |
| `create_alert_rule` | act | `name`, `host` (optional), `metric`, `op`, `threshold`, `for_seconds` (default 0), `severity` |
| `delete_alert_rule` | act | `id` |
| `list_alerts` | read | —; the open alerts, oldest first |
| `close_alert` | act | `id`; refused while the alert's problem is still there |
| `list_snoozes` | read | — |
| `add_snooze` | act | `level` (`org`, `host` or `subject`), `host` (id or name, for `host` and `subject` except a check), `subject` (for `subject`), `mode` (`snooze` or `unsnooze`, default `snooze`), `until` (RFC 3339) or `for` (a Go duration), `reason`, `min_severity` |
| `remove_snooze` | act | `id` |

Each tool declares exactly one scope, `read` or `act`, in the table above, and calling it requires the token to
hold that scope.

#### Scenario: An act tool needs the act scope
- **WHEN** a token without the `act` scope calls a tool the table marks `act`, such as `create_check` or
  `delete_project`
- **THEN** the call is refused for lacking that scope

#### Scenario: The scope a tool declares is the scope its route declares
- **WHEN** a tool's scope in the table above is compared with the door of the route it mirrors in the `api`
  spec
- **THEN** the two are the same

### Requirement: get_organization answers with the organization's own state in both modes
`get_organization` SHALL answer with the organization the token acts in: `id`, `name`, `plan_id`, `host_limit`,
`hosts_used`, `subscription_status` and `disabled`. It MUST be present in **both** modes, so a client's
catalogue never tells it which mode the hub was started in; a self-hosted hub MUST answer `free`, a host limit
of 0 (unlimited, because nothing enforces one there) and `"none"` for a subscription that does not exist.

#### Scenario: A self-hosted hub answers an unlimited, planless organization
- **WHEN** `get_organization` is called against a self-hosted hub
- **THEN** it answers plan `free`, `host_limit` 0, and `subscription_status` `"none"`

### Requirement: There is no streaming tool, and there is not going to be one
MCP's own tool call SHALL be one request and one answer, and a tail is neither: an AI operator reads `unit_logs`
or `container_logs` for a snapshot, and reaches for the API's `POST …/tail` and `GET /api/streams/{id}` when it
genuinely wants to watch one arrive. The command kinds `stream_unit_logs` and `stream_container_logs`
therefore have no tool.

#### Scenario: Watching a log requires the API, not a tool
- **WHEN** an AI operator wants to watch a log arrive rather than read a snapshot
- **THEN** no MCP tool provides that; it reaches the API's `POST …/tail` and `GET /api/streams/{id}` instead

### Requirement: No tool reaches sealed configuration
No tool SHALL reach a value sealed under the secrets key, one that an earlier release stored for a removed feature
included, and this MUST NOT be an oversight.

#### Scenario: No tool call can retrieve a private key, webhook secret, registry password or account token
- **WHEN** the tool catalogue is searched for a way to read a git source's private key, a source's webhook
  secret, a registry's password, or a tunnel credential's account token
- **THEN** no such tool exists

### Requirement: No tool creates an invitation
No tool SHALL create, list or revoke an invitation, and no API route SHALL either: a member can do what no token
may, resetting a second factor among it, so a token that could invite an address it controls would hold that too.
An invitation is created by a person on `/settings/members` or by `machinator user invite`; `grant_project_access`
only widens what an existing member reaches.

#### Scenario: A client cannot invite
- **WHEN** a client looks for a tool that invites an address
- **THEN** none exists, and the organization's owner or an admin invites on the members page

### Requirement: Client configuration uses the same bearer token as the API
Once a token exists, a client SHALL be configured with that bearer token against `/mcp`:

```bash
claude mcp add --transport http machinator https://hub.example.com/mcp --header "Authorization: Bearer <token>"
```

Codex CLI MUST take the same URL and header under `[mcp_servers.machinator]` in `~/.codex/config.toml`;
Antigravity CLI under `serverUrl` and `headers` in `.agents/mcp_config.json`.

A client that cannot be handed a token SHALL have a second way in and no third: it points at `/mcp`, reads the
challenge on the 401, discovers the authorization server, registers itself, sends a person to consent, and
exchanges a code for a token of exactly the kind above. See the `mcp-oauth` spec. Both ways SHALL arrive at
the same place — an organization-scoped token carrying `read`, `act` or both — so nothing downstream of
authentication knows which way a caller came, and the tool catalogue, the scope checks and the `action` events
are the same either way.

#### Scenario: The same token configures every client
- **WHEN** an operator configures Claude Code, Codex CLI or Antigravity CLI against `/mcp`
- **THEN** each uses the same bearer token, carried as an `Authorization: Bearer <token>` header (or its
  client's equivalent field), against the same `/mcp` URL

#### Scenario: A client that was handed no token discovers how to get one
- **WHEN** a client reaches `/mcp` with no credential and the hub has a public URL configured
- **THEN** the 401 names where its protected resource metadata lives, and the client follows it to the
  authorization server rather than being told only that it is unauthorized

#### Scenario: A tool call is checked the same way however its token was issued
- **WHEN** a tool is called with a token a person consented to and with one `machinator token create` printed
- **THEN** the catalogue is the same, the scope check is the same check, and the `action` event has the same
  form, its actor the token's name
- **AND** the two differ only in what the `mcp-oauth` spec bounds: the projects the consented token reaches
  and whether it still carries `act`, both read from the member who gave it

### Requirement: No tool and no API route manages a person's second factor

No tool and no `/api/*` route SHALL enrol, disable, replace or reset a person's second factor, read whether a
person has one, or make recovery codes, and this MUST NOT be an oversight. A second factor is how a person
proves who they are to the dashboard; a token is not a person and is not asked for one. Resetting one is a
person's judgement that another person is who they say they are, and a token that could do it would put every
`act` token one password away from that person's account. The dashboard's `/settings/security` and
`machinator user reset-two-factor` are the only doors. The tool count SHALL stay as the catalogue requirement
states it.

#### Scenario: No tool resets a second factor
- **WHEN** the tool catalogue is searched for a way to reset, disable or read a person's second factor
- **THEN** no such tool exists

#### Scenario: A token is refused by the service
- **WHEN** a principal that is a token, whatever its scopes, reaches the service's reset
- **THEN** the service refuses it

### Requirement: Snooze tools

`list_snoozes`, `add_snooze` and `remove_snooze` SHALL be rows of the tool table, counted in the number that
introduces it, with the scope and the input the table gives them.

Each SHALL call the same `Service` method as its API route and return the same `Snooze`, `held` included, with
`held` `[]` when the snooze holds nothing; `remove_snooze` returns the removed `Snooze`. A snooze of another
organization SHALL answer not found.

#### Scenario: A host snooze by name
- **WHEN** `add_snooze` is called with `level` `host`, `host` `web-1` and `for` `2h`
- **THEN** a host snooze for that host until two hours from now is stored and returned

#### Scenario: An AI operator reads what is held
- **WHEN** `list_snoozes` is called while a host snooze holds an open `unit_failed` alert
- **THEN** that snooze's `held` lists the alert's `kind`, `host_id`, `subject`, `severity` and `opened_at`

### Requirement: Every API route family an API token may call has a tool, and the exceptions are named here

Every route family in the `api` spec's route table whose door is `read` or `act` SHALL have a tool in the
table below, carrying that route's own scope. A route added to the API SHALL therefore arrive with its tool,
or with its name added to the exceptions below and the reason it is one.

The exceptions SHALL be exactly these, and each of them SHALL be a decision already written down:

| Not mirrored | Why |
|---|---|
| `POST …/units/{unit}/tail`, `POST …/containers/{container}/tail`, `GET /api/streams/{id}` | A tool call is one request and one answer; see "There is no streaming tool, and there is not going to be one" |
| `POST /api/agent/*`, `GET /api/agent/*` | A host token's door, which an API token cannot open at all; see the `api` spec |
| `POST /api/billing/webhook/{provider}` | No bearer at all: it is verified by its own signature and called by a provider, never by a client |
| `GET /version`, `GET /api/openapi.json` | A client reads both over plain HTTP; a tool that answered the document describing the tools would be a mirror facing a mirror |

A later route may also go without a tool when a tool that exists already reaches what it carries; its row SHALL then
say which tool.

#### Scenario: A route family with a door of read or act has a tool
- **WHEN** the `api` spec's route table is compared with the tool table below
- **THEN** every route family whose door is `read` or `act` has a tool carrying that route's own scope, or
  appears in the exception table above with its reason

#### Scenario: A new route arrives with a tool or with a reason
- **WHEN** a change adds a route an API token may call
- **THEN** it adds the tool that mirrors it, or adds the route to the exception table with the reason it is
  not mirrored

### Requirement: The tool count is stated in the tool table's own heading and recounted on every change

The total number of tools SHALL be stated in one place only — the sentence introducing the tool table — and
SHALL be recounted by the inventory test in `internal/hub/mcp` and by `internal/e2e` against the tools the
code registers. A change that adds or removes a tool SHALL therefore modify the tool table requirement and
restate that number, and no other requirement SHALL assert a total.

The count was previously a requirement of its own, with a breakdown by category in its prose. That breakdown
went stale the moment a category grew, and a change that added a tool falsified a scenario it had no reason
to be reading. Keeping the number beside the rows it counts is what makes adding a tool one edit instead of
two, and the recount is what makes the number evidence rather than a claim.

#### Scenario: A recount matches the number in the table's heading
- **WHEN** the tools registered in `internal/hub/mcp` are counted
- **THEN** the count is the number stated in the tool table's own heading

#### Scenario: A change that adds a tool restates the count
- **WHEN** a change adds a tool to the catalogue
- **THEN** it modifies the tool table requirement, adds the row, and restates the number in its heading

### Requirement: export_events answers one bounded page of the export

`export_events` SHALL answer one page of the organization's event log and never the whole of it: a tool call
is one request and one answer held in memory on both sides, where `GET /api/events/export` is a stream. It
SHALL read at most `limit` events — 1000 when omitted, 5000 at most, a larger value refused with the tool
error `limit must be between 1 and 5000` — oldest first, in the store's own order of `at` then `id`, through the
same `Service` method the route streams from, and SHALL stop reading the store when the page is full.

Its structured content SHALL be `{format, count, truncated, next_cursor, body}`: `format` as asked, `count` the
events in the page, `body` the page exactly as the route would have written it (one JSON document per line for
`jsonl`; the header row and one row per event for `csv`), `truncated` whether the store held more, and
`next_cursor` an opaque string naming the last event in the page, its `at` and its `id`, when `truncated` is
`true` and empty otherwise. The input `cursor` is that string: the page it asks for SHALL hold the events whose
`(at, id)` is greater than the cursor's, so no event is answered twice and a run of events sharing one instant is
read through however small `limit` is. A `cursor` takes precedence over `since`, which SHALL then be ignored. A
`cursor` this tool did not issue SHALL be refused with the tool error `cursor is not valid`.

`since` SHALL keep the route's own meaning, inclusive, and empty is no lower bound; it names where the first page
starts and `cursor` carries every page after it. A `format` other than `jsonl` or `csv` SHALL be refused with the
tool error `format must be jsonl or csv`.

#### Scenario: An export larger than a page says so
- **WHEN** `export_events` is called with `limit` 1000 against an organization holding 1500 events
- **THEN** it answers the oldest 1000 with `truncated` `true` and `next_cursor` naming the last of them
- **AND** a second call with that `cursor` answers the remaining 500 with `truncated` `false`

#### Scenario: Events sharing one instant are read through a page of one
- **WHEN** `export_events` is called with `limit` 1 against three events that share one `at`, and then again
  with each `next_cursor` it returns
- **THEN** three calls answer one event each, in `id` order, the first two with `truncated` `true`
- **AND** the third answers `truncated` `false` with an empty `next_cursor`, and no event is answered twice

#### Scenario: A cursor wins over since
- **WHEN** `export_events` is called with both a `cursor` and a `since` earlier than it
- **THEN** the page starts after the cursor's event and `since` has no effect

#### Scenario: An empty export is still a document
- **WHEN** `export_events` is called with `format` `csv` and the organization has no events in the window
- **THEN** `count` is 0, `truncated` is `false` and `body` is the header row alone

### Requirement: Three resources serve the fleet as documents a client can subscribe to

The system SHALL serve exactly these resources, and each SHALL answer `application/json` mirroring the API's
own JSON for the same read:

| URI | Scope | Content |
|---|---|---|
| `machinator://fleet` | read | the `FleetOverview` `fleet_overview` answers — see the `ai-operations` spec |
| `machinator://hosts/{host}` | read | one `Host` as `get_host` answers it, `mode` included; a resource template, `{host}` an id or a name |
| `machinator://events` | read | the organization's recent events, the same rows `list_events` answers with its own defaults |

`machinator://hosts/{host}` SHALL be registered as a resource template, `Server.AddResourceTemplate`, and the
other two as plain resources, `Server.AddResource`. A resource SHALL read through `Service` on behalf of the
request's own principal, so the organization comes from the token and never from the URI: a host in another
organization SHALL be not found, exactly as `get_host` answers it, and its existence SHALL NOT be disclosed.

Reading a resource SHALL require the `read` scope, checked in the handler before any call to `Service`, and
SHALL be refused with the error `forbidden: token lacks read scope` — one message, spelled in one place,
mirroring the act tools' own refusal. Subscribing SHALL require the same scope and be refused the same way.
A URI that is none of the three, or a host that is not found, SHALL be answered with the protocol's own
resource-not-found error, for a read and for a subscription alike.

A resource SHALL add nothing a tool does not already answer. Three documents exist rather than one per tool
because a document is the thing a client subscribes to; a fourth is added only when something would subscribe
to it.

#### Scenario: A client reads the fleet overview as a resource
- **WHEN** a client reads `machinator://fleet`
- **THEN** the hub answers the same `FleetOverview` JSON `fleet_overview` answers, for the token's own
  organization

#### Scenario: A host in another organization is not found
- **WHEN** a client reads `machinator://hosts/{host}` naming a host in another organization
- **THEN** the read answers not found, and says nothing that distinguishes it from a host that never existed

#### Scenario: A token without the read scope is refused
- **WHEN** a token without the `read` scope reads any resource
- **THEN** the read answers `forbidden: token lacks read scope`, before `Service` is reached

### Requirement: A subscribed client is told when a resource changes, from the subscriber broker

The system SHALL accept `resources/subscribe` and `resources/unsubscribe` — `ServerOptions.SubscribeHandler`
and `UnsubscribeHandler` — and SHALL send `notifications/resources/updated` through `Server.ResourceUpdated`
when the document behind a subscribed URI changes.

What counts as a change SHALL be read from the subscriber broker and from nothing else: `Subscribe(orgID)`
already hands out every event and sample notice in one organization, and this endpoint SHALL be one more
consumer of it. An event or sample notice naming a host SHALL update `machinator://hosts/{host}` and
`machinator://fleet`; an event SHALL update `machinator://events`. See the `hub` spec.

Because the SDK asks for an `mcp.Server` on every request and keeps one per session, and
`Server.ResourceUpdated` reaches only the sessions that server holds, the system SHALL keep a registry of
subscribed sessions per organization in `internal/hub/mcp` and SHALL fan a change out to each of them. A
session SHALL enter the registry when it first subscribes and SHALL leave it when it unsubscribes from its
last URI or when it ends; a server that nobody subscribed through is never in it, so a request that only calls
a tool leaves nothing behind. This is machinery, not contract: no client can observe it, and it exists
because the SDK's subscription state lives on the server object.

A subscription SHALL be to a URI as the client spelled it. `machinator://hosts/{host}` SHALL be resolved
through `Service` when the subscription is made, so a host subscribed to by name and by id is two
subscriptions to one host and each is notified under its own URI. One session SHALL hold at most 32
subscriptions; the next is refused with the error `too many subscriptions: at most 32 per session`.

A sample notice arrives for every host every ten seconds, so notifications SHALL be coalesced: one session
SHALL be sent at most one `notifications/resources/updated` per URI in any 5 seconds, and a change that
arrives inside that interval SHALL be sent when it ends rather than dropped, so the last change to a document
is always announced.

Fan-out SHALL carry the subscriber broker's own limits, which SHALL NOT be worked around here: it is per
organization, in this one process's memory, so a client connected to a second hub process behind a load
balancer is told only what that process published; and a subscriber whose buffer is full SHALL be dropped from
that one push rather than waited for. A notification is a hint to re-read, never the data itself, which is
what makes a dropped push cost a client nothing but a stale document until the next one.

#### Scenario: A subscribed client is told a host changed
- **WHEN** a client subscribed to `machinator://hosts/{host}` and the hub records an event naming that host
- **THEN** the hub sends `notifications/resources/updated` for that URI
- **AND** it sends one for `machinator://fleet` as well

#### Scenario: An unsubscribed client is told nothing
- **WHEN** a client unsubscribes from a URI and the document behind it changes afterwards
- **THEN** no notification is sent to that client

#### Scenario: A burst of changes is one notification
- **WHEN** a subscribed host reports three times and raises two events inside 5 seconds
- **THEN** the client is sent one notification for that URI at once and one more when the 5 seconds end

#### Scenario: A request that subscribes to nothing leaves nothing behind
- **WHEN** a thousand tool calls are made and their sessions end, none of them subscribing
- **THEN** the registry of subscribed sessions is empty

#### Scenario: A notification carries no data
- **WHEN** a subscribed client is notified that a resource changed
- **THEN** the notification names the URI and carries none of the document, which the client re-reads

### Requirement: The catalogue is tools and resources; no prompt is served

The system SHALL serve no prompt, and SHALL NOT advertise the prompts capability. A prompt is a server-authored
plan a client runs, and nothing would record who ran it.

#### Scenario: A client asks for the prompt list
- **WHEN** a client lists prompts against `/mcp`
- **THEN** no prompt is offered, and the prompts capability is not advertised

### Requirement: A tool shows a refusal and never the cause of a failure
A refusal, as the `api` spec defines it, and any other error meant for the caller SHALL be a tool error carrying its
text. Any other failure SHALL be a protocol error that says `internal error`, and MUST be logged with its cause.

#### Scenario: A refused value
- **WHEN** `create_channel` names a kind that does not exist
- **THEN** the tool answers a tool error that names the kind

#### Scenario: A failing store
- **WHEN** the database fails while a tool is writing
- **THEN** the call fails with `internal error` and the hub logs the cause

### Requirement: Alert tools

`list_alerts` and `close_alert` SHALL be rows of the tool table, counted in the number that introduces it. Each SHALL
call the same `Service` method as its API route and return the same `Alert`, `list_alerts` answering `[]` when none is
open. `close_alert` SHALL answer a refusal with its own text as the tool error, and an alert of another organization as
not found.

#### Scenario: An AI operator closes an alert that has nothing left to be about
- **WHEN** `close_alert` is called with the `id` of a `container_exited` alert whose container is gone
- **THEN** the alert is resolved and returned with its `resolved_at`

#### Scenario: The problem is still there
- **WHEN** `close_alert` is called for a `host_offline` alert whose host is still offline
- **THEN** the tool error starts with `the problem is still there` and the alert stays open
