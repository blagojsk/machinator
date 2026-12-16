# secrets-off-argv Specification

## Purpose
Secrets off the command line keeps a secret out of every argument machinator builds, on the hub's and the agent's
side alike: a database's password, a tunnel's token, a git source's token, a registry's password and a build-time
variable's value reach the tool that needs them through an environment, an env-file, a configuration file or
standard input, where `ps` and `/proc/<pid>/cmdline` do not show them. This capability defines the rule, how each
tool is handed its secret, the names a build refuses, and how a stack that was started the old way is found and
started again.

## Requirements

### Requirement: No command machinator builds carries a secret as an argument

No command line the hub or the agent builds SHALL hold a secret as an argument or as part of one, and no
`command:` of a compose file the hub generates SHALL either. A secret here is a database's password, a
tunnel's connector token, a git source's token, a registry's password, a storage target's secret access key,
a host's token, the hub's GitHub token and the value of a build-time variable. A secret SHALL reach a tool
through the environment of the process the agent starts, through an env-file, through a configuration file or
through standard input:

| Tool | Secret | How it arrives |
|---|---|---|
| `docker exec` for `pg_dump`, `pg_restore`, `psql`, `pg_isready` | a PostgreSQL password | `--env-file`, as `PGPASSWORD` |
| `docker exec` for `mysqldump`, `mysql` | a MySQL password | `--env-file`, as `MYSQL_PWD` |
| `docker exec` for `mariadb-dump`, `mariadb` | a MariaDB password | `--env-file`, as `MYSQL_PWD` |
| `docker exec` for `redis-cli` | a Redis password | `--env-file`, as `REDISCLI_AUTH`; `redis-cli` is given no `-a` |
| `docker run` for a verification's scratch container | the same passwords | `--env-file` |
| `redis-server`, managed or scratch | its password | a configuration file holding `requirepass`, written inside the container by a fixed start script from a variable of the container's environment |
| `docker run` for `cloudflared` | the connector token | `--env-file`, as `TUNNEL_TOKEN`; `cloudflared` is given no `--token` |
| `git clone`, `git fetch`, `git remote set-url` | a GitHub App installation token | `GIT_ASKPASS` and the child's environment; the URL names the user and no token |
| `pack build` | the value of a build-time variable | `--env-file` |
| `docker build` | the value of a build-time variable | the environment of `docker`, named by `--build-arg NAME` |
| `docker login` | a registry's password | standard input |
| the installer on a provisioned server's first boot | the host's token, the hub's GitHub token | a file of mode 0600 named by `--env-file` |
| `curl` and `wget` run by `deploy/install.sh` | the GitHub token | `curl -K -` on standard input; `wget --config` naming a file of mode 0600 |

An env-file the agent writes SHALL be of mode 0600, inside a directory only the agent's user can enter, and
SHALL be removed when the command it was written for returns, whether it succeeded or failed. The start
script of a Redis container SHALL be a constant holding no value, SHALL hand over to the image's own
entrypoint so that `redis-server` runs as the user the image runs it as, and SHALL NOT depend on that user's
uid. A value that cannot be written to an env-file or a Redis configuration file without changing it (one
holding a newline, a `"` or a backslash) SHALL be refused before anything is written or sent.

Because `docker build` takes a build-time variable from its own environment, the agent SHALL start it with an
environment of a fixed short list of the agent's own variables and the build's variables and nothing else, and
SHALL refuse, by name and before `docker` is started, a build-time variable `docker` reads for itself: the
names of that list, the prefixes `DOCKER_`, `BUILDKIT_`, `BUILDX_`, `COMPOSE_`, `LD_`, `SSL_`, `XDG_` and
`GIT_`, the shell's and the runtime's own (`GODEBUG`, `HOME`, `PATH`, `TMPDIR`, `USER`, `SHELL`, `ENV`,
`BASH_ENV`, `IFS`, `NO_COLOR`), and the proxy names when the agent reaches Docker over anything but a unix
socket. The hub SHALL refuse the names of that rule that do not depend on the agent, which is all but the
proxy names, on every write that can mark a variable build-time: setting one and importing many, through the
API, the MCP tools and the CLI's `var set` and `var import` alike.
`deploy/install.sh` SHALL refuse a GitHub token when the only downloader is a `wget` that cannot read a
configuration file.

The rule SHALL NOT extend to a command line a person types (`install.sh agent --token`, `machinator …
--token`), each of which has a variable or `-` beside the flag, nor to the arguments of an application task,
which are what its author wrote.

#### Scenario: A database's password is on no command line during a backup
- **WHEN** a managed PostgreSQL, MySQL, MariaDB or Redis database is backed up, restored or verified
- **THEN** no command the agent runs holds the database's password in any argument
- **AND** the env-file each command was given is gone when the command has returned

#### Scenario: A managed Redis database starts without its password among its arguments
- **WHEN** a managed Redis database is created
- **THEN** the `command:` of its compose file holds no password and no reference compose would replace with
  one, and no process of the container has the password among its arguments
