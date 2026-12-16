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
