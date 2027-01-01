# The hub

## Purpose

The hub is the one process every agent reports to and every API, MCP and dashboard request reaches the store
through. It ingests reports, turns every state change into an event, brokers commands and live output back to
hosts, runs checks and alerting, and is the only thing that ever deletes history.

## Requirements

### Requirement: Service is the only door to the store

`internal/hub.Service` SHALL be the only door to the store. It SHALL own ingest, the command broker, the
subscriber broker, the stream broker, the terminal registry, offline detection, releases, checks, alerting,
deploys, discovered applications, databases and backups, scheduled tasks, retention, rollups and cleanup.

#### Scenario: A handler, tool or dashboard page needs the store
- **WHEN** an API handler, an MCP tool, or a dashboard page needs anything from the store
- **THEN** it reaches the store through `Service`

### Requirement: A host is addressed by id or by name, resolved in one place

A caller SHALL be able to name a host by its id or by its name wherever a host is named, and that resolution
SHALL happen in exactly one place, `Service.ResolveHost`, which tries the id first and the name second within
the principal's own organization. No handler, tool or page SHALL resolve a host itself: one door means one
answer, and a host in another organization is not found rather than forbidden.

#### Scenario: A request names a host by name
- **WHEN** a request, tool call or page names a host by its name rather than its id
- **THEN** `Service.ResolveHost` resolves it — id first, then name — within the principal's organization
- **AND** a name that belongs to another organization is not found

### Requirement: Every state change becomes an event through one sink, and alerting only ever consumes events

Every difference the service detects — a host going online or offline, a unit or container changing state, a
mount crossing its disk threshold, a check going down or up — SHALL become an event through one sink, `Emit`,
which writes the event, publishes it to subscribers, and hands it to the alert handler. Alerting SHALL only ever
consume events and MUST never read a report: one sink is what makes an alert, a dashboard update and a stored
row the same fact rather than three readings of it.

#### Scenario: A state change reaches alerting as an event
- **WHEN** ingest detects that a unit has entered `failed`
- **THEN** the difference becomes an event through `Emit`
- **AND** alerting sees that event, never the report it came from

### Requirement: A request handler never waits on an agent beyond the command timeout

A request handler SHALL NOT wait on an agent beyond the command timeout for its kind. A host that is not polling
SHALL be answered inside that bound: `RunCommand` returns `ErrHostUnreachable`, which the API answers 503 and a
tool answers as a tool error, and a command whose result never arrives within the bound returns
`ErrCommandTimeout`, which the API answers 504. No request SHALL be left parked on a silent host.

