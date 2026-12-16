## MODIFIED Requirements

### Requirement: The store defines one table per record kind, each with its stated columns

The system SHALL persist the following tables:

| Table | Holds |
|---|---|
| `hosts` | id, org_id, name, mode (`agent` or `ssh`), token_hash, the `HostInfo` columns, first_seen, last_seen, online, proxy_enabled, proxy_email, wildcard_domain, tunnel_id, tunnel_hostname, tunnel_provider_id, ssh_address, ssh_user, ssh_port, ssh_key_path, ssh_host_key; unique on (org_id, name) |
| `samples` | org_id, host_id, at, every scalar `Sample` column; indexed on (host_id, at). `Sample.Mounts` is `disk_samples`, joined in by `at` on read |
| `disk_samples` | org_id, host_id, at, path, fstype, total, used — one row per mount per sample; indexed on (host_id, path, at) and on org_id |
| `units` | org_id, host_id, name, description, load_state, active_state, sub_state — the current snapshot, replaced per report |
| `containers` | org_id, host_id, id, name, image, state, status, created, labels (jsonb) — the current snapshot |
| `container_samples` | org_id, host_id, container_id, name, at, cpu_percent, mem_used, mem_limit, net_rx, net_tx, restarts — one row per running container per report; indexed on (host_id, container_id, at) and on org_id |
| `processes` | org_id, host_id, pid, ppid, user, command, cpu_percent, rss, started_at — the current snapshot, replaced per report; never diffed |
| `listeners` | org_id, host_id, proto, address, port, pid, command — the current snapshot, replaced per report; diffed for `listener_opened`/`listener_closed` |
| `events` | id, org_id, at, host_id, kind, subject, message, severity, actor |
| `checks` | id, org_id, name, url, interval_seconds, timeout_seconds, expect_status, enabled; unique on (org_id, name) |
| `check_results` | org_id, check_id, at, ok, status, latency_ms, error; indexed on (check_id, at) |
| `alerts` | org_id, key, kind, host_id, subject, opened_at, resolved_at, last_notified, severity, message, held_by (nullable, a `snoozes` id); one open alert per (org_id, key) by partial unique index |
| `tokens` | id, org_id, name, hash, scopes, created_at, last_used, expires_at, revoked_at; unique on (org_id, name) among rows with no revoked_at |
| `channels` | id, org_id, name, kind, config (jsonb), enabled, created_at; unique on (org_id, name) |
| `routes` | id, org_id, channel_id (fk, cascades), kind, host_id, min_severity |
| `status_pages` | id, org_id, slug (unique across the hub, not only within one organization — the public path carries no organization), title, description, enabled, created_at |
| `status_page_checks` | org_id, page_id, check_id, position; pk(page_id, check_id), both foreign keys cascading |
| `projects` | id, org_id, name, description, created_at; unique on (org_id, name) |
| `environments` | id, org_id, project_id, name, created_at; unique on (project_id, name) |
| `applications` | id, org_id, project_id, environment_id, name, kind, source, hosts, hook_secret, source_id, base_dir, watch_paths, registry_id, build_host_id, created_at, updated_at; unique on (environment_id, name) |
| `git_sources` | id (8 hex), org_id, kind, name, config_ciphertext, public_key, created_at; unique on (org_id, name) and on (org_id, id) |
| `registries` | id (8 hex), org_id, name, server, username, secret_ciphertext, created_at; unique on (org_id, name) and on (org_id, id) |
| `tags` | org_id, kind, target_id, tag; primary key (org_id, kind, target_id, tag), indexed on (org_id, tag) |
| `variables` | id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at; unique on (org_id, scope, scope_id, name) |
| `deployments` | id (8 hex), org_id, application_id, host_id, number, kind (`deploy`\|`rollback`), rollback_of, commit_sha, ref, image_set (jsonb), log, status (`queued`\|`running`\|`succeeded`\|`failed`), actor, created_at, started_at, finished_at; unique on (org_id, application_id, number, host_id) |
| `domains` | id (8 hex), org_id, application_id, host_id, domain, service, port, is_primary, redirect_to, tls, instant, created_at; unique on (host_id, domain) |
| `tunnel_credentials` | id (8 hex), org_id, provider (`cloudflare`\|`relay`), name, config_ciphertext, public_key, relay_host_id, created_at; unique on (org_id, name) |
| `databases` | id (8 hex), org_id, project_id, environment_id, host_id, name, engine, version, credentials_ciphertext, public_port, status, created_at; unique on (environment_id, name) |
| `storage_targets` | id, org_id, name, endpoint, region, bucket, access_key_id, secret_ciphertext, path_style, created_at; unique on (org_id, name) |
| `backup_schedules` | id, org_id, database_id, every_hours, at_minute, keep, target_id, last_run; unique on (org_id, database_id) |
| `backups` | id (8 hex), org_id, database_id, target_id, key, size_bytes, status, log, started_at, finished_at, actor |
| `cloud_credentials` | id, org_id, provider, name, token_ciphertext, created_at; unique on (org_id, name) |
| `cloud_servers` | id, org_id, credential_id, provider, provider_id, name, region, size, image, ipv4, status, host_id, created_at, deleted_at |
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

