## MODIFIED Requirements

### Requirement: Deployment to a host builds nothing new

Deployment to a host SHALL be `deploy/install.sh agent` or `deploy/install.sh hub`, each idempotent, or by hand
from the same `deploy/` files the script embeds. `install.sh hub` SHALL ask the hub's `/version` for up to 60 seconds
after starting it, and SHALL take a refused or dropped connection as a hub that is still starting. Any HTTP answer SHALL
end the wait, a status other than 200 with a note, since a hub older than `/version` answers that way.

When the PostgreSQL `compose.yml` names is newer than the one that wrote the install's volume, `install.sh hub` SHALL
move the data before it starts the hub: stop the stack, copy every role and database with `pg_dumpall` into the new
version's own directory of the same volume, and compare the row count of every table of every database. It SHALL read
the older data with the image the install ran, or with `postgres:<major>-alpine` when the install's compose file does
not name one of that major version. It SHALL NOT move a volume that another container uses, which it says before it
starts the older stack again, and SHALL refuse to run beside another `install.sh hub` in the same directory.
`postgresql.conf`, `pg_hba.conf` and `ALTER SYSTEM` settings SHALL NOT be copied. The older data SHALL stay in the
volume and the command that deletes it SHALL be printed. When a step fails or the script is interrupted, the script
SHALL put `compose.yml` and `.env` back, start the older stack and exit non-zero. An interruption once the new copy is
in place SHALL NOT stop it: the script SHALL start the hub on the new version.

#### Scenario: An operator re-runs the install script

- **WHEN** `deploy/install.sh agent` or `deploy/install.sh hub` is run again on a host it has already installed
- **THEN** the script completes idempotently

#### Scenario: The hub is still starting when the installer first asks

- **WHEN** the first requests of `deploy/install.sh hub` are refused or dropped and a later one is answered
- **THEN** the script goes on to its closing instructions and exits 0

#### Scenario: An older PostgreSQL wrote the volume

- **WHEN** `deploy/install.sh hub` runs on an install whose volume PostgreSQL 18 wrote
- **THEN** the hub starts on PostgreSQL 19 with every role, table and row, and the volume still holds the 18 data

#### Scenario: Moving the database fails

- **WHEN** a step of the move fails, or the session it runs in is closed
  before the new copy is in place
- **THEN** the older stack runs again on its unchanged data, and nothing of the new version is left in the volume

#### Scenario: The volume is already on that PostgreSQL

- **WHEN** `deploy/install.sh hub` runs again after the move, or on a host with no volume yet
- **THEN** no database is stopped or copied

### Requirement: One local gate runs every check

`make check` SHALL run every quality gate, and no workflow SHALL run one on a push, a pull request or a schedule (owner,
2026-11-09: "lets move all quality check away from github and towards local"). It SHALL run `gofmt -l .`, `go vet
./...`, `staticcheck ./...` (a pinned install, on the darwin and the linux build), `go build ./...`, `govulncheck ./...`
(a pinned install, on the darwin and the linux build), `make install-check`, `go test -race -count=1 -timeout 25m ./...`
with `internal/e2e` included, `make specs-check`, shellcheck over the deploy scripts and `.github/scripts`, actionlint,
`make release-lookup`, `make columns` (`standards/scripts/check-columns.sh`,
which fails a line over 120 characters that the branch adds or changes, in files no formatter owns; a Markdown table row
is exempt). The tests SHALL run on a `postgres:19-alpine` container with its data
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
