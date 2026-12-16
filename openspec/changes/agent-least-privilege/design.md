## Context

A watched host should run machinator's agent with as little power as the job allows. Today the agent's unit runs as
root, Docker is all or nothing, and a monitor-only agent can act on no unit at all. This design narrows each of them
without adding a command kind, a route, a table or a migration, and without a dependency.

Rules it leans on: a service never runs as root and its env file is `0640 root:<user>`
(`standards/docs/deploy.md`, "Services"); no agent sets a key or secret on a host (`.claude/rules/core.md`,
"Secrets"); the agent only ever connects out, a token is shown once and stored as its SHA-256, and
`model.CommandKind` is the whole vocabulary (`CLAUDE.md`).

## 1. A dedicated user

`install.sh agent --user NAME` installs the agent under a system user with its own group, no home, a nologin shell and
a locked password. Its only other group is `systemd-journal`, given by the unit's `SupplementaryGroups=`, never by
membership. It is never in `docker`, `adm` or `sudo`, and no sudoers entry names it. The unit carries `User=`,
`Group=`, `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`, `StateDirectory=` and
`Restart=always`; no capability is added. `agent.env` is `0640 root:NAME`.

The installer keeps one unit text, byte-identical to `deploy/machinator-agent.service`, and rewrites named lines of
it, as it already does for the paths; `--user` is one more such rewrite. Rejected: a second unit file, which
`make install-check` would have to keep in step.

What cannot run without root has its narrowest form: another user's listening socket needs `CAP_SYS_PTRACE` over the
whole host, so the listener is reported with `PID` 0 and its port and address; Docker's socket cannot be given
narrowly at all, so the agent's user never gets it (below).

## 2. Docker, read-only

The agent may read containers and may change nothing in Docker; its user is never in the `docker` group and never
opens Docker's own socket. `machinator docker-proxy` is a subcommand of the binary the host already has, about 200
lines over the standard library's HTTP server. It listens on a Unix socket systemd hands it, `0660 root:NAME`, opens no
port, runs as its own system user with `PrivateNetwork=yes` and an empty capability set, and passes on exactly five
`GET` requests the collector sends (`/_ping`, `/containers/json?all=1`, `/containers/ID/stats`,
`/containers/ID/json`, `/containers/REF/logs`), answering 403 to everything else.

- **Why not a packaged proxy.** It would listen on TCP, where a port is open to every local user; it is read-only
  by method, not by path, so `/containers/ID/archive` and `/export` pass; and it hands an inspect answer through whole,
  with every container's environment and command line.
- **The field allowlist is the collector's own types.** The proxy decodes a list answer into `[]dockerContainer` and
  an inspect answer into `dockerInspect` and encodes those again, so what the agent can see is exactly what it reads.
- **Docker's socket is still reached from `internal/collect` and nowhere else.** The proxy's request to Docker is a
  function in `internal/collect`; `internal/dockerproxy` never names the socket.
- **The agent never reads Docker's own socket, by three means.** Its user is not in `docker`; `--user` refuses any
  `--docker` value but `none`, and `--docker-proxy` writes the proxy's path itself; and
  `MACHINATOR_AGENT_DOCKER_READ_ONLY=true` makes the agent use a socket only when its ping carries the header
  `Machinator-Docker-Proxy: read-only`, which Docker's daemon never sends. The check sits in `collect.Docker`'s one
  request function, since the log kinds reach `Logs` and `Tail` without a ping.
- **Actions on containers fail twice.** `--user` requires `--monitor-only`, which refuses the container and stack
  kinds, `prune`, `open_terminal` and `configure_engines`; the proxy's 403 is the second wall.

Limits: any user of the organization can read the log of every container on a host with the proxy, since the log
kinds have no container allowlist; leaving `/containers/REF/logs` out of the proxy's table closes it at the price of
container logs on the hub. A database engine's figures read through `docker exec` are unavailable there.

## 3. Acting on named units

Today a monitor-only agent refuses every action. Two layers narrow that, and both must agree:

- **The agent.** `MACHINATOR_AGENT_ACT_UNITS` names exact units; a monitor-only agent runs `restart_unit`,
  `start_unit` and `stop_unit` for those and refuses everything else. The `act` scope and the `action` event naming the
  actor still hold.
- **The host.** `install.sh agent --act-units` writes one polkit rule: the agent's user, the action
  `org.freedesktop.systemd1.manage-units`, one of the names, and the verb `start`, `stop` or `restart`.

Polkit, not sudoers: the rule requires `NoNewPrivileges`, under which `sudo` gains nothing, and a sudoers wildcard
matches extra arguments. Exact names, not the `--units` globs. `enable` and `disable` are left out because systemd asks
polkit about unit files as a whole. The rule needs polkit 0.106 or later.

## 4. The installer and the token

`--no-start` splits the file writes from the start, so placing the token and starting the unit are steps of their
own. Giving no agent token by `--token` or `--env-file` keeps the token `agent.env` already holds, so an upgrade or a
changed list handles no secret. `machinator host rotate` gives an agent host a new token and ends the old one, and
`machinator host add --check` says whether a host can be added and adds nothing.

## Risks

- The proxy is the one root-equivalent piece, so it is kept small: one socket only the agent's user and root can open,
  a fixed table, no token and no network.
- A host with an older polkit gets no `--act-units`.
