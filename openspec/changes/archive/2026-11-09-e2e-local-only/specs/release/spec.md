## MODIFIED Requirements

### Requirement: The reusable verify workflow

`verify.yml` SHALL be reusable (`workflow_call`) under `permissions: contents: read`, and SHALL run the Go checks as
two jobs so the suite finishes inside a runner's timeout. The `go` job SHALL need no database and SHALL run
`gofmt -l .`, `go vet ./...`, `go build ./...`, and `make install-check`, with each step running and reporting
regardless of an earlier step failing. The `test` job SHALL run as a matrix of four shards, each on its own
`postgres:18-alpine` service container, its data directory on tmpfs, reached through `MACHINATOR_TEST_DATABASE_URL`,
and SHALL run `go test -race -count=1 -timeout 25m` over a slice of `go list ./...`, less `internal/e2e`, derived at
run time by a stable, stateless rule (partitioning on each package's line number so a package added later lands in a
shard without editing the workflow), never from a hand-written package list. A shard with no packages in its slice
SHALL report success without running `go test`. A failing shard SHALL NOT stop the other shards from running and
reporting. `internal/e2e` SHALL be in no shard: an end-to-end suite never runs in CI (owner, 2026-11-09), and
`go vet ./...` still compiles it.

#### Scenario: An earlier verify step fails

- **WHEN** `gofmt -l .` reports a formatting failure
- **THEN** `go vet ./...` and `go build ./...` still run and report their own results

#### Scenario: A package is added to the module

- **WHEN** a new package is added anywhere under the module
- **THEN** it is picked up by exactly one of the four shards' `go list ./...` slices the next time `test` runs,
  with no change to the workflow file

#### Scenario: The end-to-end package

- **WHEN** the shards' slices are derived
- **THEN** `internal/e2e` is in none of them

#### Scenario: A shard's slice is empty

- **WHEN** a shard's slice of `go list ./...` has no packages in it
- **THEN** that shard's job reports success without invoking `go test`

#### Scenario: One shard's tests fail

- **WHEN** one of the four `test` shards fails
- **THEN** the other three shards still run to completion and report their own results
