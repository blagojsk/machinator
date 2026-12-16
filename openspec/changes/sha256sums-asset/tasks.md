## 1. Publish both names

- [ ] 1.1 Settle how the second name is attached before anything is built: goreleaser writes one checksum file, so
      either `checksum.name_template` becomes `SHA256SUMS` and a step of `release.yml` uploads its copy under the
      old name with `gh release upload`, or the reverse. Verified by the choice written here with the reason, and
      by `goreleaser check`.
- [ ] 1.2 `.goreleaser.yaml` and `release.yml` publish `SHA256SUMS` and `machinator_<version>_checksums.txt` with the
      same bytes. Verified by `make goreleaser-check`, by `.github/scripts/check-goreleaser.sh` failing on a fixture
      that drops either name, and by `actionlint` in `make ops`.
- [ ] 1.3 `released()` in `.github/scripts/release-tag.sh` counts a release whole with the three archives and
      `SHA256SUMS` or the old name. Verified by `.github/scripts/test-release-tag.sh`: a release with only the old
      name is `yes`, one with only `SHA256SUMS` is `yes`, one with neither is `partial`.

## 2. Readers try `SHA256SUMS`, then the old name

- [ ] 2.1 `internal/hub/release.fetchBinary` looks up `SHA256SUMS` and, when the release has no such asset, the old
      name; a release with neither answers `ErrNotFound` naming both. Verified by `internal/hub/release` tests
      against `httptest`: a release with only the new name, only the old, both (the new one is read) and neither.
- [ ] 2.2 `deploy/install.sh` `download_release` does the same on the token, public and `--source` paths. Verified
      by `deploy/install_binary_test.sh` with a stubbed download for each of the four cases, in `make install-check`,
      and by `deploy/install_test.sh` on the OrbStack machine, which the gate does not run.
- [ ] 2.3 The `release` spec and the README name `SHA256SUMS`. Verified by `make specs-check`.

## 3. Retire the old name

- [ ] 3.1 After the first release with both names, read it: `gh release view <tag> --json assets`. Verified by both
      names listed and `cmp` of the two downloads.
- [ ] 3.2 The owner says when `machinator_<version>_checksums.txt` stops being published: not before every hub the owner
      knows of runs a release from this change. Verified by the owner's words quoted in
      the pull request that removes it.
- [ ] 3.3 Archive this change in the commit that finishes 1 and 2; 3.2 becomes its own change. Verified by
      `make specs-check`.
