## Line and order

Line `feat/engine-metrics`, branched from `batch/health`, with a draft pull request into it. Built in parallel
with `compose-stacks` and `application-health` and merged into `batch/health` last: section 12's count is done
after `batch/health`, with `compose-stacks` in it, has been merged into this line. One migration,
`032_engine_metrics.sql`; no change to `go.mod` (`pgx` is already there).

Rules the build must keep (CLAUDE.md): the constants in `model.CommandKind` are the whole vocabulary and
`configure_engines` runs no caller-supplied command; `model.EngineKind` is closed the same way; a host secret is
never stored in clear, never returned and never logged; nothing is written to an agent's disk and no port is
opened on it; no caller-supplied string reaches a shell, a SQL string or a URL path, and a name is refused by
`model.ValidName`, never sanitised; the Docker socket is reached from `internal/collect` only; `Service` is the
only door to the store and handlers and tools are parse, call, encode; SQL lives in `internal/hub/store` only;
setting and removing a target need `act` and write an `action` event naming the actor; a host or a target in
another organization is 404; an empty list is `[]`; tests are table-driven with `t.Run`, a database comes from
`storetest.Open(t)`, and no test contacts a real engine; lines are at most 120 characters and comments sparing.
Never two `go test` runs in one tree. `design.md` holds the decisions and the wire shapes these tasks lean on.

## 1. Model

- [x] 1.1 `internal/model/engines.go`: `EngineKind` with `EngineKindPostgreSQL` (`postgresql`) and
      `EngineKindNginx` (`nginx`), `EngineKinds` and `Valid`; `EngineTarget`, `EngineSample`,
      `PostgreSQLSample` and `NginxSample` with the JSON keys of `design.md`; `EnginesSpec` and
      `EngineTargetSpec`; `EnginesTarget` (`engines`);
      `NormalizeEngineURL(kind, raw)`, which for `postgresql` requires a `postgres` or `postgresql` scheme, a
      user, a non-empty password and a host, fills port `5432`, the database (the user's name) and
      `sslmode=prefer` where absent and refuses any other query parameter, and for `nginx` requires `http` or
      `https` with a host; `DefaultNginxStatusURL` is `http://127.0.0.1/nginx_status`, what the hub renders
      into the command for a target stored with no URL. Verified in
      `internal/model/engines_test.go` by tables: the two kinds valid and `postgres`, `mysql` and the empty
      string not; URLs accepted and what each normalises to; each refusal with the delta's sentence (no
      password, no user, no host, `?passfile=`, `?service=`, a `file` scheme for nginx); an `EngineTarget`
      marshalled to JSON has no key containing `url`; a `present` false sample marshals neither engine object.
- [x] 1.2 `internal/model/model.go`: `ConfigureEngines` (`configure_engines`) in `AllCommandKinds`, not
      `Streams()`; `Command.Engines *EnginesSpec`; `Report.Engines` (`json:"engines,omitempty"`) and
      `Report.EnginesRevision` (`json:"engines_revision,omitempty"`). Verified by
      `TestAllCommandKindsIsComplete`, a row in the `Valid` table, and a report with no engines marshalling
      neither key.
- [x] 1.3 `internal/model`: the ten engine metric names as constants, `RuleMetrics` (all fourteen) and
      `ValidRuleMetric`; the five cumulative counters are not in it. Verified by a table: each of the fourteen
      valid; `postgresql.xact_commit`, `postgresql.xact_rollback`, `nginx.accepted`, `nginx.handled`,
      `nginx.requests`, `postgres.connections_used` and the empty string not.

## 2. Migration and store

- [x] 2.1 `internal/hub/store/migrations/032_engine_metrics.sql`, every statement guarded (`CREATE TABLE IF NOT
      EXISTS`, `CREATE INDEX IF NOT EXISTS`, policies inside a `DO` block that looks each up first): the seven
      tables of the delta's table with its columns, keys and indexes; `engine_targets.kind` checked to the two
      kinds, the per-kind check of the delta (`postgresql`: `num_nonnulls(database_id, url_ciphertext) = 1`;
      `nginx`: `database_id IS NULL`), the foreign keys of the delta, unique `(host_id,
      name)`; every table `org_id NOT NULL`, `ENABLE` and `FORCE ROW LEVEL SECURITY` and one policy written as
      `002_organizations.sql` writes them. Verified in `internal/hub/store` on `storetest.Open(t)`: the schema
      test passes all seven without being told about them; through a raw connection, a `postgresql` target with both a
      database and a ciphertext, one with neither, an `nginx` target naming a database and a target of kind
      `mysql` are each refused, and an `nginx` target with neither is accepted; deleting a host
      removes its targets and their samples, deleting a managed database its targets; running the file's
      statements twice changes nothing; and `make check`'s step that serves the previous release on the
      migrated schema passes.
