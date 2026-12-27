## MODIFIED Requirements

### Requirement: Each store-backed test gets a fresh database

Every package that needs a store SHALL get one from `storetest.Open(t)`: a fresh database created for the test
on a PostgreSQL 19 server and dropped afterwards. The server SHALL be `MACHINATOR_TEST_DATABASE_URL` when set
(`make check` sets it to a container of the tree's own), else a Docker container named `machinator-test-postgres`
that `storetest.Main` starts once and leaves running. A container of that name on another image SHALL be refused,
naming the command that removes it.

#### Scenario: The gate's server

- **WHEN** `MACHINATOR_TEST_DATABASE_URL` is set
- **THEN** `storetest.Open(t)` creates the test's fresh database on that server and drops it afterwards

#### Scenario: A package run with no server named

- **WHEN** `MACHINATOR_TEST_DATABASE_URL` is not set
- **THEN** `storetest.Main` starts the `machinator-test-postgres` Docker container once, leaves it running, and
  `storetest.Open(t)` creates the test's fresh database on it
