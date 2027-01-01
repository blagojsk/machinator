# machinator

[![license: Apache 2.0][apache-badge]](LICENSE)

[apache-badge]: https://img.shields.io/badge/license-Apache%202.0-green

Application monitoring for a fleet of VPSes, built so that AI agents are first-class operators.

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
> "restart nginx on web-1 and show me its logs"      # restart_unit, then unit_logs; both logged as events
```

The record of what exists is in [openspec/specs](openspec/specs), one capability per directory, and the planned work
in [openspec/changes](openspec/changes); the rules for changing either are in [CLAUDE.md](CLAUDE.md).

## How it fits together

- **Agent** (`machinator agent`): connects outbound only. Every 10 seconds it posts a full snapshot; a long-poll
  brings back commands. No port is opened on a host.
- **SSH mode**: a host with nothing installed on it. The hub connects out over SSH, runs the same collectors
  itself and builds the same snapshot, so everything downstream cannot tell the two apart. No port is opened
  anywhere in either direction.
- **Hub** (`machinator hub`): the one process with state. It diffs each report against the last one, so a unit
  entering `failed`, a container leaving `running`, a mount crossing its own disk threshold or a host going
  silent becomes an **event**, and events drive alerts. It can also run scheduled Docker cleanup on a host, on a
  timer or as soon as its disk fills up, whichever comes first.
- **Stacks**: the containers carrying one Docker Compose project label are a stack — `running`, `partial` or
  `stopped` — whose going down is one `stack_degraded` event beside the container ones, and `start_stack`,
  `stop_stack` and `restart_stack` act on every container of one (nothing is removed, and nothing is ordered).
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
- **Domains and the proxy**: turn the proxy on for a host and it runs one Caddy container the hub drives; give an
  application a domain and it is served there, with a certificate obtained and renewed for you. A host with no
  public address of its own is served too, through a Cloudflare Tunnel or through another host that relays for it.
- **Alert rules**: a threshold on a host's metric — CPU, memory, disk or load — that fires and clears as an event
  on its own, without anyone polling for it.
- **Alerts**: a problem opens one and its end closes it. One whose end the hub never saw, a removed container's for
  instance, is closed by hand, and the hub refuses while the problem is still there. A container without a restart
  policy that is gone was a one-off and opens none.
- **Runbooks**: a plan of those same actions, written down once and carried out step by step. An AI operator can
  write one and ask for a run; only a person can allow one, from the dashboard or the command line.
- **Web terminal**: a shell on a host, or inside one of its containers, from the dashboard. For people only —
  there is no API route and no MCP tool for it — and every session is an event naming who opened it.
- **API, MCP, dashboard**: thin views over the same service. AI agents get one hundred and fifty-five tools, a
  mirror of the API's routes: every tool that changes anything needs a token with the `act` scope, and every action
  is an event naming the token. The `mcp` spec lists each tool, its scope and the route it mirrors. The endpoint also
  serves three resources a client can subscribe to (`machinator://fleet`, `machinator://events` and
  `machinator://hosts/{host}`), and a call that carries a progress token is told as queued work moves.
- **Organizations**: every host, token and check belongs to one, and a token sees only its own. People sign in to
  the dashboard with an email and a password and can belong to several.
- **Projects, environments and applications**: inside an organization, work is grouped by project; every project
  starts with a `production` and a `staging` environment; an application belongs to one environment and names the
  hosts it runs on. Tags cut across all of it.
- **Variables and secrets**: environment variables at organization, project, environment or application scope,
  the narrower one winning. Every value is encrypted at rest; a secret's value is never shown again.
- **Cloud provisioning**: create a server at Hetzner Cloud or DigitalOcean with the agent installed by cloud-init,
  and delete it again. A credential's token is encrypted the same way a secret is, and is never shown again either.

## Requirements

- Linux hosts with systemd and, optionally, Docker (either mode reports absence of either, never an error).
  A host reached over SSH needs nothing installed beyond an account the hub can log in to; a host that deploys
  applications also needs `git` and the `docker compose` plugin, which SSH mode does not yet drive, and one that
  builds a `buildpack` application needs `pack` — see "Build packs".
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
machinator created for your applications keep the version they were created with; only new ones get 19.

### Project access

A member below `admin` reaches only the projects they hold a grant on, at the weaker of their organization role
and the grant's. An owner or admin opens `/settings/members` to grant a project to a member (`admin`, `operator` or
`viewer`), revoke it, and invite a person by email. `machinator user invite --email E --role R [--org ORG]` does
the same from the hub's host (with `--smtp-url` and `--public-url` it also emails the link): it prints a seven-day
link once, which opens `/invite/<secret>` where the person
chooses a password (an existing account signs in first and accepts as the same address). An organization that uses
no grants is unchanged for its owners and admins; an `operator` or a `viewer` sees no project until granted one.
Opening a terminal in, or reading the logs of, a container needs the container's project, and a container that
machinator did not deploy, like the host's own shell, needs access to every project. Through the API, the
tools `list_project_members`, `grant_project_access` and `revoke_project_access` do the same.

**Rolling back to an older release.** A release before project access ignores project restrictions and grants, so
a restricted token would reach everything. Before re-running `deploy/install.sh` to move to an older release, read
`machinator token list` and revoke every token with a project with `machinator token revoke ID`.

**Rolling back past OAuth.** A release before OAuth sign-in treats a token a person consented to as an
organization-wide static one, which would give it the reach of its whole organization. Before installing an older
release, revoke every token `machinator token list` shows with a client, using `machinator token revoke ID`.

**Upgrading.** What a scheduled task prints is now kept on the task (`last_output`) and no longer in the event
log, runbook results or notifications. Task output written to the event log before the upgrade stays there until
the log's retention removes it; the output of old runbook step results is emptied by the migration.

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
`--monitor-only` and one of `--docker none` and `--docker-proxy`. To keep the token off every command line, download
the script, run it, and paste the token when it waits for it:

```bash
curl -fsSLO https://github.com/blagojsk/machinator/releases/latest/download/install.sh
sudo sh install.sh agent --hub https://hub.example.com --token - \
  --monitor-only --docker none --user machinator-agent
```

