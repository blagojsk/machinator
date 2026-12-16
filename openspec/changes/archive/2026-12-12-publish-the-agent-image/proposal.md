## Status

Built and archived with its code on `batch/mcp-and-control` (#168), 2026-12-12.

## Why

**What.** `.goreleaser.yaml` builds and publishes a second image, `ghcr.io/blagojsk/machinator-agent`,
built from `Dockerfile.agent`, for the same architectures as the combined image and joined into its own
multi-arch manifest, tagged and released the same way.

**Why it waits.** Nothing outside this repository: the `dockers:` and `docker_manifests:` blocks already build
and join the combined image per architecture from `extra_files`, and `Dockerfile.agent` already builds the
agent binary into an image, today by an operator's own
`docker build -f Dockerfile.agent --build-arg TARGETARCH=<arch> -t machinator-agent .`. What is left is running
that same file through the same machinery instead of a documented manual build, so both images come from one
release at one version.

## What Changes

- Adds `dockers:` entries `machinator-agent-amd64` and `machinator-agent-arm64` to `.goreleaser.yaml`, built
  from `Dockerfile.agent` with the same `ids`, `extra_files` and `build_flag_templates` pattern as the combined
  image's own per-architecture entries, tagged
  `ghcr.io/blagojsk/machinator-agent:{{ .Version }}-amd64` and
  `ghcr.io/blagojsk/machinator-agent:{{ .Version }}-arm64`.
- Adds `docker_manifests:` entries joining those into `ghcr.io/blagojsk/machinator-agent:{{ .Version }}`
  and `ghcr.io/blagojsk/machinator-agent:latest`, the same tag templates the combined image's manifests
  use.
- Ships both images from the same release, the same version, and the same `dist/machinator-linux-<arch>`
  binary build the combined image already carries, so the agent image's version can never drift from the
  hub's.
- Replaces README.md's "Agent image" recipe, which says there is no released `machinator-agent` image
  yet and tells an operator to `make linux` and build one locally, with the pull the release now makes
  possible; the `docker run` invocation below it is unchanged except that its last line names the published
  image.
- Corrects two comments the second image makes false: `release.yml`'s "neither Dockerfile here has a RUN"
  (`Dockerfile.agent` has one, so its arm64 image is built under the QEMU the job already sets up) and its
  list of what the job publishes; and `Dockerfile.agent`'s header, which names the local build as the only one.
- Touches `.goreleaser.yaml`, README.md and those two comments only: no new dependency, no migration, no
  route, no tool, no command kind.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: `.goreleaser.yaml` also builds and publishes the `ghcr.io/blagojsk/machinator-agent` image,
  retiring the documented local `docker build -f Dockerfile.agent` an operator ran until now.

## Prerequisites

none (Blagoj); the `packages: write` permission and the `ghcr.io` login `release.yml`'s `release` job
already holds for the combined image cover the additional image push.