- [x] 2.2 The same file replaces `alert_rules`' metric check: inside a `DO`
      block, drop the old constraint if it is there and add one listing the fourteen names if it is not.
      Verified in `internal/hub/store/alertrules_test.go`: a rule naming `postgresql.connections_used_percent`
      is stored and read back; one naming `postgresql.xact_commit` is refused in Go before the insert and, by a
      raw insert, by the constraint; the previous release still creates and lists a `cpu_percent` rule on the
      migrated schema.
- [x] 2.3 `internal/hub/store/engines.go`: `SetEngineTarget` (the upsert of the delta: insert, or replace how a
      same-kind target is reached, or `ErrEngineKindChange`), sealing a URL with `sealValue` under the
      organization's key and returning `ErrNoSecretsKey` without one; `EngineTargets(ctx, hostID)` (every host
      when empty) with each one's latest sample; `EngineTargetByName`; `DeleteEngineTarget`;
      `EngineTargetSpecs(ctx, hostID)`, the one read that opens a URL, for the command alone;
      `AddEngineSamples(ctx, hostID, samples)`, which writes only samples whose target is that host's and of
      that kind and returns how many it dropped; `EngineSamples(ctx, targetID, since, step, tier)`. Verified
      in `engines_test.go`: the upsert's three outcomes; the stored ciphertext does not contain the URL's
      bytes and opens to it; a second organization's handle sees no target and cannot open the first's
      ciphertext; an nginx target with no URL is stored without a secrets key and renders the default; a
      sample for another host's target and one of the wrong kind are dropped; `present` false is
      stored; the latest sample is the newest; an empty host answers an empty, non-nil slice.
- [x] 2.4 `internal/hub/store/rollups.go` and `status.go`: four destination-table constants and four stages
      joining the lists `RollupToFiveMinutes` and `RollupToHourly` walk, with the delta's `present` rule
      (averages over present samples, `bool_or` for `present` and `is_replica`, minima and maxima of
      `connections_used`, `cache_hit_ratio` and `active_connections`); `PruneAcrossOrganizations` deletes from
      the six sample tables under the three windows. Verified in `rollups_test.go` and `status_test.go`: raw
      samples in two buckets for two targets roll into four 5-minute rows with the expected averages; a
      bucket of one present and one absent sample averages the present one alone; a bucket of absent samples
      is one row with `present` false; a second run from the mark writes nothing; rows older than each
      window are deleted and newer ones kept, in all six tables.

## 3. Collectors

- [x] 3.1 `internal/collect/docker.go`: `Exec(ctx, container, argv)`, non-interactive, over `POST
      /containers/{id}/exec` (`Cmd` an array, no TTY), `POST /exec/{id}/start`, the output demultiplexed, the
      exit code from `GET /exec/{id}/json`; `ValidName` on the container first. Verified in `docker_test.go`
      against an `httptest` socket: the create body's `Cmd` is the argv element for element; stdout comes back
      demultiplexed; a non-zero exit code is an error carrying stderr; a 404 container is an error the caller
      can tell from a failure (`ErrNoSuchContainer`); an invalid name makes no request.
