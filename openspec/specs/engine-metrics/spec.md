# engine-metrics Specification

## Purpose
Engine metrics are what a program on a host says about itself: PostgreSQL's connections, cache and
replication, nginx's connections and requests. This capability defines the closed vocabulary of engines, the
collectors that read them and the seam a test drives them through, where each one's credential comes from and
where it must never come from, what each collects, the tables that hold it, and what is deliberately not here.

This capability was proposed under the change name `engine-metrics`; the thing itself is called an **engine**,
the word the `databases` spec already uses for PostgreSQL, MySQL and Redis, because CLAUDE.md keeps *check*
for an HTTP probe and *unit* for what systemd calls a service, and a third word for either would be a second
name for one concept.

## Requirements

### Requirement: The engine vocabulary is closed and widened only by a change that proposes it

`model.EngineKind` SHALL be exactly `postgresql` and `nginx`, checked in Go and in the database by a check
constraint on `engine_targets.kind`. `postgresql` SHALL be spelled as the `databases` spec spells it and not
`postgres`, so one engine has one name across the record.

A third engine SHALL require a new constant, the check in the next migration, its own collector and sample
table, and a change that proposed it and was archived in the commit that shipped it — the same rule the three
database engines are held to.

#### Scenario: An unknown engine kind is submitted
- **WHEN** an engine target is created with a kind other than `postgresql` or `nginx`
- **THEN** it is refused, in Go and again by the database's own check constraint

### Requirement: Each engine is a collector reading through a seam, and absence is never an error

Every engine collector SHALL live in `internal/collect` and SHALL read through a seam it is given, exactly as
`collect.Systemd` takes a `collect.Runner` and `collect.Docker` takes a dial function, so a test drives it
with fixtures and never touches a real engine:

| Engine | Seam | Satisfied by |
|---|---|---|
| `postgresql` | a `Queryer` — one method taking a context and a constant SQL string, answering rows of strings | a `psql` exec inside a managed database's container over the Docker socket, or a `pgx` connection to an operator-supplied URL |
| `nginx` | an HTTP getter — one method taking a context and a URL, answering the body | `net/http` against the configured `stub_status` URL |

A collector whose engine is not there — no such container, no listener on that URL, a connection refused, a
`stub_status` that answers 404 — SHALL report that absence on the report rather than failing it: the sample it
produces SHALL carry `present` false and no numbers, exactly as `Report.Systemd` and `Report.Docker` report
absence today. A collector SHALL be bounded at 5 seconds per target and SHALL skip a target that outruns it,
logged at Debug, rather than delaying the report.

Both real implementations that open a connection — the `pgx` one and the HTTP getter — SHALL open it through a
dial function they are given, never through the process's own network: an agent passes its own dialer, and
SSH mode passes the SSH client's `Dial`, so an engine on a host reached over SSH is reached from that host and
a URL an operator supplied is never dialled from the hub's own network. The HTTP getter SHALL follow no
redirect and SHALL read at most 4096 bytes of body. The `psql` exec SHALL go through the Docker socket's own
exec endpoints in `internal/collect`, its argv sent as separate values.

