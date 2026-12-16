## Context

A process's command line is readable by every process on its host, and machinator serves it: the agent
reports the top processes with their joined command lines (`model.Process.Command`), and
`GET /api/hosts/{host}/processes` answers them to any member with the `read` scope. The plan review of
`project-access` (PR #185) found four command lines machinator builds that carry a secret. This change was
cut out of `project-access` when the list outgrew that change's purpose.

Facts checked against the worktree at ce4f89d:

- Every command the agent runs is an argv handed to `exec.Command`; nothing goes through a shell. The runner
  already takes an environment for the child (`d.exec(ctx, log, env, name, args...)` in `internal/deploy`)
  and standard input (`RunStdin`, used by `docker login --password-stdin`).
- A managed database is started by a `deploy_application` command whose `DeploySpec` carries the generated
  compose text and `Variables`, which the agent writes to `.env` at mode 0600 (`internal/deploy/deploy.go`).
  `databaseCompose` is called from `startDatabase` alone, and that from `CreateDatabase` alone: nothing
  re-applies a database's stack today.
- A host reports its agent's version (`model.HostInfo.AgentVersion`), but nothing in the hub orders two
  versions, and a development build's version is not a release number. The plan therefore never asks "is
  this agent new enough"; where it matters the agent says what it did (`CommandResult.stack_revision`).
- A database's password is 24 random bytes in hex (`randomSecret`), so it holds no quote, backslash or space.
- The agent's unit names no `User=`: the agent runs as root unless it was installed otherwise.
- The event log is pruned by `hub.Config.Retention`, 48 hours unless configured.
- Migrations end at 032 on master; 033 and 034 are `project-access`'s and `mcp-oauth`'s.

## The sweep

Two passes. The first searched `internal` for the flags and variables a secret travels in. The second listed
every file that calls `exec.Command` or a runner's `Run`, `RunStdin` or `exec`, so that a builder no keyword
names is still read: `internal/backup`, `internal/deploy`, `internal/tunnel`, `internal/proxy` and
`internal/collect` (`systemd.go`, `systemd_fleet.go`, `osupdates.go`) are all of them outside tests and test
fixtures. To those the plan adds the two places that write a command for something else to run:
`internal/hub/databases.go` (a compose file) and `internal/hub/cloud` (cloud-init), and the units, the
compose file and the scripts under `deploy/`. The first pass of this sweep read `deploy/install.sh` for its
flags and missed the command lines it builds itself; the review's fifth round found them (F37), and the row
is the table's last.

| Where | The secret | On the command line today | For how long |
|---|---|---|---|
| `internal/backup/engines.go`: dump, restore, ping, size | a PostgreSQL or MySQL database's password | `docker exec -e PGPASSWORD=<password>`, `-e MYSQL_PWD=<password>` | the length of the command |
| `internal/backup/engines.go`: dump, ping, size, save-off | a Redis database's password | `redis-cli -a <password>`, on `docker`'s command line and on `redis-cli`'s | the length of the command |
| `internal/backup/engines.go`: the scratch container of a verification | the same passwords | `docker run -e POSTGRES_PASSWORD=<password>`, `-e MYSQL_ROOT_PASSWORD=<password>`, `redis-server --requirepass <password>` | the length of the verification |
| `internal/hub/databases.go` `databaseCompose` | a managed Redis database's password | `command: ["redis-server", "--requirepass", "${…}"]`, interpolated by compose | as long as the database runs |
| `internal/tunnel/tunnel.go` `configureCloudflare` | a Cloudflare tunnel's connector token | `docker run … cloudflared tunnel run --token <token>` | as long as the tunnel runs |
| `internal/deploy/deploy.go` `git clone`, `git remote set-url` | a GitHub App installation token, valid for an hour | inside the URL, `https://x-access-token:<token>@github.com/…` (`model.GitHubCloneURL`); also written to the checkout's `.git/config` until a deferred reset takes it out when the same deploy returns | the length of each `git` command |
| `internal/deploy/deploy.go` `buildArgs` | the value of every build-time variable, secret ones included | `docker build --build-arg NAME=value`, `pack build --env NAME=value` | the length of the build |
| `internal/hub/cloud/cloudinit.go` | a new host's token, and the hub's GitHub token when set | `sh -s -- agent --hub … --token <token> --github-token <token>`, inside the `sh -c` cloud-init runs | the length of the first boot's install |
| `deploy/install.sh` `fetch` and `fetch_asset` (lines 126, 132, 245, 247) | the GitHub token of a private deployment | `curl -H "Authorization: token <token>"`, `wget --header=…` | the length of each download, three or four per install |

Read and found clean, so the next review can check the list rather than rebuild it:

- `docker login` takes the registry password on standard input (`--password-stdin`).
- A deploy key reaches `git` as a 0600 file named by `GIT_SSH_COMMAND`, a variable of the child.
- The relay tunnel's private key is a 0600 state file and is used by the agent's own SSH client, in process.
- Backups are signed and uploaded by the agent's own S3 client; no tool is given the secret access key.
- The engine metrics collector connects to PostgreSQL in process.
- The hub reaches a host in SSH mode with its own client (`golang.org/x/crypto/ssh`), and what it runs there
  is `systemctl` and `journalctl` for a watched host; no secret is among their arguments.
- The agent updates itself by downloading its own binary in process; it runs no installer.
- `internal/collect` runs `systemctl`, `journalctl` and the package manager's own listing; none takes a secret.
- The proxy's `docker exec` reloads a configuration and carries no secret.
- The units under `deploy/` read `EnvironmentFile`; the hub's compose file reads its environment.
- A PostgreSQL or MySQL database's own compose file takes the password as `environment:`, from `.env`.

Not this change's, and said so: a command line a person types. `install.sh agent --token <token>` (it already
accepts `--token -`), `machinator … --token`, `--secret-access-key`, `--secrets-key` and `var set NAME=VALUE`
each have a variable beside the flag (`configuration` spec). An application task's argv is what its author
wrote.

