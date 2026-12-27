## RENAMED Requirements

FROM: ### Requirement: The store is one PostgreSQL 18 database per hub, migrated in name order under an advisory lock
TO: ### Requirement: The store is one PostgreSQL 19 database per hub, migrated in name order under an advisory lock

## MODIFIED Requirements

### Requirement: The store is one PostgreSQL 19 database per hub, migrated in name order under an advisory lock

The system SHALL use PostgreSQL 19 through `pgx`, one database per hub. Migrations SHALL be embedded SQL files
under `internal/hub/store/migrations`, applied in name order on open under an advisory lock (so a hub and the
management CLI never race on the schema), each in its own transaction, and recorded in `schema_migrations`.

#### Scenario: A hub and the management CLI opening the store at once do not race on the schema
- **WHEN** a hub and the management CLI both open the store around the same time
- **THEN** migrations apply under an advisory lock that serializes them
- **AND** each migration applies in its own transaction
