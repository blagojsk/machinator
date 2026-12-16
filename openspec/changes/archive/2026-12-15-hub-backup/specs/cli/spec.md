## ADDED Requirements

### Requirement: Hub backup commands

`machinator hub backup`, `machinator hub restore [--key <object key>] [--file <base name>]` and
`machinator hub restore-drill` SHALL be management commands run on the hub's own host, dispatched before the
hub's own flags as `hub update` is, and listed in the usage text. They SHALL behave as the `hub-backup` spec
says and read the settings the `configuration` spec lists. None SHALL open the store, start a listener, or
reach a running hub; each works with the hub stopped.

They are the platform operator's commands on the hub's own host, with no token and no organization: none
changes a host through the hub or the hub's configuration, so none carries a scope or writes an `action`
event, as `hub update` does not. No route and no MCP tool SHALL run a hub backup, a restore or a drill: a token
belongs to one organization and the dump holds every organization's rows.

`hub restore` SHALL write the dump to its standard output and everything else to standard error. Each command
SHALL exit zero on success and non-zero otherwise, and an argument it does not know SHALL be refused.

#### Scenario: The commands are listed

- **WHEN** `machinator help` is run
- **THEN** its output names `hub backup`, `hub restore` and `hub restore-drill`

#### Scenario: A backup runs with the hub stopped

- **WHEN** `machinator hub backup` runs on a host whose hub is stopped and whose PostgreSQL is up
- **THEN** the dump is taken and uploaded

#### Scenario: Restore keeps its streams apart

- **WHEN** `machinator hub restore` runs without `--key`
- **THEN** standard output carries the dump's bytes and nothing else
- **AND** standard error carries the key that was taken
