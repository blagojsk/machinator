# application-health Specification

## Purpose
Application health is the state machinator currently renders and never reads back: whether the thing that was
deployed is actually working, as opposed to whether its containers exist. This capability defines the
container health field, the events its transitions raise, how a check is bound to an application, and the four
values an application's derived health takes.

## Requirements

### Requirement: A container carries Docker's own health status, read from the inspect the collector already makes

`model.Container` SHALL carry `Health`, one of `healthy`, `unhealthy`, `starting`, `none`, or the empty string. It
SHALL be read from `State.Health.Status` on `GET /containers/{id}/json` — the same call `collect.Docker`
already makes for every running container to read its restart count, so no second request to the daemon is
added. The container list response's own human `Status` text, which sometimes carries `(healthy)` in
parentheses, SHALL NOT be parsed: it is prose the daemon writes for a person, not a field, and reading a state
out of it would be a contract nobody promised.

`none` SHALL mean the inspect succeeded and the image declares no health check: no `State.Health` object, or
Docker's own status `none`. The empty string SHALL mean **not known**, and it SHALL cover two cases that are the
same for every purpose here: the container is not running so no inspect was made, and the inspect was one of the
calls the collector skipped — at most 4 containers are inspected at a time, each call bounded at 5 s, and a
failed one is skipped and logged at Debug rather than failing the report. The two differ in what they allow:
a skipped inspect is a gap that changes nothing, while `none` is an answer, and a container that was
`unhealthy` and comes back under the same name from an image with no health check has answered that it is no
longer failing one. Neither is ever `healthy`, and both count the same in an application's health.

`Report`, `containers.health` and every read of a container SHALL carry it, as the key `health`. The column
SHALL be `text NOT NULL DEFAULT ''`, needing no backfill, because the container snapshot is replaced whole on
the next report. A report from an agent built before this carries no `health` and reads as the empty string.
Any other value — anything a host sent that is not one of the four — SHALL be stored as the empty string, by the
collector and again by ingest, which does not trust a report to have been built by this collector.

What the snapshot holds SHALL be the last known value for that container: when a report carries an empty
health for a container that is running and has the same id as the stored row, and the stored row's health is
not empty, ingest SHALL keep the stored value. A skipped inspect therefore changes nothing, on a read or in
the diff below. A container that is not running, or that came back under a new id, SHALL be stored with what
the report says.

`model.Container` SHALL also carry `ExitCode`, a nullable integer (`exit_code`, `containers.exit_code`, `NULL` when
absent): the code an exited container exited with, read from `State.ExitCode` on the same `GET /containers/{id}/json`,
which the collector SHALL make for each container in state `exited` that carries a `com.docker.compose.project` label,
under the same bound of 4 at a time and 5 s a call. It is `NULL` for any other container and for an exited one whose
inspect was skipped; ingest SHALL keep the stored `ExitCode` for an exited container of the same id when the report's is
`NULL`, so one failed inspect does not turn a finished exit-0 container into a not-running one for a report. It SHALL
also carry `RestartPolicy`, a string (`restart_policy`, omitted from JSON when empty, `containers.restart_policy`,
nullable), the container's Docker restart policy name read from `HostConfig.RestartPolicy.Name` on that same inspect,
with no second request. A running container SHALL carry it too, `no` standing for the empty name Docker answers when
none was set, so that an empty value means not known; ingest SHALL keep the stored `RestartPolicy` wherever it keeps the
stored `ExitCode`, and for a running container of the same id whose report carries none. A container is finished only
when it is in state `exited`, its `ExitCode` is 0 and its restart policy is empty, `no` or `on-failure`: with `always`
or `unless-stopped` it is meant to be running, so an exited one is not finished whatever its code. The container list's
`Status` text, which reads `Exited (0) …`, SHALL NOT be parsed for it, for the reason it is not parsed for health.

#### Scenario: A running container declares a health check
- **WHEN** a running container's inspect answers `State.Health.Status` of `unhealthy`
- **THEN** `Container.Health` is `unhealthy` and reaches the store in `containers.health`

#### Scenario: A container declares no health check
- **WHEN** a running container's image declares no health check and its inspect succeeded
- **THEN** `Container.Health` is `none`, which is an answer and never `healthy`

#### Scenario: The inspect for one container was skipped
- **WHEN** the collector skipped a running container's inspect because the call failed or the concurrency
  bound was reached
- **THEN** that container's `Health` is the empty string for that report
- **AND** the snapshot keeps the value the same container last reported

#### Scenario: An exited container's exit code is read
- **WHEN** a container carrying a compose project label is in state `exited` and its inspect answers
  `State.ExitCode` 0
