## ADDED Requirements

### Requirement: Each log kind runs exactly what it names

The agent SHALL run four command kinds and SHALL run exactly what each names:

| Kind | What runs |
|---|---|
| `unit_logs` | `journalctl -u <unit> [--since <value>] -n <lines> --no-pager -o short-iso`, then `match` filters in Go |
| `container_logs` | `GET /containers/<id-or-name>/logs?stdout=1&stderr=1&tail=<lines>[&since=<unix-seconds>]`, de-multiplexed, then `match` filters in Go |
| `stream_unit_logs` | the same `journalctl` line with `-f`, each line written to the command's stream as it arrives |
| `stream_container_logs` | the same Docker logs call with `follow=1`, de-multiplexed and written to the command's stream as it arrives |

#### Scenario: A unit's log is read
- **WHEN** the agent receives `unit_logs` for `nginx.service` with 100 lines
- **THEN** it runs `journalctl -u nginx.service -n 100 --no-pager -o short-iso` and posts its output as the one result

### Requirement: A log read is bounded at 25 seconds and a follow at an hour

The agent SHALL bound `unit_logs` and `container_logs` at 25 seconds and the two `stream_*` kinds at one hour, and
SHALL answer a log read that runs out of time with a result whose `ok` is `false`. The hour is a backstop: a follow
ends when the hub ends its stream, and the bound is for a hub that went away without saying so. How long the hub waits
for a result is stated in the `hub` spec.

#### Scenario: A log read does not finish
- **WHEN** a `unit_logs` command has run for 25 seconds without finishing
- **THEN** the agent gives up and posts a result whose `ok` is `false`

### Requirement: An update an earlier release began is confirmed or undone

An earlier release that its hub updated to this one left the binary it replaced as `machinator.prev` beside the running
binary, and a marker file `update.pending` in the same directory naming the version it moved on from. On a start that
finds the marker, the agent SHALL have two minutes to report successfully once; if it does, the marker is removed, and
the new `HostInfo.AgentVersion` on that report is what turns into `agent_updated` on the hub (see the `hub` spec). If it
does not, the agent SHALL restore `machinator.prev`, remove the marker, and exit — restarted again by systemd, this
time into the binary that was running before the update.

#### Scenario: The updated binary reports successfully within two minutes
- **WHEN** the agent starts with the marker beside it and reports successfully within two minutes
- **THEN** the `update.pending` marker is removed
- **AND** that report shows the new `HostInfo.AgentVersion`

#### Scenario: The updated binary fails to report within two minutes
- **WHEN** the agent starts with the marker beside it and does not report successfully within two minutes
- **THEN** the agent restores `machinator.prev`, removes the marker, and exits
- **AND** systemd restarts it again into the binary that was running before the update

## MODIFIED Requirements

### Requirement: The agent posts its report and receives queued commands in the response

The agent SHALL send `POST /api/agent/report` with the `model.Report`. The hub's response SHALL carry any
commands queued for that host since the agent's last contact.

#### Scenario: Commands were queued since the agent's last contact
- **WHEN** the hub has commands queued for a host since that host's last contact
- **THEN** the response to that host's `POST /api/agent/report` carries them

### Requirement: Every command produces exactly one result, and an invalid target is refused before it runs

Every command SHALL post exactly one `model.CommandResult` to `POST /api/agent/results`, a failure included. A
target that fails `model.ValidName` SHALL be refused with a result whose `ok` is `false` before anything runs.

#### Scenario: A command's target fails validation
- **WHEN** a queued command's target fails `model.ValidName`
- **THEN** the agent refuses it with a result whose `ok` is `false`
- **AND** nothing runs on the host for that command

### Requirement: A streaming command writes its output to a stream over an outbound-only connection

A command whose output arrives over time rather than at the end SHALL write it to a stream, and the agent SHALL
stay outbound-only to do it: it SHALL open `POST /api/agent/streams/{id}` with its host token and a chunked
request body, and write each line into that body as it arrives. `Command.StreamID` SHALL name the stream; the
two `stream_*` kinds SHALL always carry one. The stream SHALL end from either end — the agent closing the body
when the follow is over, or the hub answering the request with `Connection: close` so the agent's next write
fails and the tail producing it stops. A follow with nothing to say SHALL write nothing every 5 seconds, which
the hub answers exactly as it answers a line. Either way the command SHALL post the one result it owes: how many
bytes it sent, and what ended it.

