## Status

Proposed 2026-12-10 on `feat/notification-snooze`; revised the same day to answer review. The owner, in chat: the
design as described (org, host and subject levels, the most specific setting winning, an explicit "don't snooze"
override), a per-snooze severity floor off by default, and "Yes, new branch with a migration". Built after
`fleet-self-monitoring` (PR #154) and `cert-expiry` (PR #156) merge.

## Why

The owner, 2026-12-10: "make sure notifications can be snoozeds in inheritance and precedance order", "from whole
server up to a service", "keep the org wide level". Today the notifier (`internal/hub/alert`) opens one alert per
(kind, host, subject) and notifies every channel whose route matches; nothing can hold a notification during
planned work, a known incident or a noisy host, short of removing the route and forgetting to put it back.

## What Changes

- **Snoozes.** A snooze has a level (`org`, `host` or `subject`), a `host_id` for the host level and for the
  subject level of a unit or container, a `subject` for the subject level (a unit, container or check name; a timer
  is a unit row, so it is snoozed as a subject), a `mode` (`snooze` or `unsnooze`, the explicit "don't snooze"),
  `until` (required, at most 30 days ahead), an optional `reason`, an optional `min_severity` floor that still
  notifies at or above it, and the actor who set it.
- **Precedence.** For an opening, the active snoozes that cover it are looked up at the subject level, then the host
  level, then the org level; the first level with any match decides, and within a level the latest `created_at`
  wins. `unsnooze` at a lower level notifies whatever a broader level says.
- **Events are untouched; notifications are held.** The event is recorded and the alert opens or resolves as today.
  A held opening is marked on the alert (`held_by`, the snooze id). A resolution is silent if and only if the
  alert's `held_by` is set when it resolves. `runbook_pending` and `subscription_lapsed`, which ask a person to act,
  are never held.
- **Release.** An alert records its `severity` and `message` when it opens, so a held alert can notify weeks later
  without its events. Adding a snooze, removing one, or one expiring decides the held alerts again; each one that
  is let through notifies once.
- **Surfaces, at parity.** API `GET /api/snoozes`, `POST /api/snoozes`, `DELETE /api/snoozes/{id}`; MCP tools
  `list_snoozes`, `add_snooze`, `remove_snooze`; CLI `machinator snooze list|add|remove` (and through `remote`).
  Each `Snooze` in `GET /api/snoozes` and `list_snoozes` carries `held`, the alerts it currently holds, so an AI
  operator can read them. The dashboard's event log page (`/events`) lists active snoozes with the alerts each holds,
  read-only. Adding and removing need the `act` scope and write an `action` event naming the actor.
- **Store.** One migration, `029_snoozes.sql`: table `snoozes` (organization-scoped, row-level security) and the
  columns `alerts.severity`, `alerts.message` and `alerts.held_by`. Three routes and three tools are added (the
  tool count goes from 69 to 72); no command kind.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `hub`: holding notifications under a snooze, the resolution rule, the exempt kinds, and releasing.
- `store`: the `snoozes` table, the three `alerts` columns, the migration and the cross-organization release sweep.
- `api`, `mcp`, `cli`: the snooze surfaces.
- `dashboard`: the event log page lists active snoozes and what each holds.