The `pgx` connection SHALL be built from the target's URL and nothing else. `pgx` otherwise fills what a URL
leaves out from the process's `PG*` environment, a service file and a password file, which on an agent's host
are exactly the credentials the next requirement forbids reading; so a URL SHALL be accepted only when it
names a user, a non-empty password and a host, the hub SHALL store it with the port, the database and
`sslmode` made explicit (`5432`, the user's name and `prefer` where the operator left them out), and no other
query parameter SHALL be accepted. That is not enough on its own, because `pgx` reads the environment while it
parses: the connection's configuration SHALL therefore be parsed with every `PG*` environment variable of the
process set aside for the length of the parse and restored after, and with the password file, the client
certificate, key and root certificate defaults of the user's home directory switched off, so that no variable and
no file on the host can change a setting the URL carries, add one it does not, or make a target fail — a
`PGSERVICE` naming a file that does not exist included. The session SHALL be opened with
`default_transaction_read_only` on.

The queries a collector runs SHALL be constants in its own source. No value from a request, a row or a label
SHALL ever be part of a SQL string or a URL path; a target names which connection to use and nothing about
what is asked over it.

`pgx` is already one of the three dependencies on record, and the hub and the agent are one binary, so a
PostgreSQL collector adds no library. Nothing here changes `go.mod`.

#### Scenario: A host has no PostgreSQL at all
- **WHEN** an engine target of kind `postgresql` names a container that is not on the host
- **THEN** the sample carries `present` false and no numbers, and the report still succeeds

#### Scenario: nginx answers 404 on the status URL
- **WHEN** the configured `stub_status` URL answers 404, because the module is not exposed
- **THEN** the sample carries `present` false and the report still succeeds

#### Scenario: A URL leaves the password out
- **WHEN** an engine target is set with `postgres://monitor@db.internal/app`
- **THEN** it is refused with `url must carry a user, a password and a host`, so nothing is left for a password
  file or the agent's environment to supply

#### Scenario: A host reached over SSH has a URL target
- **WHEN** the hub collects an engine target with a URL on a host it reaches over SSH
- **THEN** the connection is dialled through the SSH connection to that host, never from the hub's own network

#### Scenario: A collector is driven by a test
- **WHEN** an engine collector is exercised in a test
- **THEN** it is given a seam that answers from fixtures, and no real engine is contacted

### Requirement: A managed database needs no credential, and a discovered engine's is supplied, never scraped

An engine target SHALL name how the engine is reached, and there are exactly two ways:

- **A managed database.** The target names the database by its id, and the agent reaches it the way
  `backup_database` already does: a `docker exec` into `machinator-db-<id>`, running the engine's own client
  as the superuser the image trusts over its local socket. **No credential travels and none is stored**: the
  hub already holds the sealed connection URL for the one read that hands it to a person, and that path is
  not this one.
- **An engine the operator happens to run.** The target names a read-only connection URL the operator
  supplied. It SHALL be sealed exactly as a variable's value is — AES-256-GCM under the organization's
  derived key, the organization id as the additional data — and it SHALL NEVER be returned by any read, any
  tool or the dashboard, the same rule a database's connection URL is under.

Machinator SHALL NOT obtain a credential any other way. It SHALL NOT read a password out of a container's
environment, out of a `.env` on the host, or out of a configuration file it happened to find, even though a
person with a shell on that host could: a credential machinator was not handed is one nobody agreed it should
hold, and a superuser password taken from an environment is the largest possible version of that mistake. The
URL an operator supplies SHALL be documented as needing only `pg_monitor`, which is what every query below
reads.

What machinator MAY do is notice: the hub SHALL mark a host as looking like it runs an engine when a container
carries an image name beginning `postgres` or a unit named `postgresql.service` is active, and the dashboard
SHALL offer to add a target for it. Nothing is collected from a noticed engine until a URL is supplied.

#### Scenario: A managed database is read
- **WHEN** an engine target names a managed database by id
- **THEN** the agent execs into that database's own container and no credential is sent to the host or stored
  for it

#### Scenario: An operator supplies a connection URL
- **WHEN** an operator sets an engine target with a connection URL
- **THEN** it is sealed like a variable's value and is never returned by any read, tool or page

#### Scenario: The agent's environment carries PostgreSQL variables
- **WHEN** the agent runs with `PGHOST`, `PGPASSWORD`, `PGPASSFILE`, `PGSSLROOTCERT`, `PGOPTIONS` or `PGSERVICE`
  set
- **THEN** a URL target connects to the URL's own host with the URL's own password and settings, and none of the
  variables reaches the connection or makes the target fail

#### Scenario: A PostgreSQL container with a password in its environment is present
- **WHEN** a host runs a PostgreSQL container carrying its password in its own environment
- **THEN** machinator collects nothing from it until an operator supplies a URL, and never reads that password

#### Scenario: A host looks like it runs PostgreSQL
- **WHEN** a host reports a container whose image begins `postgres`, or an active `postgresql.service` unit
- **THEN** the hub marks it as an engine an operator may add a target for, and collects nothing yet

### Requirement: The host's engine configuration is sent as one command and held in memory only

`configure_engines` SHALL be a `model.CommandKind` whose Target is the constant `engines` and whose payload is
the **whole** of that host's engine configuration, rendered by the hub — the same shape `configure_proxy`
takes, for the same reason: a host's configuration is one thing the hub owns, not a sequence of edits the host
has to have received in order.

The agent SHALL hold the configuration **in memory only** and SHALL NOT write a credential to the host's
disk. That is the deliberate difference from `configure_proxy`, whose rendered Caddyfile is not a secret; the
cost is one command per host after an agent restart, and the alternative is a connection URL sitting in a
file for as long as the host lives.

Because the agent forgets, the hub has to be able to tell that it has. The payload SHALL carry a `revision`:
16 hex characters, the head of a SHA-256 over each target's id, kind, name, database id and stored ciphertext
in id order — nothing a secret can be recovered from, since a ciphertext is not one — and the empty string for
a host with no targets. Every report SHALL carry `engines_revision`, the revision of the configuration the
agent holds, omitted while it holds none. The hub SHALL queue `configure_engines` whenever a host's engine
targets change, and whenever a report's `engines_revision` differs from the revision of the targets the hub
holds for that host — which is what an agent that restarted reports, however briefly it was gone; "the host
went offline and came back" is not the test, because an agent restarts faster than a host goes offline.

The hub SHALL NOT queue a second `configure_engines` for a host while one is outstanding, and after one an agent
took fails or goes unanswered, it SHALL wait 10 minutes before sending the same revision again, so an agent that has
a fault costs one command every 10 minutes and not one per report. A send the agent **accepted** owes no wait: an agent
that took the configuration and then restarted reports an empty `engines_revision` and SHALL be sent it again at
once, since every minute of delay is a minute with no engine sample. A command that timed out and was withdrawn from
the queue before any agent took it, like one for a host that was not reporting, was never tried and owes no wait
either. An agent that **cannot** take the command is another matter, because the command carries the opened URL and
a refusal that cannot change should not be answered with it forever: once an agent refuses a revision as
monitor-only or as an unknown command kind — one built before this — the hub SHALL NOT send that revision to that
host again until the host's targets change (a new revision), or the host's report echoes a non-empty
`engines_revision`, or the report's `agent_version` differs from the one the refusal came from. A refusal of any
other kind, and a command that goes unanswered, keeps the 10-minute wait. A monitor-only agent SHALL refuse
`configure_engines` as it refuses every kind but the four log kinds, so a monitor-only host has no engine metrics;
that is what monitor-only means.

The report SHALL carry `engines`: one `EngineSample` per target the agent holds, omitted while it holds none.
An `EngineSample` is `{target_id, kind, at, present, postgresql, nginx}`, where exactly the object named by
`kind` is set when `present` is true and neither is when it is false; the same shape is what the metrics
route answers. Ingest SHALL store a sample only when its `target_id` is a target of the reporting host, of
that kind, in that host's organization, and SHALL drop any other, logged at Debug: a report is not trusted to
name its own rows.

An agent with no engine configuration SHALL collect no engine samples and SHALL say nothing about it. A host
reached over SSH SHALL be configured and collected exactly as an agent host is, since SSH mode runs the same
collectors.

#### Scenario: A host's engine targets change
- **WHEN** an engine target is added, changed or removed for a host
- **THEN** the hub queues one `configure_engines` command carrying that host's whole engine configuration

#### Scenario: An agent restarts
- **WHEN** an agent restarts and reports again, carrying no `engines_revision`, for a host that has targets
- **THEN** the hub queues `configure_engines` for it, since the agent holds the configuration in memory only
- **AND** it does so even though the host never went offline

#### Scenario: An agent that took the configuration restarts
- **WHEN** a host's agent answered `configure_engines` successfully and its next report, with no time passed,
  carries no `engines_revision`
- **THEN** the hub queues `configure_engines` again at once, with no 10-minute wait

#### Scenario: An agent cannot take the command
- **WHEN** a host's agent answers `configure_engines` with a failure, or does not answer
- **THEN** the hub does not send that revision again for 10 minutes

#### Scenario: An agent refuses the command as one it cannot take
- **WHEN** a host's agent answers `configure_engines` as monitor-only or as an unknown command kind
- **THEN** the hub does not send that revision again, however many reports follow
- **AND** it sends again when the host's targets change, when a report echoes an `engines_revision`, or when
  the report's `agent_version` changes

#### Scenario: A report names a target that is not the host's
- **WHEN** a report's `engines` carries a `target_id` belonging to another host or another organization
- **THEN** that sample is dropped and nothing is stored for it

### Requirement: The PostgreSQL collector reads eight things, counters cumulative and ratios per interval

For each `postgresql` target the collector SHALL produce, per report cycle:

| Field | What it is |
|---|---|
| `connections_used` | current client connections: `count(*)` over `pg_stat_activity` where `backend_type = 'client backend'`, since background processes hold no `max_connections` slot |
| `connections_max` | the engine's own `max_connections` |
| `database_bytes` | the summed size of every database the engine holds |
| `xact_commit` | transactions committed, cumulative since the statistics were last reset |
| `xact_rollback` | transactions rolled back, cumulative on the same clock |
| `cache_hit_ratio` | block hits over block reads plus hits, **over the interval since the previous sample**; absent on the first sample of a run, over an interval with no block traffic and when the counters went back |
| `replication_lag_seconds` | seconds behind the primary when the engine is a replica, 0 otherwise, beside `is_replica` |
| `longest_query_seconds` | the age of the oldest query in `active` state, 0 when nothing is running |

`xact_commit` and `xact_rollback` SHALL stay cumulative counters, as `Sample.NetRx` does, and whoever plots
them derives the rate. `cache_hit_ratio` SHALL be the interval ratio rather than the lifetime one, computed
from the previous reading the collector keeps for that target, exactly as host CPU percent is the delta of
two readings. Where there is no interval to measure — the first sample of a run, an interval in which no block was
hit or read, counters that went back — the ratio SHALL be **absent** (the key omitted on the wire, `NULL` in the
tables), never 0 and never the previous interval's: a 0 is a false reading that drags averages and fires a
`postgresql.cache_hit_ratio` rule after every agent restart. Absence SHALL be skipped by every average, minimum and
maximum of a rollup or a bucketed read, drawn as a gap, and SHALL leave a rule on the ratio not evaluated, never
cleared. A lifetime ratio is a number that stops moving after a week of uptime and hides the afternoon that caused
the incident.

`is_replica` SHALL come from the engine itself, so a replica promoted while machinator watched stops
reporting a lag rather than reporting a stale one.

#### Scenario: The first sample after the agent starts
- **WHEN** an engine collector produces its first PostgreSQL sample of a run
- **THEN** `cache_hit_ratio` is absent, since there is no previous reading to diff against

#### Scenario: An interval in which nothing was read
- **WHEN** no block was hit or read since the previous sample
- **THEN** `cache_hit_ratio` is absent, not the previous interval's value

#### Scenario: Background processes
- **WHEN** a PostgreSQL target runs background processes beside its client connections
- **THEN** `connections_used` counts the client connections only

#### Scenario: The engine is not a replica
- **WHEN** a PostgreSQL target is not a replica
- **THEN** `is_replica` is false and `replication_lag_seconds` is 0

#### Scenario: Nothing is running
- **WHEN** no query on the engine is in `active` state
- **THEN** `longest_query_seconds` is 0

### Requirement: The nginx collector reads stub_status and treats a refusal as absence

For each `nginx` target the collector SHALL fetch the target's status URL — the operator's own, or the default
`http://127.0.0.1/nginx_status` when none was set — and SHALL parse `stub_status`'s fixed output into:

| Field | What it is |
|---|---|
| `active_connections` | connections open now |
| `accepted` | connections accepted, cumulative |
| `handled` | connections handled, cumulative |
| `requests` | requests served, cumulative |
| `reading` | connections whose request headers are being read |
| `writing` | connections whose response is being written |
| `waiting` | idle keep-alive connections |

`accepted`, `handled` and `requests` SHALL stay cumulative, like every other counter. A URL that refuses the
connection, answers 403 or 404, or answers a body `stub_status`'s format does not describe SHALL be reported
as absence — `present` false — and never as an error: `stub_status` is a module an operator has to expose, and
a host that has not exposed it is a host machinator has nothing to say about, not a host that is broken.

The default URL SHALL be probed on a host with an nginx target and nothing configured, so the common case
takes no configuration; the fact that it is probed and may simply be refused SHALL be stated where a target is
created. An nginx target set without a URL SHALL be stored with `url_ciphertext` null, which means the
default, so the common case needs no secrets key either. An nginx URL that is given SHALL be `http` or `https`
with a host, and SHALL be refused otherwise with `url must be an http or https URL`.

#### Scenario: stub_status is not exposed
- **WHEN** the status URL answers 403, 404, or a body that is not `stub_status`'s format
- **THEN** the sample carries `present` false, and nothing is recorded as an error

#### Scenario: A target sets no URL
- **WHEN** an nginx target is created without a URL
- **THEN** `http://127.0.0.1/nginx_status` is probed, and absence is the answer when it is refused

### Requirement: Engine samples get their own tables, the three tiers and the same two tickers

The next unused migration SHALL create:

| Table | Holds |
|---|---|
| `engine_targets` | id (8 hex), org_id, host_id, kind (`postgresql`\|`nginx`), name, database_id (nullable), url_ciphertext (nullable), created_at; unique on (host_id, name) |
| `postgresql_samples` | org_id, host_id, target_id, at, present, connections_used, connections_max, database_bytes, xact_commit, xact_rollback, cache_hit_ratio (nullable), is_replica, replication_lag_seconds, longest_query_seconds; indexed on (host_id, target_id, at) and on org_id |
| `nginx_samples` | org_id, host_id, target_id, at, present, active_connections, accepted, handled, requests, reading, writing, waiting; indexed on (host_id, target_id, at) and on org_id |
| `postgresql_samples_5m`, `postgresql_samples_1h` | org_id, host_id, target_id, at, the raw table's own columns averaged, plus min and max of connections_used and cache_hit_ratio (the ratio and its extremes nullable); primary key (org_id, host_id, target_id, at) |
| `nginx_samples_5m`, `nginx_samples_1h` | org_id, host_id, target_id, at, the raw table's own columns averaged, plus min and max of active_connections; primary key (org_id, host_id, target_id, at) |

Every one of them SHALL be a tenant table like every other: `org_id NOT NULL`, `ROW LEVEL SECURITY`, `FORCE
ROW LEVEL SECURITY` and one policy, so the schema test in `internal/hub/store` passes them without being told
about them, and every query SHALL go through the organization-scoped handle. `engine_targets.database_id` and
`url_ciphertext` SHALL be checked so that a `postgresql` target sets exactly one of the two — it is either a
managed database or a supplied URL and never both — and an `nginx` target sets no `database_id` and may set
`url_ciphertext` or leave it null for the default URL; the database is what says so rather than the code that
happens to write it.

`engine_targets.host_id` SHALL reference `hosts(id)` and `database_id` SHALL reference `databases(id)`, both
`ON DELETE CASCADE`, and each sample table's `target_id` SHALL reference `engine_targets(id) ON DELETE
CASCADE`: a target does not outlive its host or the database record it names, and a series does not outlive
its target. A target's `name` SHALL pass `model.ValidName`, since it is a path segment.

A rollup row's `present` SHALL be true when any raw sample in its bucket was present, its averages, minima
and maxima SHALL be taken over the present samples only, and a bucket with none present SHALL be stored with
`present` false and zeros — so an outage shorter than a bucket does not drag an average toward zero, and one
longer than a bucket is still a row that says so. `is_replica` SHALL be true when any present sample said so.

Retention SHALL be the three windows already on record — raw past `retention`, 5-minute rollups past
`retention_5m`, hourly past `retention_1h` — deleted by the same hourly ticker, and the rollups SHALL be built
by the same five-minute ticker, resuming from `rollup_marks` rows keyed by the new destination table names.
Nothing new deletes and nothing new rolls: two more series join the tickers that exist.

A sample whose `present` is false SHALL be stored: a gap and a "the engine went away" are different facts,
and a chart that cannot tell them apart is a chart that hides an outage.

#### Scenario: Raw engine samples age past retention
- **WHEN** rows in `postgresql_samples` or `nginx_samples` are older than `retention`
- **THEN** the hourly retention ticker deletes them, exactly as it deletes raw host samples

#### Scenario: An engine target names both a database and a URL
- **WHEN** an engine target row sets both `database_id` and `url_ciphertext`
- **THEN** the database refuses it

#### Scenario: An engine stops answering
- **WHEN** an engine that was answering stops
- **THEN** samples keep being written with `present` false rather than stopping altogether

### Requirement: Engine targets and series are reached through the API, MCP and the dashboard

The API SHALL serve, registered in `internal/hub/api/table.go` like every other route:

| Method and path | Scope | Returns |
|---|---|---|
| `GET /api/hosts/{host}/engines` | read | `[EngineTarget]` with each one's latest sample; never a URL |
| `POST /api/hosts/{host}/engines` | act | the `EngineTarget`, an upsert by name: 201 on create, 200 on replace; body `{kind, name, database, url}`, a `postgresql` target exactly one of `database` and `url`, an `nginx` target no `database` and an optional `url` |
| `DELETE /api/hosts/{host}/engines/{engine}` | act | 204 |
| `GET /api/hosts/{host}/engines/{engine}/metrics?since=1h&step=60` | read | `[EngineSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |

and MCP SHALL serve four tools:

| Tool | Scope | Input |
|---|---|---|
| `list_engines` | read | `host` (optional); each target with its latest sample, never a URL |
| `engine_metrics` | read | `host`, `engine`, `since` (default `1h`), `step_seconds` (default 60) |
| `set_engine` | act | `host`, `kind`, `name`, and for `postgresql` exactly one of `database` and `url`, for `nginx` no `database` and an optional `url`; an upsert by name |
| `remove_engine` | act | `host`, `engine` |

`{engine}` is the target's name, which is unique per host. An `EngineTarget` SHALL be `{id, host_id, kind,
name, database_id, created_at, latest}`: `database_id` the empty string for a target reached by URL, `latest`
the newest `EngineSample` or `null` before the first one, and no key for a URL at all.

Setting a target SHALL be an upsert by name, as the tool's name says: `POST` for a name the host does not have
creates it and answers 201; for a name it has, with the same `kind`, it replaces how the target is reached,
keeps its id and its series, and answers 200; with a different `kind` it SHALL be refused with 400 `engine
<name> is a <kind> target; remove it to change its kind`, because the two kinds' series live in different
tables. For `postgresql` exactly one of `database` and `url` SHALL be given, `database` naming a managed
PostgreSQL database on that host by id or name — any other engine's, or one on another host, is refused with
`database <name> is not a postgresql database on this host`. For `nginx`, `database` SHALL be refused and
`url` is optional. A `url` that is given SHALL be refused with `no secrets key configured` when the hub has
none, exactly as a variable's value is; a managed database and an nginx target with no URL need none.

Each route SHALL have exactly one tool and each tool one route, with the same scope, so the parity test the
`mcp` spec requires passes with four new rows and no new exception: `list_engines` with a `host` mirrors the
route, and without one answers every host's targets through the same `Service` method. None of the four
answers before its work is done, so none sends a progress notification. Adding the four tools SHALL be
accompanied by the recount the `mcp` spec's tool total requires.

`engine_metrics` SHALL follow `get_metrics`'s own exception: its structured output stays the bare array of
samples and the tier it read from is stated in the result's text content. The two act tools and the two act
routes SHALL check the `act` scope and write an `action` event naming the actor, its Subject the target's
name and its message never carrying a URL. A `{host}` or target in another organization SHALL answer 404.

The host page SHALL chart a target's series from `/ui/hosts/{host}/engines/{engine}/metrics.json` behind the
same session as the page, uPlot like every other chart, and SHALL show a `present` false stretch as a gap that
is labelled rather than as missing data. It SHALL name each line of a chart by the label the metrics JSON gives its
series (`connections used`, `active` and so on), never leave it blank. It SHALL list the host's targets, and for an
owner, admin or operator
SHALL offer a form to set one and a button to remove one, both through `Service` and both leaving the same
`action` event; a viewer SHALL see the list and the charts and neither control. The form's URL field SHALL be
a password input and SHALL never be filled from a stored value.

A host looks like it runs PostgreSQL — see "A managed database needs no credential" — when the last path
segment of a running container's image name begins `postgres`, or a unit named `postgresql.service` is
`active`. The host page SHALL say so above the form while the host has no `postgresql` target, and nothing
else reads it.

#### Scenario: A host has no engine targets
- **WHEN** `GET /api/hosts/{host}/engines` is called for a host with none
- **THEN** it answers `[]`, never `null`

#### Scenario: A target is set twice under one name
- **WHEN** `POST /api/hosts/{host}/engines` names a target the host already has, with the same kind
- **THEN** it answers 200 with the same id, how the target is reached is replaced, and its series is kept

#### Scenario: A viewer opens a host with engine targets
- **WHEN** a viewer opens the host page of a host with an engine target
- **THEN** they see the target and its charts, and no form and no remove button

#### Scenario: A read tries to get a connection URL back
- **WHEN** an engine target created with a URL is listed or read, through the API, a tool or the dashboard
- **THEN** no URL is returned by any of them

### Requirement: MySQL, Redis and log parsing are deliberately not here

This change SHALL add no MySQL collector, no Redis collector and no log parsing, and none of the three is an
oversight:

- **MySQL and Redis** are two more constants, two more collectors and four more tables each, and they land the
  way a further database engine lands — by demand, in a change that proposes it. Two engines are enough to prove the
  seam holds for something that is not a database, which is what `nginx` is here for.
- **Log parsing** is a different capability, not a bigger version of this one: a metric is a number an engine
  reports about itself, a log line is text somebody wrote, and turning the second into the first means
  patterns, a pattern language, and a place for somebody's regular expression to run on every host. Logs are
  read and followed today and that is what they do.

#### Scenario: Somebody asks for a MySQL engine
- **WHEN** MySQL or Redis metrics are wanted
- **THEN** they are a change that proposes the constant, the collector and the tables, the way a fourth
  database engine is

#### Scenario: Somebody asks for a metric derived from a log
- **WHEN** a metric is wanted that would have to come from parsing a log line
- **THEN** it is not part of this capability, and no pattern supplied by a caller runs on a host