To upgrade it, run the same command without `--token -`: the token is kept. A monitor-only agent refuses
`self_update`, so this is how it is upgraded.

Such an agent reports unit states, timers, journals, host metrics, OS updates and certificates. It reports the
process behind a listening port only for its own processes; every other listener has PID 0.

**Containers, read-only.** `--docker-proxy` in place of `--docker none` lets the agent read containers through
`machinator docker-proxy`, never through Docker's own socket. The installer writes the proxy's user and its socket
and service units, and starts neither:

```bash
sudo sh install.sh agent --hub https://hub.example.com --monitor-only --user machinator-agent --docker-proxy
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

**Acting on named units.** `--act-units shop.service,shop-worker.service` lets the hub start, stop and restart those
units on this host and no other, through `MACHINATOR_AGENT_ACT_UNITS` in the agent and one polkit rule,
`/etc/polkit-1/rules.d/49-NAME.rules`, on the host. Names are exact, end in `.service`, and take no glob; `enable`
and `disable` stay refused. It needs polkit 0.106 or later.

A later install without `--act-units` removes the rule, one for another user removes the former user's, and one without
`--docker-proxy` stops and removes the proxy's units. An install without `--user` returns the agent to root and removes
both. A user that exists already must be in its own group only.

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
are what let `systemctl` reach the host's real systemd for units, restarts and the start, stop, enable and disable
verbs. Every release publishes the image, for linux/amd64 and linux/arm64, at the release's version and as `latest`.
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

Verified against a real systemd host: host metrics, Docker containers, systemd units and a unit restart all came
back correct through this exact set of mounts and flags. Without a host systemd — `docker run` against OrbStack's
own minimal Docker engine, say — the agent runs fine and reports host metrics and containers; the systemd
collector fails closed (an empty unit list, one warning logged per interval), exactly as it does on any host
where `systemctl` is missing.

### SSH mode

A host the hub can reach over SSH needs nothing installed on it. Instead of the host connecting out to the hub,
the hub connects out to the host, holds one connection open, and runs the same collectors itself — `/proc` and
`/etc` through one command per interval, `systemctl` and `journalctl` through sessions of their own, and the
Docker socket through a stream forwarded over the same connection. What it builds is the report an agent would
have posted, so units, containers, metrics, processes, listeners, events, alerts, `restart_unit` and the other
lifecycle verbs all behave exactly as they do for an agent host. No port is opened anywhere: both modes only ever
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

The account needs whatever it is going to do: reading `/proc` and `/etc` for metrics, permission to run
`systemctl` and `journalctl` for units and their logs, and membership of the `docker` group for containers. Root
is the simple answer; a dedicated user with polkit rules and the `docker` group is the careful one. A missing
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

A token with `--project` reaches that project and nothing else: it deploys and reads inside it, and every
organization-wide write (hosts, variables at organization scope, git sources, registries) is refused.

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

```bash
machinator host update web-1 --version v0.3.1 --hub https://hub.example.com --token <token>
machinator fleet update --version v0.3.1 --hub https://hub.example.com --token <token>
machinator hub update --version v0.3.1
```

`host update` and `fleet update` need an API token with the `act` scope: the command they ask for only ever
exists in the running hub's own queue, so unlike every other management command these two reach the hub over its
API rather than the database directly. `fleet update` updates every online host, five at a time, waiting for each
batch to report the new version before the next one starts. `hub update` is the binary-install path's own
update — it downloads, verifies and swaps the hub's binary, then prints the `systemctl restart machinator-hub` to
run; inside a container it prints the `docker compose pull && docker compose up -d` to run instead. Both the
agent and the hub roll back to the previous binary on their own if the new one does not stay up: the agent
restores it and restarts if it has not reported successfully within two minutes, and the hub does the same if it
has not stayed healthy for two minutes across as many as three restarts. `MACHINATOR_GITHUB_TOKEN` (get one with
`gh auth token` if the GitHub CLI is set up) is needed for either path only with a private repository, or to lift
GitHub's anonymous rate limit.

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

### Going back to an older release

A release before previews knows neither their tables nor the command that removes one: a preview would look like an
ordinary application in `preview`, nothing would update or remove it, and deleting a base application that has
previews would fail on a foreign key. So before an older release is installed, turn previews off on every
application (`machinator app preview settings PROJECT ENV APP --disable`, which marks every preview of it
`removing`), and read `machinator app preview list` until it is empty. Update the agents first when upgrading to this
release (`machinator fleet update`): a host whose agent is older answers "unknown command" to the removal and keeps
the preview `removing` until it is updated.

### Upgrading from a release that put secrets on command lines

Releases before this one passed some secrets as command-line arguments, where anyone who can list a host's processes
could read them: a Redis database's password, a Cloudflare tunnel's connector token, the GitHub token of a private
deployment, a database's password during a backup. This release keeps all of them out of every command line
machinator builds. The new code changes nothing that is already running, so after installing it:

1. Update the agents: `machinator fleet update --version <v> --hub <url> --token <token>`. A host whose agent is
   older still builds the old command lines.
2. Sign in as the platform operator and open `/admin/stacks`. It lists every Redis database and every Cloudflare
   tunnel that was started before this release, with its organization, its host and that host's agent version.
3. Press Re-apply on each row, one at a time, when it suits that stack's owner. There is no button for all of them,
   because each press restarts something in production.

What a press interrupts: a Redis database is saved to disk, then its container is stopped and recreated on the same
volume, so its clients are disconnected for seconds, and longer on a large data set; re-apply a database when it is
quiet. A tunnel's connector is restarted, so its hostnames are unreachable from outside for a few seconds. A tunnel
re-applied through an agent that has not been updated is restarted by that old agent and stays on the list. Until a
row is done its secret is still on its host's command line.

A build-time variable (`--build-time`, or `build_time` in the API and MCP) is passed to `docker build` as a name,
with the value in the build's environment. The names `docker` and its tools read for themselves are refused on every
way of setting one: `PATH`, `HOME`, `TMPDIR`, `USER`, `SHELL`, `ENV`, `BASH_ENV`, `IFS`, `NO_COLOR`, `GODEBUG`, and
every name starting `DOCKER_`, `BUILDKIT_`, `BUILDX_`, `COMPOSE_`, `LD_`, `SSL_`, `XDG_` or `GIT_`; the proxy
names (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, either case) are refused when the agent's `DOCKER_HOST` is not a
local socket. An application that already has one stops deploying with `build variable NAME is read by docker itself
and cannot be build-time`; make it a run-time variable, or rename it. A build argument is still part of the image's
history, so use `ARG` for what is safe to publish with the image.

**Rolling back** to the previous release is safe: it runs on the migrated schema and ignores the two new columns.
Stacks already re-applied keep running from their configuration file or env-file. A database created after the
rollback has its password on its command line again, and shows as revision 1 when this release returns, so it is
listed again on `/admin/stacks`.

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
it a restored database holds values nothing can open. Run a backup after the key or its file is replaced. **The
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

A database restored without its secrets file leaves a hub that refuses to start while the database holds variables
and `MACHINATOR_SECRETS_KEY` is not set.

## Projects, applications and variables

Group what runs on the fleet, and give it its environment. These commands open the database directly, like
`host add`, so they work whether or not the hub is running.

```bash
machinator project add shop --description "the storefront"   # creates production and staging with it
machinator app add storefront --project shop --env production \
  --kind compose --source-url https://github.com/acme/shop.git --hosts web-1,web-2
