# preview-deployments Specification

## Purpose
A preview is a short-lived copy of an application, deployed from a pull request or a branch to one named host on
an instant address, and removed from that host when the pull request closes, when it has gone unused, or when
somebody removes it. This capability covers the settings that turn previews on for an application, the three
ways a preview is created, how it is named, addressed, limited and removed, and who may see and trigger one.

## Requirements

### Requirement: A preview is an application of its own, in the project's `preview` environment

A preview SHALL be an ordinary `applications` row with an id of its own, in the environment named `preview` of
the base application's project, so that its deployments, build logs, compose project, checkout, container reads
and domains are the ones every application already has. The environment SHALL be created, with an `action`
event, the first time previews are enabled in a project that has none of that name; one that exists SHALL be
used as it is.

A preview SHALL copy from its base application `kind`, `source` (with `ref` set to the head branch), `source_id`,
`base_dir` and `registry_id`; its `hosts` SHALL be the one preview host of the base application's preview
settings; its `build_host_id` and its `watch_paths` SHALL be empty, so a preview that is built is built on the
preview host and on no other. Its runtime settings SHALL be the base
application's with every `ports` entry removed, every `volumes` entry whose source is a path removed (a named
volume is kept), the key of a generated application's own service renamed to the preview's name, and `cpus` and
`memory` of every service the settings name, and of a generated application's own service, set to the smaller of
its own value and the preview settings' cap.

`model.Application` SHALL gain `preview_of`: the base application's id, and `""` for an application that is not
a preview. A preview SHALL be read through the project it belongs to like any application: a principal that
does not reach the project gets 404, and another organization's preview is a 404.

#### Scenario: A preview is created for an application with a published port
- **WHEN** a preview is created from a base application whose runtime settings publish port `8080:80`
- **THEN** the preview is an application in the project's `preview` environment whose `preview_of` is the base's id
- **AND** its runtime settings carry no `ports` entry
- **AND** its `hosts` is the preview host alone

#### Scenario: The base application is built on a build host
- **WHEN** a preview is created from a base application that names a build host
- **THEN** the preview's `build_host_id` is empty and its deploy builds on the preview host

#### Scenario: Previews are enabled in a project with no `preview` environment
- **WHEN** previews are enabled for an application of a project that has no environment named `preview`
- **THEN** the environment is created and an `action` event names the actor

#### Scenario: A principal outside the project reads a preview
- **WHEN** a principal that does not reach the base application's project asks for a preview or its application
- **THEN** the answer is 404

### Requirement: Preview settings turn previews on per application and bound them

`preview_settings` SHALL hold one row per base application, and `previews` one row per preview, both scoped by
organization under forced row-level security with the policy every tenant table carries.

| Table | Holds |
|---|---|
| `preview_settings` | org_id, application_id (primary key, references `applications(id)`, cascading), enabled, host_id, max_count (1 to 20, default 3), max_age_days (1 to 90, default 14), cpus (above 0, at most 64, default 1), memory (bytes, at least 16777216, default 536870912), polled_at, poll_error, created_at, updated_at |
| `previews` | org_id, id (8 hex), base_application_id (references `applications(id)`, no action on delete), application_id (nullable, unique, references `applications(id)`, no action on delete), kind (`pull_request`\|`branch`), repository, number, label, ref, commit, status (`active`\|`removing`\|`dismissed`\|`expired`), removal_reason (`closed`\|`dismissed`\|`expired`\|`disabled`\|`""`), attempts, last_error, claimed_at (the removal claim on a `removing` row, the deploy owed on an `active` one), downed_at, deployed_at, created_at, updated_at; unique on (base_application_id, kind, repository, number, label) |

