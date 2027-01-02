## ADDED Requirements

### Requirement: machinator remote reads this set of variables, flags and defaults

`machinator remote`, an operator's terminal against a running hub rather than the database, SHALL read exactly
these environment variables and flags, with these defaults and semantics:

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_HUB_URL` | `--hub` | required | the same variable and meaning as the agent's |
| `MACHINATOR_API_TOKEN` | `--token` | required | an API token; `act` scope for `snooze add` and `snooze remove`, `read` for the rest |

#### Scenario: A snooze added remotely needs the act scope
- **WHEN** `machinator remote snooze add` or `remote snooze remove` is run
- **THEN** the API token supplied via `MACHINATOR_API_TOKEN` must carry the `act` scope

## MODIFIED Requirements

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
| `MACHINATOR_HUB_STREAM_MAX` | `--stream-max` | `30m` | how long one live log stream may last before the hub ends it |
| `MACHINATOR_GITHUB_TOKEN` | `--github-token` | unset (placeholder) | needed only for a private repository or to lift GitHub's anonymous rate limit; also read by `machinator hub update` |
| `MACHINATOR_RELEASES_REPO` | `--releases-repo` | `blagojsk/machinator` (placeholder) | owner/repo releases are read from; also read by `machinator hub update` |
| `MACHINATOR_SECRETS_KEY` | `--secrets-key` | unset | base64 of 32 bytes; second factors, and every credential and variable an earlier release stored, are encrypted under it. Direct mode only; see the `security` spec. Required once the database holds one — the hub refuses to start otherwise — and read by `mach secrets` too |
| `MACHINATOR_SECRETS_KEY_FILE` | `--secrets-key-file` | unset | the path of a file holding base64 of 32 bytes: the key itself in direct mode, the key that wraps the hub's data keys in wrapped mode; read once at start; also read by the management commands that take `--secrets-key` |
| `MACHINATOR_SECRETS_KEY_NEXT_FILE` | `--secrets-key-next-file` | unset | a second key file the hub re-wraps its data keys under while the key is being replaced; needs `MACHINATOR_SECRETS_KEY_FILE` and a hub in wrapped mode |
| `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` | `--secrets-rotate-every` | unset | how old the active data key may get before the hub rotates it; unset starts no rotation of its own; needs `MACHINATOR_SECRETS_KEY_FILE` |
| `MACHINATOR_HUB_API_ALLOW` | `--api-allow` | empty | comma-separated CIDRs allowed to reach `/api/*` (except `/api/agent/*`) and `/mcp`; empty means everyone |
| `MACHINATOR_HUB_DASHBOARD_ALLOW` | `--dashboard-allow` | empty | comma-separated CIDRs allowed to reach the dashboard, `/login` included; `/status/*` stays outside it, since a status page is public; empty means everyone |
| `MACHINATOR_HUB_TRUSTED_PROXIES` | `--trusted-proxies` | empty | comma-separated CIDRs of reverse proxies trusted to set `X-Forwarded-For` |
| `MACHINATOR_HUB_INSTALLER_URL` | `--installer-url` | none | accepted and ignored; when it is not empty the hub logs once, without the value, `hub: --installer-url (MACHINATOR_HUB_INSTALLER_URL) is ignored: the hub only monitors` |
| `MACHINATOR_HUB_ALLOW_BYPASSRLS` | none | unset | `1` skips the startup refusal of a superuser or `BYPASSRLS` database role; for development only |
| `MACHINATOR_HUB_HOSTED` | `--hosted` | off | `1` runs the paid product: sign-up, plans, host limits, billing and the provider webhook. Read by the management subcommands too, so `host add` refuses where the hub would |
| `MACHINATOR_HUB_PAYMENTS_PROVIDER` | `--payments-provider` | empty | `agentaos`, the only value; empty in the hosted mode means checkout is unavailable and the pages say so |
| `MACHINATOR_HUB_AGENTAOS_KEY` | `--agentaos-key` | empty | the provider's API key; never logged |
| `MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` | `--agentaos-webhook-secret` | empty | signing secret; without it every webhook is refused, and checkout stays disabled even with a key set, since a checkout confirmed by nothing never activates |
| `MACHINATOR_HUB_AGENTAOS_URL` | `--agentaos-url` | the adapter's | base URL, for a test account or a proxy |
| `MACHINATOR_HUB_PUBLIC_URL` | `--public-url` | empty | this hub's own externally reachable base URL, e.g. `https://hub.example.com`; checkout is refused without it, since it is what the provider's webhook callback is built from; it also switches the OAuth authorization server for MCP clients on, and without it nothing under `/oauth/` or `/.well-known/` is mounted; `machinator user invite` reads it for the invitation's link |
| `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` | `--require-two-factor` | off | `1` requires every person who signs in to the dashboard, the platform operator included, to have a second factor, except a session opened through single sign-on (`MACHINATOR_HUB_OIDC_ISSUER`), where the issuer's sign-in stands in for it; empty and `0` leave it off and any other value makes the hub refuse to start; see the `organizations` spec. API tokens, host tokens and the MCP endpoint are not affected |
| `MACHINATOR_HUB_OIDC_ISSUER` | `--oidc-issuer` | empty | the OpenID Connect issuer URL, exactly as the provider states it; empty leaves single sign-on off |
| `MACHINATOR_HUB_OIDC_CLIENT_ID` | `--oidc-client-id` | empty | the client id registered at the issuer |
| `MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE` | `--oidc-client-secret-file` | unset | a file holding the client secret; read once at start |
| `MACHINATOR_HUB_OIDC_CLIENT_SECRET` | none | unset | the client secret itself, for an install with no file to mount; no flag, so it is on no command line; never logged |
| `MACHINATOR_HUB_OIDC_SUBJECTS` | `--oidc-subjects` | empty | comma-separated `email=subject` pairs: who may sign in through the issuer, and as whom |
| `MACHINATOR_LOG_LEVEL` | `--log-level` | `info` | `debug`, `info`, `warn` or `error`; text logs on stderr |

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
| `MACHINATOR_AGENT_DEPLOY_ROOT` | `--deploy-root` | none | accepted and ignored, whatever its value |
| `MACHINATOR_AGENT_BACKUP_ROOT` | `--backup-root` | none | accepted and ignored, whatever its value |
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

### Requirement: Fleet-monitoring variables for the agent and the hub

The agent and the hub SHALL read these variables, each with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_UNITS` | `--units` | empty | comma-separated `path.Match` globs; when set, only matching service units are reported |
| `MACHINATOR_AGENT_TIMERS` | `--timers` | empty | comma-separated `name.timer=maxage` pairs; each listed timer is reported as a unit row |
| `MACHINATOR_AGENT_MONITOR_ONLY` | `--monitor-only` | none | accepted and ignored, whatever its value: every agent refuses every command kind but the four log kinds |
| `MACHINATOR_AGENT_ACT_UNITS` | `--act-units` | none | accepted and ignored, whatever its value |
| `MACHINATOR_HUB_RESTART_QUIET` | `--restart-quiet` | `1h` | how long a unit or container must go without a restart before its restart alert resolves |

An invalid glob, an invalid `maxage`, or a timer name that does not end in `.timer` SHALL refuse to start the agent,
naming the value.

An ignored setting, `MACHINATOR_AGENT_MONITOR_ONLY` set to anything but true or empty, or `MACHINATOR_AGENT_ACT_UNITS`,
`MACHINATOR_AGENT_DEPLOY_ROOT` or `MACHINATOR_AGENT_BACKUP_ROOT` set to anything but empty, SHALL be logged once as a
warning at start, as in
`agent: --deploy-root (MACHINATOR_AGENT_DEPLOY_ROOT) is ignored: an agent only monitors` with its value, and SHALL NOT
keep the agent from starting.

In `MACHINATOR_AGENT_UNITS` and `MACHINATOR_HUB_APP_UNITS`, a unit whose name systemd prints with an escaped byte SHALL
match when its name is given as printed, as in `dev-a\x2db.service`, and with the backslash doubled.

#### Scenario: A unit name with an escaped byte
- **WHEN** the agent starts with `MACHINATOR_AGENT_UNITS=dev-a\x2db.service`
- **THEN** it reports the unit `dev-a\x2db.service`

#### Scenario: A bad timer entry
- **WHEN** the agent starts with `MACHINATOR_AGENT_TIMERS=shop-backup=26h`
- **THEN** it exits with a usage error naming `shop-backup`

#### Scenario: An agent configured to act starts
- **WHEN** the agent starts with `MACHINATOR_AGENT_MONITOR_ONLY=false` or `maybe`, or with
  `MACHINATOR_AGENT_ACT_UNITS=shop*.service`
- **THEN** it starts, logs one warning naming the variable, and refuses every command but the log kinds

## REMOVED Requirements

### Requirement: machinator cleanup reads this set of variables, flags and defaults

**Reason**: `machinator cleanup` is gone.

**Migration**: "machinator remote reads this set of variables, flags and defaults" states the same two variables for
`remote`.