machinator app list --host web-1                             # what runs on a machine
machinator tag add payments --kind application --target <application id>

(umask 077; openssl rand -base64 32 > /etc/machinator/secrets.key)   # keep a copy off the host
export MACHINATOR_SECRETS_KEY_FILE=/etc/machinator/secrets.key
machinator var set DATABASE_URL=postgres://... --scope application --id <application id> --secret
machinator var import --scope organization --file .env
machinator var list                                          # a secret reads <secret>
machinator secrets status                                    # the mode, the key's source, every key and its state
machinator secrets rotate                                    # a hub in wrapped mode: rotate the data key
```

A variable set at a wider scope is inherited and a narrower one overrides it: organization, then project, then
environment, then application. Every value is encrypted with AES-256-GCM under a key derived per organization from
the hub's secrets key.

### The secrets key

The key is base64 of 32 bytes in a file (`MACHINATOR_SECRETS_KEY_FILE`, or `--secrets-key-file` on any command that
needs it). **Keep a copy of the key file's key off the host, for as long as any backup wrapped under it is kept:** a
restored dump opens nothing without it, and there is no other copy. A hub has one of two modes, and
`machinator secrets status` says which:

- **Direct**: the key is the master key, and every sealed value is encrypted under keys derived from it. A hub
  starts in this mode, with the key in `MACHINATOR_SECRETS_KEY` or in a key file. The environment variable still
  works, and the hub warns while it is set; a command line never carries a key.
- **Wrapped**: the hub keeps its data keys in its database, wrapped under the key file's key. A hub given a key file
  moves to this mode the first time it starts, without re-encrypting a row. From then on a hub or a command needs the
  key file, and the environment variable alone no longer opens anything. `machinator source list` and other commands
  that open no sealed value work without a key.

A rotation re-encrypts every sealed value (variables, deploy hook secrets, cloud, git, registry, tunnel, database,
storage and engine credentials, and second factors) under a new data key, resumably, while the hub serves. It has two
forms, one for each mode, and each is refused in the other:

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

## Deploying an application

A git repository with a `compose.yml` becomes a running application on the hosts the application names. The host
needs `git` and `docker compose` installed; the agent needs nothing else.

```bash
machinator app add storefront --project shop --env production --kind compose \
  --source-url https://github.com/acme/shop.git --source-ref main --source-path compose.yml \
  --hosts web-1,web-2

machinator app deploy storefront --project shop --env production
machinator app deployments storefront --project shop --env production   # number, host, status, commit
machinator app rollback storefront --project shop --env production      # back to the previous image set
```

`app deploy` writes one queued deployment per host and returns; the running hub picks it up within a few seconds
and the deployment records the commit, the image set and the whole build log. On each host the agent clones the
repository under `/var/lib/machinator/apps/<application id>`, writes the resolved variables to `.env` at mode
0600 beside the compose file, and runs `docker compose pull` and `up -d --remove-orphans` under the project name
`<project>-<environment>-<application>-<application id>`. Those three names have to be lower-case letters,
digits, `-` and `_`, because they become docker compose's own project name; the id is on the end so that no two
applications can ever share one. Renaming a project, an environment or an application therefore starts a new
compose project — bring the old one down with `docker compose -p <old name> down` after the first deploy under
the new one.

The repository url must not carry a credential: git stores it in the checkout and the build log shows it, so
`https://user:token@host/repo` is refused. For a private repository, give the hub a git source (below) — or put
a key on the host yourself and use an `ssh://` or `git@host:path` url.

Deploy one particular commit, branch or tag with `--ref`:

```bash
machinator app deploy storefront --project shop --env production --ref v1.4.2
```

A rollback pins every service to the image digest an earlier deployment recorded, over that deployment's commit,
so it puts back exactly what was running rather than resolving a tag again.

To deploy from a push, give the application a webhook:

```bash
machinator app hook storefront --project shop --env production   # prints the secret once
```

Point the repository at `https://hub.example.com/api/hooks/<application id>` with that secret. The request
carries no API token: it is verified by `X-Hub-Signature-256: sha256=<hex HMAC-SHA256 of the body>`, the header
GitHub and its like already send, and anything that does not verify is a 404.

The same four things are on the dashboard's projects page for owners, admins and operators, on `/api/projects/…`
with the `act` scope, and as the MCP tools `deploy_application`, `rollback_application`, `list_deployments` and
`get_deployment`.

## Domains

Turn the proxy on for a host and give an application a domain; the certificate is nobody's job. Both talk to a
running hub with an API token, so set `MACHINATOR_HUB_URL` and `MACHINATOR_API_TOKEN` first.

```bash
machinator host proxy enable web-1 --email ops@example.com

machinator app domain add shop.example.com --project shop --env production --app storefront \
  --host web-1 --service web --port 8080

machinator app domain add www.example.com --project shop --env production --app storefront \
  --host web-1 --redirect-to shop.example.com

machinator app domain list --project shop --env production --app storefront
```

