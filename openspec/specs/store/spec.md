# The store

## Purpose

The store is PostgreSQL 19 reached through `pgx`, one database per hub, holding every tenant table behind
row-level security and the migrations that built them. This capability defines the store's tables and columns,
its secret-handling and foreign-key conventions, and the migrations in the order they apply.

## Requirements

### Requirement: The store is one PostgreSQL 19 database per hub, migrated in name order under an advisory lock

The system SHALL use PostgreSQL 19 through `pgx`, one database per hub. Migrations SHALL be embedded SQL files
under `internal/hub/store/migrations`, applied in name order on open under an advisory lock (so a hub and the
management CLI never race on the schema), each in its own transaction, and recorded in `schema_migrations`.

#### Scenario: A hub and the management CLI opening the store at once do not race on the schema
- **WHEN** a hub and the management CLI both open the store around the same time
- **THEN** migrations apply under an advisory lock that serializes them
- **AND** each migration applies in its own transaction

### Requirement: Every table below is reached only via `Store.Org(id)` or a named cross-organization method

Every table in this capability SHALL carry `org_id` and SHALL be reached only through `Store.Org(id)` or,
where a method says so in its name, `Store.Across()` — the tables above tenancy and the policies that enforce
this are defined in the organizations spec. The one handle whose own methods do not repeat the suffix SHALL be
`BillingTx`, handed out by `BillingTxAcrossOrganizations` and `ClaimBillingEventAcrossOrganizations` — the
bypass is named where the transaction is opened, which is the only way to reach it.

#### Scenario: `BillingTx` is reached only through a method that names the cross-organization bypass
- **WHEN** code needs a `BillingTx`
- **THEN** it obtains one only through `BillingTxAcrossOrganizations` or `ClaimBillingEventAcrossOrganizations`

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

### Requirement: Times are `timestamptz`, an unhappened time is NULL, and metrics are bucketed with `date_bin`

Times SHALL be `timestamptz`; a time that has not happened yet (`first_seen`, `last_used`, `resolved_at`) SHALL
be NULL and read back as the zero time. Metrics SHALL be bucketed in SQL with `date_bin`.

#### Scenario: A host that has never reported reads its `first_seen` as the zero time
- **WHEN** a host has never sent a report
- **THEN** `first_seen` is stored as NULL
- **AND** it reads back as the zero time

### Requirement: A secret is stored as its hex SHA-256, except the one password, which is PBKDF2

Secrets SHALL be stored as hex SHA-256 and looked up by hash — a password is the one exception, and gets
PBKDF2. A `token_hash` and a `hash` SHALL be unique across the whole table rather than per organization, because
a secret resolves to its principal before any organization is known. Host tokens and API tokens SHALL live in
different tables and SHALL be resolved by different functions, so one can never be presented as the other.

#### Scenario: A host token cannot be presented where an API token is expected
- **WHEN** a host's token is presented to the function that resolves API tokens
- **THEN** it is not resolved, because host tokens and API tokens live in different tables and are resolved by
  different functions

### Requirement: A channel's configuration is stored as given, never hashed, and is redacted in every response

A channel's config SHALL be the one further exception to hashing: a webhook URL or a bot token SHALL be stored
as given, not hashed, because the notifier has to read it back to use it — encrypting it at rest is future
work. It SHALL never be logged and SHALL be redacted in every API and MCP response.

#### Scenario: A channel's webhook URL is redacted in an API response
- **WHEN** a channel is read back through the API or MCP
- **THEN** its config value is redacted rather than shown in clear

### Requirement: A token's expiry and revocation are separate columns, and either being past due answers the same 401

A token may expire, and may be revoked, and the two SHALL be different columns. `expires_at` SHALL be NULL for a
token that never expires — every token before this migration, and every one `token create` makes without
`--expires`, which takes a Go duration or a day count (`30d`) and stores now plus it. `revoked_at` SHALL be set
by `token revoke` and by `token rotate`, on the token being retired, and it SHALL be set rather than the row
deleted: an `action` event that named this token as its actor still resolves the row afterwards, which a deleted
row could not. Either column being past due SHALL answer the same 401 an unknown secret would, at the same
lookup — there is no second check downstream that could be forgotten. `token rotate <id>` SHALL read the row,
write a new one with the same name, scopes and expiry and a new secret, and mark the old row revoked, in that
order and in one transaction: the unique index above only excludes a revoked row, so the old one has to be
marked before the new one can claim its name, and the two writes happen together so a failure between them
cannot leave neither secret valid.

