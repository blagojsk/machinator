## MODIFIED Requirements

### Requirement: Alerting opens and resolves one alert per (kind, host, subject), notifying matching routes

Every event that opens or resolves an alert SHALL be offered to the notifier, which SHALL keep one open alert
per `(kind, host, subject)`: the first "down" event SHALL open it and notify; repeats while it is open SHALL be
silent; the matching "up" event SHALL resolve it and notify once more. Notification SHALL mean every enabled
channel with a route that matches: a route's `kind` and `host_id`, empty by default, mean "every kind" and
"every host", and `min_severity` is a floor the event's own severity must clear — except that a resolution
SHALL always clear it, whatever the recovery event's own severity, so an alert's all-clear reaches every channel
that heard it open.

An alert SHALL record its `severity` and `message` from the event that opens it, held or not. An opening SHALL be
held, and a resolution SHALL be silent, as the requirement "A snooze holds notifications by level, the most
specific level deciding" says: a resolution is silent if and only if the alert's `held_by` is set at the moment it
resolves, whatever the snoozes now are, and is otherwise sent exactly as without a snooze. `runbook_pending` and
`subscription_lapsed`, and their resolutions `runbook_decided` and `subscription_activated`, SHALL be exempt from
every snooze: they ask a person to act, and holding them would hide the one request that waits on that person.

#### Scenario: The same failure repeats while its alert is open
- **WHEN** a second "down" event for the same (kind, host, subject) arrives while its alert is already open
- **THEN** no new notification is sent

#### Scenario: A person is asked to act during a snooze
- **WHEN** an `org` snooze is active and a `runbook_pending` event is recorded
- **THEN** its alert opens with `held_by` empty and every matching channel is notified

#### Scenario: A recovery event has a lower severity than a route's floor
- **WHEN** a recovery event's own severity is below a route's `min_severity`
- **THEN** the route still receives the all-clear notification

## ADDED Requirements

### Requirement: A snooze holds notifications by level, the most specific level deciding

When an alert opens, the notifier SHALL find the organization's active snoozes (those whose `until` is in the
future) that cover the event: at the `subject` level those with the event's `host_id` (empty for a check) and
`subject`; at the `host` level those with the event's `host_id`; at the `org` level all of them. The first of
`subject`, `host`, `org` with a covering snooze SHALL decide, and within it the snooze with the latest `created_at`.
A deciding snooze with `mode` `unsnooze`, or with a `min_severity` the event's severity reaches, SHALL let the
notification through. Otherwise the notification SHALL be held: the alert opens with `held_by` set to the snooze's
id. Events SHALL be recorded and alerts opened and resolved exactly as without a snooze, and a snooze SHALL never
hold an alert that has already notified. A timer is snoozed as a subject: its alerts are `unit_failed` events on the
timer row's name.

#### Scenario: A host snooze holds a unit failure
- **WHEN** host `web-1` has an active `host` snooze and `shop.service` fails there
- **THEN** the `unit_failed` event is recorded, its alert opens with `held_by` set, and no channel is notified

#### Scenario: Don't snooze one unit
- **WHEN** the same host also has a `subject` snooze with `mode` `unsnooze` for `shop.service`, created before or
  after the host snooze
- **THEN** the `unit_failed` notification is sent, since the `subject` level decides

#### Scenario: A severity floor
- **WHEN** an `org` snooze with `min_severity` `critical` is active and `check_down` (critical) is raised
- **THEN** the notification is sent and the alert's `held_by` is empty

### Requirement: Held alerts are decided again when a snooze is added, removed or ends

When a snooze is added, `Service` SHALL decide again every open alert with `held_by` set that the new snooze covers.
When a snooze is removed, it SHALL decide again every open alert whose `held_by` is that snooze. The existing
one-minute ticker SHALL decide again every open alert that has a `held_by`, in every organization (through
`HeldAlertsAcrossOrganizations`), which finds a snooze that has passed its `until` or is gone, and an `unsnooze`
written by the management CLI, or added just after an opening read the snoozes, for an alert a running snooze still
holds; an alert whose deciding snooze is unchanged SHALL be left as it is. Each
decision SHALL use the snoozes active at that moment: an alert that is now let through SHALL notify once, with its
`held_by` cleared and `last_notified` set; an alert still held SHALL have `held_by` set to the snooze that now
decides. The release notification SHALL be rebuilt from the alert, never from events, since events are pruned after
48 hours and a snooze lasts up to 30 days: its payload SHALL carry the alert's kind, host, subject, `severity`,
`message` and `opened_at`, and `released` set to `true`. An alert that has resolved by then SHALL notify no one.

#### Scenario: The snooze ends while the problem is open
- **WHEN** the host snooze passes its `until` while the held `unit_failed` alert is still open
- **THEN** that alert notifies once, with `released` `true`, and its `held_by` is cleared

#### Scenario: The event is already pruned
- **WHEN** a snooze set 20 days ago ends and the event that opened the held alert no longer exists
- **THEN** the notification is still sent, built from the alert's own `severity`, `message` and `opened_at`

#### Scenario: Don't snooze added for a held alert
- **WHEN** a `subject` snooze with `mode` `unsnooze` is added for a unit whose open alert is held by a host snooze
- **THEN** that alert notifies at once and its `held_by` is cleared

#### Scenario: An unsnooze written by the management CLI
- **WHEN** an `unsnooze` for a unit is stored directly while a running host snooze holds that unit's open alert
- **THEN** within a minute the ticker lets the alert through, notifying once, and clears its `held_by`

#### Scenario: Another snooze still covers it
- **WHEN** a host snooze is removed while an `org` snooze also covers the held alert
- **THEN** no notification is sent and the alert's `held_by` is the `org` snooze's id

#### Scenario: The problem ends while snoozed
- **WHEN** the held alert's `unit_recovered` arrives before the snooze ends
- **THEN** the alert resolves and no channel is notified

#### Scenario: A notified alert resolves during a snooze
- **WHEN** an alert notified before a host snooze was added and its recovery arrives during it
- **THEN** the alert resolves and the resolution is sent, since its `held_by` is not set

### Requirement: Adding or removing a snooze is an action

`Service` SHALL add a snooze only with the `act` scope, refusing a `level` other than `org`, `host` or `subject`, a
`subject` level without `subject`, a `host` level, or a `subject` level for a unit or container, without a host of the
organization (a check's `subject` snooze has none), a `mode` other than `snooze` or `unsnooze`, an `until` not in the
future or more than 30 days ahead, and a `min_severity` other than `warning` or `critical` (`info` is refused: every
severity ranks at or above it, so as a floor it would hold nothing). A stored snooze SHALL be answered even if reading
the alerts it holds fails afterwards, the failure being logged and left to the one-minute ticker; the same holds for a
removal. Adding and removing SHALL each write an `action` event naming the actor and the snooze.

#### Scenario: Too long
- **WHEN** a snooze is added with `until` 31 days ahead
- **THEN** it is refused and nothing is stored

### Requirement: Retention deletes snoozes that ended more than seven days ago

The hourly retention ticker SHALL also delete every snooze whose `until` is more than seven days in the past, in any
organization; the store spec says how. A snooze that ended is listed, as inactive, until then. An alert whose holder
was pruned has long been decided again by the minute ticker.

#### Scenario: An old snooze goes with the hourly retention run
- **WHEN** a snooze ended eight days ago and the retention ticker runs
- **THEN** it is deleted and no longer listed
