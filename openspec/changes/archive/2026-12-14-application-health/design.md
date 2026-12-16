## Context

The proposal and the delta were drafted before `mcp-parity` and `mcp-progress-and-resources` shipped. This file
records what was checked against master at 9e6cdba, what the delta now says differently, and the decisions the
tasks lean on. The change's own spec calls for one migration, `031_application_health.sql`, the next unused
number after `030_two_factor.sql`.

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| "adds no tool", the `mcp` tool table untouched | no tool is added, and `create_check` gains the input `application` | `mcp-parity` added `create_check`, and its input-schema test (`testdata/tool_inputs.json`) holds every tool's properties |
| the foreign key is `ON DELETE SET NULL` | `ON DELETE SET NULL (application_id)` | on a composite key a plain `SET NULL` nulls `checks.org_id` too, which is `NOT NULL`: deleting a bound application would fail |
| "a transition into or out of the empty string SHALL raise nothing" | into it, nothing; out of it into `unhealthy` raises; out of it into `healthy` resolves an alert that is open | see "The health diff" below: the snapshot is replaced whole, so the rule as written lost both an alert and a resolution |
| nothing about a removed container | a stopped container that is removed closes its `container_unhealthy` alert | `diffContainers` already closes `container_exited` that way; the new alert would otherwise stay open for good |
| an image with no health check reads as the empty string, "not known" | `none`, a value of its own, beside the empty string for a skipped or absent inspect | a container recreated under its name from an image with no health check reported empty for ever, and a `container_unhealthy` alert open for the old one never closed; the two cases differ in what they permit, see "The health diff" |
| a container not running counts as `degraded` whatever it exited with | one in state `exited` with exit code 0 and a restart policy of `no`, empty or `on-failure` is left out of an application's health | a one-shot service that finished its work read `degraded` for good; see "A finished container" |
| "the application page" | the projects page (`/projects`) and the host page's Applications table | `internal/hub/web/templates` has no page per application |
| `health` on `list_applications` | also `get_application`, `list_discovered_applications`, the create and update answers, and `machinator://hosts/{host}` | those tools and the resource exist now and answer the same shapes |
| nothing about how a list derives health | in bulk, two reads | the `dashboard` spec forbids one query per application on the projects page |

## Decisions

**Health reaches `Report.Containers` through `Stats`' return, not through `ContainerSample`.** The delta: read
from the inspect the collector already makes, no second request. That inspect is inside `collect.Docker.Stats`,
which answers a `model.ContainerSample`; health is a state of the container and belongs on `model.Container`.
`Stats` becomes `Stats(ctx, id) (model.ContainerSample, string, error)`, the string the health; `dockerInspect`
gains `State.Health.Status`, which a successful inspect with no `Health` object or with Docker's `none` reads as
`none`; `sampleContainers` returns the healths by container id beside the samples and
`BuildReport` writes them onto `rep.Containers`. A failed `Stats` leaves the empty string, which is the delta's
"skipped"; a successful one on an image with no health check is `none`, which is not. Rejected: a `Health`
field on `ContainerSample` — it would put a state in a table of measurements,
`container_samples`, or need a `json:"-"` field that exists only to be copied. Rejected: a second method on
the collector that inspects again — the delta forbids the second request. The interface change (`Stats`'
return, and `ExitCode`, below) touches
`agent.DockerCollector` and its three fakes (`internal/agent/agent_test.go`, `fleet_test.go`,
`internal/e2e/e2e_test.go`); SSH mode embeds `*collect.Docker` and follows.

**The snapshot holds the last known health; the report holds what was read.** The delta's scenario: a skipped
inspect raises nothing and "the next report carrying a known value is what is diffed against". The snapshot is
replaced whole on every report, so that only holds if the stored value survives the gap. Ingest, before
`ReplaceContainers`, copies the previous row's health onto a reported container whose health is empty, whose
state is `running` and whose id equals the previous row's (matched by name, compared by id). A recreated
container has a new id and starts from what it reports. Rejected: a second column for "last known" — the
spec calls for one column, and a read wants the last known value anyway.

**The health diff.** With carry-forward in place the rules are, for a container the hub has seen, by name:

| Stored | Reported | Event |
|---|---|---|
| anything but `unhealthy` | `unhealthy` | `container_unhealthy` |
| `unhealthy` | `healthy` | `container_healthy` |
| `starting` or empty | `healthy` | `container_healthy`, only if a `container_unhealthy` alert is open for the host and name |
| anything but `none` | `none` | `container_healthy` (`<name> has no health check`), only if a `container_unhealthy` alert is open |
| name not seen | `healthy` or `none` | `container_healthy`, only if a `container_unhealthy` alert is open |
| anything | `starting` or empty | none |

Row 1 includes the empty string because a container restarted between reports is stored as exited with no
health, and a health check with a short interval fails before the next report: the delta as drafted would never
alert on it. Row 3 exists because `unhealthy → exited → starting → healthy` never puts `unhealthy` and `healthy`
in adjacent snapshots, and the delta requires that sequence to resolve the alert. Row 4 is the same hole for an
image with no health check: recreated under its name it reports `none`, never `healthy`, and with carry-forward
a skipped inspect cannot be mistaken for it. Row 5 is the hole for a container that vanished while running and
`unhealthy` and came back under a new id: the snapshot was replaced whole, so the name is unseen, and an unseen
container raising nothing would leave the alert open after a `compose down` and `up`; `compose-stacks` closes
the same hole for stacks. Rows 3, 4 and 5 are three of the four places ingest reads the alert bookkeeping; the
fourth is the removal of a stopped container, below. No other transition reads it, and a `healthy` or `none`
that is none of these four raises nothing and asks nothing. The lookup is one indexed read of `alerts` by key
(`alertKey(container_unhealthy, host, name)`), made at most once per container per start or first sighting,
never per report: a container steady at `healthy` or `none` is stored as that and never asks again. A host
joining the fleet costs one such read per healthy or `none` container, once. Rejected: raising
`container_healthy` on every arrival at `healthy` and letting alerting ignore the ones that resolve nothing — it
writes an event for every container of every deploy, and the delta says a deploy raises nothing. Rejected:
keeping `unhealthy` in the snapshot across an exit — a read would show an exited container as unhealthy.
Rejected: reading `none` as the empty string — the recreated container's alert would stay open.

