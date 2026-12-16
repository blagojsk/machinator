## Context

The proposal and the delta were drafted before `unit-and-container-lifecycle`, `mcp-parity` and
`mcp-progress-and-resources` shipped. This file records what was checked against master at 9e6cdba, what the
delta now says differently, and the decisions the tasks lean on. The change's own spec calls for one migration,
`032_engine_metrics.sql`; `031` is `application-health`'s, and the runner applies files in order whatever order
the two lines merge in.

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| `configure_engines` is queued again "on the host's first report after it comes back online" | whenever a report's `engines_revision` differs from the hub's | an agent restarts in seconds and a host goes offline after minutes; `Ingest` would never see `!prev.Online`, and the delta's own scenario "an agent restarts" could not pass |
| the report's shape for engine samples is not named | `engines` and `engines_revision` | the wire between agent and hub is a contract, and an older hub must be able to ignore both keys |
| an nginx target "without a URL" and a table check that exactly one of `database_id` and `url_ciphertext` is set | the check is per kind: `postgresql` exactly one, `nginx` no database and an optional URL, null meaning the default | as drafted the two rules contradict, and sealing the default would make the zero-configuration case need a secrets key |
| "a `pgx` connection to an operator-supplied URL" | built from the URL alone, parsed with every `PG*` variable of the process set aside and the home-directory defaults emptied, dialled through a given function | `pgx` fills gaps from `PG*` variables, a service file and `~/.pgpass`, which is the scraping the delta forbids; and SSH mode would otherwise dial from the hub |
| the rule vocabulary widens in Go | and in `alert_rules.metric`'s check constraint | `016_alert_rules.sql` lists the four host metrics in a `CHECK`; the owner said yes on 2026-12-12 |
| "four routes, four tools and a tool recount" | one tool per route, no new parity exception, no progress, 143 once `compose-stacks` is in | the parity test and the progress requirement now exist |
| `POST` creates, the tool is `set_engine` | an upsert by name: 201 on create, 200 on replace, a kind change refused | "set" promised it and the route did not say |
| a monitor-only agent is not mentioned | it refuses `configure_engines` | `refuseMonitorOnly` refuses every kind but the four log kinds, and its test fails for a kind nobody placed |
| "reads seven things" | eight | the table has eight rows |

## Decisions

**The engine configuration is one value behind one lock, written by `Execute` and read by `BuildReport`.**
CLAUDE.md: never write a host secret in clear; the delta: in memory only. `collect.Engines` holds the current
`model.EnginesSpec`, its revision and, per target id, the previous PostgreSQL block counters, under a mutex.
`Configure(spec)` replaces the spec and drops the counters of targets that are gone or changed; `Collect(ctx)`
copies the spec under the lock, releases it, and runs the targets at most 4 at a time, each under 5 seconds —
the bound `sampleContainers` already uses — so a slow engine never holds the lock or a `configure_engines`
waiting on it. `agent.Collectors` gains `Engines`, an interface of `Configure`, `Collect` and `Revision`; nil
means this build collects none. Rejected: a file under the agent's state directory, which is the connection
URL on disk the delta refuses.

**Revision, not presence.** The hub renders `revision` from the stored rows — id, kind, name, database id and
ciphertext, never the opened URL — and the agent echoes it. A SHA-256 over an opened URL would hand anyone who
can read a report a way to test guesses at a password; a ciphertext sealed with a fresh nonce changes whenever
the URL is set again and reveals nothing. Rejected: detecting a restart from `host_online` — it is not raised
for a restart. Rejected: re-sending on every report — a credential on the wire once per interval, for nothing.

**The re-queue guard is in memory, per host.** `Service` keeps, per host id, the revision it last sent, when,
and whether one is outstanding, beside `proxyLock`'s map and under its own mutex; `runEngineConfiguration`
follows `runProxyConfiguration`'s shape — a goroutine detached from the request, the per-host lock held across
the read and the send so the last change wins. A hub restart forgets the guard and sends once more, which is
harmless. Only a failed or unanswered send records the back-off: a successful one clears it, because an agent that
took the configuration and then restarted reports no revision and must be sent it at once. No table and no column:
the spec calls for none.