Writing preview settings SHALL need the `act` scope and a principal that reaches every project and, for a
person, holds `owner` or `admin`; any other principal SHALL be refused with 403 and nothing written. Enabling
SHALL be refused with 400 unless the application's kind is one that is cloned (`compose`, `static`,
`dockerfile`, `buildpack`), with `previews need an application that is cloned`, and unless the named host
exists in the organization, has the proxy enabled and a wildcard domain, with
`the preview host needs a wildcard domain and its proxy on`, and is attached to no tunnel and no relay, with
`the preview host is reached through a tunnel`. Attaching a tunnel or a relay to a host SHALL be refused with
409 `the host is a preview host` while enabled preview settings name it or while a preview whose status is
`active` or `removing` has its application on it, whatever the settings say by then: a tunnel writes a DNS
record for every domain its host serves (the `tunnels` spec), and a preview's address SHALL never cause one.
Changing `host_id` SHALL move nothing: a preview that exists stays on the host it was created on until it is
removed, and only a preview created afterwards goes to the new host. A preview SHALL NOT
itself be given preview settings. Every write SHALL record an `action` event naming the actor.

Reading preview settings SHALL need a principal that reaches the application's project. An application with no
row SHALL read as disabled with the defaults above, never as 404.

Disabling SHALL mark every `active` preview of the application `removing` with the reason `disabled` and delete
its `dismissed` and `expired` rows. It SHALL do so whenever the saved settings are disabled, not only when they were
enabled before, so that a disable retried after a failed follow-up still removes them.

#### Scenario: An operator with one grant enables previews
- **WHEN** a member holding `operator` and a grant on the project writes preview settings
- **THEN** the answer is 403 and no row is written

#### Scenario: Previews are enabled on a host with no wildcard domain
- **WHEN** an owner enables previews naming a host whose wildcard domain is empty
- **THEN** the answer is 400 with `the preview host needs a wildcard domain and its proxy on`

#### Scenario: Previews are enabled on a host whose proxy is off
- **WHEN** an owner enables previews naming a host that has a wildcard domain but whose proxy is off
- **THEN** the answer is 400 with `the preview host needs a wildcard domain and its proxy on`

#### Scenario: Previews are enabled on a host behind a tunnel
- **WHEN** an owner enables previews naming a host that is attached to a tunnel credential
- **THEN** the answer is 400 with `the preview host is reached through a tunnel`

#### Scenario: A tunnel is attached to a preview host
- **WHEN** a tunnel is attached to a host that an application's enabled preview settings name
- **THEN** the answer is 409 with `the host is a preview host` and nothing is sent to the tunnel provider

#### Scenario: A tunnel is attached after previews were disabled
- **WHEN** previews were disabled, a preview on the host is still `removing`, and a tunnel is attached to it
- **THEN** the answer is 409 with `the host is a preview host` and nothing is sent to the tunnel provider

#### Scenario: The preview host is changed while a preview runs
- **WHEN** an owner changes `host_id` while the application has an `active` preview on the old host
- **THEN** that preview stays on the old host, and a tunnel is still refused there until it is removed

#### Scenario: Previews are enabled for an image application
- **WHEN** an owner enables previews for an application of kind `image`
- **THEN** the answer is 400 with `previews need an application that is cloned`

#### Scenario: Settings are read for an application that never had any
- **WHEN** preview settings are read for an application with no `preview_settings` row
- **THEN** the answer is 200 with `enabled` false, `max_count` 3, `max_age_days` 14, `cpus` 1 and `memory` 536870912

#### Scenario: Previews are disabled while two are running
- **WHEN** an owner disables previews for an application with two `active` previews
- **THEN** both are marked `removing` with the reason `disabled`

#### Scenario: A disable is retried after a follow-up failed
- **WHEN** previews were saved as disabled but marking the previews `removing` failed, and the same disable is
  sent again
- **THEN** every `active` preview is marked `removing` with the reason `disabled`

### Requirement: A preview is named from a pull request number or a checked label, never from a branch

A pull request preview SHALL be named `<base application's name>-pr-<number>`, the number being a positive
integer of at most ten digits. A branch preview SHALL be named `<base application's name>-<label>`, the label
matching `^[a-z0-9]([a-z0-9-]{0,18}[a-z0-9])?$` and not matching `^pr-[0-9]+$`; a label that does not SHALL be
refused, never sanitised. A branch name SHALL be checked with `model.ValidRef`, SHALL be used only as the ref a
deploy checks out, and SHALL NOT become part of any name.

The preview's name SHALL be refused before any row is written when it is not a usable application name or when
`model.ComposeProject` of the project, `preview`, the name and an eight-character id is not a usable compose
project name, with `the preview's name is not usable`.

