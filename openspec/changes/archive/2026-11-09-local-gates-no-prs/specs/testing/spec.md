## REMOVED Requirements

### Requirement: A fresh database per store-backed test
**Reason**: Its scenarios named CI; restated as "Each store-backed test gets a fresh database".
**Migration**: None; `storetest` is unchanged.

## ADDED Requirements

### Requirement: Each store-backed test gets a fresh database

Every package that needs a store SHALL get one from `storetest.Open(t)`: a fresh database created for the test
on a PostgreSQL 18 server and dropped afterwards. The server SHALL be `MACHINATOR_TEST_DATABASE_URL` when set
(`make check` sets it to a container of the tree's own), else a Docker container named `machinator-test-postgres`
that `storetest.Main` starts once and leaves running.

#### Scenario: The gate's server

- **WHEN** `MACHINATOR_TEST_DATABASE_URL` is set
- **THEN** `storetest.Open(t)` creates the test's fresh database on that server and drops it afterwards

#### Scenario: A package run with no server named

- **WHEN** `MACHINATOR_TEST_DATABASE_URL` is not set
- **THEN** `storetest.Main` starts the `machinator-test-postgres` Docker container once, leaves it running, and
  `storetest.Open(t)` creates the test's fresh database on it

## MODIFIED Requirements

### Requirement: One test tier

The whole project SHALL be exercised by one tier: `go test -race ./...`, run locally; `make check` runs it for every
package, `internal/e2e` included. There is no coverage floor; the manual run described for a hub and an agent
against a scratch database is the only check against a real Linux host.

#### Scenario: Running the whole suite

- **WHEN** a change is verified before a commit or a suggestion
- **THEN** `go test -race -count=1 ./...` is the command that exercises the whole project

### Requirement: internal/e2e drives the whole system in one process

`internal/e2e` SHALL start a hub and an agent in one process, with fake collectors, and SHALL drive a report, a
diff, an event, a command and its result through the real HTTP path, and — in a second pass over the same
wiring, in the hosted mode — a sign-up, a plan limit, a lapse and the reopening.

It SHALL NOT run on GitHub; `make check` runs it with every other package (owner, 2026-11-09).

#### Scenario: The self-hosted end-to-end pass runs

- **WHEN** `internal/e2e` runs its first pass
- **THEN** a report, a diff, an event, a command and its result are driven through the real HTTP path between
  the in-process hub and agent

#### Scenario: The hosted-mode end-to-end pass runs

- **WHEN** `internal/e2e` runs its second pass over the same wiring in the hosted mode
- **THEN** a sign-up, a plan limit, a lapse and the reopening are driven through the real HTTP path
