# Configuration

## Purpose

This capability records how machinator is configured: there are no profiles, every setting is a flag with an
identically-meaning environment variable, and this file is the authority on every flag, environment variable,
default and install environment for the hub, the agent, `machinator cleanup` and the management subcommands.

## Requirements

### Requirement: No profiles; every setting is a flag with a same-meaning environment variable, and the flag wins

The system SHALL NOT support configuration profiles. Every setting SHALL be exposed as both a flag and an
environment variable of the same meaning; where both are set for one setting, the flag SHALL win.

#### Scenario: A flag overrides its environment variable
- **WHEN** both a flag and its environment variable are set for the same setting
- **THEN** the flag's value is used

### Requirement: The hub and the management subcommands read this set of variables, flags and defaults

`machinator hub` and the management subcommands SHALL read exactly these environment variables and flags, with
these defaults and semantics:

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_DATABASE_URL` | `--database-url` | required | `postgres://user:pass@host:5432/machinator?sslmode=disable`; also read by the management subcommands |
| `MACHINATOR_HUB_LISTEN` | `--listen` | `127.0.0.1:8080` | put a TLS-terminating proxy in front |
| `MACHINATOR_HUB_WEBHOOK` | `--webhook` | unset | the first time it is set, becomes the implicit `default-webhook` channel, in the `default` organization, with a warning-and-up route |
| `MACHINATOR_SMTP_URL` | `--smtp-url` | unset | `smtp://user:pass@host:587?from=alerts@example.com` (or `smtps://`); also carries invitation email, and is read by `machinator user invite` too; without it, an email channel fails every delivery and an invitation is created but not sent |
| `MACHINATOR_HUB_RETENTION` | `--retention` | `48h` | raw samples, disk samples, container samples, check results and events older than this are deleted |
| `MACHINATOR_HUB_RETENTION_5M` | `--retention-5m` | `720h` (30 d) | 5-minute rollups older than this are deleted |
| `MACHINATOR_HUB_RETENTION_1H` | `--retention-1h` | `9600h` (400 d) | hourly rollups older than this are deleted |
| `MACHINATOR_HUB_OFFLINE_AFTER` | `--offline-after` | `60s` | a host silent this long is offline |
| `MACHINATOR_HUB_DISK_THRESHOLD` | `--disk-threshold` | `90` | percent full, on any mount, that raises `disk_high` |
| `MACHINATOR_HUB_SSH_INTERVAL` | `--ssh-interval` | `10s` | how often the hub collects a report from each SSH host |
| `MACHINATOR_HUB_APP_LABELS` | `--app-labels` | empty | comma-separated container label keys that group a host's containers into an existing tool's applications, beyond Docker Compose's own project label |
| `MACHINATOR_HUB_APP_UNITS` | `--app-units` | empty | comma-separated `path.Match` globs of the systemd services listed as applications; empty means none |
| `MACHINATOR_HUB_SECURITY_UPDATES_MAX` | `--security-updates-max` | `168h` | how long security updates may wait, counted from the agent's `security_since`, before `updates_pending`; a value that is not a positive Go duration refuses to start the hub, naming it |
| `MACHINATOR_HUB_REBOOT_MAX` | `--reboot-max` | `168h` | how long a required reboot may wait, counted from the agent's `reboot_required_since`, before `reboot_pending`; same refusal |
| `MACHINATOR_HUB_STREAM_MAX` | `--stream-max` | `30m` | how long one live log or build stream may last before the hub ends it |
| `MACHINATOR_GITHUB_TOKEN` | `--github-token` | unset (placeholder) | needed only for a private repository or to lift GitHub's anonymous rate limit; also read by `machinator hub update` |
| `MACHINATOR_RELEASES_REPO` | `--releases-repo` | `blagojsk/machinator` (placeholder) | owner/repo releases are read from; also read by `machinator hub update` |
| `MACHINATOR_SECRETS_KEY` | `--secrets-key` | unset | base64 of 32 bytes; every variable's value and every application's webhook secret are encrypted under it. Direct mode only; see the `security` spec. Required once the database holds one — the hub refuses to start otherwise — and read by `mach var`, `mach secrets` and `mach app hook` too |
| `MACHINATOR_SECRETS_KEY_FILE` | `--secrets-key-file` | unset | the path of a file holding base64 of 32 bytes: the key itself in direct mode, the key that wraps the hub's data keys in wrapped mode; read once at start; also read by the management commands that take `--secrets-key` |
| `MACHINATOR_SECRETS_KEY_NEXT_FILE` | `--secrets-key-next-file` | unset | a second key file the hub re-wraps its data keys under while the key is being replaced; needs `MACHINATOR_SECRETS_KEY_FILE` and a hub in wrapped mode |
| `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` | `--secrets-rotate-every` | unset | how old the active data key may get before the hub rotates it; unset starts no rotation of its own; needs `MACHINATOR_SECRETS_KEY_FILE` |
| `MACHINATOR_HUB_API_ALLOW` | `--api-allow` | empty | comma-separated CIDRs allowed to reach `/api/*` (except `/api/agent/*`) and `/mcp`; empty means everyone |
| `MACHINATOR_HUB_DASHBOARD_ALLOW` | `--dashboard-allow` | empty | comma-separated CIDRs allowed to reach the dashboard, `/login` included; `/status/*` stays outside it, since a status page is public; empty means everyone |
| `MACHINATOR_HUB_TRUSTED_PROXIES` | `--trusted-proxies` | empty | comma-separated CIDRs of reverse proxies trusted to set `X-Forwarded-For` |
| `MACHINATOR_HUB_PUBLIC_URL` | `--public-url` | unset | the URL a provisioned server's agent reaches this hub at; required to provision, refused with a clear message otherwise; it also switches the OAuth authorization server for MCP clients on, and without it nothing under `/oauth/` or `/.well-known/` is mounted. `PLACEHOLDER` until a deployment's own domain is known |
| `MACHINATOR_HUB_INSTALLER_URL` | `--installer-url` | `https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh` | where cloud-init fetches the installer from |
| `MACHINATOR_GITHUB_TOKEN` | `--github-token` | unset | sent to the installer as `--github-token`, for a private repository |
| `MACHINATOR_HUB_ALLOW_BYPASSRLS` | none | unset | `1` skips the startup refusal of a superuser or `BYPASSRLS` database role; for development only |
| `MACHINATOR_HUB_HOSTED` | `--hosted` | off | `1` runs the paid product: sign-up, plans, host limits, billing and the provider webhook. Read by the management subcommands too, so `host add` refuses where the hub would |
| `MACHINATOR_HUB_PAYMENTS_PROVIDER` | `--payments-provider` | empty | `agentaos`, the only value; empty in the hosted mode means checkout is unavailable and the pages say so |
| `MACHINATOR_HUB_AGENTAOS_KEY` | `--agentaos-key` | empty | the provider's API key; never logged |
| `MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` | `--agentaos-webhook-secret` | empty | signing secret; without it every webhook is refused, and checkout stays disabled even with a key set, since a checkout confirmed by nothing never activates |
| `MACHINATOR_HUB_AGENTAOS_URL` | `--agentaos-url` | the adapter's | base URL, for a test account or a proxy |
| `MACHINATOR_HUB_PUBLIC_URL` | `--public-url` | empty | this hub's own externally reachable base URL, e.g. `https://hub.example.com`; checkout is refused without it, since it is what the provider's webhook callback is built from; it also switches the OAuth authorization server for MCP clients on |
| `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` | `--require-two-factor` | off | `1` requires every person who signs in to the dashboard, the platform operator included, to have a second factor, except a session opened through single sign-on (`MACHINATOR_HUB_OIDC_ISSUER`), where the issuer's sign-in stands in for it; empty and `0` leave it off and any other value makes the hub refuse to start; see the `organizations` spec. API tokens, host tokens and the MCP endpoint are not affected |
| `MACHINATOR_HUB_OIDC_ISSUER` | `--oidc-issuer` | empty | the OpenID Connect issuer URL, exactly as the provider states it; empty leaves single sign-on off |
| `MACHINATOR_HUB_OIDC_CLIENT_ID` | `--oidc-client-id` | empty | the client id registered at the issuer |
| `MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE` | `--oidc-client-secret-file` | unset | a file holding the client secret; read once at start |
| `MACHINATOR_HUB_OIDC_CLIENT_SECRET` | none | unset | the client secret itself, for an install with no file to mount; no flag, so it is on no command line; never logged |
| `MACHINATOR_HUB_OIDC_SUBJECTS` | `--oidc-subjects` | empty | comma-separated `email=subject` pairs: who may sign in through the issuer, and as whom |
| `MACHINATOR_LOG_LEVEL` | `--log-level` | `info` | `debug`, `info`, `warn` or `error`; text logs on stderr |