- [x] 3.2 `internal/collect/engines.go`: the `Queryer` seam (`Query(ctx, sql) ([][]string, error)`) and its two
      implementations — `psql` through 3.1, and `pgx` built through `parseURL`, which runs `pgconn.ParseConfig` on
      the normalised URL with the process's `PG*` variables set aside (`design.md`), `DialFunc` the injected
      dial function, `default_transaction_read_only=on`, one connection per call,
      closed after — and the HTTP getter over an `http.Client` whose transport dials through the same
      injected function, follows no redirect and reads at most 4096 bytes. Verified in `engines_test.go`: the
      `psql` argv is exactly `psql -X -At -F <sep> -U <user> -d <user> -c <the constant>` for a fake exec; a
      user that fails `ValidName` is refused before the exec; the `pgx` queryer, given a dial function that
      records and refuses, dialled the URL's host and port through it and nothing else; with every variable
      pgx v5.11.0 maps set by `t.Setenv` to a hostile value — `PGHOST`, `PGPORT`, `PGDATABASE`, `PGUSER`,
      `PGPASSWORD`, `PGPASSFILE` (a file with a matching entry), `PGAPPNAME`, `PGCONNECT_TIMEOUT`, `PGSSLMODE`,
      `PGSSLKEY`, `PGSSLCERT`, `PGSSLSNI`, `PGSSLROOTCERT` (each naming a file that does not exist),
      `PGSSLPASSWORD`, `PGSSLNEGOTIATION`, `PGTARGETSESSIONATTRS` (`read-write`), `PGSERVICE` (a service that
      does not exist), `PGSERVICEFILE`, `PGTZ`, `PGOPTIONS`, `PGMINPROTOCOLVERSION`, `PGMAXPROTOCOLVERSION`,
      `PGCHANNELBINDING`, `PGREQUIREAUTH` — and an invented `PGFUTURE`, `parseURL` answers a config equal, field by
      field and in `RuntimeParams`, to the one it answers with none of them set (the URL's own host, port,
      database, user and password; no `options` or `application_name`; no `ValidateConnect`; the TLS settings of
      the URL's `sslmode` alone) and returns no error, so `PGSERVICE` cannot fail a target; with a `HOME` that
      holds a `.pgpass` matching the URL and unreadable `.postgresql/postgresql.crt`, `.key` and `root.crt`, the
      config is the same; the environment after the call equals the one before, name for name and value for value;
      two goroutines calling it under `-race` agree; the getter refuses a redirect and truncates a long body.
- [x] 3.3 The PostgreSQL collector: the eight fields of the delta from constants in the file, each readable
      with `pg_monitor`; `cache_hit_ratio` from the previous reading kept per target, absent on the first, over an
      idle interval and after a counter reset; `connections_used` over client backends only; the target's queryer
      built once per `Configure`;
      `is_replica` from `pg_is_in_recovery()`; a missing container, a refused connection or a failed query is
      `present` false with no error. Verified with a fake `Queryer` answering fixtures under `testdata/`: a
      primary's sample; a replica's with its lag; the first sample's ratio absent and the second's the interval's;
      an idle interval and a reset absent; a queryer built once over several cycles, again only when the target
      changes;
      nothing active gives `longest_query_seconds` 0; `ErrNoSuchContainer` and a dial error each give
      `present` false; and a test that every SQL string the collector passes equals one of the file's
      constants, whatever the target's name.
- [x] 3.4 The nginx collector: `stub_status` parsed into the seven fields; a refused connection, 403, 404 or
      a body that is not the format is `present` false. Verified with a fake getter and fixtures under
      `testdata/`: a real `stub_status` body; each refusal; a truncated body; the URL fetched is the target's.
- [x] 3.5 `collect.Engines`: `NewEngines(dockerDial, netDial)`, `Configure(spec)`, `Collect(ctx)
      []model.EngineSample` and `Revision()`, the state under one mutex that `Collect` does not hold while it
      reads; at most 4 targets at a time, 5 seconds each, an overrun logged at Debug and reported `present`
      false. Verified: unconfigured, `Collect` answers nil and `Revision` the empty string; after `Configure`
      one sample per target, in target order; a target that blocks past a shortened bound is `present` false
      and the others are unaffected; `Configure` during a blocked `Collect` returns at once; a changed target
      loses its previous counters; `go test -race` passes over a concurrent `Configure` and `Collect`.

## 4. Agent

- [x] 4.1 `internal/agent/agent.go`: `Collectors.Engines` (an interface of `Configure`, `Collect` and
      `Revision`); `Execute` gains `ConfigureEngines` — `engines not available` when it is nil, `no engines in
      the command` when `cmd.Engines` is nil, otherwise `Configure` and an output naming how many targets,
      never a URL; `BuildReport` sets `Engines` and `EnginesRevision` when it is not nil. The agent's wiring
      passes its own dialers. Verified in `agent_test.go` through `Execute` and `BuildReport` with a fake: the
      fake received the spec; the result's output and error contain no byte of the URL; a report built before
      any configuration has neither key; one built after carries the fake's samples and revision; an invalid
      Target answers `invalid target`.
- [x] 4.2 `internal/agent/fleet_test.go`: `ConfigureEngines` joins `monitorOnlyKinds` as `false`. Verified by
      `TestMonitorOnlyRefusesEveryKindButLogs`, and by a case that a monitor-only agent's fake was never
      configured.
- [x] 4.3 `internal/hub/sshmode/remote.go`: `collectors` builds `collect.NewEngines` with the dial functions
      it already makes on the `ssh.Client`. Verified in `poll_test.go` against the `sshtest` server: a
      `configure_engines` command is answered `ok`, the next gathered report carries its revision, and an
      nginx target's URL was dialled through the test server's channel and not through the process's network.

## 5. Hub

- [x] 5.1 `internal/hub/engines.go`: `Service.Engines(ctx, p, hostID)`, `SetEngine(ctx, p, host, in)`,
      `RemoveEngine(ctx, p, host, name)`, `EngineMetrics(ctx, p, host, name, since, step)` with the tier from
      `tierFor`. `SetEngine` validates the kind, the name (`ValidName`), the delta's database-or-URL rules,
      resolves `database` to a managed PostgreSQL database on that host, normalises the URL, and writes one
      `action` event (Subject the name, Message `engine <name> (<kind>) set on <host> by <actor>`);
      `RemoveEngine` writes `… removed …`. Both then queue the configuration. Verified in `engines_test.go` on
      `storetest.Open(t)` by tables: each refusal with the delta's sentence and no event; a set and a
      replace, each with one event naming the actor and no byte of the URL in any event; a remove; another
      organization's principal gets `store.ErrNotFound` for the host and for the target; `Engines` of an
      empty host is an empty, non-nil slice.
- [x] 5.2 `configure_engines` from the hub: `EnginesRevision(targets)`; `runEngineConfiguration` shaped as
      `runProxyConfiguration`, per-host lock held across the read and the send; the in-memory guard of
      `design.md`; `Ingest` compares the report's `engines_revision` with the host's and queues on a
      difference. Verified in `internal/hub` with the fake agent of `broker_test.go` and an injected clock: a
      set queues one command whose payload holds every target of the host and the opened URL; a report
      echoing the revision queues nothing; a report with no revision for a host with targets queues one
      (the test fails on a rule keyed on the host having been offline); a host with no targets whose report
      still carries a revision is sent the empty configuration; while one is outstanding a second report
      queues nothing; after a successful send an empty-revision report is sent the configuration again at once;
      after a failed answer the same revision is not sent again until 10 minutes have passed
      and a changed revision is sent at once; an answer of the monitor-only sentence and one of `unknown
      command kind configure_engines` are each never followed by the same revision, across a clock advanced a
      day and many reports, until the targets change, until a report echoes a non-empty `engines_revision`, or
      until `agent_version` differs, each of which sends at once; an answer of any other error, and no answer,
      still wait 10 minutes; and the test's captured log holds no byte of the URL. The two sentences are
      constants in `internal/model` shared by the agent's refusal and the hub's match.
- [x] 5.3 `Ingest` stores `r.Engines` through `AddEngineSamples`, stamping a zero `at` with the hub's clock,
      and logs dropped samples at Debug. Verified in `ingest_test.go`: present and absent samples are stored;
      a sample naming another host's target, another organization's and an unknown id are dropped and the
      report still succeeds; a report from an agent with no `engines` key stores nothing.
- [x] 5.4 `hub.go`: `rollup` and `prune` cover the new tables through the store methods of 2.4, with no new
      ticker. Verified in `hub_test.go` with the injected clock: after the five-minute tick a host's engine
      samples appear in the 5-minute table; after the hourly prune raw rows past `retention` are gone.
- [x] 5.5 `Service.NoticedEngines(ctx, p, host)`: `postgresql` when the host has no `postgresql` target and a
      running container's image's last path segment begins `postgres` or the unit `postgresql.service` is
      `active`. It reads the snapshot and nothing on the host. Verified by a table: `postgres:16`,
      `docker.io/library/postgres:16` and `ghcr.io/x/postgres-ha:1` noticed; `mypostgres`, a stopped
      `postgres` container and an `inactive` unit not; a host that already has a target not.

## 6. API

- [x] 6.1 `internal/hub/api/table.go` and `engines.go`: the four routes of the delta's table, the reads door
      `read`, `POST` and `DELETE` door `act`, each with a summary and parameters; `POST`'s summary says the
      default nginx URL is probed and may simply be refused; the metrics route sets `X-Machinator-Tier`.
      Verified with `httptest` in `internal/hub/api`: the list is `[]` for a host with none and carries each
      target's `latest`; `POST` 201 then 200 for the same name, 400 for each refusal of 5.1, 403 `forbidden:
      act scope required` for a read-only token against a host that does not exist, 404 for a host in another
      organization; `DELETE` 204 and 404; the metrics route answers the fixture's samples averaged per `step`
      with the tier header for each of the three tiers; the bytes of a URL set through `POST` appear in no
      response body of any of the four routes nor in `GET /api/events`. `TestRouteTableMatchesMux` and
      `TestOpenAPIDocument` pass with the rows.

## 7. MCP

- [x] 7.1 `internal/hub/mcp/engines.go`, `mcpserver.go` and `scopes.go`: `list_engines` (`host`, optional),
      `engine_metrics` (`host`, `engine`, `since`, `step_seconds`; the bare array, the tier in the text
      content, as `get_metrics`), `set_engine` (`host`, `kind`, `name`, `database`, `url`) and `remove_engine`
      (`host`, `engine`), the two act tools `requireAct` first. `set_engine`'s description says a managed
      database needs no URL, a URL needs only `pg_monitor` and is never shown again, and an nginx target with
      no URL probes `http://127.0.0.1/nginx_status`. Verified over the SDK's in-memory transport by a table
      over the four: each happy path decoded from structured content and equal to what its route answers for
      the same fixture; `list_engines` with no host answers two hosts' targets; `forbidden: token lacks act
      scope` for a read-only token naming a host that does not exist; `not found` for another organization's
      host and target; each of 5.1's refusals as a tool error with its sentence; one `action` event per act
      call naming the token; the URL's bytes nowhere in any result.
- [x] 7.2 Parity and progress: four rows join `mirrored` in `parity_test.go`, none joins `exceptions`, and
      `testdata/tool_inputs.json` gains the four tools. None of the four calls `startProgress`. Verified by
      the parity test, the act-tool table test and the input-schema test passing, and the parity test shown
      failing once with one row removed.

## 8. Dashboard

- [x] 8.1 `internal/hub/web`: on the host page an Engines section — each target's kind, name, how it is
      reached (`managed database <name>` or `URL`, never the URL) and its latest values or `not answering`;
      a uPlot chart per target fed by `GET /ui/hosts/{host}/engines/{engine}/metrics.json`, a `present` false
      stretch drawn as a gap with the label `not answering`; for an owner, admin or operator a form (`kind`,
      `name`, a select of the host's managed PostgreSQL databases, a password input for the URL) posting to
      `POST /hosts/{host}/engines` and a remove button posting to `POST /hosts/{host}/engines/{engine}/delete`,
      both behind `requireOperator`; the notice of 5.5 above the form. Verified in `web_test.go`: an operator
      sees the form and a viewer does not; a viewer's `POST` to either path is refused; the form creates a
      target and the page then lists it; the page's HTML and the JSON endpoint contain no byte of the URL;
      the JSON endpoint needs the session and answers 404 for another organization's host; the notice shows
      for a host with a `postgres` container and no target and not once it has one.
- [x] 8.2 Drive it in a browser, on a scratch database with a hub and an agent as CLAUDE.md describes, with a
      throwaway PostgreSQL container and an nginx container exposing `stub_status` on the agent's host: add a
      PostgreSQL target by URL and an nginx target with no URL as an operator, watch both charts fill, stop
      the PostgreSQL container and see the labelled gap, restart the agent and see samples resume without
      touching the hub, submit a URL with no password and see the refusal, and open the page as a viewer to
      see the charts and no form. Verified by reporting what was seen on each step, not by the suites.
      Seen on batch/health, drives at 33da9c4 (2026-12-12) and 2cc6a32 (2026-12-13): an engine URL was refused; both
      engine targets sampled and "not answering" showed; after `docker restart` of the agent the next sample came
      within 5s, the first without `cache_hit_ratio` and later ones with it (100.0%); `connections_used` was 1 with 9
      sessions in `pg_stat_activity`, 8 of them background; the chart legend read "Connections used" and
      "Connections allowed"; the viewer saw no forms or controls.

## 9. Alert rules

- [x] 9.1 `internal/hub/store/alertrules.go` and every door that creates a rule validate the metric with
      `model.ValidRuleMetric`, and the refusal for a counter says a counter only rises. Verified with
      `httptest`, the in-memory transport and `Run` for `mach rule add`: `postgresql.connections_used_percent`
      is created through each; `nginx.requests` is refused through each with the same sentence.
- [x] 9.2 `internal/hub/alertrules.go`: `evaluateAlertRuleOnHost` takes its value from the host's latest
      sample for a host metric, as now, and for an engine metric from the worst present target of that kind,
      as `design.md` says; `rule_fired`'s message names the target. Verified in `alertrules_test.go` on
      `storetest.Open(t)` with the injected clock: a host with no target of the kind is skipped and gets no
      state row; two targets with one breaching fire once and the message names it; `for_seconds` holds;
      the rule clears when no target breaches; a target whose latest sample is `present` false, behind the
      host's own latest sample by more than `offlineAfter` (an agent clock far from the hub's still evaluates) or
      without a cache hit ratio is skipped and does not fire, nor clear a firing rule;
      `connections_used_percent` over a zero maximum is skipped; the four host
      metrics behave as before.

## 10. The whole system

- [x] 10.1 `internal/e2e/e2e_test.go`: an `act` token calls `set_engine` for an nginx target over `/mcp`; the
      suite's agent, given a fake engine collector, is sent `configure_engines`, reports a sample, and
      `engine_metrics` answers it; the event log holds the `action` event naming the token. Verified by
      `internal/e2e` passing inside `make check`, never beside another `go test`.

## 11. Record

- [x] 11.1 `README.md` gains a short section on engine metrics: the two engines, that a managed database needs
      no credential, that a URL needs only `pg_monitor`, is sealed and never shown, and that a monitor-only
      agent collects none. Verified by reading the rendered section.
- [x] 11.2 At archive, by hand, in the commit that ships the change: the `agent` spec's command-kind table
      gains `configure_engines` and its report requirement the two keys; the `api` spec's route table the four
      rows; the `mcp` spec's tool table the four rows, its heading reading the count the batch branch then
      holds; the `store` spec the seven tables and migration 032; the `hub` spec the two series under
      retention and rollups; the `dashboard` spec the Engines section. Verified by `grep -c` in each main spec
      for `configure_engines`, `engine_targets`, `list_engines`, `engine_metrics`, `set_engine` and
      `remove_engine`, none at zero, and by `openspec validate --all --strict --no-interactive`.
      Done by hand in the `agent`, `api`, `mcp` (heading now 143), `store`, `hub` and
      `dashboard` main specs.
- [x] 11.3 After archiving, read the merged `ai-operations` requirement "A threshold alert rule names a metric,
      a comparison and a threshold" against this change's MODIFIED block for lost detail. Verified by the
      diff of the two.

## 12. Ritual

      Compared the merged `ai-operations` requirement with the MODIFIED block (identical) and with the pre-change
      text (nothing lost; the four host metrics, `for_seconds` and host scope kept, engine rules added).
- [x] 12.1 Merge `batch/health` into this line first (`git merge`, never a rebase), then the tool count: four
      tools were added to what the batch branch holds — 143 with `compose-stacks`' five in, 138 without — in
      the `want` list of `TestListTools`, `internal/hub/mcp/http_test.go`, `internal/e2e/e2e_test.go` (comment
      and assertion) and `README.md`'s sentence. Verified by those tests passing at the new number and failing
      at the old one (shown once), and `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agreeing.
- [x] 12.2 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. The tool-count recount: the
      number of 12.1 in `TestListTools`, `http_test.go`, `internal/e2e`, `README.md` and the `mcp` spec's
      heading, and the parity test passing with no route unaccounted for.
      The full gate runs at the archive commit before the green light.
