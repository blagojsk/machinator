## ADDED Requirements

### Requirement: Snooze management

`machinator snooze add --level org|host|subject [--host <host>] [--subject <name>] [--unsnooze] (--for <duration> |
--until <time>) [--reason <text>] [--min-severity <severity>] --org <org>` SHALL add a snooze;
`machinator snooze list --org <org>` and `machinator snooze remove <id> --org <org>` SHALL manage them, locally and
through `machinator remote`. `snooze list` SHALL print each snooze's held alerts under it.

#### Scenario: Snooze a host for planned work
- **WHEN** `machinator snooze add --level host --host web-2 --for 1h --reason upgrade --org acme` is run
- **THEN** the snooze is stored and printed with its id and `until`