#### Scenario: An expired token answers the same 401 as an unknown one
- **WHEN** a token whose `expires_at` is in the past is presented
- **THEN** the lookup answers 401, the same as it would for an unknown secret

#### Scenario: A revoked token's row still resolves for an event that named it
- **WHEN** an `action` event named a token now marked `revoked_at` as its actor
- **THEN** the event's actor still resolves to that row

#### Scenario: Rotating a token retires the old secret and issues a new one in the same transaction
- **WHEN** `token rotate <id>` runs
- **THEN** a new row is written with the same name, scopes and expiry and a new secret
- **AND** the old row is marked revoked
- **AND** both writes happen in one transaction

### Requirement: A host's mode decides which credential columns apply, enforced by a CHECK constraint

A host's mode SHALL decide which credential it has, and a CHECK constraint SHALL say so: an agent host SHALL
have a `token_hash` and no `ssh_address`, an SSH host SHALL have an `ssh_address` and a NULL `token_hash`.
`HostByToken` SHALL also name the mode in its WHERE clause, so the door an agent comes through says which hosts
it opens for rather than relying on NULL never matching a hash. `ssh_key_path` SHALL be a path on the hub's
filesystem and `ssh_host_key` a public key: the private key SHALL be read at connect time and stored nowhere.
`ssh_port` SHALL default to 22 at the column, so an agent host carries that number without it meaning anything —
`mode` is what says whether any of these columns describes the host, and every other one of them is empty on an
agent host.

#### Scenario: The database rejects an agent host with an SSH address
- **WHEN** a row is written to `hosts` with `mode = 'agent'` and a non-NULL `ssh_address`
- **THEN** the database's CHECK constraint rejects the write

#### Scenario: The database rejects an SSH host with a token hash
- **WHEN** a row is written to `hosts` with `mode = 'ssh'` and a non-NULL `token_hash`
- **THEN** the database's CHECK constraint rejects the write

### Requirement: Removing a host keeps deployment and database history but drops host-only configuration

`deployments.host_id` and `databases.host_id` SHALL carry no foreign key, and that is the difference from
`events.host_id` and `domains.host_id`, which do: removing a host must not delete the record of what was
deployed to it or of the database that ran on it, and must delete the configuration that only meant anything on
it.

#### Scenario: Removing a host leaves its deployment history in place
- **WHEN** a host is removed
- **THEN** `deployments` rows naming it as `host_id` are unchanged

#### Scenario: Removing a host cascades away configuration keyed by it through a real foreign key
- **WHEN** a host is removed
- **THEN** `events` and `domains` rows that hold a foreign key on that host's id are affected according to that
  foreign key, unlike `deployments` and `databases`

### Requirement: A webhook secret and database and storage credentials are sealed like a variable's value

`applications.hook_secret` SHALL be `bytea` and SHALL hold the sealed webhook secret — the same nonce and
AES-256-GCM as a variable's value, under the same per-organization key — and SHALL be NULL for an application
with no hook. `databases.credentials_ciphertext` and `storage_targets.secret_ciphertext` SHALL be sealed the
same way and for the same reason: a connection URL is the password and a request signature is keyed by the
access key, so a SHA-256 of either would be useless.

#### Scenario: An application with no webhook has a NULL hook secret
- **WHEN** an application has no webhook configured
- **THEN** `applications.hook_secret` is NULL

### Requirement: A backup target that still has recorded backups cannot be deleted

`backups.target_id` and `backup_schedules.target_id` SHALL restrict rather than cascade — a target whose
backups are still recorded cannot be deleted, because the rows would name objects nothing could find again.

#### Scenario: Deleting a storage target with recorded backups is refused
- **WHEN** a storage target is still named by one or more rows in `backups` or `backup_schedules`
- **THEN** deleting the storage target is refused

### Requirement: A snapshot writes in one round trip because row-level security refuses `COPY FROM`

A unit, container, process or listener snapshot SHALL be written as one `INSERT ... SELECT ... FROM
unnest(...)` over one array per column: one round trip for a host's hundreds of units, as `COPY` was, but an
INSERT — PostgreSQL refuses `COPY FROM` on a table with row-level security outright.

#### Scenario: A host's hundreds of units are written in one round trip
- **WHEN** a host's report carries hundreds of units
- **THEN** the store writes them with one `INSERT ... SELECT ... FROM unnest(...)` statement rather than one
  insert per unit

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
28. `030_two_factor.sql` — six columns on `users` (`totp_secret_ciphertext`, `totp_enabled`, `totp_started_at`,
    `totp_last_step`, `totp_failures`, `totp_locked_until`), a check that `totp_enabled` implies a secret, and
    `recovery_codes`, keyed on (`user_id`, `code_hash`) with `user_id` cascading; above tenancy, so no `org_id`, no
    row-level security and no policy, and every addition nullable or defaulted so the previous release still
    serves