#### Scenario: A pull request preview is named
- **WHEN** a preview of the application `web` is created for pull request 12
- **THEN** its application is named `web-pr-12`

#### Scenario: A branch preview is asked for with a label that is not allowed
- **WHEN** a branch preview is asked for with the label `Feature_X`
- **THEN** the answer is 400 and no row is written

#### Scenario: The names together are too long for a compose project
- **WHEN** a preview's name would make a compose project name longer than 63 characters
- **THEN** no preview is created and the refusal says `the preview's name is not usable`

### Requirement: A pull request preview follows the pull request through one reconciliation

One function SHALL decide what a pull request means for a base application, and the webhook, the poll and a
manual request SHALL all call it. It SHALL act only for a base application whose previews are enabled, whose
git source is a GitHub App, whose source url names the pull request's repository and whose source `ref` is the
pull request's base branch. It SHALL ignore a pull request whose head is in another repository, or has no
repository. Every row SHALL record the `repository` (`owner/name`, `""` for a branch preview) it was created
from, and a pull request, open or closed, SHALL be matched to a row by that column and the number, whatever
the settings and the application's source say by then: a pull request of another repository with the same
number SHALL NOT touch it.

- An open pull request with no row SHALL get a `previews` row and its application in one transaction, then a
  deploy pinned to the head commit.
- An open pull request whose row is `active` with another `commit` SHALL get a deploy pinned to the new head
  commit; the `commit` column SHALL be moved by a compare-and-set so that one of two callers queues it.
- An open pull request whose row is `active` with the same `commit` SHALL get nothing.
- An open pull request whose row is `expired` SHALL be revived when its head commit differs from the row's.
- An open pull request whose row is `dismissed` SHALL get nothing until a manual request asks for it again.
- An open pull request whose row is `removing` SHALL get nothing; once the removal has finished it is treated
  by the state the row was left in, or as having no row.
- A closed pull request, merged or not, SHALL have an `active` row marked `removing` with the reason `closed`
  and a `dismissed` or `expired` row deleted. Marking the row SHALL record an `action` event `preview <name> of
  <base> removal requested by <actor>: pull request closed`, the actor naming the webhook or the poll.

`commit` SHALL hold the head the preview is meant to run. Creating or reviving a preview, and moving its commit,
SHALL record in the same transaction that a deploy is owed, in `claimed_at`. The deployment rows SHALL be inserted
and the record cleared in one transaction. The sweep SHALL queue a deploy owed for more than a minute. A manual
request whose own attempt fails SHALL answer 503 with `ErrPreviewDeploy`'s sentence `the preview's deploy could not
be queued; try again` on the API, the dashboard and the MCP server alike, and leave the deploy owed.

A deploy queued here SHALL have the row's `commit`, else its branch, as its `ref`, and SHALL record the `action`
event a deploy records. Creating a preview SHALL record an
`action` event `preview <name> of <base> created for pull request #<number> by <actor>`.

#### Scenario: A pull request is opened
- **WHEN** a pull request is opened against the branch an application with previews enabled deploys from
- **THEN** a preview application is created and a deploy pinned to the head commit is queued on the preview host

#### Scenario: A new head whose deploy cannot be queued
- **WHEN** the webhook or the poll sees a new head commit and its deploy cannot be queued
- **THEN** the commit stays at the new head, the deploy stays owed, and the sweep queues it

#### Scenario: A manual request whose new head cannot be queued
- **WHEN** a manual request reads a new head for an `active` preview and its deploy cannot be queued
- **THEN** the answer is 503 `the preview's deploy could not be queued; try again`, the commit stays at the new
  head, the deploy stays owed, and the sweep queues it

#### Scenario: A first deploy that cannot be queued
- **WHEN** the first deploy of a created or revived preview cannot be queued
- **THEN** the commit stays, the deploy stays owed, the sweep queues it, and a manual create answers the error

#### Scenario: A hub stops after the row is committed
- **WHEN** a hub stops, or a request is cancelled, after a preview's row committed and before its deploy was
  queued
