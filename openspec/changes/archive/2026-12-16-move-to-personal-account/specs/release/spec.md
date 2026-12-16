## REMOVED Requirements

### Requirement: Deploying a release to a host
**Reason**: Hosting a deployment of machinator is operated outside this repository. The workflow that deployed a release
is no longer in this repository.
**Migration**: `deploy/install.sh` installs a release on any host; the release's archives and checksums are unchanged.

### Requirement: Deploy secrets live on the prod environment alone
**Reason**: Hosting a deployment of machinator is operated outside this repository.
**Migration**: None; this repository holds no deploy secret and no deploy key.

### Requirement: A release is rehearsed locally before it is deployed to prod
**Reason**: Hosting a deployment of machinator is operated outside this repository.
**Migration**: None; `make check` is the gate for this repository's own changes.

## MODIFIED Requirements

### Requirement: The published release image

`.goreleaser.yaml` SHALL build and publish two images from the same release: the combined
`ghcr.io/blagojsk/machinator` image, which both `install.sh hub` and the systemd-unit path pull from, and
the separate `ghcr.io/blagojsk/machinator-agent` image, built from `Dockerfile.agent`, for container-first
hosts. Both SHALL be built for linux/amd64 and linux/arm64, one image per architecture joined into its own
multi-arch manifest tagged `<version>` and `latest`, and both SHALL carry the version of the same release, so
the agent image's version cannot drift from the hub's.

#### Scenario: A container-first host needs the agent image

- **WHEN** an operator needs `machinator-agent` for a container-first host
- **THEN** they pull `ghcr.io/blagojsk/machinator-agent:<version>` (or `:latest`), because
  `.goreleaser.yaml` publishes it from the same release as the combined image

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

### Requirement: One local gate runs every check

`make check` SHALL run every quality gate, and no workflow SHALL run one on a push, a pull request or a schedule (owner,
2026-11-09: "lets move all quality check away from github and towards local"). It SHALL run `gofmt -l .`, `go vet
./...`, `staticcheck ./...` (a pinned install, on the darwin and the linux build), `go build ./...`, `govulncheck ./...`
(a pinned install, on the darwin and the linux build), `make install-check`, `go test -race -count=1 -timeout 25m ./...`
with `internal/e2e` included, `make specs-check`, shellcheck over the deploy scripts and `.github/scripts`, actionlint,
`make release-lookup`, `make columns` (`standards/scripts/check-columns.sh`,
which fails a line over 120 characters that the branch adds or changes, in files no formatter owns; a Markdown table row
is exempt). The tests SHALL run on a `postgres:18-alpine` container with its data
on tmpfs, named `machinator-gate-pg-<slot>` and published on `127.0.0.1:<32000 + slot>`, where the slot comes from the
tree's path, reached through `MACHINATOR_TEST_DATABASE_URL` and removed with its volume afterwards. Its quick checks
(`gofmt -l .`, `go vet`, `staticcheck`, `make specs-check`, shellcheck, actionlint, `make release-lookup` and `make
columns`) run first, outside the lock, so a branch that fails one does not wait in the queue; `make
quick` SHALL run them alone and exit before the heavy part. The heavy part (`go build`, `govulncheck`, `make
install-check` and the tests) then runs through `standards/scripts/gate-lock.sh`, whose one lock is shared by every
repository on the machine, so one heavy gate runs per machine at a time.

#### Scenario: A step fails

- **WHEN** any step of `make check` fails
- **THEN** it stops with a non-zero exit and the branch is not offered for the owner's green light

#### Scenario: Two trees run the gate

- **WHEN** two worktrees run `make check`
- **THEN** each uses its own Postgres container and port

### Requirement: Workflow and release-tooling layout

The repository SHALL hold one workflow in `.github/workflows`, `release.yml`, plus `.goreleaser.yaml` at
the repository root. Every third-party action SHALL be pinned by
commit SHA with a version comment. There SHALL be no Dependabot configuration: a version update would be a pull
request no gate ran on, so a dependency update is a branch like any other.

#### Scenario: A third-party action is pinned

- **WHEN** a workflow references a third-party GitHub Action
- **THEN** the reference is a commit SHA with a version comment, not a mutable tag

#### Scenario: One workflow releases

- **WHEN** the files in `.github/workflows` are listed
- **THEN** it is `release.yml` alone

### Requirement: Versioning is semantic and derived from commits

Versioning SHALL be semantic and derived from the commits since the last tag — nothing stores a version; the
tag is the version. The strongest signal since the last tag SHALL win, and a `Release-As:` footer (the whole tag,
such as `Release-As: v1.0.0`) in a commit body is how the owner chooses a version, including the first one: with no
version tag yet, such a footer SHALL set the first version:

| In the commits since the last tag | Bump |
| --- | --- |
| `BREAKING CHANGE` in a body, or `!` after the type | **major** |
| a `feat:` | **minor** |
| a `fix:`, `perf:` or `refactor:` | **patch** |
| only `ci:`, `docs:`, `chore:`, `test:`, `style:`, `build:` | **no release** |

#### Scenario: Mixed commit types since the last tag

- **WHEN** the commits since the last tag include both a `fix:` and a `feat:`
- **THEN** the strongest signal wins and the bump is **minor**

#### Scenario: Only non-releasing commit types since the last tag

- **WHEN** every commit since the last tag is `ci:`, `docs:`, `chore:`, `test:`, `style:` or `build:`
- **THEN** there is no release

#### Scenario: A first version the owner chose

- **WHEN** the repository has no version tag yet and a commit carries `Release-As: v0.34.0`
- **THEN** the version is `v0.34.0`
