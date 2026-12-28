## Status

Built 2026-12-28. The owner asked why hosts that run applications as systemd services show none.

## Why

The host page's "Applications" table lists only what machinator deployed. Applications brought up by Docker Compose are
in a second table, and an application that runs as a systemd service is only a unit among backups and certificate
renewals. A host with five applications can show none. The overview page also lacks the count its spec asks for, and
the API's count includes managed databases that the host's own list leaves out.

## What Changes

- A hub setting, `--app-units`, names the services that are applications. They become discovered applications, with a
  health of their own, in the API, the MCP tools, the incident summary and the dashboard.
- The host page lists deployed and discovered applications in one table.
- The overview page counts them per host, and every count comes from the derivation the list uses.

## Capabilities

### Modified Capabilities

- `discovered-applications`, `application-health`, `configuration`, `dashboard`, `hub`, `project-access`

## Impact

No migration, no route, no tool, no change to an agent and no dependency. A hub without the setting discovers what it
did before. `DiscoveredApplication` gains `unit`, absent when there is none. Rolling back needs nothing: an older hub
ignores the variable.
