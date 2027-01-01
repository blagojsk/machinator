## ADDED Requirements

### Requirement: A hub told to stop ends what is only waiting, and exits cleanly

When the hub is told to stop it SHALL accept no new connection and SHALL end at once every request that only waits
for something to happen: an agent's parked command poll SHALL be answered with what is queued for its host, an empty
list when nothing is, every live stream SHALL end with the reason `the hub is stopping`, every `/ui/stream` feed SHALL
end after what is queued for it is written, and so SHALL the `GET /mcp` an MCP client keeps open. A command poll
received after that SHALL be answered at once. Every other request SHALL have up to 10 seconds to finish. The hub SHALL
exit 0 when every request finished in that time, and SHALL exit non-zero, naming the deadline, when one did not.

#### Scenario: Agents are waiting for a command
- **WHEN** the hub receives SIGTERM while agents have parked polls and no other request is open
- **THEN** each poll is answered with an empty list, the hub exits 0, and it takes less than a second

#### Scenario: Somebody follows a tail
- **WHEN** the hub is told to stop while a dashboard page follows a tail
- **THEN** the page is told `the hub is stopping` and its feed ends at once

#### Scenario: A command is queued as the hub stops
- **WHEN** a command is queued for a host and the hub is told to stop before the host's poll took it
- **THEN** the poll is answered with that command

#### Scenario: A request does not finish
- **WHEN** a request is still being answered 10 seconds after the hub was told to stop
- **THEN** the hub closes it and exits non-zero

### Requirement: An open alert is closed by hand only once its problem is gone

`Service` SHALL list the organization's open alerts, oldest first, and SHALL close one by its id. Alerts are
organization-scoped, as events are: every member and every token of the organization with `read` lists them, and
closing one needs the `act` scope of a token, or the role of operator or above of a person. A token restricted to a
project SHALL be refused the close. An alert of another organization, or an id that does not exist, SHALL be not found.
Closing an alert that is already resolved SHALL answer it as it is and write nothing.

A close SHALL be refused with `the problem is still there`, and what the hub sees, while the hub's last word on the
alert's subject shows its cause:

| Kind | The cause stands while |
|---|---|
| `host_offline` | the host is offline |
| `unit_failed` | the unit is in the host's stored snapshot and `failed` |
| `container_exited` | the container is in the stored snapshot and not `running` |
| `container_unhealthy` | the container is in the stored snapshot and `unhealthy` |
| `stack_degraded` | the compose project is in the stored snapshot and not `running` |
| `disk_high` | the mount is in the host's latest sample and at or over the threshold |
| `check_down` | the check exists, is enabled, and its latest result is a failure |
| `rule_fired` | the rule exists, is enabled, covers the host, and the host's latest value breaches it |
| `timers_unknown` | the host's last report with units names unknown units |
| `updates_pending` | the host's last report carries a `security_since` |
| `reboot_pending` | the host's last report carries a `reboot_required_since` |
| `cert_expiring`, `cert_invalid` | the host's last report lists the certificate and it is not `ok` |
| `unit_restarted`, `container_restarted` | the last restart the hub saw is within the restart quiet window |

No word is not the same as gone. A close SHALL be refused with `the hub cannot tell yet whether the problem is gone`,
and why:

- for a container or stack alert while the host's reports have carried no Docker for less than an hour, and for
  `cert_expiring` and `cert_invalid` while they have said nothing about certificates for less than an hour
- for `updates_pending` while the host's reports have carried `os_updates` with a null `security` for less than an hour
- for a container or stack alert, and for each kind read from the host's reports (`timers_unknown`, `updates_pending`,
  `reboot_pending`, `cert_expiring`, `cert_invalid`, `unit_restarted`, `container_restarted`), while the host is online
  and has not reported since the hub started
- for a kind this table does not name

The last report is the last one since the hub started, and an offline host that has sent none shows no cause.

`runbook_pending` and `subscription_lapsed` SHALL be refused with `this alert waits on a decision and closes with it`.

An alert SHALL NOT end closed because its cause arrived while it was being closed: the cause SHALL be asked for again
after the close is written, and where it is there the alert SHALL be open, the close refused, and nothing written or
sent about it. A cause that returns after a close SHALL open a new alert wherever its event is raised: for a kind of a
lasting state (`timers_unknown`, `updates_pending`, `reboot_pending`, `cert_expiring`, `cert_invalid`, `rule_fired`) at
the next report or evaluation that shows it past its window, and for any other at the next transition into it. A
container or a stack that is first seen already stopped raises nothing, as before.

