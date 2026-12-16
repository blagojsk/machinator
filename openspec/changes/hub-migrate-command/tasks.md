## 1. Migrate before the swap

- [ ] 1.1 `machinator hub migrate` applies the embedded migrations, each in its own transaction, under the existing
      advisory lock, and exits non-zero on failure. Verified by a Go test against the test Postgres: a fresh
      database ends at the latest migration, a failing migration leaves the earlier ones applied, and a second run
      applies nothing.

## 2. Ritual and archive

- [ ] 2.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `openspec validate --all --strict
      --no-interactive`, through `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. Verified by
      the gate record on the pull request.
- [ ] 2.2 Archive this change in the commit that finishes it. Verified by `make specs-check`.
