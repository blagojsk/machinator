## Status

Planned, not built. The owner asked for an agent that can watch a shared host without root ("read only access for
docker"), and decided on 2026-12-14, in chat, that Docker may be read through a read-only proxy and never through its
own socket ("Yes, read-only Docker"). Nothing in this change is built and no migration, route, tool or table is added.

## Why

**What it builds on.** The alerting shipped with `fleet-self-monitoring` (archived 2026-12-10): the agent's unit
allowlist (`--units`), its timer rows (`--timers`), the monitor-only switch (`--monitor-only`), `install.sh agent`
with `--bin-dir`, `--config-dir` and `--token -`, and the hub's `unit_failed`, `host_offline` and `timers_unknown`
alerts. What is missing is a way to run the agent with little power:

- **The agent's unit runs as root.** A service runs as its own user and its env file is `0640 root:<user>`
  (`standards/docs/deploy.md`, "Services"). The shipped unit has no `User=`, and nothing in the installer creates one.
- **Docker is all or nothing.** The agent reads containers from Docker's own socket, and whoever can open that socket
  is root. Nothing gives a watched host's agent the container list without it.
- **The agent is all or nothing.** Monitor-only refuses every action; without it the agent also opens a terminal,
  deploys and updates itself. Restarting one named unit through the hub, and nothing more, cannot be expressed.
- **`host add` prints the token after a line that is not the token**, while `install.sh agent --token -` reads the
  first line of standard input, and no agent may set a secret on a host (`.claude/rules/core.md`, "Secrets").
- **A host token cannot be replaced.** A leaked one means removing the host, and its history with it.
- **`install.sh agent` does three production changes in one run**: it writes the files, places the token, and enables
  and starts the unit. An upgrade needs the token again, because `agent.env` is rewritten whole.

## What Changes

- **`install.sh agent --user NAME`** installs an agent under its own system user: `User=`, the `systemd-journal`
  group, never the `docker` group, its own state directory, `agent.env` `0640 root:NAME`. It requires `--monitor-only`
  and one of `--docker none` and `--docker-proxy`.
- **`machinator docker-proxy`**, a small read-only proxy of machinator's own in front of Docker: five `GET`
  endpoints, the ones the agent's collector calls, and a refusal for everything else, with a list or inspect answer cut
  down to the fields the collector reads. It listens only on a Unix socket systemd hands it, `0660 root:NAME`, opens no
  port, and reaches Docker's socket through `internal/collect`, as the repository's rule requires.
- **`install.sh agent --docker-proxy`** writes that proxy's socket and service units and its own system user, and
  points the agent at the proxy's socket with `MACHINATOR_AGENT_DOCKER_READ_ONLY=true`.
- **`MACHINATOR_AGENT_DOCKER_READ_ONLY` / `--docker-read-only`**: the agent uses its Docker socket only when the
  socket answers as that proxy.
- **`MACHINATOR_AGENT_ACT_UNITS` / `--act-units`**: a monitor-only agent may start, stop and restart the units this
  list names and no other, and `install.sh agent --act-units` writes the one polkit rule that lets its user do so. The
  command-kind vocabulary does not change.
- **`install.sh agent --no-start`** writes the binary, `agent.env` and the unit and reloads systemd, and neither
  enables, starts nor restarts `machinator-agent`.
- **`install.sh agent` with no agent token given** keeps the token an existing `agent.env` holds.
- **`machinator host add --check`** says whether a host can be added and adds nothing; **`machinator host rotate
  HOST --org ORG`** gives an agent host a new token, ends the old one and keeps the host.
- **Tests**: Go tests for the agent's gate, its read-only Docker switch, the proxy's allowlist and the two CLI
  commands; `deploy/install_token_test.sh` and `deploy/install_unit_test.sh` in `make install-check`.
- No command kind, route, MCP tool, table, column or migration is added, and `go.mod` does not change. `host rotate`
  writes the existing `hosts.token_hash` column.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agent`: the dedicated-user install, the units a monitor-only agent may act on, `--no-start`, the kept token, and
  the read-only Docker proxy with its installer flag.
- `cli`: `host add --check`, `host rotate` and the `docker-proxy` subcommand.
- `configuration`: `MACHINATOR_AGENT_ACT_UNITS`, `MACHINATOR_AGENT_DOCKER_READ_ONLY` and
  `MACHINATOR_DOCKER_PROXY_UPSTREAM`.