`restart_unit`, `restart_container` and the six lifecycle kinds write an `action` event naming the actor even when
the command was delivered and no result arrived inside the bound (`ErrCommandTimeout`), because such a command
may have run: the event's Message SHALL be `<verb> of <target> requested by <actor>: no answer within <timeout>;
the agent may still run it` when an agent had taken the command, and `<verb> of <target> requested by <actor>:
withdrawn: no agent took it within <timeout>` when it had not, the verb being `restart`, `start`, `stop`, `enable`
or `disable`. When the wait ends without an answer, whether on the timeout or because the caller left, the hub
SHALL withdraw the command from the host's queue if no agent has collected it, so an agent that comes back does not
run what nobody is waiting for; a command an agent already took cannot be withdrawn. A streaming command, which
nobody waits for, is never withdrawn. A command that was never delivered
(`ErrHostUnreachable`) SHALL write none, since it changed nothing on the host. The error the caller receives is
the same in both cases.

#### Scenario: A restart is asked of a host that is not polling
- **WHEN** a request asks for a restart on a host whose last poll is older than the offline threshold
- **THEN** the hub answers inside the command timeout with `ErrHostUnreachable`
- **AND** the API renders that as 503
- **AND** no `action` event is written

#### Scenario: A restart is delivered and never answered
- **WHEN** a request asks for a restart on a host that is polling, and no result arrives inside the command
  timeout
- **THEN** the hub answers with `ErrCommandTimeout`, which the API renders as 504
- **AND** an `action` event is written naming the actor, with the message
  `restart of <target> requested by <actor>: no answer within <timeout>; the agent may still run it` when an
  agent had taken the command
- **AND** when no agent had, the command is withdrawn from the queue, so an agent that connects later is handed
  nothing, and the message is `restart of <target> requested by <actor>: withdrawn: no agent took it within <timeout>`

### Requirement: Retention is the store's job, run from one ticker, and nothing else deletes

Deleting history SHALL be the store's job, driven from the hub's one retention ticker; nothing else in the hub
SHALL delete. The one other deletion — pruning backups past each schedule's `keep` — is retention too: a `keep`
is a window, run from a ticker like the other. See the retention requirement below for the windows themselves.

#### Scenario: Nothing but the two tickers deletes
- **WHEN** any part of the hub other than the retention ticker or the backup prune wants history gone
- **THEN** there is no path for it: deletion happens on those tickers, in the store, and nowhere else

### Requirement: A report updates the host and appends samples and snapshots

A report SHALL update the host's info and last-seen, SHALL append a sample together with its per-mount disk
usage and the report's container resource samples, and SHALL replace the unit, container, process and listener
snapshots.

#### Scenario: The hub ingests a report
- **WHEN** the hub ingests a report from a host
- **THEN** it updates that host's info and last-seen
- **AND** it appends a sample together with its per-mount disk usage and the report's container resource samples
- **AND** it replaces the unit, container, process and listener snapshots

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

### Requirement: The command broker runs one command at a time per host and times out waiting for a result

The command broker SHALL keep an in-memory queue and the parked long-poll per host. `RunCommand` SHALL queue a
command, wait for its result or the command timeout, and SHALL return `ErrHostUnreachable` when no poll has
arrived within the offline threshold.

How long the hub waits is stated here and nowhere else: `command_timeout` (default 30 s) for an ordinary kind,
`logs_timeout` (15 s) for a log fetch, `update_timeout` (60 s) for a `self_update`, `deploy_timeout` (20 min) for
the three deploy kinds and the two backup kinds, `proxy_timeout` (6 min) for a proxy or a tunnel configuration,
and 5 minutes for `run_application_task`. Every one of them is longer than the agent's own bound on the same kind
— those are stated once in the `agent` spec — so the agent gives up first and the hub is still waiting to record
the result that says why.

#### Scenario: A host stops polling before its command completes
- **WHEN** `RunCommand` is waiting on a host that has not polled within the offline threshold
- **THEN** it returns `ErrHostUnreachable`

#### Scenario: The hub outwaits the agent on every kind
- **WHEN** a command of any kind is queued to a host
- **THEN** the hub's wait for its result is longer than the bound the agent puts on running it
- **AND** a command that outlasts the agent's bound comes back as a result, not as a timeout on the hub's side

### Requirement: The subscriber broker fans out events and sample notices per organization, in-memory, per process

`Subscribe(orgID)` SHALL hand its caller — the dashboard's `/ui/stream`, and the MCP endpoint for progress and
for resource subscriptions — a channel of every event, sample notice and work notice in that organization from
that moment on. `Emit` SHALL publish right after its own store write, so a subscriber SHALL be fed only what
already reached the database; `Ingest` SHALL publish a sample notice once every write of the report it accepted
has landed. Fan-out SHALL be per organization and SHALL live in this one process's memory only — a second hub
process behind a load balancer publishes only to the subscribers that connected to it — and a subscriber whose
buffer is full SHALL be dropped from that push rather than waited for.

A work notice SHALL say that a queued piece of work changed state, and nothing else: its `Kind` (`deployment`,
`backup`, `restore`, `database`, `cloud_server` or `runbook_run`), the row's `ID`, its new `State` in the words
the row uses, and `Done` when that state is terminal. The hub SHALL publish one, after the store write that
made the change and after `Emit` where the change has an outcome event, when: a deployment is claimed
(`running`) and when it finishes; a backup finishes; a restore that is not a verification finishes (`succeeded`
or `failed`, the backup's id); a database leaves `creating`; a provisioned server leaves `creating`; and a
runbook run is claimed, records a step (`step_succeeded` or `step_failed`), and ends. A work notice SHALL NOT be
stored, SHALL NOT reach the event handler and SHALL NOT be written to `/ui/stream`, which ignores it as it ignores
any update it has no frame for.

#### Scenario: A subscriber's buffer is full
- **WHEN** a subscriber's channel buffer is full at the moment an event or sample notice is published
- **THEN** that subscriber is dropped from that one push rather than blocking the publisher

#### Scenario: A deployment is claimed
- **WHEN** the dispatcher claims a queued deployment
- **THEN** the organization's subscribers receive a work notice of kind `deployment` with that row's id and the
  state `running`, and no event is written for it

#### Scenario: A work notice stays inside its organization
- **WHEN** a deployment in one organization changes state
- **THEN** no subscriber of another organization receives its work notice

### Requirement: The stream broker delivers a host's live output to watchers as one more kind of update

The stream broker SHALL hold one live channel from a host to whoever is watching it, in this same process's
memory: a followed log, or a deploy's build log arriving as it is written. `TailUnitLogs` and
`TailContainerLogs` SHALL create a stream, queue the streaming command that will fill it, and return its id
without waiting for the host; an offline host SHALL be refused there and then, exactly as a restart is. What
the host writes SHALL arrive through `ReceiveStream` — the agent's own chunked request, read and published as
it lands, never buffered — or, for an SSH host, through `WriteStream` straight from the poller, since the hub
is already the one running the follow. Each chunk SHALL be fanned out as an `Update` through the subscriber
broker, so a stream is one more kind of update and not a second delivery mechanism, and a watcher too slow to
keep up SHALL drop chunks rather than holding up the host.

#### Scenario: TailUnitLogs is called against an offline host
- **WHEN** `TailUnitLogs` or `TailContainerLogs` is called against a host that is offline
- **THEN** the call is refused immediately, exactly as a restart against that host would be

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

### Requirement: The terminal registry tracks one open shell per session and refuses ineligible requests up front

The terminal registry SHALL hold, per open shell, in this same process's memory: who opened it, on which host,
inside which container, the stream carrying its output, and the queue its keystrokes wait in. `OpenTerminal`
SHALL refuse a token outright, SHALL refuse a person who may only read, SHALL refuse an SSH host, and SHALL
refuse a host that is not reporting; otherwise it SHALL create the stream, queue the command, and answer with
both ids without waiting for the host. A ticker every 30 s SHALL end every session past one of its limits — see
the `web-terminal` spec for all of them. Nothing about a session SHALL be stored; its two events are.

#### Scenario: A read-only principal opens a terminal
- **WHEN** a principal who may only read requests a terminal
- **THEN** `OpenTerminal` refuses the request

#### Scenario: A terminal is requested against a host that is not reporting
- **WHEN** `OpenTerminal` is called against a host that is not currently reporting
- **THEN** the request is refused

### Requirement: Offline detection marks a silent host offline on a ticker

A ticker every 15 s SHALL mark a host offline when its last report is older than `offline_after` (default 60 s)
and SHALL emit `host_offline`.

#### Scenario: A host stops reporting
- **WHEN** a host's last report is older than `offline_after`
- **THEN** the offline ticker marks it offline
- **AND** the hub emits `host_offline`

### Requirement: Releases are listed and downloaded from GitHub through a cached interface

`internal/hub/release.Source` SHALL list the repository's releases through the GitHub API and SHALL download
one release's binary by asset id, verifying it against the release's own checksums file exactly as
`deploy/install.sh` does. Both the version list and an extracted binary SHALL be cached for ten minutes, so a
fleet of agents asking about the same release in the same window costs GitHub one call, not one per agent.
`GET /api/releases` and `GET /api/agent/release/{version}/{arch}` SHALL be `hub.Service` methods over a
`ReleaseSource` interface, so a test never has to reach GitHub to exercise either. `MACHINATOR_GITHUB_TOKEN`
SHALL be optional, needed only for a private repository or to lift GitHub's anonymous rate limit;
`MACHINATOR_RELEASES_REPO` defaults to `blagojsk/machinator`.

A download SHALL go on when the request that started it ends, and SHALL be given up after ten minutes. A request for an
agent's binary SHALL wait for it 30 seconds at most, less than an agent waits for its hub, and then answer 503 with
`the hub is still downloading this release: try again in a minute`. Every other answer from GitHub, and the start of
each, SHALL have 30 seconds.

#### Scenario: The hub's connection is slow
- **WHEN** an agent asks for a release whose download takes the hub longer than 30 seconds
- **THEN** the answer is a 503 that says the download goes on
- **AND** the same request, once the download has ended, answers the binary without a second download

#### Scenario: A fleet of agents asks about the same release within the cache window
- **WHEN** many agents request the same release within ten minutes of each other
- **THEN** the hub calls GitHub once for that release, not once per agent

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

`container_unhealthy` and `container_healthy`, and `stack_degraded` and `stack_recovered`, SHALL each be one such
pair, exactly as `container_exited` and `container_recovered` are.

#### Scenario: The same failure repeats while its alert is open
- **WHEN** a second "down" event for the same (kind, host, subject) arrives while its alert is already open
- **THEN** no new notification is sent

#### Scenario: A person is asked to act during a snooze
- **WHEN** an `org` snooze is active and a `runbook_pending` event is recorded
- **THEN** its alert opens with `held_by` empty and every matching channel is notified

#### Scenario: A recovery event has a lower severity than a route's floor
- **WHEN** a recovery event's own severity is below a route's `min_severity`
- **THEN** the route still receives the all-clear notification

### Requirement: Each channel kind formats and sends its own notification; a failed delivery is recorded, never retried

Each channel kind SHALL have one Sender: webhook SHALL post the whole payload as JSON, with the same line under
`text`, `content` and `message` so a plain receiver like ntfy renders it without a translator; Slack and
Discord SHALL post `{"text": ...}` and `{"content": ...}` respectively to their own incoming-webhook URL;
Telegram SHALL call the bot API's `sendMessage`; email SHALL go out through the hub's own `MACHINATOR_SMTP_URL`
over `net/smtp` with STARTTLS, or implicit TLS for `smtps://`. A delivery that fails SHALL be logged with the
channel's name and recorded as `notification_failed` (warning, subject the channel's name) — never retried in
v1; the next alert is what proves the channel works again. Neither the event, a test's result nor the log SHALL
hold the path or query of the channel's URL, its token, or the receiver's answer beyond its status; the log MAY name
the host that was looked up or dialled. A URL that is not `http` or `https` with a host SHALL be told as not valid. A
failure that is no refusal is told as "the delivery failed; the hub's log has the cause".

