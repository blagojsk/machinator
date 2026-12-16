## Why

PR Check's four test shards bill about 17 job-minutes a run, and three packages are most of it: `hub/store` 254 s,
`hub/api` 198 s, `hub` 165 s (run 42375832475). Every test creates a database and applies every migration
(`storetest.Open`), so the time goes to the database's disk I/O.

## What Changes

- Each shard's `postgres:18-alpine` service keeps its data directory on tmpfs (`--tmpfs /var/lib/postgresql`).
  Locally, `go test -race -count=1 ./internal/hub/store/ ./internal/hub/api/` took 74 s against a disk-backed
  container and 39 s against a tmpfs one (2026-11-09).
- Nothing in the tests changes: the database is thrown away after each run either way.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: the verify workflow's test database is on tmpfs.

## Impact

`.github/workflows/verify.yml`.
