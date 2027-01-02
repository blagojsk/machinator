# The agent

## Purpose

The agent runs on every monitored host — or is emulated by the hub itself in SSH mode — and is the only thing
that touches `systemctl`, `journalctl` and the Docker socket. It collects one full snapshot per cycle, reports
it to the hub, and executes the commands the hub queues, staying outbound-only the whole time: it connects out
to post reports, long-poll for commands, and open streams, and never accepts an inbound connection.

## Requirements

### Requirement: Collectors read through a seam shared by local and SSH execution

`collect.Host` SHALL take `/proc` and `/etc` as two `fs.FS` values and everything that is not a file (hostname,
kernel, architecture, CPU count, a filesystem's usage) as a `collect.System`; `collect.Systemd` SHALL take a
`collect.Runner`; `collect.Docker` SHALL take a dial function returning a `net.Conn`. Locally these SHALL be
`os.DirFS`, the operating system, `os/exec` and a Unix socket; over SSH they SHALL be a snapshot the hub
gathered, `uname` and `df`, an SSH session, and a forwarded stream. This seam is what lets SSH mode run the same
collector code against a machine the hub never touches directly.

The filesystem seam SHALL be `os.DirFS` and not a root-confined filesystem: three of the files a report reads
are symlinks on a real host — `/proc/mounts` and `/proc/net` through `/proc/self`, and `/etc/os-release` out to
`/usr/lib` — and the last of those leaves the tree it was opened at, which a confined filesystem would refuse.

#### Scenario: A collector follows a symlink that leaves its own root
- **WHEN** `/etc/os-release` is a symlink that resolves outside `/etc`
- **THEN** the collector reads it rather than refusing the read

### Requirement: A collector reports absence rather than an error when its subsystem is missing

A collector whose subsystem is not present on the host SHALL report that absence on the `model.Report` rather
than failing the report.

#### Scenario: systemctl is not installed
- **WHEN** `systemctl` is missing on the host
- **THEN** `Report.Systemd` is `false`

#### Scenario: The Docker socket is missing or unreadable
- **WHEN** the Docker socket cannot be reached
- **THEN** `Report.Docker` is `false`
- **AND** `Report.ContainerSamples` is empty

#### Scenario: /proc is absent
- **WHEN** `/proc` is absent from the collector's root
- **THEN** process collection and listener collection each report an empty, non-nil slice rather than an error

### Requirement: One report cycle runs every interval and gathers host metrics

The agent SHALL run one report cycle every `interval` (default 10 s). Within a cycle, `collect.Host` SHALL read
`/proc/stat`, `/proc/meminfo`, `/proc/loadavg`, `/proc/net/dev`, `/proc/uptime`, `/etc/os-release` and
`/proc/mounts`, then `statfs` `"/"` and every real filesystem `/proc/mounts` names, deduped by device.

#### Scenario: A report includes every real filesystem exactly once
- **WHEN** `/proc/mounts` names the same device under more than one mount point
- **THEN** the report's filesystem usage entries are deduped by device

### Requirement: CPU percent is a delta since the previous sample

Host CPU percent SHALL be the delta of busy over total jiffies since the previous read of `/proc/stat`, and a
process's own CPU percent SHALL be the delta of that process's own utime+stime jiffies over the same interval
the delta of `/proc/stat`'s own total jiffies implies. The first sample of a run SHALL report 0 for both.

#### Scenario: The agent's first report since starting
- **WHEN** the agent produces its first report since it started
- **THEN** the host's CPU percent is 0
- **AND** every process's CPU percent is 0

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

### Requirement: Container labels travel with the container, sanitized

Each container's own Docker labels SHALL travel with it in `Container.Labels`, sanitized to keys under 256
bytes and at most 64 per container — whatever an existing deployment tool left on it, read by the hub's own
discovery, never named here.

#### Scenario: A container carries more than 64 labels
- **WHEN** a container carries more than 64 Docker labels, or a key of 256 bytes or more
- **THEN** `Container.Labels` keeps at most 64 labels, each with a key under 256 bytes

### Requirement: Process collection returns the union of the top CPU and top RSS processes

`collect.Host.Processes` SHALL scan every `<procRoot>/<pid>/{stat,status,cmdline}` and return the union of the
top 20 processes by CPU percent and the top 20 by RSS, deduped. A process's CPU percent SHALL be computed as
described above, so it too reports 0 on the first sample of a run. The user SHALL be looked up in
`<etcRoot>/passwd` by uid, falling back to the uid itself when not found. The command SHALL be `cmdline` joined
by spaces and cut at 200 characters, or `[comm]` for a kernel thread, which has no cmdline.

#### Scenario: A kernel thread has no cmdline
- **WHEN** a process is a kernel thread with no cmdline
- **THEN** its command is reported as `[comm]`

### Requirement: Listener collection matches sockets to their owning process

`collect.Host.Listeners` SHALL read `<procRoot>/net/tcp`, `tcp6`, `udp` and `udp6` — every LISTEN-state TCP
socket and every UDP socket bound to a port — and SHALL name each one's owner by matching its inode against
every process's `<procRoot>/<pid>/fd` symlinks.

#### Scenario: A listener's owning process cannot be read
- **WHEN** the pid that owns a listening socket has an unreadable `<procRoot>/<pid>/fd` directory
- **THEN** the listener's `PID` is 0 rather than the read failing

### Requirement: The agent posts its report and receives queued commands in the response

The agent SHALL send `POST /api/agent/report` with the `model.Report`. The hub's response SHALL carry any
commands queued for that host since the agent's last contact.

The report SHALL carry `engines`, one `EngineSample` per engine target the agent holds, and `engines_revision`, the
revision of the configuration it holds, each omitted while the agent holds none — see the `engine-metrics` spec.

#### Scenario: Commands were queued since the agent's last contact
- **WHEN** the hub has commands queued for a host since that host's last contact
- **THEN** the response to that host's `POST /api/agent/report` carries them

### Requirement: Commands are long-polled and executed one at a time in arrival order

In parallel with reporting, the agent SHALL keep one goroutine holding `GET /api/agent/commands?wait=25` open;
it SHALL return as soon as a command is queued for the host, or after the wait. Commands SHALL execute one at a
time, in arrival order, through the same collectors used for reporting.

#### Scenario: Two commands are queued for the same host
- **WHEN** two commands are queued for the same host before either has run
- **THEN** the agent executes them one at a time, in the order they arrived

### Requirement: Every command produces exactly one result, and an invalid target is refused before it runs

Every command SHALL post exactly one `model.CommandResult` to `POST /api/agent/results`, a failure included. A
target that fails `model.ValidName` SHALL be refused with a result whose `ok` is `false` before anything runs.
`docker_prune`'s Target is not a unit or container name: it is `all`, or the requested kinds — `images`,
`containers`, `volumes`, `build-cache` — joined with `:` so it still passes `model.ValidName`, which a comma
would not. The result of `configure_tunnel` for a Cloudflare connector SHALL carry `stack_revision`, 2 when this
agent started the connector from an env-file, and an agent that does not know the field leaves it out, which the hub
reads as 1.

#### Scenario: A command's target fails validation
- **WHEN** a queued command's target fails `model.ValidName`
- **THEN** the agent refuses it with a result whose `ok` is `false`
- **AND** nothing runs on the host for that command

### Requirement: The agent executes a fixed vocabulary of command kinds

The agent SHALL support exactly the following command kinds and SHALL run exactly what each names:

| Kind | What runs |
|---|---|
| `restart_unit` | `systemctl restart <unit>` |
| `start_unit` | `systemctl start <unit>` |
| `stop_unit` | `systemctl stop <unit>`, which does not disable the unit: an enabled one comes back at the next boot |
| `enable_unit` | `systemctl enable <unit>`, which does not start it now |
| `disable_unit` | `systemctl disable <unit>`, which does not stop a unit that is running |
| `unit_logs` | `journalctl -u <unit> [--since <value>] -n <lines> --no-pager -o short-iso`, then `match` filters in Go |
| `restart_container` | `POST /containers/<id-or-name>/restart` |
| `start_container` | `POST /containers/<id-or-name>/start`; Docker's 304, the container already running, is success |
| `stop_container` | `POST /containers/<id-or-name>/stop?t=10`; Docker's 304, the container already stopped, is success |
| `start_stack` | `POST /containers/<id>/start` for every container whose `com.docker.compose.project` label equals the Target, selected in Go, at most 4 at a time under a 20-second deadline; a project with none answers `no containers in stack <project>` — see the `compose-stacks` spec |
| `stop_stack` | `POST /containers/<id>/stop?t=10` for each of them the same way, removing nothing, and refused whole with `refused: the agent's own stack` when one of them may be the agent's own container |
| `restart_stack` | `POST /containers/<id>/restart?t=10` for each of them the same way, refused whole like `stop_stack` |
| `container_logs` | `GET /containers/<id-or-name>/logs?stdout=1&stderr=1&tail=<lines>[&since=<unix-seconds>]`, de-multiplexed, then `match` filters in Go |
| `deploy_application` | `git clone`/`fetch`, a `.env` at 0600, then `docker compose pull` and `up -d --remove-orphans` — see the `deploys` spec |
| `rollback_application` | the same, over `machinator.rollback.yml` pinning each service to a recorded digest, and no pull |
| `build_application` | clones, builds and `docker push`es the image to the application's registry on a dedicated build host, brings nothing up, and answers with the commit and the pushed digest — see the `build-packs` spec |
| `configure_proxy` | the host's whole route set rendered to a Caddyfile, and one `machinator-proxy` container run or reloaded — see the `proxy` spec |
| `configure_engines` | the host's whole engine configuration, sent by the hub with a `revision`, held in memory only and never written to disk, from which the PostgreSQL and nginx collectors read — see the `engine-metrics` spec |
| `configure_tunnel` | one connection held open outwards so a host with no public address is still reached: a `cloudflared` container, or an SSH reverse tunnel this process holds to a relay — see the `tunnels` spec |
| `configure_relay` | the whole `authorized_keys` of the `machinator-relay` user on a host that relays for others, written from the keys the hub sent |
| `backup_database` | a `docker exec` dump per engine, gzip-compressed and PUT to S3-compatible storage — see the `databases` spec |
| `restore_database` | the same in reverse, into a scratch container of the same engine first and the real one only if `verify` is `false` |
| `save_database` | has a managed Redis server write its snapshot to its volume with `SAVE` and answers that it did, through `docker exec` with the password in an `--env-file`; the hub sends it before it re-applies a database — see the `secrets-off-argv` spec |
| `remove_database` | takes one managed database off the host through `internal/deploy`: its container `machinator-db-<id>`, volume and directory, the compose project brought down with `down --volumes --remove-orphans` only when the directory's compose file declares that container name, then `docker rm --force --volumes` and `docker volume rm --force` by name; the Target is the container's name and nothing else travels with it, and success is judged by what is left on the host — see the `databases` spec |
| `remove_application` | `docker compose -p <project> down --volumes --remove-orphans` for one preview's stack, the project name computed by the agent from the checked values in the command's `Deploy` spec, then the application's checkout, generated directory, key file and static Dockerfile deleted from paths built from those values under the deploy root; the hub sends it for a preview alone — see the `preview-deployments` spec |
| `docker_prune` | one or more of `POST /images/prune?filters={"dangling":{"false":true}}` (every unused image, not only dangling ones), `POST /containers/prune`, `POST /volumes/prune` (unused volumes only — no `all` filter, the older, safer form every API version answers the same way), `POST /build/prune`, in that order for a Target of `all`; result output is the bytes reclaimed per kind, one kind's failure never stopping the rest |
| `self_update` | `GET /api/agent/release/{version}/{arch}` from the hub, verified, swapped in for the running binary, then the agent exits |
| `run_application_task` | `docker compose -p <project> -f <compose file> [-f the settings override] exec -T <service> <argv…>` in the deploy's own checkout, the argv taken from the task the hub sends — see the `scheduled-tasks` spec |
| `stream_unit_logs` | the same `journalctl` line with `-f`, each line written to the command's stream as it arrives |
| `stream_container_logs` | the same Docker logs call with `follow=1`, de-multiplexed and written to the command's stream as it arrives |
| `open_terminal` | `script -qfc /bin/sh /dev/null` for a pty on the host, or a Docker exec with a TTY inside a container, its output written to the command's stream and its input read from the request described below — see the `web-terminal` spec |

#### Scenario: docker_prune runs with a Target of all and one kind fails
- **WHEN** `docker_prune` runs with a Target of `all` and the images prune fails
- **THEN** the containers, volumes and build-cache prunes still run in order
- **AND** the result reports the bytes reclaimed per kind

#### Scenario: build_application runs on a dedicated build host
- **WHEN** a `build_application` command runs on a host named as an application's build host
- **THEN** that host clones, builds and pushes the image to the application's registry
- **AND** the result carries the commit and the pushed digest, and nothing is brought up on that host

#### Scenario: A unit is stopped but not disabled
- **WHEN** `stop_unit` stops a unit that is enabled and the host later reboots
- **THEN** the unit starts again, because `stop_unit` runs `systemctl stop` alone
- **AND** keeping it down at the next boot takes `disable_unit` as well

#### Scenario: A container lifecycle verb finds the container already in the state asked for
- **WHEN** `start_container` or `stop_container` runs and Docker answers 304 rather than 204
- **THEN** the result's `ok` is `true`, since a verb that had nothing to change is not a failure

### Requirement: Log commands filter in Go and never pass caller-supplied text to a shell or to journalctl's own filter

`unit_logs` and `container_logs` SHALL take an optional `since` (a duration, a day count, or an RFC 3339 time)
and an optional `match` (a case-insensitive substring). `since` SHALL become journalctl's `--since` — an RFC
3339 value passed through, a duration or day count turned into `-<value>`, systemd.time(7)'s
relative-timestamp syntax — or Docker's `since=`, the same value converted to unix seconds on the agent's own
clock. `match` SHALL never be passed to a shell or to journalctl's `--grep`, which is a regex and this is
caller-supplied: it SHALL filter the fetched lines in Go, case-insensitively, keeping the last `lines` that
match. When `match` is set, up to 5000 lines SHALL be fetched regardless of `lines`, so a sparse match still
finds something.

#### Scenario: A log command sets match
- **WHEN** `unit_logs` or `container_logs` specifies `match`
- **THEN** up to 5000 lines are fetched regardless of the requested `lines`
- **AND** the match filtering happens in Go, case-insensitively, never through journalctl's own `--grep`

### Requirement: Streaming log commands carry the same filters with follow semantics

The two `stream_*` kinds SHALL take the same `since` and `match` as their non-streaming counterparts, but
`lines` SHALL be the tail printed before the follow begins rather than a ceiling on what it carries. `match`
SHALL filter the lines on their way out, in Go, exactly as it does for a fetched log. A chunk boundary in the
middle of a line SHALL NOT be treated as a line: a follow SHALL re-assemble whole lines before filtering, up to
64 KiB of one, past which what has piled up SHALL be sent unbroken rather than held for a newline that may
never come. A `lines` above 5000 SHALL be capped as ever.

#### Scenario: A followed line exceeds 64 KiB before a newline arrives
- **WHEN** a single line being followed has piled up past 64 KiB with no newline yet
- **THEN** what has piled up is sent unbroken rather than held for the newline

### Requirement: A streaming command writes its output to a stream over an outbound-only connection

A command whose output arrives over time rather than at the end SHALL write it to a stream, and the agent SHALL
stay outbound-only to do it: it SHALL open `POST /api/agent/streams/{id}` with its host token and a chunked
request body, and write each line into that body as it arrives. `Command.StreamID` SHALL name the stream; the
two `stream_*` kinds SHALL always carry one, and the two deploy kinds SHALL carry one whenever the hub wants
the build log live. The stream SHALL end from either end — the agent closing the body when the follow is over,
or the hub answering the request with `Connection: close` so the agent's next write fails and the tail
producing it stops. A follow with nothing to say SHALL write nothing every 5 seconds, which the hub answers
exactly as it answers a line. Either way the command SHALL post the one result it owes: how many bytes it sent,
and what ended it.

#### Scenario: A quiet unit's tail outlives nothing
- **WHEN** a followed unit produces no output for an extended period
- **THEN** the agent writes nothing every 5 seconds rather than closing the stream
- **AND** the hub answers that heartbeat exactly as it answers a line

### Requirement: A terminal is a stream with a way back

`open_terminal` SHALL write what the shell prints into a stream exactly as a tail does, and SHALL take what is
typed into it from a second request the agent opens: `GET /api/agent/terminals/{id}/input`, where `id` is
`Command.Terminal.InputID`. The hub SHALL answer that request and then write each keystroke into the response
body as it is typed, flushing every one; the agent SHALL copy that body into the shell's standard input. Both
directions SHALL therefore be requests the agent made — a shell on a host still needs no inbound port — and
both SHALL end the same way: the hub ends the response with `Connection: close`, which closes the shell's own
standard input and ends the stream, which the agent notices through a failed write.

The pty SHALL come from util-linux's `script`, and the program it runs SHALL be the constant `/bin/sh`: the
kind carries no argv, and `script`'s own `-c` argument is that constant and never anything a request supplied.
A container's shell SHALL be a Docker exec with `Tty` true through `internal/collect`, over the socket like
everything else Docker is asked — the one call that writes its request to the connection the dial seam opens and
reads the response off it, because a hijacked exec stream stops being a request the moment the daemon answers it.
`open_terminal`'s Target is the constant `terminal`, for the reason `configure_proxy`'s is.

#### Scenario: A host cannot open a terminal
- **WHEN** an agent's host has no `script` installed, or no Docker for a container terminal
- **THEN** the agent answers with a result saying it cannot open one

#### Scenario: An SSH host is asked for a terminal
- **WHEN** a terminal is requested for a host reached over SSH
- **THEN** the hub refuses the terminal before anything is queued, since an SSH host has no agent to ask at all

### Requirement: A streaming command runs beside the queue, not in it, and a host caps concurrent streams

Everything that acts SHALL still run one at a time in arrival order; a tail SHALL NOT, because it lasts for as
long as somebody is watching, and holding the queue for that would stop every restart on the host until the
last browser tab closed. This is safe because a tail changes nothing on the host. A host SHALL carry at most 4
streaming commands at once — an agent and an SSH connection alike — and SHALL refuse the fifth with a result
saying so, rather than leaving a caller watching a stream nothing will ever write to.

#### Scenario: A fifth stream is requested on a host already streaming four
- **WHEN** a host already has 4 streaming commands running
- **THEN** the agent refuses a fifth streaming command with a result saying so

### Requirement: Long-running command kinds are bounded by longer timeouts than the default

The agent SHALL bound every command it runs itself, 25 seconds for an ordinary kind and longer where the work is
minutes rather than seconds. These are the agent's own bounds and this is the one place they are stated; how long
the hub waits for a result is a separate, longer number per kind, stated once in the `hub` spec. Each bound here
SHALL stay under the hub's wait on the same kind, so the agent is the one that gives up and the hub is still
waiting to record why it did.

The three deploy kinds, `remove_database`, `remove_application` and the backup kinds SHALL be bounded at 15 minutes
rather than the 25 seconds every other kind gets: a clone, an image pull, a database dump and a `compose down` that
waits out a stop grace period are minutes of work, and they are the only kinds the hub is deliberately not
waiting on within the ordinary bound. The deploy kinds and `remove_application` SHALL carry `Command.Deploy`
and the backup kinds `Command.Backup`, which no other kind reads; a deploy's result SHALL carry `commit` and
`image_set`, and a backup's `size_bytes`, which no other kind sets.

`configure_proxy` SHALL be bounded at 5 minutes for the same reason — the first one on a host pulls the Caddy
image — and SHALL carry `Command.Proxy`, which no other kind reads, and SHALL answer with `config_hash`, which
no other kind sets. Its `target` is the constant `proxy`: the kind acts on the host itself rather than on a
unit or a container, and every kind has a target that must pass `model.ValidName`.

`run_application_task` SHALL get four minutes for the same reason at a smaller scale — a migration or a nightly
job is not a `systemctl` call — and SHALL carry `Command.Task`, which no other kind reads; its Target is a task
id rather than a unit or container name, and it is the one kind whose argv the agent did not choose.

`configure_tunnel` SHALL be bounded at 5 minutes for `configure_proxy`'s own reason — the first one on a host
pulls a connector image — and SHALL carry `Command.Tunnel`. `configure_relay` writes one file and SHALL get the
ordinary bound, and SHALL carry `Command.Relay`. Their targets are the constants `tunnel` and `relay`, which act
on the host itself exactly as `proxy` does.

#### Scenario: A deploy takes several minutes
- **WHEN** a `deploy_application` command is still running after the 25 seconds an ordinary command gets
- **THEN** the agent keeps running it, since the deploy kinds are bounded at 15 minutes rather than 25 seconds
- **AND** the hub is still waiting, since its own bound on a deploy is longer again

#### Scenario: An ordinary command outlasts the agent's own bound
- **WHEN** a `restart_unit` command has run for 25 seconds without finishing
- **THEN** the agent gives up and returns a result saying so
- **AND** the hub, which waits longer than that, records the result rather than timing out on its own

### Requirement: Self-update downloads, verifies and swaps in its own binary, then confirms itself after restart

`self_update`'s target SHALL be a version matching `v?\d+\.\d+\.\d+` (`model.ValidVersion`), not a unit or
container name. The agent SHALL download its own architecture's binary from the hub, SHALL verify it against
the SHA-256 the hub sends in the `X-Machinator-Sha256` response header, SHALL write it to `machinator.new`
beside the running binary (its own path, from `os.Executable()`), SHALL rename the current binary to
`machinator.prev`, SHALL rename the new one into place, and SHALL write a marker file `update.pending` (in the
same directory) naming the version it moved on from. It SHALL then post its result and exit 0, so systemd's
`Restart=always` brings it back up running the new binary.

On a start that finds the marker, the agent SHALL have two minutes to report successfully once; if it does, the
marker is removed, and the new `HostInfo.AgentVersion` on that report is what turns into `agent_updated` on the
hub (see the `hub` spec). If it does not, the agent SHALL restore `machinator.prev`, remove the marker, and
exit — restarted again by systemd, this time into the binary that was running before the update.

#### Scenario: The updated binary reports successfully within two minutes
- **WHEN** the agent restarts after a self-update and reports successfully within two minutes
- **THEN** the `update.pending` marker is removed
- **AND** the hub's next report shows the new `HostInfo.AgentVersion`

#### Scenario: The updated binary fails to report within two minutes
- **WHEN** the agent restarts after a self-update and does not report successfully within two minutes
- **THEN** the agent restores `machinator.prev`, removes the marker, and exits
- **AND** systemd restarts it again into the binary that was running before the update

### Requirement: The agent runs with least privilege and a narrow writable set

The agent SHALL be expected to run as root, or as a user in the `docker` group with polkit permission to
restart units; `deploy/machinator-agent.service` SHALL run it as root with `ProtectSystem=strict`, and the
Docker socket, the systemd bus socket, `/usr/local/bin` (where a self-update writes and swaps in the new
binary) and `StateDirectory=machinator` (the deploy root) SHALL be all it can write to. A host that deploys
SHALL need `git` and `docker compose` installed. `deploy/machinator-hub.service`, the by-hand systemd path for
the hub, SHALL harden the same way under its own unprivileged user; its header comment is where that user is
given write access to `/usr/local/bin` too, since `hub update` and the marker handling above need it.

A host that is only watched SHALL run the agent as a dedicated user instead: `install.sh agent --user NAME` (see
"install.sh agent takes its paths, its lists, the monitor-only switch and a token on standard input"). That agent SHALL
need no root and no capability, and its unit SHALL carry `User=NAME`, `Group=NAME`,
`SupplementaryGroups=systemd-journal`, `ReadWritePaths=/run/dbus/system_bus_socket` and `StateDirectory=NAME`, and SHALL
never be in the `docker` group nor open Docker's own socket, with `NoNewPrivileges`, `ProtectSystem=strict`,
`ProtectHome` and `PrivateTmp` unchanged. What each collector does under it SHALL be:

| What the agent reads | Under a dedicated user |
|---|---|
| unit states, timer rows and restart counts (`systemctl list-units`, `systemctl show`) | unchanged: systemd answers any user |
| a unit's log (`journalctl -u`) | read through the `systemd-journal` group |
| CPU, memory, load, network, mounts, the process list (`/proc`) | unchanged |
| pending OS updates (`apt-check`, `/run/reboot-required`) and `os-updates.json` | unchanged; the file is written in `/var/lib/NAME`, which is the user's |
| a listed site's served certificate | unchanged: a TLS connection |
| the process that owns a listener | its own processes only; every other listener is reported with `PID` 0 |
| containers, their metrics, stacks, container logs | through the read-only proxy only, on a host installed with `--docker-proxy` (see "machinator docker-proxy serves a fixed read-only part of the Docker API"); not collected on any other host. Docker's own socket is root-equivalent and is never given |
| start, stop and restart of a container or a stack, prune, a terminal in a container | never: the agent is monitor-only and refuses them, and the proxy refuses them again |
| `start`, `stop` and `restart` of a unit | only the units a polkit rule names (see "A monitor-only agent may act on named units") |
| `enable` and `disable` of a unit | never: systemd authorizes them for all unit files or none |

#### Scenario: A host deploys an application
- **WHEN** a host runs a `deploy_application` command
- **THEN** that host has `git` and `docker compose` installed, since the agent needs both

#### Scenario: A watched host's agent holds no root
- **WHEN** an agent installed with `--user machinator-agent` is running
- **THEN** `systemctl show machinator-agent -p User` answers `machinator-agent` and the process has no capability
- **AND** its report carries the unit states, the timer rows and the host's metrics
- **AND** it carries containers only on a host installed with `--docker-proxy`, and `id -nG machinator-agent` never
  names `docker`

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
`refused: this agent is monitor-only`, and SHALL run nothing for it. The refusal SHALL apply on the queued path and on
the streaming path alike, so `open_terminal` and `self_update` are refused. The one exception is a unit named in
`MACHINATOR_AGENT_ACT_UNITS` (see "A monitor-only agent may act on named units"). Reading Docker through the read-only
proxy changes none of this: `restart_container`, `start_container`, `stop_container`, the stack kinds, `prune` and every
other container action SHALL be refused with the same error before Docker is asked.

#### Scenario: A restart reaches a monitor-only agent
- **WHEN** a monitor-only agent receives `restart_unit`
- **THEN** it runs nothing and posts one result with the error `refused: this agent is monitor-only`

#### Scenario: A container restart reaches a monitor-only agent that reads Docker
- **WHEN** a monitor-only agent whose Docker is the read-only proxy receives `restart_container`
- **THEN** it sends nothing to the proxy and posts one result with the error `refused: this agent is monitor-only`

#### Scenario: A terminal is asked of a monitor-only agent
- **WHEN** a monitor-only agent receives `open_terminal`
- **THEN** no terminal is opened and one result with the same error is posted

### Requirement: install.sh agent takes its paths, its lists, the monitor-only switch and a token on standard input

`deploy/install.sh agent` SHALL accept `--bin-dir DIR` (default `/usr/local/bin`), `--config-dir DIR` (default
`/etc/machinator`), `--units LIST`, `--timers LIST`, `--certs LIST`, `--monitor-only`, `--no-start`, `--user NAME`,
`--act-units LIST` and `--docker-proxy`, and SHALL write the unit with `ExecStart=<bin-dir>/machinator agent`,
`EnvironmentFile=<config-dir>/agent.env`, and a `ReadWritePaths` that leaves out the bin directory when `--monitor-only`
is given. It SHALL write `MACHINATOR_AGENT_UNITS`, `MACHINATOR_AGENT_TIMERS`, `MACHINATOR_AGENT_CERTS`,
`MACHINATOR_AGENT_ACT_UNITS` and `MACHINATOR_AGENT_MONITOR_ONLY=true` into `agent.env`, refusing a value that holds
whitespace, a quote, a backslash or `$`. `--token -` SHALL read the token from the first line of standard input, and
`--env-file PATH` SHALL read `MACHINATOR_AGENT_TOKEN` and `MACHINATOR_GITHUB_TOKEN` from the `NAME=value` lines of a
file, the two being exclusive with `--token`, so that no token is on any command line, `/proc` included. Its own
downloads SHALL carry the GitHub token to `curl` on standard input (`curl -K -`) and to `wget` in a configuration file
of mode 0600 (`wget --config`) that it removes afterwards, and SHALL refuse the token when the only downloader is a
`wget` that cannot read one.

When neither `--token` nor the `--env-file` file gives `MACHINATOR_AGENT_TOKEN`, the installer SHALL write the value the
existing `<config-dir>/agent.env` holds, and SHALL print it nowhere. When that file is missing or holds an empty value,
it SHALL exit 2 with
`no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file; <config-dir>/agent.env holds none` and change
nothing, unless `--no-start` is given, in which case it SHALL write `MACHINATOR_AGENT_TOKEN=` with an empty value.

With `--no-start`, the installer SHALL install the binary, write `agent.env` and the unit and run
`systemctl daemon-reload`, and SHALL NOT enable, start or restart `machinator-agent`; it SHALL end by printing
`machinator-agent is installed and was not started`. Without `--no-start` it SHALL restart an active unit and
enable and start an inactive one, as before.

`--user NAME` SHALL require `--monitor-only` and exactly one of `--docker none` and `--docker-proxy`, and SHALL exit 2
without them, naming what is missing; `--docker` with any other value, Docker's own socket among them, SHALL exit 2 with
`--user takes --docker none or --docker-proxy`. It SHALL create `NAME` when it does not exist, as a system user with its
own group, no home and the shell `/usr/sbin/nologin` (or `/sbin/nologin`), and SHALL add it to no other group. It SHALL
exit 1, before anything is written, when `NAME` or `machinator-docker-proxy` exists and is in any group but its own,
since the unit would run with every group of the account. It SHALL exit 1, before anything is written, when
`/var/lib/NAME` exists and is not NAME's, since systemd would give it and all that is in it to the agent. It SHALL write
the unit with `User=NAME`, `Group=NAME` and `SupplementaryGroups=systemd-journal` in place of the line that says the
unit runs as root, SHALL leave out the `After=docker.service` line in every `--user` install, with `--docker none` and
with `--docker-proxy` alike, `ReadWritePaths=/run/dbus/system_bus_socket` and `StateDirectory=NAME`; it SHALL write
`MACHINATOR_AGENT_STATE_DIR=/var/lib/NAME` into `agent.env`, and SHALL leave `agent.env` `0640 root:NAME` and the binary
`0755 root:root`. Without `--user` the unit and `agent.env` SHALL be exactly as before, `0600 root:root`.

`--docker-proxy` SHALL require `--user NAME` and SHALL NOT be given with `--docker`. It SHALL exit 1, before anything is
written, with `--docker-proxy needs Docker: no group docker` or
`--docker-proxy needs Docker: no socket /var/run/docker.sock`, on a host that lacks one. It SHALL create the system user
`machinator-docker-proxy` when it does not exist, with its own group, no home and a nologin shell, and SHALL add neither
that user nor `NAME` to the `docker` group. It SHALL write `/etc/systemd/system/machinator-docker-proxy.socket` and
`/etc/systemd/system/machinator-docker-proxy.service`, `0644 root:root`, as "machinator docker-proxy serves a fixed
read-only part of the Docker API" gives them, with `SocketGroup=NAME` and `ExecStart=<bin-dir>/machinator docker-proxy`.
It SHALL write `MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock` and `MACHINATOR_AGENT_DOCKER_READ_ONLY=true`
into `agent.env`, and SHALL give the agent's unit
`ReadWritePaths=/run/dbus/system_bus_socket -/run/machinator-docker-proxy.sock` and
`After=machinator-docker-proxy.socket` in place of its `ReadWritePaths` line and of the `After=docker.service` line a
`--user` install leaves out. It SHALL enable and start neither proxy unit, with or without `--no-start`: the proxy is
switched on in a step of its own. When the proxy's socket is already active it SHALL restart it, and with it the
service, since the socket otherwise keeps the group it was opened for; it SHALL say whether the proxy is off or was
restarted. Any other install, one without `--user` among them, SHALL stop and disable both proxy units when they exist
and remove their two files, and SHALL leave the user `machinator-docker-proxy`.

`--act-units LIST` SHALL require `--user`, and SHALL take comma-separated unit names, each one `model.ValidName`
accepts, ending in `.service`, with no glob. It SHALL write `/etc/polkit-1/rules.d/49-NAME.rules`, `0644 root:root`,
holding one rule: `polkit.Result.YES` when `action.id` is `org.freedesktop.systemd1.manage-units`, `subject.user` is
`NAME`, `action.lookup("unit")` is one of the listed names and `action.lookup("verb")` is `start`, `stop` or
`restart`, and no answer otherwise. It SHALL exit 1, before anything is written, on a host whose polkit is older
than 0.106 or has no `/etc/polkit-1/rules.d`, with `--act-units needs polkit 0.106 or later`. Every install, one
without `--user` among them, SHALL remove each `49-*.rules` file there that this script wrote and this install did not,
so that no user of an earlier install keeps a right, and SHALL touch no other rule.

#### Scenario: A monitor-only install beside a hub
- **WHEN** `install.sh agent --hub URL --token - --bin-dir /opt/machinator-agent --config-dir /etc/machinator-agent
  --monitor-only` runs with the token on standard input
- **THEN** `/usr/local/bin/machinator` and `/etc/machinator` are left untouched
- **AND** a `--certs` list is written to `agent.env` as `MACHINATOR_AGENT_CERTS`, so re-running the installer keeps
  the watched certificates
- **AND** the token appears in `/etc/machinator-agent/agent.env` and on no command line

#### Scenario: An installer given an env-file keeps both tokens off every command line
- **WHEN** `install.sh agent --hub URL --env-file FILE` runs against a private repository
- **THEN** neither the agent's token nor the GitHub token is an argument of any process it starts

#### Scenario: A first install that is not started
- **WHEN** `install.sh agent --hub URL --no-start` runs on a host with no `agent.env`
- **THEN** the binary, the unit and an `agent.env` whose `MACHINATOR_AGENT_TOKEN` is empty are written
- **AND** `systemctl is-enabled machinator-agent` and `systemctl is-active machinator-agent` both answer no

#### Scenario: An upgrade keeps the token
- **WHEN** `install.sh agent --hub URL --version V --no-start` runs on a host whose `agent.env` holds a token
- **THEN** the new `agent.env` holds the same token, with its owner, group and mode as that install writes them
- **AND** the token appears in no output and on no command line
- **AND** a running `machinator-agent` keeps running the old binary until it is restarted

#### Scenario: No token to keep
- **WHEN** `install.sh agent --hub URL` runs with none of `--token`, `--env-file` and `--no-start` on a host with no
  `agent.env`
- **THEN** it exits 2 with `no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file;
  /etc/machinator/agent.env holds none` and writes nothing

#### Scenario: An env file that carries only the GitHub token
- **WHEN** `install.sh agent --hub URL --env-file FILE --no-start` runs, FILE holding `MACHINATOR_GITHUB_TOKEN` alone,
  on a host whose `agent.env` holds a token
- **THEN** the new `agent.env` holds the token the old one held, and no output prints it

#### Scenario: A dedicated user
- **WHEN** `install.sh agent --hub URL --no-start --monitor-only --docker none --user machinator-agent` runs
- **THEN** the user `machinator-agent` exists with no home and a nologin shell, in its own group only
- **AND** `agent.env` is `0640 root:machinator-agent` and the unit carries `User=machinator-agent`
- **AND** no file under `/etc/polkit-1/rules.d` names that user

#### Scenario: An existing user in another group
- **WHEN** `install.sh agent --user deploy --monitor-only --docker none` runs on a host where `deploy` is in `sudo`
- **THEN** it exits 1 naming the groups, and writes nothing

#### Scenario: Another user than last time
- **WHEN** a host installed with `--user a --docker-proxy --act-units shop.service`, its proxy switched on, is installed
  again with `--user b --docker-proxy`
- **THEN** no polkit rule names `a`, and `/run/machinator-docker-proxy.sock` belongs to the group `b`

#### Scenario: A state directory that is someone else's
- **WHEN** `install.sh agent --hub URL --no-start --monitor-only --docker none --user machinator` runs on a host where
  root's agent left `/var/lib/machinator`
- **THEN** it exits 1 saying the directory is not that user's, and writes nothing

#### Scenario: A dedicated user pointed at Docker's own socket
- **WHEN** `install.sh agent --user machinator-agent --monitor-only --docker /var/run/docker.sock` runs
- **THEN** it exits 2 with `--user takes --docker none or --docker-proxy` and writes nothing

#### Scenario: A dedicated user with neither Docker choice
- **WHEN** `install.sh agent --user machinator-agent --monitor-only` runs with neither `--docker none` nor
  `--docker-proxy`
- **THEN** it exits 2 naming both and writes nothing

#### Scenario: A dedicated user with the read-only proxy
- **WHEN** `install.sh agent --hub URL --no-start --monitor-only --user machinator-agent --docker-proxy` runs on a host
  with Docker
- **THEN** `agent.env` holds `MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock` and
  `MACHINATOR_AGENT_DOCKER_READ_ONLY=true`, and the two proxy units exist with `SocketGroup=machinator-agent`
- **AND** `id -nG machinator-agent` and `id -nG machinator-docker-proxy` each name their own group only
- **AND** `systemctl is-enabled machinator-docker-proxy.socket` and `systemctl is-active` of it both answer no

#### Scenario: The proxy is asked for on a host without Docker
- **WHEN** `install.sh agent --user machinator-agent --monitor-only --docker-proxy` runs on a host with no group
  `docker`
- **THEN** it exits 1 with `--docker-proxy needs Docker: no group docker` and writes nothing

#### Scenario: The proxy is taken away again
- **WHEN** `install.sh agent --user machinator-agent --monitor-only --docker none --no-start` runs on a host that has
  the two proxy units
- **THEN** both units are stopped, disabled and removed, and `agent.env` holds an empty `MACHINATOR_AGENT_DOCKER`

### Requirement: The agent reports the operating system's update state

When `apt-check` exists (`--apt-check` / `MACHINATOR_AGENT_APT_CHECK`, default
`/usr/lib/update-notifier/apt-check`), the agent SHALL run it in a background goroutine at most once an hour, bounded
by 60s, and report `os_updates` with `pending` and `security` (from its `pending;security` output),
`security_since`, `reboot_required_since`, `reboot_packages` (the lines of `reboot-required.pkgs`, `[]` when none) and
`checked_at` (when apt-check last succeeded). The reboot files `reboot-required` and `reboot-required.pkgs` SHALL be
read under the run root (`--run-root` / `MACHINATOR_AGENT_RUN_ROOT`, default `/run`). `security_since` SHALL be the
time the agent first saw `security` above zero and `null` while it is zero; `reboot_required_since` SHALL be the time
the agent first saw `reboot-required` and `null` while it is absent, never the file's modification time, which a later
install may move. Both SHALL be kept in `os-updates.json` under the state directory (`--state-dir` /
`MACHINATOR_AGENT_STATE_DIR`, default `/var/lib/machinator`), cleared when their cause is gone, and read back when the
agent starts. A persisted `reboot_required_since` older than the host's boot time (`btime` in `stat` under the proc
root, `--proc-root`) SHALL be discarded, so a flag that is there again after a reboot starts a new clock; when the boot
time cannot be read the agent SHALL log a warning and keep the persisted time. If the file cannot be read or written
the agent SHALL log a warning and keep the times in memory. A report SHALL NOT wait on `apt-check`.

