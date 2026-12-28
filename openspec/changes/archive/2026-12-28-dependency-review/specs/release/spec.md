## MODIFIED Requirements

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

### Requirement: A branch merges only on the owner's green light

A branch SHALL merge into `master` only on the owner's explicit green light in chat for that branch at that commit,
asked for once `make check` passes on it with `master` merged in. Each branch has a pull request for transparency
only: it is a draft while the work goes on, no workflow but `dependency-review.yml` runs on it, and its body carries
the change and the gate's evidence (owner, 2026-11-09).

#### Scenario: A new commit after the green light

- **WHEN** a commit lands on a branch after the owner's green light
- **THEN** the branch needs a new green light before it merges

## ADDED Requirements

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
