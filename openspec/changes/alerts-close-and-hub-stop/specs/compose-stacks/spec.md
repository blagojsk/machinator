## MODIFIED Requirements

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