The reboot state SHALL be reconciled on every report, so a host with `apt-check` reports `os_updates` from its first
report on, whether or not a run has yet succeeded. `pending`, `security` and `security_since` SHALL be `null`, meaning
unknown, until the first successful run and again while the last success is older than three run intervals; the
persisted times are kept meanwhile, and the next success reports them again. `checked_at` SHALL be `null` until the
first success. A failed run SHALL keep the last result and log a warning. A host without `apt-check` SHALL report no
`os_updates`. The agent image reports no `os_updates`: it carries no `apt-check`.

#### Scenario: A kernel update is waiting
- **WHEN** `apt-check` prints `12;5` and `reboot-required.pkgs` lists `linux-image-6.8.0-50-generic`
- **THEN** the report carries `pending` 12, `security` 5, both times and that package

#### Scenario: The agent restarts
- **WHEN** the agent restarts while `os-updates.json` holds a `security_since` and `security` is still above zero
- **THEN** the report carries that same `security_since`

#### Scenario: A later install rewrites the reboot file
- **WHEN** a second install rewrites `reboot-required` and its modification time moves
- **THEN** `reboot_required_since` is unchanged

#### Scenario: The cause is gone
- **WHEN** `security` returns to zero and `reboot-required` is absent
- **THEN** both times are `null` in the report and cleared from `os-updates.json`

