## ADDED Requirements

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

## MODIFIED Requirements

### Requirement: The tool table is MCP's contract
The catalogue SHALL hold exactly 134 tools, and every one of them, its scope and its input SHALL be exactly as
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
| `container_logs` | read | `host`, `container`, `lines` (default 100), `since` (optional), `match` (optional) |
| `restart_container` | act | `host`, `container` |
| `start_container` | act | `host`, `container` |
| `stop_container` | act | `host`, `container` |
| `update_agent` | act | `host`, `version` |
| `get_proxy` | read | `host`; whether the hub drives a proxy there, its ACME email, and the routes it is serving |
| `list_events` | read | `host` (optional), `kind` (optional), `since` (default `24h`), `limit` (default 100) |
| `export_events` | read | `since` (optional; no lower bound when omitted), `cursor` (optional; the previous page's `next_cursor`, wins over `since`), `format` (`jsonl` or `csv`, default `jsonl`), `limit` (default 1000, at most 5000); one page of the organization's event log, oldest first — see "export_events answers one bounded page" |
| `list_checks` | read | — |
| `create_check` | act | `name`, `url`, and, all optional, `interval_seconds`, `timeout_seconds`, `expect_status`, `enabled` |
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
| `create_project` | act | `name`, `description` (optional) |
| `update_project` | act | `project`, `name`, `description` (optional) |
| `delete_project` | act | `project`; its environments, applications, tags and variables go with it |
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
| `incident_summary` | read | `host` or `check` (one required), `since` (default `1h`) |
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
| `create_database` | act | `project`, `environment`, `name`, `engine`, `host`, `version` (optional), `public_port` (optional) |
| `delete_database` | act | `project`, `environment`, `database`; the hub's record only — the container and the volume stay |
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
| `provision_server` | act | `credential`, `name`, `region`, `size`, `image` |
| `delete_server` | act | `server` (id or name) |
| `list_runbooks` | read | —; every runbook with its steps |
| `get_runbook` | read | `runbook` (id or name) |
| `update_runbook` | act | `runbook` (id or name), `name`, `description` (optional), `steps`; replaces it whole, and is refused while a run of it is outstanding |
| `delete_runbook` | act | `runbook` (id or name); its runs go with it, and it is refused while one of them is outstanding |
| `list_runbook_runs` | read | `runbook` (optional), `limit` (default 100); newest first |
| `get_runbook_run` | read | `run`; each executed step's own output included |
| `create_runbook` | act | `name`, `description` (optional), `steps` |
| `start_runbook` | act | `runbook` (id or name); answers with a run, usually waiting for a person |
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

## REMOVED Requirements

### Requirement: The tool count is a fixed, recountable total

**Reason**: Replaced by "The tool count is stated in the tool table's own heading and recounted on every
change" above. The number and its breakdown by category lived apart from the rows they counted, so every
change that added a tool falsified a scenario in a requirement it had no reason to be editing.

**Migration**: None. The total the removed requirement asserted is now the number in the tool table's own
heading, and the recount the inventory test performs is unchanged apart from where it reads the expected
number from.
