## Why

Owner, 2026-11-09: "lets move all quality check away from github and towards local. On Github we only build
releases. And no need for PRs any more. Once a new branch passes all quality gates and can go to prod, explicit green
light allows it to be merged into master." Then: "lets do PRs just for the sake of transparency, but no action
mintues spent on them". The standard is `../standards/gates.md`. It builds on `verify.yml`'s jobs, which `make check`
now runs on the developer's machine.

## What Changes

- **BREAKING (process):** GitHub runs no quality check. A branch's pull request is for transparency only, no workflow
  runs on it, and the branch merges only on the owner's green light once `make check` passes.
- `make check` runs `gofmt -l .`, `go vet ./...`, `go build ./...`, `make install-check`, `go test -race -count=1
  ./...` with `internal/e2e` included on a throwaway Postgres named and ported from the tree's path, `make
  specs-check`, shellcheck and actionlint.
- `verify.yml`, `pr-check.yml`, `master-build.yml` and `.github/dependabot.yml` are removed. `release.yml` builds and
  publishes a tag's release and runs no tests. The deploy workflows stay.
- No command kind, tool, route, table or migration is added.

## Capabilities

### Modified Capabilities

- `release`: the verify, pull-request and master-build requirements go; the layout loses Dependabot; the release runs
  no tests; the local gate and the green-light merge are added.
- `testing`: `make check` runs every package, `internal/e2e` included, on a Postgres of its own.

## Impact

`.github/`, `Makefile`, `CLAUDE.md`.

## Status

Built on `claude/local-gates`; waits for the owner's green light to merge.