#### Scenario: A snapshot table is fully replaced on the next report
- **WHEN** a host's report is ingested
- **THEN** `units`, `containers`, `processes` and `listeners` for that host are replaced with the new snapshot
- **AND** `processes` is never diffed against the previous snapshot, unlike `listeners`

### Requirement: Migrations apply in name order

The system SHALL apply the migrations under `internal/hub/store/migrations` in name order; that directory SHALL
be the authority for the migration history.

1. `001_initial.sql` — every table in this capability
2. `002_organizations.sql` — organizations, users, memberships, invitations and sessions; `org_id` on every
   table in this capability, with v0.1's rows given to the organization `default` (id `00000000`, fixed because
   a migration has to produce the same database everywhere it runs); names unique per organization; row-level
   security forced on all nine tenant tables with one policy each
3. `003_disk_mounts.sql` — `disk_samples`, with `org_id`, forced row-level security and the same policy
4. `004_container_samples.sql` — `container_samples`, with `org_id`, forced row-level security and the same
   policy
5. `005_notification_channels.sql` — `channels` and `routes`, replacing the single webhook URL; org_id,
   row-level security and a policy on both from the start, names unique per organization
6. `006_processes.sql` — `processes` and `listeners`, both with `org_id`, forced row-level security and the
   same policy; `processes` holds a current snapshot only, `listeners` a snapshot ingest also diffs for
   `listener_opened`/`listener_closed`
7. `007_rollups.sql` — `samples_5m`, `samples_1h`, `disk_samples_5m`, `disk_samples_1h`, `container_samples_5m`,
   `container_samples_1h` and `rollup_marks`, each with `org_id`, forced row-level security and the same policy
8. `008_status_pages.sql` — status_pages and status_page_checks, both carrying `org_id` with row-level security
   forced and 002's own policy
9. `009_ssh_hosts.sql` — `mode` on `hosts` (`agent` or `ssh`), `token_hash` made nullable, and `ssh_address`,
   `ssh_user`, `ssh_port`, `ssh_key_path` and `ssh_host_key`, with a CHECK constraint that gives an agent host a
   token and no address and an SSH host an address and no token
10. `010_cleanup.sql` — `cleanup_schedules`, with `org_id`, forced row-level security and the same policy
11. `011_token_expiry.sql` — `expires_at` and `revoked_at` on `tokens`, its unique index on (org_id, name) made
    partial to exclude a revoked row; `ip` and `user_agent` on `sessions`
12. `013_projects.sql` — `projects`, `environments`, `applications` and `tags`, each with `org_id`, forced
    row-level security and the same policy
13. `014_secrets.sql` — `variables`, the same, with the value as `bytea` and a check pairing `scope` with
    `scope_id`
14. `015_hosted.sql` — `plans` (seeded with `free`, `starter` and `fleet`), `subscriptions` and
    `checkout_attempts`, each with `org_id`, forced row-level security and 002's own policy, `billing_events`
    for webhook idempotency, `hub_settings` for the mode the hub last started in, and `plan_id` and
    `disabled_at` on `organizations`
15. `016_alert_rules.sql` — `alert_rules` and `alert_rule_state`, both with `org_id`, forced row-level security
    and 002's own policy
16. `017_deployments.sql` — `deployments`, with `org_id`, forced row-level security and the same policy, and
    `hook_secret` on `applications`. Self-update needed no migration of its own: `hosts.agent_version` already
    tracks what a report carries
17. `019_cloud.sql` — `cloud_credentials` and `cloud_servers`, each with `org_id`, forced row-level security and
    the same policy
18. `020_domains.sql` — `domains`, with `org_id`, forced row-level security and the same policy, `host_id` a
    foreign key onto `hosts` and `redirect_to` one onto itself; `proxy_enabled` and `proxy_email` on `hosts`
19. `021_databases.sql` — `databases`, `storage_targets`, `backup_schedules` and `backups`, each with `org_id`,
    forced row-level security and the same policy; the database's password and the target's secret access key
    both sealed rather than hashed, as `hook_secret` is
20. `022_git_sources.sql` — `git_sources`, with `org_id`, forced row-level security and 002's own policy, unique
    on (org_id, name) and on (org_id, id); `source_id`, `base_dir` and `watch_paths` on `applications`, the
    first a foreign key on the pair (org_id, source_id) that cascades nothing and restricts a delete; `ref` on
    `deployments`