The host then runs one container, `machinator-proxy`, on ports 80 and 443. Nothing else on that host may hold
them. `--service` is the service in the application's compose file the request is sent to and defaults to the
application's own name; `--port` is what that service listens on inside its container, not a published port — the
proxy joins the application's compose network and reaches it directly, so the compose file needs no `ports:` at
all. A domain with `--redirect-to` answers **308** to another of the application's domains and gets a certificate
of its own.

Caddy obtains and renews the certificates on that host and keeps them on a Docker volume,
`machinator-proxy-data`, which survives the container and `host proxy disable`. Point the domain's A record at
the host before adding it: the certificate is issued by answering a challenge on port 80, which only works once
the name resolves there. A domain with no dot in it, or ending in `.local`, `.internal` or `.orb.local`, is
served over plain HTTP instead — no certificate authority will issue for one.

The hub sends the host its whole route set whenever a domain changes and after every successful deploy, so a
domain added before the application was deployed starts working as soon as it is. How each one went is in the
event log as `proxy_configured` or `proxy_failed`. Domains are on the dashboard's projects page, on
`/api/projects/…/domains` and `/api/hosts/{host}/proxy` with the `act` scope, and as the MCP tools
`list_domains`, `set_domain`, `remove_domain` and `enable_proxy`.

### Wildcard domains and instant addresses

Give a host a wildcard domain — one whose `*.` DNS record already points at it — and every application deployed
there gets an address of its own, before anyone sets a domain for it:

```bash
machinator host wildcard web-1 apps.web-1.example.com
```

An application then gets `<application>-<environment>.apps.web-1.example.com` at its next successful deploy,
proxied to its own name on port 80, and served with a certificate the same way any other domain is — the wildcard
is only the DNS record, never a certificate of its own. Setting a domain of the application's own later takes over
as its primary address; the instant one keeps working alongside it until it is removed. Clear a host's wildcard,
or point it at a different domain, with `machinator host wildcard web-1 -`, which removes the instant addresses it
had given out. The same is exposed as `GET`/`POST /api/hosts/{host}/wildcard` with the `act` scope for the write,
and as `enable_proxy`'s optional `wildcard` argument over MCP.

## Hosts with no public address

A host behind NAT is monitored like any other — the agent connects out — but nothing from outside reaches the
proxy it runs. Two ways to serve it anyway, and the host still listens on nothing.

**A Cloudflare Tunnel.** Give the hub an account, then attach the host:

```bash
machinator tunnel credential add --provider cloudflare --name cf \
  --account-id <account> --zone-id <zone> --token <api token>

machinator host tunnel attach web-2 --credential cf
```

The hub creates the tunnel, points every one of that host's domains at it in DNS, and sends the host a
`cloudflared` container to run. The account's API token is stored encrypted and shown nowhere again; the credential
serves as many hosts as you attach to it. Adding it needs `MACHINATOR_SECRETS_KEY`, like a variable does.

**Another host as a relay.** Prepare a host that does have an address — it needs the proxy on, since its Caddy is
what answers the domains — and attach the one behind NAT to it:

```bash
curl -fsSL https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh \
  | sh -s -- agent --hub https://hub.example.com --token <token> --relay

machinator host tunnel attach web-2 --relay web-1
```

`--relay` creates the `machinator-relay` user, whose only privilege is forwarding one socket, and the `sshd` block
that allows it. The hub generates a keypair for the pair of hosts, installs the public half on the relay, and the
host behind NAT opens an SSH connection out to it and keeps it open. Nothing listens on either host that did not
already.

`machinator host tunnel detach web-2` undoes either, and takes the Cloudflare tunnel and its DNS records, or the
relay's key and route, with it. Tunnels are on each host's own dashboard page, on `/api/tunnel-credentials` and
`/api/hosts/{host}/tunnel` with the `act` scope, and as the MCP tools `list_tunnels`, `attach_tunnel` and
`detach_tunnel`. How the host got on is in the event log as `tunnel_configured` or `tunnel_failed`.

The Cloudflare side has not been exercised against a real Cloudflare account yet.

## Databases and backups

PostgreSQL, MySQL, MariaDB and Redis run as managed containers on a host of your fleet, with scheduled dumps to any
S3-compatible bucket and a restore the hub verifies before it trusts it. These commands talk to a **running
hub**, like `cleanup` does, because a backup needs an agent on the other end.

```bash
export MACHINATOR_HUB_URL=https://hub.example.com
export MACHINATOR_API_TOKEN=<a token with the act scope>

mach db add orders --project shop --env production --host db-1 --engine postgresql
# prints the connection URL once; --engine takes postgresql, mysql, mariadb or redis

mach storage add offsite --endpoint https://s3.eu-central-1.amazonaws.com --region eu-central-1 \
  --bucket acme-dumps --access-key-id AKIA... --secret-access-key ...   # or MACHINATOR_STORAGE_SECRET_KEY

mach db schedule orders --project shop --env production --every 24h --keep 7 --target offsite
mach db backup orders --project shop --env production      # now, rather than waiting for the schedule
mach db backups orders --project shop --env production     # id, status, size, key
mach db verify <backup id>                                 # restores it into a scratch container and checks it
mach db restore <backup id>                                # verifies it first, then puts it back
```

**Applications get their databases for free.** Every application in the same environment is deployed with
`DATABASE_URL_ORDERS` in its environment, alongside its own variables — no wiring, and it reads as `<secret>`
everywhere it can be seen. Set a variable of that name by hand and yours wins.

The connection URL is shown once, when the database is created. `mach db show orders --project shop --env
production --reveal` is the only way to see it again, it needs the `act` scope, and it records who asked. The
password itself is encrypted at rest under `MACHINATOR_SECRETS_KEY`, like every variable.

MariaDB runs from the `mariadb:11.8` image unless `--version` names another, listens on 3306 as `root`, and its
connection URL uses the `mysql://` scheme. Its dump and restore use MariaDB's own `mariadb-dump` and `mariadb`
programs, and its password reaches them through the environment, never a command line. Update the host's agent
first: an agent older than this release refuses a MariaDB backup and the new removal command.