- **THEN** the deploy stays owed and the sweep of the same or another hub queues it within about two minutes

#### Scenario: A closed pull request is removed
- **WHEN** a pull request closes and the webhook or the poll marks its preview `removing`
- **THEN** an `action` event records the removal with `pull request closed` and the hook or the poll as actor

#### Scenario: The same head commit is seen twice
- **WHEN** the webhook and the poll both report the same head commit for one pull request
- **THEN** one deploy is queued

#### Scenario: A commit is pushed to a pull request
- **WHEN** a pull request with an `active` preview gets a new head commit
- **THEN** a deploy pinned to that commit is queued for the same preview application

#### Scenario: A pull request merges
- **WHEN** a pull request with an `active` preview merges
- **THEN** its preview is marked `removing` with the reason `closed`

#### Scenario: A pull request closes without merging
- **WHEN** a pull request with an `active` preview closes without merging
- **THEN** its preview is marked `removing` with the reason `closed`

#### Scenario: The base application's source moved to another repository
- **WHEN** a preview was created for pull request 12 of one repository, the base application's source now names
  another, and that other repository's pull request 12 closes
- **THEN** the preview is not marked `removing`

#### Scenario: A pull request comes from a fork
- **WHEN** a pull request's head repository is not the base repository
- **THEN** no preview is created and no deploy is queued

#### Scenario: A pull request targets another branch
- **WHEN** a pull request's base branch is not the `ref` the application deploys from
- **THEN** no preview of that application is created

### Requirement: The hub polls GitHub for pull requests, so previews need no inbound request

The hub SHALL, once a minute, for every GitHub App git source that an application with previews enabled names
and for each repository those applications name, mint an installation token, list the repository's open pull
requests with `GET /repos/{owner}/{repo}/pulls?state=open&per_page=100`, following at most three pages, and
reconcile each. The token SHALL be held for that one cycle and stored nowhere. The API base SHALL be the
configured one the installation token exchange already uses, so a test drives the poll against `httptest`.

A listing SHALL be compared only with the rows whose `repository` is the repository that was listed; a row of
any other repository SHALL be left alone by it. Such a row whose pull request is absent from the listing SHALL
be removed only after `GET /repos/{owner}/{repo}/pulls/{number}`, for the row's own repository, has answered
that it is closed, or 404. A failed listing, a failed
single read and a listing cut at the third page SHALL remove nothing. Each cycle SHALL write `polled_at` and
`poll_error` (empty on success) on the preview settings it covered. An organization that is closed SHALL NOT
be polled.

#### Scenario: A hub GitHub cannot reach
- **WHEN** a pull request is opened and no webhook reaches the hub
- **THEN** within the next poll its preview is created and deployed

#### Scenario: A closing webhook was lost
- **WHEN** a pull request closes and no webhook reaches the hub
- **THEN** the next poll reads the pull request as closed and marks its preview `removing`

#### Scenario: The listed repository is not the one a preview came from
- **WHEN** the base application's source now names another repository, and that repository's listing holds no
  pull request with the number of a preview created from the old one
- **THEN** the preview is not removed and no single read is made for it

#### Scenario: GitHub answers the listing with an error
- **WHEN** the listing of open pull requests fails
- **THEN** no preview is removed and `poll_error` on the covered settings says why

### Requirement: A manual request creates a pull request preview or a branch preview

Creating a preview SHALL need the `act` scope and a principal that may operate in the base application's
project. The request SHALL name either `pull_request` or `branch` with `label`, never both and never neither.
It SHALL be refused with 409 `previews are not enabled for the application` when they are not.

A `pull_request` request SHALL read that pull request from GitHub and reconcile it, reviving a `dismissed` or
`expired` row; it SHALL be refused with 400 `a pull request preview needs a GitHub App git source` for any
other source, with 400 `the pull request's head is in another repository` for a fork, and with 400 when the
pull request is closed. A `branch` request SHALL create a `branch` preview and deploy the branch's head; a
branch preview SHALL be redeployed by an ordinary deploy of its application and SHALL NOT follow the branch by
itself. A `branch` request SHALL be refused with 409 `the label is taken by a preview of another branch` when a
preview of the same base application holds that label for another branch.