**A refusal that cannot change is remembered, one that can is waited out.** The guard also keeps, per host, the
revision an agent refused as `refused: this agent is monitor-only` or `unknown command kind …`, with the
`agent_version` of the report that was current. The two sentences move to `internal/model` as constants, so the
agent that writes them and the hub that matches them cannot drift. `Ingest` sends nothing while the host's
revision equals the refused one, and clears the mark when the targets' revision changes, when a report carries a
non-empty `engines_revision` (only an agent that took a configuration echoes one) or when `agent_version`
differs from the mark's. The wire already allows all three; nothing is added to the report. What it does not
see is a monitor-only agent restarted in full mode on the same version: it reads as monitor-only until a target
changes or the hub restarts, which is an operator's act and cheaper than the URL on the wire every 10 minutes.
Every other failure and an unanswered command keep the 10-minute wait. Rejected: a `monitor_only` key on the
report — a wire change to answer a case the three signals already cover.

**The URL travels as `BackupSpec`'s credentials already do.** `Command.Engines` carries the opened URL to the
agent over the connection the agent itself opened to the hub (CLAUDE.md: the agent only ever connects out).
The command is never stored and never logged with its payload; the `action` event names the target and
never the URL; the API, the tools and the page encode `EngineTarget`, which has no field for one.

**`pgx` gets a config with nothing left to default, and a dial function.** The hub validates and normalises
the URL at `SetEngine` (user, non-empty password, host, explicit port, database and `sslmode`; no other query
parameter), but that does not close the gap: `pgconn.ParseConfig` in pgx v5.11.0 (`pgconn/config.go`,
`ParseConfigWithOptions` and `parseEnvSettings`) merges defaults, then every `PG*` variable it maps, then the
string, so a setting the URL does not carry is taken from the process — `PGSSLCERT`, `PGSSLKEY`, `PGSSLROOTCERT`,
`PGSSLPASSWORD`, `PGOPTIONS`, `PGTARGETSESSIONATTRS`, `PGAPPNAME`, `PGTZ`, `PGCONNECT_TIMEOUT`, the protocol,
channel-binding and `PGREQUIREAUTH` settings, and `PGPASSFILE`, which a missing password is looked up in. With
`PGSERVICE` set it reads a service file too, and a bad one makes `ParseConfig` fail for every target. Defaults
reach in as well: `~/.pgpass`, and `~/.postgresql/postgresql.crt`, `.key` and `root.crt` when they exist. An
explicit key in the string wins over both, which is how the home-directory defaults are shut out — `passfile`,
`sslcert`, `sslkey` and `sslrootcert` are written into the keyword/value string, empty — but it cannot shut out
the service: a present `service` key, even empty, makes `ParseConfig` read a service file and fail. And a
`pgconn.Config` cannot be built by hand: `ConnectConfig` refuses one `ParseConfig` did not create.

So the parse itself is done with the environment's `PG*` settings absent. `collect` has one function, `parseURL`,
that under a package mutex lists `os.Environ()`, unsets every variable whose name begins `PG` (by prefix, not
from a list, so a variable a later pgx maps is covered without anyone noticing), calls `ParseConfig` on a
keyword/value string built from the URL's parsed fields with the four home-directory keys empty, and restores
what it unset in a `defer`. Only then does the collector set `Config.DialFunc` to the dial function it was
constructed with and the runtime parameter `default_transaction_read_only=on`. The parse runs once per
`Configure`, not per cycle: `Engines.Configure` builds each PostgreSQL target's queryer (and so parses its URL)
and keeps it with the target, an unchanged target keeps the one it had, and a URL that does not parse is reported
every cycle as the engine not answering (`present` false) without being parsed again. The process environment is
touched for the
length of one parse, never left changed; the one other reader in the process that could see a `PG*` variable
missing in that window is the hub's own pool, which parses `MACHINATOR_DATABASE_URL` once at start-up, before any
collector exists. Rejected: `t.Setenv`-style neutralising in the test only — production would still read the
environment. Rejected: unsetting `PG*` once at start-up in `internal/cli` — the hub's own database
configuration may rely on one. Rejected: a child process with an empty environment — a new hidden subcommand for
one parse. Rejected: trusting the normalised URL to leave no gap — it leaves every variable above. One
connection per target per cycle, closed after; a pool would hold a superuser-capable socket open for an
agent's lifetime. `go.mod` does not change: `pgx` is already the store's dependency and the agent is the same
binary. Rejected: shelling out to a host `psql` for a URL target — a URL in an argv is a credential in `ps`.

