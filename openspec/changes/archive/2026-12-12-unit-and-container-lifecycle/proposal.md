## Status

Built and archived with its code on `batch/mcp-and-control` (#168), 2026-12-12.

## Why

**What.** The six lifecycle verbs the command vocabulary does not have: `start_unit`, `stop_unit`,
`enable_unit` and `disable_unit` for a systemd unit, `start_container` and `stop_container` for a container.
Each is a new `model.CommandKind` constant, a new agent handler, a route, an MCP tool and a runbook step.

**Why this shape.** The `agent` spec's table of command kinds is the whole vocabulary, and restart is the only
lifecycle verb in it — an operator, or the AI operator this is built for, can restart a failing unit but
cannot stop one that is doing damage, cannot start one somebody stopped, and cannot decide whether either
comes back at the next boot. Every verb here is the same four things `restart_unit` already is: one constant,
one handler that runs one fixed argv or one fixed Docker call on a name `model.ValidName` has already
accepted, one `Service` method behind the `act` scope that writes an `action` event naming the actor, and one
row each in the route table and the tool table. Nothing here is a new mechanism; it is the missing half of
one that exists.

**Why it waits.** Nothing waits. `restart_unit` and `restart_container` are built — their handlers, their
routes, their tools, their `act` gate and their `action` event — and every one of the six is that path with a
different verb in it. Nothing outside machinator is involved.

## What Changes

- Adds six `model.CommandKind` constants: `start_unit`, `stop_unit`, `enable_unit`, `disable_unit`,
  `start_container`, `stop_container`. They are the vocabulary's first widening since `open_terminal`.
- Adds six agent handlers: `systemctl start|stop|enable|disable <unit>` through `collect.Systemd`, and
  `POST /containers/{id}/start` and `POST /containers/{id}/stop?t=10` through `collect.Docker`.
- Adds six routes — `POST /api/hosts/{host}/units/{unit}/start|stop|enable|disable` and
  `POST /api/hosts/{host}/containers/{container}/start|stop` — all behind the `act` door.
- Adds six MCP tools of the same names, all `act`, each taking `host` and `unit` or `host` and `container`.
- Adds an `action` event naming the actor for every one of them, written once a result has come back or the
  command timed out after delivery.
- Adds the six verbs to the runbook step vocabulary, which is closed exactly as `model.CommandKind` is.
- Adds a refusal in `internal/collect`: the agent will not `stop_unit` or `disable_unit` the unit it runs in, nor
  `stop_container` the container it runs in, since either would kill it before it answered. The result is a failed
  `refused: the agent's own unit` / `…own container`, and the hub writes the usual failed `action` event.
- Changes when an `action` event is written: also for a command the hub delivered and that got no answer inside the
  timeout (`ErrCommandTimeout`), as `…: no answer within <timeout>`, for these six and for `restart_unit` and
  `restart_container`, which share the path. A command never delivered (`ErrHostUnreachable`) still writes none.
- Adds no table, no column and no migration: a lifecycle verb stores nothing.

## Capabilities

### New Capabilities

- `unit-and-container-lifecycle`: the six verbs, what each one runs on the host, what each one means for a
  unit that is also enabled, and the routes, tools, scope and events they are reached through.

### Modified Capabilities

- `agent`: the fixed vocabulary of command kinds gains six rows and the bound each runs under. Nothing
  already in the table changes.
- `ai-operations`: the runbook step vocabulary gains the same six names. Nothing else about a runbook changes.
- `hub`: a delivered command that gets no answer writes an `action` event for the acting kinds, restart included;
  an undelivered one writes none.

## Prerequisites

none (Blagoj); `restart_unit` and `restart_container` are built, and every piece this reuses is theirs.

## Impact

Touches `agent` (the command-kind table), `ai-operations` (the runbook step vocabulary), `hub` (the timeout
requirement), `api` (six route-table rows) and `mcp` (six tool-table rows, and a tool recount). Adds six
command kinds, six routes and six tools. Adds no table, no column and no migration.

The `api` route table and the `mcp` tool table gain these rows when this ships, and they are listed in this
change's own spec rather than carried as MODIFIED blocks: a MODIFIED requirement replaces its whole block, and
copying two contract tables of that size into four changes being written in parallel is four chances to drop a
row out of one of them. The merge is a hand edit at archive time, which `openspec/config.yaml` already expects.
