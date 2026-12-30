## Status

Planned 2026-12-14, from the standards 2026.12.14 conform pass. Nothing is built. It was planned instead of built on the
conform branch because it changes Go code (so the merge is a release) and the release pipeline, and the published
release cannot be exercised locally. The owner decides when the old name stops being published (task 3.2). The rule that
asked for the new name was removed with the move to one rule file, so before this is built the owner decides whether it
is still wanted.

## Why

A release's checksum asset is called `SHA256SUMS` by common practice. machinator
publishes `machinator_<version>_checksums.txt` (`.goreleaser.yaml`), and three readers in this repository ask for that
name:

| Reader | Where | Reads a release when |
| --- | --- | --- |
| the hub | `internal/hub/release` (`fetchBinary`) | an agent is updated to a version, and `machinator hub update` |
| the installer | `deploy/install.sh` (`download_release`) | a host is installed or upgraded |
| the release workflow | `.github/scripts/release-tag.sh` (`released`) | deciding whether a tag's release is whole |

An agent never reads the asset: it takes its binary from its hub with the hub's own SHA-256 header (`agent` spec).

**Why a plain rename breaks.** The readers that matter are the ones already installed. A hub at v0.31.0 asked to
update itself or an agent to the first renamed release looks up `machinator_<new>_checksums.txt`, finds no such
asset and stops. Changing the reader in the new release cannot help, because the old reader is the one that runs.

## What Changes

- **Both names are published, with the same bytes**: `SHA256SUMS` and `machinator_<version>_checksums.txt`, from
  the first release of this change until the owner retires the old name. Old readers keep working on new releases.
- **Every reader asks for `SHA256SUMS` first and falls back to the old name** when the release has none, so a new
  hub or installer still installs a release from before this change (`--version v0.31.0`, a
  rollback).
- `released()` in `release-tag.sh` counts a release whole with its three archives and either name, so no release
  from before this change reads as partial; the old name's copy is attached before the run ends.
- `install.sh --source` reads `SHA256SUMS` from the directory or URL it is given, falling back to `checksums.txt`.
- `.github/scripts/check-goreleaser.sh` and its fixtures follow the new `checksum.name_template`.

Rejected: **fallback alone**, which leaves every installed hub unable to reach a new release; **both names for one
release only**, which strands a hub that skips that release; **a plain rename with a reinstall of an installed script**,
which fixes one installation and no other.

## Capabilities

### Modified Capabilities

- `release`: the checksum asset's two names and the order readers try them in, as a new requirement.

## Relationship to other changes

- `version-from-build-info` (PR #181) edits `.goreleaser.yaml`, its check and the `release` spec; whichever lands
  second merges the other's lines.

## Impact

`.goreleaser.yaml`, `release.yml`, `.github/scripts/release-tag.sh` and `check-goreleaser.sh` with their tests and
fixtures, `internal/hub/release`, `deploy/install.sh`, `deploy/install_test.sh` and the `release` spec. No migration, no
dependency.
