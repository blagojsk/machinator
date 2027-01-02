## MODIFIED Requirements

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

## REMOVED Requirements

### Requirement: deploy_application and rollback_application answer with queued rows, not an outcome

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their tools go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Domain and proxy tools answer with the row or the state, and events say how it went

**Reason**: machinator only monitors; domains and the proxy are refused since 1.0.0 and their tools go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Tunnel tools answer with the tunnel state, and events say how it went

**Reason**: machinator only monitors; tunnels are refused since 1.0.0 and their tools go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Database and backup tools answer before the work is done, and no tool returns a connection URL

**Reason**: machinator only monitors; managed databases are refused since 1.0.0 and their tools go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: No tool defines a task; an AI operator only runs what is already written down

**Reason**: machinator only monitors; tasks are refused since 1.0.0 and their tools go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: No tool approves a runbook run

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their tools go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A tool that answers before the work is done reports progress when asked to

**Reason**: every tool that answered before its work was done is gone.

**Migration**: none. A call that carries a progress token is answered like any other, with no notification.

### Requirement: A progress token binds to one call and never to the work

**Reason**: no tool reports progress any more.

**Migration**: none.