#### Scenario: A quiet unit's tail outlives nothing
- **WHEN** a followed unit produces no output for an extended period
- **THEN** the agent writes nothing every 5 seconds rather than closing the stream
- **AND** the hub answers that heartbeat exactly as it answers a line

### Requirement: A streaming command runs beside the queue, not in it, and a host caps concurrent streams

Every other command SHALL run one at a time in arrival order; a tail SHALL NOT, because it lasts for as
long as somebody is watching, and holding the queue for that would keep every other log read on the host waiting
until the last browser tab closed. A host SHALL carry at most 4
streaming commands at once — an agent and an SSH connection alike — and SHALL refuse the fifth with a result
saying so, rather than leaving a caller watching a stream nothing will ever write to.

#### Scenario: A fifth stream is requested on a host already streaming four
- **WHEN** a host already has 4 streaming commands running
- **THEN** the agent refuses a fifth streaming command with a result saying so

### Requirement: The agent runs no command but the log kinds

The agent SHALL answer every command kind other than `unit_logs`, `container_logs`, `stream_unit_logs` and
`stream_container_logs` with exactly one result whose error is `refused: this agent is monitor-only`, and SHALL run
nothing for it. The refusal SHALL apply on the queued path and on the streaming path alike, and in SSH mode, where the
hub runs the agent's own code. A kind the agent has never heard of SHALL get the same answer. No setting SHALL change
it: what earlier releases read for acting is accepted and ignored (see the `configuration` spec). The error text SHALL
NOT change, since a hub of an earlier release reads it to tell this refusal from a failure.

When it starts, the agent SHALL reopen no relay tunnel an earlier release left recorded. It SHALL still confirm or undo
an update that an earlier release carried out, as "An update an earlier release began is confirmed or undone" says.

#### Scenario: A restart reaches a monitor-only agent
- **WHEN** an agent receives `restart_unit`, whatever its settings
- **THEN** it runs nothing and posts one result with the error `refused: this agent is monitor-only`

#### Scenario: A unit an earlier release could restart
- **WHEN** an agent with `MACHINATOR_AGENT_ACT_UNITS=shop.service` receives `restart_unit` for `shop.service`
- **THEN** it runs nothing and posts one result with the same error

#### Scenario: A container restart reaches a monitor-only agent that reads Docker
- **WHEN** an agent receives `restart_container`
- **THEN** it sends nothing to Docker and posts one result with the same error

#### Scenario: A terminal is asked of a monitor-only agent
- **WHEN** an agent receives `open_terminal`
- **THEN** no terminal is opened and one result with the same error is posted

#### Scenario: A relay tunnel was recorded
- **WHEN** an agent starts on a host where an earlier release recorded a relay tunnel
- **THEN** it opens no connection but the one to its hub

#### Scenario: An older agent was told to update to this release
- **WHEN** the agent starts, finds `update.pending` and reports successfully within two minutes
- **THEN** the marker is removed

## REMOVED Requirements

### Requirement: The agent executes a fixed vocabulary of command kinds

**Reason**: an agent only monitors, and the code of every other kind is gone.

**Migration**: "Each log kind runs exactly what it names" keeps the four log kinds; any other is refused as "The agent
runs no command but the log kinds" says.

### Requirement: A terminal is a stream with a way back

**Reason**: machinator opens no terminal; `open_terminal` is refused like every kind but the log kinds.

**Migration**: none. A shell on a host is the operator's own SSH.

### Requirement: Long-running command kinds are bounded by longer timeouts than the default

**Reason**: an agent only monitors, and the code of every other kind is gone.

**Migration**: "A log read is bounded at 25 seconds and a follow at an hour" takes its place.

### Requirement: Self-update downloads, verifies and swaps in its own binary, then confirms itself after restart

**Reason**: an agent replaces its own binary no more; `self_update` is refused.

**Migration**: update an agent with `deploy/install.sh agent`. "An update an earlier release began is confirmed or
undone" keeps what happens at the first start after one.
