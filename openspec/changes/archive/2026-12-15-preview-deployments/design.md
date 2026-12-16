## Context

The proposal and its delta were drafted on 2026-09-13 as three sentences. This file records what was checked
against master at f98798d, what the deltas now say differently, the decisions the tasks lean on, and, under
`## Batch`, what this line shares with the other four of `batch/platform`.

What the code has today, and what each decision below starts from:

- Everything a deploy leaves behind is keyed by the application's id: the checkout is
  `<root>/<application id>` and the compose project is `model.ComposeProject(project, environment,
  application, application id)` (`internal/deploy/deploy.go`), a stack's owner is read from the id its
  project name ends with (`internal/hub/stacks.go`), and `containerReach` finds a container's project through
  that owner (`internal/hub/reach.go`).
- An application gets an address with no DNS record only through its host's wildcard domain:
  `ensureInstantDomain`, called from `finishDeployment`, writes `<application>-<environment>.<wildcard>` and
  proxies it to the service named like the application on port 80 (`internal/hub/proxy.go`).
- `POST /api/hooks/github/{source}` verifies `X-Hub-Signature-256` and then parses every body as a push
  (`Service.GitHubHookDeploy`, `internal/hub/gitsources.go`). It never reads `X-GitHub-Event`. A
  `pull_request` body has no `ref`, so today it answers 202 with `[]`.
- Only a GitHub App source has a webhook secret. `CreateDeployKeySource` stores none, and an empty secret
  answers 404, so a deploy-key source receives no webhook at all.
- The hub already calls GitHub outbound: `installationToken` exchanges an App JWT at a base url that is
  configuration (`internal/hub/githubapp.go`), so a test drives it against `httptest`.
- Nothing removes a stack from a host. `model.CommandKind` has `stop_stack` and no kind that brings a compose
  project down; `Service.DeleteApplication` deletes rows and sends the affected hosts their route set, and the
  containers keep running (`internal/hub/projects.go`; `model.ComposeProject`'s comment says an old stack is
  "to be brought down by hand").
- One host's deployments run in the order they were queued, and a deployment row is the queue: a hub that
  restarts picks queued rows up in `dispatchDeployments` on a five-second ticker (`internal/hub/hub.go`).
- A deploy resolves variables over four scopes, organization, project, environment and application, and adds
  the connection variables of the environment's managed databases (`Service.resolveVariables`).
- Since batch 3 a project-scoped read answers `store.ErrNotFound` through `reaches` and a write
  `ErrForbidden` through `mayOperate`; shared deploy inputs need `requireEveryProject`, and the operations
  that name a person's role `requireOwnerOrAdmin`. A clone token reaches `git` through `GIT_ASKPASS` and is in
  no argument (`secrets-off-argv`).
- GitHub runs no check for this repository (`.claude/rules/core.md`, "Checks"), so nothing here is verified
  by a remote run, and a hub may sit where GitHub cannot reach it.
- Plan limits count hosts (`hosted-mode`), not applications. The catalogue holds 146 tools today (148 when this
  line merges, 147 if `destroy_database` was left out; `tasks.md` 0.3) and the newest migration is
  `035_stack_revision.sql` (`037` when this line merges).

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| "Adds a route: a `pull_request` webhook beside the push webhook" | no route; the existing one reads `X-GitHub-Event` | a GitHub App posts every event it is subscribed to at one address |
| the webhook is the signal | a poll once a minute is the signal that always works, the webhook the faster one | the hub may not be reachable from GitHub, and GitHub does not send a lost delivery again |
| "Tears down a pull request's deployment" | a new command kind, `remove_application`, a persisted `removing` state and a sweep | nothing takes a stack off a host today, and a goroutine does not survive a restart or an offline host |
| "Deploys one stack per pull request" | a preview is an application row of its own | checkout, compose project, build log, address and container reads are all keyed by application id |
| no limit | a count cap, an age, a CPU and memory cap, one named host | a repository's contributors decide how many pull requests are open |
| nothing on who | reach to see, `mayOperate` to create and remove, `owner` or `admin` to enable | `project-access` shipped in batch 3 |
| nothing on forks or secrets | a fork is never previewed; a preview gets the `preview` environment's variables only | a preview runs a branch author's code |
| "Modified Capabilities: None" | `git-sources`, `wildcard-domains` and `variables` are modified | the webhook's dispatch, what a preview's address proxies to, and which scopes a preview is given |
| no migration | `038_previews.sql`, two tables | the settings and the preview's state have to outlive a hub process |

## Decisions

### A preview is an application row in the project's `preview` environment

A preview gets an `applications` row with its own id, in an environment named `preview`, and a `previews` row
that points at it. Everything keyed by application id then works unchanged: two previews and their base never
share a checkout or a compose project, a preview's containers resolve to the base's project for
`containerReach`, its deployments have their own numbers and build logs, and `Service.Deploy` and
`Service.Rollback` need no branch for it. The `deploys` requirement "The compose project name carries the
application id" is what makes this safe.

