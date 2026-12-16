## MODIFIED Requirements

### Requirement: Systemd unit collection lists every unit and maps it to the report

`collect.Systemd` SHALL run `systemctl list-units --type=service --all --plain --no-legend --no-pager
--output=json` and map each unit onto the report. When `MACHINATOR_AGENT_UNITS` is set, the report SHALL carry only
the service units whose name matches one of its comma-separated `path.Match` globs, plus the service of every timer
in `MACHINATOR_AGENT_TIMERS`; when it is empty, every service unit SHALL be reported. Each reported service unit
SHALL also carry `restarts_since` (see "The agent reports restarts since its last accepted report"), and the report
SHALL carry one row per timer in `MACHINATOR_AGENT_TIMERS` (see "The agent reports each listed timer as a unit row
whose state it computes").

#### Scenario: systemctl is present
- **WHEN** `systemctl` is present on the host and `MACHINATOR_AGENT_UNITS` is empty
- **THEN** `collect.Systemd` lists every service unit and maps each one onto the report

#### Scenario: An allowlist is set
- **WHEN** `MACHINATOR_AGENT_UNITS` is `app-*.service` and the host runs `app-api.service` and `fwupd.service`
- **THEN** the report carries `app-api.service` and not `fwupd.service`
- **AND** a `unit_logs` or `stream_unit_logs` command for `fwupd.service` is answered with the error
  `unit not in this agent's allowlist`

### Requirement: Docker container collection is bounded and skips failures rather than failing the report

`collect.Docker` SHALL call `GET /containers/json?all=1` on the Docker socket over `net/http`, then, for every
running container, `GET /containers/{id}/stats?stream=false&one-shot=true` and `GET /containers/{id}/json` to fill
`Report.ContainerSamples`. At most 4 containers SHALL be sampled at a time, each call SHALL be bounded to 5 s,
and a failed call SHALL be skipped and logged at Debug rather than failing the report. When the container list itself
cannot be read, the agent SHALL send its report with `Docker` `true`, no containers and `containers_failed` `true`,
which the hub reads as "no word on containers" (see the `hub` spec).

#### Scenario: One container's stats call fails
- **WHEN** the stats call for one running container fails or times out
- **THEN** that container is skipped and logged at Debug
- **AND** the rest of the report still succeeds

## ADDED Requirements

### Requirement: The agent reports restarts since its last accepted report

The agent SHALL read `NRestarts` for every service unit it reports (`systemctl show -p Id,NRestarts <units…>`) and
Docker's `RestartCount` for every container it samples, and SHALL keep in memory the last value of each that a report
the hub accepted carried. Each report SHALL set `restarts_since` on `model.Unit` and on `model.ContainerSample` to the
rise since that baseline. The baseline SHALL move only when the hub accepts the report. The first sight of a unit or
container, and a value lower than the baseline, SHALL set a new baseline and report `restarts_since` 0. The field is
`restarts_since` in JSON and is omitted when 0. When the `NRestarts` read fails, the agent SHALL
leave every unit baseline where it is, report no `restarts_since` for units, and set `restarts_unknown` `true` (omitted
otherwise), which the hub reads as "no word on unit restarts".

#### Scenario: A unit crashes and systemd restarts it between two reports
- **WHEN** a reported unit's `NRestarts` was 4 in the last accepted report and is 5 now
- **THEN** the report carries that unit with `restarts_since` 1

#### Scenario: A report fails to post
- **WHEN** a report carrying `restarts_since` 1 for a unit fails to post, and the unit does not restart again
- **THEN** the next report still carries `restarts_since` 1 for it

#### Scenario: A container is redeployed
- **WHEN** a container's `RestartCount` was 3 in the last accepted report and the container with that name now
  reports 0
- **THEN** the report carries `restarts_since` 0 for it and 0 becomes its baseline

### Requirement: The agent reports each listed timer as a unit row whose state it computes

`MACHINATOR_AGENT_TIMERS` SHALL be comma-separated `name.timer=maxage` pairs, where `maxage` is a Go duration or a
whole number of days written `<n>d`, and a name without `=maxage` means `26h`. For the listed timers the agent SHALL
run `systemctl show --timestamp=unix -p Id,Description,LoadState,ActiveState,LastTriggerUSec,ActiveEnterTimestamp,Unit`
and, for their services, `systemctl show --timestamp=unix -p Id,ActiveState,InactiveExitTimestamp`, and SHALL report
each timer as one `model.Unit` named after the timer, with these states, the first condition that holds deciding:

| Condition | `active_state` | `sub_state` |
|---|---|---|
| the timer's `LoadState` is not `loaded` | `failed` | `not-found` |
| the timer's `ActiveState` is not `active` | `failed` | `disabled` |
| its service is `activating` and its `InactiveExitTimestamp` is more than `maxage` ago | `failed` | `overrun` |
| `LastTriggerUSec`, or `ActiveEnterTimestamp` when it never triggered, is more than `maxage` ago | `failed` | `missed` |
| otherwise | `active` | `waiting` |

A `.timer` row's `sub_state` SHALL be one of these five words, the agent's own and not systemd's. When the `show` call
fails, such as on a systemd older than 248 that lacks `--timestamp=unix`, the agent SHALL log a warning and report the
timer rows it last computed, never `missed`. Once a timer lookup has worked, a failed `show` call is no error of
`Units`: the plain service units are reported as usual, and the report SHALL name in `units_unknown` (omitted when
empty) every listed timer and its service, so that the hub carries those rows, and no others, forward (see the `hub`
spec). While no lookup has worked since the agent started, the first 3 consecutive failed calls SHALL be an error of
`Units`, so the report carries `units_failed` and the hub leaves the unit snapshot alone; from the 4th on `Units`
takes the path above, with no timer rows to report. When the unit list itself cannot be read, the agent SHALL send its
report with `units_failed` `true`, which the hub reads as "no word on units": it SHALL leave the unit snapshot and the
open unit alerts as they are.

#### Scenario: A nightly backup did not run
- **WHEN** `shop-backup.timer=26h` is listed, the timer is active, and it last triggered 27 hours ago
- **THEN** the report carries `shop-backup.timer` with `active_state` `failed` and `sub_state` `missed`

#### Scenario: A listed timer is switched off
- **WHEN** a listed timer's `ActiveState` is `inactive`
- **THEN** its row is `failed` with `sub_state` `disabled`

#### Scenario: A timer's run fails
- **WHEN** a listed timer's service ends in `failed`
- **THEN** the report carries that service as a unit in `failed`, whatever `MACHINATOR_AGENT_UNITS` says
- **AND** the timer's own row stays `active` with `sub_state` `waiting`

### Requirement: A monitor-only agent runs no command but the log kinds

When `MACHINATOR_AGENT_MONITOR_ONLY` is `true`, the agent SHALL answer every command kind other than `unit_logs`,
`container_logs`, `stream_unit_logs` and `stream_container_logs` with exactly one result whose error is
`refused: this agent is monitor-only`, and SHALL run nothing for it. The refusal SHALL apply on the queued path and
on the streaming path alike, so `open_terminal` and `self_update` are refused.

#### Scenario: A restart reaches a monitor-only agent
- **WHEN** a monitor-only agent receives `restart_unit`
- **THEN** it runs nothing and posts one result with the error `refused: this agent is monitor-only`

#### Scenario: A terminal is asked of a monitor-only agent
- **WHEN** a monitor-only agent receives `open_terminal`
- **THEN** no terminal is opened and one result with the same error is posted

### Requirement: install.sh agent takes its paths, its lists, the monitor-only switch and a token on standard input

`deploy/install.sh agent` SHALL accept `--bin-dir DIR` (default `/usr/local/bin`), `--config-dir DIR` (default
`/etc/machinator`), `--units LIST`, `--timers LIST` and `--monitor-only`, and SHALL write the unit with
`ExecStart=<bin-dir>/machinator agent`, `EnvironmentFile=<config-dir>/agent.env`, and a `ReadWritePaths` that leaves
out the bin directory when `--monitor-only` is given. It SHALL write `MACHINATOR_AGENT_UNITS`,
`MACHINATOR_AGENT_TIMERS` and `MACHINATOR_AGENT_MONITOR_ONLY=true` into `agent.env`, refusing a value that holds
whitespace, a quote, a backslash or `$`. `--token -` SHALL read the token from the first line of standard input.

#### Scenario: A monitor-only install beside a hub
- **WHEN** `install.sh agent --hub URL --token - --bin-dir /opt/machinator-agent --config-dir /etc/machinator-agent
  --monitor-only` runs with the token on standard input
- **THEN** `/usr/local/bin/machinator` and `/etc/machinator` are left untouched
- **AND** the token appears in `/etc/machinator-agent/agent.env` and on no command line