- **THEN** `Container.ExitCode` is 0 and reaches the store in `containers.exit_code`

#### Scenario: An exited container's restart policy is read
- **WHEN** an exited compose container's inspect answers `HostConfig.RestartPolicy.Name` of `always`
- **THEN** `Container.RestartPolicy` is `always` and reaches the store in `containers.restart_policy`

#### Scenario: A stopped long-running service exited with code 0
- **WHEN** a container with restart policy `always` or `unless-stopped` is in state `exited` with `ExitCode` 0
- **THEN** it is not finished and counts as not running

### Requirement: A container's health transition is an event, and an unknown health is never a transition

Ingest SHALL diff `Health` alongside `State` in the same pass, and each difference SHALL become an event
through the same sink, Subject the container's name:

- a container becoming `unhealthy` → `container_unhealthy` (warning)
- a container leaving `unhealthy` for `healthy` → `container_healthy` (info)

Containers SHALL be matched by name, as the state diff matches them, and a container the hub has never seen
SHALL raise nothing whatever its health, except the one `container_healthy` described below for a container that
reports `healthy` or `none` while a `container_unhealthy` alert for its name is open.

The two SHALL be one pair in alerting's `(kind, host, subject)` bookkeeping, exactly as `container_exited` and
`container_recovered` are: the first opens an alert and notifies, repeats are silent, the recovery resolves
it.

A transition into the empty string SHALL raise nothing, and neither SHALL a transition out of it into
`starting`, or into `healthy` or `none` when no `container_unhealthy` alert is open (below). Not known is not a
state a container was ever in, and a skipped inspect, a stop, or an image that never declared a health check
would otherwise each look like a recovery. For the same reason `starting` SHALL raise nothing on its own: it is
the grace period a health check was given, and alerting on it would fire on every deploy. A container that goes
`starting` and then `unhealthy` raises `container_unhealthy` at the second step, which is when the answer is
known.

`container_unhealthy` SHALL be raised whenever a container the hub has seen reports `unhealthy` and its stored
health was anything else — `healthy`, `starting`, or the empty string. The empty string is included on
purpose: a container restarted between two reports is stored as not running with no health, and one whose
health check fails faster than the report interval is `unhealthy` the first time it is seen running again.
Not raising then would be an alert nobody ever gets.

A container that exits while `unhealthy` SHALL have its `container_unhealthy` alert resolved by
`container_healthy` when it comes back healthy, and SHALL keep it open while it is gone: the exit raises
`container_exited`, which is its own alert, and a container that is not there is not a container that got
better. Its stored health is empty while it is gone, so "it comes back healthy" is not a difference between
two adjacent snapshots. `container_healthy` SHALL therefore also be raised, when a `container_unhealthy` alert is
open for that host and container, in each of these cases, which are the only ones in which ingest reads the
alert bookkeeping:

1. a container the hub has seen reports `healthy` and its stored health was `starting` or empty;
2. a container the hub has seen reports `none` and its stored health was anything but `none` — it was recreated
   under the same name from an image with no health check, and the alert would otherwise stay open for good; the
   message says the container has no health check;
3. a container the hub has not seen under that name reports `healthy` or `none` — it vanished while running and
   `unhealthy`, and came back under a new id after a `compose down` and `up`, which a snapshot replaced whole no
   longer remembers; the message says it is healthy, or has no health check;
4. a stopped container, or a running one-off as the `hub` spec's ingest requirement defines it, is removed, below.

A container reporting `healthy` or `none` in any other transition SHALL raise nothing, and neither read nor
write the bookkeeping. The one other read of it in this pass is for `container_exited`, for a running container the hub
has not seen under that name.

A container removed after it stopped SHALL close its `container_unhealthy` alert the way it closes its
`container_exited` one: where ingest raises `container_recovered` because the container was removed, it
SHALL raise `container_healthy` as well when a `container_unhealthy` alert is open for it, its message saying
the container was removed. A running one-off that is removed SHALL close it the same way, beside its
`container_removed`. Any other container that vanished while running keeps both alerts open.

#### Scenario: A healthy container becomes unhealthy
- **WHEN** a container whose health was `healthy` reports `unhealthy`
- **THEN** `container_unhealthy` (warning) is emitted with the container's name as Subject

#### Scenario: A container's inspect is skipped for one report
- **WHEN** a container whose health was `healthy` reports an empty health because its inspect was skipped
- **THEN** no event is emitted, and the next report carrying a known value is what is diffed against

#### Scenario: An inspect is skipped between healthy and unhealthy
- **WHEN** a container reports `healthy`, then an empty health because its inspect was skipped, then `unhealthy`
- **THEN** `container_unhealthy` is emitted on the third report

