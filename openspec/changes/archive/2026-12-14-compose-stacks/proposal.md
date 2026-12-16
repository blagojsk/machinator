## Status

Built on `batch/health` (PR #173), 2026-12-13; archived in the commit that ships it.
No migration and no open question.

## Why

**What.** A Docker Compose project on a host becomes a thing machinator names, states and acts on: the
containers carrying one `com.docker.compose.project` value are a **stack**, it has a derived state — `running`,
`partial` or `stopped` — that difference becomes an event, the API and MCP list and read stacks, and three new
command kinds, `start_stack`, `stop_stack` and `restart_stack`, act on every container of one.

**Why this shape.** The label is already the grouping key. The `discovered-applications` spec classifies a
container by `com.docker.compose.project` first, `Container.Labels` already travels from the agent into
`containers.labels`, and `DiscoverApplications` is already a pure function over those labels. What is missing
is that the group has no state and no verbs: a fleet where a five-service stack is half up reads as five
container rows, three of them fine, and the one fact an operator wants — this application is partly down — is
nowhere. Deriving the state in the hub from the snapshot it already stores means no new table, no report
change and no agent that has to be new enough; the three verbs are the same shape a `restart_container`
command already is, with one Docker socket call per container of the project rather than one in total.

**Why it waits.** Nothing waits. `discovered-applications` is built and is where the grouping rule already
lives; `deploys` is built and is what puts an application id in a compose project name; the container snapshot
and its diff are built and are where a stack's state is derived and compared. Nothing outside machinator is
involved.

## What Changes

- Adds `model.Stack` — host, project, environment, owner, services, containers and derived state — grouped in
  the hub from the container snapshot it already holds. The report does not change and no agent has to.
- Adds a derived state: `running` when every service container is running, `stopped` when none is, `partial`
  otherwise.
- Adds two event kinds, `stack_degraded` (warning) and `stack_recovered` (info), diffed by ingest out of the
  same previous-and-new container snapshots every container event already comes from.
- Adds three `model.CommandKind` constants — `start_stack`, `stop_stack`, `restart_stack` — each one Docker
  socket call per container of the project, selected on the agent in Go and never through a filter string. The
  vocabulary goes from 24 kinds to 27.
- Adds routes `GET /api/hosts/{host}/stacks`, `GET /api/hosts/{host}/stacks/{stack}` and
  `POST /api/hosts/{host}/stacks/{stack}/start|stop|restart`, and MCP tools `list_stacks`, `get_stack`,
  `start_stack`, `stop_stack` and `restart_stack`: five routes, five tools, one tool per route as the `mcp`
  spec's parity rule requires, and the catalogue goes from 134 tools to 139.
- Adds an `action` event naming the actor for each of the three verbs, and the `act` scope on each.
- Adds `mach remote stacks HOST`, which lists a host's stacks and, beside them, its cleanup schedules.
- Adds a refusal in `internal/collect`: the agent will not `stop_stack` or `restart_stack` the compose project
  its own container belongs to.
- Adds no table, no column and no migration: a stack is derived from the snapshot, not stored.
- Corrects the `databases` spec's statement that bringing a stack down is a command kind machinator does not
  have, and what `mach db remove` prints, without changing what removing a database does.

## Capabilities

### New Capabilities

- `compose-stacks`: the stack, its grouping key, its derived state, its events, its three lifecycle verbs,
  which of machinator's own records a stack is and is not, and what a cleanup schedule does to a stopped one.

### Modified Capabilities

- `databases`: one sentence about a command kind that now exists, and one line `mach db remove` gains.
  What removing a database does is unchanged, deliberately.

## Prerequisites

none (Blagoj); `discovered-applications`, `deploys` and the container diff in `hub` are all built.

## Impact

Touches `discovered-applications` (a discovered application is a stack, and reads say so), `hub` (ingest
gains one diff), `agent` (three command kinds), `api` and `mcp` (three routes plus two reads, five tools and a
tool recount), `cli` (`mach remote stacks`), `dashboard` (the host page's stacks table) and `databases` (the
corrected sentence). Adds three
command kinds, five routes, five tools and two event kinds. Adds no table and no migration.

The `agent` spec's command-kind table, the `api` route table, the `mcp` tool table and the `hub` spec's list of
alert pairs each gain rows when this ships, and they are listed in this change's own spec rather than carried as
MODIFIED blocks: a MODIFIED requirement replaces its whole block, and `application-health` and `engine-metrics`
widen the same tables in this batch — two changes carrying one block would each claim to be the whole of it. The
merge is a hand edit at archive time, which `openspec/config.yaml` already expects.

The three verbs answer with the command's result, as `restart_container` does, so they are not among the tools
that answer before the work is done and send no progress notification. No migration.
