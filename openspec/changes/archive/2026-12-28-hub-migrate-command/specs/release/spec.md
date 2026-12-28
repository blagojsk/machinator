## ADDED Requirements

### Requirement: Migrations run before the binary is swapped

The binary SHALL provide `machinator hub migrate`, which applies the embedded migrations under the existing advisory
lock, each in its own transaction, and exits non-zero on failure, so that a deploy can run it with the new binary
before the new binary replaces the old and before the unit restarts. It SHALL print `applied <file>` for each
migration it applied, in order, or `no migration to apply` when there was none, each line printed once that
migration's commit is confirmed, whatever happens to a later one, and SHALL be listed in the usage text. It SHALL
refuse a role that is a superuser or has `BYPASSRLS` before applying anything, with the hub's own override. It SHALL
wait for another run without a limit, and SHALL fail a migration whose statement waits more than 10 seconds for a
table, since the running hub's queries queue behind it; it sets no other time limit. It is the platform operator's
command on the database itself, so it carries no scope and writes no `action` event, and no route and no MCP tool
SHALL run it. The hub SHALL keep applying pending migrations when it starts, for installs that do not deploy that way.

#### Scenario: A migration fails

- **WHEN** `machinator hub migrate` meets a migration that fails
- **THEN** it exits non-zero naming that migration, and the earlier migrations in the run stay applied
- **AND** a later run, once the cause is gone, goes on from that migration

#### Scenario: A table is held by another session

- **WHEN** a migration waits more than 10 seconds for a table a dump holds
- **THEN** the command exits non-zero naming that migration, and a later run goes on from it

#### Scenario: The role is a superuser

- **WHEN** `machinator hub migrate` is given a superuser's URL
- **THEN** it exits non-zero, says to use the hub's own role, and nothing is applied

#### Scenario: The connection is lost while a migration commits

- **WHEN** the connection ends before the answer to a migration's commit arrives
- **THEN** the command exits non-zero, names that migration and says that `schema_migrations` tells whether it was
  applied, with no `applied` line for it
- **AND** a later run applies it only if it was not

#### Scenario: Nothing is pending

- **WHEN** `machinator hub migrate` runs against a schema that is current
- **THEN** it prints `no migration to apply` and exits zero

#### Scenario: The hub starts after a migrate

- **WHEN** the hub starts after `hub migrate` succeeded
- **THEN** it finds no pending migration and serves
