## Status

Proposed 2026-12-10 on `feat/os-updates` (owner, in chat: OS update state on all three hosts, warnings after
"7 days, settable", "Own branch, no migration").
Built after `fleet-self-monitoring` (PR #154) merges.

## Why

The owner, 2026-12-10: "machinator also needs to monitor updates state on the OS level on all thre hosts". The agent
reports units, containers, disks and processes, but nothing about the operating system's own updates: security
updates can wait unapplied for weeks, and a kernel update needs a reboot nobody schedules. Ubuntu already computes
both: `/usr/lib/update-notifier/apt-check` counts pending and security updates, and `/run/reboot-required` with
`/run/reboot-required.pkgs` says a reboot is due and why (`/var/run` is a symlink to `/run`). unattended-upgrades
runs from `apt-daily-upgrade.timer`, which `fleet-self-monitoring`'s timer list already watches, so its misses,
hangs and failures need no new code.

## What Changes

- **Update state.** The agent reports `os_updates`: `pending`, `security`, `security_since` (when it first saw
  `security` above zero, `null` at zero), `reboot_required_since` (when it first saw `/run/reboot-required`, `null`
  when absent), `reboot_packages` and `checked_at`. `apt-check` runs in a background goroutine at most once an hour;
  a host without it reports no `os_updates`. The counts are `null` (unknown) until the first success and once the last
  success is older than three intervals, and the hub then leaves its updates alert as it is; the reboot state is
  reported regardless. A persisted reboot time older than the host's boot time is dropped. The agent image has no
  `apt-check` and reports no `os_updates`. The two times are kept in `os-updates.json` under the agent's state
  directory, so they survive a restart of the agent or the hub: `--state-dir` / `MACHINATOR_AGENT_STATE_DIR`
  (default `/var/lib/machinator`); the reboot files are read under `--run-root` / `MACHINATOR_AGENT_RUN_ROOT`
  (default `/run`); `--apt-check` / `MACHINATOR_AGENT_APT_CHECK` names the `apt-check` path.
- **Alerts.** The hub raises `updates_pending` (warning) once `security_since` is older than
  `--security-updates-max` / `MACHINATOR_HUB_SECURITY_UPDATES_MAX` (default `168h`), resolved by `updates_applied`;
  and `reboot_pending` (warning) once `reboot_required_since` is older than `--reboot-max` /
  `MACHINATOR_HUB_REBOOT_MAX` (default `168h`), resolved by `reboot_done`. Four new event kinds, two new alert pairs.
  The hub keeps no first-seen time; it compares the agent's times with its windows.
- **Visible.** `Host` in the API and `get_host` gains `os_updates` (the last reported state, `null` when none); the
  dashboard's host page shows it. SSH-mode hosts report no `os_updates` (out of scope).
- **unattended-upgrades** is watched by listing `apt-daily-upgrade.timer` in each host's `--timers`.
- No command kind, route, tool, table, column or migration is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agent`: OS update collection.
- `hub`: update and reboot events and their alert pairs.
- `configuration`: `MACHINATOR_HUB_SECURITY_UPDATES_MAX` and `MACHINATOR_HUB_REBOOT_MAX` for the hub;
  `MACHINATOR_AGENT_STATE_DIR`, `MACHINATOR_AGENT_RUN_ROOT` and `MACHINATOR_AGENT_APT_CHECK` for the agent.
- `api`, `dashboard`: `os_updates` on a host.
