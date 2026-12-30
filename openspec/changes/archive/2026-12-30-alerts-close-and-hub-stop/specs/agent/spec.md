## MODIFIED Requirements

### Requirement: Docker container collection is bounded and skips failures rather than failing the report

`collect.Docker` SHALL call `GET /containers/json?all=1` on the Docker socket over `net/http`, then, for every
running container, `GET /containers/{id}/stats?stream=false&one-shot=true` and `GET /containers/{id}/json` to fill
`Report.ContainerSamples`. At most 4 containers SHALL be sampled at a time, each call SHALL be bounded to 5 s,
and a failed call SHALL be skipped and logged at Debug rather than failing the report. When the container list itself
cannot be read, the agent SHALL send its report with `Docker` `true`, no containers and `containers_failed` `true`,
which the hub reads as "no word on containers" (see the `hub` spec).

The `GET /containers/{id}/json` call SHALL also carry the container's own health: each `Container` in the report
SHALL carry `health`, from `State.Health.Status` — `healthy`, `unhealthy`, `starting` or `none`, the last for an
inspect that succeeded on an image with no health check — and the empty string when the container is not running or
its inspect was skipped. The same call SHALL set the running container's `restart_policy` from
`HostConfig.RestartPolicy.Name`, `no` when Docker answers an empty name, which means the same; a skipped inspect
leaves it absent, which means not known. The list response's `Status` text SHALL NOT be parsed for either. For each
container in state `exited` that carries a `com.docker.compose.project` label the agent SHALL make the same one
inspect, under the same bound of 4 and 5 s, and set `exit_code` from `State.ExitCode` and `restart_policy` from
`HostConfig.RestartPolicy.Name`; a failed one leaves both absent. See the `application-health` spec.

#### Scenario: A running container's restart policy
- **WHEN** a running container was started without a restart policy
- **THEN** the report carries it with `restart_policy` `no`

#### Scenario: One container's stats call fails
- **WHEN** the stats call for one running container fails or times out
- **THEN** that container is skipped and logged at Debug
- **AND** the rest of the report still succeeds
