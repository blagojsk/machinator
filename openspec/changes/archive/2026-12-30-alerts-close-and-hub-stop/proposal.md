## Status

In progress since 2026-12-30. The owner asked for both fixes in one release, and decided that an alert whose problem is
still there cannot be closed.

## Why

- A running container that is removed for good leaves its `container_exited` alert open for ever, since only a report
  naming it again resolves it. One day of one-off containers left 22 such alerts, and nothing can close an alert by
  hand (issue 23). The `databases` and `preview-deployments` specs solved this for their own containers only.
- Stopping the hub waits ten seconds for the agents' parked polls, then exits 1, so systemd records every upgrade as a
  failure (issue 22).

## What Changes

- When the hub stops it ends the parked command polls, the live streams, the dashboard's feeds and an MCP client's
  standing request at once, and exits 0.
- A container whose restart policy is `no` and that is gone writes `container_removed`, a new event kind that opens no
  alert, and the stack made only of such containers raises no `stack_degraded`. Compose projects
  machinator runs itself are left as they are. The agent reports the restart policy of running containers too; an
  unknown policy alerts as before.
- A container that is running again under a name with an open `container_exited` alert resolves it, also when the hub no
  longer remembers the container.
- Open alerts can be listed and closed: two routes (`GET /api/alerts`, `POST /api/alerts/{id}/close`), two tools
  (`list_alerts`, `close_alert`) and a dashboard page, `/alerts`. Closing is refused while the hub's last word on the
  subject still shows the problem.
- Timers, updates and certificates are judged against the host's open alerts themselves, not a memory of them, so a
  cause that returns after a close opens a new alert. A check that is enabled again and still fails alerts again.

## Capabilities

### Modified Capabilities

- `hub`, `api`, `mcp`, `dashboard`, `agent`, `application-health`, `compose-stacks`, `project-access`

## Impact

No migration, no command kind and no dependency. The tool count goes from 153 to 155. The one-off rule works for a host
once its agent is updated; until then its containers alert as today. An older hub ignores the new field on a running
container. Rolling back needs nothing.
