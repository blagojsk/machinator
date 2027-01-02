## MODIFIED Requirements

### Requirement: Discovered applications and stacks get the same health; a check binds only to an application

A discovered application and a stack SHALL carry `health` derived by the same function over their own
containers, with no bound checks: a check is bound to a row in `applications`, and a discovered application or
a stack has no such row to be bound to. No row can be added there any more, so a check can be bound only to an
application an earlier release stored.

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
`…/applications/{app}`, `GET /api/applications`, the `list_applications` and `get_application` tools,
`GET /api/hosts/{host}/discovered`, the `list_discovered_applications` tool, `get_host`'s
`discovered_applications` and with it the `machinator://hosts/{host}` resource, and the projects page
(`/projects`) and the host page on the dashboard SHALL each carry it. Every one of these is an added key on a
shape that already exists. It is derived, never stored.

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
