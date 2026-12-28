## Status

Built 2026-12-28.

## Why

The local gate looks for known vulnerabilities in the Go modules alone, and only when it runs. The owner turned on
GitHub's free security checks for the public repository (2026-12-27); this adds the one that needs a workflow file, so a
pull request that brings in a vulnerable package is stopped before it merges.

## What Changes

- `dependency-review.yml` runs on every pull request and fails one that brings in a package with a known vulnerability,
  one that only the tests or the build use included.
- The rules name GitHub's security checks beside the local gate, and the ask for the green light names a failed one.

## Capabilities

### Modified Capabilities

- `release`: a second workflow, which publishes nothing, and what a merge needs.

## Impact

No release, no change to the binaries or the image. A pull request can fail with no change of its own, when a
vulnerability in what it brings in becomes known later.
