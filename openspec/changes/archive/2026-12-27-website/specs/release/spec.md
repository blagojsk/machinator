## MODIFIED Requirements

### Requirement: One local gate runs every check

`make check` SHALL run every quality gate, and no workflow SHALL run one on a push, a pull request or a schedule (owner,
2026-11-09: "lets move all quality check away from github and towards local"). It SHALL run `gofmt -l .`, `go vet
./...`, `staticcheck ./...` (a pinned install, on the darwin and the linux build), `go build ./...`, `govulncheck ./...`
(a pinned install, on the darwin and the linux build), `make install-check`, `go test -race -count=1 -timeout 25m ./...`
with `internal/e2e` included, `make specs-check`, shellcheck over the deploy scripts and `.github/scripts`, actionlint,
`make release-lookup`, `make site-check`, `make columns` (`standards/scripts/check-columns.sh`,
which fails a line over 120 characters that the branch adds or changes, in files no formatter owns; a Markdown table row
is exempt). The tests SHALL run on a `postgres:19-alpine` container with its data
on tmpfs, named `machinator-gate-pg-<slot>` and published on `127.0.0.1:<32000 + slot>`, where the slot comes from the
tree's path, reached through `MACHINATOR_TEST_DATABASE_URL` and removed with its volume afterwards. Its quick checks
(`gofmt -l .`, `go vet`, `staticcheck`, `make specs-check`, shellcheck, actionlint, `make release-lookup`, `make
site-check` and `make columns`) run first, outside the lock, so a branch that fails one does not wait in the queue;
`make quick` SHALL run them alone and exit before the heavy part. The heavy part (`go build`, `govulncheck`, `make
install-check` and the tests) then runs through `standards/scripts/gate-lock.sh`, whose one lock is shared by every
repository on the machine, so one heavy gate runs per machine at a time.

#### Scenario: A step fails

- **WHEN** any step of `make check` fails
- **THEN** it stops with a non-zero exit and the branch is not offered for the owner's green light

#### Scenario: Two trees run the gate

- **WHEN** two worktrees run `make check`
- **THEN** each uses its own Postgres container and port
