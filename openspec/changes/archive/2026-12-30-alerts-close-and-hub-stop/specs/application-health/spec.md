## MODIFIED Requirements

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