#### Scenario: A channel's delivery fails
- **WHEN** a notification delivery to an enabled channel fails
- **THEN** the hub logs it with the channel's name and records `notification_failed` (warning, subject the
  channel's name)
- **AND** the delivery is not retried

#### Scenario: A receiver answers an error and echoes the path
- **WHEN** a webhook answers 404 with the request's path in its body
- **THEN** the event and the test result say the channel answered 404, and neither they nor the log hold the path

#### Scenario: A receiver cannot be reached
- **WHEN** the connection to a channel's URL is refused
- **THEN** the event and the test result hold nothing of the URL, and the log holds neither its path nor the token

### Requirement: MACHINATOR_HUB_WEBHOOK creates an implicit default-webhook channel and route once

`MACHINATOR_HUB_WEBHOOK` SHALL keep working as an implicit channel, `default-webhook`, with a warning-and-up
route on every kind and host, created once at startup when the variable is set and no channel of that name
exists yet.

#### Scenario: MACHINATOR_HUB_WEBHOOK is set and a default-webhook channel already exists
- **WHEN** the hub starts with `MACHINATOR_HUB_WEBHOOK` set and a channel named `default-webhook` already exists
- **THEN** the hub does not create another one

### Requirement: The hub queues deploys and rollbacks and drains them on a ticker

