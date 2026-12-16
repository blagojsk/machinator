No migration, no tool, no route, no command kind, and no change to `go.mod`. No `design.md`: the second image goes
through the machinery the first one already uses.

`goreleaser` is not installed on the development machine and is not added to `go.mod`; where a task needs it, it
is installed the way the Makefile installs `staticcheck`, into the gitignored `.tools/`
(`GOBIN="$PWD/.tools" go install github.com/goreleaser/goreleaser/v2@v2.20.6`), and never pushes. `v2.20.6` is the
newest v2 release on 2026-12-11; when task 1.1 is built, the newest v2 release then current replaces it here and in
`.github/workflows/release.yml` (task 1.4), and that exact version is what the report names. `release.yml` runs
`version: '~> v2'` today, which names no one version, so the check and the release could run different ones.

## 1. The release configuration

- [x] 1.1 `.goreleaser.yaml`: `dockers:` entries `machinator-agent-amd64` and `machinator-agent-arm64`, each
      `ids: [linux]`, `dockerfile: Dockerfile.agent`, `use: buildx`, `extra_files` its own
      `dist/machinator-linux-<arch>`, `image_templates`
      `ghcr.io/blagojsk/machinator-agent:{{ .Version }}-<arch>`, and the combined image's
      `build_flag_templates` with the title label spelled `machinator-agent`; `docker_manifests:` entries joining
      the pair into `ghcr.io/blagojsk/machinator-agent:{{ .Version }}` and `:latest`. The comment above
      `dockers:` says both images take their binary from `extra_files`. Verified by `.tools/goreleaser check`
      exiting 0, and by `.tools/goreleaser release --snapshot --clean --skip=publish` on a buildx builder that
      can build both platforms: `docker image ls 'ghcr.io/blagojsk/machinator-agent'` then shows an
      `-amd64` and an `-arm64` tag at the snapshot version, beside the combined image's two.
- [x] 1.2 The agent image runs the binary the release built. Verified by
      `docker run --rm --platform linux/<arch> ghcr.io/blagojsk/machinator-agent:<snapshot>-<arch> --help`
      for both architectures printing the agent's usage, and by `docker run --rm --entrypoint machinator … version`
      printing the snapshot version, the same one the combined image of that run prints.
- [x] 1.3 If `goreleaser` cannot be installed or run, say so by name in the report and fall back to what can run:
      `make linux`, then `docker buildx build -f Dockerfile.agent --platform linux/amd64 --build-arg
      TARGETARCH=amd64 --load .` and the same for `arm64`, each followed by the `--help` run of 1.2. That proves
      the Dockerfile for both platforms and not the release configuration, and the report says which was proved.
      Not needed: goreleaser v2.20.6 ran.

- [x] 1.4 `.github/workflows/release.yml`: the goreleaser step's `version:` is pinned to the exact version of the
      line above (`v2.20.6`, or the newer v2 release recorded when 1.1 was built) in place of `'~> v2'`, so the
      gate of 1.1 and the release run one goreleaser. Verified by `make ops` (`actionlint`), by
      `grep -n "version:" .github/workflows/release.yml` showing that version beside the goreleaser action, and by
      `.tools/goreleaser --version` printing the same version; it fails if either names another.

## 2. Comments the second image makes false

- [x] 2.1 `.github/workflows/release.yml`: the QEMU comment no longer says neither Dockerfile has a `RUN`
      (`Dockerfile.agent` installs `systemd` with `apt-get`, so its arm64 image is built under emulation), and
      the comment above "Run goreleaser" names both images. No step, permission or timeout changes: `packages:
      write` and the `ghcr.io` login already cover a second image. Verified by `make ops` (`actionlint`) and by
      the snapshot build of 1.1 completing the arm64 agent image under QEMU well inside the job's
      `timeout-minutes: 20`; if it does not, the task stops and the timing goes to the owner rather than the
      timeout being raised.
- [x] 2.2 `Dockerfile.agent`'s header says the released image is
      `ghcr.io/blagojsk/machinator-agent` and keeps the local build line as the way to build one from a
      checkout. Verified by the builds of section 1 still passing.

## 3. Documentation

- [x] 3.1 `README.md`, "Agent image": the sentence saying there is no released image and the local
      `make linux` / `docker build` recipe are replaced by
      `docker pull ghcr.io/blagojsk/machinator-agent:<version>` (or `:latest`); the `docker run` block
      below is unchanged except that its last line names the published image. Verified by reading the rendered
      section and by `make specs-check`, which holds README.md to 120 columns.
- [x] 3.2 The `release` delta agrees with what was built. Verified by
      `openspec validate --all --strict --no-interactive`.

## 4. Ritual

- [x] 4.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added, so there is no
      recount.
- [x] 4.2 Archive this change in the commit that ships it, and read the merged `release` requirement once.
      Verified by `make specs-check`.

## 5. Rollout (after the merge and its release)

- [ ] 5.1 Follow-up, checked after the merge and reported on #168: the first release run after the merge
      publishes both images. Verified by
      `docker buildx imagetools inspect ghcr.io/blagojsk/machinator-agent:<version>` listing `linux/amd64`
      and `linux/arm64`, the same for `:latest`, and by the release run's own log. A failed run is re-run, never
      re-tagged.
- [ ] 5.2 Follow-up, checked after the merge and reported on #168; the owner's step, each its own yes: a package
      GitHub creates on first push is private until its visibility is changed, and changing it is an organization
      setting. If an anonymous
      `docker pull ghcr.io/blagojsk/machinator-agent:<version>` is refused, the owner sets the
      `machinator-agent` package public, as the combined image's package is. Verified by the anonymous pull
      succeeding from a machine that is not logged in to `ghcr.io`.
- [ ] 5.3 Follow-up, checked after the merge and reported on #168: on a host with a real systemd, the README's
      `docker run` block with the published image reports host metrics, containers and units to a hub on a scratch
      database. Verified by `mach host list` showing the host online and `list_units` answering its units; a
      production host is not used.
