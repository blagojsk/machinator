# Deploys

## Purpose

Deploys turns a git repository with a `compose.yml` into a running application: queuing one deployment row per
host, dispatching it to the agent, and recording what came back. It covers the deploy and rollback commands, the
webhook that triggers a deploy, and how their credentials, logs and results move safely between the hub and a
host.

## Requirements

### Requirement: A deploy queues one row per host and does not wait for it to run

`Service.Deploy` SHALL resolve the application's variables, write one `deployments` row **per host the
application names**, and return them still `queued`, because a deploy is minutes of work on a host and no request
SHALL wait for it. `Service.Deploy` SHALL accept an optional `ref` — a branch, a tag or a commit that overrides
the application's own for that one deploy — stored as a column on the row and not only as a field in the command,
because the row is the queue and the process that dispatches it is not always the one that wrote it. A dispatcher
SHALL then claim each row, send that host one command, and write back what came home — the commit, the image set,
the build log and the outcome.

#### Scenario: An application names several hosts
- **WHEN** `Service.Deploy` is called for an application that names three hosts
- **THEN** it writes three `deployments` rows, one per host, all `queued`
- **AND** it returns those rows without waiting for any host to run its deployment

#### Scenario: A deploy overrides the application's ref
- **WHEN** a deploy is requested with a `ref` that differs from the application's own source ref
- **THEN** that `ref` is stored on the deployment row and used for that one deploy only

### Requirement: The deployment row is the queue and is claimed exactly once

A deployment SHALL be a row before it is a command. The claim, `UPDATE ... WHERE status = 'queued'`, SHALL be what
hands a row to exactly one dispatch. This SHALL let `mach app deploy` queue a deploy straight into the database
with no hub process attached to it, and SHALL stop a hub restart from losing a deployment that had not yet been
handed over. The dispatch ticker SHALL run every five seconds and SHALL fail every deployment a restart left
`running`, because nothing is waiting for it any longer.

#### Scenario: A hub restarts mid-deployment
- **WHEN** a hub restarts while a deployment row is in status `running`
- **THEN** the next dispatch tick marks that row failed, because nothing is still waiting on it

#### Scenario: A deploy is queued with no hub process attached
- **WHEN** `mach app deploy` writes a `queued` row directly into the database with no hub process running at the
  time
- **THEN** a later dispatch tick claims and dispatches that row

### Requirement: The deploy command carries a `deploy` key with the application's full deploy spec

`deploy_application` and `rollback_application` SHALL extend `model.CommandKind`, and the command SHALL gain one
key, `deploy`, carried only by those two kinds and, reduced to the application's id, name, project, environment and
kind, by `remove_application`, which the hub sends for a preview alone (see the `preview-deployments` spec). It SHALL
hold the application's id and name, the project and
environment names, the kind, the source (`url`, `ref`, `path`), the application's `settings` (see the
runtime-settings spec), and the resolved variables in clear, and for a rollback the recorded image set and
commit. When the application names a git source, the payload SHALL carry four more keys (see the git-sources
spec): `ref`, the branch, tag or commit this one deploy overrides the application's own with; `base_dir`, the
directory inside the repository it lives in; `clone_url`, a url a GitHub App's installation token was just minted
into; and `deploy_key`, an OpenSSH private key — the last two **in clear**, for the same reason and over the same
channel as the variables. The variables SHALL travel in clear because they have to: they become the application's
`.env` on the host, and nothing on a host can open a ciphertext the hub sealed. The channel SHALL be the agent's
own authenticated long-poll over the TLS the reverse proxy terminates, and the file the variables land in SHALL
be mode 0600.

#### Scenario: An application names a git source
- **WHEN** an application that names a git source is deployed
- **THEN** its deploy payload carries `ref`, `base_dir`, `clone_url` and `deploy_key` in addition to the base
  `deploy` keys, with `clone_url` and `deploy_key` in clear

#### Scenario: Variables reach the host in clear
- **WHEN** a deploy payload is sent to the agent
- **THEN** the resolved variables travel in clear over the agent's authenticated long-poll and are written to a
  mode 0600 file on the host

### Requirement: The agent executes a deploy through a fixed sequence in `internal/deploy`

The agent's executor SHALL live in `internal/deploy`, beside `internal/collect` rather than inside it, because a
collector reads what a host is and this changes it. It SHALL take a `Runner` and a working-directory root
(`MACHINATOR_AGENT_DEPLOY_ROOT`, default `/var/lib/machinator/apps`), and SHALL keep one directory per
**application id**, because an id cannot be renamed and cannot hold a path separator. It SHALL perform, in order:

