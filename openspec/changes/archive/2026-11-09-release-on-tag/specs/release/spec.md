## RENAMED Requirements

- FROM: `### Requirement: Master build and release cut`
- TO: `### Requirement: Master build is a nightly health check`

- FROM: `### Requirement: Master build derives, guards, and cuts the tag`
- TO: `### Requirement: A pushed tag cuts the release`

## MODIFIED Requirements

### Requirement: Workflow and release-tooling layout

The repository SHALL hold six workflows in `.github/workflows`, plus `.goreleaser.yaml` and
`.github/dependabot.yml` at the repository root. Every third-party action SHALL be pinned by commit SHA with a
version comment. Dependabot SHALL keep `gomod` and `github-actions` dependencies current on a weekly schedule.

#### Scenario: A third-party action is pinned

- **WHEN** a workflow references a third-party GitHub Action
- **THEN** the reference is a commit SHA with a version comment, not a mutable tag

### Requirement: Master build is a nightly health check
`master-build.yml` SHALL call `verify.yml` nightly when `master`'s head differs from the head of its last successful
run, and on every `workflow_dispatch`, without cancelling in-flight runs. It SHALL cut nothing, and no workflow
SHALL run `verify.yml` on a push to `master`.

#### Scenario: A push to master lands with no releasable commit

- **WHEN** a commit lands on `master`, whatever its type
- **THEN** no workflow runs and nothing is cut; the next nightly `master-build.yml` verifies it

#### Scenario: A night on which master did not move

- **WHEN** `master-build.yml`'s schedule fires and `master`'s head is the head its last successful run verified
- **THEN** it does not call `verify.yml`

### Requirement: A pushed tag cuts the release
A release SHALL be cut only by `release.yml`, on a pushed `vX.Y.Z` tag. It SHALL refuse a tag that is not on
`master` or is already released, SHALL then call `verify.yml` on the tagged commit, and only if that passes SHALL
run `goreleaser release --clean` (`goreleaser/goreleaser-action`) against `.goreleaser.yaml`. The tag SHALL be the
one `../standards/scripts/next-version.sh` derives from `git log` since the last `v*` tag; with `--push` it tags
`origin/master` and pushes the tag.

#### Scenario: The computed tag already exists

- **WHEN** a pushed tag is one that is already released
- **THEN** `release.yml` refuses to proceed and does not verify or run `goreleaser`

#### Scenario: A tag off master

- **WHEN** a `vX.Y.Z` tag is pushed on a commit that is not on `master`
- **THEN** `release.yml` fails before it verifies, builds or publishes anything

### Requirement: Release artifacts

A cut release SHALL produce linux/amd64, linux/arm64 and darwin/arm64 binaries stamped with the version through
`internal/cli.version`; a `machinator_<version>_<os>_<arch>.tar.gz` archive per target plus a checksums file; a
changelog grouped by commit type; a GitHub Release on the tag; and a multi-arch Docker image at
`ghcr.io/blagojsk/machinator` tagged `<version>` and `latest`, built from the root `Dockerfile`
(distroless, `ARG TARGETARCH`, the binary the only thing it carries) — the same `Dockerfile` that `make linux`
feeds for a local `docker build --build-arg TARGETARCH=<arch> .`.

CI SHALL execute the test suite on linux/amd64 alone — every job in `verify.yml` runs on `ubuntu-latest` — so
the linux/arm64 and darwin/arm64 binaries SHALL be built and stamped by a release but never executed by CI,
and darwin/amd64 SHALL NOT be built at all: `.goreleaser.yaml`'s `darwin` build names `arm64` only, because
darwin is a development target and no hub or agent environment runs it. What a cross-compiled target is
therefore evidence of is that it compiles, which is not the same claim as that its tests pass.

#### Scenario: A release is cut

- **WHEN** `release.yml` runs for a pushed tag whose verify passed
- **THEN** `goreleaser release --clean` produces the linux/amd64, linux/arm64 and darwin/arm64 binaries, one
  tarball and checksums file per target, a changelog grouped by commit type, a GitHub Release on the tag, and
  the multi-arch image at `ghcr.io/blagojsk/machinator` tagged `<version>` and `latest`

#### Scenario: A cross-compiled target is built but not tested

- **WHEN** a release produces the linux/arm64 and darwin/arm64 binaries
- **THEN** each is stamped with the version and published, and CI has executed the test suite on linux/amd64
  alone, on `ubuntu-latest`, having run it on neither of those two targets
- **AND** no darwin/amd64 binary is produced, because `.goreleaser.yaml` does not build one
