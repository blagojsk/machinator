## Why

The shared rules (standards 2026.12.10, `.claude/rules/gates.md` "Releases") now say a merge into master cuts the
release: the release workflow versions the merge from its conventional commits, tags it and publishes it, so the
owner's green light for a merge is also the yes to its release. machinator's `release.yml` still runs only on a
pushed tag, so v0.28.0 needed a tag pushed by hand after three merges. machinator is the first repository to
make this change, so it is the pilot the rule's "pilot first" asks for.

## What Changes

- `release.yml` also runs on every push to `master`. Its first job runs
  `standards/scripts/next-version.sh --at "$GITHUB_SHA" --push` with the workflow's own token, which tags the pushed
  commit; the same run then builds that tag with goreleaser. A tag pushed by `GITHUB_TOKEN` starts no workflow, so
  nothing runs twice.
- Exit 3 with nothing printed (a merge of only `ci`, `docs`, `chore`, `test`, `style` or `build` commits, none with
  `Release-As:`) ends the run green with no release. Exit 3 naming a tag builds that tag if it has no release yet
  and ends green otherwise. Any other failure fails the run. The decision lives in a script with a local test.
- Every run shares one `concurrency` group without cancel-in-progress, so two merges never compute one version.
- A tag pushed by hand still starts the same build, for a merge whose run could not tag.
- The tag job needs `contents: write`; no personal token is added.

## Status

Built and archived with its code on `batch/housekeeping` (#163), 2026-12-11. Planned as batch 0 of the
roadmap (owner, 2026-12-11: "Proposed order"). The first merge's own run, the tag it pushes and the release it
publishes, is checked after the merge and reported on #163.

## Impact

`.github/workflows/release.yml`, a new `.github/scripts/release-tag.sh` with its test, the `release` spec
(renamed requirement, the versioning table) and README.md. No Go code, no migration, no dependency.
