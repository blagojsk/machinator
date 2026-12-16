## Status

Built on `feat/fleet-self-monitoring` from 2026-12-10 (owner, in chat: "Yes, start it") and archived with its code.

## Why

The owner, 2026-12-10: machinator monitors every host and every service of the operator's own on them, from
one hub, with the operator as an organization on it at no charge, and "should also monitor scheduled
tasks like the db backups and. trials". A hub with `MACHINATOR_HUB_HOSTED` empty applies no plan limit
(`hosted-mode` spec), so the organization needs no plan of its own.

What exists already covers most of it: the agent reports every service unit and container, ingest raises
`unit_failed`, `container_exited`, `disk_high` and `host_offline`, uptime checks raise `check_down`, and email
channels go out through `MACHINATOR_SMTP_URL`. Seven things stop it from watching our own fleet well:

- **Every unit is reported.** The agent lists every service unit, and a route cannot filter by unit, so a failing
  OS unit mails everyone.
- **A crash that systemd restarts is never seen.** `unit_failed` is raised only on entering `failed`; a unit under
  `Restart=` that crashes and comes back between two reports never does. A service had 12 to 15 such crashes
  in 35 days with no alert. Docker's restart count is sampled but raises nothing either.
- **Timers are not reported.** A backup timer that is missing, switched off, never fires or whose run hangs is
  invisible; only a run that fails into `failed` is caught, and only if its service is reported.
- **The agent acts.** It runs as root and executes whatever the hub queues. On a host shared by several products, any
  `act` token could restart another product's unit.
- **The agent and a hub on one host collide.** `install.sh agent` writes `/usr/local/bin/machinator` and
  `/etc/machinator/agent.env`, which are the hub's binary and configuration directory there.
- **The agent token is a command-line argument** of `install.sh agent`, so it reaches shell history and the process
  list.
- **Email can fall back to clear text.** `smtp://` uses STARTTLS only when the server offers it, and AUTH only when
  the server advertises it; a connection with both stripped sends the alert unauthenticated in clear. Some providers
  block
  outbound 25 and 465, so the hub must submit on 587 with STARTTLS.

## What Changes

- **Unit allowlist.** `--units` / `MACHINATOR_AGENT_UNITS`, comma-separated globs; when set, only matching service
  units are reported and the log command kinds refuse any other unit. Empty keeps today's behaviour.
- **Restart detection.** The agent reads `NRestarts` for each reported unit and Docker's `RestartCount` for each
  sampled container, and reports the rise since its last accepted report as `restarts_since` on `model.Unit` and
  `model.ContainerSample`. The hub raises `unit_restarted` / `container_restarted` (warning) and resolves them with
  `unit_steady` / `container_steady` after a quiet window, `--restart-quiet` / `MACHINATOR_HUB_RESTART_QUIET`
  (default `1h`). Four new event kinds, two new alert pairs.
- **Timers.** `--timers` / `MACHINATOR_AGENT_TIMERS`, `name.timer=maxage` pairs. Each listed timer is reported as a
  unit row whose state the agent computes: `failed` with sub-state `not-found`, `disabled`, `missed` or `overrun`,
  otherwise `active` with `waiting`. Its service is reported too, whatever `--units` says. Ingest's existing
  `unit_failed` / `unit_recovered` diff alerts on them.
- **Monitor-only agent.** `--monitor-only` / `MACHINATOR_AGENT_MONITOR_ONLY`; the agent refuses every command kind
  but the four log kinds, on both the queued and the streaming path, and posts one result for each refusal.
- **`install.sh agent`** gains `--bin-dir`, `--config-dir`, `--units`, `--timers`, `--monitor-only`, and
  `--token -`, which reads the token from standard input. The defaults are today's paths.
- **Email with credentials requires TLS and AUTH.** An `smtp://` URL with a user refuses to send unless the server
  offers STARTTLS and AUTH.
- No command kind, route, tool, table, column or migration is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agent`: unit collection is filtered by the allowlist and carries timer rows and restart counts; the monitor-only
  switch; `install.sh agent`'s new flags.
- `hub`: restart events and their alert pairs; the quiet window; email's TLS and AUTH requirement.
- `configuration`: the new agent and hub variables.
