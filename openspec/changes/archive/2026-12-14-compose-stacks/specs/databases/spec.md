## MODIFIED Requirements

### Requirement: Removing a database removes only the hub's record; the container, volume and objects stay

Removing a database SHALL remove the hub's record of it, its schedule and the record of its backups, and nothing else.
The container SHALL keep running, the volume SHALL keep its data, and the objects SHALL stay in the bucket. That is
deliberate, and it stays deliberate now that bringing a stack down **is** a command kind machinator has: `stop_stack`
stops a compose project's containers and removes none of them — see the `compose-stacks` spec — so it is not what
would take a removed database's data away, and deleting somebody's data because a row was removed is not a thing to
do by inference. Removal is a record deletion; stopping a stack is an act on a host; one command that did both under
one name would be exactly the inference this refuses.

`mach db remove` SHALL print the `docker rm -f` and `docker volume rm` commands that take the rest away, named after
the id the container and the volume carry, so what is left behind is said rather than discovered. It SHALL also name
the compose project the database's container belongs to — `<project>-<environment>-db-<id>`, the name
`model.ComposeProject` built — and say that `stop_stack` brings it down without removing it, so that an operator who
wants it stopped rather than deleted knows which of the two they are choosing.

A storage target SHALL NOT be removable while a backup or a schedule still names it: the rows would point at objects
nothing could find again, and the objects would stay in the bucket with nothing left to prune them.

#### Scenario: A database is removed
- **WHEN** a database is removed
- **THEN** the hub's record, its schedule and its backup records SHALL be deleted
- **AND** the database's container SHALL keep running, its volume SHALL keep its data, and its backup objects SHALL
  stay in the bucket

#### Scenario: mach db remove is run
- **WHEN** `mach db remove` removes a database
- **THEN** it SHALL print the `docker rm -f` and `docker volume rm` commands, named after the container and volume
  ids, needed to take the rest away
- **AND** it SHALL name the database's compose project and that `stop_stack` stops it without removing anything

#### Scenario: A storage target still named by a backup or schedule is removed
- **WHEN** a storage target still named by a backup or a schedule is asked to be removed
- **THEN** the removal SHALL be refused

#### Scenario: A stack verb is used on a managed database
- **WHEN** `stop_stack` is called for the compose project of a managed database
- **THEN** its container is stopped and nothing is removed
- **AND** the hub's `databases` row is untouched, since stopping a stack is not removing a database
