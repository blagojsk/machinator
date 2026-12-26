## MODIFIED Requirements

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
switched on in a step of its own. When the proxy's socket is already active and either unit's text changed, it SHALL
restart the socket, whose group is otherwise the one it was opened for; it SHALL say whether the proxy is off, was
restarted or was left running. Any other install, one without `--user` among them, SHALL stop and disable both proxy
units when they exist and remove their two files, and SHALL leave the user `machinator-docker-proxy`.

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

## ADDED Requirements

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