#### Scenario: The state file cannot be written
- **WHEN** the state directory is read-only
- **THEN** the agent logs a warning and the report still carries both times, held in memory

#### Scenario: Not Ubuntu
- **WHEN** `apt-check` does not exist
- **THEN** the report carries no `os_updates`

#### Scenario: apt-check has not succeeded yet
- **WHEN** the agent starts, `apt-check` fails, and `reboot-required` exists
- **THEN** the report carries `reboot_required_since` and `reboot_packages`, and `null` for `pending`, `security`,
  `security_since` and `checked_at`

#### Scenario: A reboot cleared the persisted reboot time
- **WHEN** the agent restarts after the host booted, while `os-updates.json` holds a `reboot_required_since` from
  before the boot and `apt-check` has not yet succeeded
- **THEN** the report carries `reboot_required_since` `null` while `reboot-required` is absent, and a fresh time once it
  is there again

#### Scenario: apt-check keeps failing
- **WHEN** the last successful run is older than three intervals
- **THEN** the report carries `null` for `pending`, `security` and `security_since`, and `checked_at` still names that
  success

### Requirement: The agent reports the certificate each listed site serves

When `MACHINATOR_AGENT_CERTS` lists `name[@host:port]` entries, the agent SHALL complete a TLS handshake to each
entry's address (default `127.0.0.1:443`) with `name` as SNI, verify the leaf against the root pool, `name` and the
intermediates the server sent, and report each entry in `certificates` as `name`, `not_after` (the leaf's `NotAfter`,
RFC 3339, `null` when no leaf was received) and `error` (empty when verified). The lookups SHALL run beside the report
loop, never inside it: a report SHALL read the last results and SHALL NOT wait on a handshake. A verified entry SHALL
be looked up again an hour after its last lookup and a failed one after five minutes, each handshake bounded by 10s.
An entry SHALL report `error` only after two consecutive failed lookups; after one it repeats its last result.
`certificates` SHALL be `[]`, never `null`, when no entry is listed.