A backup is `pg_dump`, `mysqldump`, `mariadb-dump` or `redis-cli --rdb` inside the running container,
gzip-compressed and streamed to `machinator/<organization>/<database>/<timestamp>.dump.gz` in your bucket. The hub
prunes past `--keep`, object and record together, and nothing else ever deletes one.

**A restore is verified.** The dump is fetched, a scratch container of the same engine and version is started,
the dump is restored into it and the copy is asked whether it answers — and only then is the real database
touched. `mach db verify` stops after that check; `mach db restore` goes on. Either way the scratch container is
removed. The host needs enough disk under `/var/lib/machinator/backups` to spool one dump.

Removing a database with `mach db remove` removes the hub's record of it, its schedule and its backup history.
The container, its volume and the objects in your bucket are left alone; the command prints the `docker rm -f`
and `docker volume rm` that take the rest away.

`mach db destroy orders --project shop --env production` is the other way: it asks the host's agent to remove the
container, its volume and its directory, and the hub deletes the record, the schedule and the backup history when
the host says it has. It cannot be undone, needs the host online, and is refused while the database is still being
created, restored or re-applied. A container removed this way raises no alert. The backup objects in your bucket
stay under `machinator/<organization>/<database>/`. `DELETE` on the API route and `delete_database` still only
forget the record.

The same things are on the dashboard's projects page for owners, admins and operators, on `/api/projects/…` and
`/api/storage-targets` with the `act` scope, and as the MCP tools `list_databases`, `list_backups`,
`create_database`, `destroy_database`, `backup_database`, `verify_backup` and `restore_backup`.

**Rolling back to an older release.** An older hub reads a MariaDB row but does not know the engine: an application
redeployed in that environment would get a `DATABASE_URL_<NAME>` with no port or path. Before installing an older
release, either set that variable by hand at environment scope, which always wins, or destroy the MariaDB database.
The container keeps running untouched; nothing in a rollback sends a command.

## Engine metrics

Beyond the host's own numbers, an agent can read two engines: PostgreSQL (connections used and allowed, database
size, commits and rollbacks, cache hit ratio, replica lag, the longest transaction) and nginx (the connection counts
and requests served from `stub_status`). A target is set per host, by the dashboard's Engines section, `mach`
through the API, or the `set_engine` tool, and needs the `act` scope.

- A PostgreSQL target on a managed database needs no credential: name the database and the agent reads it from
  inside its own container.
- Any other PostgreSQL target takes a connection URL. It needs only the `pg_monitor` role, is sealed with the
  hub's secrets key, and is never shown again by any page, API route, tool, log line or event.
- An nginx target with no URL reads `http://127.0.0.1/nginx_status`.
- A monitor-only agent collects no engine and says so; nothing is sent to it again until it reports a new version.

## Git sources

A **git source** is a credential the hub holds so it can clone a private repository without a key on every host.
Creating one needs `MACHINATOR_SECRETS_KEY`, like variables, and so does deploying with one. Sources are listed
on the dashboard's projects page, on `GET /api/git-sources`, and by the MCP tools `list_git_sources` and
`create_git_source`.

A **deploy key** works with any forge that takes one — GitHub, GitLab, Bitbucket, Gitea, or a bare repository of
your own:

```bash
machinator source add ci --kind deploy-key   # prints the public line once; `source show ci` prints it again
machinator app set storefront --project shop --env production --source ci
```

Paste that line into the repository's deploy keys, and give the application an `ssh://` or `git@host:path` url.
The private half never leaves the hub except into the deploy itself, where it lands in a 0600 file beside the
checkout.

A **GitHub App** clones with a token the hub mints for each deploy, and its pushes can deploy. Create the App on
GitHub, install it on the repositories, then:

```bash
machinator source add forge --kind github-app --app-id 123456 --installation-id 789 \
  --private-key ./app.private-key.pem --webhook-secret "$(openssl rand -hex 32)"
machinator app set storefront --project shop --env production --source forge
```

`source add` prints the webhook path — `https://hub.example.com/api/hooks/github/<source id>` — to point the
App's webhook at, with the same secret. A push is verified by `X-Hub-Signature-256` and deploys every application
on that source whose repository and branch it names, at the commit that was pushed.

For a monorepo, say which directory an application lives in and which paths a push has to touch:

```bash
machinator app set storefront --project shop --env production \
  --base-dir services/storefront --watch services/storefront,shared/protocol
```

The compose path is then relative to `--base-dir`, and a push that touched nothing under `--watch` deploys
nothing. An application with neither deploys on any push to its branch.

## Previews

A **preview** is a short-lived copy of an application for one pull request or one branch: its own application in the
project's `preview` environment, cloned at the head commit, with an address of its own, taken away when the pull
request closes. Previews are off until an owner or an admin turns them on for an application:

```bash
machinator app preview settings shop production storefront --enable --host web-1 --max 3 --max-age-days 14
```

What they need:

- A **GitHub App git source** on the application (see Git sources). The App needs the `Pull requests: read-only`
  permission, and its webhook needs the `Pull requests` event ticked beside `Push`. A pull request opened, reopened
  or pushed to is created and deployed at its head commit; one closed is removed. The hub also asks GitHub for the
  open pull requests once a minute, so a missed webhook costs a minute and not a preview.
- A **host with a wildcard domain** and its proxy on (see Wildcard domains). Every preview runs on that one host and
  is served at `<preview name>-preview.<wildcard>`; a preview never creates a DNS record. A host reached through a
  tunnel or a relay cannot be a preview host, and a host that is one cannot be given a tunnel.
- Only pull requests from the application's own repository: a pull request from a fork never gets a preview, because
  whoever opens one would run code on the host.

The limits are the settings: at most `--max` previews at once (a pull request over it is skipped, and the skip is an
event), a preview removed after `--max-age-days` without a deploy, and each service of a preview capped at
`--cpus` and `--memory`. A preview is a copy taken when it is created: later changes to the base application's
settings do not reach it, `extra` compose keys are copied as written, and a compose service the settings do not name
is not capped. A preview resolves only the variables of the `preview` environment and of its own application, never
those of the organization or the project, and nothing on the host should be shared with production: **a preview host
should run nothing in production.**

