# Git sources

## Purpose

A git source is a credential the hub holds on an application's behalf so a private repository can be cloned
without a key having been put on every host first. This capability covers the two kinds — a deploy key the hub
generates and a GitHub App installation the hub already has — how each is sealed and used per deploy, and the
push webhook that deploys from them.

## Requirements

### Requirement: A git source is one of two kinds, and an application names at most one

A git source SHALL be either a **deploy key** the hub generated, whose private half travels to the host with the
deploy, or a **GitHub App** installation, for which the hub mints a token per deploy and puts it in a clone url
nothing writes down. An application SHALL name at most one git source; an application that names none SHALL be
reached exactly as it always was — a public repository, or one whose key is already on its hosts. Adding or
deleting a git source SHALL need a principal that reaches every project, since any project's application may
name it; a principal that does not SHALL still list git sources, their configuration never included.

#### Scenario: An application names no git source
- **WHEN** an application names no git source
- **THEN** it is cloned exactly as it always was, as a public repository or one whose key is already on its hosts

### Requirement: Git sources are stored in one table shaped for either kind

`git_sources` SHALL hold one row per git source, in the shape below, regardless of which of the two kinds it is.

| Table | Holds |
|---|---|
| `git_sources` | id (8 hex), org_id, kind (`github_app`\|`deploy_key`), name, config_ciphertext, public_key, created_at; unique on (org_id, name) and on (org_id, id) |

#### Scenario: Two git sources in one organization share a name
- **WHEN** a second git source in the same organization is created with a name already in use there
- **THEN** it is refused, because `(org_id, name)` is unique

### Requirement: A git source's configuration is sealed, not hashed

The configuration SHALL be the third thing in machinator that is sealed rather than hashed, beside a variable's
value and a hook secret, and for the same reason: a deploy hands the private key to a host and a JWT is signed
with the key itself, so a digest of either verifies nothing and signs nothing. One `bytea` column SHALL hold
whichever fields the kind uses, as JSON, under the organization's own derived key with the organization id as the
additional data — the same AES-256-GCM `014_secrets.sql` seals a variable with. A hub with a git source SHALL
need a secrets key (`security` spec), which a hub with variables or a hook already does. `OrgStore.GitSourceConfig`
SHALL be the one read that opens it, and nothing above `Service` SHALL call it.

#### Scenario: A git source's configuration is read
- **WHEN** a git source's sealed configuration must be opened
- **THEN** only `OrgStore.GitSourceConfig` opens it, and no caller above `Service` calls it directly

### Requirement: A git source's public key is deliberately kept in clear

`public_key` SHALL be kept in clear: it is the line an operator pastes into a repository's deploy keys, and a
public key is not a secret. `model.GitSource` — what the API, MCP, the CLI and the page all encode — SHALL have a
field for the public key and **no field at all for the private half**, so no reader can leak the private key by
forgetting to redact.

#### Scenario: A git source is read back through any interface
- **WHEN** a git source is read back through the API, MCP, the CLI or the dashboard
- **THEN** its `model.GitSource` representation includes the public key in clear and has no field capable of
  carrying the private half

### Requirement: A deploy key is a hub-generated ed25519 keypair encoded in OpenSSH's own formats

`Service.CreateDeployKeySource(name)` SHALL generate an ed25519 keypair with `crypto/ed25519`, encode both halves
in OpenSSH's own formats — the public line of RFC 4253 §6.6 and the `openssh-key-v1` private container of
PROTOCOL.key, both written by hand out of length-prefixed strings because neither is something the standard
library writes and neither is worth a dependency, seal the private half, and return the record.
A deploy whose application names the source SHALL carry that private key in its payload, in clear, like the
variables and for the same reason. `internal/deploy` SHALL write it to a 0600 file beside the checkout and clone
with `GIT_SSH_COMMAND=ssh -i <key> -o StrictHostKeyChecking=accept-new -o IdentitiesOnly=yes` **in the command's
environment, never a shell string**. `accept-new` SHALL record the forge's host key the first time and refuse a
changed one afterwards, which `no` would not; `IdentitiesOnly` SHALL keep an ssh-agent on the host from offering a
different key instead.