Both rows for `MACHINATOR_GITHUB_TOKEN` and both rows for `MACHINATOR_HUB_PUBLIC_URL` are as recorded above,
each with its own default and its own meaning for the flag it names.

#### Scenario: The hub refuses to start without a secrets key once one is needed
- **WHEN** the database already holds an encrypted variable or webhook secret
- **AND** neither `MACHINATOR_SECRETS_KEY` nor `MACHINATOR_SECRETS_KEY_FILE` is set
- **THEN** the hub refuses to start

#### Scenario: The first webhook URL becomes the implicit default channel
- **WHEN** `MACHINATOR_HUB_WEBHOOK` is set for the first time
- **THEN** it becomes the implicit `default-webhook` channel, in the `default` organization, with a
  warning-and-up route

#### Scenario: Hosted mode without a webhook secret leaves checkout disabled
- **WHEN** `MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` is empty
- **THEN** every provider webhook is refused
- **AND** checkout stays disabled even if `MACHINATOR_HUB_AGENTAOS_KEY` is set

#### Scenario: A shorter reboot window
- **WHEN** the hub starts with `MACHINATOR_HUB_REBOOT_MAX=72h`
- **THEN** `reboot_pending` is raised three days after the agent first saw the reboot required

#### Scenario: A bad window refuses to start
- **WHEN** `MACHINATOR_HUB_SECURITY_UPDATES_MAX` is `soon`
- **THEN** the hub refuses to start and the message names `soon`

