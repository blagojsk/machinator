# unit-and-container-lifecycle Specification

## Purpose
Unit and container lifecycle is the other half of restart: starting, stopping, enabling and disabling a
systemd unit, and starting and stopping a Docker container. This capability defines what each verb runs on the
host, what a caller must hold to ask for it, what the hub records when it does, and what each one does and
deliberately does not do to whether the unit comes back at the next boot.

## Requirements

### Requirement: Six lifecycle verbs are six command kinds and nothing more

The system SHALL add exactly six constants to `model.CommandKind` — `start_unit`, `stop_unit`, `enable_unit`,
`disable_unit`, `start_container` and `stop_container` — and each SHALL run exactly what the `agent` spec's
own vocabulary table names for it and nothing else. No verb SHALL take an argument beyond the unit or
container it names, so there is still no path from a request to a command line.

Each unit verb's Target SHALL be the unit name and each container verb's Target the container's name or id,
validated by `model.ValidName` before anything runs and refused with a result whose `ok` is `false` when it
fails — rejected, never sanitised, exactly as `restart_unit` refuses one today.

#### Scenario: A lifecycle command names an invalid target
- **WHEN** a `stop_unit`, `enable_unit` or `stop_container` command names a target `model.ValidName` refuses
- **THEN** the agent answers with a result whose `ok` is `false`
- **AND** nothing runs on the host for that command

#### Scenario: A caller tries to pass anything beyond a name
- **WHEN** a request asks for a lifecycle verb
- **THEN** the only value that reaches the host is the unit or container name, and the verb itself is a
  constant in the agent's own code

### Requirement: A unit verb runs one systemctl argv and answers with its combined output

`start_unit`, `stop_unit`, `enable_unit` and `disable_unit` SHALL run `systemctl start|stop|enable|disable
<unit>` through `collect.Systemd` — the one place `systemctl` is reached — with the verb and the unit as
separate arguments to `exec.Command` and no shell in the path. The result's output SHALL be the tool's
combined stdout and stderr, exactly as a restart's is, and a verb systemd itself refused SHALL come back with
a nil error and `ok` false rather than as a transport failure.

Each SHALL run under the agent's ordinary 25-second bound; none of them is a kind that takes minutes.

#### Scenario: systemd refuses a stop
- **WHEN** `systemctl stop <unit>` is refused by systemd itself
- **THEN** the command produces one result whose `ok` is `false` and whose output is systemd's own combined
  stdout and stderr

#### Scenario: A host has no systemd at all
- **WHEN** a unit lifecycle command reaches a host where `systemctl` is not present
- **THEN** the agent answers with one result saying so, rather than failing to answer

### Requirement: A container verb is one Docker socket call, and an already-settled container is success

`start_container` SHALL call `POST /containers/<id-or-name>/start` and `stop_container` SHALL call
`POST /containers/<id-or-name>/stop?t=10`, both over `net/http` on the Docker socket through
`collect.Docker`, the only place Docker is spoken to. The `t=10` mirrors the restart call's own grace period,
so a container is asked to stop before it is killed.

Docker answers **204** when it acted and **304** when the container was already in the state that was asked
for. Both SHALL be success: `start_container` on a running container SHALL answer `ok` true with the output
`<name> is already running`, and `stop_container` on a stopped one `<name> is already stopped`. A verb that
changed nothing because there was nothing to change is not a failure, and a runbook step that reports one
would stop a plan for an outcome it asked for.

Output on 204 SHALL be `started <name>` or `stopped <name>`, the shape `restarted <name>` already takes.

#### Scenario: A container is already running when start_container arrives
- **WHEN** `start_container` is run against a container that is already running and Docker answers 304
- **THEN** the result's `ok` is `true` and its output is `<name> is already running`

#### Scenario: Docker refuses the call
- **WHEN** the Docker socket answers a status that is neither 204 nor 304
- **THEN** the command produces one result whose `ok` is `false` carrying what Docker said

### Requirement: Stopping a unit does not disable it, and disabling one does not stop it

`stop_unit` SHALL stop the unit that is running now and SHALL NOT touch whether it starts at the next boot: a
unit that is also enabled comes back when the host reboots, and an operator who wants it to stay down SHALL
call `disable_unit` as well. `disable_unit` SHALL remove the unit's start-at-boot links and SHALL NOT stop a
unit that is running now; an operator who wants it down now SHALL call `stop_unit` as well.

This is systemd's own division and the system SHALL NOT paper over it by having one verb do both: a caller
that asked to stop a unit and found it also disabled could not tell, afterwards, what the host had been
configured to do before. Two verbs, each doing one thing, are two events in the log saying which was asked
for.

Both facts SHALL be stated in each verb's own MCP tool description, since that description is what an AI
operator reads before choosing between them.

