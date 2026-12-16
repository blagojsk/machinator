## ADDED Requirements

### Requirement: A release's checksums are published as SHA256SUMS

Every release SHALL carry an asset named `SHA256SUMS` that lists the SHA-256 of each archive, one
`<sha256>  <filename>` line per archive. Until the owner retires it, the release SHALL also carry the same bytes as
`machinator_<version>_checksums.txt`, the name every release up to v0.31.0 used, so that a hub or an installer from
before this requirement can still install the release.

Everything that reads a release's checksums SHALL ask for `SHA256SUMS` first and SHALL fall back to
`machinator_<version>_checksums.txt` only when the release has no `SHA256SUMS`: `internal/hub/release`,
and `deploy/install.sh` (for `--source`, `SHA256SUMS` and then `checksums.txt`). Where another requirement names the
release's checksums file, it means the file found this way. The release workflow SHALL count a release whole once its
three archives and either name are attached.

#### Scenario: A hub from before this requirement updates to a new release

- **WHEN** a hub at v0.31.0 fetches a release that carries both names
- **THEN** it finds `machinator_<version>_checksums.txt` and installs the release

#### Scenario: A new reader installs an old release

- **WHEN** `deploy/install.sh` or `machinator hub update` is asked for v0.31.0, which has no `SHA256SUMS`
- **THEN** it reads `machinator_0.31.0_checksums.txt` and verifies the archive against it

#### Scenario: A release with neither name

- **WHEN** a release carries its archives and no checksums asset under either name
- **THEN** every reader refuses it, naming both files
- **AND** the release workflow counts it partial
