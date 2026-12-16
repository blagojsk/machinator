## 1. Workflow

- [x] 1.1 `release.yml`: `on: push` for `branches: [master]` and the `vX.Y.Z` tags; one `concurrency` group for
      every run (`release`), `cancel-in-progress: false`. Verified by `actionlint` in `make quick`.
- [x] 1.2 `.github/scripts/release-tag.sh`: the decision the tag job makes, separate from the workflow so it is
      tested. On a master push it runs `standards/scripts/next-version.sh --at <sha> --push` and prints one of
      `build <tag>`, `skip` or fails: exit 0 with a tag → `build <tag>`; exit 3 with nothing printed → `skip`;
      exit 3 naming a tag → `build <tag>` when that tag has no release yet, `skip` when it has one; any other
      exit → the script fails. On a tag push it keeps today's checks (on master, not released) and prints
      `build <tag>` or fails. The release lookup and `next-version.sh` are reached through variables the test
      replaces. Verified by `.github/scripts/test-release-tag.sh`, run by `make quick` beside
      `test-newest-release.sh`, over a fake `next-version.sh` and a fake release lookup: feat (build), chore only
      (skip), exit 3 naming an unreleased tag (build), exit 3 naming a released tag (skip), exit 1 (fails), a tag
      push off master (fails), a released tag push (fails). Each case fails against a script that always prints
      `build`.
- [x] 1.3 The tag job: checkout with `fetch-depth: 0` and the token persisted (this job only; the build job keeps
      `persist-credentials: false` where it has it today), `git config user.name github-actions[bot]` and
      `user.email 41898282+github-actions[bot]@users.noreply.github.com` before tagging, `contents: write` for
      this job, and `set -euo pipefail` around a script whose own exit is 0 for `skip`. Verified by `actionlint` and
      by reading the job. The batch's own merge run is a follow-up, checked after the merge and reported on #163.
- [x] 1.4 The build job runs only on `build <tag>` and checks out that tag, not `github.ref`. Verified as 1.3.

## 2. Spec and README

- [x] 2.1 The `release` spec: "A pushed tag cuts the release" is renamed "A merge into master cuts the release"
      and modified as the delta says; the "Versioning is semantic" no-release row and its scenario gain `build:`,
      and a `Release-As:` footer is named as what the owner uses to choose a version. Verified by
      `openspec validate --all --strict --no-interactive`.
- [x] 2.2 README.md: "Every pushed `vX.Y.Z` tag on `master` cuts a release" says a merge into master cuts it, a
      hand-pushed tag being the fallback. Verified by reading it.

## 3. Ritual

- [x] 3.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`; no tool was added, so no recount.
