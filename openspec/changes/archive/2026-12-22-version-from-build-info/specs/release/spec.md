## MODIFIED Requirements

### Requirement: Local build parity with CI

`make linux` SHALL cross-compile the two server targets into `dist/` the same way CI's build does. No build SHALL
pass `-X`: the binary SHALL answer its version from `debug.ReadBuildInfo`, the main module's version as Go stamps it
without its leading `v`, and `dev` when Go stamped none.

#### Scenario: Building an untagged checkout

- **WHEN** an operator runs `make build` or `make install` on a checkout whose commit has no tag
- **THEN** the binary answers Go's own pseudo-version for that commit without its leading `v`, with `+dirty` when
  the tree was modified, an untracked file that `.gitignore` does not ignore included

#### Scenario: Building a clean tagged checkout

- **WHEN** an operator runs `make build` on a clean checkout of a tag
- **THEN** the binary answers that tag without its leading `v` (`0.34.0` for `v0.34.0`)

#### Scenario: A build with no VCS information

- **WHEN** the binary is built by `go run`, `go test` or with `-buildvcs=false`
- **THEN** it answers `dev`

### Requirement: Release artifacts

A cut release SHALL produce linux/amd64, linux/arm64 and darwin/arm64 binaries whose build info carries the tag,
its commit and `vcs.modified=false`, built with `-trimpath` and no `-X`; a
`machinator_<version>_<os>_<arch>.tar.gz` archive per target plus a checksums file; a
changelog grouped by commit type; a GitHub Release on the tag; and a multi-arch Docker image at
`ghcr.io/blagojsk/machinator` tagged `<version>` and `latest`, built from the root `Dockerfile`
(distroless, `ARG TARGETARCH`, the binary the only thing it carries) — the same `Dockerfile` that `make linux`
feeds for a local `docker build --build-arg TARGETARCH=<arch> .`. The release SHALL fail unless `go version -m` on
each binary shows the tag, its commit, a clean tree and `-trimpath`, checked by a goreleaser `hooks.post` on every
build, so the check runs before anything is published.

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
- **THEN** each carries the version in its build info and is published, and the gate executed the test suite on
  the machine that ran it, having run it on neither linux target
- **AND** no darwin/amd64 binary is produced, because `.goreleaser.yaml` does not build one

#### Scenario: A binary that does not match its tag is refused

- **WHEN** a release binary's `go version -m` shows another version or commit than the tag's, `vcs.modified=true`,
  or no `-trimpath=true`
- **THEN** the build's `hooks.post` check fails and goreleaser publishes nothing
