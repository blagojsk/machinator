## 1. Local gate

- [x] 1.1 `make check` runs every step `verify.yml` ran, `internal/e2e` included, plus shellcheck and actionlint.
  Verified by a full `make check` on the branch.

## 2. GitHub

- [x] 2.1 Remove `verify.yml`, `pr-check.yml`, `master-build.yml` and `dependabot.yml`; `release.yml` builds without
  tests. Verified by `actionlint`.
- [x] 2.2 `openspec validate --all --strict --no-interactive` and `make specs-check`. Verified by running them.