## Decisions

### One rule, and three ways to keep it

No argv machinator builds holds a secret. A secret reaches a tool by, in order of preference:

1. **The child's environment**, where the tool reads a variable and the agent starts the tool itself:
   `git` (`GIT_ASKPASS` and a token variable) and `docker build` (the build-time variables, with the limits
   under "Builds").
2. **An env-file**, where the tool is `docker` and the variable has to arrive inside a container:
   `docker exec --env-file` and `docker run --env-file`. The agent writes the file at mode 0600 in a
   directory of its own made with `os.MkdirTemp`, passes its path, and removes the directory when the command
   returns, on success and on failure. Docker reads the file when it creates the exec or the container, so
   nothing needs it afterwards.
3. **A configuration file written inside the container**, where the tool reads no variable for the secret:
   `redis-server`.

Rejected: standard input for the database tools. A dump writes to standard output and a restore reads the
dump from standard input, so the channel is taken. Rejected: relying on `internal/backup`'s log redaction
(`backup.go` masks `-e NAME=value`, `-a` and `--requirepass`). It hides a value from machinator's own log
and does nothing for `/proc`; it stays as it is.

### Databases: env-files for the clients, a file written in the container for `redis-server`

| Engine | Client commands | Server |
|---|---|---|
| PostgreSQL | `docker exec --env-file F <container> pg_dump …`, with `PGPASSWORD` in `F` | unchanged: `environment:` from `.env`; the scratch container takes `POSTGRES_PASSWORD`, `POSTGRES_USER` and `POSTGRES_DB` from `--env-file` |
| MySQL | the same with `MYSQL_PWD` | unchanged; the scratch container takes `MYSQL_ROOT_PASSWORD` and `MYSQL_DATABASE` from `--env-file` |
| Redis | `docker exec --env-file F <container> redis-cli --no-auth-warning …`, with `REDISCLI_AUTH` in `F` and no `-a` | a fixed start script, below; the password arrives as a variable, from `.env` for a managed database and from `--env-file` for the scratch container |