#### Scenario: A viewer asks for a preview
- **WHEN** a member whose effective role in the project is `viewer` asks for a preview
- **THEN** the answer is 403 and nothing is written or queued

#### Scenario: A branch preview on a deploy-key source
- **WHEN** an operator of the project asks for a preview of branch `feature/login` with the label `login`
- **THEN** an application named `<base>-login` is created and a deploy of `feature/login` is queued

#### Scenario: A label held by a preview of another branch
- **WHEN** a request asks for a `branch` preview with a label that a preview of another branch of the same
  application holds
- **THEN** the answer is 409 `the label is taken by a preview of another branch`; the same branch answers with
  the preview it has

#### Scenario: A manual request for a preview whose deploy is owed
- **WHEN** a manual request names an `active` preview, with the same head or the same branch, whose deploy is owed
- **THEN** the deploy is queued once, or the answer is 503 again if it cannot be; any other manual request for an
  active preview answers as it is, with nothing queued

#### Scenario: Two requests at once
- **WHEN** two requests for one preview reach the hub at the same time, or a request and the sweep do
- **THEN** one deploy is queued

#### Scenario: A request names both a pull request and a branch
- **WHEN** a request to create a preview carries both `pull_request` and `branch`
- **THEN** the answer is 400 and nothing is written

### Requirement: The number of previews of one application is capped

A preview SHALL NOT be created, or revived, while the base application has `max_count` previews whose status
is `active` or `removing`. A manual request SHALL then be refused with 409
`the application already has its maximum number of previews`. The webhook and the poll SHALL create nothing and
SHALL record a `preview_skipped` event, severity warning, at most once per pull request and reason per hub
process; the poll SHALL create the preview in a later cycle once a place is free.

#### Scenario: A fourth pull request opens with three previews running
- **WHEN** a pull request opens while the application has three previews and `max_count` is 3
- **THEN** no preview is created and one `preview_skipped` event names the pull request and the limit

#### Scenario: A place becomes free
- **WHEN** one of the three previews has been removed and the fourth pull request is still open
- **THEN** the next poll creates and deploys its preview

### Requirement: A preview that has not been deployed for `max_age_days` is removed

The hub SHALL mark an `active` preview `removing` with the reason `expired` once `max_age_days` have passed
since `deployed_at`, or since `created_at` when it never deployed. A pull request preview removed for that
reason SHALL keep its row as `expired`, so the poll does not bring it back; a new head commit or a manual
request SHALL.

#### Scenario: A pull request stays open and idle
- **WHEN** a preview's last deploy is older than its application's `max_age_days`
- **THEN** it is marked `removing` with the reason `expired`, and after removal its row is `expired`

#### Scenario: A commit is pushed to an expired preview's pull request
- **WHEN** an `expired` preview's pull request gets a new head commit
- **THEN** the preview is created again and deployed at that commit

### Requirement: Removing a preview brings its stack down on the host before its records go

`remove_application` SHALL be a constant of `model.CommandKind` with a handler in the agent. Its payload SHALL
be the `deploy` key carrying `application_id`, `application_name`, `project`, `environment` and `kind`, and no
variable and no credential. The agent SHALL work out the compose project with `model.ComposeProject`, refusing
the command when that fails, run `docker compose -p <project> down --volumes --remove-orphans` with every
argument a separate value, and then delete what `internal/deploy` wrote for that application, each path built
from the checked id and project name and required to sit directly under the deploy root. The paths SHALL be
four: the checkout `<root>/<application id>`, the generated directory `<root>/<compose project>`, the key file
`<root>/<application id>.key` and a static application's `<root>/<application id>.static.Dockerfile`. A stack
that is not there and a directory that is not there SHALL be success. The hub SHALL send this command for a
`previews` row alone.