A close SHALL write one `action` event naming the actor, the kind, the host and the subject, and SHALL NOT write the
resolving event of the alert's pair, since nothing recovered. It SHALL notify once, as a resolution, every channel a
resolution of the alert would reach, the message naming who closed it, unless a snooze held the alert, which stays
silent.

#### Scenario: The container is gone for good
- **WHEN** an operator closes the `container_exited` alert of a container that is not in the host's snapshot
- **THEN** the alert is resolved, one `action` event names the operator, and the channels hear one all-clear

#### Scenario: The problem is still there
- **WHEN** an operator closes the `unit_failed` alert of a unit whose stored state is `failed`
- **THEN** it is refused with `the problem is still there`, the alert stays open and no event is written

#### Scenario: The agent has just started
- **WHEN** an operator closes the `cert_invalid` alert of a host whose restarted agent has not looked up its
  certificates yet
- **THEN** it is refused with `the hub cannot tell yet whether the problem is gone`

#### Scenario: A unit keeps restarting
- **WHEN** an operator closes the `unit_restarted` alert of a unit whose last restart is within the quiet window
- **THEN** it is refused with `the problem is still there`

#### Scenario: The cause comes back
- **WHEN** a `reboot_pending` alert is closed while its host reports no update state, and the host later reports a
  reboot required for longer than the window
- **THEN** a new `reboot_pending` alert opens and notifies

#### Scenario: A held alert is closed
- **WHEN** an alert a snooze holds is closed
- **THEN** it resolves and nobody is notified

#### Scenario: An alert of another organization
- **WHEN** an alert id of another organization is closed
- **THEN** it is not found and that alert is unchanged

## MODIFIED Requirements

### Requirement: A stream ends for one of a fixed set of reasons, each announced by a final chunk

A stream SHALL end when its last watcher goes away, when nobody ever came to watch it (30 s), when
`MACHINATOR_HUB_STREAM_MAX` passes, when the hub stops, or when the host is done; every ending SHALL be published as a
final chunk saying why. A build log's stream SHALL be the one exception to the first two reasons: it SHALL be produced
whether or not anybody is watching, so it lives as long as the deploy does and somebody opening the page
halfway through still sees the rest.

#### Scenario: Nobody ever watches a stream
- **WHEN** a stream is created and 30 seconds pass with no watcher
- **THEN** the stream ends
- **AND** a final chunk is published saying why

#### Scenario: A deploy's build log stream has no watcher
- **WHEN** a deploy's build log stream has no current watcher
- **THEN** the stream is still produced for as long as the deploy runs

#### Scenario: The hub stops while a stream is watched
- **WHEN** the hub is told to stop while a stream has a watcher
- **THEN** the stream ends and its final chunk says `the hub is stopping`

### Requirement: Checks probe their URL on their own interval and raise check_down and check_up

One goroutine per enabled check SHALL probe its URL on its interval with its timeout, record a result, and
SHALL emit `check_down` on the first failure after a success (or the first probe ever) and `check_up` on
recovery. The first probe after a check is started SHALL also emit `check_down` when it fails, the check was failing
before and no `check_down` alert is open for it: the alert may have been closed while the check was disabled. Success
SHALL be the expected status, or any 2xx when none is set. A probe cut short by shutdown SHALL be discarded, never
recorded as a failure.

#### Scenario: A check fails for the first time
- **WHEN** an enabled check fails after a prior success, or fails on its very first probe
- **THEN** the hub emits `check_down`

#### Scenario: A check that still fails is enabled again
- **WHEN** a failing check was disabled, its alert closed, and the check is enabled and still fails
- **THEN** the hub emits `check_down` on its first probe

#### Scenario: A probe is cut short by shutdown
- **WHEN** a check's probe is cut short by the hub shutting down
- **THEN** the probe is discarded rather than recorded as a failure

### Requirement: Ingest diffs the previous snapshot against the new one and turns every difference into an event

Ingest SHALL diff the previous unit, container and listener snapshots against the new ones, and each difference
SHALL become an event:

- a unit entering `failed` → `unit_failed`; leaving it → `unit_recovered`
- a container leaving `running` → `container_exited`; returning → `container_recovered`, also for a container
  the hub does not remember that is `running` while a `container_exited` alert is open for its name