An env-file is `NAME=value` lines taken literally, so a value is refused if it holds a newline; a password
machinator generated never does, and the builder checks rather than trusts.

**How `redis-server` gets its password.** The image reads no variable for one, which is why the password is
on the command line today. The container's command becomes a fixed script run by the image's own shell:

    sh -c 'printf "requirepass \"%s\"\n" "$MACHINATOR_REDIS_PASSWORD" > /tmp/redis.conf
           && exec docker-entrypoint.sh redis-server /tmp/redis.conf --dir … --dbfilename …'

The script is a constant: nothing caller-supplied is part of it, and the password is a variable it reads, set
by compose's `environment:` from the 0600 `.env` exactly as `POSTGRES_PASSWORD` is. In the compose file the
`$` is written `$$`, so compose hands the shell the variable's name and not its value. `printf` is the
shell's builtin, so no process is started with the password among its arguments, and `redis-server`'s own
command line names a file.

**Who can read the file (F33).** The review's point was that a 0600 file written by root and mounted into the container
cannot be read once the image's entrypoint has dropped to the `redis` user. The image's uid for that user could not be
checked from this worktree without pulling it, and it is the image's to change, so the plan does not depend on it. The
file is written inside the container, by whatever user the container starts as, before the script hands over to the
image's own entrypoint, which drops privileges as it always has; the file is 0644 in the container's own filesystem, so
the script sets `umask 022` first: a Docker whose default umask is 0077 would otherwise leave it 0600 root, unreadable
by the image's own user. Inside the container the only processes are the database's, which hold the password already. On
the host the container's filesystem is under Docker's root directory, which only root enters. Nothing is written beside
the compose file and nothing is mounted. The test the review asked for is task 2.3: the server starts, runs as the user
the unmodified image runs it as, refuses a client without the password and accepts one with it.

Rejected: a 0600 file on the host bind-mounted into the container, the first plan. It needs the container's
uid, or a wider mode, and a new field on the deploy command that an older agent would ignore, leaving Docker
to create a directory where the file should be. Rejected: compose `configs:` with inline content, which
needs a compose release the hub cannot ask a host for.

Because the hub writes the compose file and every agent runs what it is sent, a Redis database created
after the hub is upgraded has no password on its command line whatever its host's agent is.

A password is refused by both builders if it holds `"`, `\`, or a newline; a generated one never does.

### An older agent

The commands the agent builds itself (backups, the tunnel's connector, `git`, builds) are the old ones until
the agent is updated: nothing the hub sends changes them. The hub does not try to tell an old agent from a
new one by its version, which it has no ordering for. Where the difference has to be recorded, for a tunnel,
the agent says so: `CommandResult` gains `stack_revision` (`omitempty`), which an agent of this release sets
to 2 on a `configure_tunnel` it ran without the token among the arguments. An older agent sends nothing, and
the hub reads nothing as 1. This is the reason the upgrade step below starts with updating agents.

### The tunnel: `TUNNEL_TOKEN` in an env-file

`cloudflared` reads its connector token from `TUNNEL_TOKEN`. `configureCloudflare` runs
`docker run -d … --env-file F cloudflared tunnel run`, with no `--token`. The token is then in the container's
environment, which `docker inspect` shows to root on the host and to nobody else, and in no process's
command line.

### Git: `GIT_ASKPASS`, and the token leaves the URL

The hub keeps sending `clone_url` as it does (`git-sources` spec), so an old agent and a new hub, and the
other way round, still work. The agent takes the URL apart before `git` sees it: it clones
`https://x-access-token@github.com/<owner>/<repo>.git`, which names a user and no secret, sets `GIT_ASKPASS`
to a helper and `GIT_TERMINAL_PROMPT=0`, and puts the token in a variable of the child's environment that the
helper prints. The helper is a fixed file the agent writes at mode 0700 in its temporary directory, two lines
with no value in them; nothing caller-supplied is ever part of it. `git remote set-url origin` is then given
the same token-free URL, so the token is no longer written into `.git/config` at all. Today it is, and a
deferred reset takes it out when the same deploy returns, on the failure path too (`deploy.go:330`); that
reset stays as it is and still sets the source's own URL. Every `git` command of a deploy that reaches the
remote (the clone, the fetches of a later deploy, the unshallow) is given the same environment, as each is
given the deploy key's today, and each is run with `-c credential.helper=` so that a helper configured on the
host cannot answer in the token's place or store it. Rejected: `http.extraHeader` through `GIT_CONFIG_COUNT`,
which needs git 2.31 and would have to be probed for; `GIT_ASKPASS` is in every git a host has.

