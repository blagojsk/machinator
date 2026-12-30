# compose-stacks Specification

## Purpose
A stack is the set of containers on one host carrying the same `com.docker.compose.project` label: the unit a
person deployed, as opposed to the containers it happens to consist of. This capability defines how a stack is
grouped, what its state means, which of machinator's own records a stack is, how its three lifecycle verbs act
on it, and what a cleanup schedule does to one that has been stopped.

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
disappears from the host's stacks rather than reading `stopped` forever — see what a cleanup schedule does to
one, below.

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

Every compose project on a host is a stack, machinator's own deploys included, and `owner` SHALL say which
kind it is:

| Owner | What it is |
|---|---|
| `application` | the compose project name ends with an application id this organization deployed on that host — see the `deploys` spec for where that id lands in the name |
| `database` | it ends with a managed database id this organization runs there — see the `databases` spec |
| `discovered` | neither: a compose project some other tool or a person brought up |

A `discovered` stack SHALL be the same grouping a discovered application already is, and the two SHALL NOT be
two rows anywhere: `DiscoveredApplication`'s compose-sourced rows and a `discovered` stack are one grouping of
one set of containers, and a discovered application whose `Source` is `compose` SHALL carry the stack's state
as an added `state` key, absent from one that is not a stack.
A discovered application classified by a configured label key — the escape hatch in
`MACHINATOR_HUB_APP_LABELS` — SHALL NOT be a stack at all: it has no compose project, so there is nothing for
a stack verb to act on and no project name to name it by, and its state and its verbs SHALL be absent rather
than invented.

An `application` or `database` stack SHALL be excluded from discovered applications exactly as it is today,
and the projects page (`/projects`), which lists applications and databases, SHALL stay where it is read as
machinator's own. Listing a host's
stacks SHALL return all three owners, since the question a host's stack list answers is what compose projects
are on this machine.

#### Scenario: A compose project carries an application id this organization deployed
- **WHEN** a stack's project name ends with an application id deployed on that host
- **THEN** its owner is `application`
- **AND** it is still excluded from discovered applications, as it is today

#### Scenario: A discovered application and a stack describe the same containers
- **WHEN** a host has a compose project no machinator record owns
- **THEN** it is one grouping: a discovered application whose `Source` is `compose`, carrying the stack's state
- **AND** it is not listed once as a discovered application and again as a separate stack

#### Scenario: A discovered application came from a configured label key
- **WHEN** a discovered application was classified by a key from `MACHINATOR_HUB_APP_LABELS` rather than by
  the compose project label
