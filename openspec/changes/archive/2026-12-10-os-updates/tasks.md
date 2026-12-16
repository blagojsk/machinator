## 1. Agent

- [x] 1.1 `model.OSUpdates` and `model.Report.OSUpdates` (`os_updates`, omitted when absent; `security_since` and
      `reboot_required_since` are `null` when unset). Verified by a JSON round-trip test.
- [x] 1.2 `collect.OSUpdates`: `apt-check` through the runner seam, `reboot-required` and `reboot-required.pkgs` under
      the run root (`--run-root`, default `/run`), a background goroutine hourly with a 60s timeout, and
      `os-updates.json` under `--state-dir` (default `/var/lib/machinator`) holding `security_since` and
      `reboot_required_since`. Verified with a fake runner and `t.TempDir` files: counts, a reboot with packages, no
      reboot, `apt-check` absent, a failed run keeping the last result, both times surviving a new collector on the
      same directory, both cleared when the cause goes, a reboot file whose mtime moves keeping its first-seen time,
      an unwritable state directory warning and keeping the times in memory. The reboot state is reconciled on every
      report, so it is reported before and without a successful run, and a persisted reboot time older than the boot
      time (`btime` under `--proc-root`) is dropped; counts older than three intervals are reported `null`. Verified
      for each, with an unreadable boot time keeping the persisted time.
- [x] 1.3 `--state-dir` / `MACHINATOR_AGENT_STATE_DIR`, `--run-root` / `MACHINATOR_AGENT_RUN_ROOT`, `--proc-root`
      and `--apt-check` / `MACHINATOR_AGENT_APT_CHECK` in `internal/cli/agent.go`, wired to the collector. Verified by
      a `Run` test for the defaults and the overrides, with the collector stubbed for the whole `internal/cli` suite
      so no test runs the real `apt-check` or touches `/var/lib/machinator`. The agent image carries no `apt-check`
      and reports no `os_updates`; container support is not built.

## 2. Hub

- [x] 2.1 Event kinds `updates_pending`, `updates_applied`, `reboot_pending`, `reboot_done`; the pairs. Verified by
      `TestKindPairs` and a test that `describe` renders "updates pending" and "reboot pending".
- [x] 2.2 The diff: compare `security_since` and `reboot_required_since` with `--security-updates-max` and
      `--reboot-max`; open state per (organization, host) for both alerts, seeded from `OpenAlerts` on a host's first
      report after a hub start. Verified on `storetest.Open` with an injected clock: each window edge, resolution of
      both, a report without `os_updates`, a `null` security count leaving the updates alert as it is,
      a failed event write, a hub restart with each alert open (no
      second opener) and with none open, an SSH-mode host reporting no `os_updates`.
- [x] 2.3 `os_updates` on `Host` in the API and `get_host`, and on the dashboard's host page. Verified with `httptest`,
      the SDK's in-memory transport, and a browser drive on a scratch database. Counts are `null` while unknown and the
      page shows `unknown`; every time is shown in UTC and labelled.
- [x] 2.4 Configuration rows for the hub and the agent in `openspec/specs/configuration`. Verified by
      `openspec validate --all --strict --no-interactive`.

## 3. Ritual

- [x] 3.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through `make check`.

## 4. Real Ubuntu

- [x] 4.1 On a fresh OrbStack machine, deleted afterwards, with `apt-check` and the reboot-file reads run under the
      installed agent unit's hardening (`ProtectSystem=strict`), not in a shell: `apt-check`'s output format; the
      reboot files after a kernel update, then after a second reboot-requiring install, checking that the file's
      mtime moves while `reboot_required_since` stays the first time seen; `os-updates.json` written under
      `/var/lib/machinator`; and whether `unattended-upgrades` exits non-zero when a package fails to install.

      Found on Ubuntu 26.04 (systemd 259), 2026-12-10, agent under the shipped unit: `apt-check` prints
      `pending;security` on standard error with no newline (`2;2`, then `0;0` after `apt-get upgrade`);
      `os-updates.json` is written under `/var/lib/machinator`; `notify-reboot-required` from two package
      postinsts moved the file's mtime from 17:37:05 to 17:37:23 while `reboot_required_since` stayed 17:37:10, also
      across an agent restart; `unattended-upgrade` returns 1 when a package fails to install, so its unit fails.
      The browser drive on a scratch hub showed the host page's updates and reboot fields, and `reboot_pending`
      opening after a 1m `--reboot-max` and resolving as `reboot_done` when the reboot files went.
