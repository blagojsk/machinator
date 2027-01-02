# compose-stacks Specification

## Purpose
A stack is the set of containers on one host carrying the same `com.docker.compose.project` label: the unit a
person deployed, as opposed to the containers it happens to consist of. This capability defines how a stack is
grouped, what its state means, which of machinator's own records a stack is, and what its state change raises.

## Requirements

### Requirement: A stack is grouped in the hub from the container snapshot, not reported by the agent

`Stacks` in `internal/hub` SHALL be a pure function over a host's containers, taking no store handle and
making no call, exactly as `DiscoverApplications` is: it SHALL group every container carrying
`com.docker.compose.project` by that label's value, SHALL read `com.docker.compose.project.environment` as the
stack's environment when present, and SHALL read `com.docker.compose.service` as each container's service
name, falling back to the container's own name when the service label is absent.

The `model.Report` SHALL NOT change and no agent SHALL need to be newer for a stack to exist: the labels this
grouping reads already travel with every container — see the `discovered-applications` spec — and the hub
already stores them in `containers.labels`. A stack the hub derives from what it stores is one fact; a stack
the agent also computed would be two, and the older agent in the fleet would be the one disagreeing.

A container whose compose project label did not survive the agent's own label sanitisation SHALL NOT be
grouped; it stays a bare container, which is what the rules already say about a container carrying no
recognised label. A restore's scratch container (`model.IsVerifyContainer`) SHALL NOT be grouped either, for
the reason ingest does not diff it.

`model.Stack` SHALL carry `host_id`, `project`, `environment`, `owner`, `state`, `services` and `containers`,
with `services` and `containers` empty lists rather than null when there are none. `services` SHALL be the
distinct service names, sorted, and `containers` the stack's `Container` rows sorted by name; a host's stacks
SHALL be sorted by `project`.

#### Scenario: Two containers share a compose project on one host
- **WHEN** a host reports two containers carrying the same `com.docker.compose.project` value
- **THEN** they are one stack, named by that value
- **AND** each container's service name comes from `com.docker.compose.service`, or from its own name when
  that label is absent

#### Scenario: An agent that predates stacks reports a host
- **WHEN** a host running an agent built before stacks existed reports its containers
- **THEN** its stacks are still grouped, because the grouping reads only the labels the report already carried

### Requirement: A stack's state is running, partial or stopped

A stack's `state` SHALL be derived from its containers and nothing else:

| State | When |
|---|---|
| `running` | every container of the stack is in `running` |
| `stopped` | none of them is |
| `partial` | some are and some are not |

A stack with no containers does not exist: it is not `stopped`, it is absent, because the only evidence a
stack was ever there is a container carrying its label. A stack whose containers were all removed therefore
disappears from the host's stacks rather than reading `stopped` forever.

`restarting`, `paused`, `created` and `dead` are each "not running" for this purpose, and so is `exited`, whatever
it exited with: the rule that leaves out a container that exited with code 0 under a restart policy of `no`,
empty or `on-failure` (one under `always` or `unless-stopped` is meant to run and stays not running), so that a
one-shot service does not hold its stack `partial`, arrives with `application-health` section 9 and this change is
built without it.
The three-value state is deliberately coarse: what an operator wants from it is whether to look further, and `partial`
is the answer that says so.

#### Scenario: One container of a five-service stack has exited
- **WHEN** four of a stack's five containers are running and the fifth has exited
- **THEN** the stack's state is `partial`

#### Scenario: Every container of a stack is stopped
- **WHEN** no container of a stack is in `running`
- **THEN** the stack's state is `stopped`

#### Scenario: A stack's containers are all removed
- **WHEN** every container carrying a stack's compose project label is gone from the report
- **THEN** that stack is absent from the host's stacks rather than reported as `stopped`

### Requirement: A stack's owner says which of machinator's own records it is, so nothing is listed twice

Every compose project on a host is a stack, what an earlier release deployed included, and `owner` SHALL say which
kind it is:

| Owner | What it is |
|---|---|
| `application` | the compose project name ends with `-` and the id of a stored application that names that host |
| `database` | it ends with `-` and the id of a stored managed database on that host |
| `discovered` | neither: a compose project some other tool or a person brought up |

A `discovered` stack SHALL be the same grouping a discovered application already is, and the two SHALL NOT be two
rows anywhere: `DiscoveredApplication`'s compose-sourced rows and a `discovered` stack are one grouping of one set
of containers, and a discovered application whose `Source` is `compose` SHALL carry the stack's state as an added
`state` key, absent from one that is not a stack. A discovered application classified by a configured label key —
the escape hatch in `MACHINATOR_HUB_APP_LABELS` — SHALL NOT be a stack at all: it has no compose project, so there
is no project name to name it by, and its state SHALL be absent rather than invented.

An `application` or `database` stack SHALL be excluded from discovered applications exactly as it is today,
and the projects page (`/projects`), which lists applications, SHALL stay where one is read as
machinator's own. Listing a host's
stacks SHALL return all three owners, since the question a host's stack list answers is what compose projects
are on this machine.

#### Scenario: A compose project carries an application id this organization deployed
- **WHEN** a stack's project name ends with the id of an application an earlier release deployed on that host
- **THEN** its owner is `application`
- **AND** it is still excluded from discovered applications, as it is today

#### Scenario: A discovered application and a stack describe the same containers
- **WHEN** a host has a compose project no machinator record owns
- **THEN** it is one grouping: a discovered application whose `Source` is `compose`, carrying the stack's state
- **AND** it is not listed once as a discovered application and again as a separate stack

