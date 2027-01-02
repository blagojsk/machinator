# Release

## Purpose

Release covers the local gate that checks every change (`make check`), the GitHub Actions workflows that
derive the next semantic version from commit history and cut it, build and publish the release binaries and the
container image.

## Requirements

### Requirement: Workflow and release-tooling layout

The repository SHALL hold two workflows in `.github/workflows`, `release.yml`, which alone builds and publishes, and
`dependency-review.yml`, plus `.goreleaser.yaml` at the repository root. Every third-party action SHALL be pinned by
commit SHA with a version comment. There SHALL be no Dependabot configuration: a version update would be a pull
request no gate ran on, so a dependency update is a branch like any other.

#### Scenario: A third-party action is pinned

- **WHEN** a workflow references a third-party GitHub Action
- **THEN** the reference is a commit SHA with a version comment, not a mutable tag

#### Scenario: One workflow releases

- **WHEN** the files in `.github/workflows` are listed
- **THEN** `release.yml` is the only one that builds, tags or publishes, and `dependency-review.yml` the only other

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

### Requirement: A merge into master cuts the release
A release SHALL be cut only by `release.yml`, on every push to `master` and on a pushed `vX.Y.Z` tag. On a push to
`master` it SHALL run `standards/scripts/next-version.sh --at "$GITHUB_SHA" --push` with the workflow's own token,
which derives the version from the conventional commits since the last `v*` tag (or a `Release-As:` footer), tags
the pushed commit and pushes the tag; a tag pushed by `GITHUB_TOKEN` starts no workflow, so the same run builds it.
Exit 3 with nothing printed SHALL end the run green with no release. Exit 3 naming a tag (a re-run, or a commit a
later version already holds) SHALL build that tag when it has no release yet and SHALL end the run green with no
build when it has one. A release SHALL count only once its three archives and its checksums file are attached;
one missing any of them, left by a run that failed partway, SHALL fail the run, to be finished or deleted by hand.
Any other failure SHALL fail the run. Every run SHALL share one `concurrency` group without
cancel-in-progress, so two merges never compute one version. A tag pushed by hand (`next-version.sh --push`) SHALL
start the same build, for a merge whose run could not tag, and SHALL fail the run for a tag that is not on `master`
or is already released. The build SHALL run `goreleaser release --clean` (`goreleaser/goreleaser-action`) against
`.goreleaser.yaml` on the tagged commit, running no tests: `make check` ran every gate before the merge.

#### Scenario: A merge with a feature
- **WHEN** a merge whose commits include a `feat:` is pushed to `master`
- **THEN** the run tags it with the next minor version and publishes that release

#### Scenario: A merge of only chores
- **WHEN** every commit a push to `master` adds is `ci:`, `docs:`, `chore:`, `test:`, `style:` or `build:`, and
  none carries a `Release-As:` footer
- **THEN** the run ends green and no tag or release is made

#### Scenario: A version the owner chose
- **WHEN** a commit of the merge carries `Release-As: v1.0.0` and `v1.0.0` is above the latest tag
- **THEN** the run tags the merge `v1.0.0` and publishes it

#### Scenario: A re-run whose tag has no release
- **WHEN** the run for a merge already tagged `vX.Y.Z` is re-run and `vX.Y.Z` has no release
- **THEN** it builds and publishes `vX.Y.Z`

#### Scenario: A re-run whose tag is released
- **WHEN** the run for a merge already tagged and released as `vX.Y.Z` is re-run
- **THEN** it ends green and builds nothing

#### Scenario: A re-run finds a release missing assets
- **WHEN** the run for a merge tagged `vX.Y.Z` is re-run and the `vX.Y.Z` release lacks an archive or the checksums
- **THEN** the run fails, naming the tag, and builds nothing

#### Scenario: The computed tag already exists
- **WHEN** a pushed tag is one that is already released
- **THEN** `release.yml` fails and does not run `goreleaser`

#### Scenario: A tag off master
- **WHEN** a `vX.Y.Z` tag is pushed on a commit that is not on `master`
- **THEN** `release.yml` fails before it builds or publishes anything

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

### Requirement: GitHub's own security checks judge every pull request

