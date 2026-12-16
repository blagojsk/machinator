## Why

The owner, 2026-11-09: "Lets make pushing a tag the standard for releases" (`standards/ci.md`). `master-build.yml`
verified and released on every push to `master`: a full sharded verify per merge, about 20 billed minutes each, and
a merge carrying a `feat:` or `fix:` was a release whether or not anyone meant one.

## What Changes

- `release.yml` cuts a release only for a pushed `vX.Y.Z` tag on `master`: it refuses a tag off `master` or one
  already released, calls `verify.yml` on the tagged commit, and only then runs goreleaser.
- `../standards/scripts/next-version.sh --push` works the next version out from the commits, by the same table, and
  pushes the tag, so cutting a release stays one action.
- `master-build.yml` is a health check: nightly when `master` moved since its last good run, and on dispatch. It
  cuts nothing.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: what cuts a release, and when `master` is verified.

## Impact

`.github/workflows/{master-build,release,verify}.yml`, `.goreleaser.yaml`'s comment, `README.md`. The first pushed
tag after this merges is `release.yml`'s first run.