#### Scenario: A stopped unit is still enabled when the host reboots
- **WHEN** `stop_unit` stops a unit that is enabled, and the host later reboots
- **THEN** the unit starts again, because stopping it did not disable it

#### Scenario: A disabled unit keeps running
- **WHEN** `disable_unit` is run against a unit that is currently running
- **THEN** the unit keeps running, and only its start-at-boot links are removed

### Requirement: Every lifecycle verb needs the act scope and leaves an action event naming the actor

Each of the six SHALL be a `Service` method reached only through a door that has already checked the `act` scope
— the API's `act` door and the first line of the tool's own handler, exactly as `restart_unit` is — and SHALL
write one `action` event naming the actor once a result has come back, or once the hub queued the command and
no result arrived inside the command timeout (`ErrCommandTimeout`) or before the caller left, when the verb may have
run and the actor must still be named. A command that was never delivered (`ErrHostUnreachable`) changed nothing
on the host and SHALL write none. The check SHALL NOT move into `Service`: a runbook run carries out its steps
through these same methods as the person who approved it, who holds no scope at all. The event's
Subject SHALL be the unit or container the verb named and its Message SHALL name the verb, the target, the actor
and the outcome, in the shape the restart event already uses (`stop of nginx.service requested by <actor>: ok`,
`…: failed: <error>`, `…: no answer within <timeout>; the agent may still run it` for a command an agent took and
never answered, `…: withdrawn: no agent took it within <timeout>` for one no agent collected before the timeout,
`…: caller left before the answer; the agent may still run it` for one whose caller disconnected after an agent
took it, or `…: caller left before any agent took it: withdrawn`); a command no agent had taken is withdrawn from
the host's queue when the wait ends, so it never runs later.

A token without the `act` scope SHALL be refused by the API with 403 and the error
`forbidden: act scope required`, and over MCP with the tool error `forbidden: token lacks act scope`, checked
before any call to `Service`, so the refusal does not depend on whether the unit or the container exists.

Every one of the six SHALL be scoped by organization like every other act: a `{host}` in another organization
answers 404, never 403.

#### Scenario: A stop succeeds
- **WHEN** `stop_unit` completes against a host
- **THEN** one `action` event is written naming the actor, the unit as its Subject, and the outcome

#### Scenario: A command is delivered and never answered
- **WHEN** a lifecycle verb is delivered to a polling host and no result arrives inside the command timeout
- **THEN** the caller receives `ErrCommandTimeout`
- **AND** when an agent had taken it, one `action` event is written with the message `stop of <target> requested
  by <actor>: no answer within <timeout>; the agent may still run it`
- **AND** when no agent had, the command is withdrawn from the queue, a later poll gets nothing, and the message
  is `stop of <target> requested by <actor>: withdrawn: no agent took it within <timeout>`

#### Scenario: The caller leaves after the command was queued
- **WHEN** a lifecycle verb is queued for a polling host and the caller's context ends before the answer
- **THEN** the caller receives the context's error
- **AND** one `action` event is written with the message `stop of <target> requested by <actor>: caller left
  before the answer; the agent may still run it` when an agent had taken it, and `…: caller left before any agent
  took it: withdrawn` when none had and the command was withdrawn, even though the caller's context has ended

#### Scenario: A command is never delivered
- **WHEN** a lifecycle verb names a host that is not polling
- **THEN** the caller receives `ErrHostUnreachable` and no `action` event is written

#### Scenario: A read-only token asks for a lifecycle verb
- **WHEN** a token without the `act` scope calls any of the six routes or tools
- **THEN** it is refused — 403 from the API, `forbidden: token lacks act scope` from a tool — before
  `Service` is called at all

#### Scenario: The host belongs to another organization
- **WHEN** a lifecycle verb names a host in another organization
- **THEN** the answer is 404, so that host's existence is not disclosed

### Requirement: The agent refuses to stop or disable the unit it runs in, and to stop its own container

Stopping the agent's own unit, disabling it, or stopping the container it runs in would kill the agent before it
answered: the call would time out and no `action` event would name who asked. `internal/collect` therefore SHALL
refuse `stop_unit` and `disable_unit` of the unit the agent runs in, and `stop_container` of the container it runs
in, answering one result whose `ok` is `false` and whose `error` is `refused: the agent's own unit` or
`refused: the agent's own container`, before anything is run or called. The hub then writes the usual failed
`action` event, so the refusal names the actor. `start_unit`, `enable_unit` and `start_container` are not refused:
they cannot end the agent.

