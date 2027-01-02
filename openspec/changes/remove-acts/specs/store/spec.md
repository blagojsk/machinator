## ADDED Requirements

### Requirement: A stored git source's config and registry's password are sealed and organization-scoped

`git_sources.config_ciphertext` and `registries.secret_ciphertext` SHALL be sealed the same way as a variable's
value, and `applications.source_id` and `applications.registry_id` SHALL point at them through a foreign key on
the pair (org_id, …) rather than on the id alone, so an application cannot name another organization's
credential at all. Both SHALL be `ON DELETE RESTRICT`. `applications.build_host_id` SHALL carry no foreign key,
exactly as `hosts` does not: removing a host must not be refused because an application still names it as its builder.

#### Scenario: An application cannot name another organization's git source or registry
- **WHEN** `applications.source_id` or `applications.registry_id` is set to a row from a different organization
- **THEN** the foreign key on the pair (org_id, …) rejects the write

#### Scenario: Deleting a git source an application still names is refused
- **WHEN** a `git_sources` row still named by `applications.source_id` on one or more applications is deleted
- **THEN** the database refuses it

#### Scenario: Removing a build host is not refused
- **WHEN** a host named as an application's `build_host_id` is removed
- **THEN** removing the host is not refused

## MODIFIED Requirements

### Requirement: The store defines one table per record kind, each with its stated columns

The system SHALL persist the following tables:

