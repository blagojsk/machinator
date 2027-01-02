## ADDED Requirements

### Requirement: A request handler never waits on an agent beyond the log timeout

A request handler SHALL NOT wait on an agent beyond the log timeout. A host that is not reporting SHALL be answered
inside that bound: the service returns `ErrHostUnreachable`, which the API answers 503 and a tool answers as a tool
error, and a command whose result never arrives within the bound returns `ErrCommandTimeout`, which the API answers
504. No request SHALL be left parked on a silent host.

When the wait ends without an answer, whether on the timeout or because the caller left, the hub SHALL withdraw the
command from the host's queue if no agent has collected it, so an agent that comes back does not run what nobody is
waiting for; a command an agent already took cannot be withdrawn. A streaming command, which nobody waits for, is
never withdrawn. Reading a log writes no event.

#### Scenario: A log is asked of a host that is not reporting
- **WHEN** a request asks for a unit's log on a host that is offline
- **THEN** the hub answers at once with `ErrHostUnreachable`, which the API renders as 503

#### Scenario: A log is asked for and never answered
- **WHEN** a request asks for a unit's log on a host that is online, and no result arrives inside the log timeout
- **THEN** the hub answers with `ErrCommandTimeout`, which the API renders as 504
- **AND** when no agent had taken the command, it is withdrawn from the queue, so an agent that connects later is
  handed nothing

### Requirement: Retention is the store's job, run from one ticker, and no other history is deleted

Deleting history SHALL be the store's job, driven from the hub's one retention ticker; nothing else in the hub
SHALL delete it. The backups an earlier release recorded SHALL NOT be pruned. See the retention requirement below for
the windows themselves.

#### Scenario: Nothing but the retention ticker deletes history
- **WHEN** any part of the hub other than the retention ticker wants history gone
- **THEN** there is no path for it: deletion happens on that ticker, in the store, and nowhere else

### Requirement: The subscriber broker fans out events and sample notices, never work, per organization and in memory

`Subscribe(orgID)` SHALL hand its caller — the dashboard's `/ui/stream`, and the MCP endpoint for resource
subscriptions — a channel of every event and sample notice in that organization from that
moment on. `Emit` SHALL publish right after its own store write, so a subscriber SHALL be fed only what
already reached the database; `Ingest` SHALL publish a sample notice once every write of the report it accepted
has landed. Fan-out SHALL be per organization and SHALL live in this one process's memory only — a second hub
process behind a load balancer publishes only to the subscribers that connected to it — and a subscriber whose
buffer is full SHALL be dropped from that push rather than waited for.

#### Scenario: A subscriber's buffer is full
- **WHEN** a subscriber's channel buffer is full at the moment an event or sample notice is published
- **THEN** that subscriber is dropped from that one push rather than blocking the publisher

#### Scenario: An event stays inside its organization
- **WHEN** an event is recorded in one organization
- **THEN** no subscriber of another organization receives it

### Requirement: A followed log ends for one of a fixed set of reasons, each announced by a final chunk

A stream SHALL end when its last watcher goes away, when nobody ever came to watch it (30 s), when
`MACHINATOR_HUB_STREAM_MAX` passes, when the hub stops, or when the host is done; every ending SHALL be published as a
final chunk saying why.

#### Scenario: Nobody ever watches a stream
- **WHEN** a stream is created and 30 seconds pass with no watcher
- **THEN** the stream ends
- **AND** a final chunk is published saying why

#### Scenario: The hub stops while a stream is watched
- **WHEN** the hub is told to stop while a stream has a watcher
- **THEN** the stream ends and its final chunk says `the hub is stopping`

### Requirement: Releases are listed from GitHub through a cached interface

`internal/hub/release.Source` SHALL list the repository's releases through the GitHub API. The list SHALL be cached for
ten minutes. `GET /api/releases` SHALL be a `hub.Service` method over a `ReleaseSource` interface, so a test never has
to reach GitHub to exercise it. `MACHINATOR_GITHUB_TOKEN` SHALL be optional, needed only for a private repository or to
lift GitHub's anonymous rate limit; `MACHINATOR_RELEASES_REPO` defaults to `blagojsk/machinator`.

`machinator hub update` SHALL download the hub's own binary through the same source, by asset id, verifying it against
the release's own checksums file exactly as `deploy/install.sh` does. A download SHALL be given up after ten minutes.
Every other answer from GitHub, and the start of each, SHALL have 30 seconds.

#### Scenario: The releases are asked for twice within the cache window
- **WHEN** two clients call `GET /api/releases` within ten minutes of each other
- **THEN** the hub calls GitHub once

### Requirement: An event and a channel test's result carry no internal cause

