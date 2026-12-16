## ADDED Requirements

### Requirement: The agent reads the units it may act on from MACHINATOR_AGENT_ACT_UNITS

The agent SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_ACT_UNITS` | `--act-units` | empty | comma-separated exact unit names a monitor-only agent may start, stop and restart |

A name that is a glob, does not end in `.service` or that `model.ValidName` refuses, or the variable set without
`MACHINATOR_AGENT_MONITOR_ONLY=true`, SHALL refuse to start the agent, naming the value. `deploy/agent.env.example`
SHALL carry the variable, commented out.

#### Scenario: A glob in the list
- **WHEN** the agent starts with `MACHINATOR_AGENT_ACT_UNITS=shop*.service`
- **THEN** it exits with a usage error naming `shop*.service`

### Requirement: The agent reads whether its Docker socket must be the read-only proxy

The agent SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_DOCKER_READ_ONLY` | `--docker-read-only` | `false` | the socket `MACHINATOR_AGENT_DOCKER` names is used only when it answers as `machinator docker-proxy` |

Set to `true` without `MACHINATOR_AGENT_MONITOR_ONLY=true`, it SHALL refuse to start the agent, naming the variable.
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
- **THEN** it exits with a usage error naming `MACHINATOR_AGENT_DOCKER_READ_ONLY`

### Requirement: The Docker proxy reads where Docker's socket is

`machinator docker-proxy` SHALL read this variable, with the flag of the same meaning, and no other configuration:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_DOCKER_PROXY_UPSTREAM` | `--upstream` | `/var/run/docker.sock` | the Unix socket of the Docker daemon the proxy forwards to |

A value that is not an absolute path SHALL be a usage error naming it. The units `install.sh agent --docker-proxy`
writes SHALL set neither, so the default holds.

#### Scenario: A relative path
- **WHEN** `machinator docker-proxy --upstream docker.sock` is run
- **THEN** it exits with a usage error naming `docker.sock`