#### Scenario: An invitation without an SMTP server is created and not sent
- **WHEN** `MACHINATOR_SMTP_URL` is unset and an invitation is created
- **THEN** the invitation is created and its one-time link is returned
- **AND** no email is sent

### Requirement: The agent reads this set of variables, flags and defaults

`machinator agent` SHALL read exactly these environment variables and flags, with these defaults and semantics:

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_HUB_URL` | `--hub` | required | e.g. `https://hub.example.com` |
| `MACHINATOR_AGENT_TOKEN` | `--token` | required | printed once by `machinator host add` |
| `MACHINATOR_AGENT_INTERVAL` | `--interval` | `10s` | report period |
| `MACHINATOR_AGENT_DOCKER` | `--docker` | `/var/run/docker.sock` | empty disables the Docker collector |
| `MACHINATOR_AGENT_PROC_ROOT` | `--proc-root` | `/proc` | procfs root, also read for the boot time (`btime` in `stat`); the agent image's `docker run` command sets it to `/host/proc` |
| `MACHINATOR_AGENT_ETC_ROOT` | `--etc-root` | `/etc` | root for `os-release`; the agent image's `docker run` command sets it to `/host/etc` |
| `MACHINATOR_AGENT_ROOT` | `--root` | `/` | filesystem root, for disk usage; the agent image's `docker run` command sets it to `/host` |
| `MACHINATOR_AGENT_DEPLOY_ROOT` | `--deploy-root` | `/var/lib/machinator/apps` | one directory per application id, holding its checkout and its `.env`; the systemd unit's `StateDirectory` makes it writable under `ProtectSystem=strict` |
| `MACHINATOR_AGENT_BACKUP_ROOT` | `--backup-root` | `/var/lib/machinator/backups` | where a database dump is spooled on its way to and from the object store; beside the deploy root rather than in `/tmp`, which is often a tmpfs |
| `MACHINATOR_AGENT_STATE_DIR` | `--state-dir` | `/var/lib/machinator` | where the agent keeps `os-updates.json`; the systemd unit's `StateDirectory` makes it writable under `ProtectSystem=strict`; if it cannot be written the agent logs a warning and keeps the times in memory |
| `MACHINATOR_AGENT_RUN_ROOT` | `--run-root` | `/run` | root for `reboot-required` and `reboot-required.pkgs` (`/var/run` is a symlink to `/run` on Ubuntu) |
| `MACHINATOR_AGENT_APT_CHECK` | `--apt-check` | `/usr/lib/update-notifier/apt-check` | path of Ubuntu's `apt-check`; a host without it reports no `os_updates`; the agent image carries none and reports no `os_updates` |
| `MACHINATOR_LOG_LEVEL` | `--log-level` | `info` | as for the hub |