`Deploy` and `Rollback` SHALL write one `deployments` row per host and return; a ticker every five seconds
SHALL claim whatever is queued, send its host one command, and record the result — see the `deploys` spec.

#### Scenario: A deploy is requested
- **WHEN** `Deploy` is called for a host
- **THEN** it writes one `deployments` row for that host and returns without waiting
- **AND** the five-second ticker later claims it, sends the host one command, and records the result

### Requirement: The hub groups a host's containers into discovered applications

`DiscoveredApplications` SHALL group a host's containers into the applications an existing deployment tool
already manages, from the labels it left on them, and SHALL add the systemd services `AppUnits` names — see the
`discovered-applications` spec.

#### Scenario: A host's containers carry another deployment tool's labels
- **WHEN** `DiscoveredApplications` is called for a host whose containers carry another deployment tool's own
  labels
- **THEN** it groups those containers into that tool's applications

### Requirement: The hub queues managed-database provisioning and prunes backups past their own retention on a ticker

`CreateDatabase` SHALL queue the deploy that brings a managed database up; a ticker every minute SHALL queue the
backup schedules that have come round and SHALL prune what is past each one's `keep`, at the storage target and
in the table — see the `databases` spec. This is the one deletion in the hub besides retention, and it is
retention: a `keep` is a window, run from one ticker like the other.

