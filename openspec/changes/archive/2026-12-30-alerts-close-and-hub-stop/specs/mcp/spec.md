## ADDED Requirements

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

## MODIFIED Requirements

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