1. `git clone --depth 1 --branch <ref> <url> <dir>` into a fresh directory, or, in one that already exists,
   `remote set-url origin <url>`, `fetch --depth 1 origin <ref>`, `checkout --force FETCH_HEAD`. A deploy that
   names its own `ref` SHALL fetch and check that out on top; a commit the shallow clone does not hold SHALL be
   fetched with `fetch --unshallow`, which is the only price a deploy of an older commit pays.
2. Write `.env`, mode 0600, beside the compose file (`<base_dir>/<path>` inside the checkout) from the resolved
   variables sorted by name.
3. Write `machinator.settings.yml` beside the compose file when the application has runtime settings, or remove
   the one an earlier deploy left when it has none.
4. Run `docker compose -p <project>-<environment>-<application>-<application id> -f <path> [-f the settings
   override] pull`, then `up -d --remove-orphans`.
5. Record the image set with `docker compose ... ps --format json` — read in both shapes it has had, an array and
   one object per line — and `docker image inspect` per image, which yields `service → repository@sha256:…`, or
   the local image id where the registry gave no digest. Then run `git rev-parse HEAD` for the commit.

#### Scenario: An older commit needs the shallow clone unshallowed
- **WHEN** a deploy names a `ref` that the shallow clone does not already hold
- **THEN** the agent runs `fetch --unshallow` before checking out that ref

### Requirement: Deploy arguments are refused before anything runs, never sanitised

Every argument SHALL reach `exec.Command` as a value of its own. A `ref` that is not `[A-Za-z0-9._/-]+`, a `url`
that is not `https://`, `ssh://`, `file://` or `git@host:path`, a compose path that climbs out of the checkout, a
commit that is not a git object name, an application id that is not eight hex characters, or a compose project
name docker compose could not take SHALL be refused before anything runs, never sanitised. `file://` SHALL be
accepted as the fourth url form on purpose: it names a repository on the host itself, a mirror or a bare
repository beside the agent, and it is what makes the manual check in CLAUDE.md possible without a registry.

#### Scenario: A ref containing shell metacharacters is refused
- **WHEN** a deploy names a `ref` that does not match `[A-Za-z0-9._/-]+`
- **THEN** the deploy is refused before the clone runs, and the value is never sanitised

#### Scenario: A compose path escaping the checkout is refused
- **WHEN** a deploy's compose path climbs out of the checkout directory
- **THEN** the deploy is refused before anything runs

### Requirement: An application's url may not carry a credential

Over `https://` no userinfo SHALL be allowed at all, because a forge takes a token as the username with no
password, and `https://user:token@host/repo` would put a secret in clear in two places the hub serves: git writes
the url it was given into the checkout's `.git/config`, and the deploy writes it into the build log. Over
`ssh://` only a password SHALL be refused, since there the credential is a key on the host and
`ssh://git@host/path` is ordinary. A private repository the host has no key for SHALL be reached through a git
source instead (see the git-sources spec) — the one url in machinator that may carry a credential is the one the
hub mints itself for one deploy.

#### Scenario: A URL with an embedded token is refused
- **WHEN** an application's own url is `https://user:token@host/repo`
- **THEN** it is refused, because `https://` admits no userinfo at all

### Requirement: The compose project name carries the application id

The compose project name SHALL be `<project>-<environment>-<application>-<application id>`, a fourth part beyond
the three names, because `-` is both the separator and a character a name may contain, so the names alone are
ambiguous — project `a-b` in environment `c` and project `a` in environment `b-c` join to the same string — and
two applications sharing a compose project would share its containers, which the next `up --remove-orphans` would
take away. Renaming a project, an environment or an application SHALL therefore change the compose project key
and leave the old stack running under the old one, to be brought down by hand: visible and recoverable, which
deleting a neighbour's containers is not.

#### Scenario: Two applications would otherwise collide
- **WHEN** project `a-b` in environment `c` and project `a` in environment `b-c` are compared without the
  application id
- **THEN** they would join to the same compose project string, which the application id in the project name
  prevents

### Requirement: The build log records the combined output of every deploy step

The build log SHALL be the combined stdout and stderr of every step, each under the `$ command` line that
produced it, in order, and it SHALL be recorded whether the deploy worked or not, because what a failed deploy
printed is the whole of why it failed.

#### Scenario: A deploy step fails
- **WHEN** any step of a deploy fails
- **THEN** the build log still records the combined stdout and stderr of every step run so far, in order

### Requirement: The build log also arrives live while the deployment runs

