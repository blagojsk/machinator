## MODIFIED Requirements

### Requirement: One test tier

The whole project SHALL be exercised by one tier: `go test -race ./...`, run locally; CI runs it for every package
but `internal/e2e`. There is no coverage floor; the manual
run described for a hub and an agent against a scratch database is the only check against a real Linux host.

#### Scenario: Running the whole suite

- **WHEN** a change is verified before a commit or a suggestion
- **THEN** `go test -race -count=1 ./...` is the command that exercises the whole project

### Requirement: internal/e2e drives the whole system in one process

`internal/e2e` SHALL start a hub and an agent in one process, with fake collectors, and SHALL drive a report, a
diff, an event, a command and its result through the real HTTP path, and — in a second pass over the same
wiring, in the hosted mode — a sign-up, a plan limit, a lapse and the reopening.

It SHALL NOT run in CI. Before a pull request is marked ready, its author SHALL run `go test -race -count=1
./internal/e2e` on the change and name that run and its result in the pull request body (owner, 2026-11-09).

#### Scenario: The self-hosted end-to-end pass runs

- **WHEN** `internal/e2e` runs its first pass
- **THEN** a report, a diff, an event, a command and its result are driven through the real HTTP path between
  the in-process hub and agent

#### Scenario: The hosted-mode end-to-end pass runs

- **WHEN** `internal/e2e` runs its second pass over the same wiring in the hosted mode
- **THEN** a sign-up, a plan limit, a lapse and the reopening are driven through the real HTTP path