#### Scenario: A backup schedule's keep window has passed
- **WHEN** a backup is older than its schedule's `keep`
- **THEN** the minute ticker prunes it from the storage target and from the table

### Requirement: The hub runs due scheduled application tasks on a ticker and records the outcome as an event

A ticker every minute SHALL claim every application task whose schedule is due, run it inside the application's
own container on one of its hosts, and record the outcome as an event — see the `scheduled-tasks` spec.

#### Scenario: A scheduled application task comes due
- **WHEN** an application task's schedule is due
- **THEN** the minute ticker claims it, runs it inside the application's own container on one of its hosts, and
  records the outcome as an event

### Requirement: Retention deletes each tier of history past its own window on an hourly ticker

One ticker an hour SHALL delete every tier of history older than its own window: raw samples, disk samples,
container samples, the two engine series (`postgresql_samples`, `nginx_samples`), check results and events older
than `retention` (default 48 h); their 5-minute rollups older
than `retention_5m` (default 30 d); their hourly rollups older than `retention_1h` (default 400 d). The same ticker
SHALL delete the OAuth authorization codes past their `expires_at` and the registered OAuth clients more than 30
days old that no token names. Nothing else in the hub SHALL delete but the backup prune.

#### Scenario: Raw samples age past retention
- **WHEN** raw samples are older than `retention` (default 48 h)
- **THEN** the hourly retention ticker deletes them

#### Scenario: Hourly rollups age past their own retention
- **WHEN** hourly rollups are older than `retention_1h` (default 400 d)
- **THEN** the hourly retention ticker deletes them

### Requirement: Rollups fold raw history into 5-minute and hourly aggregates, resumable from where they left off

One ticker every 5 minutes SHALL fold raw samples, disk samples, container samples and the two engine series older
than 10 minutes into 5-minute averages (`samples_5m`, `disk_samples_5m`, `container_samples_5m`,
`postgresql_samples_5m`, `nginx_samples_5m`), and 5-minute averages older than 2 hours into hourly ones
(`samples_1h`, `disk_samples_1h`, `container_samples_1h`, `postgresql_samples_1h`, `nginx_samples_1h`), per host,
through `Store.Across` to enumerate every host of every organization and each host's own organization handle to write.
Every average SHALL carry `cpu_percent`'s and `mem_used`'s and `disk_used`'s min and max alongside it (`used`'s
for a mount, `cpu_percent`'s and `mem_used`'s for a container), for a chart that wants to show a spike a flat
average would hide; the read path does not select them yet. The write SHALL be `INSERT ... ON CONFLICT DO
UPDATE`, so a bucket recomputed after a restart overwrites itself rather than doubling, and a small
`rollup_marks` table (one row per destination table and host) SHALL remember how far each has already rolled,
so a restart resumes from there instead of from the beginning.

#### Scenario: The hub restarts mid-rollup
- **WHEN** the hub restarts after having rolled up some but not all of a bucket
- **THEN** `rollup_marks` lets the next run resume from where it left off
- **AND** the recomputed bucket overwrites itself rather than doubling

### Requirement: Cleanup schedules run docker_prune when due and record the outcome as an event