| Table | Holds |
|---|---|
| `hosts` | id, org_id, name, mode (`agent` or `ssh`), token_hash, the `HostInfo` columns, first_seen, last_seen, online, proxy_enabled, proxy_email, wildcard_domain, tunnel_id, tunnel_hostname, tunnel_provider_id, ssh_address, ssh_user, ssh_port, ssh_key_path, ssh_host_key; unique on (org_id, name) |
| `samples` | org_id, host_id, at, every scalar `Sample` column; indexed on (host_id, at). `Sample.Mounts` is `disk_samples`, joined in by `at` on read |
| `disk_samples` | org_id, host_id, at, path, fstype, total, used — one row per mount per sample; indexed on (host_id, path, at) and on org_id |
| `units` | org_id, host_id, name, description, load_state, active_state, sub_state — the current snapshot, replaced per report |
| `containers` | org_id, host_id, id, name, image, state, status, created, labels (jsonb), health (`NOT NULL DEFAULT ''`), exit_code (nullable), restart_policy (nullable) — the current snapshot |
| `container_samples` | org_id, host_id, container_id, name, at, cpu_percent, mem_used, mem_limit, net_rx, net_tx, restarts — one row per running container per report; indexed on (host_id, container_id, at) and on org_id |
| `processes` | org_id, host_id, pid, ppid, user, command, cpu_percent, rss, started_at — the current snapshot, replaced per report; never diffed |
| `listeners` | org_id, host_id, proto, address, port, pid, command — the current snapshot, replaced per report; diffed for `listener_opened`/`listener_closed` |
| `events` | id, org_id, at, host_id, kind, subject, message, severity, actor |
| `checks` | id, org_id, name, url, interval_seconds, timeout_seconds, expect_status, enabled, application_id (nullable; foreign key on (org_id, application_id) to `applications`, `ON DELETE SET NULL (application_id)`); unique on (org_id, name) |
| `check_results` | org_id, check_id, at, ok, status, latency_ms, error; indexed on (check_id, at) |
| `alerts` | org_id, key, kind, host_id, subject, opened_at, resolved_at, last_notified, severity, message, held_by (nullable, a `snoozes` id); one open alert per (org_id, key) by partial unique index |
| `tokens` | id, org_id, name, hash, scopes, project_id (nullable; a project the token is restricted to, cascading with it), client_id, user_id, refresh_hash, refresh_family_hash, refresh_expires_at (all nullable; the five a consented grant carries, `client_id` and `user_id` null together), created_at, last_used, expires_at, revoked_at; unique on (org_id, name) among rows with no revoked_at |
| `channels` | id, org_id, name, kind, config (jsonb), enabled, created_at; unique on (org_id, name) |
| `routes` | id, org_id, channel_id (fk, cascades), kind, host_id, min_severity |
| `status_pages` | id, org_id, slug (unique across the hub, not only within one organization — the public path carries no organization), title, description, enabled, created_at |
| `status_page_checks` | org_id, page_id, check_id, position; pk(page_id, check_id), both foreign keys cascading |
| `projects` | id, org_id, name, description, created_at; unique on (org_id, name) |
| `environments` | id, org_id, project_id, name, created_at; unique on (project_id, name) |
| `applications` | id, org_id, project_id, environment_id, name, kind, source, hosts, hook_secret, source_id, base_dir, watch_paths, registry_id, build_host_id, created_at, updated_at; unique on (environment_id, name) and on (org_id, id) |
| `git_sources` | id (8 hex), org_id, kind, name, config_ciphertext, public_key, created_at; unique on (org_id, name) and on (org_id, id) |
| `registries` | id (8 hex), org_id, name, server, username, secret_ciphertext, created_at; unique on (org_id, name) and on (org_id, id) |
| `tags` | org_id, kind, target_id, tag; primary key (org_id, kind, target_id, tag), indexed on (org_id, tag) |
| `oauth_clients` | id, name, redirect_uris (`TEXT[]`), created_at, last_used; above tenancy, with no `org_id` and no policy |
| `oauth_codes` | hash (primary key), client_id, org_id, user_id, scopes, redirect_uri, code_challenge, resource, expires_at, created_at; foreign keys to the client, the organization and the membership, cascading |
| `project_members` | org_id, project_id, user_id, role (`admin`, `operator` or `viewer`), created_at; primary key (project_id, user_id), indexed on (org_id, user_id); foreign keys to the organization, the project and the member's membership, all cascading |
| `variables` | id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at; unique on (org_id, scope, scope_id, name) |
| `deployments` | id (8 hex), org_id, application_id, host_id, number, kind (`deploy`\|`rollback`), rollback_of, commit_sha, ref, image_set (jsonb), log, status (`queued`\|`running`\|`succeeded`\|`failed`), actor, created_at, started_at, finished_at; unique on (org_id, application_id, number, host_id) |
| `domains` | id (8 hex), org_id, application_id, host_id, domain, service, port, is_primary, redirect_to, tls, instant, created_at; unique on (host_id, domain) |
| `tunnel_credentials` | id (8 hex), org_id, provider (`cloudflare`\|`relay`), name, config_ciphertext, public_key, relay_host_id, created_at; unique on (org_id, name) |
| `databases` | id (8 hex), org_id, project_id, environment_id, host_id, name, engine, version, credentials_ciphertext, public_port, status, created_at; unique on (environment_id, name) |
| `storage_targets` | id, org_id, name, endpoint, region, bucket, access_key_id, secret_ciphertext, path_style, created_at; unique on (org_id, name) |
| `backup_schedules` | id, org_id, database_id, every_hours, at_minute, keep, target_id, last_run; unique on (org_id, database_id) |
| `backups` | id (8 hex), org_id, database_id, target_id, key, size_bytes, status, log, started_at, finished_at, actor |
| `engine_targets` | id (8 hex), org_id, host_id, kind (`postgresql`\|`nginx`), name, database_id (nullable), url_ciphertext (nullable), created_at; unique on (host_id, name); a `postgresql` target sets exactly one of database_id and url_ciphertext, an `nginx` target no database_id |
| `postgresql_samples` | org_id, host_id, target_id, at, present, connections_used, connections_max, database_bytes, xact_commit, xact_rollback, cache_hit_ratio (nullable), is_replica, replication_lag_seconds, longest_query_seconds; indexed on (host_id, target_id, at) and on org_id |
| `nginx_samples` | org_id, host_id, target_id, at, present, active_connections, accepted, handled, requests, reading, writing, waiting; indexed on (host_id, target_id, at) and on org_id |
| `postgresql_samples_5m`, `postgresql_samples_1h` | the raw table's own columns averaged, plus min and max of connections_used and cache_hit_ratio; primary key (org_id, host_id, target_id, at) |
| `nginx_samples_5m`, `nginx_samples_1h` | the raw table's own columns averaged, plus min and max of active_connections; primary key (org_id, host_id, target_id, at) |
| `cloud_credentials` | id, org_id, provider, name, token_ciphertext, created_at; unique on (org_id, name) |
| `cloud_servers` | id, org_id, credential_id, provider, provider_id, name, region, size, image, ipv4, status, host_id, project_id (nullable, sets null with its project), environment_id (nullable, sets null with its environment), created_at, deleted_at | | `preview_settings` | org_id, application_id (primary key; cascades), enabled, host_id, max_count, max_age_days, cpus, memory, polled_at, poll_error, created_at, updated_at | | `previews` | org_id, id, base_application_id, application_id (nullable, unique), kind (`pull_request`\|`branch`), repository, number, label, ref, commit_sha, status (`active`\|`removing`\|`dismissed`\|`expired`), removal_reason, attempts, last_error, claimed_at, downed_at, deployed_at, created_at, updated_at; unique on (base_application_id, kind, repository, number, label) | | `secrets_keys` | purpose (`data`\|`recovery`), generation, state (`active`\|`previous`\|`retired`), wrapped (`BYTEA`, NULL once retired), created_at, resealed_at, retired_at, started_by, recorded_at, last_error, last_error_at; primary key (purpose, generation); one `active` and one `previous` per purpose; above tenancy, with no `org_id` |
| `samples_5m`, `samples_1h` | org_id, host_id, at, `samples`' own columns averaged, plus min and max of cpu_percent, mem_used and disk_used; primary key (org_id, host_id, at) |
| `disk_samples_5m`, `disk_samples_1h` | org_id, host_id, path, at, total and used averaged, plus min and max of used; primary key (org_id, host_id, path, at) |
| `container_samples_5m`, `container_samples_1h` | org_id, host_id, container_id, name, at, `container_samples`' own columns averaged (restarts by its max, not its average), plus min and max of cpu_percent and mem_used; primary key (org_id, host_id, container_id, at) |
| `rollup_marks` | table_name, org_id, host_id, through — the high-water mark the rollup ticker has reached for one destination table and host; primary key (table_name, org_id, host_id) |
| `subscriptions` | org_id (primary key: one current row per organization), plan_id, status, provider, provider_ref, customer_ref, current_period_end, cancel_at_period_end, observed_at, pending_plan_id, pending_at, updated_at |
| `checkout_attempts` | id, org_id, plan_id, provider, checkout_ref, customer_ref, status (`open`, `paid`, `completed`, `failed`), created_at |
| `cleanup_schedules` | id, org_id, host_id, kinds (text[]), every_hours, when_disk_over (nullable), enabled, last_run |
| `alert_rules` | id (8 hex), org_id, name, host_id (nullable: every host in the organization when NULL), metric, op, threshold, for_seconds, severity, enabled, created_at; unique on (org_id, name) |
| `alert_rule_state` | org_id, rule_id, host_id, breached_since (NULL while nothing is breaching), fired; primary key (rule_id, host_id) |
| `runbooks` | id (8 hex), org_id, name, description, steps (jsonb array), created_by, created_at, updated_at; unique on (org_id, name) |
| `runbook_runs` | id (8 hex), org_id, runbook_id (fk, cascades), status (`pending_approval`\|`running`\|`succeeded`\|`failed`\|`rejected`), requested_by, approved_by, current_step, results (jsonb array, one entry per executed step), created_at, started_at, finished_at |
| `snoozes` | id (8 hex), org_id, level (`org`\|`host`\|`subject`), host_id (nullable; fk onto `hosts`, cascades), subject (nullable), mode (`snooze`\|`unsnooze`), until, reason (nullable), min_severity (nullable: `warning`\|`critical`), created_by, created_at; indexed on (org_id, until) |