The dispatch SHALL open a stream for the deployment and put its id on the command; `internal/deploy` SHALL take an
`io.Writer` beside the log it returns and echo every line into it as the step producing it runs, so
`/deployments/{id}` shows the build happening rather than waiting for it. The stream SHALL be a copy and never the
record: the whole log SHALL still be written with the result, a progress writer that fails SHALL be dropped
without failing the deploy, and an agent that cannot open the stream SHALL deploy exactly as it always did. A
running deployment read through `GET /api/deployments/{id}` SHALL carry `stream_id`, an added key, and only while
it is running on the hub process that is running it, because the stream is that process's memory and never a
column.

#### Scenario: A progress writer fails mid-stream
- **WHEN** the live stream's progress writer fails while a deployment is running
- **THEN** the deploy carries on and the writer is dropped, and the whole log is still written with the result

#### Scenario: An agent cannot open the stream
- **WHEN** an agent cannot open the build-log stream
- **THEN** the deploy still runs exactly as it always did, without the live stream

### Requirement: Rolling back is a digest override brought up with every file the application has

`Service.Rollback` SHALL name one earlier deployment — the one asked for, or the application's previous succeeded
one — and put every host back to that deployment's image set. The agent SHALL write `machinator.rollback.yml`
beside the compose file pinning each service's `image:` to the recorded digest, check out the recorded commit,
and bring the application up with **every** file it has: the compose file, the settings override when there is
one, and the digest pin last, because a pin is the most specific thing said about a service. A rollback SHALL NOT
pull: the images it names are the ones that were running. A deploy after a rollback SHALL remove the override.

#### Scenario: A rollback with runtime settings and a digest pin
- **WHEN** a rollback runs for an application that also has runtime settings
- **THEN** the agent brings the application up with the compose file, the settings override and the digest pin,
  in that order, and does not pull any image

#### Scenario: A deploy follows a rollback
- **WHEN** a deploy runs after a rollback left `machinator.rollback.yml` in place
- **THEN** that deploy removes the rollback override

### Requirement: Five deploy kinds exist, three of which build an image first

`compose` SHALL bring up the repository's own compose file. `image` SHALL deploy a generated one-service compose
file from `source.image`, whose one service is named after the application, with its ports, volumes and limits
coming from the settings override like any other service's. `dockerfile`, `static` and `buildpack` SHALL build an
image and then deploy exactly that generated compose file naming it (see the build-packs spec).

#### Scenario: An `image` kind deploy
- **WHEN** an application of kind `image` is deployed
- **THEN** the hub generates a one-service compose file from `source.image`, naming the service after the
  application, and applies the settings override to it like any other service

### Requirement: The source object grows keys rather than changing shape

The source object SHALL carry `url` (the repository), `ref` (the branch or tag, default `main`), `path` (the
compose file inside it, default `compose.yml`), `image` (the reference an `image` application runs), and
`dockerfile`, `context`, `build_dir` and `builder` (what a built kind is built from). `ref` SHALL be read as a git
ref only when `url` is set; with no `url` it SHALL mean what `app add --source-ref` has always meant — what the
kind points at — and an `image` application SHALL read it as its image.

#### Scenario: An `image` application's ref
- **WHEN** an `image` application has no `url` set
- **THEN** its `ref` is read as the image it runs, not as a git ref

### Requirement: The deploy webhook authenticates by HMAC signature, not a bearer token

`POST /api/hooks/{application_id}` SHALL carry no bearer token: its credential SHALL be
`X-Hub-Signature-256: sha256=<hex HMAC-SHA256 of the raw body>` under the application's own hook secret, compared
in constant time, and it SHALL deploy with the actor `hook`. It SHALL be registered outside the API's allowlist
exactly as `/api/agent/*` is, because a git host pushes from wherever it runs. An unknown application, one with no
hook, a missing signature and a wrong one SHALL all answer **404**, so the endpoint says nothing about what a hub
holds.

#### Scenario: A wrong signature is indistinguishable from an unknown application
- **WHEN** a request to `POST /api/hooks/{application_id}` carries a wrong `X-Hub-Signature-256` value
- **THEN** it answers 404, the same answer as for an application that does not exist

### Requirement: Three credentials can trigger a deploy, each checked at its own door

`Service` SHALL never check a scope itself. `/api/*` and `/mcp` SHALL check the `act` scope on an API token before
calling `Service` for a deploy; the dashboard SHALL check the viewer's role with `requireOperator`; the webhook
SHALL check the HMAC signature. A hook's principal SHALL therefore carry its organization and nothing else —
inventing an act-scoped token for it would name a credential that does not exist — and the authority it stands for
SHALL be the narrowest there is: deploy the one application whose secret signed the body.

#### Scenario: A hook principal cannot act beyond its one application
- **WHEN** a webhook request is authenticated by its HMAC signature
- **THEN** the resulting principal carries only the organization, and it deploys only the one application whose
  secret signed the body