An event and a channel test's result SHALL carry an error's own text only when it is a refusal or a named state such as
"not found" or "the host is not reporting". For any other failure they SHALL say in fixed words what failed, and the
hub MUST log the cause.

#### Scenario: A test notification fails for a cause of the hub's own
- **WHEN** a channel is tested and the database fails while its configuration is read for the delivery
- **THEN** the result says that the delivery failed and that the hub's log has the cause, and nothing of the database's
  error, and the hub logs it

## MODIFIED Requirements

### Requirement: Service is the only door to the store

`internal/hub.Service` SHALL be the only door to the store. It SHALL own ingest, the command broker, the
subscriber broker, the stream broker, offline detection, releases, checks, alerting, discovered applications,
retention and rollups.

#### Scenario: A handler, tool or dashboard page needs the store
- **WHEN** an API handler, an MCP tool, or a dashboard page needs anything from the store
- **THEN** it reaches the store through `Service`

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
- a report's `HostInfo.AgentVersion` differing from the one the host last reported → `agent_updated`

A container that disappears while running SHALL be `container_exited`, unless it is a one-off: its stored restart
policy is `no` and it is of no compose project an earlier release named as its own, an application's, a preview's or a
database's. Nothing was meant to bring a one-off back, so it SHALL be `container_removed` (info), which opens no
alert, and `container_healthy` as well when its `container_unhealthy` alert is open. A restart policy that is not
known, or any other, SHALL be `container_exited`. A container that disappears while stopped SHALL be
`container_recovered`, so its alert resolves, and `container_healthy` as well when its `container_unhealthy` alert is
open; a stack that disappears while `running` SHALL be `stack_degraded`, unless every container of it was a one-off,
and one that disappears while `partial` or `stopped` `stack_recovered`. A report with Docker absent SHALL clear the
snapshot without raising anything. A report with `containers_failed` `true` says nothing about containers: ingest
SHALL leave the container snapshot, the open container alerts and the container restart clocks as they are. A report
with `units_failed` `true` says nothing about units: ingest SHALL leave the unit snapshot, the open unit alerts and
the unit restart clocks as they are. A report with a non-empty `units_unknown` says the agent could not compute some
unit rows this time: ingest SHALL carry the previous row of each unit `units_unknown` names, and of no other unit,
that the report has no row for into the new snapshot, so it is neither replaced by a guess nor read as gone, and a
name with no previous row SHALL stay absent. A name the report has a row for SHALL NOT be duplicated. The process
snapshot SHALL NOT be diffed: an inventory of what is running is not a state machine, and there is no `process_failed`
to raise.

#### Scenario: A container disappears while it was running
- **WHEN** a running container is absent from the next report
- **THEN** ingest raises `container_exited`

#### Scenario: A one-off container ends
- **WHEN** a running container whose restart policy is `no` is absent from the next report
- **THEN** ingest raises `container_removed`, and no alert opens and nobody is notified

#### Scenario: A deployed application's container is removed
- **WHEN** a running container of an application an earlier release deployed, whose restart policy is `no`, is absent
  from the next report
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

### Requirement: The command broker runs one command at a time per host and times out waiting for a result

The command broker SHALL keep an in-memory queue and the parked long-poll per host. It SHALL queue a
command, wait for its result or the log timeout, and SHALL return `ErrHostUnreachable` when the host is offline.

The broker SHALL take the four log kinds and no other (see the `monitor-only` spec). How long the hub waits is stated
here and nowhere else: 15 s for a log fetch, the only kind whose result it waits for. That is shorter than the agent's
own bound on it, which the `agent` spec states, so the hub gives up first and a result that comes later reaches nobody.

#### Scenario: A host stops polling before its command completes
- **WHEN** a log is asked of a host that is offline
- **THEN** the broker returns `ErrHostUnreachable` and queues nothing

#### Scenario: The hub outwaits the agent on every kind
- **WHEN** a log fetch is queued to a host
- **THEN** the hub's wait for its result is longer than the bound the agent puts on running it
- **AND** a command that outlasts the agent's bound comes back as a result, not as a timeout on the hub's side

### Requirement: The stream broker delivers a host's live output to watchers as one more kind of update

The stream broker SHALL hold one live channel from a host to whoever is watching it, in this same process's memory: a
followed log. `TailUnitLogs` and `TailContainerLogs` SHALL create a stream, queue the streaming command that will fill
it, and return its id without waiting for the host; an offline host SHALL be refused there and then, exactly as a log
fetch is. What the host writes SHALL arrive through `ReceiveStream` — the agent's own chunked request, read and
published as it lands, never buffered — or, for an SSH host, through `WriteStream` straight from the poller, since the
hub is already the one running the follow. Each chunk SHALL be fanned out as an `Update` through the subscriber
broker, so a stream is one more kind of update and not a second delivery mechanism, and a watcher too slow to keep up
SHALL drop chunks rather than holding up the host.

