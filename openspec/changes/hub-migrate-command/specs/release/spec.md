## ADDED Requirements

### Requirement: Migrations run before the binary is swapped

The binary SHALL provide `machinator hub migrate`, which applies the embedded migrations under the existing advisory
lock, each in its own transaction, and exits non-zero on failure, so that a deploy can run it with the new binary
before the new binary replaces the old and before the unit restarts. The hub SHALL keep applying pending migrations
when it starts, for installs that do not deploy that way.

#### Scenario: A migration fails

- **WHEN** `machinator hub migrate` meets a migration that fails
- **THEN** it exits non-zero and the earlier migrations in the run stay applied

#### Scenario: The hub starts after a migrate

- **WHEN** the hub starts after `hub migrate` succeeded
- **THEN** it finds no pending migration and serves
