## MODIFIED Requirements

### Requirement: Each environment's run mode, install method, data location and secrets are as recorded

The hub, each host, and each host running the agent image SHALL run, install, hold data and hold secrets
exactly as recorded here:

| | hub | each host | each host, agent image |
| --- | --- | --- | --- |
| Runs | `machinator hub`, as the `ghcr.io/blagojsk/machinator` image, under Docker Compose, or as systemd unit `machinator-hub` (`deploy/machinator-hub.service`) — either way, behind the reverse proxy that owns TLS | `machinator agent` as systemd unit `machinator-agent` (`deploy/machinator-agent.service`) | `machinator agent` as the `machinator-agent` image (`Dockerfile.agent`), for container-first hosts and hosts another tool already manages |
| Install | `deploy/install.sh hub`, by hand from `deploy/compose.yml` and `deploy/compose.env.example`, or the systemd unit from `dist/machinator-linux-<arch>` (`make linux`) or a goreleaser release | `deploy/install.sh agent`, or by hand from `dist/machinator-linux-<arch>` (`make linux`) | `docker run` with `--pid=host`, the host mounted read-only at `/host`, the Docker socket, and `/run/systemd`; the command is in the README |
| Data | PostgreSQL 19, one database, reachable from the hub; backups are the database's | none | none |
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