#### Scenario: TailUnitLogs is called against an offline host
- **WHEN** `TailUnitLogs` or `TailContainerLogs` is called against a host that is offline
- **THEN** the call is refused immediately, exactly as a log fetch against that host would be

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
resolves, whatever the snoozes now are, and is otherwise sent exactly as without a snooze. `subscription_lapsed`, and
its resolution `subscription_activated`, SHALL be exempt from every snooze: it asks a person to act, and holding it
would hide the one request that waits on that person.

`container_unhealthy` and `container_healthy`, and `stack_degraded` and `stack_recovered`, SHALL each be one such
pair, exactly as `container_exited` and `container_recovered` are.

#### Scenario: The same failure repeats while its alert is open
- **WHEN** a second "down" event for the same (kind, host, subject) arrives while its alert is already open
- **THEN** no new notification is sent

#### Scenario: A person is asked to act during a snooze
- **WHEN** an `org` snooze is active and a `subscription_lapsed` event is recorded
- **THEN** its alert opens with `held_by` empty and every matching channel is notified

#### Scenario: A recovery event has a lower severity than a route's floor
- **WHEN** a recovery event's own severity is below a route's `min_severity`
- **THEN** the route still receives the all-clear notification

### Requirement: Retention deletes each tier of history past its own window on an hourly ticker

One ticker an hour SHALL delete every tier of history older than its own window: raw samples, disk samples, container
samples, the two engine series an earlier release stored (`postgresql_samples`, `nginx_samples`), check results and
events older than `retention` (default 48 h); their 5-minute rollups older than `retention_5m` (default 30 d); their
hourly rollups older than `retention_1h` (default 400 d). The same ticker SHALL delete the OAuth authorization codes
past their `expires_at` and the registered OAuth clients more than 30 days old that no token names. Nothing else in
the hub SHALL delete history.

#### Scenario: Raw samples age past retention
- **WHEN** raw samples are older than `retention` (default 48 h)
- **THEN** the hourly retention ticker deletes them

#### Scenario: Hourly rollups age past their own retention
- **WHEN** hourly rollups are older than `retention_1h` (default 400 d)
- **THEN** the hourly retention ticker deletes them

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

`subscription_lapsed` SHALL be refused with `this alert waits on a decision and closes with it`.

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

## REMOVED Requirements

### Requirement: A request handler never waits on an agent beyond the command timeout

**Reason**: restarts and the other lifecycle commands are gone, and a log read is the one command a request waits for.

**Migration**: "A request handler never waits on an agent beyond the log timeout" takes its place.

### Requirement: Retention is the store's job, run from one ticker, and nothing else deletes

**Reason**: the hub prunes no backup any more.

**Migration**: "Retention is the store's job, run from one ticker, and no other history is deleted" takes its place.

### Requirement: The subscriber broker fans out events and sample notices per organization, in-memory, per process

**Reason**: the queued work a work notice told of is gone.

**Migration**: "The subscriber broker fans out events and sample notices, never work, per organization and in memory"
takes its place.

### Requirement: A stream ends for one of a fixed set of reasons, each announced by a final chunk

**Reason**: no build log is streamed any more.

**Migration**: "A followed log ends for one of a fixed set of reasons, each announced by a final chunk" takes its place.

### Requirement: The terminal registry tracks one open shell per session and refuses ineligible requests up front

**Reason**: machinator only monitors; the web terminal is gone.

**Migration**: none.

### Requirement: Releases are listed and downloaded from GitHub through a cached interface

**Reason**: the hub hands no agent a binary any more.

**Migration**: "Releases are listed from GitHub through a cached interface" takes its place. An agent is updated on its
host, with `install.sh`.

### Requirement: The hub queues deploys and rollbacks and drains them on a ticker

**Reason**: machinator only monitors; deploys and rollbacks are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The hub queues managed-database provisioning and prunes backups past their own retention on a ticker

**Reason**: machinator only monitors; managed databases and their backups are gone.

**Migration**: none in machinator. The stored rows stay, and a stored backup is not pruned, at its storage target or in
the table.

### Requirement: The hub runs due scheduled application tasks on a ticker and records the outcome as an event

**Reason**: machinator only monitors; scheduled tasks are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Cleanup schedules run docker_prune when due and record the outcome as an event

**Reason**: machinator only monitors; cleanup schedules are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Stored and emitted text carries no internal cause

**Reason**: of the texts it names, an event and a channel test's result are left.

**Migration**: "An event and a channel test's result carry no internal cause" takes its place.