### Builds: an env-file for `pack`, a checked name and a clean environment for `docker build`

A build-time variable is named by whoever may write the application's variables, and its name is checked
only by `model.ValidVariableName`. So the channel that carries its value must not be one the build tool
itself reads its own settings from (F36): `RunEnv` appends to `os.Environ()`, and a variable named
`DOCKER_HOST`, `DOCKER_CONFIG` or `PATH` placed there would steer the agent's own `docker`.

`pack build` takes `--env-file`: `NAME=value` lines that go to the build and that `pack` does not read for
itself. That is the whole fix for a buildpack build: an env-file as for the database tools, nothing in the
argv and nothing in `pack`'s environment.

`docker build` has no such flag. `--build-arg NAME` with no `=` takes the value from `docker`'s own
environment, and that is the only channel the tool offers besides the argv. The review offered two ways to
make it safe, and the plan takes both, because neither is enough alone:

- **A clean environment for the child.** Not `os.Environ()` plus the variables, but a fixed short list taken
  from the agent's environment (`PATH`, `HOME`, `DOCKER_HOST`, `DOCKER_CONFIG`, `DOCKER_CONTEXT`,
  `DOCKER_CERT_PATH`, `DOCKER_TLS_VERIFY`, `TMPDIR`), then the build's variables. Nothing else the agent
  holds reaches a build. Alone this stops nothing: `DOCKER_HOST` named as a build variable is still read by
  `docker`, clean base or not.
- **A refused name.** A build-time variable is refused, by name, before `docker` is started, when `docker`
  would read it: a name on the list above, any name beginning `DOCKER_`, `BUILDKIT_`, `BUILDX_`, `COMPOSE_`,
  `LD_`, `SSL_`, `XDG_` or `GIT_`, and `GODEBUG`, `HOME`, `PATH`, `TMPDIR`, `USER`, `SHELL`, `ENV`,
  `BASH_ENV`, `IFS`, `NO_COLOR`. The proxy names (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `ALL_PROXY`,
  `FTP_PROXY`, in either case) are Docker's own predefined build arguments and people do set them; they are
  refused only when the agent's environment sets `DOCKER_HOST` to something other than a unix socket, since
  `docker` uses no proxy to reach a socket. The deploy fails with
  `build variable NAME is read by docker itself and cannot be build-time`, and the hub refuses the names that
  are refused everywhere when a variable is marked build-time, so the usual place to learn it is the form and
  not a failed deploy. The proxy names are the agent's alone to refuse: the rule depends on the agent's
  `DOCKER_HOST`, which the hub does not know (F47). Four callers of the store's `SetVariable` can mark a
  variable build-time, and they are all of its callers. Two are in the `Service`, `SetVariable` and
  `ImportVariables` (F45), which the REST routes and the MCP tools end in; the dashboard has no variable form.
  Two are in the CLI, `var set --build-time` and `var import --build-time` (`internal/cli/variables.go:104`
  and `:219`), which open the database and never pass the `Service` (F49). The check is one function in
  `internal/model`, so the CLI can call it without the hub. The two `Service` writes go through one private
  method that calls it and then the store; the two CLI writes call it before the store, `var import` for every
  name before the first is stored. An import refuses the whole body when one of its names is refused, before
  anything is stored.

This is the safer of the two because the refusal is the half that closes the hole the finding describes, and
it is a list, which can miss a name a later `docker` starts reading. The clean base bounds what a miss can
do to the variables the project's own operator set, and keeps the agent's token and everything else in its
environment out of builds, which they are in today. Stated limits: the list is maintained by hand, and
whoever may set a build-time variable may already write the `Dockerfile` the agent's Docker builds.
Rejected: building through a generated compose or bake file that holds the values. It keeps names and
values out of both argv and environment, but it changes how every image is built to fix how one value
travels.