- **THEN** it is not a stack, carries no stack state, and no stack verb acts on it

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
better, but because the alert it opened has nothing left to be about, which is what a cleanup schedule's
prune of a stopped stack would otherwise leave open for good. When the report says Docker itself is
unavailable, or the container lookup failed, no stack event SHALL be raised at all, exactly as no container
event is. Two exceptions: a stack whose every container was a one-off, as the `hub` spec's ingest
requirement defines it, which raises only the `container_removed` of each, and a stack the hub itself removed on
purpose, a destroyed database's or a removed preview's, raises neither event (the `databases` requirement "A managed
stack removed on purpose leaves no alert open" and the `preview-deployments` requirement "Removing a preview brings its
stack down on the host before its records go").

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

### Requirement: Three stack verbs act on every container of a project, and their order is not a dependency order

`start_stack`, `stop_stack` and `restart_stack` SHALL be `model.CommandKind` constants whose Target is the
compose project name, validated by `model.ValidName` before anything runs — a compose project name is lower
case letters, digits, `-` and `_`, which `ValidName` already accepts — and refused with a result whose `ok` is
`false` when it fails. A name it refuses SHALL be refused before anything is queued: 400 `invalid name` from
the API, the tool error `invalid name` from MCP.

The agent SHALL find the project's containers itself: it SHALL list containers over the Docker socket as it
already does and select the ones whose `com.docker.compose.project` label equals the Target **in Go**. It
SHALL NOT build a Docker `filters` query value out of the Target; the selection is a string comparison in this
process, and nothing a caller supplied is ever spliced into a request line.

Each selected container SHALL be started, stopped or restarted with the same one call
`start_container`, `stop_container` and `restart_container` make — `POST /containers/{id}/start`,
`POST /containers/{id}/stop?t=10`, `POST /containers/{id}/restart?t=10` — at most **4 at a time**, the bound
`collect.Docker` already samples containers under. The whole command SHALL stay inside the agent's ordinary
25-second bound: the calls SHALL run under a deadline of **20 seconds**, so that the result is written and
posted before the bound cuts it off, and a stack too large to finish inside it SHALL come back as one result
naming which containers it reached, which gave no answer and which it never reached, with `ok` false. One
result, a failure included, is
what every command owes.

The result's output SHALL be one line per container of the project, sorted by container name: `started
<name>`, `stopped <name>` or `restarted <name>` for one the verb took, `<name> is already running` or `<name>
is already stopped` for one Docker answered 304 for, `<name>: <Docker's error>` for one that failed, `no answer:
<name>` for one whose call had been sent when the deadline fell and had not returned — it may have taken
effect — and `not reached: <name>` for one whose call was never sent. `ok` SHALL be true only when no line is a
failure, a `no answer` or a `not reached`. A project with no container on the host SHALL answer `ok` false with
the error `no containers in stack <project>`.

The selection SHALL read the labels `GET /containers/json?all=1` answers, before the sanitisation the report
applies to them: the verb means every container of the project, and a container with more labels than a
report carries is still one of them.

`stop_stack` and `restart_stack` SHALL be refused whole, with nothing stopped, when one of the selected
containers may be the container the agent itself runs in — the check `stop_container` already makes, from the
same `/proc/self/mountinfo` path — with the error `refused: the agent's own stack`. Under `network_mode: container:X`
the mountinfo names X, not the agent, so the containers that may be the agent's are X and every container whose
`HostConfig.NetworkMode` is `container:` followed by X's id, an id prefix of at least 12 characters, or X's name; the
projects of all of them are refused, from the same list call. Stopping it would kill the
agent before it answered, part-way through the project. `start_stack` SHALL NOT be checked, and SSH mode,
which runs no agent on the host, SHALL refuse nothing.

**A `depends_on` order SHALL NOT be honoured, and this is a decision rather than an omission.** Compose is not
on the path — CLAUDE.md has Docker spoken to over its socket and no compose binary shelled out to — so the
only ordering available is the `com.docker.compose.depends_on` label, and it is not good enough to depend on:
it is written by some versions of Compose and not others, so an order honoured on one host and not its
neighbour is worse than an order honoured nowhere; and its value encodes conditions such as waiting for a
dependency to become healthy, which is a wait of unknown length inside a command bounded at 25 seconds. What
makes this acceptable is that a service worth depending on is one the depending service retries: a container
that comes up before its database restarts under its own restart policy, and the stack converges within a
report cycle or two. An operator who needs a strict order SHALL start the containers one at a time, which is
what a written-down plan of per-container steps is for.

`stop_stack` SHALL NOT remove anything: no container is deleted, no volume is touched, no network is torn
down. Bringing a stack down and taking it away are different acts and only the first of them is here.

#### Scenario: A stack verb selects its containers
- **WHEN** `stop_stack` runs with a project name as its Target
- **THEN** the agent selects the containers carrying that `com.docker.compose.project` value by comparing
  strings in Go
- **AND** no part of the Target reaches Docker as a filter or query value

#### Scenario: A stack is too large to finish inside the command bound
- **WHEN** a stack verb has not finished with every container when the agent's bound elapses
- **THEN** it returns one result whose `ok` is `false`, naming which containers it reached, which gave no
  answer and which it never reached

#### Scenario: A stack's project name carries an underscore
- **WHEN** `stop_stack` names the compose project `my_app`
- **THEN** it is carried out, since `model.ValidName` accepts an underscore

#### Scenario: The agent runs in a container of the stack
- **WHEN** `stop_stack` or `restart_stack` names the compose project the agent's own container belongs to
- **THEN** the result is `ok` false with `refused: the agent's own stack`, and no container was stopped

#### Scenario: The agent shares another container's network
- **WHEN** the mountinfo names container X, and `stop_stack` or `restart_stack` names the compose project of X or
  of a container whose network mode is `container:` followed by X's name, id or id prefix
- **THEN** the result is `ok` false with `refused: the agent's own stack`, and no container was stopped

#### Scenario: A stack is stopped
- **WHEN** `stop_stack` completes
- **THEN** every container of the project is stopped and none of them, nor any volume or network, is removed

### Requirement: Every stack verb needs the act scope and leaves an action event naming the actor

Each of the three SHALL check the `act` scope before it queues anything and SHALL write one `action` event
naming the actor, Subject the stack's project name and Message `<verb> of stack <project> requested by
<actor>: <outcome>`, the verb `start`, `stop` or `restart`. The event SHALL be written when every other acting
kind's is — see the `hub` spec: once a result has come back, `ok` or `failed: <error>`; for a command the hub
delivered that an agent took and that got no answer inside the timeout, `no answer within <timeout>; the agent
may still run it`; for one no agent took, which the hub withdraws from the queue, `withdrawn: no agent took it
within <timeout>`; and for one whose caller left first, `caller left before the answer; the agent may still run it`
or `caller left before any agent took it: withdrawn`. A command that never reached the host SHALL write none.

A token without `act` SHALL be refused with 403 from the API and with the tool error `forbidden: token lacks
act scope` from MCP, before `Service` is called.

A stack verb SHALL be allowed on any stack on the host, `application` and `database` owners included: the
containers are the same containers, and refusing would leave an operator with a way to bring an application up
and no way to bring it down. A stopped `application` stack SHALL come back up at its next deploy, which is not
an accident but what a deploy does, and this SHALL be said in the tools' own descriptions.

A `{host}` or a stack in another organization SHALL answer 404, never 403.

#### Scenario: A stack owned by a machinator application is stopped
- **WHEN** `stop_stack` is called for a stack whose owner is `application`
- **THEN** it is carried out, and an `action` event names the actor
- **AND** the next deploy of that application brings it back up

#### Scenario: A read-only token calls a stack verb
- **WHEN** a token without the `act` scope calls `start_stack`, `stop_stack` or `restart_stack`
- **THEN** it is refused before `Service` is called, whether or not the stack exists

### Requirement: A cleanup schedule can take a stopped stack away, and that is said rather than discovered

`docker_prune`'s `containers` kind is `POST /containers/prune`, which removes **every** stopped container on
the host, and its `volumes` kind removes every volume no container uses. A stopped stack's containers are
stopped containers: a cleanup schedule that runs `containers` — or a `docker_prune` with a Target of `all`,
which runs images, containers, volumes and build cache in that order — SHALL remove them, and the stack then
disappears from the host's stacks rather than reading `stopped`. In one `all` run the volumes prune follows
the containers prune, so the named volumes that were attached to those containers have become unused by the
time it runs and go too.

Nothing SHALL be excluded from a prune to protect a stopped stack: the prune endpoints take no per-project
filter, and a machinator-shaped filter on them would be a different command kind with a different meaning.
What this capability owes instead is that `stop_stack` says so — its tool description and the API's own
summary SHALL name this — so that stopping a stack on a host with a cleanup schedule is a decision rather than
a surprise.

`mach remote stacks HOST` and the host page SHALL show a host's cleanup schedules beside its stacks for the
same reason: the command prints the stacks — project, owner, state, services — and then the host's cleanup
schedules, or `no cleanup schedules`; `--json` prints `GET /api/hosts/{host}/stacks`'s body unchanged.

#### Scenario: A cleanup schedule runs while a stack is stopped
- **WHEN** a host's cleanup schedule runs `docker_prune` with the `containers` kind and a stack is stopped
- **THEN** that stack's containers are removed and the stack is absent from the next report's stacks

#### Scenario: An all prune follows a stop
- **WHEN** `docker_prune` runs with a Target of `all` on a host with a stopped stack
- **THEN** the containers prune removes its containers and the volumes prune that follows removes the volumes
  they held, since nothing uses them any more

#### Scenario: An operator stops a stack on a host that prunes
- **WHEN** `stop_stack` is offered for a host that has a cleanup schedule
- **THEN** what a prune would do to a stopped stack is stated in the verb's own description

### Requirement: Stacks are read and acted on through the API, MCP and the dashboard

The API SHALL serve, registered in `internal/hub/api/table.go` like every other route:

| Method and path | Scope | Returns |
|---|---|---|
| `GET /api/hosts/{host}/stacks` | read | `[Stack]`, `[]` when the host has none |
| `GET /api/hosts/{host}/stacks/{stack}` | read | `Stack`; 404 for a project name that is not on that host |
| `POST /api/hosts/{host}/stacks/{stack}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/stacks/{stack}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/stacks/{stack}/restart` | act | `{"ok": true, "output": "...", "error": ""}` |

and MCP SHALL serve five tools, each thin over the same `Service` method:

| Tool | Scope | Input |
|---|---|---|
| `list_stacks` | read | `host` |
| `get_stack` | read | `host`, `stack` |
| `start_stack` | act | `host`, `stack` |
| `stop_stack` | act | `host`, `stack` |
| `restart_stack` | act | `host`, `stack` |

`{stack}` is the compose project name, which is unique per host. The three act routes SHALL answer the way
every command endpoint already does: 200 with `ok` false when the verb failed on the host, 503 when the host
is not polling, 504 when no result arrived in time; and 404 for a project that is not on that host, checked
against the stored snapshot before anything is queued. The host page SHALL list a host's stacks with their
state above its raw containers, and `get_host` SHALL carry `stacks` beside `discovered_applications`, as SHALL
the `machinator://hosts/{host}` resource, which answers what `get_host` answers. The dashboard SHALL read
stacks and offer no verb, as it offers none for a unit or a container.

Each route SHALL have exactly one tool and each tool one route, with the same scope, so the parity test the
`mcp` spec requires passes with five new rows and no new exception. The three act tools SHALL answer with the
command's result, as `restart_container` does: they are not tools that answer before the work is done, and
they SHALL send no progress notification, with or without a progress token. Adding the five tools SHALL be
accompanied by the recount the `mcp` spec's tool total requires: 134 becomes 139.

#### Scenario: A host has no compose projects
- **WHEN** `GET /api/hosts/{host}/stacks` is called for a host with no compose-labeled containers
- **THEN** it answers `[]`, never `null`

#### Scenario: A stack name is not on that host
- **WHEN** `GET /api/hosts/{host}/stacks/{stack}` names a project that is not on that host
- **THEN** it answers 404

#### Scenario: A stack verb names a project that is not on that host
- **WHEN** `POST /api/hosts/{host}/stacks/{stack}/stop` names a project the host's snapshot does not hold
- **THEN** it answers 404, no command is queued and no `action` event is written