A ticker every 15 minutes SHALL sweep every organization's enabled `cleanup_schedules` and SHALL run the ones
due: every `every_hours`, or as soon as the host's root filesystem crosses `when_disk_over` percent, whichever
comes first, but never more often than once an hour either way. A due schedule's `docker_prune` command SHALL
run through the same broker a restart does; its result SHALL become one event, `cleanup_ran` (info, its message
naming the bytes reclaimed) on success or `cleanup_failed` (warning, its message naming the error) otherwise,
with an actor when a principal asked for it through the API or MCP and none when the ticker ran it on its own.
A host that is not online SHALL be left alone entirely — the schedule stays due and is swept again once it is
back, rather than move `last_run` forward for a cleanup that never ran.

#### Scenario: A cleanup schedule's host is offline when it comes due
- **WHEN** a `cleanup_schedules` entry comes due but its host is offline
- **THEN** the hub leaves it alone
- **AND** `last_run` is not moved forward
- **AND** the schedule is swept again once the host is back

#### Scenario: A cleanup runs successfully
- **WHEN** a due cleanup schedule's `docker_prune` command succeeds
- **THEN** the hub records `cleanup_ran` (info), its message naming the bytes reclaimed

### Requirement: SSH mode gathers, reports and executes commands for SSH hosts alongside the service

`internal/hub/sshmode` SHALL run beside the service rather than inside it, the way `internal/hub/uptime` does:
it SHALL read the host list from the store, name what it needs of `Service` as an interface, and the service
SHALL depend on nothing in it. On start and every minute it SHALL reload the SSH hosts of every organization
whose subscription has not lapsed (`SSHHostsAcrossOrganizations` — the exclusion is the poller's own gate,
since it presents no credential for a lapse to be checked against at authentication the way an agent's or a
token's is; see the `hosted-mode` spec) and SHALL keep one goroutine per host holding the connection,
reconnecting with a backoff that doubles from a second to a minute. Each `ssh_interval` (default 10 s) that
goroutine SHALL gather, build the report with `agent.BuildReport`, and hand it to `Service.Ingest`; a second
goroutine SHALL park on `Service.WaitCommands` and a third SHALL run whatever arrives through `agent.Execute`,
one command at a time, posting the result through `Service.CompleteCommand`. A host it cannot reach SHALL NOT
be marked offline here — it simply stops reporting, and the offline ticker draws the conclusion. Connection
state SHALL be logged, not evented: online and offline already are events, and a reconnect is not a third thing
to alert on. Each interval's gather and report SHALL run on a context bounded by `Config.GatherTimeout` (default:
twice `ssh_interval`), so a remote process wedged in uninterruptible sleep ends that connection exactly as a
failed gather would, rather than parking the goroutine — and the hub's own shutdown — forever.

#### Scenario: An SSH host stops responding
- **WHEN** an SSH host's gather or report is wedged past `Config.GatherTimeout`
- **THEN** that connection ends exactly as a failed gather would
- **AND** the goroutine and the hub's own shutdown are not blocked forever

#### Scenario: An SSH connection is lost and regained
- **WHEN** an SSH host's connection drops and later reconnects
- **THEN** the connection state is logged, not evented
- **AND** the host's own offline and online status is still driven by the offline ticker and the next successful report

### Requirement: An SSH exec request is the one place a shell is in the path, and its inputs are narrowed before it runs

An SSH exec request SHALL carry one string, not an argv: the remote end hands it to a shell, so every argument
SHALL be wrapped in single quotes on the way out — the one place in machinator where a shell is in the path at
all. What reaches it SHALL already be narrow: a unit or container name has passed `model.ValidName`, a `since`
has parsed, and the gather script's own paths are this package's constants. The files a report needs SHALL
arrive in one exec request rather than one per file, framed by a nonce, for the reason recorded under the
`architecture` spec.

#### Scenario: An SSH exec request is built for a host
- **WHEN** the hub builds an SSH exec request for a host in SSH mode
- **THEN** it carries one string, not an argv, with every argument wrapped in single quotes
- **AND** every unit or container name in it has already passed `model.ValidName`

### Requirement: A host's pinned SSH host key protects it from impersonation