29. `031_application_health.sql` — `health` (`TEXT NOT NULL DEFAULT ''`), `exit_code` (`INTEGER`) and
    `restart_policy` (`TEXT`) on `containers`, snapshot columns like the others; a unique index on
    `applications (org_id, id)`; `application_id` on `checks`, nullable, with a composite foreign key on
    (`org_id`, `application_id`) to it, `ON DELETE SET NULL (application_id)` because a plain `SET NULL` would null
    `org_id`. Every statement is guarded, so the file may run twice
30. `032_engine_metrics.sql` — `engine_targets`, `postgresql_samples`, `nginx_samples` and their `_5m` and `_1h`
    rollups, each with `org_id`, forced row-level security and 002's own policy, every `target_id` and `host_id`
    cascading; the check constraint on `alert_rules.metric` replaced by one listing the fourteen metric names
31. `033_project_access.sql` — `project_members`, with `org_id`, forced row-level security and 002's own policy, a
    check on `role`, and three cascading foreign keys; `project_id` on `tokens`, nullable and cascading with its
    project; `last_output` (`TEXT NOT NULL DEFAULT ''`) on `application_tasks`, what the last run printed, at most
    2000 bytes; and one statement that empties `output` in stored `runbook_runs.results` whose step kind is
    `run_application_task`, `deploy_application` or `rollback_application`. Every statement is guarded, so the
    file may run twice, and nothing in it takes what the previous release needs
32. `034_mcp_oauth.sql` — `oauth_clients`, above tenancy, and `oauth_codes`, with `org_id`, forced row-level
    security and 002's own policy; five nullable columns on `tokens` (`client_id`, `user_id`, `refresh_hash`,
    `refresh_family_hash`, `refresh_expires_at`), a check that `client_id` and `user_id` are null together, and
    unique partial indexes on the two refresh hashes. Every statement is guarded, and every addition is null for
    the rows that exist, so the previous release serves on the migrated schema
33. `035_stack_revision.sql` — `databases.stack_revision` and `hosts.tunnel_stack_revision`, each
    `INTEGER NOT NULL DEFAULT 1`; every statement is guarded and only adds
34. `036_more_databases.sql` — replaces the check on `databases.engine` so that it accepts `mariadb` beside
    `postgresql`, `mysql` and `redis`; dropping and adding the one constraint leaves one check whenever the file
    runs
35. `037_cloud_server_placement.sql` — `project_id` and `environment_id` on `cloud_servers`, nullable `TEXT`
    foreign keys that set null with the project or the environment
36. `038_previews.sql` — `preview_settings` and `previews`, each with `org_id` and forced row-level security;
    neither holds a sealed value, and no existing column changes
37. `039_secrets_keys.sql` — `secrets_keys`, the hub's data keys and recovery key each wrapped under the key the
    operator places; a hub with no row is in direct mode, and no existing table gains a column

Migration numbers 012 and 018 are absent from this list: 018 is in flight on another branch, and the migration
runner applies whatever files exist, in name order, whatever the gap in the numbering.

#### Scenario: The migration runner applies whatever files exist, in name order, despite a gap in numbering
- **WHEN** a migration number such as 012 or 018 has no corresponding file present
- **THEN** the migration runner applies every migration file that does exist, in name order
- **AND** it does not fail or wait for the missing number

### Requirement: A user's second factor is six columns and a table of hashed recovery codes

One migration, the next unused number when the change is built, SHALL add these columns to `users` and create
`recovery_codes`:

| Table | Column | Type | Holds |
|---|---|---|---|
| `users` | `totp_secret_ciphertext` | `BYTEA`, NULL when there is none | the sealed TOTP secret |
| `users` | `totp_enabled` | `BOOLEAN NOT NULL DEFAULT FALSE` | whether a code is asked for at sign-in |
| `users` | `totp_started_at` | `TIMESTAMPTZ`, NULL when there is none | when an unconfirmed secret was made; it expires ten minutes later |
| `users` | `totp_last_step` | `BIGINT NOT NULL DEFAULT 0` | the 30-second step number of the last code accepted |
| `users` | `totp_failures` | `INTEGER NOT NULL DEFAULT 0` | consecutive wrong values at the second step |
| `users` | `totp_locked_until` | `TIMESTAMPTZ`, NULL when not locked | until when the second step refuses every value |
| `recovery_codes` | `user_id` | `TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE` | whose code it is |
| `recovery_codes` | `code_hash` | `TEXT NOT NULL` | hex HMAC-SHA256 of the normalised code |
| `recovery_codes` | `used_at` | `TIMESTAMPTZ`, NULL while unused | when it was used |