```bash
machinator app preview list shop
machinator app preview add shop production storefront --pr 12
machinator app preview add shop production storefront --branch feature/login --label login
machinator app preview remove 3fa9c1d2
```

The same is on the projects page (a list, a Remove button, a create form, and for an owner or an admin the settings
form), on `GET /api/previews` and `.../applications/{app}/previews` with the `act` scope for the writes, and as the MCP
tools `list_previews`, `get_preview_settings`, `set_preview_settings`, `create_preview` and `remove_preview`. A
preview's application takes a deploy, a rollback, a variable and a domain like any other, and is changed in no other
way: change the base application. Removing a preview marks it `removing` at once; the host is then asked to bring the
compose project down with its volumes and delete the checkout, and the preview is gone only after a later report shows
the containers are. A host that is offline keeps it `removing`, with the error, until it answers.

## Build packs

An application does not have to bring its own `compose.yml`. Four other kinds build or pull the image they run,
and all of them end at the same generated one-service compose file — so runtime settings, published ports and
rolling back by digest work identically whichever one you pick.

| `--kind` | What it needs | What machinator runs |
|---|---|---|
| `dockerfile` | a Dockerfile in the repository | `docker build -t machinator/<app id>:<commit> -f <dockerfile> <context>` |
| `static` | a directory of files to serve | the same, over a generated `FROM nginx:alpine` + `COPY <build dir>` |
| `buildpack` | source with no Dockerfile | `pack build machinator/<app id>:<commit> --builder <builder> --path <context>` |
| `image` | an image reference | nothing — it pulls what you named |

```bash
machinator app add api --project shop --env production --kind dockerfile \
  --source-url https://github.com/acme/shop.git --source-ref main \
  --dockerfile services/api/Dockerfile --context services/api --hosts web-1

machinator app add site --project shop --env production --kind static \
  --source-url https://github.com/acme/site.git --build-dir public --hosts web-1
```

`--dockerfile` defaults to `Dockerfile`, `--context` and `--build-dir` to `--base-dir`, and `--builder` to
`paketobuildpacks/builder-jammy-base`. Every variable you marked `--build-time` reaches the build as
`--build-arg` (as `--env` for a buildpack); the rest stay in the application's `.env`, because a build argument
ends up in an image layer that anyone who can pull the image can read. The tag carries the commit, so deploying
the same commit twice is the same image.

`dockerfile` and `static` need only Docker, which the host already has. `buildpack` needs the `pack` tool:

```bash
curl -fsSL https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh \
  | sh -s -- agent --hub https://hub.example.com --token <token> --with-pack
```

### Private registries

Give the hub a registry credential and a `kind=image` application can name a private image:

```bash
machinator registry add ghcr --server ghcr.io --username acme --password "$GHCR_TOKEN"
machinator app set api --project shop --env production --registry ghcr
```

The password is sealed the way a variable is and is never shown again — there is no `registry show`, no API read
and no MCP tool that returns one. Replace the registry to change it. On the host, the deploy runs
`docker login --password-stdin` with the password on standard input, pulls, and logs out again.

### Building somewhere else

A small VPS should not be compiling. Point an application at a dedicated build host and it will build there and
push, while the hosts that run it only ever pull:

```bash
machinator app set api --project shop --env production --registry ghcr --build-host builder-1
```

`--build-host` needs `--registry` — an image built on one machine and run on another has to travel — and it may
not be one of the application's own hosts. `app deploy` then queues the build first and answers with its row;
when the build succeeds the deploy of that exact digest is queued to each host, with its own deployment number
and its own log. `app deployments` shows both.

Registries are listed on the dashboard's projects page, on `GET /api/registries`, and by the MCP tools
`list_registries` and `create_registry`.

## Runtime settings and scheduled tasks

What an application's containers are allowed to be — a health check, a restart policy, CPU and memory limits,
published ports, volumes, labels, and any compose key machinator does not model — is set per compose service and
carried to the host by the next deploy, as a compose override written beside the application's own compose file.
The repository's file is never edited, and a setting removed here disappears from the host on the next deploy.

```bash
machinator app settings set storefront --project shop --env production --service web \
  --restart unless-stopped --cpus 0.5 --memory 512m --port 8080:80 \
  --volume data:/var/lib/data --label owner=platform \
  --health-test curl --health-test -f --health-test http://localhost/ --health-interval 30 --health-retries 3

machinator app settings show storefront --project shop --env production
```

A health check is a command and its arguments, one `--health-test` each, never a shell string — nothing in it is
word-split or expanded on the host. A port that does not parse, a volume whose source is neither an absolute path
nor a volume name, and a label with a newline in it are refused rather than corrected. `--file settings.json`
sets every service at once.

A **task** is a command written down as part of an application and run inside that application's own container,
on a schedule or on demand:

```bash
machinator app task add nightly --app storefront --project shop --env production \
  --service web --schedule "daily at 03:30" -- rails db:migrate

machinator app task list storefront --project shop --env production
machinator app task run nightly --app storefront --project shop --env production \
  --hub https://hub.example.com --token <api token>
```

The schedule is `every 15m`, `every 2h` or `daily at HH:MM` in UTC, and the hub runs what is due once a minute, on
the first of the application's hosts that is reporting. Each run leaves a `task_succeeded` or `task_failed` event
carrying what the command printed. **Nothing here runs a command on a host**: a task's command is stored when the
task is created, `run_application_task` names a task and has nowhere to put a command of its own, and it runs
inside the application's container. `list_application_tasks` shows every task's exact command, so what may be run
is a list anyone with the read scope can read.

Settings and tasks are on the dashboard's projects page for owners, admins and operators, on
`/api/projects/…/applications/…/settings` and `…/tasks` with the `act` scope, and as the MCP tools
`get_application_settings`, `set_application_settings`, `list_application_tasks` and `run_application_task`.

## Runbooks

A **runbook** is a plan written down once and carried out step by step: an ordered list of the actions machinator
already performs — restart, start, stop, enable or disable a unit, restart, start or stop a container, run a
cleanup, deploy, roll back, run one of an application's tasks, update an agent — each naming what it acts on. A plan
is a JSON file:

```json
{ "name": "site-down",
  "description": "what to do when the storefront stops answering",
  "steps": [ { "kind": "restart_unit", "host": "web-1", "unit": "nginx.service" },
             { "kind": "run_cleanup", "host": "web-1", "kinds": ["images"], "needs_approval": false } ] }
```

```bash
machinator runbook add --file site-down.json
machinator runbook run site-down          # asks for a run; it waits for a person
machinator runbook runs                   # every run, newest first
machinator runbook approve <run>          # or: reject
```

**Approving a run is a person's act.** An AI operator can write a plan and ask for a run of it, and it cannot
allow one: `POST /api/runbook-runs/{id}/approve` answers 403 to every API token, and there is no MCP tool that
approves. The two doors are the dashboard's `/runbooks` page — which shows every plan, the runs waiting for
someone, and each finished run's step-by-step output to anyone signed in, with the Run, Approve and Reject
buttons for owners, admins and operators — and `mach runbook approve`.
A step says `"needs_approval": false` to opt out; a step that says nothing about it needs approval, so a plan
written carelessly waits rather than runs. A plan cannot be edited or removed while a run of it is waiting or in
flight — what somebody approved is what runs; decide the run first.

Once allowed, the hub carries out the steps in order on the hosts they name, records what each one printed, and
**stops at the first failure**. A run waiting for someone opens an alert — `runbook_pending`, resolved by the
`runbook_decided` an approval or a rejection writes — so whichever channels your routes name are told that a plan
is waiting, once, and told again when the decision is made. How the run itself ended is a `runbook_succeeded` or
a `runbook_failed` event naming the step it stopped at.

## Live logs

A unit's journal or a container's output, followed in the dashboard as it happens. Every unit and container on a
host's page carries a **Tail** link: the page opens a scrolling log, a search box narrows what is on screen, and
**Stop** lets go of it. A deploy's build log arrives the same way on its deployment page while it is still
running, instead of turning up whole at the end.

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

## Web terminal

A shell on a host, or inside one of its containers, in the dashboard. A host's page carries a **Terminal** button
under its details and one beside every container on it; the page that opens is a scrolling pane of output and one
line of input, with **Ctrl-C** and **Close** beside it.

**It is for people only.** A token is refused a terminal whatever its scopes, so there is no `/api/*` route and no
MCP tool for one — an AI operator restarts a unit, runs a stored task or asks for a runbook, and a shell is not on
the list. Opening one needs the operator role or above, exactly like the dashboard's other writes, and both ends
of a session are events: `terminal_opened` and `terminal_closed`, each naming the person, the host and the
container if there was one.

The host opens no port for it either. The agent opens the same outbound stream a followed log arrives on, plus one
more request the hub writes your keystrokes into as you type them, and copies that into a `/bin/sh` running under
a pty. Closing the page ends the session and the shell with it; so does 15 minutes with nothing typed, two hours
whatever you are doing, or the host going quiet. A host reached over SSH has no terminal: there is no agent there
to open the two requests one is made of.

## Provisioning servers

Create a server at Hetzner Cloud or DigitalOcean with the agent installed by cloud-init, and delete it again --
from `mach`, the API, MCP or the dashboard's `/cloud` page.

```bash
export MACHINATOR_HUB_PUBLIC_URL=https://hub.example.com   # where a provisioned server's agent reports to
machinator cloud credential add --provider hetzner --name prod --token <provider-token>
machinator cloud options --credential prod                 # the provider's own regions, sizes and images
machinator cloud server add --credential prod --name web-3 --region fsn1 --size cx22 --image ubuntu-24.04 \
  --project shop --env production                           # optional: place it in a project and environment
machinator cloud server list                                # status, address, region, size, placement
machinator cloud server remove web-3                        # deletes it at the provider too
```

A credential's token is encrypted the same way a secret's value is, and no read -- `mach`, the API or the
dashboard -- ever shows it again. `mach cloud server add` creates the machinator host, hands its token to the new
server's cloud-init, and asks the provider to create it, the same flow the API's `POST /api/cloud/servers` and
MCP's `provision_server` tool take; a hub that is running polls the new server every 30 seconds until it has an
address, at which point it reports online the ordinary way. Neither provider has been verified against a real
account -- see [openspec/specs/cloud-provisioning/spec.md](openspec/specs/cloud-provisioning/spec.md).

A server may be placed in a project, and in one of that project's environments, when it is provisioned: `--project`
and `--env` on `mach`, `project` and `environment` in the API and MCP bodies, a Project select on the page. Placement
is read only by who reaches the project -- a caller who does not reach it sees the server with no placement, and a
token restricted to one project cannot provision at all. Deleting the project or the environment leaves the server
unplaced and running. A running server can be rebooted -- `POST /api/cloud/servers/{id}/reboot`, MCP's
`reboot_server` tool, or the Reboot button on `/cloud`, which asks first. It is a soft reboot, the provider's
own request and not a power cycle, and like the rest of provisioning it has not been verified against a real account.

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
| `MACHINATOR_HUB_STREAM_MAX` | `30m` | how long one live log or build stream may last |
| `MACHINATOR_GITHUB_TOKEN` | unset (placeholder) | needed only for a private repository or to lift GitHub's anonymous rate limit; also read by `hub update` and sent to a provisioned server's installer as `--github-token` |
| `MACHINATOR_RELEASES_REPO` | `blagojsk/machinator` (placeholder) | repository releases are read from |
| `MACHINATOR_SECRETS_KEY` | unset | direct mode only: base64 of 32 bytes (`openssl rand -base64 32`); the hub warns while it is set, and `MACHINATOR_SECRETS_KEY_FILE` is the way; variables, deploy hook secrets, cloud credentials and git sources are encrypted under it. Required once any variable, cloud credential or git source exists — the hub refuses to start without it |
| `MACHINATOR_SECRETS_KEY_FILE` | unset | a file holding base64 of 32 bytes: the key itself in direct mode, the key that wraps the hub's data keys in wrapped mode; the hub moves to wrapped mode when it starts with one. Also `--secrets-key-file` on every command that opens a sealed value |
| `MACHINATOR_SECRETS_KEY_NEXT_FILE` | unset | a second key file the hub re-wraps its data keys under, to replace the first; only on a wrapped hub |
| `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` | unset | how old the active data key may get before the hub rotates it, a positive duration such as `2160h`; needs a key file, and unset starts no rotation |
| `MACHINATOR_HUB_API_ALLOW` | empty | CIDRs (comma-separated) allowed to reach `/api/*` (except `/api/agent/*`) and `/mcp`; empty means everyone |
| `MACHINATOR_HUB_DASHBOARD_ALLOW` | empty | CIDRs (comma-separated) allowed to reach the dashboard, `/login` included; `/status/*` stays public regardless; empty means everyone |
| `MACHINATOR_HUB_TRUSTED_PROXIES` | empty | CIDRs (comma-separated) of reverse proxies trusted to set `X-Forwarded-For` |
| `MACHINATOR_HUB_PUBLIC_URL` | unset | this hub's own externally reachable URL; required to provision a cloud server (baked into its cloud-init) and to open a checkout (the payment provider's webhook callback) |
| `MACHINATOR_HUB_INSTALLER_URL` | the released `install.sh` | where cloud-init fetches the installer from |
| `MACHINATOR_HUB_APP_UNITS` | unset | the systemd services listed as applications, by name or glob, e.g. `shop-api.service,billing.service` |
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
| `MACHINATOR_AGENT_ACT_UNITS` | empty | comma-separated exact `.service` names a monitor-only agent may start, stop and restart; a glob, another suffix or an invalid name, or the list without `MACHINATOR_AGENT_MONITOR_ONLY=true`, stops the agent at start |
| `MACHINATOR_AGENT_DOCKER_READ_ONLY` | `false` | use the Docker socket only when it answers as `machinator docker-proxy`; needs `MACHINATOR_AGENT_MONITOR_ONLY=true` |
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