A build argument still ends up in the image's history, which is Docker's behaviour and what a `Dockerfile`
author chooses by using `ARG` for a secret; the `build-packs` spec says so at archive. An application that
has a build-time variable with a refused name stops deploying at this release, and the README's upgrade note
says which names and why.

### Cloud-init: a 0600 file and `--env-file`

`CloudInit` writes `/run/machinator/install.env` through cloud-init's `write_files`, mode 0600, owned by
root, holding `MACHINATOR_AGENT_TOKEN` and, when set, `MACHINATOR_GITHUB_TOKEN`. Its one `runcmd` downloads
the installer to a file, runs it with `agent --hub <public URL> --env-file /run/machinator/install.env`, and
removes both files. `deploy/install.sh` gains `--env-file PATH`: it reads `NAME=value` lines, accepts those
two names and refuses any other, and never sources the file. `--token` and `--github-token` stay for a
person at a prompt.

The installer's own downloads carry the GitHub token on `curl`'s and `wget`'s command line today, whichever
way the token arrived (F37). `curl` is given `-K -` and reads `header = "Authorization: token …"` from a
here-document on its standard input, which a POSIX shell feeds without an argument; the URL and the other
options stay on the command line. `wget` is given `--config=FILE`, a 0600 file from `mktemp` under `umask 077`
that `fetch` and `fetch_asset` remove themselves, after `wget` returns and before they return its status, on
success and on failure. No trap is involved: `fetch` runs inside `$(…)` subshells, the traps there are per
function, and `resolve_version` has none (F46); a `wget` without `--config` (busybox) cannot be given a header
off its command line, so the installer refuses a token there and asks for `curl`. A token holding a quote, a
backslash or whitespace is refused before either. The user-data itself stays readable to root on the server
through the provider's metadata service; that is the provider's, and the host token is in
`/etc/machinator/agent.env` on that server in any case.

### Stacks that already exist

Fixing the builders changes nothing that is already running. A Redis database started before this release
keeps `--requirepass <password>` on its command line, and a Cloudflare tunnel keeps `--token <token>`, until
each container is created again, and nothing in machinator does that on its own: `databaseCompose` runs only
when a database is created, and a Cloudflare tunnel's connector is run only when the tunnel is attached (a
hostname added later changes the ingress at Cloudflare and sends the host nothing).

