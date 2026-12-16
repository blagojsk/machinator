## Context

The proposal and the delta were drafted before `unit-and-container-lifecycle`, `mcp-parity` and
`mcp-progress-and-resources` shipped. This file records what was checked against master at 9e6cdba, what the
delta now says differently, and the decisions the tasks lean on. No migration: a stack is derived from
`containers`, which already holds the labels (`025_container_labels.sql`).

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| the `action` event is written "once a result has come back" | also on `no answer within <timeout>` and when the caller left | `Service.restart` in `internal/hub/commands.go`, as shipped, writes it in those cases for every acting kind |
| nothing about the agent's own container | `stop_stack` and `restart_stack` refuse the project the agent's container is in | `Docker.RefuseOwnContainer` shipped with the lifecycle verbs; a stack verb reaches the same container by another road |
| a stack whose containers are removed "disappears" | it disappears and raises `stack_recovered`, or `stack_degraded` if it was running | otherwise a pruned stopped stack leaves its `stack_degraded` alert open for good; `diffContainers` closes a removed container's alert the same way |
| "the application page and the database page" | the projects page | `internal/hub/web/templates` has `projects.html` and no page per application or database |
| "`mach` … SHALL show" | `mach remote stacks HOST` | no command was named, and `mach remote host` prints one table row |
| five tools "and a tool recount" | 134 becomes 139, one tool per route, no new parity exception, no progress | the parity test and the progress requirement now exist |
| `unit-and-container-lifecycle` "is widening the command-kind table in parallel" | it shipped; the vocabulary is 24 kinds and becomes 27 | `model.AllCommandKinds` |

## Decisions

**The agent selects by label in Go, from the unsanitised list.** CLAUDE.md: "Never pass a caller-supplied
string to a shell", and the delta's own rule that the Target is never a Docker `filters` value. `collect.Docker`
lists `GET /containers/json?all=1`, which takes no caller input, and compares
`Labels["com.docker.compose.project"] == project`. It reads `dockerContainer.Labels` before `sanitizeLabels`:
the cap of 64 labels is what a report costs, not what a project is. Rejected: reusing `Containers()`, whose
result is already sanitised and would let a verb skip a container the project owns.

**One method per verb on `collect.Docker`, one helper beneath them.** `StartStack`, `StopStack` and
`RestartStack` sit beside `Start`, `Stop` and `Restart` and call the same per-container request those make
(`lifecycle` and `Restart`'s), 4 at a time through a semaphore, the shape `sampleContainers` has. The Docker
socket stays in `internal/collect` (CLAUDE.md, "The agent"). Rejected: looping over `Start`/`Stop` from
`internal/agent`, which would put the concurrency bound and the own-container check outside the package that
owns the socket.

**The deadline is the collector's, 20 seconds, under the agent's 25.** `agent.timeoutFor` keeps
`commandTimeout` for the three kinds; the collector derives a 20-second context from the one it is given and
writes `no answer: <name>` for every container whose call had been sent and had not returned — it may have
taken effect — and `not reached: <name>` for every one whose call was never sent. `stop?t=10` on more than eight
containers cannot finish in 20 seconds at 4 at a time, and the delta says such a stack answers `ok` false with
what it reached. Rejected: a longer timeout for the kind — the hub's command timeout and the API's 504 are
shared by every command, and a stack verb that takes minutes is a deploy by another name.

**The own-container check is whole-stack and happens before the first call.** The collector resolves its own
id from the mountinfo path `RefuseOwnContainer` set and compares the selected containers' ids, which the list
call already returned in full, with `ownIDs`: that id and every container whose `HostConfig.NetworkMode` joins its
network (`container:` and its id, an id prefix or its name), because under `network_mode: container:X` the mounts
are X's and the agent is X or one of those. `stop_container` asks the same `ownIDs`; no inspect is needed here. One
match refuses the command with
`ErrOwnStack` (`refused: the agent's own stack`). Rejected: skipping the agent's container and stopping the
rest — a stack reported `partial` by an agent that half-stopped its own project is a state nobody asked for.

**A stack that returns closes the alert its going opened.** `docker compose down` then `up` removes the
containers of a running stack and creates new ones: `stack_degraded` (gone), then a stack the previous
snapshot does not hold. The delta's "never seen raises nothing" would leave that alert open for good — the
hole the container diff has today for a container that vanishes while running and returns, which this change
does not touch. `diffStacks` therefore asks the store whether a `stack_degraded` alert is open for the host
and project, only for an unseen stack that reports `running`, and raises `stack_recovered` if so. The read is
`OrgStore.AlertOpen(ctx, kind, hostID, subject)`, by the alert's own columns, so the key format stays in
`internal/hub/alert`. `application-health` plans the same function for its own diff; the line that merges
second keeps the one already there. Rejected: raising `stack_recovered` for every unseen running stack — an
event for every project of every host that joins.

**`Service` checks the snapshot before it queues.** `Service.StartStack`, `StopStack` and `RestartStack` take
`(ctx, p, host, project)`: `ValidName`, then `Stack` on the stored containers — `store.ErrNotFound`, the
door's 404, when the project is not there — then the shipped `restart` helper with the kind, so the event
rules are the helper's. The helper's message gains the noun: `stop of stack <project> requested by …`. No
scope check in `Service`: the doors check `act`, as they do for every command.

**Owner is derived where ownership is already known.** `Stacks(containers, ownApplicationIDs,
ownDatabaseIDs)` is pure, like `DiscoverApplications`, and reads the trailing id with the same
`composeProjectTrailingID`. `Service.Stacks` loads the two id sets exactly as `DiscoveredApplications` does.
Ingest's diff does not need owners and passes nil sets.

**The stack diff reads the two snapshots `diffContainers` already holds.** `ReplaceContainers` returns the
previous snapshot; `diffContainers` hands it and the new one to `diffStacks`, so there is no second read and
no window between the two diffs. It is skipped when the report's Docker is unavailable, and never runs when
`ContainersFailed`, because `diffContainers` itself does not.

**No runbook step kinds.** The delta names none, and a runbook's step vocabulary is closed exactly as
`model.CommandKind` is (`ai-operations`). A stack step is a change of its own.

## Wire shapes

```json
{"host_id": "a1b2c3d4", "project": "shop-prod-web-0a1b2c3d", "environment": "prod",
 "owner": "application", "state": "partial", "services": ["db", "web"],
 "containers": [{"id": "…", "name": "shop-prod-web-0a1b2c3d-db-1", "state": "exited", "labels": {}}]}
```

`owner` is `application`, `database` or `discovered`; `state` is `running`, `partial` or `stopped`.
`DiscoveredApplication` gains `"state"`, omitted when its `source` is not `compose`. A verb answers the
command result every command endpoint answers: `{"ok": false, "output": "stopped a\nno answer: b\nnot reached:
c", "error": "…"}`.

**A container that exited 0 is not left out here.** (Owner, 2026-12-13, "By restart policy": the rule that later
leaves one out applies only under a restart policy of `no`, empty or `on-failure`.) A stack's state counts every non-
running container,
`exited` included, so a one-shot service holds its stack `partial`. `application-health` section 9, built after
this line has merged, leaves such a container out of both the state and the diff; this line is built without it.