A `removing` preview SHALL be carried out by a sweep the hub runs once a minute, not by the request that marked
it. The sweep SHALL claim a row by writing `claimed_at`, skipping a row whose claim is younger than the deploy
timeout plus five minutes, which is longer than the command may take; wait while the preview's application has a
running deployment; send the command; and on success write `downed_at`. The claim SHALL be cleared when the
command answers, whatever it answers, so a failed removal is tried again by the next sweep and a hub that died
holding a claim is waited out once. The poll and the sweep SHALL run off the loop that drives the hub's other
tickers, each removal on a goroutine of its own, and a tick SHALL be skipped while the previous poll or sweep is
still running, so a host that does not answer delays nothing else. A later sweep SHALL finish a row with
`downed_at` once the host has reported after that time and its container snapshot holds no container of the
preview's compose project: in one transaction it SHALL delete the application with its domains, variables and
tags and either delete the `previews` row or, for a pull request preview removed as `dismissed` or `expired`,
keep it under that status with no application. It SHALL then send the host its route set again and record a
`preview_removed` event. A report after `downed_at` that still holds such a container SHALL clear `downed_at`
and count as a failure, so the command is sent again. A deployment of a preview that is not `active` SHALL fail
when it is claimed, with the log `the preview is being removed`.

A container that leaves a host's report SHALL raise no `container_exited` event, and its stack SHALL raise no
`stack_degraded` event, when its compose project ends in an application id and either a `removing` preview
names that application or the hub finished removing that application from that host within the last ten
minutes; a stack the hub did not remove is never silenced, whatever its name. The hub SHALL remember a finished
removal in memory, keyed by organization, host and application id, when the finish succeeds. The step that finishes a
removal SHALL also resolve, with its recovery
event, every `container_exited` and `stack_degraded` alert still open for the preview's compose project.
Ingest's question and its write for such a container, and the finish's delete and its resolve, SHALL each run
whole under one mutex of the service, so that no report can read the row, lose it to the delete, and open an
alert after the resolve has run.

On failure the row SHALL stay `removing` with `attempts` raised and `last_error` set, and the next sweep SHALL
try again, without limit. A `preview_removal_failed` event, severity warning, SHALL be recorded on the first
failure and on every sixtieth after it. A preview whose host no longer exists SHALL be finished without a
command.

#### Scenario: A preview is removed from a host that answers
- **WHEN** the sweep carries out a `removing` preview on a connected host
- **THEN** the agent runs `docker compose -p <project> down --volumes --remove-orphans` and deletes the checkout
- **AND** once the host's next report holds none of its containers, the preview's application, domains and row
  are gone and the host has been sent its route set

#### Scenario: A running preview's containers leave the report
- **WHEN** a host's report no longer holds the containers of a preview whose row is `removing`
- **THEN** no `container_exited` and no `stack_degraded` event is recorded for them

#### Scenario: A report without the containers lands after the removal finished
- **GIVEN** a report has replaced the host's snapshot and the removal finishes before the report asks whether the
  containers were removed on purpose
- **THEN** no `container_exited` and no `stack_degraded` event is recorded and no alert opens

#### Scenario: A stack the hub never removed leaves under a preview's prefix
- **WHEN** a stack leaves a host's report whose compose project looks like a preview's, such as
  `shop-preview-x-deadbeef`, and no preview of that application was ever removed from that host
- **THEN** `container_exited` and `stack_degraded` are raised

#### Scenario: The same application id was removed from another host, or long ago
- **WHEN** a stack leaves the report of a host the hub did not remove it from, or more than ten minutes after the
  hub finished removing it
- **THEN** `container_exited` and `stack_degraded` are raised

#### Scenario: A preview that had crashed is removed
- **WHEN** a preview with an open `container_exited` alert is removed and the removal finishes
- **THEN** the alert is resolved by the finish and nothing is left open for that compose project

#### Scenario: The stack is still there after the command answered
- **WHEN** a host reports after `downed_at` and its snapshot still holds a container of the preview's project
- **THEN** `downed_at` is cleared, `attempts` is raised and the next sweep sends the command again

#### Scenario: A removal command hangs
- **WHEN** a host takes the whole deploy timeout to answer `remove_application`
- **THEN** no second command is sent for that preview meanwhile, and the hub's other tickers keep their pace

#### Scenario: A static preview is removed
- **WHEN** a preview of a `static` application is removed
- **THEN** `<root>/<application id>.static.Dockerfile` is deleted with the checkout