### Requirement: The hook secret is sealed, not hashed

The hook secret SHALL be the one credential in machinator that is sealed rather than hashed, because a signature
over a request body is an HMAC keyed by the secret itself, and a SHA-256 of it would verify nothing at all. It
SHALL be stored the way a variable's value is — AES-256-GCM under the organization's own derived key, with the
organization id as the additional data — and SHALL be shown once, when it is created or rotated. A hub with hooks
SHALL need a secrets key (`security` spec), which a hub with variables already does.

#### Scenario: A hook secret is created
- **WHEN** an application's hook secret is created or rotated
- **THEN** it is shown once and stored sealed under the organization's derived key, never in clear and never as a
  hash

### Requirement: A host needs `git` and `docker compose` to deploy, and `pack` to build a buildpack application

Neither `git` nor `docker compose` SHALL ship with the binary. `deploy/install.sh agent` SHALL say so when either
is missing rather than failing later on the host, and the agent's systemd unit SHALL carry
`StateDirectory=machinator` so `ProtectSystem=strict` leaves the deploy root and the backup spool writable. A host
that builds a `buildpack` application SHALL need `pack` as well, installed by `install.sh agent --with-pack`, and
a host that relays for hosts with no public address of their own SHALL be prepared by `install.sh agent --relay`
(see the tunnels spec). The container agent (`Dockerfile.agent`) SHALL carry none of them and therefore SHALL
monitor but neither deploy nor back up — a dump is `docker exec` through the same CLI; giving it these tools is
what would change that.

#### Scenario: A host is missing docker compose
- **WHEN** `deploy/install.sh agent` runs on a host without `docker compose`
- **THEN** it reports the missing dependency instead of letting a later deploy fail on it

#### Scenario: The container agent cannot deploy
- **WHEN** the container agent (`Dockerfile.agent`) is asked to deploy or back up
- **THEN** it cannot, because it carries none of `git`, `docker compose` or `pack`

### Requirement: One host's deployments run in the order they were queued

A request's own rows SHALL be one per host and SHALL start on a goroutine each. The dispatcher, which may pick up
several rows for one host at once after a restart, SHALL group them by host and run each host's rows in order. The
agent SHALL run what it is given one at a time, because a goroutine per row would decide the order they arrive in
by a race, and the last to arrive would be the one that decides what runs on that host.

#### Scenario: A restart leaves several queued rows for one host
- **WHEN** a hub restart leaves several `queued` deployment rows for the same host
- **THEN** the dispatcher groups them by host and runs that host's rows in the order they were queued

### Requirement: A rollback uses the application's current source with the recorded commit and image set laid over it

An application whose repository url or compose path changed after the deployment being returned to SHALL fetch
that commit from the new repository; the images SHALL still be pinned by digest, so what comes up is still the
recorded set, but the compose file around them is the current source's. `deployments` SHALL NOT have a column
recording the source as it was, which is what would close this gap.

#### Scenario: A repository url changes before a later rollback
- **WHEN** an application's repository url has changed since the deployment being rolled back to
- **THEN** the rollback fetches the recorded commit from the new url, and the images running are still the
  recorded, digest-pinned set

### Requirement: A deploy fails when its host cannot be reached, within a fixed timeout

A host that is not polling SHALL get a `queued` row like every other, and the dispatch SHALL fail it at once with
a log saying the host is not reporting — the same answer `ErrHostUnreachable` gives a restart, written down
instead of returned. A host that took the command and never answered SHALL be failed by the deploy timeout: 20
minutes in the hub, 15 in the agent, so the hub is still waiting when the agent gives up and says why. Commands run
one at a time per host, so a deploy SHALL hold that host's queue for as long as it takes.

#### Scenario: A host is not polling when a deploy is queued
- **WHEN** a deployment row is queued for a host that is not currently polling
- **THEN** the dispatch fails that row at once, logging that the host is not reporting

#### Scenario: A host takes the command and never answers
- **WHEN** a host accepts a deploy command and does not answer within 15 minutes
- **THEN** the agent gives up and reports why, and the hub — waiting up to 20 minutes — is still waiting when it
  does

### Requirement: A deploy's outcome is an event, not an alert

`deploy_succeeded` (info) and `deploy_failed` (warning) SHALL name the application and the host. Neither SHALL be
in the alerting vocabulary, because an alert is a state that resolves itself and a deploy is an act that ended.

#### Scenario: A deploy fails
- **WHEN** a deploy fails
- **THEN** a `deploy_failed` event names the application and the host, and it is not treated as an alert