#### Scenario: A deploy key source is created
- **WHEN** `Service.CreateDeployKeySource(name)` is called
- **THEN** it generates an ed25519 keypair, encodes both halves in OpenSSH's own formats, seals the private half,
  and returns the record with the public key in clear

#### Scenario: A deploy clones with the deploy key
- **WHEN** an application names a deploy-key git source
- **THEN** the agent writes the private key to a 0600 file and clones with `GIT_SSH_COMMAND` set in the
  command's environment, never interpolated into a shell string

#### Scenario: The forge's host key changes after the first clone
- **WHEN** the forge's host key changes after `accept-new` recorded it once
- **THEN** the clone is refused, because `accept-new` only accepts a host key it has not seen change

### Requirement: A GitHub App source stores an installation the operator already made

`Service.CreateGitHubAppSource(name, app id, installation id, private key PEM, webhook secret)` SHALL store an
installation the operator already made. Per deploy the hub SHALL mint the App JWT itself — RS256 over two
base64url segments with `crypto/rsa` and `crypto/sha256`, backdated a minute and living nine, well inside the ten
GitHub allows — and exchange it at `POST https://api.github.com/app/installations/{id}/access_tokens` for an
installation token good for an hour. Nothing SHALL store that token: one is minted per deploy, which is cheaper
than having an expiry to get wrong. The base url SHALL be configuration, so a test drives the exchange against
`httptest`.

#### Scenario: A deploy mints a fresh installation token
- **WHEN** a deploy runs for an application naming a GitHub App source
- **THEN** the hub mints a new App JWT, backdated a minute and valid for nine, and exchanges it for an
  installation token good for an hour, storing neither token afterwards

### Requirement: A clone url may carry the installation token, and the agent keeps it out of every place it could land

A clone url SHALL be the one credential in machinator allowed to sit in a URL, and only on the wire between the hub
and the agent. The deploy SHALL carry `https://x-access-token:<token>@github.com/<owner>/<repo>.git` as `clone_url`,
and `internal/deploy` SHALL take the token out of it before it runs `git`: the token SHALL reach `git` through
`GIT_ASKPASS`, a helper holding no value that prints it from the environment of the `git` child, so the token is
in no argument of any `git` command, in no process list and in no checkout's `.git/config`; the URL a command is
given names the user, `x-access-token`, and no token. Every line of the build log SHALL still pass through one
redaction that replaces the token with `<redacted>`, and the checkout's remote SHALL be the bare url throughout,
on the failure path too. `model.ValidCloneURL` SHALL be what the agent checks the url against, and it SHALL admit
only the shape `model.GitHubCloneURL` builds; an application's own url SHALL still go through
`ValidRepositoryURL`, which refuses userinfo outright.

#### Scenario: A build log line contains the clone url
- **WHEN** a build log line would otherwise contain the `clone_url` with its embedded token
- **THEN** that line is redacted to `<redacted>` before it is recorded

#### Scenario: A clone fails partway through
- **WHEN** a clone using a minted `clone_url` fails partway through
- **THEN** the checkout's remote is the bare url, and `.git/config` holds no token, on the failure path as well as
  on success

### Requirement: A push to GitHub authenticates by HMAC signature and dispatches to matching applications

`POST /api/hooks/github/{source}` SHALL carry no bearer token: its credential SHALL be
`X-Hub-Signature-256: sha256=<hex HMAC-SHA256 of the raw body>` under the source's own webhook secret, compared in
constant time, and it SHALL be mounted outside `MACHINATOR_HUB_API_ALLOW` exactly as `/api/agent/*` and
`POST /api/hooks/{application_id}` are, because a git host pushes from wherever it runs. An unknown source, a
missing signature and a wrong one SHALL all answer **404**.