A host presenting a public key other than the pinned one SHALL be refused: the connection is dropped, the host
is marked offline, a `host_key_changed` event (severity critical) is written once, and that host's goroutine
stops. Only `mach host ssh-trust` SHALL clear the pin, and the reload that follows starts the goroutine afresh
— the hub cannot tell a reinstalled machine from an impostor, so a person does. First contact SHALL be pinned
the same way it is verified: a store write that fails SHALL leave the connection unserved rather than running
with an empty pin, closing it and retrying through the ordinary backoff until a later attempt manages to store
the key.

#### Scenario: A host presents a different public key than the one pinned
- **WHEN** an SSH host presents a public key other than the one pinned for it
- **THEN** the connection is dropped
- **AND** the host is marked offline
- **AND** a `host_key_changed` event (severity critical) is written once
- **AND** that host's goroutine stops

#### Scenario: Storing the first-contact pin fails
- **WHEN** the store write that pins a host's first-contact key fails
- **THEN** the connection is left unserved rather than running with an empty pin
- **AND** the hub retries through the ordinary backoff until the key is stored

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

### Requirement: Update and reboot alerts open after their window and resolve when the cause is gone

For each host whose report carries `os_updates`, the hub SHALL emit `updates_pending` (warning, subject empty) once
`now - security_since` exceeds `MACHINATOR_HUB_SECURITY_UPDATES_MAX` (default `168h`), and `updates_applied` (info)
when `security_since` is `null`; and `reboot_pending` (warning, subject empty) once `now - reboot_required_since`
exceeds `MACHINATOR_HUB_REBOOT_MAX` (default `168h`), and `reboot_done` (info) when `reboot_required_since` is `null`.
`updates_applied` SHALL resolve `updates_pending`, and `reboot_done` SHALL resolve `reboot_pending`. The hub SHALL hold
no first-seen time. It SHALL hold, per (organization, host), whether each of the two alerts is open, seeded for both on
the host's first report after the hub starts from the organization's open alerts. An opener SHALL NOT be emitted
while its alert is open, and a resolver SHALL be emitted only when its alert is open. State SHALL advance only after
the event was stored. A report without `os_updates`, and the updates alert of a report whose `security` is `null`
(unknown), SHALL leave the state and its alerts as they are; the reboot alert of such a report is still decided by
`reboot_required_since`. A host in SSH
mode reports no `os_updates`: the poller's gathered files include no run files and it runs no `apt-check`, so it
raises and resolves neither alert.

#### Scenario: Security updates left waiting
- **WHEN** a host reports `security` 5 with `security_since` eight days ago and the window is `168h`
- **THEN** the hub has emitted one `updates_pending` for that host

#### Scenario: A reboot is done
- **WHEN** a host with an open `reboot_pending` alert reports `reboot_required_since` `null`
- **THEN** the hub emits `reboot_done` and the alert resolves

#### Scenario: The security count is unknown
- **WHEN** a host with an open `updates_pending` alert reports `security` `null`
- **THEN** the hub emits nothing and the alert stays open until a report carries a count

#### Scenario: A hub restart keeps the clock
- **WHEN** the hub restarts, and a host reports `security` 3 with `security_since` five days ago
- **THEN** no alert opens, and `updates_pending` opens two days later, since the agent kept the time, not the hub

#### Scenario: A hub restart with an alert open
- **WHEN** the hub restarts while `updates_pending` and `reboot_pending` are open, and the host's first report still
  shows both past their windows
- **THEN** the hub emits neither opener again, and resolves each when its cause is gone

#### Scenario: An SSH-mode host
- **WHEN** a host is collected over SSH
- **THEN** it reports no `os_updates` and neither alert opens for it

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

### Requirement: Certificate events are raised on a change of state

On each report that carries `certificates`, the hub SHALL classify every entry as `invalid` when its `error` is set or
its `not_after` is in the past, `expiring` when its `not_after` is less than `MACHINATOR_HUB_CERT_WARN` (default
`336h`) away, and `ok` otherwise, and SHALL emit events only when the state of an (organization, host, name) changes,
as this table says (`E` an open `cert_expiring` alert, `I` an open `cert_invalid` alert):

| From | To | Events |
|---|---|---|
| `ok` | `expiring` | `cert_expiring` (warning) |
| `ok` | `invalid` | `cert_invalid` (critical) |
| `expiring` | `ok` | `cert_renewed` (info) |
| `expiring` | `invalid` | `cert_invalid`; E stays open |
| `invalid` | `ok` | `cert_valid` (info), then `cert_renewed` if E is open |
| `invalid` | `expiring` | `cert_valid`, then `cert_expiring` if E is not open |