`deployments.commit_sha` is not called `commit` because `commit` is a reserved word and quoting a column at
every call site is the mistake waiting to happen.

The tables of what machinator no longer does (`git_sources`, `registries`, `variables`, `deployments`, `domains`,
`tunnel_credentials`, `databases`, `storage_targets`, `backup_schedules`, `backups`, `engine_targets`, the engine
series, `cloud_credentials`, `cloud_servers`, `preview_settings`, `previews`, `cleanup_schedules`, `runbooks`,
`runbook_runs` and `application_tasks`) SHALL stay with the rows an earlier release left, so that release still runs on
the database. No door adds or changes a row in them, nor in `projects`, `environments` and `applications`. What still
touches them is the rotation of sealed values, retention, the settling at start of what was under way (see the
`monitor-only` spec), and the removal of a host, a project, an environment or an application.

#### Scenario: A snapshot table is fully replaced on the next report
- **WHEN** a host's report is ingested
- **THEN** `units`, `containers`, `processes` and `listeners` for that host are replaced with the new snapshot
- **AND** `processes` is never diffed against the previous snapshot, unlike `listeners`

## REMOVED Requirements

### Requirement: A git source's config and a registry's password are sealed and organization-scoped

**Reason**: nothing deploys or builds any more.

**Migration**: "A stored git source's config and registry's password are sealed and organization-scoped" takes its
place.