#### Scenario: A restarted container is unhealthy the first time it is seen running again
- **WHEN** a container the hub holds as exited reports `running` and `unhealthy`
- **THEN** `container_unhealthy` (warning) is emitted

#### Scenario: An unhealthy container exits and comes back healthy
- **WHEN** a container exits while `unhealthy`, then reports `starting`, then `healthy`
- **THEN** its `container_unhealthy` alert stays open while it is gone and through `starting`
- **AND** `container_healthy` is emitted when it reports `healthy`, resolving it

#### Scenario: A container becomes healthy with no alert open
- **WHEN** a container whose stored health is `starting` reports `healthy` and no `container_unhealthy` alert
  is open for it
- **THEN** no event is emitted

#### Scenario: An unhealthy container is stopped and removed
- **WHEN** a container that exited while `unhealthy` is absent from a later report
- **THEN** `container_recovered` and `container_healthy` are both emitted, each saying it was removed

#### Scenario: An unhealthy container is recreated from an image with no health check
- **WHEN** a container whose `container_unhealthy` alert is open comes back under the same name, with a new id,
  reporting `none`
- **THEN** `container_healthy` is emitted saying it has no health check, resolving the alert

#### Scenario: A project is brought down and up while a container is unhealthy
- **WHEN** a container that vanished while running and `unhealthy` is absent from a report and a later report
  carries its name unseen, with a new id, reporting `healthy`, and its `container_unhealthy` alert is open
- **THEN** `container_healthy` is emitted, resolving the alert
- **AND** an unseen container reporting `healthy` with no such alert open raises nothing

#### Scenario: A container with no health check starts
- **WHEN** a container whose stored health is empty reports `none` and no `container_unhealthy` alert is open for
  it
- **THEN** no event is emitted

#### Scenario: A deploy brings a container up in starting
- **WHEN** a newly started container reports `starting`
- **THEN** no event is emitted for it

### Requirement: A check may be bound to one application, and clears rather than dies with it

`checks` SHALL gain a nullable `application_id`. A check with one SHALL count against that application; a
check with none SHALL behave exactly as every check behaves today. One application SHALL be nameable by many
checks and one check SHALL name at most one application: a check is an HTTP probe of one URL, and a URL is
served by one application, so a link table would offer a many-to-many nothing asked for and a second place for
the answer to live.

Migration `031_application_health.sql` SHALL add a unique index on `applications(org_id, id)` and SHALL carry
`checks(org_id, application_id)` as a composite foreign key to it, `ON DELETE SET NULL (application_id)` — the
column list is required, because a plain `SET NULL` on a composite key would also null `checks.org_id`, which
is `NOT NULL`, and the delete of the application would fail instead. Composite because a
check must not be able to name an application in another organization even if a query tried: the
organization-scoped handle is the first enforcement and this key is the second, which is what "enforced twice,
failing closed" asks for. `SET NULL` rather than `CASCADE` because the check is still a valid probe of a URL
after the application record is gone, and deleting somebody's monitoring as a side effect of deleting an
application record is not a thing to do by inference.

`POST /api/checks` SHALL accept an optional `application` naming the application by id, resolved in the
caller's own organization and answering 404 for one outside it; the `create_check` tool SHALL accept the same
optional `application` and answer `not found` for the same case, since every route's tool takes what the
route takes. `GET /api/checks`, the `list_checks` tool and the check either create answers SHALL carry
`application_id`, the empty string for a check bound to nothing. All are added keys, never renamed ones.

#### Scenario: A check is bound to an application
- **WHEN** `POST /api/checks` is called with `application` naming an application in the caller's organization
- **THEN** the check is created carrying that `application_id`

#### Scenario: A check names an application in another organization
- **WHEN** `POST /api/checks` names an application id that belongs to another organization
- **THEN** it answers 404, so that application's existence is not disclosed

#### Scenario: A check is bound through the tool
- **WHEN** `create_check` is called with `application` naming an application in the token's organization
- **THEN** the check it answers carries that `application_id`

#### Scenario: A bound application is deleted
- **WHEN** an application a check is bound to is deleted
- **THEN** the check survives with `application_id` cleared, still probing its URL

### Requirement: Application health is one pure function of containers and bound checks, with four values

`ApplicationHealth` in `internal/hub` SHALL be a pure function taking an application's containers, the
current state of its bound checks and whether every host it runs on is offline, and returning one of four
values. It SHALL take no store handle and make no
call, so a test drives it with a slice of `model.Container` and a slice of check states, exactly as
`DiscoverApplications` is driven.

