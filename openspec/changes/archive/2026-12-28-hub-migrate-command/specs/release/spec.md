## ADDED Requirements

### Requirement: Migrations run before the binary is swapped

The binary SHALL provide `machinator hub migrate`, which applies the embedded migrations under the existing advisory
lock, each in its own transaction, and exits non-zero on failure, so that a deploy can run it with the new binary
before the new binary replaces the old and before the unit restarts. It SHALL print `applied <file>` for each
migration it applied, in order, or `no migration to apply`, SHALL set no time limit of its own, and SHALL be listed in
the usage text. It is the platform operator's command on the database itself, so it carries no scope and writes no
`action` event, and no route and no MCP tool SHALL run it. The hub SHALL keep applying pending migrations
when it starts, for installs that do not deploy that way.

#### Scenario: A migration fails

- **WHEN** `machinator hub migrate` meets a migration that fails
- **THEN** it exits non-zero naming that migration, and the earlier migrations in the run stay applied
- **AND** a later run, once the cause is gone, goes on from that migration

#### Scenario: Nothing is pending

- **WHEN** `machinator hub migrate` runs against a schema that is current
- **THEN** it prints `no migration to apply` and exits zero

#### Scenario: The hub starts after a migrate

- **WHEN** the hub starts after `hub migrate` succeeded
- **THEN** it finds no pending migration and serves
