## 1. Module path

- [x] 1.1 Change `go.mod`, every import and every `-X .../internal/cli.version` ldflag to
      `github.com/blagojsk/machinator`, and re-sort the import groups. Verified by `gofmt -l .` and `go vet ./...`
      printing nothing and `git grep -n 'internal/cli.version' | grep -v blagojsk/machinator` printing only prose
      that names no module path.
- [x] 1.2 Prove the stamp reaches the binary. Verified by `make build VERSION=v9.9.9-stamp-test` followed by
      `./machinator version` printing `machinator v9.9.9-stamp-test`.

## 2. Images and release

- [x] 2.1 Change the image names, the goreleaser owner, `DefaultRepo`, `DefaultInstallerURL`, the compose files, the
      env examples, the docs and the specs to `blagojsk`. Verified by `internal/hub/release` and
      `internal/hub/cloud` tests under `make check`, and by `.github/scripts/test-check-goreleaser.sh` and
      `.github/scripts/check-goreleaser.sh` under `make goreleaser-check`.

## 3. Payments

- [x] 3.1 Name `payments-core` and `payments-agentaos` of the Java payments adapter in both `doc.go` files and in the
      Payments rule of `CLAUDE.md`. Verified by `go vet ./...` and
      the name sweep, kept outside the repository, printing nothing for those files.

## 4. Fixtures and examples

- [x] 4.1 Replace the customer, company and host names in tests, fixtures, examples and specs. Verified by
      `make check`, whose tests keep their assertions on the new names, and by the sweep in 8.1.

## 5. Standards detach

- [x] 5.1 Retitle and trim `.claude/rules`, delete `standards/MANIFEST`, `standards/scripts/standards-check.sh`,
      `standards/docs/hosts.md`, `backups.md` and `incidents.md`, and drop `standards` from `make quick`. Verified by
      `make quick` exiting 0 and `git grep -n -E 'standards-check|standards/MANIFEST|make standards'` printing
      only this change's own files.

## 6. Public repository files

- [x] 6.1 Add `NOTICE`, `CONTRIBUTING.md`, `SECURITY.md` and `.github/FUNDING.yml`, and the README badge, support line
      and link. Verified by `cat NOTICE` printing exactly two lines and `grep -n 'buymeacoffee' README.md
      .github/FUNDING.yml` printing only `blagojsk`.
- [x] 6.2 Keep Buy Me a Coffee the only sponsorship link and the gate lock machine-wide. Verified by
      `git grep -n -i -E 'sponsors|patreon' -- README.md .github` printing nothing, and by
      `standards/scripts/gate-lock.sh` naming `$HOME/.local/state/gate/gate.lock`.

## 7. Hosted operations leave

- [x] 7.1 Delete the hosted hub's deploy workflow, host and backup scripts (the alert unit moves to
      `deploy/hub-backup/`), the rehearse and hosted-name scripts, `.github/scripts/newest-release.sh` and their
      tests, and trim the Makefile. Verified by `make quick` exiting 0 and `make install-check` passing with the alert
      unit at its new path.
- [x] 7.2 Keep the product behaviour of the host-specific changes as the neutral `agent-least-privilege` and
      `hub-migrate-command`, neutralise `sha256sums-asset`, and remove the host archives.
      Verified by `openspec validate --all --strict --no-interactive`.

## 8. Ritual

- [x] 8.1 Sweep the tree. Verified by the name sweep, kept outside the repository, printing nothing.
- [x] 8.1a Record in the `release` main spec that, with no version tag yet, a `Release-As:` footer sets the first
      version (the scenario "A first version the owner chose"). Verified by `standards/scripts/test-next-version.sh`.
- [x] 8.2 Validate the specs. Verified by `openspec validate --all --strict --no-interactive` exiting 0.
- [x] 8.3 Run the gates. Verified by `make quick` exiting 0 and
      `mkdir -p logs && make check > logs/check.log 2>&1` exiting 0.
