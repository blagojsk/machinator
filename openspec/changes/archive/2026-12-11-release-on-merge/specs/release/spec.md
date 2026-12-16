## RENAMED Requirements

- FROM: `### Requirement: A pushed tag cuts the release`
- TO: `### Requirement: A merge into master cuts the release`

## MODIFIED Requirements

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

### Requirement: Versioning is semantic and derived from commits

Versioning SHALL be semantic and derived from the commits since the last tag — nothing stores a version; the
tag is the version. The strongest signal since the last tag SHALL win, and a `Release-As:` footer (the whole tag,
such as `Release-As: v1.0.0`) in a commit body is how the owner chooses a version:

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