`dependency-review.yml` SHALL run on every pull request with no permission but to read the repository, and SHALL fail
one that brings in a package with a known vulnerability, whether the product, the tests or the build use it. It is a
security check of GitHub's, not a quality gate, and it stands beside code scanning and secret scanning. A branch SHALL
merge only once these checks have passed at that commit, or failed only on findings they list and an approver has
accepted by name. A check that is missing, still runs or ended any other way has not passed and cannot be accepted.

#### Scenario: A vulnerable package

- **WHEN** a pull request adds or raises a package to a version with a known vulnerability
- **THEN** `dependency-review` fails on it

#### Scenario: The green light is asked for

- **WHEN** the owner's green light is asked for
- **THEN** the ask names every security check that is missing or did not conclude `success` at that commit

### Requirement: A branch merges only on the owner's green light

A branch SHALL merge into `master` only on the owner's explicit green light in chat for that branch at that commit,
asked for once `make check` passes on it with `master` merged in. Each branch has a pull request for transparency
only: it is a draft while the work goes on, no workflow but `dependency-review.yml` runs on it, and its body carries
the change and the gate's evidence (owner, 2026-11-09).

#### Scenario: A new commit after the green light

- **WHEN** a commit lands on a branch after the owner's green light
- **THEN** the branch needs a new green light before it merges

### Requirement: Migrations run before the binary is swapped

The binary SHALL provide `machinator hub migrate`, which applies the embedded migrations under the existing advisory
lock, each in its own transaction, and exits non-zero on failure, so that a deploy can run it with the new binary
before the new binary replaces the old and before the unit restarts. It SHALL print `applied <file>` for each
migration it applied, in order, or `no migration to apply` when there was none, each line printed once that
migration's commit is confirmed, whatever happens to a later one, and SHALL be listed in the usage text. It SHALL
refuse a role that is a superuser or has `BYPASSRLS` before applying anything, with the hub's own override. It SHALL
wait for another run without a limit, and SHALL fail a migration whose statement waits more than 10 seconds for a
table, since the running hub's queries queue behind it; it sets no other time limit. It is the platform operator's
command on the database itself, so it carries no scope and writes no `action` event, and no route and no MCP tool
SHALL run it. The hub SHALL keep applying pending migrations when it starts, for installs that do not deploy that way.

#### Scenario: A migration fails

- **WHEN** `machinator hub migrate` meets a migration that fails
- **THEN** it exits non-zero naming that migration, and the earlier migrations in the run stay applied
- **AND** a later run, once the cause is gone, goes on from that migration

#### Scenario: A table is held by another session

- **WHEN** a migration waits more than 10 seconds for a table a dump holds
- **THEN** the command exits non-zero naming that migration, and a later run goes on from it

#### Scenario: The role is a superuser

- **WHEN** `machinator hub migrate` is given a superuser's URL
- **THEN** it exits non-zero, says to use the hub's own role, and nothing is applied

#### Scenario: The connection is lost while a migration commits

- **WHEN** the connection ends before the answer to a migration's commit arrives
- **THEN** the command exits non-zero, names that migration and says that `schema_migrations` tells whether it was
  applied, with no `applied` line for it
- **AND** a later run applies it only if it was not

#### Scenario: Nothing is pending

- **WHEN** `machinator hub migrate` runs against a schema that is current
- **THEN** it prints `no migration to apply` and exits zero

#### Scenario: The hub starts after a migrate

- **WHEN** the hub starts after `hub migrate` succeeded
- **THEN** it finds no pending migration and serves

### Requirement: The gate refuses a major version that the module path does not carry

`make quick` SHALL take the version that a merge of the commit would release, or the one it is released in, from
`standards/scripts/next-version.sh --at`, and SHALL fail when that version's major is 2 or more and the module path in
`go.mod` does not end in `/v<major>`, or when the path ends in a major that the version does not have. A commit that
releases nothing SHALL pass. The check reads `master` and the version tags of `origin`; where it cannot, it SHALL fail
and say that it could not run.

#### Scenario: A breaking change on a module of the major before
- **WHEN** the next version is `v2.0.0` and the module path has no `/v2`
- **THEN** `make quick` fails, naming the version and the path it needs

#### Scenario: The path carries the major
- **WHEN** the next version is `v2.0.1` and the module path ends in `/v2`
- **THEN** the check passes
