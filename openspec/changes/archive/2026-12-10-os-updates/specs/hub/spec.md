## ADDED Requirements

### Requirement: Update and reboot alerts open after their window and resolve when the cause is gone

For each host whose report carries `os_updates`, the hub SHALL emit `updates_pending` (warning, subject empty) once
`now - security_since` exceeds `MACHINATOR_HUB_SECURITY_UPDATES_MAX` (default `168h`), and `updates_applied` (info)
when `security_since` is `null`; and `reboot_pending` (warning, subject empty) once `now - reboot_required_since`
exceeds `MACHINATOR_HUB_REBOOT_MAX` (default `168h`), and `reboot_done` (info) when `reboot_required_since` is `null`.
`updates_applied` SHALL resolve `updates_pending`, and `reboot_done` SHALL resolve `reboot_pending`. The hub SHALL hold
no first-seen time. It SHALL hold, per (organization, host), whether each of the two alerts is open, seeded for both on
the host's first report after the hub starts from the organization's open alerts. An opener SHALL NOT be emitted
while its alert is open, and a resolver SHALL be emitted only when its alert is open. State SHALL advance only after
the event was stored. A report without `os_updates`, and the updates alert of a report whose `security` is `null`
(unknown), SHALL leave the state and its alerts as they are; the reboot alert of such a report is still decided by
`reboot_required_since`. A host in SSH
mode reports no `os_updates`: the poller's gathered files include no run files and it runs no `apt-check`, so it
raises and resolves neither alert.

#### Scenario: Security updates left waiting
- **WHEN** a host reports `security` 5 with `security_since` eight days ago and the window is `168h`
- **THEN** the hub has emitted one `updates_pending` for that host

#### Scenario: A reboot is done
- **WHEN** a host with an open `reboot_pending` alert reports `reboot_required_since` `null`
- **THEN** the hub emits `reboot_done` and the alert resolves

#### Scenario: The security count is unknown
- **WHEN** a host with an open `updates_pending` alert reports `security` `null`
- **THEN** the hub emits nothing and the alert stays open until a report carries a count

#### Scenario: A hub restart keeps the clock
- **WHEN** the hub restarts, and a host reports `security` 3 with `security_since` five days ago
- **THEN** no alert opens, and `updates_pending` opens two days later, since the agent kept the time, not the hub

#### Scenario: A hub restart with an alert open
- **WHEN** the hub restarts while `updates_pending` and `reboot_pending` are open, and the host's first report still
  shows both past their windows
- **THEN** the hub emits neither opener again, and resolves each when its cause is gone

#### Scenario: An SSH-mode host
- **WHEN** a host is collected over SSH
- **THEN** it reports no `os_updates` and neither alert opens for it