21. `023_runtime_settings.sql` — `settings` on `applications`, a `jsonb` object of its own rather than another
    key in `source`, and `application_tasks`, with `org_id`, forced row-level security and 002's own policy,
    its `argv` a `TEXT[]` that is never a string to split
22. `024_runbooks.sql` — `runbooks` and `runbook_runs`, both with `org_id`, forced row-level security and 002's
    own policy; the plan's `steps` and a run's `results` are `jsonb` arrays, since neither has an identity
    outside the row that holds it, and a run's status carries the check that spells the five states it may be
    in
23. `025_container_labels.sql` — `labels` (`jsonb`) on `containers`, a snapshot column like the others it
    already has, no row-level security change needed since 002 already covers the table
24. `026_build_packs.sql` — the `applications.kind` check widened to `dockerfile` and `buildpack`; `registries`,
    with `org_id`, forced row-level security and 002's own policy, unique on (org_id, name) and on (org_id, id);
    `registry_id` on `applications`, a foreign key on the pair (org_id, registry_id) that restricts a delete,
    and `build_host_id`, a host id with no foreign key at all
25. `027_wildcard_domains.sql` — `wildcard_domain` on `hosts`, NULL for a host with none; `instant` on
    `domains`, `NOT NULL DEFAULT FALSE`, no row-level security change needed on either since 002 and 020
    already cover both tables
26. `028_tunnels.sql` — `tunnel_credentials`, with `org_id`, forced row-level security and 002's own policy,
    unique on (org_id, name), its `relay_host_id` a host id that cascades so removing a relay removes the
    credentials that pointed at it; `tunnel_id` on `hosts`, a single-column foreign key that sets null, plus
    `tunnel_hostname` and `tunnel_provider_id`. What a relay's forward listens on is not a column at all: it is
    the socket `model.RelaySocketPath` names after the host's own id (018 is in flight on another branch; the
    migration runner applies whatever files exist, in name order)
27. `029_snoozes.sql` — `snoozes`, with `org_id`, forced row-level security and 002's own policy, `host_id` a foreign
    key onto `hosts` that cascades; `severity`, `message` and `held_by` on `alerts`, `held_by` a nullable id with no
    foreign key, since a snooze that has expired and been pruned (a week after it ends, by the retention ticker) must
    not block anything. Alerts opened before it have an empty `severity` and `message`, and a `held_by` of NULL: they
    are never held, so nothing reads the empty values

Migration numbers 012 and 018 are absent from this list: 018 is in flight on another branch, and the migration
runner applies whatever files exist, in name order, whatever the gap in the numbering.

#### Scenario: The migration runner applies whatever files exist, in name order, despite a gap in numbering
- **WHEN** a migration number such as 012 or 018 has no corresponding file present
- **THEN** the migration runner applies every migration file that does exist, in name order
- **AND** it does not fail or wait for the missing number

## ADDED Requirements

### Requirement: Snoozes are organization-scoped, and only the release sweep crosses organizations

Table `snoozes` and the columns `alerts.severity`, `alerts.message` and `alerts.held_by` SHALL be added by one
migration, `029_snoozes.sql`. Every snooze read and write SHALL go through `Store.Org(id)`: `AddSnooze`,
`RemoveSnooze`, `ListSnoozes`, `ActiveSnoozes(ctx, now)` and `HeldAlerts(ctx)`. The one exception SHALL be the release
sweep, which is one ticker over every organization and therefore named for it: `HeldAlertsAcrossOrganizations(ctx)`,
returning every open alert, with its organization, that has a `held_by` set, whether its snooze is running, has ended
or is gone. A snooze in another organization SHALL answer not found. Removing a host SHALL remove its snoozes.

#### Scenario: Another organization's snooze
- **WHEN** organization A removes a snooze id that belongs to organization B
- **THEN** the store answers not found

#### Scenario: The sweep finds held alerts across organizations
- **WHEN** two organizations each have an open alert held by a snooze, one of them expired and one still running
- **THEN** `HeldAlertsAcrossOrganizations` returns both, each with its organization

### Requirement: Retention deletes snoozes that ended more than seven days ago

`AcrossStore.PruneAcrossOrganizations` SHALL also delete every snooze, in any organization, whose `until` is more
than seven days (`model.SnoozeKeep`) before the store's clock. It SHALL use no retention setting, since a snooze
follows no retention window of history. A snooze that ended less than seven days ago, and one still running, SHALL
stay and be listed.

#### Scenario: An old snooze is pruned
- **WHEN** one snooze ended eight days ago, another ended an hour ago and a third is still running, and retention runs
- **THEN** only the first is deleted