#### Scenario: A valid certificate
- **WHEN** the origin serves a trusted certificate for `shop.example.com` valid for 60 more days
- **THEN** the report carries that entry with its `not_after` and an empty `error`

#### Scenario: A certificate for another name
- **WHEN** the origin answers SNI `blog.example.com` twice in a row with a certificate that does not cover that name
- **THEN** the entry's `error` says the name does not match, and its `not_after` is the served leaf's

#### Scenario: A proxy restart
- **WHEN** one lookup is refused and the next, five minutes later, verifies
- **THEN** no report carries an `error` for that entry

#### Scenario: A dead origin does not delay the report
- **WHEN** every listed origin times out
- **THEN** reports go out on their interval, carrying the last results

### Requirement: A monitor-only agent may act on named units

`MACHINATOR_AGENT_ACT_UNITS` (`--act-units`) SHALL be a comma-separated list of exact unit names, each one
`model.ValidName` accepts, ending in `.service`; a glob, another suffix or an invalid name SHALL refuse to start the
agent, naming the value, and so SHALL the variable set while `MACHINATOR_AGENT_MONITOR_ONLY` is not `true`. A
monitor-only agent SHALL run `restart_unit`, `start_unit` and `stop_unit` for a unit the list names, as
`systemctl <verb> <unit>` exactly as before, and SHALL answer those three kinds for any other unit, and
`enable_unit` and `disable_unit` for every unit, with one result whose error is
`refused: this agent is monitor-only`. Every other command kind SHALL be refused as before. Empty, the default,
SHALL change nothing.

