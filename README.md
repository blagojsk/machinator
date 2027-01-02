# machinator

[![license: Apache 2.0][apache-badge]](LICENSE)

[apache-badge]: https://img.shields.io/badge/license-Apache%202.0-green

Monitoring for a fleet of VPSes, built so that AI agents can read all of it. **It only monitors**: an agent reports and
sends logs, and nothing in machinator restarts, deploys, deletes or opens a shell on a host.

An **agent** on each host reports systemd units, Docker containers with their CPU, memory and network use, host
metrics including every mounted filesystem's usage, and the top processes by CPU and memory and every listening
port, to a **hub**. The hub keeps the history in PostgreSQL, turns state changes into events, runs HTTP uptime
checks, routes alerts to webhook, Slack, Discord, Telegram and email channels by kind, host and severity, and
exposes everything three ways: an HTTP API, an **MCP endpoint** for Claude Code, Codex CLI and Antigravity CLI,
and a dashboard. One static binary plays every role.

Support: [buy me a coffee](https://buymeacoffee.com/blagojsk)

```
$ machinator host add web-1
host web-1 added to default (id 3f9a1c2b)
token: 9d2c…                     # shown once; put it in /etc/machinator/agent.env on web-1

$ claude mcp add --transport http machinator https://hub.example.com/mcp --header "Authorization: Bearer <token>"
> "which units are failing across the fleet?"        # the agent calls list_hosts, list_units --state failed
> "why is nginx failing on web-1?"                   # unit_logs on web-1
```

The record of what exists is in [openspec/specs](openspec/specs), one capability per directory, and the planned work
in [openspec/changes](openspec/changes); the rules for changing either are in [CLAUDE.md](CLAUDE.md).

## How it fits together

- **Agent** (`machinator agent`): connects outbound only. Every 10 seconds it posts a full snapshot; a long-poll
  brings back requests for a log, the only four commands an agent runs (`unit_logs`, `container_logs` and the two that
  follow one). It refuses every other, whatever its settings say. No port is opened on a host.
- **SSH mode**: a host with nothing installed on it. The hub connects out over SSH, runs the same collectors
  itself and builds the same snapshot, so everything downstream cannot tell the two apart. No port is opened
  anywhere in either direction.
- **Hub** (`machinator hub`): the one process with state. It diffs each report against the last one, so a unit
  entering `failed`, a container leaving `running`, a mount crossing its own disk threshold or a host going
  silent becomes an **event**, and events drive alerts.
- **Stacks**: the containers carrying one Docker Compose project label are a stack — `running`, `partial` or
  `stopped` — whose going down is one `stack_degraded` event beside the container ones.
  Discovered applications from a compose project carry the same state.
- **Checks**: the hub probes URLs you register and records status and latency. A check may be bound to an
  application (`application` on `create_check` and `POST /api/checks`), and a failing one counts against it.
- **Application health**: every application, discovered application and stack carries a `health` of `healthy`,
  `degraded`, `down` or `unknown`, worked out when it is read from its containers (including a Docker
  `HEALTHCHECK`'s verdict, shown on each container), its bound checks and whether its hosts are reporting. A
  container turning `unhealthy` is one `container_unhealthy` event, and back is `container_healthy`.
- **Notification channels**: routes send a matching event to a webhook, Slack, Discord, Telegram or email
  channel by kind, host and severity.
- **Status pages**: a curated set of checks shown publicly at `/status/<slug>`, no token required, managed through
  an editor in the dashboard at `/status-pages`.
- **Alert rules**: a threshold on a host's metric — CPU, memory, disk or load — that fires and clears as an event
  on its own, without anyone polling for it.
- **Alerts**: a problem opens one and its end closes it. One whose end the hub never saw, a removed container's for
  instance, is closed by hand, and the hub refuses while the problem is still there. A container without a restart
  policy that is gone was a one-off and opens none.
- **API, MCP, dashboard**: thin views over the same service. AI agents get a mirror of the API's routes as tools. A
  tool that changes the hub's own records (a check, a channel, an alert rule, a tag) needs a token with the `act`
  scope and is an event naming the token. None changes a host. The `mcp` spec lists each tool, its scope and the route
  it mirrors. The endpoint also serves three resources a client can subscribe to (`machinator://fleet`,
  `machinator://events` and `machinator://hosts/{host}`).
- **Organizations**: every host, token and check belongs to one, and a token sees only its own. People sign in to
  the dashboard with an email and a password and can belong to several.
- **Projects, environments and applications**: those an earlier release made are still listed and can be removed, and
  decide what a member or a restricted token reaches. None can be made or changed. Tags still can, on them and on hosts.

## Requirements

- Linux hosts with systemd and, optionally, Docker (either mode reports absence of either, never an error).
  A host reached over SSH needs nothing installed beyond an account the hub can log in to.
- A PostgreSQL 19 database for the hub. The hub still runs on 18, which is no longer tested.
- A reverse proxy in front of the hub that terminates TLS (Caddy or nginx). The hub listens on plain
  HTTP on loopback.

## Install

`deploy/install.sh`, downloaded from the latest release and run as root, installs either role: it detects the
host's architecture, downloads and checksums the release binary, and wires up a systemd unit (agent) or a Docker
Compose stack (hub). Re-running it with new arguments is how you reconfigure or upgrade — it owns no state beyond
what it writes to disk.

### Hub

```bash
curl -fsSL https://github.com/blagojsk/machinator/releases/latest/download/install.sh \
  | sh -s -- hub --install-docker
```

Prints the two steps left: a TLS-terminating reverse proxy in front of `127.0.0.1:8080`, and bootstrapping an
organization, since the dashboard has no shared password — `machinator admin add`, then `org add`, `user add
--org` and `host add --org`, each run with `docker compose -f /opt/machinator/compose.yml exec hub machinator
...`. Drop `--install-docker` if Docker and the compose plugin are already there.

```bash
docker compose -f /opt/machinator/compose.yml exec hub machinator admin add --email you@example.com --name "You"
docker compose -f /opt/machinator/compose.yml exec hub machinator org add acme
docker compose -f /opt/machinator/compose.yml exec hub machinator user add --org acme \
  --email you@example.com --name "You" --role owner
docker compose -f /opt/machinator/compose.yml exec hub machinator host add web-1 --org acme
```

`admin add` creates the platform operator — it sees every organization on `/admin` and belongs to none.
`user add` (prints a generated password once) is the account you actually sign in to the dashboard with; a fresh
database has one organization, `default`, so `--org` may be left out on every one of these commands until you add
a second with `org add`. Management commands run the same way against a hand-run hub, through
`docker compose ... exec hub machinator ...` or from a local binary pointed at the same `MACHINATOR_DATABASE_URL`
with the container's port published to the host.

By hand instead of the installer: copy `deploy/compose.yml` and `deploy/compose.env.example` (as `.env`, edited —
it needs at least a `POSTGRES_PASSWORD` and a `POSTGRES_HUB_PASSWORD`, the second of letters, digits and `. _ ~ -`
only) to `/opt/machinator`, then `docker compose up -d`; or run `machinator hub`
directly as systemd unit `machinator-hub` (`deploy/machinator-hub.service`) against an `/etc/machinator/hub.env`
made from `deploy/hub.env.example` (`MACHINATOR_DATABASE_URL` required) — either way, give the hub an ordinary
PostgreSQL role rather than a superuser: PostgreSQL puts superusers outside row-level security, the second of
the two things that keep one organization's rows away from another's. The hub checks this itself at startup and
refuses to run as a superuser or a role with `BYPASSRLS`; `MACHINATOR_HUB_ALLOW_BYPASSRLS=1` overrides it, for a
development database only.

The Compose file does this itself. `POSTGRES_USER` is the image's superuser, which the backup dumps as; the
`db-role` service runs on every `up`, creates `machinator_hub` (neither a superuser nor `BYPASSRLS`), makes it the
database's owner and hands it whatever the superuser owns in the schema, and the hub connects as that role. A
Compose install from before `db-role` is repaired by running the installer again with the flags it was first given,
which adds `POSTGRES_HUB_PASSWORD` to its `.env` and keeps every line you added; by hand, copy the new
`compose.yml`, add that line and run `docker compose up -d`. Until the line is there compose refuses every command
on the file, the backup's included.

The Compose file runs PostgreSQL 19, whose image refuses to start on the data an 18 wrote. Running the installer again
with the flags it was first given moves that data: it stops the hub, copies every database and role into a new 19 data
directory, compares the row count of every table and starts the hub on 19. If a step fails or the connection drops, the
old compose file, `.env` and database come back. A connection that drops once the copy is in place no longer stops the
move. Settings changed inside the database server itself (`postgresql.conf`, `pg_hba.conf`, `ALTER SYSTEM`) are not
copied. It needs free disk space for about three times the database. The 18 data stays in the volume, and the installer
prints the command that deletes it. An install made by hand moves the same way, with `install.sh hub --dir` naming the
directory that holds its `compose.yml` and `.env`; without that, keep the `postgres:18-alpine` image lines in your
`compose.yml`.

A hub that runs as a systemd unit uses a PostgreSQL you installed, which you upgrade yourself. The databases
an earlier release created for your applications keep the version they were created with.

### Project access

A member below `admin` reaches only the projects they hold a grant on, at the weaker of their organization role
and the grant's. An owner or admin opens `/settings/members` to grant a project to a member (`admin`, `operator` or
`viewer`), revoke it, and invite a person by email. `machinator user invite --email E --role R [--org ORG]` does
the same from the hub's host (with `--smtp-url` and `--public-url` it also emails the link): it prints a seven-day
link once, which opens `/invite/<secret>` where the person
chooses a password (an existing account signs in first and accepts as the same address). An organization that uses
no grants is unchanged for its owners and admins; an `operator` or a `viewer` sees no project until granted one.
Reading the logs of a container needs the container's project, and a container of no project needs access to every
project. Through the API, the
tools `list_project_members`, `grant_project_access` and `revoke_project_access` do the same.

**Rolling back to an older release.** A release before project access ignores project restrictions and grants, so
a restricted token would reach everything. Before re-running `deploy/install.sh` to move to an older release, read
`machinator token list` and revoke every token with a project with `machinator token revoke ID`.

**Rolling back past OAuth.** A release before OAuth sign-in treats a token a person consented to as an
organization-wide static one, which would give it the reach of its whole organization. Before installing an older
release, revoke every token `machinator token list` shows with a client, using `machinator token revoke ID`.

### Each host

```bash
curl -fsSL https://github.com/blagojsk/machinator/releases/latest/download/install.sh \
  | sh -s -- agent --hub https://hub.example.com --token <token>
```

The token comes from `machinator host add <name> --org <org>`, run on the hub. The host appears on the dashboard
within one report interval. `host add <name> --org <org> --check` says whether the host can be added (the name is
free, and the plan allows one more where plans are enforced) and adds nothing. A token that has leaked is replaced
with `machinator host rotate <name> --org <org>`: it prints the new token once, the old one is refused from then on,
and the host keeps its history. An SSH host has no token to rotate.

The installer keeps the token `agent.env` already holds when it is given none, so an upgrade or a changed setting
needs no secret. Every other setting is written from the flags of that run, so repeat them all:

```bash
curl -fsSL https://github.com/blagojsk/machinator/releases/latest/download/install.sh \
  | sh -s -- agent --hub https://hub.example.com
```

`--no-start` writes the binary, `agent.env` and the unit and reloads systemd, and neither enables, starts nor
restarts `machinator-agent`; a running agent keeps the old binary until it is restarted. It is also the one case in
which there may be no token at all: `agent.env` then holds an empty one.

### A watched host, under its own user

A host that is only watched needs no root. `--user NAME` runs the agent as a system user of its own, created when it
does not exist, in its own group only and never in the `docker` group, with `agent.env` `0640 root:NAME`. It needs
one of `--docker none` and `--docker-proxy`. To keep the token off every command line, download
the script, run it, and paste the token when it waits for it:

```bash
curl -fsSLO https://github.com/blagojsk/machinator/releases/latest/download/install.sh
sudo sh install.sh agent --hub https://hub.example.com --token - \
  --docker none --user machinator-agent
```

To upgrade it, run the same command without `--token -`: the token is kept.

Such an agent reports unit states, timers, journals, host metrics, OS updates and certificates. It reports the
process behind a listening port only for its own processes; every other listener has PID 0.

**Containers, read-only.** `--docker-proxy` in place of `--docker none` lets the agent read containers through
`machinator docker-proxy`, never through Docker's own socket. The installer writes the proxy's user and its socket
and service units, and starts neither:

```bash
sudo sh install.sh agent --hub https://hub.example.com --user machinator-agent --docker-proxy
sudo systemctl enable --now machinator-docker-proxy.socket
sudo systemctl restart machinator-agent
```

The proxy runs as `machinator-docker-proxy`, with the `docker` group given by its unit, no network and one socket,
`/run/machinator-docker-proxy.sock`, which only root and the agent's group can open. It passes on five `GET`
requests (ping, the container list, inspect, one stats sample and logs), cuts a list and an inspect answer to the
fields the agent reads, so no container's environment or command line reaches the agent, and answers 403 to
everything else. Logs are passed on as they are, so anyone in the organization can read the log of every container
on that host. Installing again, as for an upgrade, restarts a proxy that is on. `machinator docker-proxy
[--upstream PATH]` is started by systemd only; run by hand it exits 2.
List `machinator-docker-proxy.service` in `--units` to hear when it fails: without it the agent only stops showing
containers. A proxy that ends five times within a minute is left failed; `sudo systemctl reset-failed
machinator-docker-proxy.service` and a restart of its socket bring it back.

An install without `--docker-proxy` stops and removes the proxy's units, and one without `--user` returns the agent to
root. A user that exists already must be in its own group only.

By hand instead: build the Linux binaries from a checkout (Go 1.27) with `make linux`
(`dist/machinator-linux-amd64` and `dist/machinator-linux-arm64`), then copy the binary,
`deploy/machinator-agent.service`, and an `/etc/machinator/agent.env` made from
`deploy/agent.env.example` (`MACHINATOR_HUB_URL` and `MACHINATOR_AGENT_TOKEN` set)
to the host, and `systemctl enable --now machinator-agent`. `machinator` also answers to `mach`, a shorter alias;
`make build` and `make install` create it as a symlink alongside the binary, and both install paths above do the
same on the host.

### Agent image

For a container-first host, or one already managed by another tool, run the agent as a container instead of
installing a binary. `--root`, `--proc-root` and `--etc-root` point the collectors at the host filesystem mounted
read-only at `/host`; `--pid=host` and `/run/systemd` mounted (not just the D-Bus socket — see `Dockerfile.agent`)
are what let `systemctl` read the host's real systemd. Every release publishes the image, for linux/amd64 and
linux/arm64, at the release's version and as `latest`.
An image's tag has no `v`: release `v0.34.2` is the image tag `0.34.2`.

```bash
docker pull ghcr.io/blagojsk/machinator-agent:<version>
```

```bash
docker run -d --name machinator-agent --restart unless-stopped \
  --pid=host \
  -v /:/host:ro \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /run/systemd:/run/systemd:ro \
  -v /var/log/journal:/var/log/journal:ro \
  -e MACHINATOR_HUB_URL=https://hub.example.com \
  -e MACHINATOR_AGENT_TOKEN=<token> \
  -e MACHINATOR_AGENT_ROOT=/host \
  -e MACHINATOR_AGENT_PROC_ROOT=/host/proc \
  -e MACHINATOR_AGENT_ETC_ROOT=/host/etc \
  ghcr.io/blagojsk/machinator-agent:<version>
```

The image reports no `os_updates` (pending and security updates, a required reboot): it carries no Ubuntu
`apt-check`, so only an agent installed on the host reports them.

Verified against a real systemd host: host metrics, Docker containers and systemd units all came
back correct through this exact set of mounts and flags. Without a host systemd — `docker run` against OrbStack's
own minimal Docker engine, say — the agent runs fine and reports host metrics and containers; the systemd
collector fails closed (an empty unit list, one warning logged per interval), exactly as it does on any host
where `systemctl` is missing.

### SSH mode

A host the hub can reach over SSH needs nothing installed on it. Instead of the host connecting out to the hub,
the hub connects out to the host, holds one connection open, and runs the same collectors itself — `/proc` and
`/etc` through one command per interval, `systemctl` and `journalctl` through sessions of their own, and the
Docker socket through a stream forwarded over the same connection. What it builds is the report an agent would
have posted, so units, containers, metrics, processes, listeners, events and alerts all behave exactly as they do for an
agent host, and it refuses what an agent refuses. No port is opened anywhere: both modes only ever
connect outwards.

```bash
mach host add web-2 --ssh deploy@web-2.example.com --key /etc/machinator/id_ed25519
mach host list          # MODE says agent or ssh
```

No token is printed, because an SSH host presents none. The hub reads the private key from the path you gave, on
the hub's own filesystem, each time it connects; the key is never stored in the database. The remote host's
public key is pinned on the first successful connection and verified on every one after it. A host that presents
a different key is refused, marked offline and raises a `host_key_changed` event — reinstall a host and it stays
refused until you say so:

```bash
mach host ssh-trust web-2   # forget the pin; the next connection pins what the host presents
```

DSA (`ssh-dss`) keys are refused, as the key file and as the host's own key.

The account needs to read `/proc` and `/etc` for metrics, run `systemctl` and `journalctl` (the `systemd-journal` group)
for units and their logs, and belong to the `docker` group for containers. That group is as good as root, so leave it
out where containers need not be watched. A missing
piece is reported as absence, never as an error, exactly as it is for the agent.

A host another deployment tool already runs containers on shows that tool's applications, not bare containers,
read from whatever labels it already leaves behind — Docker Compose's own project label by default, or a custom
one set with `--app-labels`. An application that runs as a systemd service is listed once the hub is told which services
are applications, since a backup is a service too: `--app-units shop-api.service,billing.service`, on the hub, for
every host. A name may be a glob, which takes in everything it matches: `shop-*.service` would list
`shop-backup.service` as an application that is down between its runs. A name systemd prints with a backslash, such as
`dev-a\x2db.service`, is given as printed, here and in an agent's `--units`; in a systemd environment file it stands in
single quotes, or the backslash is lost.

### AI agents

Create a token, then register the endpoint with your client:

```bash
machinator token create --name claude --org <org> --scopes read,act   # omit act for a read-only token
machinator token create --name ci --project shop --scopes read,act    # restricted to one project
```

A token with `--project` reaches that project and nothing else, and every organization-wide write (checks, channels,
routes, alert rules, snoozes, status pages) is refused.

| Client | Configuration |
|---|---|
| Claude Code | `claude mcp add --transport http machinator https://hub.example.com/mcp --header "Authorization: Bearer <token>"` |
| Codex CLI | `[mcp_servers.machinator]` in `~/.codex/config.toml` with `url` and an `Authorization` header |
| Antigravity CLI | `.agents/mcp_config.json` with `serverUrl` and `headers` |

**Connecting without a pasted token.** With `MACHINATOR_HUB_PUBLIC_URL` set, the hub is also an OAuth authorization
server for MCP clients. Add the server without a header, as `claude mcp add --transport http machinator
https://hub.example.com/mcp`, and the client discovers the hub from its 401, registers itself and opens the
dashboard's consent page, where you sign in, choose the organization and approve. Each approval is one grant that
reaches the projects you reach and no more, and a viewer is never given the `act` scope. The grants are listed on
`/settings/tokens` and in `machinator token list`, and are revoked there or with `machinator token revoke ID`. Without
the public URL the paths answer 404 and static tokens work as before.

## Updating

An agent is updated on its host: run `install.sh agent` again with the flags it was first given. The hub updates no
agent.

```bash
machinator hub update --version v0.3.1
```

`hub update` is the binary-install path's own update: it downloads, verifies and swaps the hub's binary, then prints the
`systemctl restart machinator-hub` to run; inside a container it prints the `docker compose pull && docker compose up
-d` to run instead. The hub rolls back to the previous binary on its own if the new one has not stayed healthy for two
minutes across as many as three restarts. `MACHINATOR_GITHUB_TOKEN` (get one with `gh auth token` if the GitHub CLI is
set up) is needed only with a private repository, or to lift GitHub's anonymous rate limit.

The hub applies the database migrations a new release carries when it starts. A deploy script of your own can apply
them before it swaps the binary, so a migration that fails stops the deploy while the old hub still runs:

```bash
MACHINATOR_DATABASE_URL=... ./machinator-new hub migrate    # "applied <file>" for each, or "no migration to apply"
```

Give it the URL the hub itself uses: what a migration creates belongs to the role that ran it, so a superuser is
refused, as at the hub's start. The old hub keeps running meanwhile, on the new schema until it is replaced, so take a
dump first. The command waits for a hub that is migrating at that moment, but a migration that waits more than 10
seconds for a table fails, because the running hub's queries queue behind it: do not run it during a dump, and run it
again if it fails that way. It goes on from the migration that failed. When the connection is lost during a commit, no
"applied" line is printed and the error names the migration: the table `schema_migrations` says whether it was applied,
and another run applies it only if it was not.

### Upgrading to 2.0

1.0.0 refused every act. 2.0 removes the features behind the refusals. Coming from a release before 1.0.0, do what
the next section asks for first; 2.0.1 may then be installed directly. 2.0.0 was never published.

**Before upgrading**, while the older release still has the commands, remove the cloud and tunnel credentials, git
sources, registries, storage targets and variables you have, or revoke them at the provider. 2.0 has no command for
it. What you leave stays in the database, encrypted, and the hub needs its secrets key until `machinator secrets
retire`, since 2.1, [discards it](#retiring-the-key).

**What is gone**, from the dashboard, the API, MCP and the command line:

- starting, stopping and restarting units, containers and stacks, cleanups, terminals, and updating an agent from the
  hub;
- deploys, rollbacks, builds, deploy webhooks, previews, domains, proxies, wildcard domains, tunnels, runtime settings,
  variables, git sources and registries;
- managed databases, their backups and storage targets, scheduled tasks, runbooks and cloud servers;
- engine metrics (PostgreSQL, nginx) and new alert rules on one. A stored rule on one is listed, never fires and can be
  removed;
- making or changing a project, an environment or an application. Those you have are listed and can be removed, also
  one that had a preview.

A removed route answers 404, or 405 where another method of its path stays; a removed tool is unknown; a removed command
exits 2. An AI client keeps the tools it listed before: reconnect it, or have it list them again.

**Ignored settings.** The agent's `--monitor-only`, `--act-units`, `--deploy-root` and `--backup-root` and the hub's
`--installer-url`, with their environment variables, are still accepted and do nothing. Each one that is set is named
once in the log, `--monitor-only` only where it is set to `false`. `compose.yml` no longer passes
`MACHINATOR_HUB_INSTALLER_URL` on, so in a container the hub does not see it.
`install.sh` ignores `--with-pack` with a warning.

**Order, and going back.** Upgrade the hub or the agents first: either works with the other on 1.0.0. Going back to
1.0.0 needs nothing but installing it, since no table changed.

**On the hosts nothing is touched**: containers, the proxy and tunnels keep running, and the files below the old deploy
root (`/var/lib/machinator/apps`) and backup root (`/var/lib/machinator/backups`) stay, and so does
`/usr/local/bin/pack`, which an earlier `--with-pack` installed and is yours to remove. Look in the backup root on each
host that backed up a database: a backup that was killed may have left an `env-*` directory, which holds a database
password, or a `run-*` directory, which holds a dump. 1.0.0's agent deleted an `env-*` directory when it started and
2.0's does not, so delete them by hand. `/var/lib/machinator/apps/tunnel` may hold an `env-*` directory too, with a
tunnel's connector token.

### Upgrading from a release that could act

Earlier releases also deployed applications, restarted units and containers, ran proxies, tunnels, databases and their
backups, tasks, runbooks and terminals, and created servers. From 1.0.0 on, none of it is done. Before upgrading:

1. Move what you still need elsewhere. **Managed database backups stop**, and so do scheduled tasks, cleanups and
   deploys from a push. Engine metrics (PostgreSQL, nginx) stop too, and an alert rule on one no longer fires.
2. Turn previews off on every application (`machinator app preview settings PROJECT ENV APP --disable`) and wait until
   `machinator app preview list PROJECT` is empty: afterwards nothing removes them from the host.
3. Clear `/admin/stacks` if it lists anything: each row is a container that still has a secret on its command line, and
   cannot be re-applied afterwards. Do it before the next step: removing a tunnel's credential takes its row off that
   page, and leaves the container as it is.
4. Delete the cloud servers and detach the tunnels you no longer want, and wait until no server is `creating` or
   `deleting`: one that still is will be marked failed, and may go on existing, and costing, at its provider. Then
   remove the cloud and tunnel credentials. 1.0.0 can still take them off the hub afterwards; 2.0 cannot.
5. Update the agents first, while the older hub can still do it, with `machinator fleet update --version <v> --hub
   <url> --token <token>`. Then update the hub. An agent left behind is asked for nothing but logs by the new hub, and
   would still obey another.

What already runs on a host keeps running: containers, the proxy, `cloudflared`, databases. machinator only stops
managing them, and removing a project or an application removes its records alone. A tunnel an agent held open to a
relay ends when that agent restarts; the `machinator-relay` user, its home and its `sshd` block on the relay are yours
to remove, and so is `/var/lib/machinator/apps/tunnel/relay.json` on the other host, which holds that tunnel's private
key. `install.sh agent` removes the polkit rule an earlier `--act-units` wrote.

**Going back to a release before 1.0.0.** That hub runs on this database as it is, but every schedule that came due
meanwhile then runs at once. An agent goes back with the older release's own `install.sh`, run without `--monitor-only`
if it is to act again: swapping the binary alone leaves `MACHINATOR_AGENT_MONITOR_ONLY=true` in `agent.env`, a unit that
cannot write its own binary and no polkit rule.

Beyond the per-host tools, `fleet_overview`, `incident_summary` and `anomalies` answer fleet-wide questions in one
call each, and threshold alert rules — `list_alert_rules`, `create_alert_rule`, `delete_alert_rule` — turn a
metric crossing a threshold into an event without anyone polling for it.

## Backing up the hub

A hub you install yourself (`install.sh hub`, or the systemd unit by hand) is not backed up until you say so. Three
commands, run on the hub's own host and never by the hub, take the backup, hand a dump back and prove the newest one
restores:

```bash
machinator hub backup                    # pg_dump, encrypt, check, upload, prune
machinator hub restore [--key K] [--file NAME] > dump    # a dump, or a backed up file, on standard output
machinator hub restore-drill             # restore the newest dump into machinator_drill, count its tables, drop it
```

They open no database connection of the hub's own: the hub's role is bound by row-level security and cannot read every
organization's rows for a dump. `pg_dump` runs where PostgreSQL is, as a role that is not bound: inside the `db`
container of the hub's compose file (`MACHINATOR_HUB_BACKUP_SOURCE=compose`, as `MACHINATOR_HUB_BACKUP_DATABASE_USER`)
or as `postgres` on the host (`local`). Each dump is encrypted as it is written, in the format
`openssl enc -aes-256-cbc -pbkdf2 -iter 200000` reads, checked with `pg_restore --list`, uploaded as
`<prefix>hub-<UTC stamp>-<version>.dump.enc`, and objects of that shape older than `MACHINATOR_HUB_BACKUP_KEEP` are
pruned. No copy stays on the host. A credential that can write and list but not delete works: a failed prune is
reported and does not fail the run, and the bucket's own lifecycle rule can expire the dumps. A bucket with object
lock works, every upload carrying `Content-MD5`; such a bucket is versioned, so a prune only hides a dump, and a
lifecycle rule that expires noncurrent versions is what removes it once its retention has passed.

**What is backed up, and what is not.** The database, and every file listed in `MACHINATOR_HUB_BACKUP_FILES`, each
under the dump's own stamp as `...file-<base name>.enc`. List the file that holds `MACHINATOR_SECRETS_KEY`: the
installer lists the install's `.env`, and a hub whose secrets key is in a file of its own lists that file too. Without
it a restored database holds values nothing can open. A hub whose key was [retired](#retiring-the-key) lists no key
file. Run a backup after the key or its file is replaced. **The
passphrase is not backed up**: copy `/etc/machinator/hub-backup.key` off the host the day you install it, because every
dump is unreadable without it.

**Enabling it.** With the Compose install, add the flag to the installer; it writes the units, an environment file and
the passphrase, and enables nothing:

```bash
sudo install.sh hub --with-backup
sudoedit /etc/machinator/hub-backup.env        # the bucket, its endpoint and the two credentials
sudo systemctl enable --now machinator-hub-backup.timer machinator-hub-restore-drill.timer
```

By hand, copy `deploy/hub-backup/` to `/etc/systemd/system`, `hub-backup.env.example` to
`/etc/machinator/hub-backup.env` (mode 0600), and a passphrase of your own to `/etc/machinator/hub-backup.key` (mode
0600). The backup runs daily at 03:30 and the drill on the first of the month at 05:00, in the host's time zone. A
failed run writes a critical journal entry (`journalctl -t machinator-alert -p crit`). To be told, run a machinator
agent on that host with `--timers machinator-hub-backup.timer=26h`, so a run that never happened alerts, and, only where
its `--units` is already set, add `machinator-hub-*` to it so a failed run does: an empty `--units` reports every unit
already, and setting it to this one glob would drop all the others.

The version in a key is that of the binary that took the dump. Under Compose the binary on the host is replaced only
when the installer runs again, while `docker compose pull` moves the hub's image, so the key can name an older release
than the one that wrote the schema; the `MACHINATOR_VERSION` in the `.env` uploaded beside the dump is the image's.
A dump older than the previous release is restored by starting that older release on it first, and then updating.

**Restoring, Compose.** Stop the hub, restore into an empty database, put the secrets file back, start it:

```bash
docker compose -f /opt/machinator/compose.yml stop hub
docker compose -f /opt/machinator/compose.yml exec -T db dropdb -U machinator --if-exists machinator
docker compose -f /opt/machinator/compose.yml exec -T db createdb -U machinator machinator
machinator hub restore | docker compose -f /opt/machinator/compose.yml exec -T db \
  pg_restore -U machinator --no-owner --no-privileges -d machinator
machinator hub restore --file .env > /opt/machinator/.env    # on a new host; chmod 0600 it
docker compose -f /opt/machinator/compose.yml up -d
```

The restore leaves the superuser owning every table; `up -d` runs `db-role` before the hub, which hands them back
to the hub's role.

**Restoring, local.** The dump names the role that owns the tables, and it has to exist on the new server first:

```bash
sudo systemctl stop machinator-hub
runuser -u postgres -- createdb -O machinator machinator
machinator hub restore | runuser -u postgres -- pg_restore -d machinator
machinator hub restore --file hub.env > /etc/machinator/hub.env    # on a new host; chmod 0600 it
sudo systemctl start machinator-hub
```

`--key` names a dump other than the newest. Without machinator, any S3 tool fetches the object and `openssl` opens it:

```bash
openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass file:/etc/machinator/hub-backup.key \
  -in hub-20261214T033007Z-v1.9.0.dump.enc | pg_restore -d machinator
```

A database restored without its secrets file leaves a hub that refuses to start while the database holds anything
encrypted under the secrets key.

## Projects and applications

What an earlier release grouped and deployed. These commands open the database directly, like `host add`, so they work
whether or not the hub is running. Removing one removes records only, never anything on a host.

```bash
machinator project list
machinator app list --host web-1                             # what an earlier release deployed to a machine
machinator app remove storefront --project shop --env production
machinator tag add payments --kind application --target <application id>
```

## The secrets key

Second factors are encrypted with AES-256-GCM under keys derived from the hub's secrets key, and so is every credential
and variable an earlier release stored.

```bash
(umask 077; openssl rand -base64 32 > /etc/machinator/secrets.key)   # keep a copy off the host
export MACHINATOR_SECRETS_KEY_FILE=/etc/machinator/secrets.key
machinator secrets status                                    # the mode, the key's source, every key and its state
machinator secrets rotate                                    # a hub in wrapped mode: rotate the data key
```

The key is base64 of 32 bytes in a file (`MACHINATOR_SECRETS_KEY_FILE`, or `--secrets-key-file` on any command that
needs it). **Keep a copy of the key file's key off the host, for as long as any backup wrapped under it is kept:** a
restored dump opens nothing without it, and there is no other copy. A hub has one of two modes, and
`machinator secrets status` says which:

- **Direct**: the key is the master key, and every sealed value is encrypted under keys derived from it. A hub
  starts in this mode, with the key in `MACHINATOR_SECRETS_KEY` or in a key file. The environment variable still
  works, and the hub warns while it is set; a command line never carries a key.
- **Wrapped**: the hub keeps its data keys in its database, wrapped under the key file's key. A hub given a key file
  moves to this mode the first time it starts, without re-encrypting a row. From then on a hub or a command needs the
  key file, and the environment variable alone no longer opens anything. `machinator host list` and other commands
  that open no sealed value work without a key.

A rotation re-encrypts every sealed value, those an earlier release stored included, under a new data key, resumably,
while the hub serves. It has two forms, one for each mode, and each is refused in the other:

```bash
machinator secrets rotate                    # wrapped: start, continue or finish the data key's rotation
machinator secrets rotate --new-key $(openssl rand -base64 32)   # direct: stop the hub first
```

`--new-key` re-encrypts under a key you must then give the hub in `MACHINATOR_SECRETS_KEY` before it starts again, so
**the hub is stopped for it**. The wrapped form keeps the hub running: the previous data key is retired 24 hours after
the last row moved, and `secrets status` lists each key's generation, state and times, and the last error. A hub
rotates its own data key when `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` (for example `2160h`) is set and the active key
is that old; unset, it starts none and only finishes one a command began. The schedule needs a key file, and the hub
refuses it while `MACHINATOR_SECRETS_KEY` is still in the environment.

To replace the key file, by hand:

1. Place the next file beside the first, and give it to the hub: a second `LoadCredential=` line in the
   `secrets-key.conf` drop-in, and `MACHINATOR_SECRETS_KEY_NEXT_FILE` (`--secrets-key-next-file`) naming it. Then
   `systemctl daemon-reload`.
2. Restart the hub. It re-wraps its data keys under the next file and opens with either.
3. Move the next file over the first file.
4. Remove the next file's `LoadCredential=` line and its `MACHINATOR_SECRETS_KEY_NEXT_FILE` from the drop-in, then
   `systemctl daemon-reload`.
5. Restart the hub. It opens with the replaced first file alone.

A wrong next file is removed, with its pair in the drop-in, before the hub restarts with it. After that restart the
only way forward is steps 3 to 5, since the data keys are by then wrapped under it.

A Compose install stays in direct mode until its operator mounts a key file and sets `MACHINATOR_SECRETS_KEY_FILE`.

### Retiring the key

A hub needs a key only for second factors and for what a release before 2.0 stored. `machinator secrets retire` counts
what the key still seals in the whole hub, and changes nothing. With `--discard` it discards all of that for good, and
the hub then starts without a key:

- **The values**: variables, hook secrets, and the credentials of clouds, git sources, registries, tunnels, databases,
  storage and engine targets. Their rows stay, with an empty value. Revoke a credential at its provider first if it
  still works there.
- **Second factors that were begun and never confirmed**, every recovery code, and the hub's own data keys.

It refuses while anyone has a second factor on, and names them: each switches it off at `/settings/security`, or you
run `machinator user reset-two-factor`. Without a key nobody can turn one on again. Every organization gets an event
that names who ran it.

**There is no way back but a backup from before, with its key.** A release before 2.1 takes an emptied value for a
sealed one: going back to it, the hub starts only with a key in `MACHINATOR_SECRETS_KEY`, any key, refuses a key file,
and cannot rotate.

1. Make a backup, and keep a copy of the key off the host for as long as that backup.
2. Stop the hub. One that runs on still holds the key in memory.
3. `machinator secrets retire`, read the counts, then `machinator secrets retire --discard`. It needs the database
   alone, and no key. With the Compose install, steps 2 and 3 are:

   ```bash
   docker compose -f /opt/machinator/compose.yml stop hub
   docker compose -f /opt/machinator/compose.yml run --rm hub secrets retire
   docker compose -f /opt/machinator/compose.yml run --rm hub secrets retire --discard
   ```

4. Take these five out of the hub's settings, wherever they are set, a systemd drop-in included:
   `MACHINATOR_SECRETS_KEY`, `MACHINATOR_SECRETS_KEY_FILE`, `MACHINATOR_SECRETS_KEY_NEXT_FILE`,
   `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` and `MACHINATOR_HUB_REQUIRE_TWO_FACTOR`. A key file that is still named is
   taken up again at the next start, and the hub does not start with one of the last two and no key.
   - **The key is in a file of its own**: take the file out of `MACHINATOR_HUB_BACKUP_FILES` too, or every backup fails
     once it is gone, and remove its `LoadCredential=` line from the drop-in.
   - **The key is in the `.env` of a Compose install**: empty or delete that one line. The file holds the database
     passwords, so it stays, and stays in the backup. `install.sh hub` makes no new key for it.
5. Start the hub, with `docker compose -f /opt/machinator/compose.yml up -d` in the Compose install, since `start` would
   keep the old settings. `machinator secrets status` says `mode: direct` and `key source: none`.
6. Remove the key file last, once a backup has passed without it.

## Live logs

A unit's journal or a container's output, followed in the dashboard as it happens. Every unit and container on a
host's page carries a **Tail** link: the page opens a scrolling log, a search box narrows what is on screen, and
**Stop** lets go of it.

The host never opens a port for it. The agent opens one outbound request to the hub and writes each line into it
for as long as somebody is watching; when the last watcher closes the page the hub ends the stream and the
follow on the host stops. `MACHINATOR_HUB_STREAM_MAX` (30 minutes by default) ends one nobody remembered opening.

A script or an AI operator can watch the same stream over the API: `POST /api/hosts/{host}/units/{unit}/tail`
answers with a stream id, and `GET /api/streams/{id}` is a Server-Sent Events feed of its lines. Both need the
read scope only -- following a log is reading one.

```bash
id=$(curl -sX POST -H "Authorization: Bearer $MACHINATOR_API_TOKEN" \
  https://hub.example.com/api/hosts/web-1/units/nginx.service/tail | jq -r .stream_id)
curl -N -H "Authorization: Bearer $MACHINATOR_API_TOKEN" https://hub.example.com/api/streams/$id
```

There is no MCP tool for it: a tool call is one request and one answer, so an AI operator reads `unit_logs` for a
snapshot and reaches for the two endpoints above when it wants to watch one arrive.

## Configuration

Every setting is a flag with an environment variable of the same meaning; the flag wins.

| Hub | Default | Meaning |
|---|---|---|
| `MACHINATOR_DATABASE_URL` | required | PostgreSQL URL |
| `MACHINATOR_HUB_LISTEN` | `127.0.0.1:8080` | listen address |
| `MACHINATOR_HUB_WEBHOOK` | unset | the first time it is set, becomes the implicit `default-webhook` notification channel with a warning-and-up route |
| `MACHINATOR_SMTP_URL` | unset | `smtp://user:pass@host:587?from=addr` (or `smtps://`) for email channels and invitation email; without it an email channel fails every delivery and an invitation is created but not sent |
| `MACHINATOR_HUB_RETENTION` | `48h` | how long raw samples, check results and events are kept |
| `MACHINATOR_HUB_RETENTION_5M` | `720h` (30 d) | how long 5-minute rollups are kept |
| `MACHINATOR_HUB_RETENTION_1H` | `9600h` (400 d) | how long hourly rollups are kept |
| `MACHINATOR_HUB_OFFLINE_AFTER` | `60s` | silence that marks a host offline |
| `MACHINATOR_HUB_DISK_THRESHOLD` | `90` | percent full, on any mount, that raises an alert |
| `MACHINATOR_HUB_SSH_INTERVAL` | `10s` | how often the hub collects a report from each SSH host |
| `MACHINATOR_HUB_STREAM_MAX` | `30m` | how long one live log stream may last |
| `MACHINATOR_GITHUB_TOKEN` | unset (placeholder) | needed only for a private repository or to lift GitHub's anonymous rate limit; also read by `hub update` |
| `MACHINATOR_RELEASES_REPO` | `blagojsk/machinator` (placeholder) | repository releases are read from |
| `MACHINATOR_SECRETS_KEY` | unset | direct mode only: base64 of 32 bytes (`openssl rand -base64 32`); the hub warns while it is set, and `MACHINATOR_SECRETS_KEY_FILE` is the way; second factors, and every credential and variable an earlier release stored, are encrypted under it. Required once the database holds one — the hub refuses to start without it |
| `MACHINATOR_SECRETS_KEY_FILE` | unset | a file holding base64 of 32 bytes: the key itself in direct mode, the key that wraps the hub's data keys in wrapped mode; the hub moves to wrapped mode when it starts with one. Also `--secrets-key-file` on every command that opens a sealed value |
| `MACHINATOR_SECRETS_KEY_NEXT_FILE` | unset | a second key file the hub re-wraps its data keys under, to replace the first; only on a wrapped hub |
| `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` | unset | how old the active data key may get before the hub rotates it, a positive duration such as `2160h`; needs a key file, and unset starts no rotation |
| `MACHINATOR_HUB_API_ALLOW` | empty | CIDRs (comma-separated) allowed to reach `/api/*` (except `/api/agent/*`) and `/mcp`; empty means everyone |
| `MACHINATOR_HUB_DASHBOARD_ALLOW` | empty | CIDRs (comma-separated) allowed to reach the dashboard, `/login` included; `/status/*` stays public regardless; empty means everyone |
| `MACHINATOR_HUB_TRUSTED_PROXIES` | empty | CIDRs (comma-separated) of reverse proxies trusted to set `X-Forwarded-For` |
| `MACHINATOR_HUB_PUBLIC_URL` | unset | this hub's own externally reachable URL; required for sign-in by OAuth and single sign-on, and to open a checkout (the payment provider's webhook callback) |
| `MACHINATOR_HUB_APP_UNITS` | unset | the systemd services listed as applications, by name or glob, e.g. `shop-api.service,billing.service` |
| `MACHINATOR_HUB_INSTALLER_URL` | | accepted and ignored |
| `MACHINATOR_HUB_ALLOW_BYPASSRLS` | unset | `1` to start as a superuser or `BYPASSRLS` role anyway; development only |
| `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` | unset | `1` makes a second factor (TOTP) mandatory for every dashboard sign-in, the platform operator included, except a [single sign-on](#single-sign-on) one; needs `MACHINATOR_SECRETS_KEY`, and the hub refuses to start without it. API tokens and MCP are not affected. Only `1`, `0` or empty are accepted; any other value (`true`, `yes`) stops the hub at start. A locked-out person is let back in with `machinator user reset-two-factor --email <e>`, run on the hub's host |
| `MACHINATOR_HUB_OIDC_ISSUER` | unset | the OpenID Connect issuer people may sign in through; unset leaves [single sign-on](#single-sign-on) off. Flag `--oidc-issuer` |
| `MACHINATOR_HUB_OIDC_CLIENT_ID` | unset | the client id registered at the issuer. Flag `--oidc-client-id` |
| `MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE` | unset | a file holding the client secret, read once at start. Flag `--oidc-client-secret-file` |
| `MACHINATOR_HUB_OIDC_CLIENT_SECRET` | unset | the client secret itself, in place of the file; it has no flag |
| `MACHINATOR_HUB_OIDC_SUBJECTS` | unset | comma-separated `email=subject` pairs: who may sign in through the issuer, and as whom. Flag `--oidc-subjects` |
| `MACHINATOR_HUB_HOSTED` | unset | `1` runs the hosted mode: sign-up, plans, billing, the provider webhook |
| `MACHINATOR_HUB_PAYMENTS_PROVIDER` | empty | `agentaos`; empty leaves the hosted mode without checkout |
| `MACHINATOR_HUB_AGENTAOS_KEY` | empty | provider API key; never logged |
| `MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` | empty | signing secret; without it every webhook is refused, and checkout stays disabled even with a key set |
| `MACHINATOR_HUB_AGENTAOS_URL` | the adapter's | provider base URL |
| `MACHINATOR_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

| Hub backup | Default | Meaning |
|---|---|---|
| `MACHINATOR_HUB_BACKUP_SOURCE` | required | `compose` (the `db` service of the compose file) or `local` (PostgreSQL on this host) |
| `MACHINATOR_HUB_BACKUP_COMPOSE_FILE` | `/opt/machinator/compose.yml` | `compose` only; an absolute path |
| `MACHINATOR_HUB_BACKUP_DATABASE` | `machinator` | the hub's database; a plain identifier, never `machinator_drill` |
| `MACHINATOR_HUB_BACKUP_DATABASE_USER` | `machinator` | `compose` only: the role `pg_dump` connects as, which row-level security must not bind |
| `MACHINATOR_HUB_BACKUP_S3_ENDPOINT` | required | the object store's URL, `http` or `https` |
| `MACHINATOR_HUB_BACKUP_S3_REGION` | `us-east-1` | the region requests are signed for |
| `MACHINATOR_HUB_BACKUP_S3_BUCKET` | required | the bucket |
| `MACHINATOR_HUB_BACKUP_S3_PATH_STYLE` | off | `1` addresses the bucket in the path; `0` or empty leaves it off |
| `MACHINATOR_HUB_BACKUP_S3_ACCESS_KEY_ID` | required | environment only: it has no flag, so it is on no command line |
| `MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY` | required | environment only; never logged or printed |
| `MACHINATOR_HUB_BACKUP_PREFIX` | `machinator-hub/` | ends in `/`; the only prefix the commands list, read, write or delete under |
| `MACHINATOR_HUB_BACKUP_KEY_FILE` | `/etc/machinator/hub-backup.key` | the passphrase file; refused when missing, empty or open to group or others |
| `MACHINATOR_HUB_BACKUP_FILES` | empty | comma-separated absolute paths uploaded beside each dump, the secrets file among them |
| `MACHINATOR_HUB_BACKUP_KEEP` | `744h` | objects older than this are pruned; at least `24h` |
| `MACHINATOR_HUB_BACKUP_DIR` | `/var/lib/machinator/hub-backup` | where the encrypted dump is spooled; created `0700` |
| `MACHINATOR_HUB_BACKUP_MAX_AGE` | `48h` | `restore-drill` fails when the newest dump is older |

| Agent | Default | Meaning |
|---|---|---|
| `MACHINATOR_HUB_URL` | required | the hub |
| `MACHINATOR_AGENT_TOKEN` | required | from `machinator host add` |
| `MACHINATOR_AGENT_INTERVAL` | `10s` | report period |
| `MACHINATOR_AGENT_DOCKER` | `/var/run/docker.sock` | Docker socket; empty disables Docker |
| `MACHINATOR_AGENT_PROC_ROOT` | `/proc` | procfs root; the agent image sets it to `/host/proc` |
| `MACHINATOR_AGENT_ETC_ROOT` | `/etc` | root for `os-release`; the agent image sets it to `/host/etc` |
| `MACHINATOR_AGENT_ROOT` | `/` | filesystem root, for disk usage; the agent image sets it to `/host` |
| `MACHINATOR_AGENT_MONITOR_ONLY`, `MACHINATOR_AGENT_ACT_UNITS`, `MACHINATOR_AGENT_DEPLOY_ROOT`, `MACHINATOR_AGENT_BACKUP_ROOT` | | accepted and ignored: every agent only monitors |
| `MACHINATOR_AGENT_DOCKER_READ_ONLY` | `false` | use the Docker socket only when it answers as `machinator docker-proxy` |
| `MACHINATOR_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

| Docker proxy | Default | Meaning |
|---|---|---|
| `MACHINATOR_DOCKER_PROXY_UPSTREAM` | `/var/run/docker.sock` | the Docker daemon's Unix socket, an absolute path; the flag is `--upstream` |

### Two-factor sign-in: letting a locked-out person back in

A person enrols an authenticator app at `/settings/security`; with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=1` nobody
signs in to the dashboard without one, except through [single sign-on](#single-sign-on). API tokens, the MCP
endpoint and host tokens never ask for it. An owner can reset a member of their own organization from the same page,
but not someone who belongs to another organization too, and not the platform operator. For anyone else locked out,
the only owner included, the way back in is on the hub's host, run as the hub's user and with the owner's yes, since
it ends every session that person has:

```bash
docker compose -f /opt/machinator/compose.yml exec hub machinator user reset-two-factor --email you@example.com
```

It prints `second factor reset for <email>`, or says the person had none, and records an action event. With the
requirement on, that person is taken to enrol again at their next sign-in.

### Single sign-on

A self-hosted hub can sign people in through one OpenID Connect provider that you name. The sign-in page then has a
link, `Sign in with single sign-on`. It is for people who already have an account: the provider creates no user and
no membership, and a `--hosted` hub refuses to start with one configured.

**Setting it up.**

1. Register a confidential client at the provider with the redirect URI `<public URL>/login/oidc/callback`, the
   authorization code flow, `client_secret_basic` and RS256-signed ID tokens.
2. Set `MACHINATOR_HUB_PUBLIC_URL`, `MACHINATOR_HUB_OIDC_ISSUER` (exactly as the provider states it),
   `MACHINATOR_HUB_OIDC_CLIENT_ID` and `MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE` (or
   `MACHINATOR_HUB_OIDC_CLIENT_SECRET`), and restart the hub. The Compose file passes the secret variable, not a
   file. The hub's host must reach the issuer over HTTPS. Nothing is opened inward.
3. Each person uses the link once. The hub refuses and shows their subject, which is also in the hub's log beside
   the email the provider claims for them.
4. Add `email=subject` for each, comma-separated, to `MACHINATOR_HUB_OIDC_SUBJECTS`, and restart.

The subject is what decides who somebody is: the provider's email claim is never looked up. A subject that holds a
comma, or begins or ends with a space, cannot be pinned. The platform operator is pinned like anyone else.

**The second factor.** A sign-in through the provider is not asked for this hub's code, whether or not the person has
one and whether or not the hub requires one: the provider's sign-in stands in for it. So whoever controls the
provider can sign in as any pinned person. A password sign-in is unchanged.

**Ending it.** The session lasts 30 days like any other. Removing a pin, pinning the email to another subject,
changing the issuer or turning the provider off ends the sessions made under the old setting at their next request.
Subjects belong to one issuer, so a new issuer needs new pins. It does not end an MCP grant consented to in such a
session: that is an API token and stays until it is revoked. The person who consented, or an owner or admin of the
organization, revokes it at `/settings/tokens`; whoever runs the hub can with `machinator token revoke ID`.

**When the provider is down.** Passwords keep working and sessions already open stay open. The link answers
`single sign-on is unavailable; sign in with your password`, or, for up to an hour after the hub last read the
provider's settings, sends the browser to a provider that does not answer.

**Rolling back to an earlier release.** There is nothing in the database to undo. An earlier release ignores the
variables but refuses the `--oidc-` flags, so drop those first. To it a single sign-on session is an ordinary one:
with the second factor required it ends the session of a person who has none and keeps the others until they expire.
To be strict, have the pinned people use "sign out everywhere" at `/settings/sessions` before rolling back.

## Hosted mode

The same binary also runs the paid product, and **nothing of it exists unless you switch it on**:
`MACHINATOR_HUB_HOSTED=1` (or `--hosted`) adds a sign-up page at `/signup` that creates an organization and its
first owner, a billing page at `/settings/billing`, per-plan host limits, and a payment provider's webhook at
`/api/billing/webhook/{provider}`. Without it there is no sign-up, no billing page, no webhook route and no limit —
a self-hosted hub is free, forever, and adds as many hosts as it likes. Plans live in the database (`machinator
plan list`, `machinator plan set`), a subscription that lapses **disables** an organization rather than deleting
it — its data stays, its dashboard still works, and paying again reopens it — and `machinator org plan` and
`machinator org enable` are the operator's overrides. The payment adapter has not yet been verified against a real
account, so every plan ships with a placeholder payment link and no hub can take money until it has been.

## API

Bearer tokens throughout. Read scope: `GET /api/status`, `/api/organization`, `/api/releases`, `/api/overview`,
`/api/incidents/summary`, `/api/anomalies`, `/api/openapi.json`, `/api/hosts`, `/api/hosts/{host}` and under it
`/metrics`, `/units`, `/units/{unit}/logs`, `/containers`, `/containers/{container}/logs`,
`/containers/{container}/metrics`, `/discovered`, `/stacks`, `/stacks/{stack}`, `/mounts`, `/mounts/metrics?path=`,
`/processes` and `/listeners`, `POST .../units/{unit}/tail`, `POST .../containers/{container}/tail`,
`GET /api/streams/{id}`, `/api/events`, `/api/events/export`, `/api/checks`, `/api/checks/{id}/results`, `/api/alerts`,
`/api/alert-rules`, `/api/alert-rules/{id}`, `/api/snoozes`, `/api/channels`, `/api/routes`, `/api/status-pages`,
`/api/projects`, `/api/projects/{project}`, `.../environments`, `.../environments/{env}`,
`.../environments/{env}/applications`, `.../applications/{app}`, `/api/applications?host=`, `/api/project-members` and
`/api/tags?tag=`.

Act scope, for the hub's own records: making and deleting a check, a channel, a route, a snooze, an alert rule and a
status page, changing a status page, testing a channel, closing an alert, granting and revoking project access, setting
and removing a tag, and deleting a project, an environment or an application. No route changes a host.

`{host}`, `{project}`, `{env}` and `{app}` each accept an id or a name. The full table with every parameter is in
[openspec/specs/api/spec.md](openspec/specs/api/spec.md).

## Driving a hub remotely

`machinator remote` talks to a running hub over HTTP with an API token:

```bash
mach remote hosts --hub https://hub.example.com --token <token>
mach remote stacks web-1 --hub https://hub.example.com --token <token>
```

`--hub`/`MACHINATOR_HUB_URL` and `--token`/`MACHINATOR_API_TOKEN` name the hub and the token every subcommand
needs; `--json` prints the raw response instead of a table. `GET /api/openapi.json` is the OpenAPI 3.1 document the API
is described by, for a token with the read scope; no generated client ships with machinator itself.

## Development

```bash
make test           # go vet, then go test -race; starts a PostgreSQL 19 container for the tests on first run
make build          # ./machinator, versioned by Go from the checkout
make install-check  # deploy/install.sh still matches the unit file and the compose file it copies
make specs-check    # every openspec spec and change validates, and no line is over 120 columns
```

The tests use a Docker container named `machinator-test-postgres`, left running between runs; `docker rm -fv
machinator-test-postgres` removes it, which the tests ask for when it runs another PostgreSQL than theirs. Set
`MACHINATOR_TEST_DATABASE_URL` to use a server of your own instead.

Every merge into `master` cuts a release unless it holds only `ci`, `docs`, `chore`, `test`, `style` or `build`
commits (a `Release-As:` footer chooses the version): the release workflow tags the merge from its conventional
commits and builds it, and a `vX.Y.Z` tag pushed by hand on `master` is the fallback that starts the same build.
A release is a [GitHub Release](https://github.com/blagojsk/machinator/releases) with the binaries for
linux/amd64, linux/arm64 and darwin/arm64, and a multi-arch image at
`ghcr.io/blagojsk/machinator:<version>` (the version without its `v`, and `:latest`), built from the `Dockerfile` at
the repository root. Pull it straight from the registry, or build it yourself after a `make linux`:

```bash
docker pull ghcr.io/blagojsk/machinator:latest
# or, from a checkout:
make linux && docker build --build-arg TARGETARCH=$(go env GOARCH) -t machinator .
```

The website, [machinator.io](https://machinator.io), is the files in `site/`, published as they are; `npx wrangler dev`
serves them locally. Commit a change to it as `chore(site)` or `docs(site)`, so that it cuts no release.

## Support the project

Self-hosting is free forever. The project is funded by donations and the hosted service:

- [Buy Me a Coffee](https://buymeacoffee.com/blagojsk)


## License

[Apache 2.0](LICENSE)
