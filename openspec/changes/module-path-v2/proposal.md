## Status

In progress since 2027-01-02. The line in `go.mod` waits for the owner's yes.

## Why

The merge of the removal of every act called for v2.0.0. Go stamps a `v2` tag only on a module whose path ends in `/v2`,
so the release's own check refused the build: the binary answered `1.0.1-0.…`. The tag v2.0.0 exists and has no release.
Nothing looked at the path before the merge.

## What Changes

- The module path becomes `github.com/blagojsk/machinator/v2`, in `go.mod` and in every import. No behaviour changes.
- `check-module-path.sh` joins `make quick`: it takes the version a merge of the commit would release and fails when the
  module path does not carry its major version.
- The removal is published as v2.0.1: a fix is a new version, and v2.0.0 stays a tag without a release.

## Impact

- `go.mod`, the imports of every Go file, `Makefile`, `.github/scripts/`, and the documents that name the import path.
- `go install github.com/blagojsk/machinator/v2@latest` is the path from here on; the old one ends at v1.0.0.
- Risk: low in behaviour, and checked as high, since it touches every file and is what gets published.