#### Scenario: The Docker collector is disabled by an empty socket path
- **WHEN** `MACHINATOR_AGENT_DOCKER` is set to empty
- **THEN** the Docker collector is disabled

#### Scenario: The agent image points its roots at the mounted host
- **WHEN** the agent runs as the agent image rather than the systemd unit
- **THEN** its `docker run` command sets `MACHINATOR_AGENT_PROC_ROOT` to `/host/proc`, `MACHINATOR_AGENT_ETC_ROOT`
  to `/host/etc`, and `MACHINATOR_AGENT_ROOT` to `/host`

#### Scenario: The reboot files are read under the run root
- **WHEN** `MACHINATOR_AGENT_RUN_ROOT` is `/srv/run`
- **THEN** the agent reads `/srv/run/reboot-required` and `/srv/run/reboot-required.pkgs`

#### Scenario: The agent image reports no os_updates
- **WHEN** the agent runs as the agent image rather than the systemd unit
- **THEN** its report carries no `os_updates`, since the image has no `apt-check`

### Requirement: machinator cleanup reads this set of variables, flags and defaults

`machinator cleanup`, an operator's terminal against a running hub rather than the database, SHALL read exactly
these environment variables and flags, with these defaults and semantics:

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_HUB_URL` | `--hub` | required | the same variable and meaning as the agent's |
| `MACHINATOR_API_TOKEN` | `--token` | required | an API token; `act` scope for `add`, `remove` and `run` |

#### Scenario: cleanup's add, remove and run need the act scope
- **WHEN** `machinator cleanup` calls `add`, `remove` or `run`
- **THEN** the API token supplied via `MACHINATOR_API_TOKEN` must carry the `act` scope

### Requirement: MACHINATOR_VERSION selects the Compose image tag, and is read by docker compose, not the binary

`MACHINATOR_VERSION` SHALL NOT be a hub or agent setting: `docker compose`, not the binary, SHALL read it to
pick the image tag in `deploy/compose.yml`. Its default SHALL be `latest`. An image is tagged with the version without
its `v`: what `install.sh hub` writes into `.env`, and what `hub update --version` prints inside a container, SHALL be
that tag, whichever way the version was given. `make compose-local` SHALL set it to `local`, and SHALL set
`POSTGRES_PASSWORD=local` and `POSTGRES_HUB_PASSWORD=local` for its own database, since the example env file carries no
password on purpose.

#### Scenario: An unset MACHINATOR_VERSION selects latest
- **WHEN** `MACHINATOR_VERSION` is unset
- **THEN** `docker compose` selects the `latest` image tag

#### Scenario: The installer names the release's image
- **WHEN** `install.sh hub` installs the release `v1.2.3`, given with `--version` or read as the latest release
- **THEN** the `.env` holds `MACHINATOR_VERSION=1.2.3`

#### Scenario: compose-local pins a local version and password
- **WHEN** `make compose-local` runs
- **THEN** `MACHINATOR_VERSION` is set to `local`
- **AND** `POSTGRES_PASSWORD` and `POSTGRES_HUB_PASSWORD` are set to `local` for its own database

### Requirement: Local development runs against the test fixture's PostgreSQL, never a real database

Locally, development SHALL run against the test fixture's PostgreSQL — the tests start it, and
`docker rm -f machinator-test-postgres` removes it — with this bootstrap:

```bash
docker exec machinator-test-postgres createdb -U postgres scratch
export MACHINATOR_DATABASE_URL='postgres://postgres:machinator@127.0.0.1:55432/scratch?sslmode=disable'
go run . user add --email you@example.com --role owner   # prints a password once
go run . host add dev                                    # --org: only `default` exists
go run . hub
MACHINATOR_AGENT_TOKEN=<token> go run . agent --hub http://127.0.0.1:8080
```

#### Scenario: A developer provisions a scratch database on the test fixture
- **WHEN** a developer needs a database for local development
- **THEN** they create it on the test fixture's PostgreSQL with
  `docker exec machinator-test-postgres createdb -U postgres scratch`
- **AND** they point `MACHINATOR_DATABASE_URL` at that scratch database, never at a real one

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

### Requirement: Fleet-monitoring variables for the agent and the hub

The agent and the hub SHALL read these variables, each with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_UNITS` | `--units` | empty | comma-separated `path.Match` globs; when set, only matching service units are reported |
| `MACHINATOR_AGENT_TIMERS` | `--timers` | empty | comma-separated `name.timer=maxage` pairs; each listed timer is reported as a unit row |
| `MACHINATOR_AGENT_MONITOR_ONLY` | `--monitor-only` | `false` | the agent refuses every command kind but the four log kinds |
| `MACHINATOR_HUB_RESTART_QUIET` | `--restart-quiet` | `1h` | how long a unit or container must go without a restart before its restart alert resolves |

