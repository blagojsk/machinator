## Context

Alerting is one notifier behind `Service.Emit` (hub spec: "Every state change becomes an event through one sink, and
alerting only ever consumes events"). Routes pick channels by kind, host and severity. A check's events carry no
host, so a check sits directly under the organization. A timer's alerts are `unit_failed` events on the timer row's
name, so a timer needs no level of its own.

## Decisions

- **Hold notifications, not events** (hub spec: alerting only consumes events). Rejected: dropping or tagging events,
  which would change the record the API, MCP and dashboard read.
- **Three levels, first match decides.** Subject (`host_id`, `subject`; for a check, empty `host_id` and the check's
  name), then host (`host_id`), then org. The level is named `subject`, never `service`, since CLAUDE.md keeps
  "service" for systemd's. A level decides only if one of its active snoozes covers the event; the latest
  `created_at` at that level wins, so `unsnooze` on one unit beats a host snooze and a later host snooze beats an
  earlier one. Rejected: merging levels (union of silences), which cannot express the owner's override.
- **`until` is required and bounded.** At most 30 days ahead; an open-ended snooze is the forgotten route removal this
  replaces. The bound is a constant, not a setting.
- **The severity floor is per snooze and off by default** (owner's choice). An event at or above `min_severity`
  notifies through it. The floor is `warning` or `critical`; `info` is refused, because nothing ranks below it and it
  would hold nothing.
- **The alert carries what a release needs.** The same migration adds `alerts.severity` and `alerts.message`, set
  when an alert opens, held or not. Events are pruned after 48 hours (`defaultRetention`) while a snooze lasts up to
  30 days, so a release cannot rebuild a notification from events. The release payload is the alert's kind, host,
  subject, severity, message and `opened_at`, with a new `released` key set to `true` (a key is added, never
  renamed). Rejected: keeping events longer, which changes retention for everyone. Alerts opened before the
  migration have empty values and no `held_by`, so nothing ever releases them.
- **A resolution follows what the opening did.** It is silent if and only if the alert's `held_by` is set when it
  resolves; otherwise it is sent as today. Nobody heard a held alert open, so telling them it closed is noise; an
  alert that did notify has people waiting for its all-clear, so a snooze added later does not take it away.
  Rejected: looking at the snoozes at resolve time, which strands a heard alert without its all-clear and sends an
  unheard one. A snooze never holds an alert that already notified.
- **Release is a decision again, on three triggers.** On add, `Service` decides again the held alerts the new snooze
  covers, so an `unsnooze` added for a held, failing unit notifies at once. On removal it decides again the alerts
  held by that snooze. Every minute a ticker (the hub's one-minute cadence) decides again every open held alert of
  every organization through `HeldAlertsAcrossOrganizations(ctx)`, whatever its holder, in the `…AcrossOrganizations`
  style of `SilentHostsAcrossOrganizations`: that finds a snooze that ended or is gone, and also an `unsnooze` the
  management CLI wrote straight to the store, which no `Service` method saw. Once the alerts are found, each is
  decided through its organization's `Store.Org(id)`, and every other snooze read and write goes through
  `Store.Org(id)` too. A decision uses the snoozes active then: let through means one notification and `held_by`
  cleared; still held means `held_by` moves to the snooze that now decides.
- **Some kinds are never held.** `runbook_pending` and `subscription_lapsed`, and their resolutions `runbook_decided`
  and `subscription_activated`, are exempt from every snooze: they ask a person to approve a run or to renew, and a
  snooze meant to quiet noisy alerts must not hide a request that waits on someone. They never get a `held_by`, so
  the resolution rule needs no special case.
- **An action.** Adding or removing a snooze changes the hub's behaviour, so it needs `act` and writes an `action`
  event naming the actor (CLAUDE.md: never perform an action without `act`, never without that event).
- **Held alerts are readable.** Alerts have no API, MCP or dashboard read today. Rather than a second resource, each
  `Snooze` carries `held` (`kind`, `host_id`, `subject`, `severity`, `opened_at`; `[]` when none), which gives an AI
  operator what a person sees on the event log page, `/events`, the one dashboard page that already lists what
  happened (the dashboard has no page for channels and routes, which are writes). The page stays read-only.
- **One migration** (asked for by the owner), `029_snoozes.sql`, the next unused number when this was written (renumber
  if another change lands first): `snoozes` with row-level security like every tenant table, and `alerts.severity`,
  `alerts.message` and `alerts.held_by` (nullable, a snooze id).
- **Parity.** Every surface gets the same three operations (CLAUDE.md: an AI operator can do anything a person can).

## Risks

- A subject name shared by a unit and a container on one host is covered by one subject-level snooze. Acceptable:
  names on our hosts do not collide, and the snooze names what the operator sees.
- `held_by` has no foreign key, so a pruned snooze leaves a dangling id on an open alert; the sweep treats a missing
  snooze as ended and decides the alert again. The retention ticker deletes a snooze seven days after it ended, so the
  table does not grow without bound; until then it is listed as inactive.
