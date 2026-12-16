## Why

The owner, 2026-11-09: "completely remove running e2e in CI" (`standards/ci.md`, "End-to-end suites"), and for
machinator, take `internal/e2e` out of CI. It ran in one of the four `go test` shards on every verify.

## What Changes

- `verify.yml`'s shards take `go list ./...` without `internal/e2e`. `go vet ./...` still compiles it.
- `CLAUDE.md` and the specs say to run `go test -race -count=1 ./internal/e2e` locally before a pull request is marked
  ready, and to name that run in its body.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: what the verify shards run.
- `testing`: where `internal/e2e` runs.

## Impact

`.github/workflows/verify.yml`, `CLAUDE.md`. One package less in one shard.
