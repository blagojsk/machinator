## ADDED Requirements

### Requirement: Hub variables name one OpenID Connect provider

`machinator hub` SHALL refuse to start, before it opens the store and with a message that begins
`hub: refusing to start` and names the variable, when:

1. some of the issuer, the client id and the client secret are set and others are not, or subjects are set with no
   issuer;
2. both the secret variable and the secret file are set, or the file cannot be read or is empty (the message names
   the path, never the content);
3. the issuer is not an absolute `https` URL (`http` only for a loopback host), or carries a query or a fragment;
4. `MACHINATOR_HUB_PUBLIC_URL` is unset: the redirect URI `<public URL>/login/oidc/callback` is built from it;
5. a subjects entry has no `=` or an empty side, or an email or a subject is repeated;
6. `--hosted` is on.

In a subjects entry spaces around each side SHALL be dropped, the email lower-cased, and the entry split at its
first `=`. A subject cannot hold a comma.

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

#### Scenario: An unreachable issuer does not stop the hub
- **WHEN** the configuration is complete and the issuer does not answer
- **THEN** the hub starts and password sign-in works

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
| `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` | `--require-two-factor` | off | `1` requires every person who signs in to the dashboard, the platform operator included, to have a second factor; empty and `0` leave it off and any other value makes the hub refuse to start; see the `organizations` spec. API tokens, host tokens and the MCP endpoint are not affected |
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
