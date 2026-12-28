## MODIFIED Requirements

### Requirement: Discovered applications are surfaced through the API, MCP, and the dashboard

Discovered applications SHALL be surfaced as `GET /api/hosts/{host}/discovered`, as `get_host`'s own
`discovered_applications`, through the read-only `list_discovered_applications` tool, and on the host page's one
"Applications" table, beside the applications machinator deployed there. The fleet overview's own host rows SHALL
carry `discovered`, a plain count of the same applications; one derivation answers all of them.

Each discovered application SHALL carry `health`, derived from its own containers, or its unit, with no bound check —
see the `application-health` spec — and one whose `Source` is `compose` SHALL also carry `state`, the `running`,
`partial` or `stopped` of the stack it is the same grouping as — see the `compose-stacks` spec; `state` is absent from
one classified by a configured label key and from a unit.

#### Scenario: A client reads a host's discovered applications
- **WHEN** a client calls `GET /api/hosts/{host}/discovered`, reads `get_host`'s `discovered_applications`, or
  calls the `list_discovered_applications` tool
- **THEN** it receives that host's discovered applications

#### Scenario: The fleet overview lists a host with discovered applications
- **WHEN** the fleet overview lists a host that has discovered applications
- **THEN** that host's row carries `discovered`, a plain count

## ADDED Requirements

### Requirement: A systemd service the operator names is a discovered application

`MACHINATOR_HUB_APP_UNITS` (`--app-units`) SHALL be a comma-separated list of `path.Match` globs, empty by default,
and a hub given a malformed one SHALL refuse to start. Every unit a host reports whose name ends in `.service` and
matches a glob SHALL be a discovered application: its `Name` is the unit's name without `.service`, its `Source` is
`systemd`, its `Environment` is empty, its `Containers` is empty and never null, and `unit` carries the unit. A unit
systemd knows by name alone, with load state `not-found`, SHALL NOT be one.

No unit SHALL be one because of its name alone: a backup and a certificate renewal are services too, and nothing in a
unit says which is an application. The setting is the hub's, holds for every host and changes nothing about what an
agent reports, so a unit an agent's own `--units` leaves out is not discovered. The unit SHALL still be listed among
the host's units, and naming it an application SHALL give nobody a right to act on it or to read its journal that they
did not have.

#### Scenario: A service matches

- **WHEN** the hub runs with `--app-units 'shop-*.service'` and a host reports `shop-api.service` and `backup.service`
- **THEN** `shop-api` is a discovered application with source `systemd` and its unit
- **AND** `backup.service` is a unit and nothing more

#### Scenario: The setting is empty

- **WHEN** a hub runs without `--app-units`
- **THEN** no unit is a discovered application, as before the setting existed

#### Scenario: A glob is malformed

- **WHEN** the hub is started with `--app-units 'shop-[.service'`
- **THEN** it exits with a usage error that names the glob
