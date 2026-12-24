## MODIFIED Requirements

### Requirement: MACHINATOR_VERSION selects the Compose image tag, and is read by docker compose, not the binary

`MACHINATOR_VERSION` SHALL NOT be a hub or agent setting: `docker compose`, not the binary, SHALL read it to
pick the image tag in `deploy/compose.yml`. Its default SHALL be `latest`. `make compose-local` SHALL set it to
`local`, and SHALL set `POSTGRES_PASSWORD=local` and `POSTGRES_HUB_PASSWORD=local` for its own database, since the
example env file carries no password on purpose.

#### Scenario: An unset MACHINATOR_VERSION selects latest
- **WHEN** `MACHINATOR_VERSION` is unset
- **THEN** `docker compose` selects the `latest` image tag

#### Scenario: compose-local pins a local version and password
- **WHEN** `make compose-local` runs
- **THEN** `MACHINATOR_VERSION` is set to `local`
- **AND** `POSTGRES_PASSWORD` and `POSTGRES_HUB_PASSWORD` are set to `local` for its own database

### Requirement: Each environment's run mode, install method, data location and secrets are as recorded

The hub, each host, and each host running the agent image SHALL run, install, hold data and hold secrets
exactly as recorded here:

| | hub | each host | each host, agent image |
| --- | --- | --- | --- |
| Runs | `machinator hub`, as the `ghcr.io/blagojsk/machinator` image, under Docker Compose, or as systemd unit `machinator-hub` (`deploy/machinator-hub.service`) — either way, behind the reverse proxy that owns TLS | `machinator agent` as systemd unit `machinator-agent` (`deploy/machinator-agent.service`) | `machinator agent` as the `machinator-agent` image (`Dockerfile.agent`), for container-first hosts and hosts another tool already manages |
| Install | `deploy/install.sh hub`, by hand from `deploy/compose.yml` and `deploy/compose.env.example`, or the systemd unit from `dist/machinator-linux-<arch>` (`make linux`) or a goreleaser release | `deploy/install.sh agent`, or by hand from `dist/machinator-linux-<arch>` (`make linux`) | `docker run` with `--pid=host`, the host mounted read-only at `/host`, the Docker socket, and `/run/systemd`; the command is in the README |
| Data | PostgreSQL 18, one database, reachable from the hub; backups are the database's | none | none |
| Secrets | `POSTGRES_PASSWORD`, `POSTGRES_HUB_PASSWORD` and `MACHINATOR_HUB_WEBHOOK` in `/opt/machinator/.env` under Compose, or `MACHINATOR_DATABASE_URL` and `MACHINATOR_HUB_WEBHOOK` in `/etc/machinator/hub.env` under the systemd unit — neither carries a dashboard password; that is now `mach admin add` / `mach user add` against the database | `MACHINATOR_AGENT_TOKEN` in `/etc/machinator/agent.env` | the same variables, passed as `docker run -e` |

#### Scenario: Neither hub secrets file carries a dashboard password
- **WHEN** the hub is installed under Docker Compose or as the systemd unit
- **THEN** its secrets file carries `POSTGRES_PASSWORD` or `MACHINATOR_DATABASE_URL`, and `MACHINATOR_HUB_WEBHOOK`
- **AND** neither carries a dashboard password, since dashboard access is created with `mach admin add` or
  `mach user add` against the database

#### Scenario: The agent image passes its secrets as docker run -e
- **WHEN** a host runs the agent image instead of the `machinator-agent` systemd unit
- **THEN** `MACHINATOR_AGENT_TOKEN` and the other agent variables are passed as `docker run -e` rather than read
  from `/etc/machinator/agent.env`

## ADDED Requirements

### Requirement: The Compose install connects the hub as an ordinary role that owns its database

`deploy/compose.yml`, and the copy of it `install.sh` writes, SHALL connect the hub as `machinator_hub`, never as
`POSTGRES_USER`, and SHALL NOT set `MACHINATOR_HUB_ALLOW_BYPASSRLS`. A one-shot `db-role` service, which the hub
SHALL wait for to complete successfully, SHALL on every `up` leave `machinator_hub` able to log in, neither a
superuser nor `BYPASSRLS`, the owner of the database, and the owner of every table, sequence, view, routine and type
of schema `public` that `POSTGRES_USER` owned; a run that finds all of it so SHALL change nothing. `POSTGRES_USER`
SHALL stay the image's superuser, the role the backup dumps as.

The role's password SHALL be `POSTGRES_HUB_PASSWORD`, required by the compose file and set only when it does not
already work. `db-role` SHALL fail, saying so, on one with a character outside letters, digits and `. _ ~ -`, which
the hub's connection URL would misread. No password SHALL be a command argument or appear in a log. `install.sh hub`
SHALL generate it where the `.env` lacks it and keep every value already there.

#### Scenario: An empty volume

- **WHEN** the stack is brought up on an empty volume
- **THEN** the hub starts and its database sessions are those of `machinator_hub`

#### Scenario: A volume whose tables the superuser owns

- **WHEN** the stack is brought up on a volume where `POSTGRES_USER` owns the hub's tables, from an earlier compose
  file or a restore
- **THEN** `machinator_hub` owns them, no row is lost and the hub starts

#### Scenario: A second up

- **WHEN** `docker compose up -d` runs again with nothing changed
- **THEN** no role, owner or running container changes

#### Scenario: An .env without the hub's password

- **WHEN** `POSTGRES_HUB_PASSWORD` is unset
- **THEN** `docker compose` refuses, naming it

#### Scenario: A hub password the URL would misread

- **WHEN** `POSTGRES_HUB_PASSWORD` holds an `@` or a `/`
- **THEN** `db-role` fails naming the variable and the characters allowed, and the hub does not start