The list is the agent's own refusal; the host's is the polkit rule `install.sh agent --act-units` writes, which
lets the agent's user start, stop and restart those units and nothing else. A unit in the list that the rule does
not name SHALL fail as systemd refuses it, and the result SHALL carry systemctl's output.

#### Scenario: A named unit is restarted
- **WHEN** a monitor-only agent with `MACHINATOR_AGENT_ACT_UNITS=shop.service` receives `restart_unit` for
  `shop.service`
- **THEN** it runs `systemctl restart shop.service` and posts its output

#### Scenario: Another unit is asked for
- **WHEN** the same agent receives `restart_unit` for `nginx.service`
- **THEN** it runs nothing and posts one result with the error `refused: this agent is monitor-only`

#### Scenario: A terminal is still refused
- **WHEN** the same agent receives `open_terminal`, `self_update` or `deploy_application`
- **THEN** it runs nothing and posts one result with the same error

#### Scenario: The list without the switch
- **WHEN** the agent starts with `MACHINATOR_AGENT_ACT_UNITS` set and `MACHINATOR_AGENT_MONITOR_ONLY` unset
- **THEN** it exits with a usage error naming `MACHINATOR_AGENT_ACT_UNITS`

### Requirement: machinator docker-proxy serves a fixed read-only part of the Docker API

