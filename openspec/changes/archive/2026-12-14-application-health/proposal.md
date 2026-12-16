## Status

Built on `batch/health` (PR #173), 2026-12-13; archived in the commit that ships it. Migration
`031_application_health.sql` (owner's yes to a migration where a change's own spec calls for one, 2026-12-11).
No open question. Owner decision 2026-12-12 ("Yes to both"): migration 031 carries `containers.exit_code`.
Owner decision 2026-12-13 ("By restart policy"): migration 031 also carries `containers.restart_policy`, and exit
code 0 counts as finished only under a restart policy of `no`, empty or `on-failure`.

## Why

**What.** Health as a state machinator knows rather than infers: a container's own Docker health status
ingested and diffed like any other state, a check that may be bound to an application so its failure counts
against that application, and a derived application health — `healthy`, `degraded`, `down` or `unknown` —
computed from the two and returned everywhere an application is read.

**Why this shape.** Machinator already renders a health check onto the host and never reads one back. The
`runtime-settings` spec makes `healthcheck` a first-class field of a compose service, validated, rendered into
`machinator.settings.yml` on every deploy — and then nothing in the hub ever looks at what Docker made of it.
A container that is running and failing its own health check reads as `running` on every page and in every
tool, which is precisely the case the check was written to catch. Docker already knows the answer and puts it
in `State.Health.Status` on the inspect call the agent makes for every running container anyway, so the whole
of part (a) is one field on a response the collector already parses. Part (b) is one nullable column: a check
is an HTTP probe of a URL, and the URL of an application is the one fact that ties the two together, which
nothing records today. Part (c) is a pure function over the two, which is how `DiscoverApplications` is
written and how it is tested.

**Why it waits.** Nothing waits. `runtime-settings` is built and is where a health check is written;
`discovered-applications` is built and is the pattern the derivation follows; the hub's container diff is
built and is where the new events come from; checks, applications and their reads are all built. Nothing
outside machinator is involved. The part of this that reads a stack's health lands with `compose-stacks`; if
that has not shipped, the container and application halves of this stand on their own.

## What Changes

- Adds `Container.Health` — `healthy`, `unhealthy`, `starting`, `none` when the inspect succeeded and the image
  declares no health check, or empty when it is not known (not running, or the inspect was skipped) — read from
  `State.Health.Status` on the `GET /containers/{id}/json` call the collector already makes. Adds
  `Container.ExitCode` for an exited container, read from the inspect the collector makes for it, so a one-shot
  service that exited 0 under a restart policy of `no`, empty or `on-failure` is left out of an application's
  health. Adds `Container.RestartPolicy`, read from `HostConfig.RestartPolicy.Name` on that same inspect: a
  container with `always` or `unless-stopped` is meant to run, so one that exited, whatever its code, is not
  running (a `docker stop` of a web server exits 0).
- Adds two event kinds, `container_unhealthy` (warning) and `container_healthy` (info), diffed by ingest.
- Adds a nullable `checks.application_id`, so a check counts against one application.
- Adds `model.ApplicationHealth` — `healthy`, `degraded`, `down`, `unknown` — derived in one pure function
  from an application's containers and its bound checks, and carried by every application read, by discovered
  applications, by stacks and by `incident_summary`.
- Adds migration `031_application_health.sql`: `containers.health`, `containers.exit_code`, `containers.restart_policy`,
  `checks.application_id`, and a unique on `applications(org_id, id)` so the check's foreign key is composite
  and cannot cross an organization.
- Adds `application` to `POST /api/checks`'s body and to the `create_check` tool's input, `application_id` to
  a check wherever one is read, and `health` to the application, discovered-application and stack reads over
  the API, MCP and the dashboard.
- Adds no command kind, no route and no tool: health is a key on things that are already read, and the tool
  count stays what the batch branch holds.

## Capabilities

### New Capabilities

- `application-health`: the container health field and its events, the binding of a check to an application,
  the derivation of an application's health, and what each of the four values means.

### Modified Capabilities

- `ai-operations`: `incident_summary` carries the health of the applications on the host it was asked about.
  Nothing else about it changes.

## Prerequisites

none (Blagoj); `runtime-settings`, `discovered-applications`, the container diff in `hub`, and checks and
applications are all built. `compose-stacks`, if it ships first, is what gives a stack a health too.

## Impact

Touches `agent` (one more field off an inspect the collector already makes), `hub` (one more diff in ingest),
`store` (three columns and one unique index), `api`, `mcp` and `dashboard` (a `health` key on reads that exist,
and `application` on a check's body) and `ai-operations` (`incident_summary`). Adds a migration and two event
kinds. Adds no table, no command kind, no route and no tool.

The `api` route table and the `mcp` tool table gain no rows; the response and body shapes they name gain keys,
which the API contract allows — a key is added, never renamed or removed. One row of the `mcp` tool table
changes: `create_check`, which `mcp-parity` added after this was drafted, gains the optional input
`application`, a hand edit at archive time beside the two event kinds the `hub` spec's alert pairs gain.