An invalid glob, an invalid `maxage`, or a timer name that does not end in `.timer` SHALL refuse to start the agent,
naming the value.

In `MACHINATOR_AGENT_UNITS` and `MACHINATOR_HUB_APP_UNITS`, a unit whose name systemd prints with an escaped byte SHALL
match when its name is given as printed, as in `dev-a\x2db.service`, and with the backslash doubled.

#### Scenario: A unit name with an escaped byte
- **WHEN** the agent starts with `MACHINATOR_AGENT_UNITS=dev-a\x2db.service`
- **THEN** it reports the unit `dev-a\x2db.service`

#### Scenario: A bad timer entry
- **WHEN** the agent starts with `MACHINATOR_AGENT_TIMERS=shop-backup=26h`
- **THEN** it exits with a usage error naming `shop-backup`

### Requirement: A hub variable requires a second factor of every person

The hub SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` | `--require-two-factor` | off | `1` requires every person who signs in to the dashboard, the platform operator included, to have a second factor, except a session opened through single sign-on (`MACHINATOR_HUB_OIDC_ISSUER`), where the issuer's sign-in stands in for it; see the `organizations` spec. API tokens, host tokens and the MCP endpoint are not affected |

The variable SHALL turn it on with `1`; unset, empty and `0` leave it off, and any other value (`true`, `yes`, ` 1`)
SHALL make the hub refuse to start with an error that names the variable and the accepted values, so a requirement an
operator meant to set cannot silently stay off.

The hub SHALL refuse to start in either of these cases, naming the variable:

| Case | Message |
|---|---|
| the requirement is on and `MACHINATOR_SECRETS_KEY` is unset | `hub: refusing to start: --require-two-factor needs MACHINATOR_SECRETS_KEY` |
| a `users` row holds a `totp_secret_ciphertext` and `MACHINATOR_SECRETS_KEY` is unset | `hub: refusing to start: the database holds a second factor and MACHINATOR_SECRETS_KEY is unset` |

A hub with the requirement off, no stored second factor and no key SHALL start normally.

#### Scenario: Only `1` turns the requirement on
- **WHEN** the hub starts with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=0` or with it empty
- **THEN** the requirement is off