`machinator docker-proxy` SHALL serve HTTP on the one listening Unix socket systemd passes it (`LISTEN_FDS=1`, for its
own `LISTEN_PID`) and SHALL forward to Docker's socket, `--upstream PATH` (`MACHINATOR_DOCKER_PROXY_UPSTREAM`, default
`/var/run/docker.sock`). Started without exactly one passed socket (`LISTEN_FDS` unset, `0`, or `2` or more), with a
`LISTEN_PID` that is not its own, or with a socket that is not a Unix stream socket, it SHALL exit 2 with
`docker-proxy needs one unix socket from systemd`. The connection to Docker's socket SHALL be opened by
`internal/collect`, through the `collect.UnixSocket` dial the agent's own collector uses, so `systemctl`, `journalctl`
and the Docker socket are still reached from `internal/collect` and nowhere else; `internal/dockerproxy` holds the
listener, the table and the refusals. It SHALL open no other listener and no network connection, SHALL read no token and
no hub address, and SHALL take no other configuration.

It SHALL forward a request only when its method is `GET`, it carries no `Upgrade` header, and its path and query are one
of these rows, no query key given twice, the path matched whole and with no version prefix, `REF` being one path segment
that matches `^[A-Za-z0-9][A-Za-z0-9_.-]*$`:

