## Status

Built 2026-12-22 (blagojsk/machinator#4). The `CLAUDE.md` edit below is not in this change: it waits for the owner's
yes, since `CLAUDE.md` holds the rule it changes.

## Why

`.claude/rules/go.md` says a binary's version comes from Go's VCS stamping (`debug.ReadBuildInfo`), not `-X`, and
that the release fails unless `go version -m` shows the tag, its commit and a clean tree. machinator still set
`internal/cli.version` with `-X` in `.goreleaser.yaml` and in the `Makefile`, and nothing checked the binary.

## What Changes

- `internal/cli` answers its version from `debug.ReadBuildInfo`: the main module's version as Go stamps it (the tag
  for a clean tagged commit, Go's pseudo-version or `+dirty` form otherwise), without its leading `v`, so a release
  still answers `0.34.0` for `v0.34.0` on `/version` and `machinator version`. A build Go stamps nothing on
  (`(devel)`: `go run`, `go test`, `-buildvcs=false`) answers `dev`, as before. Every `-X` goes.
- `make build` on a tagged checkout now answers the tag without `v`, where `git describe` gave it with one.
- `.goreleaser.yaml` and every `Makefile` build line gain `-trimpath` beside `-ldflags '-s -w'`.
- `.gitignore` ignores `/.claude/worktrees/`, since Go marks a build with untracked files as modified.
- Each goreleaser build runs `.github/scripts/check-build-info.sh` on the binary it built (the tag, its commit,
  `vcs.modified=false`, `-trimpath=true`), so a wrong binary fails the release before anything is published. It
  runs on snapshot builds too, which therefore pass only on a clean tagged commit.
- Go stamps a `v2.0.0` tag on a module path without `/v2` as a pseudo-version, so the first major release above 1
  first moves the module path to `/vN` (a `go.mod` change, on the owner's yes); until then the check names that
  as its cause.
- `CLAUDE.md`'s Versioning section, on the owner's yes, becomes:

  > - The version is Go's VCS stamp, read in `internal/cli` with `debug.ReadBuildInfo`: never set it with `-X` or by
  >   hand. A release answers its tag without the `v`, and fails unless `go version -m` shows the tag, its commit, a
  >   clean tree and `-trimpath` (`.github/scripts/check-build-info.sh`).

## Capabilities

### Modified Capabilities

- `release`: the version of a build comes from build info, not `-X`, and a release checks it.

## Impact

`internal/cli`, `.goreleaser.yaml`, `Makefile`, `.gitignore`, the release spec, `.github/scripts/check-build-info.sh`
with its test. No migration, no dependency; `/version` answers a release in the same form as before.
