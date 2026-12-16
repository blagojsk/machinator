## Status

Built and archived with its code on `batch/mcp-and-control` (#168), 2026-12-12.

## Why

**What.** An MCP tool for every API route family an API token may call, so that the `product` spec's promise —
every capability available to an AI operator through MCP, with a scope and an audit event — is true rather
than nearly true. `internal/hub/api/table.go` registers 150 routes today and `internal/hub/mcp/mcpserver.go`
registers 72 tools; between them sit 56 tools' worth of things a person can do over the API and an AI operator
cannot do at all — create a check, add an alert route, read one runbook, rename a project, delete an
environment, set a tag, add a storage target, add a cloud credential.

**Why this shape.** CLAUDE.md already says a tool goes over `Service`, so a tool cannot see or do what the API
would not. That rule runs one way only. This change adds the other way and makes the two catalogues mirrors of
each other with a named list of exceptions between them, so the next route added is either mirrored or argued
against rather than quietly forgotten. The exceptions are not new: four of them are the refusals of principle
the `mcp` spec already carries — no streaming tool, no tool reaches sealed configuration, no tool defines a
task, no tool approves a runbook run — and the rest are routes an API token cannot call at all.

The one inversion goes the other way: `get_organization` is a tool with no route behind it, which is the same
rule broken from the other side. This change adds `GET /api/organization`, answering the `OrganizationView`
the tool already answers, rather than removing the tool: the organization's plan, host limit and subscription
status are what a client needs to explain a 402 to whoever is reading, and the dashboard, the CLI and MCP
should all read it from one place.

**Why it waits.** Nothing waits. Every route it mirrors is built, and every new tool is thin over a `Service`
method that already exists. What is left is the tools, their scopes, their inputs, the one route, and the
tests that drive each of them through the SDK's in-memory transport.

## What Changes

- Adds 56 MCP tools, one per API route family that has none, named in the API's own style and carrying the
  scope the route carries: `list_releases`, `mount_metrics`, `get_proxy`, `export_events`, `create_check`,
  `delete_check`, `create_channel`, `delete_channel`, `list_routes`, `create_route`, `delete_route`,
  `create_status_page`, `update_status_page`, `delete_status_page`, `create_cleanup_schedule`,
  `delete_cleanup_schedule`, `get_project`, `update_project`, `delete_project`, `list_environments`,
  `get_environment`, `create_environment`, `update_environment`, `delete_environment`, `get_application`,
  `update_application`, `delete_application`, `delete_variable`, `import_variables`, `resolved_variables`,
  `list_tags`, `set_tag`, `remove_tag`, `get_alert_rule`, `get_git_source`, `delete_git_source`,
  `delete_registry`, `create_tunnel_credential`, `delete_tunnel_credential`, `get_database`,
  `delete_database`, `get_backup_schedule`, `set_backup_schedule`, `delete_backup_schedule`,
  `list_storage_targets`, `create_storage_target`, `delete_storage_target`, `list_cloud_credentials`,
  `create_cloud_credential`, `delete_cloud_credential`, `cloud_credential_options`, `get_cloud_server`,
  `get_runbook`, `update_runbook`, `delete_runbook` and `list_runbook_runs`.
- Adds one route, `GET /api/organization`, `read`, answering the same `OrganizationView` `get_organization`
  answers, so no tool sees what the API does not.
- Adds the rule that every API route family an API token may call has a tool, with the exceptions named and
  reasoned in one place: the streaming pair and the stream reader, a task's definition, a runbook approval, a
  source's, registry's or credential's sealed material, the application hook that mints a webhook secret, the
  agent-facing routes, the three webhook receivers, `GET /version` and `GET /api/openapi.json`.
- Replaces the requirement that fixes the tool count at a number in its own prose with one that states the
  count in the tool table's own heading and has the inventory test recount it, so a change that adds a tool
  modifies that requirement instead of silently falsifying a scenario.
- Adds no command kind, no table and no migration. `set_tag`, `remove_tag`, `import_variables` and every other
  act tool writes the `action` event naming the actor that its route already writes; `resolved_variables` is
  `act` and writes none, as its route writes none.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `mcp`: the tool table grows to 134 rows — today's 72 tools, the three snooze tools among them and now counted
  in the table, the six `unit-and-container-lifecycle` ships first, and this change's 56; the tool-count
  requirement is replaced by one that keeps the count in the table's heading; and the parity rule and its
  exceptions are written down. The four refusals of principle already in the spec are unchanged and are what the
  exception list points at.
- `api`: one route, `GET /api/organization`. Nothing already in the route table changes; the block carries
  the six lifecycle routes `unit-and-container-lifecycle` ships first.

## Prerequisites

none (Blagoj); every route this mirrors is built.

## Impact

Builds on `api` and `mcp`, and reaches every capability whose routes it mirrors: `agent`, `ai-operations`,
`cloud-provisioning`, `databases`, `deploys`, `git-sources`, `hosted-mode`, `projects`, `proxy`,
`status-pages`, `tunnels` and `variables`. Touches `internal/hub/mcp` and, for the one route,
`internal/hub/api`. `internal/hub/store` changes in one place: `EventsForExport` gains the keyset bound
`export_events` pages with. Every other tool calls a `Service` method that exists.

The count in the table's heading is 134 because this change is built after `unit-and-container-lifecycle`: 72
tools today, 78 once the six lifecycle tools ship, and 56 more here. Both MODIFIED tables carry the lifecycle
rows for the same reason, since a MODIFIED requirement replaces its whole block. `export_events` is the one tool
whose answer is not its route's: the route streams and a tool cannot, so it answers a bounded page. The change
`project-access` adds three tools of its own; whichever of the two is archived second restates the heading from
the inventory test's own recount — which is what the replaced count requirement exists to make routine.
