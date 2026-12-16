## MODIFIED Requirements

### Requirement: The hub and the management subcommands read this set of variables, flags and defaults

`machinator hub` and the management subcommands SHALL read exactly these environment variables and flags, with
these defaults and semantics:

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_DATABASE_URL` | `--database-url` | required | `postgres://user:pass@host:5432/machinator?sslmode=disable`; also read by the management subcommands |
| `MACHINATOR_HUB_LISTEN` | `--listen` | `127.0.0.1:8080` | put a TLS-terminating proxy in front |
| `MACHINATOR_HUB_WEBHOOK` | `--webhook` | unset | the first time it is set, becomes the implicit `default-webhook` channel, in the `default` organization, with a warning-and-up route |
| `MACHINATOR_SMTP_URL` | `--smtp-url` | unset | `smtp://user:pass@host:587?from=alerts@example.com` (or `smtps://`); an email channel fails every delivery without it |
| `MACHINATOR_HUB_RETENTION` | `--retention` | `48h` | raw samples, disk samples, container samples, check results and events older than this are deleted |
| `MACHINATOR_HUB_RETENTION_5M` | `--retention-5m` | `720h` (30 d) | 5-minute rollups older than this are deleted |
| `MACHINATOR_HUB_RETENTION_1H` | `--retention-1h` | `9600h` (400 d) | hourly rollups older than this are deleted |
| `MACHINATOR_HUB_OFFLINE_AFTER` | `--offline-after` | `60s` | a host silent this long is offline |
| `MACHINATOR_HUB_DISK_THRESHOLD` | `--disk-threshold` | `90` | percent full, on any mount, that raises `disk_high` |
| `MACHINATOR_HUB_SSH_INTERVAL` | `--ssh-interval` | `10s` | how often the hub collects a report from each SSH host |
| `MACHINATOR_HUB_APP_LABELS` | `--app-labels` | empty | comma-separated container label keys that group a host's containers into an existing tool's applications, beyond Docker Compose's own project label |
| `MACHINATOR_HUB_SECURITY_UPDATES_MAX` | `--security-updates-max` | `168h` | how long security updates may wait, counted from the agent's `security_since`, before `updates_pending`; a value that is not a positive Go duration refuses to start the hub, naming it |
| `MACHINATOR_HUB_REBOOT_MAX` | `--reboot-max` | `168h` | how long a required reboot may wait, counted from the agent's `reboot_required_since`, before `reboot_pending`; same refusal |
| `MACHINATOR_HUB_STREAM_MAX` | `--stream-max` | `30m` | how long one live log or build stream may last before the hub ends it |
| `MACHINATOR_GITHUB_TOKEN` | `--github-token` | unset (placeholder) | needed only for a private repository or to lift GitHub's anonymous rate limit; also read by `machinator hub update` |
| `MACHINATOR_RELEASES_REPO` | `--releases-repo` | `blagojsk/machinator` (placeholder) | owner/repo releases are read from; also read by `machinator hub update` |
| `MACHINATOR_SECRETS_KEY` | `--secrets-key` | unset | base64 of 32 bytes; every variable's value and every application's webhook secret are encrypted under it. Required once the database holds one — the hub refuses to start otherwise — and read by `mach var`, `mach secrets` and `mach app hook` too |
| `MACHINATOR_HUB_API_ALLOW` | `--api-allow` | empty | comma-separated CIDRs allowed to reach `/api/*` (except `/api/agent/*`) and `/mcp`; empty means everyone |
| `MACHINATOR_HUB_DASHBOARD_ALLOW` | `--dashboard-allow` | empty | comma-separated CIDRs allowed to reach the dashboard, `/login` included; `/status/*` stays outside it, since a status page is public; empty means everyone |
| `MACHINATOR_HUB_TRUSTED_PROXIES` | `--trusted-proxies` | empty | comma-separated CIDRs of reverse proxies trusted to set `X-Forwarded-For` |
| `MACHINATOR_HUB_PUBLIC_URL` | `--public-url` | unset | the URL a provisioned server's agent reaches this hub at; required to provision, refused with a clear message otherwise. `PLACEHOLDER` until a deployment's own domain is known |
| `MACHINATOR_HUB_INSTALLER_URL` | `--installer-url` | `https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh` | where cloud-init fetches the installer from |
| `MACHINATOR_GITHUB_TOKEN` | `--github-token` | unset | sent to the installer as `--github-token`, for a private repository |
| `MACHINATOR_HUB_ALLOW_BYPASSRLS` | none | unset | `1` skips the startup refusal of a superuser or `BYPASSRLS` database role; for development only |
| `MACHINATOR_HUB_HOSTED` | `--hosted` | off | `1` runs the paid product: sign-up, plans, host limits, billing and the provider webhook. Read by the management subcommands too, so `host add` refuses where the hub would |
| `MACHINATOR_HUB_PAYMENTS_PROVIDER` | `--payments-provider` | empty | `agentaos`, the only value; empty in the hosted mode means checkout is unavailable and the pages say so |
| `MACHINATOR_HUB_AGENTAOS_KEY` | `--agentaos-key` | empty | the provider's API key; never logged |
| `MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` | `--agentaos-webhook-secret` | empty | signing secret; without it every webhook is refused, and checkout stays disabled even with a key set, since a checkout confirmed by nothing never activates |
| `MACHINATOR_HUB_AGENTAOS_URL` | `--agentaos-url` | the adapter's | base URL, for a test account or a proxy |
| `MACHINATOR_HUB_PUBLIC_URL` | `--public-url` | empty | this hub's own externally reachable base URL, e.g. `https://hub.example.com`; checkout is refused without it, since it is what the provider's webhook callback is built from |
| `MACHINATOR_LOG_LEVEL` | `--log-level` | `info` | `debug`, `info`, `warn` or `error`; text logs on stderr |

Both rows for `MACHINATOR_GITHUB_TOKEN` and both rows for `MACHINATOR_HUB_PUBLIC_URL` are as recorded above,
each with its own default and its own meaning for the flag it names.

#### Scenario: The hub refuses to start without a secrets key once one is needed
- **WHEN** the database already holds an encrypted variable or webhook secret
- **AND** `MACHINATOR_SECRETS_KEY` is unset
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