One environment per project, not one per pull request: a variable or a managed database set on `preview` once
serves every preview, and an environment per pull request would have to copy secrets from somewhere each time.

The copy is taken when the preview is created and is not kept in step with the base. A base whose source or
settings change afterwards affects new previews only; an existing one is removed and created again to pick
the change up. That is said on the projects page.

What is not copied, and why: `build_host_id` (a preview built on the base's build host would run a branch's
Dockerfile on a machine nobody named for previews, and `remove_application` would never reach the checkout
there; without a build host a built kind is built by the host that runs it, which is the `deploys` behaviour
"Five deploy kinds exist, three of which build an image first"); `watch_paths` (a `pull_request` payload carries
no file list to test them against); published `ports` (two stacks cannot bind one host port, and the preview is
reached through the proxy); a volume whose source is a host path (a preview must not write a production
directory; a named volume is per compose project and is kept). `extra` is copied as written: it is the
operator's own compose text and is not parsed here, which the settings form says.

Rejected: a `previews` table alone, with deployments pointing at a preview instead of an application. Every
keyed thing above would need a second key, and `containerReach` a second owner kind. Rejected: marking previews
with columns on `applications`; the state a removal needs (attempts, claim, reason) does not belong on every
application.

### The name comes from the pull request number or a checked label