#### Scenario: The host is offline when a pull request closes
- **WHEN** a preview is marked `removing` while its host is offline
- **THEN** the row stays `removing` with `last_error` set and one `preview_removal_failed` event is recorded
- **AND** the sweep removes it after the host returns

#### Scenario: The hub restarts between the mark and the removal
- **WHEN** the hub stops after a preview was marked `removing` and before the command was sent
- **THEN** the first sweep after it starts carries the removal out

#### Scenario: A pull request closes while its preview is deploying
- **WHEN** a preview is marked `removing` while a deployment of it is running
- **THEN** the sweep waits for that deployment to finish and then removes the stack
- **AND** a deployment of it still queued fails with `the preview is being removed`

#### Scenario: An agent that does not know the command
- **WHEN** an agent older than this change is sent `remove_application`
- **THEN** the removal fails, the row stays `removing`, and it is removed after the agent is updated

### Requirement: Removing a preview by hand needs the project, and the hierarchy is not deleted from under one

Removing a preview SHALL need the `act` scope and a principal that may operate in its project, SHALL mark it
`removing` with the reason `dismissed`, record an `action` event
`preview <name> of <base> removal requested by <actor>`, and answer at once with the preview in that status.
Removing one that is already `removing` SHALL change nothing and answer the same.

Deleting or updating a preview's application, and setting its runtime settings, through the application
routes, tools and forms SHALL be refused with 409 `a preview is changed through its base application`: the
settings a preview was created with are its limits. Renaming a project, or its `preview` environment, SHALL be
refused with 409 `the application still has previews` while a preview under it is `active` or `removing`: the
compose project is made of those names, and a stack deployed under the old ones would not be found by a
removal under the new. These refusals SHALL be made by the store's own writes, so that every caller gets
them, the management CLI included, which writes the store without `Service`: `machinator app set`,
`machinator app settings set` and `machinator app remove` on a preview's application, and
`machinator app remove`, `machinator env remove` and `machinator project remove` above a live preview, SHALL
each be refused with a non-zero exit and nothing written: the first three with
`a preview is changed through its base application`, the other three with
`the application still has previews`. Deleting an application, an
environment or a project SHALL be refused with 409 `the application still has previews` while a preview under
it is `active` or `removing`; `dismissed` and `expired` rows SHALL be deleted with the application.

#### Scenario: An operator removes a preview
- **WHEN** an operator of the project removes an `active` preview
- **THEN** the answer carries the preview with status `removing` and an `action` event names the operator

#### Scenario: A base application with a running preview is deleted
- **WHEN** an application with an `active` preview is deleted
- **THEN** the answer is 409 with `the application still has previews` and nothing is deleted

#### Scenario: An operator sets a preview's runtime settings
- **WHEN** runtime settings that publish a port are sent for a preview's application
- **THEN** the answer is 409 with `a preview is changed through its base application` and nothing is written

#### Scenario: A project with a running preview is renamed
- **WHEN** a project is renamed while one of its previews is `active`
- **THEN** the answer is 409 with `the application still has previews` and the name is unchanged

#### Scenario: The management CLI sets a preview's runtime settings
- **WHEN** `machinator app settings set` is run on the hub's machine for a preview's application
- **THEN** it exits non-zero with `a preview is changed through its base application` and the settings are
  unchanged

#### Scenario: The management CLI removes a project that holds a live preview
- **WHEN** `machinator project remove` is run for a project one of whose previews is `active`
- **THEN** it exits non-zero with `the application still has previews` and nothing is deleted

#### Scenario: A preview's application is deleted directly
- **WHEN** `DELETE` is sent for a preview's application
- **THEN** the answer is 409 with `a preview is changed through its base application`

### Requirement: A preview receives the variables of its own environment and application only

A preview's resolved variables, the ones a deploy injects and the ones the resolved read returns, SHALL be the
variables set at the scope of the `preview` environment and of the preview application itself, and the
connection variables of managed databases in the `preview` environment. A variable set at the organization or
the project scope SHALL NOT reach a preview.

#### Scenario: A project-scope secret and a preview
- **WHEN** a preview is deployed in a project that has a variable at the project scope and one at the scope of
  the `preview` environment
