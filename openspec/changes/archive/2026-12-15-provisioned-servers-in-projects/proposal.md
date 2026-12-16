## Status

Answered 2026-12-15 by the owner in chat, "Approve all", to the batch's list of recommendations: decisions 2 to 4
take their recommendation. Decision 1, migration `037`, was approved the same day in chat, "Yes, all four", to
migrations 036 to 039.

Planned 2026-12-14 for batch 4, `batch/platform` (cut from master f98798d); nothing is built. Backlog since
2026-09-20. The plan was checked against the code and against `project-access`, which shipped in batch 3;
`design.md` records what that check changed and `tasks.md` is the build.

It waits on the owner for four answers. None is recorded yet, and `tasks.md` 0.1 holds the build until each
line below carries the owner's words and date.

1. **Migration.** One migration, `037_cloud_server_placement.sql`, the second of the batch's fixed order
   (`more-databases` takes `036`, `preview-deployments` `038`, `security-hardening` `039`): two nullable columns on
   `cloud_servers`, each a foreign key
   that sets null, and nothing else. CLAUDE.md asks for an explicit yes. Recommended: yes. Without it the
   placement half cannot be recorded and only the reboot half is built.
2. **No automatic host tags.** The backlog proposal tagged the new host `project:<name>` and `env:<name>`.
   Recommended: drop them. Placement is recorded on `cloud_servers` and read through project reach, so a
   member who does not reach the project sees the server as unplaced. A host tag is readable by every member
   of the organization, so the two tags would hand a project's name to members the `project-access` spec
   answers 404; nothing shows a host's tags today (no page, no host filter), so they would buy no view; and a
   renamed project would leave them wrong. The alternative is to keep the tags and state the disclosure as a
   limit, as the event log already is one; `design.md` says what that adds to the build.
3. **Who may place a server.** Recommended: provisioning stays an organization-scoped write under the
   organization role, exactly as today, and naming a project additionally needs the effective role of
   `operator` in that project: a project the caller does not reach is a 404 and a `viewer` grant is a 403.
   A token restricted to a project stays refused every cloud write, into its own project included
   (`project-access` decision 7). Placement confers nothing: a grant on the project gives no access to the
   host, and deleting or rebooting a placed server stays with the organization role.
4. **The reboot ships here, with a button.** `reboot_server` is a disruptive call through two clients no real
   account has answered (`verify-cloud-providers`). Recommended: build it, soft reboot only, and add what the
   backlog proposal left out: a Reboot button on `/cloud`, behind `requireOperator` and a confirmation, since
   a person recovering a wedged host is on the dashboard and a tool with no page beside it is a thing an AI
   operator can do that a person cannot. No CLI command. The alternative is to move the reboot to its own
   change after `verify-cloud-providers`.

## Why

**What.** A provisioned server is placed into a project and an environment at the moment it is created, so
the record of the machine says what it was created for; and a provider-side `reboot_server`, the one
lifecycle verb an agent cannot perform on its own host once that host has stopped answering.

**Why this shape.** Both halves already have somewhere to live. `cloud_servers` carries an organization and a
host and nothing else about where that host belongs, while the `projects` spec already has the hierarchy an
application is deployed into. Provisioning is the one moment when somebody is already saying what the machine
is for, and throwing that away means saying it again, by hand, after the agent reports. The reboot is the
other half of the same observation: everything machinator does to a host, it does through an agent on that
host, which is exactly the thing that is unavailable when a host has wedged — `restart_unit` cannot reach a
kernel that has stopped scheduling. The provider can, and it is reached from `internal/hub/cloud` like every
other provider call.

**Why it waits.** Nothing waits on another change. `contabo-provider` is not in this batch and is not built,
so the reboot has two clients; that change adds its own `RebootServer` when it lands, since the interface will
not compile without one. What this change deliberately does **not** do is wait for `verify-cloud-providers`:
`reboot_server` is written from the same public references the rest of `internal/hub/cloud` is, and it carries
the same unverified caveat the existing calls carry.

## What Changes

