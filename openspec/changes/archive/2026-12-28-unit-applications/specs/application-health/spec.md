## ADDED Requirements

### Requirement: A discovered application that is a service gets its health from its unit

A discovered application whose `Source` is `systemd` SHALL carry `health` derived from its unit's active state alone:
`active`, `reloading` and `refreshing` are `healthy`; `activating`, `deactivating` and `maintenance` are `degraded`,
which a unit that keeps restarting is; every other state, `failed` and `inactive` among them, is `down`; and on an
offline host it is `unknown`. No event SHALL come from it: the unit's own events are what an alert is raised from.

#### Scenario: A service failed

- **WHEN** a discovered application's unit is `failed`
- **THEN** its health is `down`

#### Scenario: The host is offline

- **WHEN** the host of a discovered application's unit has stopped reporting
- **THEN** its health is `unknown`, whatever the unit's last state was
