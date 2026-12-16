## Context

The watched hosts run Ubuntu with `update-notifier-common` and unattended-upgrades. The agent reaches system tools
only from `internal/collect` (CLAUDE.md), with arguments as separate values. The agent unit has
`StateDirectory=machinator`, so `/var/lib/machinator` is writable under `ProtectSystem=strict`; deploys and backups
already keep state there.

## Decisions

- **Ubuntu's own counters.** `apt-check` prints `pending;security` on standard error; `reboot-required` and its
  `.pkgs` file are written by the packages that need a reboot. Rejected: `apt list --upgradable`, which reads the
  same lists but has no security count and no stable output.
- **Hourly, in a background goroutine.** `apt-check` takes seconds, so it does not run inside a report. The collector
  starts one goroutine that runs it at most once an hour with a 60s timeout and stores the result under a mutex; a
  report reads the stored result and never waits. A failed run keeps the last result and logs a warning. The reboot
  state is cheap and is reconciled on every report, so a host with `apt-check` reports `os_updates` from its first
  report on; until a run has succeeded, and again once the last success is older than three run intervals, `pending`,
  `security` and `security_since` are `null` (unknown) and `checked_at` is `null` before the first success. The hub
  reads an unknown `security` as "no news" and leaves its updates alert as it is, so a failing `apt-check` can neither
  freeze a stale count nor resolve an alert. Rejected: the hub watching `checked_at`, which the agent can judge by
  itself with its own interval.
- **The agent owns "since when".** Ubuntu does not record when security updates first appeared, and the reboot file's
  modification time moves when a later install rewrites it. The agent therefore keeps two times, `security_since` (the
  first time it saw `security` above zero) and `reboot_required_since` (the first time it saw the reboot file), in
  `os-updates.json` under `--state-dir` (`MACHINATOR_AGENT_STATE_DIR`, default `/var/lib/machinator`). Each is cleared
  when its cause is gone (`security` at zero, the file absent) and reported with the counts. A hub that held the
  first-seen time in memory would lose it on every restart, that is every deploy, and a 168h window might never pass.
  A persisted `reboot_required_since` older than the host's boot time
  (`btime` in `stat` under `--proc-root`) is discarded, since the reboot it waited for has happened; the flag, if it is
  there again, starts a new clock. If the file cannot be read or written the agent logs a warning and keeps the times in
  memory, so a restart of the agent then restarts the clock, never raises a false alert.
  Rejected: a table for the first-seen time (no migration, by the owner's choice); the file's modification time (it
  moves).
- **The hub compares, it does not remember.** For each report with `os_updates` the hub compares `now - security_since`
  and `now - reboot_required_since` with `--security-updates-max` and `--reboot-max`
  (`MACHINATOR_HUB_SECURITY_UPDATES_MAX`, `MACHINATOR_HUB_REBOOT_MAX`; settable, default `168h`).
- **State changes only.** The hub holds, per (organization, host), whether `updates_pending` and `reboot_pending` are
  open. On a host's first report after a hub start it seeds both from the organization's open alerts
  (`OrgStore.OpenAlerts`). An opener is emitted when its age passes the window and it is not open; a resolver is
  emitted when its cause is gone and it is open. An opener is never emitted again while its alert is open. State
  advances only after `Emit` stored the event, as in `fleet-self-monitoring`. A report without `os_updates` leaves
  both alone.
- **Two-word kinds.** `alert.describe` splits a kind at its first `_`, so `security_updates_pending` would read
  "security updates_pending". The kinds are `updates_pending` / `updates_applied` (subject empty: "updates pending")
  and `reboot_pending` / `reboot_done` (subject empty). None clashes with `eventPairs` or `internal/model`.
- **Last state on the host read, from memory.** `os_updates` on `Host` is the last reported value, held by the hub in
  memory; it is filled again by the host's next report, within one interval of a hub start. Rejected: a column.
- **SSH mode is out of scope.** The SSH poller's gathered file list has no run files and it runs no `apt-check`, so
  an SSH-mode host reports no `os_updates`, and no alert opens or resolves for it. Doing it means widening
  `gatherFiles` and the poller's script, a change of its own.
- **unattended-upgrades through timers.** A missed, switched-off or failed `apt-daily-upgrade` run is already a
  `unit_failed` on the timer or its service. Whether unattended-upgrades exits non-zero when a package fails to
  install is verified on a scratch machine (task 4.1); if it does not, that gap is recorded, not papered over.

## Risks

- A host without `update-notifier-common` reports no `os_updates`; the rollout checks each host has it.
- The agent image (Debian, no `update-notifier-common`) carries no `apt-check`, and the apt-check path is fixed to the
  host's own, so a containerised agent reports no `os_updates`. Container support is out of scope here.