#### Scenario: Any other value is refused
- **WHEN** the hub starts with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=true`
- **THEN** it exits with `hub: refusing to start`, naming `MACHINATOR_HUB_REQUIRE_TWO_FACTOR`
  and that `1`, `0` or empty are accepted

#### Scenario: The flag wins over the variable
- **WHEN** the hub starts with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=1` and `--require-two-factor=false`
- **THEN** the requirement is off

#### Scenario: The requirement without a key
- **WHEN** the hub starts with `--require-two-factor` and no `MACHINATOR_SECRETS_KEY`
- **THEN** it exits with `hub: refusing to start: --require-two-factor needs MACHINATOR_SECRETS_KEY`

#### Scenario: A stored second factor without a key
- **WHEN** a user has enrolled and the hub starts with no `MACHINATOR_SECRETS_KEY`
- **THEN** it exits with
  `hub: refusing to start: the database holds a second factor and MACHINATOR_SECRETS_KEY is unset`

### Requirement: Certificate variables for the agent and the hub

The agent and the hub SHALL read these variables, each with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_CERTS` | `--certs` | empty | comma-separated `name[@host:port]` entries; each is looked up hourly, a failed one every five minutes |
| `MACHINATOR_HUB_CERT_WARN` | `--cert-warn` | `336h` | how long before `not_after` a certificate raises `cert_expiring` |

An entry whose name is not a DNS name with a dot (an IP address is not one), whose address does not parse as
`host:port` with a numeric port, or whose name another entry already lists SHALL refuse to start the agent,
naming the entry.

#### Scenario: A bad entry
- **WHEN** the agent starts with `MACHINATOR_AGENT_CERTS=shop.example.com@127.0.0.1`
- **THEN** it exits with a usage error naming `shop.example.com@127.0.0.1`

### Requirement: The hub backup commands read this set of variables, flags and defaults

`machinator hub backup`, `machinator hub restore` and `machinator hub restore-drill` SHALL read exactly these
environment variables and flags, with these defaults and semantics, and SHALL read neither
`MACHINATOR_DATABASE_URL` nor `MACHINATOR_SECRETS_KEY`. `machinator hub` itself SHALL read none of them.

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_HUB_BACKUP_SOURCE` | `--source` | required | `compose` (the database is the `db` service of the hub's compose file) or `local` (PostgreSQL runs on this host); any other value is refused |
| `MACHINATOR_HUB_BACKUP_COMPOSE_FILE` | `--compose-file` | `/opt/machinator/compose.yml` | `compose` only; an absolute path |
| `MACHINATOR_HUB_BACKUP_DATABASE` | `--database` | `machinator` | the hub's database; `^[a-z_][a-z0-9_]{0,62}$`, and never `machinator_drill` |
| `MACHINATOR_HUB_BACKUP_DATABASE_USER` | `--database-user` | `machinator` | `compose` only: the role `pg_dump` connects as inside the `db` container, which must be one row-level security does not bind; same pattern |
| `MACHINATOR_HUB_BACKUP_S3_ENDPOINT` | `--s3-endpoint` | required | the object store's URL, `http` or `https` |
| `MACHINATOR_HUB_BACKUP_S3_REGION` | `--s3-region` | `us-east-1` | the region requests are signed for |
| `MACHINATOR_HUB_BACKUP_S3_BUCKET` | `--s3-bucket` | required | |
| `MACHINATOR_HUB_BACKUP_S3_PATH_STYLE` | `--s3-path-style` | off | `1` addresses the bucket in the path; empty and `0` leave it off; any other value is refused |
| `MACHINATOR_HUB_BACKUP_S3_ACCESS_KEY_ID` | none | required | environment only, so it is on no command line |
| `MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY` | none | required | environment only; never logged or printed |
| `MACHINATOR_HUB_BACKUP_PREFIX` | `--prefix` | `machinator-hub/` | non-empty, ending in `/`, not starting with `/` and holding no `..`, which the object store client refuses in a key; the only prefix the commands list, read, write or delete under |
| `MACHINATOR_HUB_BACKUP_KEY_FILE` | `--key-file` | `/etc/machinator/hub-backup.key` | the passphrase file; refused when missing, empty, or readable or writable by group or others |
| `MACHINATOR_HUB_BACKUP_FILES` | `--files` | empty | comma-separated absolute paths uploaded beside each dump, the hub's secrets file first among them |
| `MACHINATOR_HUB_BACKUP_KEEP` | `--keep` | `744h` (31 d) | objects whose stamp is older are pruned; a Go duration, refused below `24h` |
| `MACHINATOR_HUB_BACKUP_DIR` | `--dir` | `/var/lib/machinator/hub-backup` | where the encrypted dump is spooled; created `0700` |
| `MACHINATOR_HUB_BACKUP_MAX_AGE` | `--max-age` | `48h` | `restore-drill` only: the newest dump may be this old |

A flag SHALL win over its variable. A required setting that is unset, and a value that is refused, SHALL exit
non-zero before any program runs or any request is sent, with a message that names the variable and never a
credential's value.

#### Scenario: A missing credential is named, not printed

- **WHEN** `machinator hub backup` runs with `MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY` unset
- **THEN** it exits non-zero with `hub backup: MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY is not set`
- **AND** it runs no program and sends no request

#### Scenario: The credentials have no flag

- **WHEN** `machinator hub backup --s3-secret-access-key x` runs
- **THEN** it exits non-zero as for any unknown flag

#### Scenario: The hub does not read the backup settings

- **WHEN** `machinator hub` starts with every `MACHINATOR_HUB_BACKUP_*` variable set
- **THEN** it starts as it would without them and runs no backup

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

### Requirement: The agent reads the units it may act on from MACHINATOR_AGENT_ACT_UNITS

The agent SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_ACT_UNITS` | `--act-units` | empty | comma-separated exact unit names a monitor-only agent may start, stop and restart |

A name that is a glob, does not end in `.service` or that `model.ValidName` refuses, or the variable set without
`MACHINATOR_AGENT_MONITOR_ONLY=true`, SHALL refuse to start the agent, naming the value. `deploy/agent.env.example`
SHALL carry the variable, commented out.

#### Scenario: A glob in the list
- **WHEN** the agent starts with `MACHINATOR_AGENT_ACT_UNITS=shop*.service`
- **THEN** it exits with a usage error naming `shop*.service`

### Requirement: The agent reads whether its Docker socket must be the read-only proxy

The agent SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_DOCKER_READ_ONLY` | `--docker-read-only` | `false` | the socket `MACHINATOR_AGENT_DOCKER` names is used only when it answers as `machinator docker-proxy` |

Set to `true` without `MACHINATOR_AGENT_MONITOR_ONLY=true`, it SHALL refuse to start the agent, naming the variable.
When it is `true`, the agent SHALL count Docker as available only when `GET /_ping` on that socket answers `200` with
the header `Machinator-Docker-Proxy: read-only`. The rule SHALL be kept inside `collect.Docker`, in the one function
every request passes through, and not by its callers: before any request other than the ping it SHALL have seen that
header on a ping of the socket, pinging first when it has not, and a ping without the header SHALL clear what it had
seen. While the header is missing, the agent SHALL send that socket no request but the ping, whichever method of the
collector is called, the two log kinds among them, SHALL report `docker` as `false` and no container, SHALL answer
`container_logs` and `stream_container_logs` with a result whose error is `docker not available`, as a host with no
Docker does, and SHALL log one warning naming the socket each time the state changes. So an agent pointed at Docker's
own socket by mistake reads nothing from it. `deploy/agent.env.example` SHALL carry the variable, commented out.

#### Scenario: The agent is pointed at Docker's own socket
- **WHEN** an agent with `MACHINATOR_AGENT_DOCKER_READ_ONLY=true` has `MACHINATOR_AGENT_DOCKER=/var/run/docker.sock`,
  whose ping answers `200` without the header
- **THEN** the agent sends that socket nothing but the ping, and its report carries `docker` `false` and no container

#### Scenario: The agent reads through the proxy
- **WHEN** the same agent has `MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock` and the proxy is running
- **THEN** its report carries the host's containers, their samples and their health

#### Scenario: The switch without monitor-only
- **WHEN** the agent starts with `MACHINATOR_AGENT_DOCKER_READ_ONLY=true` and `MACHINATOR_AGENT_MONITOR_ONLY` unset
- **THEN** it exits with a usage error naming `MACHINATOR_AGENT_DOCKER_READ_ONLY`

### Requirement: The Docker proxy reads where Docker's socket is

`machinator docker-proxy` SHALL read this variable, with the flag of the same meaning, and no other configuration:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_DOCKER_PROXY_UPSTREAM` | `--upstream` | `/var/run/docker.sock` | the Unix socket of the Docker daemon the proxy forwards to |

A value that is not an absolute path SHALL be a usage error naming it. The units `install.sh agent --docker-proxy`
writes SHALL set neither, so the default holds.

#### Scenario: A relative path
- **WHEN** `machinator docker-proxy --upstream docker.sock` is run
- **THEN** it exits with a usage error naming `docker.sock`

### Requirement: Hub variables name one OpenID Connect provider

When no `MACHINATOR_HUB_OIDC_*` variable and no `--oidc-*` flag is set, single sign-on is off and none of the
refusals below applies. When any is set, `machinator hub` SHALL refuse to start, before it opens the store and with
a message that begins `hub: refusing to start` and names the variable, when:

1. some of the issuer, the client id and the client secret are set and others are not, or subjects are set with no
   issuer;
2. both the secret variable and the secret file are set, or the file cannot be read or is empty (the message names
   the path, never the content);
3. the issuer is not an absolute `https` URL (`http` only for a loopback host), or carries user information, a query or
   a fragment (the message does not repeat the value);
4. `MACHINATOR_HUB_PUBLIC_URL` is unset, or is not an absolute `http` or `https` URL without user information, query
   and fragment: the redirect URI `<public URL>/login/oidc/callback` is built from it;
5. a subjects entry has no `=` or an empty side, or an email or a subject is repeated;
6. `--hosted` is on.

In a subjects entry spaces around each side SHALL be dropped, the email lower-cased, and the entry split at its
first `=`. A subject that holds a comma, or begins or ends with a space, cannot be pinned.

An issuer that cannot be reached SHALL NOT stop the hub, since nothing is fetched at start. An issuer with no
subjects SHALL start, with a warning, and every sign-in through it is refused with the subject shown. At start the
hub SHALL log one line with the issuer, the redirect URI, the number of pinned people and, when a second factor is
required, that the provider's sign-in stands in for it for them. The client secret SHALL be in no log line.

#### Scenario: Half a configuration refuses to start
- **WHEN** `MACHINATOR_HUB_OIDC_ISSUER` is set with no client id
- **THEN** the hub refuses to start and names `MACHINATOR_HUB_OIDC_CLIENT_ID`

#### Scenario: The hosted mode refuses a provider
- **WHEN** the hub starts with `--hosted` and an issuer
- **THEN** it refuses to start

#### Scenario: Neither the hosted mode nor a missing public URL matters without a provider
- **WHEN** no `MACHINATOR_HUB_OIDC_*` variable is set and a hub starts with `--hosted`, or with no
  `MACHINATOR_HUB_PUBLIC_URL`
- **THEN** it starts

#### Scenario: An unreachable issuer does not stop the hub
- **WHEN** the configuration is complete and the issuer does not answer
- **THEN** the hub starts and password sign-in works