| Path | Query keys allowed | What the agent uses it for |
|---|---|---|
| `/_ping` | none | whether Docker answers; the answer SHALL carry the header `Machinator-Docker-Proxy: read-only` |
| `/containers/json` | `all` | the container list; only the fields below SHALL be sent on |
| `/containers/REF/json` | none | inspect: exit code, health, restart count and restart policy; only the fields below SHALL be sent on |
| `/containers/REF/stats` | `stream`, which SHALL be present with the value `false`, and `one-shot` | one sample of a container's CPU, memory and network; without `stream=false` Docker would stream without end, so its absence is refused |
| `/containers/REF/logs` | `stdout`, `stderr`, `tail`, `since`, `follow` | a container's log, read or followed; a followed log SHALL be passed on as it arrives, with no buffering and no time limit |

The proxy SHALL send on, of a list answer and of an inspect answer, only what the agent's collector reads, and SHALL
drop every other field: it SHALL decode Docker's answer into the collector's own types in `internal/collect`,
`dockerContainer` and `dockerInspect`, and encode those again, so the two can never differ. Today that is, for each
element of the list, `Id`, `Names`, `Image`, `State`, `Status`, `Created`, `Labels` and `HostConfig.NetworkMode`; and
for an inspect, `RestartCount`, `State.ExitCode`, `State.Health.Status` and `HostConfig.RestartPolicy.Name`. So
`Config.Env`, `Config.Cmd`, `Config.Entrypoint`, `Config.Healthcheck`, `Config.Labels`, `Args`, `Path`, `Mounts`,
`State.Health.Log` and the list's `Command` never reach the agent's user. A list element's `Labels` are sent on because
the agent reports them, as it does on every host. A stats answer and a log SHALL be sent on as they are.