**SSH mode gets the same collectors with the SSH client's `Dial`.** `collect.NewEngines(dockerDial, netDial)`:
the agent passes `collect.UnixSocket` and a `net.Dialer`; `internal/hub/sshmode/remote.go` passes the dial
functions it already builds on `ssh.Client`. Nothing an operator typed is ever dialled from the hub's own
network, which would otherwise make a URL target a way to probe the hub's side of the firewall.

**A managed database is read by a Docker exec, not a host binary.** The Docker socket is reached from
`internal/collect` only (CLAUDE.md). `collect.Docker` gains a non-interactive exec — `POST
/containers/{id}/exec` with `Cmd` as an array, `POST /exec/{id}/start`, the multiplexed output read through
the `demux` that already exists, `GET /exec/{id}/json` for the exit code — beside the hijacked one
`terminal.go` has. The command is `psql -X -At -F <unit separator> -U <user> -d <user> -c <constant>`, the
container `model.DatabaseContainer(id)`. The user is the managed database's own name, which the hub wrote into
the container as `POSTGRES_USER` when it created it and which already passed the `databases` spec's name
rule; the collector checks it with `model.ValidName` again and passes it as its own argv element. The SQL is
a constant and no value from a row or a request is in it. This is the user and database `backup_database`'s
`pg_dump` already names (`internal/backup/engines.go`), without its `PGPASSWORD`: the image trusts its own
local socket, which is the delta's "no credential travels".

**One `EngineSample` shape on the report, in the store's reads and on the API.**

```json
{"target_id": "0a1b2c3d", "kind": "postgresql", "at": "2026-12-12T10:00:00Z", "present": true,
 "postgresql": {"connections_used": 12, "connections_max": 100, "database_bytes": 73400320,
   "xact_commit": 91822, "xact_rollback": 14, "cache_hit_ratio": 0.993, "is_replica": false,
   "replication_lag_seconds": 0, "longest_query_seconds": 0.4}}
```

`nginx` is the same with `{"active_connections", "accepted", "handled", "requests", "reading", "writing",
"waiting"}`. A rollup tier adds `min_connections_used`, `max_connections_used`, `min_cache_hit_ratio` and
`max_cache_hit_ratio`, or `min_active_connections` and `max_active_connections`, as added keys. `present`
false carries neither object. `cache_hit_ratio` (and its minimum and maximum) is a pointer in Go, omitted from the
JSON and `NULL` in the column when it is absent; the first sample of a run, an interval with no block traffic and a
counter reset have none, since a 0 or a carried-over value would be read as a measurement. The rollup and the
bucketed read use `AVG`, `MIN` and `MAX` over the present rows without the `COALESCE ... 0` the other columns get,
so a bucket with no ratio has none. Rejected: one flat object with every engine's fields — a third engine would
widen every sample of the first two.

`Command.Engines` is `{"revision": "…", "targets": [{"id", "kind", "name", "container", "user", "url"}]}`,
`container` and `user` set for a managed database and `url` for every other target, never both; `Report`
gains `"engines"` and `"engines_revision"`, both omitted when empty.
The Target is the constant `engines`, as `configure_proxy`'s is `proxy`.

**Rollups join the stages that exist.** `store/rollups.go` gains four destination-table constants and four
stages on the `rollupStage` list `RollupToFiveMinutes` and `RollupToHourly` already walk, grouped by
`target_id` under the per-host mark; `PruneAcrossOrganizations` gains the six sample tables. No new ticker.

**A rule on an engine metric is evaluated per host, on the worst target.** `evaluateAlertRuleOnHost` keeps its
state machine; only where the value comes from changes. For an engine metric it reads the latest sample of
each target of that kind on the host, drops the ones that are missing or not present, computes
`connections_used_percent` where asked (skipping a zero maximum), and takes the largest value for `gt` and the
smallest for `lt`, with that target's name in the message. No sample at all is "not evaluated", the branch a
host with no latest sample already takes — never "cleared". So is a target whose latest sample is older than the
host's own latest sample by more than the hub's `offlineAfter`, the bound that makes a host offline (60 seconds by
default; both samples carry the agent's clock, so a skewed clock is harmless), one of a host with no sample, and
one whose latest sample has no cache hit ratio.

## Order

This line shares `internal/model/model.go`, `internal/agent/agent.go`, `internal/hub/ingest.go`,
`internal/hub/api/table.go`, the MCP scope, parity and count tests and `host.html` with `compose-stacks`. It is
built in parallel and merged last: `batch/health` is merged into it first (a merge, never a rebase), and its
count task is done after that merge, on the number the batch branch then holds.
