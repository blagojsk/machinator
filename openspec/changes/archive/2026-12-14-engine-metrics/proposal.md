## Status

Built on `batch/health` (PR #173), 2026-12-13; archived in the commit that ships it. Migration
`032_engine_metrics.sql` (owner's yes to a migration where a change's own spec calls for one, 2026-12-11).
Owner, 2026-12-12: "Yes to both" — `032` also replaces the check constraint on `alert_rules.metric`, which
`016_alert_rules.sql` wrote for the four host metrics.

## Why

**What.** Metrics from inside the programs a host runs, not just from the host and the containers around
them: a closed vocabulary of engines, `postgresql` and `nginx` to begin with, each a collector under
`internal/collect` reading through the same seam every other collector reads through, each reporting absence
when the engine is not there, each landing in its own sample table with the three retention tiers every other
series already has.

**Why this shape.** Machinator knows a PostgreSQL container's CPU and memory and nothing about whether it is
out of connections; it knows nginx is running and nothing about how many requests it is holding. The two
facts that make this cheap are already in the record: `collect` is a package of collectors that each take
their root — a `/proc` directory, a command runner, a Docker dial function — so a test feeds them fixtures,
and the hub already has three-tier retention, rollups and metrics endpoints that any per-host series can use
by having a table of its own. A managed database needs no credential at all, because the agent reaches it
exactly as `backup_database` already does, through the container. An engine the operator merely happens to
run needs one, and the operator supplies it; machinator SHALL NOT go looking for it.

`postgresql` and `nginx` rather than every engine at once, for the reason the `databases` spec gives for
three: a vocabulary widens by a constant, a collector, a table and a change that proposed it, and the ones
nobody asked for are the ones that rot.

**Why it waits.** Nothing waits. `databases` is built and is where a managed database's container and its
`docker exec` path come from; `hub` is built and is where retention, rollups and tiered metrics reads live;
`agent` is built and is the collector seam this follows; `variables` is built and is how a secret is sealed.
`pgx` is already a dependency of this binary — the hub's own store is built on it — so the agent links no new
library. Nothing outside machinator is involved.

## What Changes

- Adds `model.EngineKind`, a closed vocabulary of exactly `postgresql` and `nginx`, checked in Go and in the
  database, widened only by a change that proposes it.
- Adds `collect.Engines` with two collectors behind one seam: a `Queryer` for PostgreSQL, satisfied either by
  a `psql` exec inside a managed database's container or by a `pgx` connection to an operator-supplied URL,
  and an HTTP getter for nginx's `stub_status`.
- Adds `engine_targets`, one row per engine machinator is asked to read on a host, its credential sealed the
  way a variable's value is.
- Adds one `model.CommandKind`, `configure_engines`, the whole of a host's engine configuration rendered and
  sent the way `configure_proxy` sends a host's whole route set. The vocabulary gains one kind.
- Adds two keys to the report: `engines`, the samples, and `engines_revision`, which configuration the agent
  holds, so the hub can tell an agent that restarted and lost it.
- Adds `postgresql_samples` and `nginx_samples` with their 5-minute and hourly rollups, retained and rolled by
  the tickers that already do both.
- Adds migration `032_engine_metrics.sql`, which creates those seven tables with their row-level security
  policies.
- Adds four routes and four MCP tools to list, set and remove an engine target and to read its series, one
  tool per route as the `mcp` spec's parity rule requires, and charts and a form on the host page. The
  catalogue gains four tools: 143 once `compose-stacks`' five are in, which is the order this batch merges in.
- Adds engine metric names to the threshold alert rule vocabulary.
- Adds **no** MySQL or Redis collector and **no** log parsing; both are named below as out of scope.

## Capabilities

### New Capabilities

- `engine-metrics`: the engine vocabulary, the two collectors and their seam, where each one's credential
  comes from and where it must not come from, what each collects, the tables and their retention, and the
  reads and alert rules they feed.

### Modified Capabilities

- `ai-operations`: a threshold alert rule may name an engine metric as well as a host metric, and how one is
  compared for a host that has several targets of an engine. Nothing else about a rule changes.

## Prerequisites

none (Blagoj); `databases`, `hub` retention and rollups, the `agent` collector seam and `variables` sealing
are all built, and `pgx` is already on record as one of the three dependencies.

## Impact

Touches `agent` (two collectors, one command kind), `hub` (retention, rollups and a tiered read for two more
series), `store` (seven tables and a migration), `api`, `mcp` and `dashboard` (four routes, four tools and the
host page's engine charts) and `ai-operations` (the rule metric vocabulary). Adds a migration, seven tables,
one command kind, four routes and four tools. Adds no dependency.

The `agent` spec's command-kind table, the `api` route table and the `mcp` tool table gain rows when this
ships, and they are listed in this change's own spec rather than carried as MODIFIED blocks: a MODIFIED
requirement replaces its whole block, and `compose-stacks` widens the same three tables in this batch. The
merge is a hand edit at archive time, which `openspec/config.yaml` already expects.

None of the four tools answers before its work is done, so none sends a progress notification.