The endpoint SHALL read the `X-GitHub-Event` header after the signature has been verified. For `push`, and for
a request with no such header, it SHALL dispatch by `repository.full_name` and `ref` to every application on
that source that is not a preview, deploy each at the pushed commit with the actor `hook`, and answer **202**
with the queued rows. For `pull_request` it SHALL hand the pull request to the reconciliation of the
`preview-deployments` capability with the actor `hook` — the actions `opened`, `reopened` and `synchronize` as
an open pull request and `closed` as a closed one — and answer **202** with the deployments that queued, `[]`
when none did. Any other event, and any other `pull_request` action, SHALL answer **202** with `[]` and do
nothing. The same route serves both events: a GitHub App posts every event it is subscribed to at one address.

#### Scenario: A push arrives with a wrong signature
- **WHEN** a request to `POST /api/hooks/github/{source}` carries a wrong `X-Hub-Signature-256` value
- **THEN** it answers 404, the same answer as for a source that does not exist

#### Scenario: A push matches applications on the source
- **WHEN** a push's `repository.full_name` and `ref` match applications on that source
- **THEN** each matching application is deployed at the pushed commit with the actor `hook`, and the endpoint
  answers 202 with the queued rows

#### Scenario: A push to a branch a preview was created from
- **WHEN** a push names the head branch of a pull request that has a preview
- **THEN** the push deploys no preview, and the `pull_request` event or the poll deploys it once

#### Scenario: A pull request event arrives with a wrong signature
- **WHEN** a request with `X-GitHub-Event: pull_request` carries a wrong `X-Hub-Signature-256` value
- **THEN** it answers 404 and nothing is read from its body

#### Scenario: A pull request is opened
- **WHEN** a signed request with `X-GitHub-Event: pull_request` and the action `opened` arrives for a
  repository an application with previews enabled names
- **THEN** the pull request is reconciled and the endpoint answers 202 with the queued deployment

#### Scenario: An event the hub does nothing with
- **WHEN** a signed request arrives with `X-GitHub-Event: issues`, or with a `pull_request` action of `labeled`
- **THEN** the endpoint answers 202 with `[]` and nothing is written

### Requirement: A push matching no application answers 202 with an empty list, not a refusal

A push that matches no application SHALL NOT be a refusal: it SHALL answer 202 with `[]`, because a monorepo
pushing a directory this hub does not deploy is the ordinary case.

#### Scenario: A push touches a path no application watches
- **WHEN** a push's changed paths do not fall under any application's `base_dir` or `watch_paths`
- **THEN** the endpoint answers 202 with `[]`

### Requirement: `base_dir` and `watch_paths` decide which applications a push deploys

A push SHALL deploy an application when it touched a path under its base directory or under any of its watch
paths; an application with neither SHALL watch the whole repository, which is what every application meant
before this existed. The changed files SHALL come from the payload's per-commit `added`, `removed` and
`modified`, and when they cannot be trusted the application SHALL deploy: a payload with no commits in it, and
one carrying the 2048 GitHub caps a push at, say nothing reliable about what changed, and skipping a deploy on the
strength of a truncated list is the failure worth not having.

#### Scenario: An application has neither `base_dir` nor `watch_paths`
- **WHEN** an application names neither `base_dir` nor `watch_paths`
- **THEN** it is deployed by a push touching any path in the repository

#### Scenario: A push payload's commit list is truncated at GitHub's cap
- **WHEN** a push payload carries the 2048-commit cap GitHub applies
- **THEN** the affected applications deploy anyway, because a truncated list says nothing reliable about what
  changed

#### Scenario: A push payload carries no commits
- **WHEN** a push payload carries no commits at all
- **THEN** the affected applications deploy anyway, for the same reason

### Requirement: A deploy can be pinned to a chosen commit, and a push webhook always is

`Service.Deploy` SHALL take a `ref` — the API body's `ref`, `deploy_application`'s `ref`, and
`mach app deploy --ref` — that overrides the application's own source ref for that one deploy. A push webhook
SHALL use it to deploy exactly the commit that was pushed rather than whatever the branch has moved to since.

#### Scenario: The branch moves after a push
- **WHEN** a branch moves to a new commit after a push webhook has already dispatched a deploy for the pushed
  commit
- **THEN** that deploy still deploys the commit that was pushed, not the branch's current commit