Bearer tokens throughout. Read scope: `GET /api/status`, `/api/releases`, `/api/hosts`, `/api/hosts/{host}`,
`/api/hosts/{host}/metrics`, `/units`, `/units/{unit}/logs`, `/containers`, `/stacks`, `/stacks/{stack}`,
`/containers/{container}/logs`,
`/containers/{container}/metrics`, `/mounts`, `/mounts/metrics?path=`, `POST .../units/{unit}/tail`, `POST
.../containers/{container}/tail`, `GET /api/streams/{id}`, `/api/events`, `/api/checks`, `/api/checks/{id}/results`,
`/api/channels`, `/api/routes`, `/api/status-pages`, `/api/projects`, `/api/projects/{project}/environments`,
`/api/projects/{project}/environments/{env}/applications`, `/api/applications?host=`, `/api/tags?tag=`,
`/api/variables?scope=&id=`, `.../applications/{app}/deployments`, `/api/deployments/{id}`, `/api/releases`,
`.../applications/{app}/domains`, `/api/previews`, `.../applications/{app}/previews/settings`,
`/api/hosts/{host}/proxy`, `/api/hosts/{host}/wildcard`, `/api/git-sources`,
`/api/git-sources/{id}`, `.../environments/{env}/databases`, `.../databases/{db}`, `.../databases/{db}/backups`,
`.../databases/{db}/schedule`, `/api/storage-targets`, `/api/cloud/credentials`,
`/api/cloud/credentials/{id}/options`, `/api/cloud/servers`, `/api/runbooks`, `/api/runbooks/{id}`,
`/api/runbook-runs`, `/api/runbook-runs/{id}`. Act scope: `POST .../restart`, `POST .../start`
and `POST .../stop` on a unit, a container or a compose stack, `POST .../enable` and `POST .../disable` on a
unit alone,
`POST /api/hosts/{host}/update`, `POST /api/checks`,
`DELETE /api/checks/{id}`, `POST /api/channels`, `DELETE /api/channels/{id}`, `POST
/api/channels/{id}/test`, `POST /api/routes`, `DELETE /api/routes/{id}`, `POST /api/status-pages`, `PUT
/api/status-pages/{id}`, `DELETE /api/status-pages/{id}`, every write under `/api/projects`, `PUT`/`DELETE
/api/tags/{kind}/{id}/{tag}`, `PUT`/`DELETE /api/variables`, `POST /api/variables/import`, the resolved variables of
one application, `POST .../applications/{app}/deploy`, `/rollback` and `/hook`,
`POST .../applications/{app}/previews`, `PUT .../previews/settings`, `DELETE /api/previews/{id}`, `POST`/`DELETE
.../applications/{app}/domains`, `POST /api/hosts/{host}/proxy` and `POST /api/hosts/{host}/wildcard`, `POST`/`DELETE
/api/git-sources`, every write under `.../databases`, `/api/storage-targets` and `/api/cloud`, `POST
/api/backups/{id}/verify` and `/restore`, `GET .../databases/{db}?reveal=true`, which hands back a connection URL and
records that it did, and `POST`/`PUT`/`DELETE /api/runbooks` with `POST /api/runbooks/{id}/run`. `POST
/api/hooks/{application_id}` and `POST /api/hooks/github/{source}` take no token at all — each is verified by its
signature; `POST /api/runbook-runs/{id}/approve` and `/reject` take no token successfully at all — approving is a
person's act, and they answer 403 to every token. `{host}`, `{project}`, `{env}`, `{app}` and `{db}` each accept an id
or a name; a secret's value reads `<secret>` everywhere, and a cloud credential's token is never returned at all. The
full table with every parameter is in [openspec/specs/api/spec.md](openspec/specs/api/spec.md).

## Driving a hub remotely

`machinator remote` talks to a running hub over HTTP with an API token, the same door `machinator cleanup` has
always used:

```bash
mach remote hosts --hub https://hub.example.com --token <token>
mach remote restart web-1 nginx.service --hub https://hub.example.com --token <token>
mach remote stacks web-1 --hub https://hub.example.com --token <token>
mach remote deploy web --project acme --env production --hub https://hub.example.com --token <token>
```

`--hub`/`MACHINATOR_HUB_URL` and `--token`/`MACHINATOR_API_TOKEN` name the hub and the token every subcommand
but `remote openapi` needs; `--json` prints the raw response instead of a table. `GET /api/openapi.json` is the
OpenAPI 3.1 document the API is described by, unauthenticated like `/version` so a client generator can fetch
it before it holds a token — no generated client ships with machinator itself.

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
