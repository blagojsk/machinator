## ADDED Requirements

### Requirement: The host page shows pending updates and a required reboot

The page at `/hosts/{host}` SHALL show the host's `os_updates` when it has one: pending and security update counts, or
`unknown` with the time of the last check while the counts are `null`, and, when a reboot is required, since when and
for which packages. Every time on the page SHALL be shown in UTC and say so.

#### Scenario: A reboot is required
- **WHEN** the host's `os_updates` has a `reboot_required_since`
- **THEN** its page says a reboot is required since that time and lists the packages