- **THEN** the deploy carries the environment's variable and not the project's

### Requirement: Previews are read and acted on through the API, MCP, the CLI and the dashboard

| Method and path | Door | Answer |
|---|---|---|
| `GET /api/previews` | read | 200, the previews the principal reaches, narrowed by `project`, `environment` and `application` (an application named only with its project and environment); `[]` when none |
| `GET /api/projects/{project}/environments/{env}/applications/{app}/previews/settings` | read | 200, the settings |
| `PUT /api/projects/{project}/environments/{env}/applications/{app}/previews/settings` | act | 200, the settings |
| `POST /api/projects/{project}/environments/{env}/applications/{app}/previews` | act | 202, the preview |
| `DELETE /api/previews/{id}` | act | 202, the preview in `removing` |

`GET /api/previews` and `list_previews` SHALL answer a request that names `application` without both `project`
and `environment`, or `environment` without `project`, through one check in `Service`, with 400
`an application needs its project and environment, and an environment its project`
and SHALL NOT guess among applications of one name. The other tools that take the three SHALL require all three.

A preview SHALL be encoded with `id`, `org_id`, `project_id`, `base_application_id`, `application_id` (`""`
when it has none), `name`, `kind`, `number`, `label`, `ref`, `commit`, `status`, `removal_reason`, `url` (the
application's primary domain with its scheme, `""` before the first successful deploy), `last_error`,
`created_at`, `deployed_at` and `expires_at` (`deployed_at`, or `created_at` before a first deploy, plus
`max_age_days`; not stored).

The MCP catalogue SHALL gain `list_previews` (`project`, `environment`, `application`, each optional, an
application named only together with its project and environment), `get_preview_settings` (`project`,
`environment`, `application`), `set_preview_settings` (`project`, `environment`, `application`, `enabled`,
`host`, `max_count`, `max_age_days`, `cpus`, `memory`), `create_preview` (`project`, `environment`,
`application`, and `pull_request` or `branch` with `label`) and `remove_preview` (`preview`, its id), the three
writes behind `act`. The CLI SHALL gain `machinator app preview list`, `settings`, `add` and `remove`. The
projects page SHALL list an application's previews with their status, address and a remove button, a form that
creates one, and, for an owner or an admin, the settings form.

#### Scenario: A token restricted to another project lists previews
- **WHEN** a token restricted to project two lists previews while project one has three
- **THEN** the answer is 200 with `[]`

#### Scenario: Previews are listed by an application name alone
- **WHEN** `GET /api/previews?application=web` is sent with no `project` and no `environment`
- **THEN** the answer is 400 with `an application needs its project and environment, and an environment its project`

#### Scenario: A read-only token removes a preview
- **WHEN** a token without the `act` scope sends `DELETE /api/previews/{id}`
- **THEN** the answer is 403 and the preview is unchanged

#### Scenario: An agent removes a preview through MCP
- **WHEN** `remove_preview` is called with an `act` token that reaches the project
- **THEN** the preview is marked `removing` and an `action` event names the token

### Requirement: A poll error shows no cause
`poll_error` SHALL carry the text of a refusal or a provider outage, as the `api` spec defines them. For any other
failure it SHALL say in fixed words that the poll failed, and the hub MUST log the cause.

#### Scenario: GitHub cannot be reached
- **WHEN** a poll cannot connect to GitHub
- **THEN** `poll_error` says so without the address or the transport's error, and the hub logs both

### Requirement: A failure that is no refusal is not recorded as a skip
The webhook and the poll SHALL record `preview_skipped` for a preview that cannot be made only when the reason is a
refusal or a named state such as "not found", with that reason's text. Any other failure MUST be logged and tried
again, and MUST NOT be recorded as a skip. A manual request is answered as before.

#### Scenario: A read fails while a preview is named
- **WHEN** the database fails while the webhook or the poll checks a preview's name or host
- **THEN** no `preview_skipped` event is recorded, the hub logs the cause, and a later poll tries again

#### Scenario: One application of several fails
- **WHEN** a pull request is previewed for two applications and the first one's preview fails for no refusal
- **THEN** the second one's preview is still made, and the failure is logged