A container in state `exited` whose `ExitCode` is 0 has finished its work — a migration, a seed, a one-shot
job — and SHALL be left out of the application's health entirely: it counts for neither `degraded` nor `down`,
and it is not among the known containers. A container in any other non-running state, and an exited one whose
`ExitCode` is not 0 or not known, counts as not running, as it did before.

Let *known* be the containers reported for the application that are not finished in that sense, *running* those
in `running`, *unhealthy* those running with `Health` of `unhealthy`, *reporting checks* the bound checks that
have a result, and *down checks* the bound checks whose latest probe failed:

| Value | When |
|---|---|
| `unknown` | there are no known containers and no reporting checks, or every host the application runs on is offline |
| `down` | there are known containers and none is running; or there are no known containers, there are reporting checks, and every one of them is down |
| `degraded` | not `down`, and any of: some known container is not running, some running container is `unhealthy`, or some bound check is down |
| `healthy` | none of the above: every known container is running, none is `unhealthy`, and no bound check is down |

An application's containers SHALL be the containers, on the hosts it names, whose `com.docker.compose.project`
label ends with its id — the rule `discovered-applications` already uses to tell machinator's own deploys
apart. A bound check SHALL count only while it is enabled, SHALL be down when its latest result failed, and
SHALL count as not down while it has no result yet: a disabled check is not probing, and a check that has
never run has said nothing. With no known containers, a check with no result SHALL NOT count at all: an
application whose only checks have never run reads `unknown`, never `healthy`.

A container whose `Health` is `none` or the empty string SHALL count as neither healthy nor unhealthy — running is the
whole of what is known about it, and treating not-known as a failure would make every image without a health
check read `degraded` forever.

`starting` SHALL count as running and not as unhealthy, so a deploy does not read as a degradation while its
containers come up.

An offline host SHALL make an application `unknown` rather than `down`: the containers may well be running and
the hub simply has no report. This is the same distinction the fleet overview draws between a host that is
offline and a host whose numbers are zero.

#### Scenario: One of three containers has exited
- **WHEN** an application's three containers are reported and one has exited
- **THEN** its health is `degraded`

#### Scenario: Every container is running and one is unhealthy
- **WHEN** every container of an application is running and one reports `unhealthy`
- **THEN** its health is `degraded`

#### Scenario: A one-shot service exited with code 0
- **WHEN** an application has a running service and a container in state `exited` with `ExitCode` 0
- **THEN** its health is `healthy`, the exited container counting for nothing

#### Scenario: A one-shot service failed
- **WHEN** an application has a running service and a container in state `exited` with `ExitCode` 1
- **THEN** its health is `degraded`

#### Scenario: Every container is running and none declares a health check
- **WHEN** every container of an application is running and every one reports `none` or an empty health
- **THEN** its health is `healthy`

#### Scenario: The host an application runs on is offline
- **WHEN** every host an application runs on is offline
- **THEN** its health is `unknown`, not `down`

#### Scenario: A bound check is down while the containers run
- **WHEN** an application's containers are all running and one of its bound checks is failing
- **THEN** its health is `degraded`

### Requirement: Discovered applications and stacks get the same health; a check binds only to an application

A discovered application and a stack SHALL carry `health` derived by the same function over their own
containers, with no bound checks: a check is bound to a row in `applications`, and a discovered application or
a stack has no such row to be bound to. An operator who wants a check counted against something machinator
did not deploy SHALL make it an application, which is what `applications` is for.

For a stack, `health` SHALL sit beside the `state` the `compose-stacks` spec defines and SHALL NOT replace it.
The two answer different questions and the mapping between them SHALL be exactly this: a stack on an offline
host is `unknown`, whatever its state; otherwise a `stopped` stack is `down` (or `unknown` when every container
of it exited with code 0, which the function leaves out), a `partial` stack is `degraded` or `down`, and a
`running` stack is `healthy` or `degraded` depending on whether any of its containers is `unhealthy`. `state` is
how many of its containers are up; `health` also reads what those containers say about themselves.

The same finished rule SHALL apply to a stack's `state`, so that the two never disagree about a finished container:
a container in state `exited` whose `ExitCode` is 0 and whose restart policy is empty, `no` or `on-failure` SHALL be
left out of the stack's `state` exactly as
`ApplicationHealth` leaves it out, and of the `stack_degraded` and `stack_recovered` diff, which is derived from
`state`. A stack whose only non-running containers exited with code 0 is `running`, not `partial`, and raises no
`stack_degraded`; a stack all of whose containers exited with code 0 is `stopped`, `compose-stacks`' own name
for a stack with nothing running. The rule arrives with this change, built after `compose-stacks`, and not
before: `compose-stacks` is built without it. The container still belongs to the stack, is listed in its
`containers`, and keeps raising `container_exited` as it always has.

