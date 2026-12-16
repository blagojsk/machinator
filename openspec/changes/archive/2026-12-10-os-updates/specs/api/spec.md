## ADDED Requirements

### Requirement: A host carries its last reported OS update state

`Host`, as `GET /api/hosts`, `GET /api/hosts/{host}` and the `get_host` and `list_hosts` tools return it, SHALL carry
`os_updates`: the last `os_updates` the host reported since the hub started (`pending`, `security`,
`security_since`, `reboot_required_since`, `reboot_packages`, `checked_at`), or `null` when none, as for a host in
SSH mode. `pending`, `security`, `security_since` and `checked_at` are `null` while the agent does not know them. The
key is added; no key is renamed or removed.

#### Scenario: A host that reported
- **WHEN** a host's last report carried `os_updates` with `security` 2
- **THEN** `GET /api/hosts/{host}` returns `os_updates.security` 2