**What records it.** Migration `035_stack_revision.sql` adds `databases.stack_revision` and
`hosts.tunnel_stack_revision` (a host's attached tunnel is columns of `hosts`, migration 028), each
`INTEGER NOT NULL DEFAULT 1`. Revision 1 means "started with a secret on the command line". A database is
written with 2 when this release creates it, since the hub wrote its compose file. A tunnel is written with
what the agent's result says, so a tunnel attached through an agent that has not been updated is at 1 and on
the list, where it belongs.

**What triggers it.** Nothing automatic. A page for the platform operator, `GET /admin/stacks`, lists every
Redis database and every Cloudflare tunnel at revision 1, across organizations, with the host, its agent's
version and whether it is online. Each row has one button, `POST /admin/stacks/databases/{id}/reapply` or
`POST /admin/stacks/tunnels/{host}/reapply`, enabled when the host is online. The page shows each host's
agent version and says that a tunnel's host needs its agent updated first: pressed before that, the connector
is restarted by the old agent, the token is on the command line again, the row stays, and the event says so.
There is no "all" button: each press is a restart of something in production, and the person pressing
it chooses when.

**What a press does, and where it runs.** Both re-applies answer the form at once and do the work on a
detached goroutine, as creating a database and attaching a tunnel do; the row shows `re-applying` while one
is in flight (a set on the `Service`, keyed by the stack), and a second press during that time sends
nothing.

For a database, `Service.ReapplyDatabaseStack`:

1. sends the host a `save_database` command, a new command kind that carries the database's `BackupSpec`
   and makes the agent run `redis-cli --no-auth-warning SAVE` in the container, the password in an env-file
   as `REDISCLI_AUTH`. It answers ok only when Redis answered `OK`, so the snapshot on the volume is whole
   and current before anything is stopped (F38). An agent older than this release answers
   `model.UnknownKindText`, as it does for any kind it does not know;
2. stops there if the save did not answer ok: nothing is recreated, the row stays at 1, and the event says
   why (`…; the host's agent is older than this release` for the unknown kind). This is also what keeps a
   database from being restarted through an agent that has not been updated;
3. otherwise sends the same `deploy_application` command `startDatabase` sends, with the new compose file;
   compose sees a changed service and recreates the one container on the same named volume;
4. sets revision 2 when the stack came up, and writes the event.

For a tunnel, `configureTunnel` cannot be used as it is: it starts a goroutine, returns nothing and emits
its own event (F41). The function it starts, `runTunnelConfiguration`, already runs the command to its end
under the host's proxy lock. It gains a return value, the outcome of the command (ok, the agent's
`stack_revision`, the error text), and writes `hosts.tunnel_stack_revision` itself, under the lock, whenever
a Cloudflare connector was run: the reported revision, or 1 when none was reported. `configureTunnel` keeps
its goroutine and ignores the return; attach therefore records the revision with no change to its callers.
`Service.ReapplyTunnel` calls `runTunnelConfiguration` from its own detached goroutine, reads the outcome and
writes the re-apply event. The tunnel's ordinary event is written as well, as on any configuration.

Each re-apply writes one `action` event in the stack's own organization, naming the platform operator:
`database <name> stack re-applied by <actor>`, `tunnel on <host> re-applied by <actor>`, with `; failed`
or the reason appended when it did not reach revision 2. The agent's error text goes to the hub's log, not
the event. A tunnel re-applied by an agent that reported no revision writes
`tunnel on <host> re-applied by <actor>; agent not updated, token still on its command line`.

**What it costs.** A Redis database blocks its clients for the length of the `SAVE`, then is unavailable
from the moment its container stops until the new one accepts connections: seconds on a small data set, and
on a large one as long as writing the snapshot and loading it again take. Its clients are disconnected and
must reconnect. What is kept: everything written before the `SAVE` answered, whatever happens next, because
the snapshot is on the volume before the stop. Writes made in the seconds between the `SAVE` and the stop
are kept when Redis finishes its own shutdown save inside Docker's stop timeout, and lost when it is killed
first; the new compose file sets `stop_grace_period: 5m` for every later stop, and the page says that a
database should be re-applied when it is quiet. A tunnel's hostnames are unreachable from outside while the
connector is down, a few seconds; requests in flight through it fail.

**Who runs it.** The owner, as the platform operator, after the release is installed and the agents are
updated (`machinator fleet update`), at a time they choose for each stack. The README's install section
carries the step. Until a row is done its secret is still in the process list, and the page says so at the
top with the count.

Rejected: a migration or a start-up sweep that re-applies everything. It would restart every customer's
Redis at the moment the hub is upgraded, with nobody choosing it. Rejected: an API route and a tool. The
platform operator's pages have no API mirror today (`dashboard` spec, "Account and platform pages"), a tool
would move the count the other three lines assert, and an agent holding a token should not be the one to
restart every organization's databases. Rejected: detecting the old command line from the process list
instead of a column: the list is the top processes only, and an idle Redis is not in it.

## Data model

Migration `035_stack_revision.sql`, each statement guarded:

- `databases.stack_revision INTEGER NOT NULL DEFAULT 1`.
- `hosts.tunnel_stack_revision INTEGER NOT NULL DEFAULT 1`, read only where `hosts.tunnel_id` is set.

Additive; the previous release ignores both and serves on the migrated schema. No secret is stored by this
change that was not stored before: an env-file holds what `.env` already holds on the same host, for the
length of one command.

## Surface