- a container becoming `unhealthy` → `container_unhealthy`; leaving it for `healthy` → `container_healthy`, with the
  container's name as Subject — an empty health, which means not known, and `starting` raise nothing, and the
  stored health is kept for a running container of the same id whose inspect was skipped; see the
  `application-health` spec for the cases in which the alert bookkeeping is read
- a compose project, grouped from the stored container snapshot, leaving `running` → `stack_degraded`; returning
  → `stack_recovered`, with the project name as Subject; a container in state `exited` with exit code 0 under a
  restart policy of `no`, empty or `on-failure` is left out of a stack's state; see the `compose-stacks` spec
- a mount crossing its own disk threshold either way → `disk_high` / `disk_normal`, with Subject the mount's
  path (the root filesystem's is `"/"`, diffed even when a report carries no other mounts at all)
- a listener appearing or disappearing (by proto, address and port, not by the pid that happens to hold it) →
  `listener_opened` / `listener_closed`, with Subject `"tcp:443"`, proto and port only
- a host that was offline reporting → `host_online`
- a report's `HostInfo.AgentVersion` differing from the one the host last reported → `agent_updated`, which is
  what a `self_update` command's restart looks like from here

A container that disappears while running SHALL be `container_exited`, unless it is a one-off: its stored restart policy
is `no` and it is of no compose project the hub itself runs, an application's, a preview's or a database's. Nothing was
meant to bring a one-off back, so it SHALL be `container_removed` (info), which opens no alert, and
`container_healthy` as well when its `container_unhealthy` alert is open. A restart policy that is not known, or any
other, SHALL be `container_exited`. A container that disappears while stopped SHALL be `container_recovered`, so its
alert resolves, and `container_healthy` as well when its `container_unhealthy` alert is open; a stack that disappears
while `running` SHALL be `stack_degraded`, unless every container of it was a one-off, and one that
disappears while `partial` or `stopped` `stack_recovered`. A report with Docker absent SHALL clear the snapshot
without raising anything. A report with `containers_failed` `true` says nothing about containers: ingest SHALL leave
the container snapshot, the open container alerts and the container restart clocks as they are. A report with
`units_failed` `true` says nothing about units: ingest SHALL leave the unit snapshot, the open unit alerts and the
unit restart clocks as they are. A report with a non-empty `units_unknown` says the agent could not compute some unit
rows this time: ingest SHALL carry the previous row of each unit `units_unknown` names, and of no other unit, that
the report has no row for into the new snapshot, so it is neither replaced by a guess nor read as gone, and a name
with no previous row SHALL stay absent. A name the report has a row for SHALL NOT be duplicated. The process snapshot
SHALL NOT be diffed: an inventory of what is running is not a state machine, and there is no `process_failed` to
raise.

#### Scenario: A container disappears while it was running
- **WHEN** a running container is absent from the next report
- **THEN** ingest raises `container_exited`

#### Scenario: A one-off container ends
- **WHEN** a running container whose restart policy is `no` is absent from the next report
- **THEN** ingest raises `container_removed`, and no alert opens and nobody is notified

#### Scenario: A deployed application's container is removed
- **WHEN** a running container of an application machinator deployed, whose restart policy is `no`, is absent from the
  next report
- **THEN** ingest raises `container_exited`

#### Scenario: The restart policy is not known
- **WHEN** a running container whose agent reported no restart policy is absent from the next report
- **THEN** ingest raises `container_exited`

#### Scenario: A one-off container exits and is kept
- **WHEN** a container whose restart policy is `no` is reported `exited` after it was `running`
- **THEN** ingest raises `container_exited`, and `container_recovered` once the container is removed

#### Scenario: A container is recreated after a report without it
- **WHEN** a container with an open `container_exited` alert was absent from a report and is `running` in a later one
- **THEN** ingest raises `container_recovered` and the alert resolves

#### Scenario: A container disappears while it was already stopped
- **WHEN** a stopped container is absent from the next report
- **THEN** ingest raises `container_recovered`
- **AND** any open alert for it resolves

#### Scenario: A report carries no mounts at all
- **WHEN** a report carries no mounts beyond the implicit root filesystem
- **THEN** the root filesystem's own disk threshold is still diffed, with Subject `"/"`

#### Scenario: A report shows Docker absent
- **WHEN** a report has Docker absent
- **THEN** the container snapshot is cleared
- **AND** no event is raised for that clearing