A stack's `health` SHALL be an added key on `model.Stack`, so `GET /api/hosts/{host}/stacks` and
`…/stacks/{stack}`, the `list_stacks` and `get_stack` tools, `get_host`'s `stacks` and the host page's Stacks
table each carry it. Like a discovered application's it
counts no bound check, an `application` stack's included: a stack is one host's containers, and the
application that owns it may run on several hosts.

Where `compose-stacks` has not shipped, this requirement applies to applications and discovered applications
alone and nothing is missing from either.

#### Scenario: A discovered application's health is read
- **WHEN** a discovered application's containers are all running and one is `unhealthy`
- **THEN** its health is `degraded`, derived from its containers alone

#### Scenario: A stack's one-shot service exited with code 0
- **WHEN** every container of a stack is running except one in state `exited` with `ExitCode` 0 and restart
  policy `no`
- **THEN** the stack's state is `running` and its health `healthy`
- **AND** no `stack_degraded` is raised when the container exits

#### Scenario: A stack's one-shot service failed
- **WHEN** every container of a stack is running except one in state `exited` with `ExitCode` 1
- **THEN** the stack's state is `partial`

#### Scenario: Every container of a stack exited with code 0
- **WHEN** every container of a stack is in state `exited` with `ExitCode` 0
- **THEN** the stack's state is `stopped` and its health `unknown`

#### Scenario: A stack on an offline host
- **WHEN** the host a stack is on is offline
- **THEN** its health is `unknown`, whatever its state

#### Scenario: A running stack has an unhealthy container
- **WHEN** a stack's state is `running` and one of its containers reports `unhealthy`
- **THEN** its state stays `running` and its health is `degraded`

### Requirement: Health is a read, and alerting reaches it through the events beneath it

`health` SHALL travel with the application: `GET /api/projects/{project}/environments/{env}/applications` and
`…/applications/{app}`, `GET /api/applications`, the `list_applications` and `get_application` tools, the
answers of `POST` and `PUT` on an application and of `create_application` and `update_application`,
`GET /api/hosts/{host}/discovered`, the `list_discovered_applications` tool, `get_host`'s
`discovered_applications` and with it the `machinator://hosts/{host}` resource, and the projects page
(`/projects`) and the host page on the dashboard SHALL each carry it. Every one of these is an added key on a
shape that already exists. A `health` a caller sends in a body SHALL be ignored: it is derived, never stored.

A list SHALL derive health in bulk — the containers of every host the listed applications name in one read,
and every bound check's latest result in one read — never one query per application, the rule the `dashboard`
spec already holds the projects page to.

`incident_summary` SHALL carry the applications on the host it was asked about with their health — see the
`ai-operations` spec.

Application health SHALL NOT be a threshold alert rule metric, and that is a decision rather than an omission:
a rule names a metric, a comparison and a threshold, and compares a number against it; health is a state, and
a rule that compared it would need a total order over four words nobody agreed on. Alerting on an application
that is not whole SHALL be reached through the events beneath it, which already exist and already open and
resolve alerts — `container_unhealthy` and `container_exited` for its containers, `check_down` for a check
bound to it, and, where `compose-stacks` has shipped, `stack_degraded` for the compose project that carries
its id. A route narrowed to those kinds is the alert an operator wants; a fourth event saying the same thing
one level up would notify twice for one fact.

#### Scenario: An application is read through any interface
- **WHEN** an application is read through the API, MCP or the dashboard
- **THEN** its derived health travels with it

#### Scenario: An operator wants to be told when an application is not whole
- **WHEN** an operator wants notification that an application is degraded
- **THEN** they route on `container_unhealthy`, `container_exited` and `check_down`, which open and resolve
  alerts already
- **AND** no alert rule names application health as a metric

### Requirement: A discovered application that is a service gets its health from its unit

A discovered application whose `Source` is `systemd` SHALL carry `health` derived from its unit's active state alone:
`active`, `reloading` and `refreshing` are `healthy`; `activating`, `deactivating` and `maintenance` are `degraded`,
which a unit that keeps restarting is; every other state, `failed` and `inactive` among them, is `down`; and on an
offline host it is `unknown`. No event SHALL come from it: the unit's own events are what an alert is raised from.

#### Scenario: A service failed

- **WHEN** a discovered application's unit is `failed`
- **THEN** its health is `down`

#### Scenario: The host is offline

- **WHEN** the host of a discovered application's unit has stopped reporting
- **THEN** its health is `unknown`, whatever the unit's last state was