The agent's own unit SHALL be read from `/proc/self/cgroup`, the cgroup v2 line `0::/system.slice/<unit>`, and the
requested unit matches it with or without its `.service` suffix. The agent's own container SHALL be read from
`/proc/self/mountinfo`, the `/docker/containers/<64 hex characters>/` path of the mount of `/etc/hostname` or
`/etc/hosts`; the requested name or id prefix is resolved to a full id with Docker's own inspect call and refused
when it is that id. Under `network_mode: container:X` those mounts are X's, so the agent is X or a container joined
to X and cannot tell which: `stop_container` SHALL also be refused for every container whose
`HostConfig.NetworkMode` is `container:` followed by X's id, an id prefix of at least 12 characters, or X's name.
The stack verbs refuse on the same set (see `compose-stacks`). A line that shows no unit and no container means no
refusal. The check belongs to the local
agent alone: SSH mode runs its collectors against another machine and never refuses on the hub's own cgroup.

#### Scenario: The agent is asked to stop its own unit
- **WHEN** `stop_unit` or `disable_unit` names the unit the agent runs in
- **THEN** the result's `ok` is `false` and its `error` is `refused: the agent's own unit`
- **AND** `systemctl` is not run, and the hub writes a failed `action` event naming the actor

#### Scenario: The agent is asked to stop its own container
- **WHEN** `stop_container` names, by name, full id or id prefix, the container the agent runs in
- **THEN** the result's `ok` is `false` and its `error` is `refused: the agent's own container`
- **AND** Docker is not asked to stop anything

#### Scenario: The agent shares another container's network
- **WHEN** the mountinfo names container X, and `stop_container` names X or a container whose network mode is
  `container:` followed by X's name, id or id prefix
- **THEN** the result's `ok` is `false` and its `error` is `refused: the agent's own container`
- **AND** a container that joined some other container's network, or none, is stopped as any other is

#### Scenario: Another unit or container is stopped
- **WHEN** `stop_unit` or `stop_container` names a unit or container that is not the agent's own
- **THEN** it runs as any other lifecycle verb does

#### Scenario: SSH mode stops a unit that shares the hub's unit name
- **WHEN** `stop_unit` through SSH mode names a unit on the remote host that has the same name as the hub's own
- **THEN** it runs on the remote host and is not refused

### Requirement: The six routes and the six tools mirror the restart pair exactly

The API SHALL serve, registered in `internal/hub/api/table.go` like every other route and spelled nowhere
else:

| Method and path | Scope | Returns |
|---|---|---|
| `POST /api/hosts/{host}/units/{unit}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/enable` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/disable` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |

and MCP SHALL serve six tools, each thin over the same `Service` method its route calls:

| Tool | Scope | Input |
|---|---|---|
| `start_unit` | act | `host`, `unit` |
| `stop_unit` | act | `host`, `unit` |
| `enable_unit` | act | `host`, `unit` |
| `disable_unit` | act | `host`, `unit` |
| `start_container` | act | `host`, `container` |
| `stop_container` | act | `host`, `container` |

Each route SHALL answer the way the `api` spec already says a command endpoint answers: **200** with `ok`
false and `error` set when the tool itself failed on the host, **503** when the host is not polling, and
**504** when no result arrived inside the command timeout. Adding a tool SHALL be accompanied by the recount
the `mcp` spec's own tool total requires.

#### Scenario: A lifecycle route is called against an offline host
- **WHEN** any of the six routes is called for a host that is not reporting
- **THEN** the hub answers 503 inside the command timeout, never waiting past it

#### Scenario: A lifecycle verb fails on the host itself
- **WHEN** `systemctl enable` fails on the host
- **THEN** the endpoint answers 200 with `{"ok": false, "error": "..."}`, not an error status

### Requirement: A lifecycle verb changes state, and ingest is what says so

None of the six SHALL emit a unit or container state event of its own. A unit that goes to `failed` or a
container that leaves `running` because somebody stopped it SHALL be reported by the host's next report and
diffed into `unit_failed`, `container_exited` or their recoveries by ingest, exactly as every other state
change is. The `action` event records who asked; the state event records what the host then looked like, and
they are deliberately two different facts.

A container stopped on purpose therefore SHALL still raise `container_exited`, and its alert SHALL resolve
when it is started again or removed — the hub cannot tell a deliberate stop from a crash by looking at a
snapshot, and inferring one from a command that happened to precede it would make the event log lie whenever
the two were unrelated.

#### Scenario: A container is stopped on purpose
- **WHEN** `stop_container` stops a running container and the next report shows it stopped
- **THEN** ingest raises `container_exited` as it would for any other container leaving `running`
- **AND** the `action` event naming who stopped it is a separate row

#### Scenario: A stopped container is started again
- **WHEN** `start_container` starts it and the next report shows it running
- **THEN** ingest raises `container_recovered` and the open alert resolves
