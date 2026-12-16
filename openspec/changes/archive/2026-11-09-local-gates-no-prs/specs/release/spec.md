## REMOVED Requirements

### Requirement: The reusable verify workflow
**Reason**: GitHub runs no quality check (owner, 2026-11-09); `verify.yml` is gone.
**Migration**: `make check` runs every step it ran, `internal/e2e` included.

### Requirement: Pull request verification
**Reason**: No workflow runs on a pull request; a pull request is for transparency only (owner, 2026-11-09).
**Migration**: `make check` before the owner's green light.

### Requirement: Master build is a nightly health check
**Reason**: Master only takes branches whose `make check` passed with master merged in.
**Migration**: `make check` before the owner's green light.

## ADDED Requirements

### Requirement: One local gate runs every check

`make check` SHALL run every quality gate, and no workflow SHALL run one on a push, a pull request or a schedule
(owner, 2026-11-09: "lets move all quality check away from github and towards local"). It SHALL run `gofmt -l .`,
`go vet ./...`, `go build ./...`, `make install-check`, `go test -race -count=1 -timeout 25m ./...` with
`internal/e2e` included, `make specs-check`, shellcheck over the deploy scripts and actionlint. The tests SHALL run on
a `postgres:18-alpine` container with its data on tmpfs, named `machinator-gate-pg-<slot>` and published on
`127.0.0.1:<32000 + slot>`, where the slot comes from the tree's path, reached through
`MACHINATOR_TEST_DATABASE_URL` and removed with its volume afterwards. It runs through
`../standards/scripts/gate-lock.sh`, so one heavy gate runs per machine at a time.

#### Scenario: A step fails

- **WHEN** any step of `make check` fails
- **THEN** it stops with a non-zero exit and the branch is not offered for the owner's green light

#### Scenario: Two trees run the gate

- **WHEN** two worktrees run `make check`
- **THEN** each uses its own Postgres container and port

### Requirement: A branch merges only on the owner's green light

A branch SHALL merge into `master` only on the owner's explicit green light in chat for that branch at that commit,
asked for once `make check` passes on it with `master` merged in. Each branch has a pull request for transparency
only: it is a draft while the work goes on, no workflow runs on it, and its body carries the change and the gate's
evidence (owner, 2026-11-09).

#### Scenario: A new commit after the green light

- **WHEN** a commit lands on a branch after the owner's green light
- **THEN** the branch needs a new green light before it merges

## MODIFIED Requirements

### Requirement: Workflow and release-tooling layout

The repository SHALL hold three workflows in `.github/workflows` — `release.yml`, `deploy-hub-prod.yml` and
`deploy-hub-test.yml` — plus `.goreleaser.yaml` at the repository root. Every third-party action SHALL be pinned by
commit SHA with a version comment. There SHALL be no Dependabot configuration: a version update would be a pull
request no gate ran on, so a dependency update is a branch like any other.

#### Scenario: A third-party action is pinned

- **WHEN** a workflow references a third-party GitHub Action
- **THEN** the reference is a commit SHA with a version comment, not a mutable tag

### Requirement: A pushed tag cuts the release
A release SHALL be cut only by `release.yml`, on a pushed `vX.Y.Z` tag. It SHALL refuse a tag that is not on
`master` or is already released, and SHALL then run `goreleaser release --clean` (`goreleaser/goreleaser-action`)
against `.goreleaser.yaml`, running no tests: `make check` ran every gate before the merge. The tag SHALL be the
one `../standards/scripts/next-version.sh` derives from `git log` since the last `v*` tag; with `--push` it tags
`origin/master` and pushes the tag.

#### Scenario: The computed tag already exists

- **WHEN** a pushed tag is one that is already released
- **THEN** `release.yml` refuses to proceed and does not run `goreleaser`

#### Scenario: A tag off master

- **WHEN** a `vX.Y.Z` tag is pushed on a commit that is not on `master`
- **THEN** `release.yml` fails before it builds or publishes anything

### Requirement: Release artifacts

A cut release SHALL produce linux/amd64, linux/arm64 and darwin/arm64 binaries stamped with the version through
`internal/cli.version`; a `machinator_<version>_<os>_<arch>.tar.gz` archive per target plus a checksums file; a
changelog grouped by commit type; a GitHub Release on the tag; and a multi-arch Docker image at
`ghcr.io/blagojsk/machinator` tagged `<version>` and `latest`, built from the root `Dockerfile`
(distroless, `ARG TARGETARCH`, the binary the only thing it carries) — the same `Dockerfile` that `make linux`
feeds for a local `docker build --build-arg TARGETARCH=<arch> .`.

`make check` SHALL execute the test suite on the machine that runs it, darwin/arm64 on the owner's Mac, so the
linux/amd64 and linux/arm64 binaries SHALL be built and stamped by a release but never executed by the gate, and
darwin/amd64 SHALL NOT be built at all: `.goreleaser.yaml`'s `darwin` build names `arm64` only, because darwin is a
development target and no hub or agent environment runs it. What a cross-compiled target is therefore evidence of
is that it compiles, which is not the same claim as that its tests pass.

#### Scenario: A release is cut

- **WHEN** `release.yml` runs for a pushed tag on `master`
- **THEN** `goreleaser release --clean` produces the linux/amd64, linux/arm64 and darwin/arm64 binaries, one
  tarball and checksums file per target, a changelog grouped by commit type, a GitHub Release on the tag, and
  the multi-arch image at `ghcr.io/blagojsk/machinator` tagged `<version>` and `latest`

#### Scenario: A cross-compiled target is built but not tested

- **WHEN** a release produces the linux binaries
- **THEN** each is stamped with the version and published, and the gate executed the test suite on the machine
  that ran it, having run it on neither linux target
- **AND** no darwin/amd64 binary is produced, because `.goreleaser.yaml` does not build one
