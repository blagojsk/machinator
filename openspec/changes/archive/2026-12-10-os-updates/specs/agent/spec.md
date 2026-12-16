## ADDED Requirements

### Requirement: The agent reports the operating system's update state

When `apt-check` exists (`--apt-check` / `MACHINATOR_AGENT_APT_CHECK`, default
`/usr/lib/update-notifier/apt-check`), the agent SHALL run it in a background goroutine at most once an hour, bounded
by 60s, and report `os_updates` with `pending` and `security` (from its `pending;security` output),
`security_since`, `reboot_required_since`, `reboot_packages` (the lines of `reboot-required.pkgs`, `[]` when none) and
`checked_at` (when apt-check last succeeded). The reboot files `reboot-required` and `reboot-required.pkgs` SHALL be
read under the run root (`--run-root` / `MACHINATOR_AGENT_RUN_ROOT`, default `/run`). `security_since` SHALL be the
time the agent first saw `security` above zero and `null` while it is zero; `reboot_required_since` SHALL be the time
the agent first saw `reboot-required` and `null` while it is absent, never the file's modification time, which a later
install may move. Both SHALL be kept in `os-updates.json` under the state directory (`--state-dir` /
`MACHINATOR_AGENT_STATE_DIR`, default `/var/lib/machinator`), cleared when their cause is gone, and read back when the
agent starts. A persisted `reboot_required_since` older than the host's boot time (`btime` in `stat` under the proc
root, `--proc-root`) SHALL be discarded, so a flag that is there again after a reboot starts a new clock; when the boot
time cannot be read the agent SHALL log a warning and keep the persisted time. If the file cannot be read or written
the agent SHALL log a warning and keep the times in memory. A report SHALL NOT wait on `apt-check`.

The reboot state SHALL be reconciled on every report, so a host with `apt-check` reports `os_updates` from its first
report on, whether or not a run has yet succeeded. `pending`, `security` and `security_since` SHALL be `null`, meaning
unknown, until the first successful run and again while the last success is older than three run intervals; the
persisted times are kept meanwhile, and the next success reports them again. `checked_at` SHALL be `null` until the
first success. A failed run SHALL keep the last result and log a warning. A host without `apt-check` SHALL report no
`os_updates`. The agent image reports no `os_updates`: it carries no `apt-check`.

#### Scenario: A kernel update is waiting
- **WHEN** `apt-check` prints `12;5` and `reboot-required.pkgs` lists `linux-image-6.8.0-50-generic`
- **THEN** the report carries `pending` 12, `security` 5, both times and that package

#### Scenario: The agent restarts
- **WHEN** the agent restarts while `os-updates.json` holds a `security_since` and `security` is still above zero
- **THEN** the report carries that same `security_since`

#### Scenario: A later install rewrites the reboot file
- **WHEN** a second install rewrites `reboot-required` and its modification time moves
- **THEN** `reboot_required_since` is unchanged

#### Scenario: The cause is gone
- **WHEN** `security` returns to zero and `reboot-required` is absent
- **THEN** both times are `null` in the report and cleared from `os-updates.json`

#### Scenario: The state file cannot be written
- **WHEN** the state directory is read-only
- **THEN** the agent logs a warning and the report still carries both times, held in memory

#### Scenario: Not Ubuntu
- **WHEN** `apt-check` does not exist
- **THEN** the report carries no `os_updates`

#### Scenario: apt-check has not succeeded yet
- **WHEN** the agent starts, `apt-check` fails, and `reboot-required` exists
- **THEN** the report carries `reboot_required_since` and `reboot_packages`, and `null` for `pending`, `security`,
  `security_since` and `checked_at`

#### Scenario: A reboot cleared the persisted reboot time
- **WHEN** the agent restarts after the host booted, while `os-updates.json` holds a `reboot_required_since` from
  before the boot and `apt-check` has not yet succeeded
- **THEN** the report carries `reboot_required_since` `null` while `reboot-required` is absent, and a fresh time once it
  is there again

#### Scenario: apt-check keeps failing
- **WHEN** the last successful run is older than three intervals
- **THEN** the report carries `null` for `pending`, `security` and `security_since`, and `checked_at` still names that
  success
