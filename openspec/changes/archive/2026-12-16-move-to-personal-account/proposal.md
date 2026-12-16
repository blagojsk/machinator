## Status

Shipped as the first commit of the new repository `blagojsk/machinator`. The owner asked for it on 2026-12-15: the
repository moves from the GitHub organization it lived in to the owner's personal account `blagojsk` and goes public
under Apache 2.0, and that no reference to the old organization remains in the code, the `go.mod` module path included.
The owner
then decided the same day that everything that operates a hosted deployment of machinator leaves this repository.

## Why

**What already exists that it builds on.** The release is built by goreleaser from `.goreleaser.yaml`, checked by
`.github/scripts/check-goreleaser.sh`, and published as the `machinator` and `machinator-agent` images, with the
installer at `deploy/install.sh`. The hub reads releases from `DefaultRepo` and cloud-init fetches the installer from
`DefaultInstallerURL`. The module path is also what the `-X` ldflag stamps the version through, and a stale path
there is ignored silently.

Once the repository is public, its code, specs, fixtures and rules must name no customer, no company and no private
repository, and must not depend on a shared standards repository kept private.

## What Changes

- **The module path** is `github.com/blagojsk/machinator`, in `go.mod`, every import and every
  `-X github.com/blagojsk/machinator/internal/cli.version` ldflag (Makefile, `.goreleaser.yaml`,
  `.github/scripts/testdata`).
- **Images and release** are `ghcr.io/blagojsk/machinator` and `ghcr.io/blagojsk/machinator-agent`, the goreleaser
  owner is `blagojsk`, `DefaultRepo` is `blagojsk/machinator` and `DefaultInstallerURL` is
  `https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh`.
- **Payments** documentation names the Java payments adapter by its modules, `payments-core` and
  `payments-agentaos`, with no organization or repository path.
- **Fixtures and examples** use `shop.example.com`, `blog.example.com`, `alerts@example.com` and `test.example.com`;
  customer and project names in tests, fixtures, specs, rules and examples are replaced by neutral words. The planned
  `macos-agent` change names its LaunchDaemon `net.simonovski.machinator.agent`.
- **The standards detach**: `.claude/rules` and `standards/` are machinator's own. `standards/MANIFEST`,
  `standards/scripts/standards-check.sh`, `make standards` and the shared host documents are removed; `make quick` no
  longer runs a standards check. The gate lock and the gate logs
  move to the neutral `$HOME/.local/state/gate/` (`MACHINATOR_GATE_LOCK` overrides the lock), still
  one lock per machine; other repositories move to the same path.
- **First version**: `standards/scripts/next-version.sh` takes a `Release-As:` footer as the first version when no
  version tag exists; `standards/scripts/test-next-version.sh` verifies it, and the `release` spec's versioning
  requirement says so.
- **Public repository files**: `LICENSE` unchanged, a `NOTICE`, `CONTRIBUTING.md`, `SECURITY.md`,
  `.github/FUNDING.yml`, and the README's license badge, support line and Buy Me a Coffee link.

- **Hosted operations leave**: the deploy workflow, the host scripts, the host backup units and the rehearsal
  scripts are removed from this repository, with the specs that describe them. `deploy/hub-backup/` keeps the alert
  unit `machinator-alert@.service` that its own units name. The `release`, `configuration` and `hosted-mode` specs
  lose the requirements for them (below), and the changes that planned them are removed or neutralised.

No Go behaviour, route, table, tool or migration changes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: the published image names, the release artifacts, and the one local gate, which no longer runs
  `make standards`; the workflow layout is `release.yml` alone; the requirements for deploying a release to a host,
  for deploy secrets and for rehearsing a release are removed.
- `configuration`: the defaults for `MACHINATOR_RELEASES_REPO` and `MACHINATOR_HUB_INSTALLER_URL`, and the run
  mode table's image name; the SMTP script requirement is removed and the second-factor requirement no longer names
  a hub.
- `hosted-mode`: the nightly host backup and the host-placed secrets key are removed.
- `hub-backup`: the alert unit lives in `deploy/hub-backup/`.
- `hub`: the repository releases are listed from.
- `cloud-provisioning`: the default installer URL.
- `payments`: the Java payments adapter is named by its modules.
- `product`: Buy Me a Coffee is the only sponsorship channel, named in `.github/FUNDING.yml` and the README.
- `architecture`: the library table's note on the Java payments adapter.

## Impact

- Everything that imports the module changes path; an installed binary stamped with the old path reports the
  version it was built with and nothing else changes for it.
- Existing hubs read releases from the old repository until `MACHINATOR_RELEASES_REPO` is set to
  `blagojsk/machinator`; hosts pulling the old organization's image keep working only while that package
  exists.
- The main specs already carry the new text, so that no old name remains in the tree; the deltas here restate it
  and are applied when the change is archived.