Every other request SHALL be answered `403` with the JSON body
`{"message":"refused by machinator docker-proxy: read-only"}`, and nothing SHALL be sent to Docker for it: any method
but `GET`, so every `POST`, `PUT`, `DELETE` and `HEAD`; any other path, so create, start, stop, restart, kill, remove,
rename, update, exec, attach, export, archive, top and changes of a container, images, pull and build, volumes,
networks, secrets, configs, swarm, nodes, services, tasks, plugins, events, info, version and system; a path with a
version prefix; a query key or value outside its row, a key given twice, or a stats request without `stream=false`; and
a request with an `Upgrade` header. A request body SHALL never be forwarded. Each refusal SHALL be logged with its
method and path and nothing else. When Docker cannot be reached, or a list or inspect answer does not decode, the proxy
SHALL answer `502` and send on nothing of it.

`deploy/install.sh agent --docker-proxy` SHALL write these two units, `NAME` being the agent's user and `BIN` its bin
directory:

```ini
# machinator-docker-proxy.socket
[Unit]
Description=machinator read-only Docker proxy (socket)

[Socket]
ListenStream=/run/machinator-docker-proxy.sock
SocketUser=root
SocketGroup=NAME
SocketMode=0660
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
```

```ini
# machinator-docker-proxy.service
[Unit]
Description=machinator read-only Docker proxy
Requires=machinator-docker-proxy.socket
After=machinator-docker-proxy.socket docker.service
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
ExecStart=BIN/machinator docker-proxy
User=machinator-docker-proxy
Group=machinator-docker-proxy
SupplementaryGroups=docker
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateNetwork=yes
RestrictAddressFamilies=AF_UNIX
CapabilityBoundingSet=
ReadWritePaths=-/run/docker.sock
Restart=on-failure
RestartSec=5
```

The socket SHALL therefore be `/run/machinator-docker-proxy.sock`, owned by `root`, group `NAME`, mode `0660`: the
agent's user and root can open it and no other user can. The proxy's own process is the one piece that opens Docker's
socket; it SHALL run as `machinator-docker-proxy`, never as root, with the `docker` group given by the unit and not by
membership, and with no network. A proxy that ends at once five times within a minute SHALL be left `failed` by its
start limit, since a unit that is restarted for ever never becomes `failed` and so would never be reported.

#### Scenario: A proxy that cannot run is reported
- **WHEN** the proxy's program ends with an error each time it starts, on a host whose agent lists
  `machinator-docker-proxy.service` in `--units`
- **THEN** the unit is `failed` within a minute and the hub records `unit_failed` for it

#### Scenario: The container list is read
- **WHEN** the agent's user sends `GET /containers/json?all=1` to the proxy's socket
- **THEN** Docker's answer is passed on with its status

#### Scenario: An inspect answer is cut to what the agent reads
- **WHEN** `GET /containers/web/json` is sent and Docker's answer holds a secret in `Config.Env`, `Config.Cmd`,
  `Config.Entrypoint`, `Config.Healthcheck.Test`, `Config.Labels`, `Args` and `State.Health.Log`
- **THEN** the answer passed on holds `RestartCount`, `State.ExitCode`, `State.Health.Status` and
  `HostConfig.RestartPolicy.Name` and nothing else, and the secret nowhere

#### Scenario: A list answer is cut to what the agent reads
- **WHEN** `GET /containers/json?all=1` is sent and Docker's answer holds a secret in an element's `Command` and
  `Mounts`
- **THEN** each element passed on holds the eight fields above and nothing else, and the secret nowhere

#### Scenario: A stats request that would stream
- **WHEN** `GET /containers/web/stats` is sent with no query, with `stream=true`, or with `stream=false&stream=true`
- **THEN** each is answered `403`, and Docker receives no request

#### Scenario: Docker cannot be reached
- **WHEN** `GET /containers/json?all=1` is sent while nothing listens on Docker's socket
- **THEN** the answer is `502`

#### Scenario: A restart is refused
- **WHEN** `POST /containers/web/restart?t=10` is sent to the proxy's socket
- **THEN** the answer is `403` with `refused by machinator docker-proxy: read-only`, and Docker receives no request

#### Scenario: A read the agent does not make is refused
- **WHEN** `GET /containers/web/archive?path=/etc`, `GET /containers/web/export`, `GET /images/json`, `GET /volumes`,
  `GET /networks`, `GET /secrets`, `GET /swarm`, `GET /events`, `GET /info` or `GET /v1.44/containers/json` is sent
- **THEN** each is answered `403`, and Docker receives no request

#### Scenario: An exec is refused
- **WHEN** `POST /containers/db/exec`, `POST /exec/abc/start` or `GET /exec/abc/json` is sent
- **THEN** each is answered `403`, and Docker receives no request

#### Scenario: Started by hand
- **WHEN** `machinator docker-proxy` is run with no socket passed by systemd
- **THEN** it exits 2 with `docker-proxy needs one unix socket from systemd` and listens on nothing

#### Scenario: Another user on the host
- **WHEN** a user that is neither root nor in the agent's group opens `/run/machinator-docker-proxy.sock`
- **THEN** the connection is refused by the socket's mode