| Surface | What |
|---|---|
| Dashboard | `GET /admin/stacks` and its two `POST` forms, for the platform operator alone: the first forms under `/admin` |
| API, MCP | nothing; the count stays 146 |
| CLI | `var set` and `var import` refuse a build-time name `docker` reads; no new flag |
| `deploy/install.sh` | `--env-file PATH` for `agent` |
| Wire | `CommandResult.stack_revision`, omitted when zero; the command kind `save_database`, carrying a `BackupSpec` |

Row-level security: the page reads across organizations through `Store.Across()` methods named
`…AcrossOrganizations`, and each re-apply acts inside the stack's own organization. Both writes need the
platform operator's session and write an `action` event naming them.

## Failure modes

- **The image has no `docker-entrypoint.sh` on its path, or no `sh`.** The container exits at once and the
  bring-up fails as any does, before anything is marked. Task 2.3 runs the image the model names; a new Redis
  version added to the model later runs the same test.
- **Redis refuses the save.** A background save is already running, or the disk is full: the reply is an
  error, nothing is recreated, the row stays at 1 and the event says the save failed. Pressing again retries.
- **The save takes long.** `save_database` is given the agent's and the hub's deploy timeout, as a backup
  is, not the 25 seconds an ordinary command gets; past it the re-apply stops as for any failed save.
- **The env-file is left behind.** The directory is removed in a `defer`; an agent killed mid-command leaves
  a 0600 file in a 0700 directory under its temporary directory, which the next start of the agent clears.
- **A password holds a character the Redis configuration cannot quote.** The builder refuses it before
  anything is sent. Passwords machinator generates are hex.
- **A re-apply fails half way.** Compose has stopped the old container and could not start the new one. The
  row stays at revision 1, the database shows as failed as any failed bring-up does, and pressing again
  retries. The snapshot the `SAVE` wrote is on the volume.
- **The hub restarts while a re-apply is in flight.** The in-flight set is memory and is empty again; the
  command already sent runs to its end on the host, its result is dropped, and the row is still at 1. For a
  database that came up this is a second, needless restart on the next press, and nothing worse.
- **A build variable `docker` reads is missed by the list.** It reaches `docker`'s environment, as every
  variable does today. The list is extended; the clean base is what keeps the rest out.
- **An agent is downgraded.** It builds the old backup, git and build command lines again, for the length of
  each command. A running tunnel and a running database are not touched by a downgrade and keep their
  revision; a tunnel attached again through that agent is written back to 1.
- **Rollback of the hub to the previous release.** It generates the old Redis compose file for new databases
  and ignores both columns, and a database it creates takes the column's default, 1, which is right. Stacks
  already re-applied keep running as they are; the old release never rewrites a compose file.
- **`git` asks for something the helper does not know.** `GIT_TERMINAL_PROMPT=0` makes it fail at once with
  git's own message instead of waiting on a prompt nobody sees.

## Testing

- **The one test over every builder** (task 1.1): a table that names every function in the agent and the
  hub that returns or assembles an argv, calls each with a spec whose every secret field is a distinct
  sentinel, and fails if any element of any argv, or any generated compose file's `command:`, contains one.
  It fails for a builder it does not list, by comparing its table with the functions a source scan finds.
- `internal/backup`: each engine's commands against the recording runner; the env-file's content, mode and
  removal; and, against the fixture's Docker, a real backup and verification per engine.
- `internal/hub`: the Redis compose text, and the stack it describes brought up against the fixture's Docker.
- `internal/deploy`: a clone from a local `httptest` git server that demands the token; a build that reads
  the argument; the refused names; the child's environment, exactly.
- `internal/tunnel`: the `docker run` argv and the env-file, and the pinned `cloudflared` image run with a
  made-up token and with none, to show the variable is read.
- `internal/hub/cloud`: the cloud-config, parsed as YAML.
- `internal/hub` and `internal/hub/web`: the re-apply, its events and the page per role.
- `deploy/install_test.sh` for `--env-file`, run by hand on the OrbStack machine it needs and reported.
- A browser drive of the page (task 6.3).