`<base>-pr-<number>` and `<base>-<label>`. The number is an integer the hub parsed; the label is checked
against one pattern and refused otherwise. A branch name is never part of a name: it is checked by
`model.ValidRef` and used only as the ref of a deploy, where `internal/deploy` already refuses anything
`ValidRef` does not accept (the `deploys` requirement "Deploy arguments are refused before anything runs,
never sanitised", and CLAUDE.md's "rejected, never sanitised"). The whole name is then tested the way a deploy
would test it, through `model.ComposeProject` with a placeholder id, before a row is written, so a name that
cannot be deployed is a refusal at creation and not a failed deploy.

Rejected: a name derived from the branch by replacing characters. That is sanitising, and two branches can
collapse to one name.

### One reconciliation, three callers

`Service.reconcilePullRequest(ctx, org, base application, pull request, actor)` holds every rule of the
delta's requirement. The webhook, the poll and the manual request each turn what they have into the same
small value (number, state, head branch, head commit, head repository, base branch) and call it. It is
idempotent by two things in the store: the unique key `(base_application_id, kind, repository, number, label)`, so two
callers creating at once produce one row, and a compare-and-set on `commit`, so two callers seeing one new
commit queue one deploy. That is what lets the webhook and the poll run together, a redelivered webhook be
harmless, and two hub processes sweep the same rows.

A push does not deploy a preview. A preview's source `ref` is the head branch, so `pushMatches` would match
it and every commit would deploy twice, once for the push and once for `synchronize`. The push path skips an
application whose `preview_of` is set.

A pull request is previewed for a base application when the repository matches, the application's source
`ref` is the pull request's base branch, and previews are enabled. So `staging` deploying `develop` previews
pull requests into `develop`, and `production` deploying `main` previews those into `main`, each only if
turned on. `base_dir` and `watch_paths` are not consulted: in a monorepo, previews are turned on for the
applications that should have them.

### A deploy that is owed is a mark on the row, queued in one transaction

Six patches (put the commit back, clear it, a marker in `last_error` that a retry claimed) each left a gap:
a failed read of the application, a hub that stopped between two writes, or an error text another writer
overwrote left a preview undeployed until it expired. They are gone, and one mechanism replaces them.

- **State.** "A deploy is owed" is `previews.claimed_at` on an `active` row; no new column. It is written in the
  transaction that states the fact: `CreatePreview`'s insert and its revive, and `SetPreviewCommit`'s move. It is
  cleared only in the transaction that inserts the deployment rows. `last_error` is display only; nothing reads it
  as state. The commit always holds the head the preview is meant to run.
- **Who queues.** `OrgStore.QueueOwedPreviewDeploy` locks the row (`status = 'active' AND claimed_at IS NOT NULL
  FOR UPDATE`), reads the application and its hosts, inserts the rows through the helper `AddDeployments` uses,
  with the ref from the row (`commit_sha`, else `ref`), and clears the mark, in one transaction. The row lock is the
  exclusion and there is no lease. `Service` then writes the `action` event of a deploy and starts the dispatch.
- **Callers.** The webhook and the poll call it once after a create, a revive or a commit move and log a failure.
  A manual request calls it after a create or a move, and when the preview is already `active` with the same head
  or branch; its failure is `ErrPreviewDeploy`. The sweep calls it for every `active` row owed for more than a
  minute, and writes `last_error` only when the text differs.
- **Failures.** A failed read, a failed insert or a cancelled request rolls the transaction back and the mark
  stays, so the same request or the sweep queues it; no gap lies between a claim and a queue. A deploy that can
  never be queued, such as an application with no hosts, is tried every minute until the preview expires, with
  `last_error` saying so. Marking a preview `removing` drops the mark, so nothing is queued for it.

### The poll is the mechanism; the webhook makes it faster

The hub cannot rely on being reached. So the poll is always on for a GitHub App source that a preview-enabled
application names: once a minute, one installation token and one listing per repository, three pages at most.
That is 60 listings an hour per repository and 60 token exchanges an hour per source, against GitHub's limit of
5,000 requests an hour per installation. The token is minted per cycle and kept in a local variable, which keeps
the `git-sources` rule that nothing stores one.

Absence from a listing does not remove a preview. A preview is removed by the poll only after the pull request
itself was read as closed or gone. A failed call, a truncated listing or a rate limit therefore leave every
preview in place, and the settings carry `polled_at` and `poll_error` so the page can say why nothing
happened.

Where GitHub does reach the hub, `pull_request` arrives at the address the push webhook already has, under the
same signature, and calls the same reconciliation. An unverified body is never read for its event.

A deploy-key source has neither an API credential nor a webhook secret. Its applications get branch previews
made by hand, redeployed by an ordinary deploy or by the per-application hook, which a preview has like any
application.

Rejected: a workflow in the application's repository that calls the hub. It puts a hub token in a repository,
asks every repository to carry a file, and still needs the hub to be reachable. Rejected: polling with
`git ls-remote` on a host. That is a new command kind that runs on every poll, and it cannot tell an open pull
request from a closed one.

### Removal is a persisted state, a sweep and one new command kind

Closing a pull request writes `status = removing` and nothing else. A sweep on the hub's ticker, once a
minute, carries removals out. That is the cleanup guarantee: the intent is a row, so a hub restart, an offline
host, a hosted organization that lapsed and an agent too old to know the command all end the same way, with
the row still `removing`, `last_error` saying why, and the next sweep trying again. The sweep also starts at
hub start, as `dispatchDeployments` does.

The command is `remove_application`. CLAUDE.md allows a new kind as "a new constant, a new agent handler, and
an archived change that shipped it", which this change is. It is not an arbitrary command: the agent computes
the compose project name itself with `model.ComposeProject` from four checked values, runs
`docker compose -p <project> down --volumes --remove-orphans` as separate arguments, and deletes four paths
(the checkout, the generated directory, the key file and a static application's Dockerfile)
built from the checked id and project name under the deploy root. No value in it is a caller's string: the id
and the names come from the hub's own rows, and the agent checks them again. It lives in `internal/deploy`,
which already runs `docker compose` through its `Runner`. `down` with only `-p` finds the project by its
labels, so no compose file is needed and a checkout that is already gone does not block it.

The hub builds this command from a `previews` row and from nowhere else. `Service.DeleteApplication` is
unchanged: taking volumes away from an ordinary application on a delete is a product decision this change
does not make.

The names the compose project is made of cannot change under a live preview. The agent computes the project
from the names the hub sends, and after a rename `down -p` would name a project that does not exist, answer
success, and leave the stack and its volumes. So renaming a project or its `preview` environment is refused
while a preview under it is `active` or `removing`; a preview's own application cannot be renamed at all, and
the base's name is not part of a preview's project once the preview exists. Rejected: storing the compose
project on the row and sending that. It would remove the stack, but the next deploy of the preview would
still bring a second stack up under the new name.

The sweep never holds the hub's loop. `runCommand` waits up to the deploy timeout (20 minutes by default), so
each removal runs on its own goroutine, as a deployment does, and the ticker only starts a poll or a sweep
when the previous one has returned. A claim lasts the deploy timeout plus five minutes, so no second hub sends
the command while the first still waits, and it is cleared when the command answers, so a failure is retried
by the next sweep and not ten or twenty minutes later.

Ordering against deploys: the sweep does not send the command while a deployment of that application is
running, and `deployCommand` fails a claimed deployment whose preview is not `active`. So a stack is never
brought up after it was brought down. The wait is bounded by the deploy timeout, after which
`dispatchDeployments` fails the stale row.

The host's answer is not the end. The sweep writes `downed_at` and finishes the row only when a report newer
than that shows no container of the preview's compose project; a report that still shows one clears
`downed_at` and the command goes again. So "removed" is something the hub saw in a report, not something an
agent said, and the row and the application then go in one transaction. If the hub stops anywhere in between,
the next sweep resumes from the columns, and `down` on a project that is gone is success.

Keeping the row until that report is also what keeps alerts quiet. `compose down` removes running containers
inside one report interval, so ingest would see them vanish and raise `container_exited` and `stack_degraded`,
which nothing would ever resolve (`internal/hub/ingest.go`). Three things together close that, in the shape
`more-databases` gives a destroyed database:

- `removedOnPurpose(ctx, host, container model.Container) bool` answers yes for a container whose compose
  project ends in an application id when a `removing` preview names that application, and also when the hub
  finished removing that application from that host within the last ten minutes. The second half is for the
  report that lands after the finish, when there is no `removing` row left to find.
- The finish deletes and resolves: in the step that deletes the application and the row, any
  `container_exited` and `stack_degraded` alert still open for that compose project is resolved with its
  recovery event. That covers a preview that had crashed before it was removed, and an event written before
  the preview was marked.
- One ordering: ingest's ask-and-write for such a container, and the finish's delete-and-resolve, each run
  whole under the service mutex `removalEndMu`, held with no other lock. So a report cannot read the row,
  lose it to the delete, and then open an alert after the resolve has already run.

The store is asked only when a container whose project ends in an application id has left a report, so a
quiet report costs no query. The finished-removal record is a map on the service, `finishedRemovals`, keyed by
organization, host and application id (not the compose project string, which `removePreview` recomputes from the
current names) and valued with the time of the finish. It is read and written only under `removalEndMu`, which
ingest already holds when it asks and the finish already holds when it writes. The finish writes it after the
row is gone and drops entries older than ten minutes at the same time. Ten minutes is enough because the finish
happens only once the stored snapshot lacks the containers, and `diffContainers` replaces the snapshot before it
asks; the only report that can still ask after the finish is one already in flight between its replace and its
guard, which is seconds long. The record is lost on a restart, and nothing can ask after one: the in-flight
ingest died with the process and the next report is diffed against a snapshot that is already clean. One hub
process is assumed, as `removalEndMu` already assumes. A stack the hub did not remove, whatever its name, is
never silenced.

`more-databases`' rule, as it merges first: ingest writes events as usual; a destroy that ends ok deletes the
row and resolves any open `container_exited` and `stack_degraded`; after that a `machinator-db-<id>` with no
`databases` row raises nothing; and its ingest ask-and-write and its delete-and-resolve run under
`removalEndMu`. This line adds its case to that line's `removedOnPurpose`, matched by the container's compose
project and not its name, and takes the same mutex. If that line's destroy is left out, this line builds the
function, the mutex, the rule and the `down` helper itself (`tasks.md` 0.3).

Built images stay on the host and in a registry's per-application repository. The host's cleanup schedule
(`docker_prune`) removes the first; nothing here removes the second, which is listed under failure modes.

Rejected: `stop_stack` and deleting the rows. Stopped containers and their volumes stay on the host until a
cleanup schedule happens to take them. Rejected: removal inside the request or the webhook. It would be lost
on a restart and would make a webhook wait on an agent, which the `proxy` requirement "Nothing waits on an
agent inside a proxy configuration request" refuses for the same reason.

### A preview does not outlive a deletion above it, and is not edited from below

Deleting a base application, its environment or its project while a preview is `active` or `removing` is
refused, and the foreign keys on `previews` carry no cascade so the store enforces it too. They are
`NO ACTION`, not `RESTRICT`: `NO ACTION` is checked at the end of the statement, so deleting an organization, which
cascades to `applications` and to `previews` in one statement, still passes, while `RESTRICT` would fail it
on whichever row PostgreSQL reached first. Otherwise the rows a
removal needs would be gone while the stack runs. Deleting or updating a preview's own application through
the application doors, `Service.SetApplicationSettings` included, is refused for the same reason and because
the copied settings are the preview's limits: the preview's row is the only thing that takes its stack
down. A preview's application still takes a deploy, a rollback, a variable and a domain like any other.

These refusals are made in the store and surfaced by `Service`, each with one sentence: a write to a
preview's own application answers `a preview is changed through its base application`, and a delete or a
rename above a live preview answers `the application still has previews`. The management CLI writes the store without
`Service` (`machinator app set`, `app settings set`, `app remove`, `env remove`, `project remove`), so a check in
`Service` alone would leave a door open on the hub's own machine.

### Limits: a count, an age, a per-service cap and one host

- **Count.** `max_count` per base application, default 3, at most 20. `active` and `removing` both count,
  since a stack that is still on the host still uses it. Over the cap the webhook and the poll create nothing
  and record `preview_skipped` once per pull request per process; the poll creates it when a place frees,
  with no queue to maintain. The ceiling also bounds certificates: every preview hostname is one HTTP-01
  certificate (`wildcard-domains`), and a public certificate authority limits certificates per registered
  domain per week.
- **Age.** `max_age_days` since the last deploy, default 14. An expired pull request preview keeps a row so
  the poll does not create it again a minute later; a new commit or a manual request does.
- **CPU and memory.** A cap applied through the runtime settings override the agent already writes, to every
  service the settings name and to a generated application's one service. A `compose` application's services
  that its settings do not name are not capped: the hub does not read a compose file. The page says so.
- **Host.** One named host per base application, required. A preview never lands on the base's own hosts
  unless the operator names one of them.

None of these is a security boundary against the branch's author, who writes the compose file. The boundary
is which host is named, which is why naming it needs `owner` or `admin`.

### Who may see and trigger a preview

| Act | Check | Refusal |
|---|---|---|
| read a preview, list previews, read settings | `reaches(p, project)` | 404, or left out of a list |
| create or remove a preview | `act`, then `mayOperate(p, project)` | 403 on a project the principal reaches |
| write preview settings | `act`, then `requireOwnerOrAdmin(p)` | 403 |
| the webhook | the source's signature; acts as `ReachAll()` with the actor `hook` | 404 |
| the poll and the sweep | none; act as `ReachAll()` with the actor `preview` | |

Settings are an `owner` or `admin` act with a reach of every project because turning previews on gives code
execution on a host to whoever can push a branch to the repository, people the organization's members page
does not list. That is the batch 3 rule for shared deploy inputs ("Every organization-scoped write is sorted"
in the `project-access` design), applied to the one write here that is about a host and not about a project.

Every write records an `action` event naming the actor (CLAUDE.md). `Service` is the only door: the handlers,
the tools, the forms and the CLI parse, call and encode.

### A preview's variables stop at its environment

`resolveVariables` drops organization- and project-scope rows for an application whose `preview_of` is set.
The deploy and the resolved read share that function, so what the page shows is what the host gets. A
preview's build arguments follow, since they are a subset of the same list. The git credential and the
registry credential still travel with the deploy as they do for any application: they go to the host's agent,
not into the container, and the clone token keeps to `GIT_ASKPASS`.

This is the owner's decision 4. If the answer is the ordinary resolution, task 3.7 is not built and the delta's
requirement is removed.

### The address comes from the wildcard domain, and its target from the base

A preview is addressed by `ensureInstantDomain` exactly as an application is. The label is
`InstantLabel(<base>-pr-<n>, preview)`.

DNS is the owner's, and one existing path would write it: a host attached to a Cloudflare tunnel gets a proxied
CNAME for every domain it serves (`tunnels`, "The Cloudflare kind is reached only from internal/hub/tunnel" and
"Routes follow domains through a tunnel"). A preview's address is a domain row, so on such a host every pull
request would write a record. Previews are therefore refused on a host attached to a tunnel or a relay, and a
tunnel is refused on a host that enabled preview settings name or that still holds an `active` or `removing`
preview. Both refusals are made in `Service` (`SetPreviewSettings`, `AttachTunnel`, `AttachRelay`), which is
every caller's path: the CLI's `host tunnel attach` goes through the API, and `app preview settings` through
`Service`. With both refusals nothing in this change
creates, changes or reads a DNS record: the wildcard record is the one the owner already made.

The domain table is unique on `(host_id, domain)` and `SetDomain` is an upsert on that key
(`internal/hub/store/domains.go`), so two projects that each preview `web` for pull request 12 on one shared
host would have the second take the first's address. A preview never takes a name another application holds:
it is left without an address and says so in `last_error`. Ordinary applications keep today's behaviour.

The tunnel refusal keys on the host's rows, not on the settings: `AttachTunnel` writes a record for every
domain of the host, so it is refused while any `active` or `removing` preview's application names the host,
as well as while enabled settings do.

What it proxies to cannot be the preview's own name for a `compose` application: the compose file names its
services, and the base's primary domain is where the operator already said which one is public and on which
port. So the preview borrows the base's primary domain's service and port, and falls back to the rule every
instant address follows. For a generated application the service is named after the application by
`internal/deploy`, so it is the preview's own name.

`url` on a preview is read from its application's primary domain; nothing stores it.

## Data model

Migration `038_previews.sql`, every statement guarded (`.claude/rules/go.md`, "Migrations"). The number is
fixed by the batch's order (`## Batch`).

- `preview_settings`, the delta's columns; primary key `application_id`, foreign keys to `organizations(id)`
  and `applications(id)`, both cascading; checks on `max_count`, `max_age_days`, `cpus` and `memory`;
  row-level security enabled and forced, with 002's policy.
- `previews`, the delta's columns (`downed_at` and `claimed_at` nullable; `claimed_at` is the removal claim on
  a `removing` row and the deploy owed on an `active` one); primary key `id`; unique on
  `(base_application_id, kind, repository, number, label)` and on `application_id`; `kind`, `status` and
  `removal_reason` checked; foreign key to `organizations(id)` cascading, and to `applications(id)` twice, both
  with no `ON DELETE` clause (`NO ACTION`); an index on `(status)` for the sweep and on `(org_id,
  base_application_id)`; row-level security enabled and forced, with 002's policy.

Neither table has a `BYTEA` column or any sealed value: `previews` and `preview_settings` hold names, numbers,
times, a commit and error text, and a git source's sealed configuration is read only through
`OrgStore.GitSourceConfig`. `security-hardening`'s schema test, which merges after this line, has nothing here
to classify.

Both tables are new and no existing column changes, so the previous release serves on the migrated schema
(expand only). `host_id` carries no foreign key, as `applications.hosts` carries none (`projects` spec).

`model.Preview` and `model.PreviewSettings` are the delta's keys. `model.Application` gains `PreviewOf`
(`json:"preview_of"`), filled by a left join in the application reads, not by a query per row.
`model.CommandKind` gains `RemoveApplication`. Three event kinds are added: `preview_removed`,
`preview_removal_failed`, `preview_skipped`.

## Surface

| Door | What |
|---|---|
| API | the five routes of the delta's table; `POST /api/hooks/github/{source}` reads `X-GitHub-Event` |
| MCP | `list_previews`, `get_preview_settings` (read); `set_preview_settings`, `create_preview`, `remove_preview` (act); the batch count plus five (`tasks.md` 0.3): 146 becomes 151 alone; 153 at this line's merge, or 152 if `destroy_database` was left out |
| CLI | `machinator app preview list [PROJECT]`, `settings PROJECT ENV APP [flags]`, `add PROJECT ENV APP (--pr N \| --branch B --label L)`, `remove ID` |
| Dashboard | on the projects page, per application: its previews (status, address, last error, remove), a create form, and the settings form for an owner or an admin; `POST /applications/{id}/previews/settings`, `POST /applications/{id}/previews`, `POST /previews/{id}/remove` |

| Write | Event | Subject | Message |
|---|---|---|---|
| settings | `action` | the base's name | `preview settings of <base> changed by <actor>` |
| the environment | `action` | `preview` | `environment preview added by <actor>` |
| create | `action` | the preview's name | `preview <name> of <base> created for pull request #<number> by <actor>`, or `for branch <ref>` |
| remove request | `action` | the preview's name | `preview <name> of <base> removal requested by <actor>` |
| removed | `preview_removed` | the preview's name | `preview <name> of <base> removed (<reason>)` |
| removal failed | `preview_removal_failed` | the preview's name | `preview <name> of <base> could not be removed`, the host's error in `last_error` only |
| skipped | `preview_skipped` | the base's name | `preview of <base> for pull request #<number> skipped: <reason>` |

A deploy of a preview records the events any deploy records. No event carries what the stack printed
(`project-access`, "No organization-scoped record carries what an application printed"): the agent's error
stays on the `previews` row, which is read through the project.

Errors, each written once and mapped by the API's one error writer:

| Error | Text | Status |
|---|---|---|
| `ErrPreviewKind` | `previews need an application that is cloned` | 400 |
| `ErrPreviewHost` | `the preview host needs a wildcard domain and its proxy on` | 400 |
| `ErrPreviewHostTunnel` | `the preview host is reached through a tunnel` | 400 |
| `ErrPreviewAddress` | `the address is already used on the preview host` | none; written to `last_error` |
| `ErrHostHasPreviews` | `the host is a preview host` | 409 |
| `ErrPreviewSource` | `a pull request preview needs a GitHub App git source` | 400 |
| `ErrPreviewFork` | `the pull request's head is in another repository` | 400 |
| `ErrPreviewName` | `the preview's name is not usable` | 400 |
| `ErrPreviewsDisabled` | `previews are not enabled for the application` | 409 |
| `ErrPreviewLimit` | `the application already has its maximum number of previews` | 409 |
| `ErrHasPreviews` | `the application still has previews` | 409 |
| `ErrPreviewFilter` | `an application needs its project and environment, and an environment its project` | 400 |
| `ErrIsPreview` | `a preview is changed through its base application` | 409 |
| `ErrPreviewRequest` | `name either a pull request or a branch with a label` | 400 |
| `ErrPreviewClosed` | `the pull request is not open` | 400 |
| `ErrPreviewBase` | `the pull request does not target the branch the application deploys` | 400 |
| `ErrPreviewRef` | `the branch or commit is not usable` | 400 |
| `ErrPreviewDeploy` | `the preview's deploy could not be queued; try again` | 503; the deploy stays owed |

## Failure modes

- **The agent says it removed the stack and it is still there.** The next report shows it; `downed_at` is
  cleared and the command is sent again.
- **The host is offline, or the agent is older than this change.** The removal fails and is retried every
  minute without limit; one `preview_removal_failed` event on the first failure and one an hour after. The
  preview stays listed as `removing` with the error. It counts against the cap until it is gone.
- **The host never comes back.** Its previews stay `removing`, count against the cap and keep their base
  application from being deleted. The way out is to delete the host, which is the statement that it is gone.
- **The host was deleted.** The sweep finds no host and finishes the removal without a command. Whatever ran
  there is no longer machinator's to reach.
- **A deploy could not be queued.** The preview keeps the head, the deploy stays owed in `claimed_at`, a manual
  request answers 503, and the sweep queues it once it has been owed for a minute.
- **The hub stops mid-removal.** The row is still `removing`; a claim older than the deploy timeout plus five
  minutes is taken again.
- **The base application's source is pointed at another repository.** Rows keep the repository they were
  created from, so the new repository's pull requests neither redeploy nor close the old previews; those
  expire by age or are removed by hand.
- **A disable is retried.** Removal is decided by the saved settings being disabled, not by the change, so a retry
  after a failed follow-up still marks the previews `removing`.
- **The preview host is changed, or previews are disabled, with previews still there.** They stay on the old
  host until removed, and a tunnel stays refused on that host until the last one is gone.
- **A closing webhook is lost, or never sent.** The poll reads the pull request as closed within a minute.
- **GitHub is down, rate limits the installation, or the App lacks the permission.** Nothing is created and
  nothing is removed; `poll_error` says so on the settings. Previews that exist keep running and still expire
  by age, which needs no GitHub.
- **The App was uninstalled or the git source deleted.** A source in use cannot be deleted
  (`ErrGitSourceInUse`); an uninstalled App fails the poll as above, and the age limit removes what is left.
- **A pull request is opened by a fork.** Ignored without an event: anybody can open one, and an event per
  attempt would be a way to fill the log.
- **Many pull requests at once.** At most `max_count` previews per application exist; the rest are skipped
  with one event each per process and picked up as places free. The preview host's deployments run one at a
  time, in order (`deploys`).
- **A commit lands while the preview is deploying.** A second deployment is queued behind the first on the
  same host; the last one queued is the newest commit.
- **The pull request closes while the preview is deploying.** See "Ordering against deploys" above.
- **The compose file binds a host port or mounts a host path itself.** The hub does not read a compose file.
  A port collision fails the deploy with the build log saying so. A host path is mounted. That is why the
  preview host should run nothing else that matters, and why naming it needs `owner` or `admin`.
- **The preview host's wildcard domain is cleared.** `RemoveInstantDomains` takes the addresses away as it
  does for every application; previews keep running with an empty `url` until they are removed.
- **A certificate cannot be issued**, for instance at the authority's weekly limit. The address is served over
  plain HTTP (`proxy`, "A domain that cannot get a certificate is served over plain HTTP").
- **The base application is renamed or its source changed.** Existing previews keep their names and their
  copy. A pull request that closes is still matched to its row by repository and number.
- **Two environments of one project hold an application of the same name, both with previews on, deploying
  the same branch.** Both want `<name>-pr-<n>` in `preview`; the second is skipped with `preview_skipped`.
  Previews are turned on for one of them.
- **The address is taken.** See "The address comes from the wildcard domain": the preview runs with no address
  and `last_error` says why.
- **The name is taken.** Somebody added an application called `web-pr-12` to `preview` by hand. The preview is
  not created: `the preview's name is not usable` for a manual request, `preview_skipped` otherwise.
- **Images in a registry.** An application with a build host pushes to a repository named after the preview's
  application id. Nothing deletes it; the registry's own retention does.
- **A hosted organization lapses.** It is not polled, and its agents are refused, so its previews stay
  `removing` or `active` until it is reactivated, as its applications stay.
- **Rollback to the previous release.** It knows neither table nor the command kind: a preview appears as an
  ordinary application in `preview`, nothing updates or removes it, a push to its branch deploys it again,
  and deleting a base application that has `previews` rows fails on the foreign key with a 500. So before an
  older release is installed, previews are turned off on every application and `machinator app preview list`
  is read until it is empty; the README's install section says so (`tasks.md` 11.2). Turning the feature off
  without changing release is the same first step.

## Testing

- `internal/model`: names, labels, the copied settings, `preview_of` in JSON.
- `internal/hub/store` on `storetest.Open(t)`: the migration, the checks, the foreign keys that refuse,
  another organization's handle reading nothing, the schema test passing both tables untold, two goroutines
  creating one preview, the compare-and-set on `commit`, the claim.
- `internal/hub` on `storetest.Open(t)` with a fake agent and an `httptest` GitHub: the reconciliation as one
  table over row state and pull request state; the poll; the sweep against an answering host, an offline one,
  an agent that refuses the kind and a deleted host; the cap; the age; the principals table.
- `internal/deploy` with its recording `Runner`: the exact arguments of `down`, the three deleted paths, the
  refusals.
- `internal/agent`: the dispatch of the new kind.
- `internal/hub/api` with `httptest`: the five routes, the webhook's event dispatch, the completeness table.
- `internal/hub/mcp` over the in-memory transport: the five tools, parity, the schema file, the count.
- `internal/hub/web` and `internal/cli` through `Run`.
- `internal/e2e`: a signed `pull_request` webhook against a hub and an agent with a fake `docker`, from opened
  to removed.
- A browser drive on a scratch database (`tasks.md` 9.3).

No test reaches GitHub or a real host: GitHub is `httptest`, the host is the fixture's agent.

## Batch

`batch/platform` is cut from master at f98798d. This line is `feat/preview-deployments`, with a draft pull
request into the batch branch, merged with `git merge --no-ff` when its quick part passes
(`.claude/rules/gates.md`). The batch's order is fixed: `more-databases` (`036`), `provisioned-servers-in-projects`
(`037`), this line (`038`), `security-hardening` (`039`); `hub-backup` takes no migration and may merge in any
position. This line is third; `security-hardening` merges last so that its new schema test classifies every
`BYTEA` column the others add, and this line adds none.

**Shared code this line reuses.** `more-databases`, merging first, builds the `compose … down` helper in
`internal/deploy` and `removedOnPurpose` in `internal/hub/ingest.go`. This line calls the helper and adds its
case to the function, and must not build its own of either. `more-databases` adds no button to
`templates/projects.html`.

**The tool count.** 146 today; `more-databases` makes it 147 and `provisioned-servers-in-projects` 148; this line
adds five and asserts 153 on `batch/platform` at its merge position, or 152 if `tasks.md` 0.3 finds that
`destroy_database` was left out: the assertion is the batch count plus five.

| File or area | Also touched by | How it is kept apart |
|---|---|---|
| `internal/hub/store/migrations/` | `more-databases` (`036`), `provisioned-servers-in-projects` (`037`), `security-hardening` (`039`); `hub-backup` takes none | one new file each; this line's is `038_previews.sql` |
| `internal/model/model.go` (`CommandKind`, `AllCommandKinds`), `Execute`'s switch and `timeoutFor` in `internal/agent/agent.go` | `more-databases` (`remove_database`) | one constant, one list entry and one `case` each; a conflict in the list keeps both |
| `internal/deploy` (a `compose … down` call) | `more-databases` (`RemoveDatabase`, which builds the helper) | this line calls the first's `down` helper, and writes one only in the fallback of `tasks.md` 0.3 |
| `internal/hub/ingest.go` (a running container that is gone) | `more-databases` (builds `removedOnPurpose` for `machinator-db-<id>`) | this line adds its case to that function, and creates it only in the fallback of `tasks.md` 0.3 |
| `internal/hub/hub.go` (`Run`'s tickers) | `security-hardening` (its rotation tick, merging after) | one ticker and one `case` each |
| `internal/hub/api/table.go`, the OpenAPI document, `reach_test.go`'s completeness table | `provisioned-servers-in-projects` (`POST /api/cloud/servers/{id}/reboot`), `more-databases` (`destroy`) | rows are appended; each line adds its own entries to the completeness table |
| `internal/hub/mcp/mcpserver.go`, `parity_test.go`, `testdata/tool_inputs.json`, the tool count in `TestListTools`, `http_test.go`, `internal/e2e` and `README.md` | `more-databases` (`destroy_database`, 147), `provisioned-servers-in-projects` (`reboot_server`, 148); `hub-backup` adds none | this line asserts the batch count plus five (`tasks.md` 0.3): 146 + 2 + 5 = 153, or 152 if `destroy_database` was left out |
| `internal/hub/projects.go` (the three deletes, `UpdateApplication`), `internal/hub/store/projects.go` (the application reads) | `provisioned-servers-in-projects` (a host's tags removed with the host; a project on a cloud server) | different functions |
| `internal/hub/gitsources.go`, `internal/hub/proxy.go`, `internal/hub/deploys.go`, `internal/hub/tunnels.go` (one refusal in the attach) | none by their proposals | |
| `internal/hub/databases.go` (`resolveVariables`) | `more-databases` (engines, removal) | different functions of the file |
| `internal/hub/web/web.go` (the mux), `templates/projects.html` | `provisioned-servers-in-projects` (the cloud page, not this template); `more-databases` adds none | this line adds its own handler file and one block in the template |
| `internal/cli/projects.go` (`runApp`) | none | |
| `internal/e2e/e2e_test.go`, `README.md` | all five | each adds its own section |
| `openspec/specs/{api,mcp,store,cli,dashboard}/spec.md` at archive | all five | hand edits listed per change, made in merge order |

`security-hardening` moves where the secrets key is kept. This line reads a git source's sealed configuration
only through `OrgStore.GitSourceConfig`, as a deploy does, so it follows whatever that line does to the key
with no change of its own.