#### Scenario: A discovered application came from a configured label key
- **WHEN** a discovered application was classified by a key from `MACHINATOR_HUB_APP_LABELS` rather than by
  the compose project label
- **THEN** it is not a stack and carries no stack state

### Requirement: A stack's state change is an event, and the container events beneath it stay

Ingest SHALL diff a host's stacks the way it diffs its containers: it SHALL derive each stack's state from the
previous container snapshot and from the new one, and each difference SHALL become an event through the same
sink, with the stack's project name as Subject:

- a stack leaving `running` → `stack_degraded` (warning), its message naming which services are not running
- a stack returning to `running` → `stack_recovered` (info)

`stack_degraded` and `stack_recovered` SHALL be one pair in alerting's own `(kind, host, subject)`
bookkeeping, exactly as `unit_failed` and `unit_recovered` are: the first opens an alert and notifies, repeats
are silent, and the recovery resolves it. A stack going from `partial` to `stopped` therefore SHALL NOT notify
again — the alert is already open and nothing about it has changed except how bad it is.

A new event pair rather than the existing container vocabulary is deliberate. The container events are the
detail and they stay: a stack going down raises `container_exited` for each container as it always has, and
one `stack_degraded` beside them. Without the pair there is no way to alert on "this application is not
whole" as distinct from "one container flapped", because alerting only ever consumes events and a route
matches on their kind. The cost is that a stack going down notifies twice where a route matches both kinds,
and a route narrowed to `stack_degraded` is the answer to that.

A stack the hub has never seen SHALL raise nothing whatever state it is in, except the one `stack_recovered`
below, for the reason a container the hub has never seen raises nothing: a host joining the fleet with old
stopped projects on it must not open an alert for each of them.

A stack the hub has not seen SHALL raise that one thing: `stack_recovered` when it reports `running` and a
`stack_degraded` alert is open for that host and project. A project brought down and up again — its
containers removed while running, then created anew — is gone for a report and then unseen, and without this
the alert its going opened would never close. The alert bookkeeping SHALL be read only then, for an unseen
stack that is `running`.

A stack that is no longer in the report SHALL be diffed the way a container that is no longer there is. One
that was `running` SHALL raise `stack_degraded`, its message saying the stack is gone. One that was `partial`
or `stopped` SHALL raise `stack_recovered`, its message saying it was removed — not because anything got
better, but because the alert it opened has nothing left to be about, which is what
removing a stopped stack would otherwise leave open for good. When the report says Docker itself is
unavailable, or the container lookup failed, no stack event SHALL be raised at all, exactly as no container
event is. One exception: a stack whose every container was a one-off, as the `hub` spec's ingest
requirement defines it, raises only the `container_removed` of each.

#### Scenario: A running stack loses a container
- **WHEN** a stack that was `running` has one container exit
- **THEN** `stack_degraded` (warning) is emitted with the stack's project name as Subject, naming the service
- **AND** `container_exited` is still emitted for that container

#### Scenario: A stack's only container finishes and stays
- **WHEN** the only container of a `running` stack exits with code 0 and stays in the report
- **THEN** `stack_degraded` is emitted, whatever its restart policy

#### Scenario: A degraded stack gets worse
- **WHEN** a stack already `partial` becomes `stopped`
- **THEN** no second notification is sent, since the alert opened by the first `stack_degraded` is still open

#### Scenario: A project is brought down and up again
- **WHEN** a `running` stack's containers are removed, and a later report carries the project `running` again
- **THEN** `stack_degraded` is raised when it goes and `stack_recovered` when it returns, resolving the alert

#### Scenario: A stopped stack's containers are pruned
- **WHEN** a stack that was `stopped` or `partial` is absent from the next report because its containers were
  removed
- **THEN** `stack_recovered` (info) is emitted saying it was removed, and the alert `stack_degraded` opened is
  resolved

#### Scenario: Docker becomes unavailable on a host with running stacks
- **WHEN** a report says Docker is unavailable on a host whose stacks were `running`
- **THEN** no `stack_degraded` is raised for them

#### Scenario: A host reports a stopped stack for the first time
- **WHEN** a host the hub has not seen before reports a stack whose containers are all stopped
- **THEN** no event is raised for it

### Requirement: Stacks are read through the API, MCP, the CLI and the dashboard

The API SHALL serve, registered in `internal/hub/api/table.go` like every other route:

| Method and path | Scope | Returns |
|---|---|---|
| `GET /api/hosts/{host}/stacks` | read | `[Stack]`, `[]` when the host has none |
| `GET /api/hosts/{host}/stacks/{stack}` | read | `Stack`; 404 for a project name that is not on that host |

and MCP SHALL serve two tools, each thin over the same `Service` method:

| Tool | Scope | Input |
|---|---|---|
| `list_stacks` | read | `host` |
| `get_stack` | read | `host`, `stack` |

`{stack}` is the compose project name, which is unique per host. A `{host}` or a stack in another organization SHALL
answer 404, never 403. The host page SHALL list a host's stacks with their state above its raw containers, and
`get_host` SHALL carry `stacks` beside `discovered_applications`, as SHALL the `machinator://hosts/{host}` resource,
which answers what `get_host` answers. `mach remote stacks HOST` SHALL print each stack's project, owner, state and
services, or `no stacks`; `--json` prints the body of `GET /api/hosts/{host}/stacks` unchanged.

#### Scenario: A host has no compose projects
- **WHEN** `GET /api/hosts/{host}/stacks` is called for a host with no compose-labeled containers
- **THEN** it answers `[]`, never `null`

#### Scenario: A stack name is not on that host
- **WHEN** `GET /api/hosts/{host}/stacks/{stack}` names a project that is not on that host
- **THEN** it answers 404