- Adds `project_id` and `environment_id` to `cloud_servers`, both optional, and `project` and `environment` to
  the `POST /api/cloud/servers` body, the `provision_server` tool input, the `/cloud` form and
  `machinator cloud server add` (`--project`, `--env`).
- Adds `project_id` and `environment_id` to what `list_cloud_servers`, `get_cloud_server`,
  `GET /api/cloud/servers` and `GET /api/cloud/servers/{id}` return, each `""` for a server that has none and
  for a caller that does not reach the project. Keys are added; none is renamed or removed.
- Adds the rule that naming a project needs the effective role of `operator` in it (decision 3).
- Adds the rule that removing a host removes that host's own tags in the same transaction, which is what
  deleting a project, an environment or an application already does for theirs and what deleting a host does
  not do today.
- Adds `reboot_server`: a fifth method on `cloud.Provider`, `POST /api/cloud/servers/{id}/reboot` behind
  `act`, the `reboot_server` MCP tool behind `act` (the catalogue goes from 146 to 147 on its own; 148 on
  `batch/platform` at this line's merge, after `more-databases`' `destroy_database`), a Reboot button on
  `/cloud`, an `action` event naming the actor and a `server_rebooted` event.
- Adds the `server_rebooted` event kind to `internal/model`.
- Adds the next unused migration: two nullable columns on `cloud_servers` and nothing else (decision 1).
- Adds no command kind. A provider-side reboot is not something an agent does, so `model.CommandKind` is
  untouched and no host is asked anything.
- Adds no tag written by machinator (decision 2), no table, and no change to `go.mod`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `cloud-provisioning`: a provisioned server names a project and an environment, read and written through
  project reach, and can be rebooted at its provider. `cloud.Provider` gains a fifth method and the catalogue
  one call per provider.
- `projects`: deleting a host deletes that host's tags, closing the one gap in a rule the other three targets
  already keep.
- `cli`: `machinator cloud server add` gains `--project` and `--env`, and `server list` shows the placement.

## Prerequisites

The owner's four answers above (Blagoj). `cloud-provisioning`, `projects` and `project-access` are built.
`contabo-provider` is not a prerequisite.

## Impact

Builds on `cloud-provisioning`, `projects` and `project-access`. Changes the `cloud-provisioning`, `projects`
and `cli` specs by delta, and five more by hand at archive (`tasks.md` 11.1): the `api` route table, the
`mcp` tool table and count, the `store` migration list and `cloud_servers` columns, the `dashboard`
cross-reference to the cloud page, and the `project-access` list of organization-scoped writes. One
migration, `037_cloud_server_placement.sql`: `project_id` and `environment_id` on `cloud_servers`, each a
nullable foreign key that sets null. One new route, `POST /api/cloud/servers/{id}/reboot`; one new
dashboard route, `POST /cloud/{id}/reboot`; one new tool, `reboot_server`; one new event kind,
`server_rebooted`; no new `model.CommandKind`; no new table.

The `api` spec's route table and the `mcp` spec's tool table each gain one row by hand at archive, and the
recount covers the total (`tasks.md`, section 11). Neither table is carried into a delta here: both are single
requirements of well over a hundred rows, other lines of the batch are editing the same two files, and
transcribing a contract in order to add a line to it risks corrupting the contract. Both new rows are spelled
verbatim in this change's `cloud-provisioning` delta instead.

**Out of scope until the adapters are verified.** Resize, snapshots, volumes, firewalls and provider DNS are
not added. Every one of them changes what a machine costs or what can reach it, and neither client has
exchanged a request with a real account — see `verify-cloud-providers`. A reboot is the exception that earns
its way in now: it is the one provider call whose absence leaves an operator with no way at all to recover a
host, and it changes neither the bill nor the network.

**Out of scope here.** Moving a server to another project after it is created, a `project` filter on the
server listing, showing the placement on a host's own page, and a force-off. Each is a later change with its
own argument.

**Why a column on `cloud_servers` and not on `hosts`.** The `projects` spec is explicit that a host record
gains nothing from the hierarchy — "the relation lives on the application" — and a host genuinely can carry
applications from more than one project. The placement is therefore recorded where it is a fact, on the
record of what was asked of the provider, and it stays a record: nothing in machinator decides access to a
host from it.