- **AND** the server starts as the user the image runs it as, refuses a client with no password and accepts
  one with it

#### Scenario: A tunnel's token is on no command line
- **WHEN** a Cloudflare tunnel is attached to a host
- **THEN** the `docker run` the agent builds holds `--env-file` and no `--token`, and the token is in no
  argument

#### Scenario: A clone from a GitHub App source keeps the token out of the URL
- **WHEN** an application whose git source is a GitHub App is deployed
- **THEN** every `git` command's arguments name `x-access-token@github.com` and no token
- **AND** the checkout's `.git/config` holds no token at any point during the deploy or after it

#### Scenario: A build-time variable's value is not an argument
- **WHEN** an application with a secret build-time variable is built
- **THEN** the build's arguments hold at most the variable's name and never its value, and the build reads
  the value

#### Scenario: A build-time variable cannot steer the agent's Docker
- **WHEN** an application has a build-time variable named `DOCKER_HOST`, `DOCKER_CONFIG` or `PATH`
- **THEN** the deploy fails before `docker` is started, naming the variable and not its value
- **AND** marking a variable of such a name build-time is refused at the hub

#### Scenario: A build sees none of the agent's own environment
- **WHEN** the agent's environment holds `MACHINATOR_AGENT_TOKEN` and an application is built
- **THEN** the environment `docker build` is started with does not hold it

#### Scenario: The installer's downloads keep the GitHub token off their command lines
- **WHEN** `deploy/install.sh` installs from a private repository with a GitHub token
- **THEN** no `curl` or `wget` it runs has the token among its arguments

#### Scenario: A provisioned server's cloud-init has no token on a command line
- **WHEN** the hub builds the cloud-init of a server it provisions
- **THEN** its `runcmd` holds neither the host's token nor the GitHub token
- **AND** both are in a `write_files` entry of mode 0600 that the `runcmd` removes after the installer ran

#### Scenario: A new command builder is covered without being remembered
- **WHEN** a function that builds a command is added and the test that lists the builders is not told
- **THEN** that test fails and names the function

### Requirement: A stack started with a secret on its command line is re-applied by the platform operator

A managed Redis database and a Cloudflare tunnel SHALL each record a stack revision: 1 when it was started
with a secret on its command line, 2 when it was started or re-applied under the requirement above. A
tunnel's revision SHALL be what the agent that ran its connector reported in the command's result, and 1
when it reported none, so that a tunnel run by an agent older than this capability is never recorded as 2.
Nothing SHALL re-apply a stack on its own, at upgrade or later.

The dashboard SHALL give the platform operator, and nobody else, a page listing every managed Redis database
and every Cloudflare tunnel at revision 1 across organizations, with the organization, the host, the host's
agent version and whether the host is online, and the number of them at the top. Each row SHALL have one
action that re-applies that one stack, offered only while the host is online and no re-apply of that stack
is in flight. Re-applying a database SHALL first have Redis write its snapshot and answer that it did, and
SHALL recreate nothing when that fails or the host's agent does not know how; it SHALL then recreate the
container from a compose file without the password, on the same volume, so that everything written before
the snapshot is kept whether or not Redis is given time to save again as it stops. Re-applying a tunnel
SHALL run its connector again. A stack that came up under the requirement above SHALL be
at revision 2 and leave the list; one that failed, and a tunnel whose agent reported no revision, SHALL stay
at revision 1, and the page SHALL say that a tunnel's host needs its agent updated first. Each attempt SHALL
write an `action` event in the stack's own organization naming the platform operator and the outcome. Anyone
else asking for the page or either action SHALL be answered 404, as for the platform operator's other pages.

#### Scenario: The platform operator re-applies a Redis database
- **WHEN** the platform operator re-applies a Redis database at revision 1 that holds a key
- **THEN** Redis saves, its container is recreated, `redis-server`'s command line holds no password, and the
  key is still there, also when the old container was killed and not stopped
- **AND** the database is at revision 2 and off the list, and an `action` event in its organization names the
  operator

#### Scenario: Nothing is re-applied by installing the release
- **WHEN** the hub starts on this release with Redis databases and tunnels at revision 1
- **THEN** no command is sent to any host on their account

#### Scenario: A tunnel run by an old agent stays on the list
- **WHEN** a Cloudflare tunnel is attached, or re-applied, through an agent that reports no stack revision
- **THEN** the tunnel is at revision 1 and listed, and the event of a re-apply says the agent is older

#### Scenario: A database on a host with an old agent is not restarted
- **WHEN** the platform operator re-applies a Redis database whose host's agent does not know the save
  command
- **THEN** no container is stopped or recreated, the database stays at revision 1, and the event says the
  agent is older

#### Scenario: A host that is offline cannot be re-applied
- **WHEN** the host of a stack at revision 1 is offline
- **THEN** the row offers no action, and posting the action anyway sends nothing and changes nothing

#### Scenario: An organization's owner does not see the page
- **WHEN** an owner who is not the platform operator asks for the page or posts either action
- **THEN** the answer is 404 and nothing is re-applied
