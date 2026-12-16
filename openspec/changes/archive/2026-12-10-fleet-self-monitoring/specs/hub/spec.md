## ADDED Requirements

### Requirement: Restarts open an alert that resolves after a quiet window

Ingest SHALL raise `unit_restarted` (warning, subject the unit's name) for every reported unit with
`restarts_since > 0`, and `container_restarted` (warning, subject the container's name) for every container sample
with `restarts_since > 0`. `unit_restarted` / `unit_steady` and `container_restarted` / `container_steady` SHALL be
alert pairs. Ingest SHALL raise `unit_steady` or `container_steady` (info) on the first report in which that unit or
container has had no rise for `MACHINATOR_HUB_RESTART_QUIET` (default `1h`). The time of the last rise SHALL be kept
in the hub's memory per organization, host, kind and subject. On the first report a host sends after the hub starts,
it SHALL be seeded from that organization's open `unit_restarted` and `container_restarted` alerts for that host,
each as if it rose at that moment. A report with `units_failed` or `restarts_unknown` `true` SHALL NOT settle
`unit_restarted` keys, and one with `containers_failed` `true` SHALL NOT settle `container_restarted` keys: it has no
word on them.

#### Scenario: A unit keeps crashing
- **WHEN** two reports in a row carry `restarts_since > 0` for one unit
- **THEN** the first opens a `unit_restarted` alert and notifies
- **AND** the second is recorded as an event and notifies no one

#### Scenario: A unit settles
- **WHEN** a unit's last rise was more than `MACHINATOR_HUB_RESTART_QUIET` ago
- **THEN** the next report from its host raises `unit_steady`, which resolves the alert and notifies

#### Scenario: The hub restarts while a restart alert is open
- **WHEN** the hub restarts with a `unit_restarted` alert open and that unit does not restart again
- **THEN** `unit_steady` resolves the alert one quiet window after the host's first report to the new hub

### Requirement: Timers the agent cannot read open an alert that resolves when it can

Ingest SHALL track, in the hub's memory per organization and host, since when a report's `units_unknown` has been
non-empty. Once that has lasted at least `MACHINATOR_HUB_RESTART_QUIET` (default `1h`), ingest SHALL raise
`timers_unknown` (warning, empty subject, the message naming the unknown units). On the first report from the host
with `systemd` `true` and an empty `units_unknown` while that alert is open, ingest SHALL raise `timers_known` (info).
`timers_unknown` / `timers_known` SHALL be an alert pair. On the first report a host sends after the hub starts, the
alert SHALL count as open when the organization has an open `timers_unknown` alert for that host. State SHALL move
only once the event has been stored. A report with `units_failed` `true` SHALL change nothing here.

#### Scenario: The agent cannot read timers for a quiet window
- **WHEN** reports from one host name unknown units for `MACHINATOR_HUB_RESTART_QUIET`
- **THEN** one `timers_unknown` alert opens and notifies, and later reports raise no second one

#### Scenario: The agent can read timers again
- **WHEN** a report with `systemd` `true` and no unknown unit arrives while the alert is open
- **THEN** `timers_known` resolves the alert and notifies

#### Scenario: A plain service the report does not name
- **WHEN** a failed `custom-backup.service` is absent from a report whose `units_unknown` does not name it
- **THEN** its row is dropped and `unit_recovered` resolves its alert

#### Scenario: A failed unit list keeps every row
- **WHEN** a report carries `units_failed` `true` and the snapshot holds a failed `custom-backup.service`
- **THEN** its row is kept, no `unit_recovered` is raised, and its alert stays open

### Requirement: Email with credentials is sent only over TLS and after AUTH

For an `smtp://` `MACHINATOR_SMTP_URL` that carries a user, the email sender SHALL fail the delivery before
`MAIL FROM` when the server offers no STARTTLS, with `alert: smtp server at <addr> offers no STARTTLS`, or when after
STARTTLS it offers no AUTH, with `alert: smtp server at <addr> offers no AUTH`. Without a user, the sender SHALL use
STARTTLS when it is offered and send without it otherwise. `smtps://` SHALL be unchanged.

#### Scenario: The server offers no STARTTLS
- **WHEN** an `smtp://` URL with a user is configured and the server's EHLO lists no STARTTLS
- **THEN** no `MAIL FROM` is sent and the delivery fails with `alert: smtp server at <addr> offers no STARTTLS`

## MODIFIED Requirements

### Requirement: Ingest diffs the previous snapshot against the new one and turns every difference into an event

Ingest SHALL diff the previous unit, container and listener snapshots against the new ones, and each difference
SHALL become an event:

- a unit entering `failed` → `unit_failed`; leaving it → `unit_recovered`
- a container leaving `running` → `container_exited`; returning → `container_recovered`
- a mount crossing its own disk threshold either way → `disk_high` / `disk_normal`, with Subject the mount's
  path (the root filesystem's is `"/"`, diffed even when a report carries no other mounts at all)
- a listener appearing or disappearing (by proto, address and port, not by the pid that happens to hold it) →
  `listener_opened` / `listener_closed`, with Subject `"tcp:443"`, proto and port only
- a host that was offline reporting → `host_online`
- a report's `HostInfo.AgentVersion` differing from the one the host last reported → `agent_updated`, which is
  what a `self_update` command's restart looks like from here

A container that disappears while running SHALL be `container_exited`; one that disappears while stopped SHALL be
`container_recovered`, so its alert resolves. A report with Docker absent SHALL clear the snapshot without raising
anything. A report with `containers_failed` `true` says nothing about containers: ingest SHALL leave the container
snapshot, the open container alerts and the container restart clocks as they are. A report with `units_failed` `true`
says nothing about units: ingest SHALL leave the unit snapshot, the open unit alerts and the unit restart clocks as
they are. A report with a non-empty `units_unknown` says the agent could not compute some unit rows this time: ingest
SHALL carry the previous row of each unit `units_unknown` names, and of no other unit, that the report has no row for
into the new snapshot, so it is neither replaced by a guess nor read as gone, and a name with no previous row SHALL
stay absent. A name the report has a row for SHALL NOT be duplicated. The process snapshot SHALL NOT be diffed: an
inventory of what is running is not a state machine, and there is no `process_failed` to raise.

#### Scenario: A container disappears while it was running
- **WHEN** a running container is absent from the next report
- **THEN** ingest raises `container_exited`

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