**A finished container is left out of an application's health, and its exit code comes from an inspect.**
`model.Container` has no exit code, and the list call `collect.Docker` makes (`GET /containers/json?all=1`)
answers `State` and a human `Status` such as `Exited (0) 3 hours ago`, no code. The inspect the collector
already makes is made for running containers only, so its `State.ExitCode` is never read. The reliable source is
`State.ExitCode` on that same inspect endpoint, made for each container in state `exited` that carries a compose
project label (the only ones an application or stack reads), under the bound the running ones are under, 4 at a
time and 5 s a call, a failed one skipped and logged at Debug: `Container.ExitCode` is a `*int`, `NULL` when
unknown, and `containers.exit_code INTEGER` joins migration 031, a guarded column the previous release's inserts
ignore. Ingest stores what the report says; a skipped inspect leaves `NULL`, which counts as not running, the
conservative reading. `ApplicationHealth` stays pure: it drops from its input every container in state `exited`
with `ExitCode` 0, and what is left is read as before. Rejected: parsing `Exited (0)` out of `Status` — the
spec's own reason for not parsing `(healthy)` holds, and a daemon that rewords it would turn every finished
service into `degraded` silently. Rejected: a label heuristic for "one-shot". An application with only finished
containers has
no known containers and reads `unknown` unless a check says otherwise.

**Decision (owner, 2026-12-13): By restart policy.** Exit code 0 alone is not "finished": `docker stop` of a
long-running service usually exits 0 too, and a stopped web server read as a finished job kept health green. The
same inspect also answers `HostConfig.RestartPolicy.Name`, and the collector returns it with the code in one
request (`Docker.Exit`, never a second call). `Container.RestartPolicy` (`json:"restart_policy,omitempty"`) is
stored in `containers.restart_policy TEXT`, nullable, added to migration 031 in place (the migration is
unreleased). One method, `model.Container.Finished`, decides: state `exited`, `ExitCode` 0 and a policy of the
empty string, `no` or `on-failure`; both `ApplicationHealth` and the stack state call it. With `always` or
`unless-stopped` the container is meant to be running, so an exited one is not running whatever its code. Ingest
carries the stored policy wherever it carries the exit code (same id, both exited, the report's missing).

A stack's `state` leaves such a container out too, so that `health` and `state` never disagree about it: a stack
whose only non-running containers exited 0 is `running` and raises no `stack_degraded`, and one whose containers
all did is `stopped` (health `unknown`). That change is to `compose-stacks`' derivation and is made in section 9
of the tasks, after it has merged; the `compose-stacks` line is built without it.

The alert key is built by `internal/hub/alert`; ingest asks through a small exported function there or a store
read taking kind, host and subject, so the key's format stays written once.

**`ApplicationHealth` is pure and its inputs are assembled in bulk.** Signature:
`ApplicationHealth(containers []model.Container, checksDown []bool, offline bool) model.ApplicationHealth`;
`len(checksDown)` is the number of bound, enabled checks. `Service` assembles the inputs for a whole list with
two store reads — the containers of a set of hosts, and every bound enabled check with its latest result — and
the hosts' `Online` it already has. An application's containers are those on its hosts whose compose project
ends with its id (`composeProjectTrailingID`). Rejected: deriving inside the store with SQL — the delta wants a
function a test drives with slices.

**`health` is a field of `model.Application`, filled by `Service` on every read and never stored.** The
application reads all return `model.Application`, which is also what the API encodes; a wrapper type would
change every signature for one key. The store neither reads nor writes it, and a value in a request body is
overwritten. Rejected: `ApplicationView` — a second name for one concept (CLAUDE.md, "One name per concept").

**A bound check counts while enabled; no result yet is not down.** Otherwise a disabled check would hold an
application `degraded` with nothing probing it, and a check added a second ago would. This is the fleet
overview's own reading of a failing check.

**Migration 031 is guarded and only adds.** `.claude/rules/go.md`: every migration guards itself, expand then
contract, and the gate serves the previous release on the new schema. `ADD COLUMN IF NOT EXISTS health TEXT NOT
NULL DEFAULT ''` and `ADD COLUMN IF NOT EXISTS application_id TEXT` are invisible to the previous release's
inserts; `CREATE UNIQUE INDEX IF NOT EXISTS` on `applications(org_id, id)` cannot fail, `id` being the primary
key; the constraint is added inside a `DO` block that looks it up in `pg_constraint` first, since `ADD
CONSTRAINT` has no `IF NOT EXISTS`. `checks.application_id` is `TEXT` because `applications.id` is. No check
constraint on `containers.health` and no index on `checks.application_id`: the spec names neither.

**No threshold metric, no fourth event.** The delta's own decision, kept: alerting reaches health through
`container_unhealthy`, `container_exited`, `check_down` and, once `compose-stacks` is in, `stack_degraded`.

## Order

Sections 1 to 8 of `tasks.md` touch nothing `compose-stacks` adds and are built in parallel with it. Section 9,
a stack's health, needs `model.Stack` and `Stacks`, so it is built after `compose-stacks` has merged into
`batch/health` and `batch/health` has been merged into this line (a merge, never a rebase).
