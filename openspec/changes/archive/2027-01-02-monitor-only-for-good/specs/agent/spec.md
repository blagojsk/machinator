## RENAMED Requirements

- FROM: `### Requirement: A monitor-only agent runs no command but the log kinds`
- TO: `### Requirement: The agent runs no command but the log kinds`

## MODIFIED Requirements

### Requirement: The agent runs no command but the log kinds

The agent SHALL answer every command kind other than `unit_logs`, `container_logs`, `stream_unit_logs` and
`stream_container_logs` with exactly one result whose error is `refused: this agent is monitor-only`, and SHALL run
nothing for it. The refusal SHALL apply on the queued path and on the streaming path alike, and in SSH mode, where the
hub runs the agent's own code. No setting SHALL change it: `MACHINATOR_AGENT_MONITOR_ONLY` and
`MACHINATOR_AGENT_ACT_UNITS` are accepted and ignored (see the `configuration` spec). The error text SHALL NOT change,
since a hub of an earlier release reads it to tell this refusal from a failure. The sections of this spec that say how
another kind runs describe code that no command reaches any more.

When it starts, the agent SHALL reopen no relay tunnel an earlier release left recorded. It SHALL still confirm or undo
an update that an earlier release carried out, as "Self-update downloads, verifies and swaps in its own binary, then
confirms itself after restart" says for a start that finds the marker.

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

### Requirement: The agent runs with least privilege and a narrow writable set

`deploy/machinator-agent.service` SHALL run the agent as root with `ProtectSystem=strict`, and the Docker socket, the
systemd bus socket and `StateDirectory=machinator` SHALL be all it can write to: not its own binary, since it updates
nothing. `deploy/machinator-hub.service`, the by-hand systemd path for
the hub, SHALL harden the same way under its own unprivileged user; its header comment is where that user is
given write access to `/usr/local/bin` too, since `hub update` needs it.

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
| any act on a unit | never: the agent refuses it, and systemd authorizes nothing for its user |

#### Scenario: A host deploys an application
- **WHEN** a host's agent receives `deploy_application`
- **THEN** it refuses, so the host needs neither `git` nor `docker compose` for machinator

#### Scenario: The agent cannot replace its own binary
- **WHEN** the agent runs under `deploy/machinator-agent.service`
- **THEN** `/usr/local/bin` is read-only to it

#### Scenario: A watched host's agent holds no root
- **WHEN** an agent installed with `--user machinator-agent` is running
- **THEN** `systemctl show machinator-agent -p User` answers `machinator-agent` and the process has no capability
- **AND** its report carries the unit states, the timer rows and the host's metrics
- **AND** it carries containers only on a host installed with `--docker-proxy`, and `id -nG machinator-agent` never
  names `docker`

### Requirement: install.sh agent takes its paths, its lists, the monitor-only switch and a token on standard input

`deploy/install.sh agent` SHALL accept `--bin-dir DIR` (default `/usr/local/bin`), `--config-dir DIR` (default
`/etc/machinator`), `--units LIST`, `--timers LIST`, `--certs LIST`, `--monitor-only`, `--no-start`, `--user NAME`,
`--act-units LIST` and `--docker-proxy`, and SHALL write the unit with `ExecStart=<bin-dir>/machinator agent`,
`EnvironmentFile=<config-dir>/agent.env`, and a `ReadWritePaths` that leaves out the bin directory. Every install SHALL
be a monitoring one: `--monitor-only` is accepted and changes nothing. It SHALL write `MACHINATOR_AGENT_UNITS`,
`MACHINATOR_AGENT_TIMERS`, `MACHINATOR_AGENT_CERTS` and `MACHINATOR_AGENT_MONITOR_ONLY=true` into `agent.env`, the last
for an older binary put back in place, refusing a value that holds whitespace, a quote, a backslash or `$`. `--token -`
SHALL read the token from the first line of standard input, and `--env-file PATH` SHALL read `MACHINATOR_AGENT_TOKEN`
and `MACHINATOR_GITHUB_TOKEN` from the `NAME=value` lines of a file, the two being exclusive with `--token`, so that no
token is on any command line, `/proc` included. Its own downloads SHALL carry the GitHub token to `curl` on standard
input (`curl -K -`) and to `wget` in a configuration file of mode 0600 (`wget --config`) that it removes afterwards, and
SHALL refuse the token when the only downloader is a `wget` that cannot read one.

When neither `--token` nor the `--env-file` file gives `MACHINATOR_AGENT_TOKEN`, the installer SHALL write the value the
existing `<config-dir>/agent.env` holds, and SHALL print it nowhere. When that file is missing or holds an empty value,
it SHALL exit 2 with
`no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file; <config-dir>/agent.env holds none` and change
nothing, unless `--no-start` is given, in which case it SHALL write `MACHINATOR_AGENT_TOKEN=` with an empty value.

With `--no-start`, the installer SHALL install the binary, write `agent.env` and the unit and run
`systemctl daemon-reload`, and SHALL NOT enable, start or restart `machinator-agent`; it SHALL end by printing
`machinator-agent is installed and was not started`. Without `--no-start` it SHALL restart an active unit and
enable and start an inactive one, as before.

`--user NAME` SHALL require exactly one of `--docker none` and `--docker-proxy`, and SHALL exit 2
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
`0755 root:root`. Without `--user` the unit SHALL run as root and `agent.env` SHALL be `0600 root:root`.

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

`--act-units LIST` SHALL print `--act-units is ignored: machinator only monitors` on standard error and change nothing
else: no list is written into `agent.env` and no polkit rule is written. Every install, one without `--user` among them,
SHALL remove each `49-*.rules` file in `/etc/polkit-1/rules.d` that an earlier version of this script wrote, so that no
user of an earlier install keeps a right, and SHALL touch no other rule.

`--relay` SHALL print `--relay is ignored: machinator only monitors` on standard error and prepare no relay: no user, no
directory and no sshd block. What an earlier install prepared SHALL be left for a person to remove, and the message
SHALL say so when the `machinator-relay` user exists.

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
- **WHEN** a host an earlier version installed with `--user a --docker-proxy --act-units shop.service`, its proxy
  switched on, is installed again with `--user b --docker-proxy`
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

## REMOVED Requirements

### Requirement: A monitor-only agent may act on named units

**Reason**: machinator only monitors; an exception for named units is a setting that lets an agent change its host.
**Migration**: restart those units by other means. `MACHINATOR_AGENT_ACT_UNITS` is accepted and ignored, and the next
install removes the polkit rule.