The message of `cert_expiring` SHALL give the time left in whole days, or in whole hours once under a day.
`cert_renewed` SHALL resolve `cert_expiring`, and `cert_valid` SHALL resolve `cert_invalid`. The state SHALL be held
in memory and SHALL advance only after every event of the change was stored; on a host's first report after the hub
starts it SHALL be seeded from the organization's open `cert_expiring` and `cert_invalid` alerts for that host. A
name with state that a report carrying `certificates` no longer lists SHALL have each of its open alerts resolved by
its resolving event and be forgotten. A report without `certificates` SHALL leave every state and alert as it is.

#### Scenario: A certificate nears expiry
- **WHEN** a host reports `shop.example.com` with 13 days left and the warn window is `336h`
- **THEN** the hub emits one `cert_expiring` for that host and name, and the next reports emit nothing

#### Scenario: Renewal
- **WHEN** the next lookup reports the same name with 89 days left
- **THEN** the hub emits `cert_renewed` and the `cert_expiring` alert resolves

#### Scenario: Expiry escalates
- **WHEN** a certificate with an open `cert_expiring` alert is reported with an `error`
- **THEN** the hub emits `cert_invalid`, which notifies, and the `cert_expiring` alert stays open

#### Scenario: Renewed after it expired
- **WHEN** that certificate is then reported valid for 89 days
- **THEN** the hub emits `cert_valid` and `cert_renewed`, and both alerts resolve

#### Scenario: Expired between two lookups
- **WHEN** a cached verified result's `not_after` passes before the next lookup
- **THEN** the hub classifies it `invalid` and emits `cert_invalid`

#### Scenario: An entry is removed from the list
- **WHEN** a host with an open `cert_invalid` for `old.example.net` reports `certificates` without that name
- **THEN** the hub emits `cert_valid` for it, whose message says the name is no longer watched and not that it is valid
  again, and the alert resolves

#### Scenario: A hub restart
- **WHEN** the hub restarts while a `cert_invalid` alert is open and the next report shows the certificate valid
- **THEN** the hub emits `cert_valid` and the alert resolves

#### Scenario: A hub restart with an expiring certificate
- **WHEN** the hub restarts while a `cert_expiring` alert is open and the next report shows the certificate still
  inside the window
- **THEN** the hub emits nothing, and a later report showing it renewed emits `cert_renewed`

#### Scenario: An event cannot be stored
- **WHEN** the store refuses a certificate event
- **THEN** the state does not advance and the next report tries the same change again

### Requirement: Stored and emitted text carries no internal cause
The deployment log, the backup log, a runbook step's output, an event and a channel test's result SHALL carry an
error's own text only when it is a refusal, a provider outage or a named state such as "not found" or "the host is not
reporting". For any other failure they SHALL say in fixed words what failed, and the hub MUST log the cause.

#### Scenario: A read fails while a deploy is prepared
- **WHEN** the database fails while the hub prepares a deployment
- **THEN** the deployment's log says the deploy failed and that the hub's log has the cause, and nothing of the
  database's error

#### Scenario: A provider cannot be reached
- **WHEN** a tunnel's routes cannot be written because the provider cannot be dialled
- **THEN** the `tunnel_failed` event holds no address, and the hub logs the cause

#### Scenario: A named state
- **WHEN** a runbook step names a host that does not exist
- **THEN** the step's output says it was not found

### Requirement: An SMTP URL that cannot be used is refused without quoting it
A `MACHINATOR_SMTP_URL` that does not parse, that has a path other than `/`, or that lacks a host, a port, a `from` or
the scheme `smtp` or `smtps` SHALL stop the hub at startup with a fixed sentence. The sentence MUST NOT hold any part
of the value: a password that is not percent-encoded can end up in any part of it.

#### Scenario: A password with a slash
- **WHEN** the hub starts with a `MACHINATOR_SMTP_URL` whose password holds an unescaped `/` and letters after it
- **THEN** it does not start, and its error holds no part of the password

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
