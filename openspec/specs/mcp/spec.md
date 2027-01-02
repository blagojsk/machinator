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
The catalogue SHALL hold exactly 155 tools, and every one of them, its scope and its input SHALL be exactly as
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
| `restart_unit` | act | `host`, `unit` |
| `start_unit` | act | `host`, `unit` |
| `stop_unit` | act | `host`, `unit` |
| `enable_unit` | act | `host`, `unit` |
| `disable_unit` | act | `host`, `unit` |
| `list_containers` | read | `host`, `state` (optional) |
| `list_discovered_applications` | read | `host` |
| `container_metrics` | read | `host`, `container`, `since` (default `1h`), `step_seconds` (default 60) |
| `container_logs` | read | `host`, `container`, `lines` (default 100), `since` (optional), `match` (optional); the container's project must be reachable, a container with no project needs every project |
| `restart_container` | act | `host`, `container` |
| `start_container` | act | `host`, `container` |
| `stop_container` | act | `host`, `container` |
| `list_stacks` | read | `host`; the host's compose stacks, `[]` when it has none |
| `get_stack` | read | `host`, `stack` (the compose project name) |
| `start_stack` | act | `host`, `stack` |
| `stop_stack` | act | `host`, `stack`; removes nothing, but a cleanup schedule's prune takes a stopped stack's containers |
| `restart_stack` | act | `host`, `stack` |
| `list_engines` | read | `host` (optional); each engine target with its latest sample, never a URL |
| `engine_metrics` | read | `host`, `engine`, `since` (default `1h`), `step_seconds` (default 60) |
| `set_engine` | act | `host`, `kind`, `name`, and for `postgresql` exactly one of `database` and `url`, for `nginx` no `database` and an optional `url`; an upsert by name |
| `remove_engine` | act | `host`, `engine` |
| `update_agent` | act | `host`, `version` |
| `get_proxy` | read | `host`; whether the hub drives a proxy there, its ACME email, and the routes it is serving |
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
| `list_cleanup` | read | `host` |
| `create_cleanup_schedule` | act | `host`, `kinds` (any of `images`, `containers`, `volumes`, `build-cache`), `every_hours`, `when_disk_over` (optional), `enabled` (optional) |
| `delete_cleanup_schedule` | act | `host`, `id` |
| `run_cleanup` | act | `host`, `kinds` (`["all"]`, or any of `images`, `containers`, `volumes`, `build-cache`) |
| `list_projects` | read | —; each project with its environments and tags |
| `get_project` | read | `project` |
| `create_project` | act | `name`, `description` (optional); needs a reach of every project |
| `update_project` | act | `project`, `name`, `description` (optional) |
| `delete_project` | act | `project`; its environments, applications, tags and variables go with it |
| `list_project_members` | read | `project` (optional); the grants of one project or of all, each with its member's email and role |
| `grant_project_access` | act | `project`, `user` (an email or a user id), `role` (`admin`, `operator` or `viewer`); needs a reach of every project |
| `revoke_project_access` | act | `project`, `user`; needs a reach of every project |
| `list_environments` | read | `project` |
| `get_environment` | read | `project`, `environment` |
| `create_environment` | act | `project`, `name` |
| `update_environment` | act | `project`, `environment`, `name` |
| `delete_environment` | act | `project`, `environment` |
| `list_applications` | read | `project` (optional), `environment` (optional), `host` (optional) |
| `get_application` | read | `project`, `environment`, `application` |
| `create_application` | act | `project`, `environment`, `name`, `kind`, and, all optional, `source_ref`, `source_url`, `source_path`, `source_id`, `base_dir`, `watch_paths`, `dockerfile`, `context`, `build_dir`, `builder`, `registry`, `build_host`, `hosts` |
| `update_application` | act | `project`, `environment`, `application`, and `create_application`'s own fields; replaces it whole |
| `delete_application` | act | `project`, `environment`, `application` |
| `get_application_settings` | read | `project`, `environment`, `application` |
| `set_application_settings` | act | `project`, `environment`, `application`, `settings`; replaces them whole |
| `list_application_tasks` | read | `project`, `environment`, `application`; every task's argv included |
| `run_application_task` | act | `project`, `environment`, `application`, `task` (id or name) |
| `list_variables` | read | `scope` (optional), `id` (optional); every secret's value `<secret>` |
| `set_variable` | act | `scope`, `id` (optional), `name`, `value`, `secret` (optional), `build_time` (optional) |
| `delete_variable` | act | `id` |
| `import_variables` | act | `scope`, `id` (optional), `content` (the `.env` file itself), `secret` (optional), `build_time` (optional) |
| `resolved_variables` | act | `project`, `environment`, `application`; the four scopes merged, every secret's value redacted |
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
| `list_git_sources` | read | — |
| `get_git_source` | read | `source` (id or name); the public key and never the private material |
| `create_git_source` | act | `name`, `kind`, and for `github_app` `app_id`, `installation_id`, `private_key`, `webhook_secret` |
| `delete_git_source` | act | `source` (id or name); refused while an application still clones with it |
| `list_registries` | read | —; the server and the username, never the password |
| `create_registry` | act | `name`, `server`, `username`, `password` |
| `delete_registry` | act | `registry` (id or name); refused while an application still reaches an image with it |
| `deploy_application` | act | `project`, `environment`, `application`, `ref` (optional) |
| `rollback_application` | act | `project`, `environment`, `application`, `to` (optional) |
| `list_deployments` | read | `project`, `environment`, `application`, `limit` (default 100) |
| `get_deployment` | read | `deployment`; the build log included |
| `list_domains` | read | `project`, `environment`, `application`; each row carries `instant` |
| `set_domain` | act | `project`, `environment`, `application`, `domain`, `host`, `service` (optional), `port` (optional for a redirect), `primary` (optional), `redirect_to` (optional), `tls` (optional, default true) |
| `remove_domain` | act | `project`, `environment`, `application`, `domain` (id or the domain itself) |
| `enable_proxy` | act | `host`, `enabled` (optional, default true), `email` (optional), `wildcard` (optional: sets or clears the host's wildcard domain; omit to leave it as it is) |
| `list_tunnels` | read | —; the organization's tunnel credentials and every host attached to one, never a token or a key |
| `create_tunnel_credential` | act | `provider`, `name`, `account_id`, `zone_id`, `token`; a relay's key is generated by attaching it instead |
| `delete_tunnel_credential` | act | `credential` (id or name); refused while a host is still reached through it |
| `attach_tunnel` | act | `host`, and exactly one of `credential` (a cloudflare credential) and `relay` (another host) |
| `detach_tunnel` | act | `host` |
| `list_databases` | read | `project` (optional), `environment` (optional) |
| `get_database` | read | `project`, `environment`, `database`; `connection_url` always empty, and there is no `reveal` |
| `create_database` | act | `project`, `environment`, `name`, `engine` (`postgresql`, `mysql`, `mariadb` or `redis`), `host`, `version` (optional), `public_port` (optional) |
| `delete_database` | act | `project`, `environment`, `database`; the hub's record only — the container and the volume stay |
| `destroy_database` | act | `project`, `environment`, `database`; removes the container and the volume from the host, then the record; cannot be undone, and backup objects in the bucket stay |
| `list_backups` | read | `project`, `environment`, `database`, `limit` (default 100) |
| `backup_database` | act | `project`, `environment`, `database`, `target` (optional) |
| `get_backup_schedule` | read | `project`, `environment`, `database` |
| `set_backup_schedule` | act | `project`, `environment`, `database`, `every_hours`, `keep`, `target`, `at_minute` (optional); a database has one, so this replaces it |
| `delete_backup_schedule` | act | `project`, `environment`, `database` |
| `verify_backup` | act | `backup` |
| `restore_backup` | act | `backup` |
| `list_storage_targets` | read | —; never a secret access key |
| `create_storage_target` | act | `name`, `endpoint`, `bucket`, `access_key_id`, `secret_access_key`, `region` (optional), `path_style` (optional); the secret is written and never read back |
| `delete_storage_target` | act | `target` (id or name); refused while a backup or a schedule still names it |
| `list_cloud_credentials` | read | —; never a token |
| `create_cloud_credential` | act | `provider`, `name`, `token` |
| `delete_cloud_credential` | act | `credential` (id or name) |
| `cloud_credential_options` | read | `credential` (id or name); the regions, sizes and images that credential's own provider will accept |
| `list_cloud_servers` | read | —; deleted servers included |
| `get_cloud_server` | read | `server` (id or name) |
| `provision_server` | act | `credential`, `name`, `region`, `size`, `image`, `project` (optional), `environment` (optional; needs `project`) |
| `reboot_server` | act | `server` (id or name) |
| `delete_server` | act | `server` (id or name) |
| `list_previews` | read | `project` (optional), `environment` (optional), `application` (optional); each filter needs the one before it |
| `get_preview_settings` | read | `project`, `environment`, `application` |
| `set_preview_settings` | act | `project`, `environment`, `application`, and, all optional, `enabled`, `host`, `max_count`, `max_age_days`, `cpus`, `memory`; an owner or an admin reaching every project |
| `create_preview` | act | `project`, `environment`, `application`, and one of `pull_request` and `branch` with `label`; queues the deploy |
| `remove_preview` | act | `preview` (id); a preview already removing is not an error |
| `list_runbooks` | read | —; every runbook with its steps |
| `get_runbook` | read | `runbook` (id or name) |
| `update_runbook` | act | `runbook` (id or name), `name`, `description` (optional), `steps`; replaces it whole, and is refused while a run of it is outstanding |
| `delete_runbook` | act | `runbook` (id or name); its runs go with it, and it is refused while one of them is outstanding |
| `list_runbook_runs` | read | `runbook` (optional), `limit` (default 100); newest first |
| `get_runbook_run` | read | `run`; each executed step's own output included |
| `create_runbook` | act | `name`, `description` (optional), `steps` |
| `start_runbook` | act | `runbook` (id or name); answers with a run, usually waiting for a person |
| `list_alerts` | read | —; the open alerts, oldest first |
| `close_alert` | act | `id`; refused while the alert's problem is still there |
| `list_snoozes` | read | — |
| `add_snooze` | act | `level` (`org`, `host` or `subject`), `host` (id or name, for `host` and `subject` except a check), `subject` (for `subject`), `mode` (`snooze` or `unsnooze`, default `snooze`), `until` (RFC 3339) or `for` (a Go duration), `reason`, `min_severity` |
| `remove_snooze` | act | `id` |

Each tool declares exactly one scope, `read` or `act`, in the table above, and calling it requires the token to
hold that scope.

The six lifecycle rows are the ones the change `unit-and-container-lifecycle` ships, which this change is
written after; the three snooze rows moved here from the "Snooze tools" requirement, so that the number in the
sentence above counts every tool the code registers.

`get_cloud_server` is named for the `cloud` family it lists beside — `list_cloud_servers`,
`list_cloud_credentials`, `cloud_credential_options` — and not for `delete_server`, which is already spelled
that way and is a name, not a key, so it is not renamed here.

#### Scenario: An act tool needs the act scope
- **WHEN** a token without the `act` scope calls a tool the table marks `act`, such as `restart_unit` or
  `deploy_application`
- **THEN** the call is refused for lacking that scope

#### Scenario: The scope a tool declares is the scope its route declares
- **WHEN** a tool's scope in the table above is compared with the door of the route it mirrors in the `api`
  spec
- **THEN** the two are the same, `resolved_variables` included, which is `act` because the route is

### Requirement: get_organization answers with the organization's own state in both modes
`get_organization` SHALL answer with the organization the token acts in: `id`, `name`, `plan_id`, `host_limit`,
`hosts_used`, `subscription_status` and `disabled`. It MUST be present in **both** modes, so a client's
catalogue never tells it which mode the hub was started in; a self-hosted hub MUST answer `free`, a host limit
of 0 (unlimited, because nothing enforces one there) and `"none"` for a subscription that does not exist.

#### Scenario: A self-hosted hub answers an unlimited, planless organization
- **WHEN** `get_organization` is called against a self-hosted hub
- **THEN** it answers plan `free`, `host_limit` 0, and `subscription_status` `"none"`

### Requirement: deploy_application and rollback_application answer with queued rows, not an outcome
`deploy_application` and `rollback_application` SHALL answer with the queued rows and not with an outcome — the
work takes minutes and no tool call waits on a host — so a model MUST read `get_deployment` to find out how it
went.

A call that carries a progress token SHALL be the one exception, and it changes nothing for a call that does
not: the call SHALL then stay open for at most 10 minutes, send `notifications/progress` as the queued
rows move, and answer with the rows as they finally stand, or as they stand when the 10 minutes end. The
default — no token, queued rows, `get_deployment` afterwards — SHALL remain what every call made today does,
and SHALL remain what a model reads in the tool's own description.

#### Scenario: A deploy tool call answers before the deploy runs
- **WHEN** `deploy_application` is called
- **THEN** it answers with the queued `Deployment` rows, and a model reads `get_deployment` afterward to learn
  how the deploy went

#### Scenario: A deploy tool call with a progress token answers with the finished rows
- **WHEN** `deploy_application` is called with a progress token and every queued row reaches a terminal state
  inside the call's window
- **THEN** it answers with those rows in their terminal state, having sent a progress notification per state
  change

### Requirement: Domain and proxy tools answer with the row or the state, and events say how it went
`set_domain`, `remove_domain` and `enable_proxy` SHALL be the same shape: they answer with the row or the state,
and `list_events` is where `proxy_configured` and `proxy_failed` say how the host got on. See the `proxy` spec.

#### Scenario: enable_proxy answers immediately, and the event log carries the outcome
- **WHEN** `enable_proxy` is called
- **THEN** it answers with the current proxy state immediately, and a `proxy_configured` or `proxy_failed` event
  later reports how the host took it

### Requirement: Tunnel tools answer with the tunnel state, and events say how it went
`attach_tunnel` and `detach_tunnel` SHALL answer with the tunnel state and leave `tunnel_configured` and
`tunnel_failed` to say how the host took it. See the `tunnels` spec.

#### Scenario: attach_tunnel answers immediately, and the event log carries the outcome
- **WHEN** `attach_tunnel` is called
- **THEN** it answers with the current tunnel state immediately, and a `tunnel_configured` or `tunnel_failed`
  event later reports how the host took it

### Requirement: Database and backup tools answer before the work is done, and no tool returns a connection URL
`create_database`, `backup_database`, `verify_backup` and `restore_backup` SHALL answer the same asynchronous
way, and `list_databases` and `list_backups` are where those outcomes are read. **No tool SHALL return a
connection URL.** It is the database's password, and the one read that hands it back is an endpoint a person
reaches with `mach db show --reveal`.

`create_database`, `backup_database` and `restore_backup` SHALL report progress when the call carried a progress
token, under the same rule as a deploy: the call stays open for at most 10 minutes and answers with the row as
it finally stands. `restore_backup` answers the backup it restored from, which a restore does not change; its
one notification is where the outcome is, and a notification the broker dropped is found by the re-read, which
asks the hub for the outcome this restore left in the event log since it was queued, so an earlier restore's
outcome is never taken for it, and a read that fails leaves the call waiting. A work notice for a restore SHALL
carry the time its restore was accepted: the backup id is shared by every restore of it, so the call ends on a
notice's state only when that time is its own, and any other notice only wakes the call to read the outcome its own
restore left in the event log. `verify_backup` SHALL NOT, because
its own outcome is one state change and a notification saying so would arrive with the answer. A connection URL
SHALL NOT appear in a progress notification any more than in an answer.

#### Scenario: create_database never returns a connection URL
- **WHEN** `create_database` is called
- **THEN** the answer never includes a connection URL, unlike the API's own create-database endpoint

#### Scenario: A backup outcome is read from list_backups, not from the call that started it
- **WHEN** `backup_database` is called
- **THEN** it answers before the backup finishes, and its outcome is read afterward from `list_backups`

#### Scenario: A dropped restore notice does not hold the call
- **WHEN** `restore_backup` is called with a progress token and the broker drops the restore's work notice
- **THEN** the next 15-second re-read finds the restore's outcome, recorded since it was queued, sends the one
  notification and answers the backup, without waiting out the 10 minutes

#### Scenario: Another restore's notice does not end a restore's call
- **WHEN** `restore_backup` is called with a progress token and a notice for an earlier restore of the same backup
  arrives while this restore is still running
- **THEN** the call SHALL stay open and send nothing, and SHALL end only when its own restore's outcome is found

#### Scenario: A restore's own notice ends its call when the end event could not be written
- **WHEN** `restore_backup` is called with a progress token and the restore ends but the store refuses its end event
- **THEN** the restore's own notice, carrying its acceptance time, SHALL end the call with the notice's outcome
  without waiting out the 10 minutes

#### Scenario: A progress notification carries no connection URL
- **WHEN** `create_database` is called with a progress token
- **THEN** no notification it sends carries the database's connection URL

### Requirement: There is no streaming tool, and there is not going to be one
MCP's own tool call SHALL be one request and one answer, and a tail is neither: an AI operator reads `unit_logs`
or `container_logs` for a snapshot, and reaches for the API's `POST …/tail` and `GET /api/streams/{id}` when it
genuinely wants to watch one arrive. The two `stream_*` command kinds are therefore the first the tool catalogue
does not mirror.

#### Scenario: Watching a log requires the API, not a tool
- **WHEN** an AI operator wants to watch a log arrive rather than read a snapshot
- **THEN** no MCP tool provides that; it reaches the API's `POST …/tail` and `GET /api/streams/{id}` instead

### Requirement: No tool reaches sealed configuration
No tool SHALL reach a source's sealed configuration, a registry's password or a tunnel credential's own secret,
and this MUST NOT be an oversight: a private key, a webhook secret, a registry password and an account token are
what a deploy, a signature check and a provider call read, and no tool reaches any of them.

#### Scenario: No tool call can retrieve a private key, webhook secret, registry password or account token
- **WHEN** the tool catalogue is searched for a way to read a git source's private key, a source's webhook
  secret, a registry's password, or a tunnel credential's account token
- **THEN** no such tool exists

### Requirement: No tool defines a task; an AI operator only runs what is already written down
No tool SHALL define a task: an AI operator MUST only run what somebody wrote down, and `list_application_tasks`
is where it reads what that is. See the `scheduled-tasks` spec.

#### Scenario: Reading a task's definition, not authoring one
- **WHEN** an AI operator wants to know what a scheduled task runs
- **THEN** it reads `list_application_tasks`; no tool exists to create or edit a task's definition

### Requirement: No tool approves a runbook run
No tool SHALL approve a runbook run either, and that one is not an omission: approval is a person's act, and
`start_runbook` MUST say so in its own description.

#### Scenario: A run started by a tool still waits on a person to approve it
- **WHEN** `start_runbook` starts a run that requires approval
- **THEN** no tool exists to approve or reject it; that remains a person's act

### Requirement: No tool creates an invitation
No tool SHALL create, list or revoke an invitation, and no API route SHALL either: a member can do what no token
may (approve a runbook run, open a terminal, reset a second factor), so a token that could invite an address it
controls would hold all three. An invitation is created by a person on `/settings/members` or by `machinator user
invite`; `grant_project_access` only widens what an existing member reaches.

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
| `POST …/applications/{app}/tasks`, `DELETE …/applications/{app}/tasks/{id}` | See "No tool defines a task; an AI operator only runs what is already written down" |
| `POST /api/runbook-runs/{id}/approve`, `POST /api/runbook-runs/{id}/reject` | See "No tool approves a runbook run". Both answer 403 to every API token anyway |
| `POST …/applications/{app}/hook` | It answers with the application's deploy webhook secret; see "No tool reaches sealed configuration" |
| `GET`/`POST /api/hosts/{host}/wildcard` | Already reachable: `get_host` carries `wildcard_domain`, and `enable_proxy` takes `wildcard`, as the `wildcard-domains` spec requires |
| `POST /api/agent/*`, `GET /api/agent/*` | A host token's door, which an API token cannot open at all; see the `api` spec |
| `POST /api/hooks/{application_id}`, `POST /api/hooks/github/{source}`, `POST /api/billing/webhook/{provider}` | No bearer at all: each is verified by its own signature and called by a provider, never by a client |
| `GET /version`, `GET /api/openapi.json` | A client reads both over plain HTTP; a tool that answered the document describing the tools would be a mirror facing a mirror |

The wildcard row is the shape every future exception SHALL take: a route is not mirrored when the capability
it carries is already reachable through a tool that exists, and the row SHALL say which tool.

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

### Requirement: A tool that answers before the work is done reports progress when asked to

Seven tools answer before the work they started has finished: `deploy_application`, `rollback_application`,
`create_database`, `backup_database`, `restore_backup`, `provision_server` and `start_runbook`. Each of them
SHALL send `notifications/progress` on the calling session — `ServerSession.NotifyProgress` — when, and only
when, the client's `tools/call` carried a progress token in its `_meta`, which the SDK exposes as
`CallToolParams.GetProgressToken`.

A notification SHALL be sent when the queued row the call created changes state, and the last one SHALL be
sent when the outcome event lands. The states are the ones already recorded: a deployment's `queued`,
`running` and its terminal state; a backup's `running` and its terminal state; a database's `creating` and
its terminal state; a provisioned server's `creating` and its terminal state; a runbook run's `running`, each
step it records, and its terminal state. A restore changes no row — the backup it reads stays as it was — so
`restore_backup` SHALL send exactly one notification, when the restore ends, saying `succeeded` or `failed`.

Each notification SHALL carry the progress token it was asked under and a `message` naming what changed and
its state in the same words the row uses, for example `deployment 12 on web-1: running`. `progress` SHALL be
the number of state changes reported so far on this call, so it rises by one with every notification as the
protocol requires, and `total` SHALL be set where the number of changes is known when the call starts: two
per queued row for a deploy or a rollback (`running`, then its terminal state), the run's steps plus two for
a runbook run, and one for a backup, a database, a server and a restore. A run that fails at its second step
ends below its `total`, and its last `message` says so. A deploy of one application to three hosts is one
call, three rows and one progress sequence with a `total` of six.

The window a call with a progress token stays open for SHALL be 10 minutes from the moment the rows were
queued, and SHALL end sooner when every row has reached a terminal state or the client cancels the call. When
it ends with work still running the call SHALL answer the rows as they stand, which is the answer a call
without a token gives, later.

`start_runbook` SHALL NOT wait on a person: a run of a runbook that needs approval (`Runbook.NeedsApproval()`: a
step with `needs_approval`, so the run is created with `approved_by` empty) is answered at once, token or no
token, with no notification, because approval takes as long as a person takes and no tool call waits on one. Every
run is stored `pending_approval` when it is inserted and a run of a runbook that needs none is approved by the same
call, so the status at creation cannot tell the two apart and SHALL NOT be what is read. Only a run of a runbook
none of whose steps needs approval reports progress.

A tool SHALL NOT invent progress: nothing is sent between two state changes, because a notification that says
only that time has passed teaches a model nothing and costs it context.

Progress SHALL be driven from the subscriber broker and from nothing else. `Emit` already publishes every
outcome event there; what it does not carry today is a row moving from `queued` to `running`, a runbook run
recording a step, or a restore ending, none of which is an event. The hub SHALL therefore publish a work
notice — the kind of row, its id, its new state and whether that state is terminal, and nothing more — to the
organization's subscribers at each of those state changes, from the code that writes the state, and after
`Emit` where the change has an outcome event. A work notice is not an event: it is not stored, raises no
alert and reaches no notification channel. A progress notification is therefore one more consumer of the
broker, beside `/ui/stream`, and never a second reading of a report. See the `hub` spec.

A subscriber whose buffer is full is dropped from that one push, so a call that asked for progress SHALL also
re-read its own rows through `Service` every 15 seconds and report a change it finds; it sends nothing when
it finds none.

#### Scenario: A call with no progress token behaves exactly as it does today
- **WHEN** `deploy_application` is called without a progress token
- **THEN** no progress notification is sent, and the call answers with the queued `Deployment` rows
  immediately

#### Scenario: A deploy with a progress token reports each state change
- **WHEN** `deploy_application` is called with a progress token and the deployment it queued moves from
  `queued` to `running` and then to a terminal state
- **THEN** the hub sends one `notifications/progress` carrying that token per state change
- **AND** the last one is sent when the outcome event lands

#### Scenario: A run that waits for a person is answered at once
- **WHEN** `start_runbook` is called with a progress token for a runbook that has a step needing approval
- **THEN** the call answers that run immediately, `pending_approval` with no `approved_by`, and sends no
  notification

#### Scenario: A run that needs no one is followed
- **WHEN** `start_runbook` is called with a progress token for a runbook none of whose steps needs approval
- **THEN** the run is created approved by the caller and the call stays open, sending a notification per state
  change

#### Scenario: The window closes on work still running
- **WHEN** `deploy_application` is called with a progress token and a row is still `running` after 10 minutes
- **THEN** the call answers the rows as they stand, and the deploy carries on to its own outcome

#### Scenario: Nothing is sent while a state has not changed
- **WHEN** a queued row sits in one state for some minutes
- **THEN** no progress notification is sent for that interval

### Requirement: A progress token binds to one call and never to the work

A progress token SHALL bind to the tool call that carried it and to nothing else. A client that disconnects,
cancels, or lets the call's deadline pass SHALL stop receiving notifications, and the queued work SHALL carry
on unaffected — a deploy is a row in the database drained by a ticker, not something a client holds open.
Re-reading the outcome afterwards SHALL be what it is today: `get_deployment`, `list_backups`,
`list_cloud_servers`, `get_runbook_run`.

The hub SHALL NOT store a progress token, and a token SHALL never be reused for a later call.

#### Scenario: A client disconnects mid-deploy
- **WHEN** a client that asked for progress disconnects before the deploy finishes
- **THEN** the deploy carries on to its own outcome and the outcome is read later through `get_deployment`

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

The system SHALL serve no prompt, and SHALL NOT advertise the prompts capability. This is the same refusal as
"No tool defines a task; an AI operator only runs what is already written down", read one level up: a prompt
is a server-authored plan a client runs, and machinator already has exactly one of those — the runbook, which
is stored, listed with its steps, approved by a person and recorded as an `action` event. A prompt would be a
second plan with none of that, and the reason to refuse it is the reason to refuse a task-defining tool.

#### Scenario: A client asks for the prompt list
- **WHEN** a client lists prompts against `/mcp`
- **THEN** no prompt is offered, and the prompts capability is not advertised

### Requirement: A tool shows a refusal and never the cause of a failure
A refusal or a provider outage, as the `api` spec defines them, and any other error meant for the caller SHALL be a
tool error carrying its text. Any other failure SHALL be a protocol error that says `internal error`, or which of the
two secrets-key failures it was, and MUST be logged with its cause.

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