`recovery_codes` SHALL have the primary key `(user_id, code_hash)`. A check constraint on `users` SHALL refuse a
row whose `totp_enabled` is true and whose `totp_secret_ciphertext` is NULL. Every addition is nullable or has a
default, so the previous release SHALL still serve on the migrated schema.

Accepting a TOTP code SHALL be `UPDATE users SET totp_last_step = $2 WHERE id = $1 AND totp_last_step < $2`, and using
a recovery code SHALL be an `UPDATE` of `used_at` that matches only `used_at IS NULL`; each SHALL be accepted only
when it changes exactly one row. Reserving an attempt at the second step SHALL be one `UPDATE`, made before the value
is checked, that matches only a user whose `totp_locked_until` is NULL or past, adds one to `totp_failures` and sets
`totp_locked_until` by the schedule in the organizations spec. An attempt whose value could not be checked because the
store failed SHALL be given back by one `UPDATE` that matches only while `totp_failures` is still the count the
reservation returned, subtracts one and ends the lock that reservation started. Confirming an enrolment SHALL end the
user's sessions in the same transaction that sets `totp_enabled`.

#### Scenario: An enabled second factor with no secret is refused
- **WHEN** a statement sets `totp_enabled` to true on a user whose `totp_secret_ciphertext` is NULL
- **THEN** the database refuses it

#### Scenario: Deleting a user deletes their recovery codes
- **WHEN** a `users` row is deleted
- **THEN** its `recovery_codes` rows are gone

#### Scenario: A step is recorded once
- **WHEN** the same step is recorded twice for one user
- **THEN** the first statement changes one row and the second changes none

### Requirement: A TOTP secret is sealed under a key derived per user

`users.totp_secret_ciphertext` SHALL hold the secret sealed with AES-256-GCM under a key derived from the
master key by HKDF-SHA256 with salt `machinator/two-factor/v1` and info `user <id>`, with a fresh random 12-byte
nonce stored in front of the ciphertext and the user id as the additional data. The master key SHALL be the
configured secrets key on a hub in direct mode and the `active` data key on a hub in wrapped mode, where an
open also tries the `previous` one (`security` spec). A ciphertext moved onto another user's row SHALL fail to
open with `store.ErrDecrypt`. The key is per user, not per organization, because a user belongs to several
organizations or to none. No read SHALL return the secret in clear except the one that checks a code and the
one that shows it at enrolment.

#### Scenario: A secret copied to another user does not open
- **WHEN** one user's `totp_secret_ciphertext` is read under another user's id
- **THEN** opening it fails with `store.ErrDecrypt`

#### Scenario: Sealing without a key
- **WHEN** a secret is sealed on a store with no secrets key
- **THEN** the store refuses, and nothing is written

#### Scenario: A secret sealed before a rotation is read during it
- **WHEN** a TOTP secret was sealed under the data key that is now `previous`
- **THEN** it opens, and a code checked against it is accepted

### Requirement: A recovery code is stored as a keyed hash

`recovery_codes.code_hash` SHALL be the hex HMAC-SHA256 of the normalised code under the recovery key. On a hub
in direct mode that key is derived from the configured secrets key by HKDF-SHA256 with salt
`machinator/two-factor/v1` and info `recovery codes`. On a hub in wrapped mode it is the `active` recovery key
of `secrets_keys`, used as it is: the move to wrapped mode stores that same derivation, not the key it was
derived from (`security` spec). It is the one exception to "a secret is stored as its hex SHA-256" in the direction of
more, not less: a
recovery code is typed by a person and so is shorter than a token, and the key keeps a stolen table from being
searched. A candidate SHALL be found by computing the same value and matching the row; the store SHALL refuse
to make or check a code with no secrets key.

#### Scenario: The same code under another key does not match
- **WHEN** a code stored under one secrets key is checked on a store using another
- **THEN** it is not found

#### Scenario: The stored value is not the plain SHA-256
- **WHEN** a recovery code is stored
- **THEN** `code_hash` differs from the hex SHA-256 of the code

#### Scenario: A code stored in direct mode is checked in wrapped mode
- **WHEN** a code is stored on a direct hub, the hub moves to wrapped mode, and the code is checked
- **THEN** it is found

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
