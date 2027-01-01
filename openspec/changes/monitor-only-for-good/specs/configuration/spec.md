## MODIFIED Requirements

### Requirement: Fleet-monitoring variables for the agent and the hub

The agent and the hub SHALL read these variables, each with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_UNITS` | `--units` | empty | comma-separated `path.Match` globs; when set, only matching service units are reported |
| `MACHINATOR_AGENT_TIMERS` | `--timers` | empty | comma-separated `name.timer=maxage` pairs; each listed timer is reported as a unit row |
| `MACHINATOR_AGENT_MONITOR_ONLY` | `--monitor-only` | none | accepted and ignored, whatever its value: every agent refuses every command kind but the four log kinds |
| `MACHINATOR_AGENT_ACT_UNITS` | `--act-units` | none | accepted and ignored, whatever its value |
| `MACHINATOR_HUB_RESTART_QUIET` | `--restart-quiet` | `1h` | how long a unit or container must go without a restart before its restart alert resolves |

An invalid glob, an invalid `maxage`, or a timer name that does not end in `.timer` SHALL refuse to start the agent,
naming the value.

An ignored variable or flag that asks for acting, `MACHINATOR_AGENT_MONITOR_ONLY` set to anything but true or empty or
`MACHINATOR_AGENT_ACT_UNITS` set to anything but empty, SHALL be logged once as a warning at start that names it, and
SHALL NOT keep the agent from starting.

In `MACHINATOR_AGENT_UNITS` and `MACHINATOR_HUB_APP_UNITS`, a unit whose name systemd prints with an escaped byte SHALL
match when its name is given as printed, as in `dev-a\x2db.service`, and with the backslash doubled.

#### Scenario: A unit name with an escaped byte
- **WHEN** the agent starts with `MACHINATOR_AGENT_UNITS=dev-a\x2db.service`
- **THEN** it reports the unit `dev-a\x2db.service`

#### Scenario: A bad timer entry
- **WHEN** the agent starts with `MACHINATOR_AGENT_TIMERS=shop-backup=26h`
- **THEN** it exits with a usage error naming `shop-backup`

#### Scenario: An agent configured to act starts
- **WHEN** the agent starts with `MACHINATOR_AGENT_MONITOR_ONLY=false` or `maybe`, or with
  `MACHINATOR_AGENT_ACT_UNITS=shop*.service`
- **THEN** it starts, logs one warning naming the variable, and refuses every command but the log kinds

### Requirement: The agent reads whether its Docker socket must be the read-only proxy

The agent SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_DOCKER_READ_ONLY` | `--docker-read-only` | `false` | the socket `MACHINATOR_AGENT_DOCKER` names is used only when it answers as `machinator docker-proxy` |

When it is `true`, the agent SHALL count Docker as available only when `GET /_ping` on that socket answers `200` with
the header `Machinator-Docker-Proxy: read-only`. The rule SHALL be kept inside `collect.Docker`, in the one function
every request passes through, and not by its callers: before any request other than the ping it SHALL have seen that
header on a ping of the socket, pinging first when it has not, and a ping without the header SHALL clear what it had
seen. While the header is missing, the agent SHALL send that socket no request but the ping, whichever method of the
collector is called, the two log kinds among them, SHALL report `docker` as `false` and no container, SHALL answer
`container_logs` and `stream_container_logs` with a result whose error is `docker not available`, as a host with no
Docker does, and SHALL log one warning naming the socket each time the state changes. So an agent pointed at Docker's
own socket by mistake reads nothing from it. `deploy/agent.env.example` SHALL carry the variable, commented out.

#### Scenario: The agent is pointed at Docker's own socket
- **WHEN** an agent with `MACHINATOR_AGENT_DOCKER_READ_ONLY=true` has `MACHINATOR_AGENT_DOCKER=/var/run/docker.sock`,
  whose ping answers `200` without the header
- **THEN** the agent sends that socket nothing but the ping, and its report carries `docker` `false` and no container

#### Scenario: The agent reads through the proxy
- **WHEN** the same agent has `MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock` and the proxy is running
- **THEN** its report carries the host's containers, their samples and their health

#### Scenario: The switch without monitor-only
- **WHEN** the agent starts with `MACHINATOR_AGENT_DOCKER_READ_ONLY=true` and `MACHINATOR_AGENT_MONITOR_ONLY` unset
- **THEN** it starts, and uses the socket only when it answers as the proxy

## REMOVED Requirements

### Requirement: The agent reads the units it may act on from MACHINATOR_AGENT_ACT_UNITS

**Reason**: no agent acts on a unit any more.
**Migration**: remove the variable; an agent that still has it starts and ignores it.
