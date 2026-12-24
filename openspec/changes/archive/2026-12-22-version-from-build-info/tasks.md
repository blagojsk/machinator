## 1. Version from build info

- [x] 1.1 `internal/cli` reads its version from `debug.ReadBuildInfo`; `TestBuildVersion` covers a clean tag,
  `+dirty`, a pseudo-version and no VCS information.
- [x] 1.2 No `-X` in `.goreleaser.yaml` or the `Makefile`, `-trimpath` on every build, `/.claude/worktrees/`
  ignored; proven by a release-mode goreleaser build of a tagged throwaway clone.
- [x] 1.3 A pseudo-version or `+dirty` answered by a hub or an agent matches no release tag: tests of the release
  list, `fleet update` and `NormalizeVersion`.

## 2. Release check

- [x] 2.1 `.github/scripts/check-build-info.sh` on both goreleaser builds; `test-check-build-info.sh`, run by
  `goreleaser-check`, covers a clean tagged build, a dirty tree, a wrong commit, a missing `-trimpath` and a build
  without the hook.
- [x] 2.2 The failure for a `v2.0.0` tag on a module path without `/v2` names that cause; same test.

## 3. Record

- [x] 3.1 Archive this change with its release delta in the commit that ships it.
