## 1. Dependency review

- [x] 1.1 `.github/workflows/dependency-review.yml`, with no permission but to read. Verified by actionlint in
      `make quick` and by its run on the pull request.
- [x] 1.2 It fails on a package that only the tests use. Verified with the same file in `blagojsk/payments`, on a draft
      that added commons-text 1.9 in test scope.
- [x] 1.3 `.claude/rules/gates.md`, `.claude/rules/core.md` and the `green-light` skill name the security checks.
      Verified by reading them against the workflow and the release specification.
- [x] 1.4 The ritual: `make check` on the branch, then `openspec validate --all --strict`.
