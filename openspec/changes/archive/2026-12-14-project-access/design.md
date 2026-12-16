## Context

The proposal and the deltas were drafted on 2026-09-20. This file records what was checked against master at
94f5c4f, what the deltas now say differently, the decisions the tasks lean on, and, under `## Batch`, the order
the four changes of `batch/people` are built in.

What the code has today, and what each decision below starts from:

- `model.Principal` is an organization with a token or a user and the user's role. Every `Service` method takes
  one and reads through `s.org(p)`, the organization-scoped store handle (`internal/hub/reads.go`).
- The API and `/mcp` authenticate tokens only (`requireToken`, `mcpserver.Handler`). A user reaches the hub
  through the dashboard's session alone, so a member's grants matter on the dashboard and a token's
  restriction matters on the API and MCP.
- The dashboard's write gate is `requireOperator`, on the organization role (`internal/hub/web/auth.go`).
- `Store.CreateInvitation` and `Store.AcceptInvitation` exist and have no caller outside their tests. No
  route, tool, command or page creates an invitation.
- `Store.AcceptInvitation` takes a user id and never compares the invitation's email with it, its membership
  insert rewrites the role of a person who is already a member, and the user it is given is created outside
  its transaction.
- Row-level security has one policy per tenant table, comparing `org_id` with `app.org_id`
  (`002_organizations.sql`). `applications`, `deployments`, `domains`, `databases` and the rest carry no
  `project_id`.
- The parity test (`internal/hub/mcp/parity_test.go`) fails a `read` or `act` route with no tool and no named
  exception. The catalogue holds 143 tools.

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| "the page that accepts an invitation" and nothing that creates one | `Service.CreateInvitation`, a form on `/settings/members` and `machinator user invite`; no route, no tool | nothing calls `Store.CreateInvitation`, so the accept page would have had no link to open |
| an existing account accepts "with one button" and "accepting SHALL open" a session | the button is offered only to a session signed in as the invited email | the link proves a mailbox; opening a session from it would step round that person's password and second factor |
| a new person gets a session | what follows is `afterPassword`: a session, or a pending sign-in and enrolment on a hub that requires a second factor | `Service.Viewer` ends a session whose user has no second factor on such a hub (`two-factor`) |
| `Store.AcceptInvitation` "writes the membership and stamps `accepted_at`" | one transaction also creates the user, checks the email, and leaves an existing member's role alone | see the three defects above |
| grants are managed by "owner or admin", refused "to everyone else" | on the dashboard by role; over the API and MCP by an unrestricted token's scopes; a restricted token is refused | a token carries no role |
| the effective role "is the weaker of the two" | and a write it does not allow is a 403 from `Service` | `requireOperator` knows the organization role only |
| "`mcp`: gains three tools" with no delta | the tool table and the route table are edited by hand at archive | a MODIFIED block restates a whole table other lines add to; `compose-stacks` 11.2 is the precedent |
| "the next unused migration" | `033_project_access.sql` | 032 is `engine-metrics`' |
| "nothing sends the mail" | delivery is `send-invitation-emails`, in this batch | it is built right behind this change |

## Decisions

### Reach is worked out once, at authentication, and travels in the principal

`model.Principal` gains `Reach`: either everything in the organization, or a map from project id to the role
held there. It is filled where a principal is already built and nowhere else (`organizations` spec, "The
organization comes from the authenticated principal"):

- `Service.AuthenticateToken`: a token with no `project_id` reaches everything; a restricted one reaches its
  project, at `admin`, the highest role a grant can carry, so the ceiling never binds and its scopes decide.
- `Service.Viewer`: `owner` and `admin` reach everything; `operator` and `viewer` reach the projects of
  `OrgStore.GrantsForMember`, one read on the `(org_id, user_id)` index per request, each at the weaker of
  the organization role and the grant's.

The zero value of `Reach` reaches nothing, so a principal built without one fails closed, as an unset
`app.org_id` does. `model.ReachAll()` is the explicit everything. Principals are built in six places, and each
says which it is:

| Where | Reach |
|---|---|
| `Service.AuthenticateToken` (`reads.go`) | from the token, as above |
| `Viewer.Principal` (`users.go`) | from the viewer, filled by `Service.Viewer` |
| the deploy webhook and the build's own principal (`deploys.go`, two places) | everything: the hub acting on an application it has already resolved by its hook secret |
| the git source's push handler (`gitsources.go`) | everything, for the same reason |
| `runPrincipal` (`runbooks.go`) | everything: the run was checked when it was requested and when it was approved, against the requester's and the approver's own reach |
| a `Service` built by a management command (`internal/cli`) | everything: the platform operator, with the database in hand |

Rejected: a second row-level security policy keyed on a `app.projects` setting. The project-scoped tables do
not carry `project_id`, the policy would need a join, and `002_organizations.sql` rules that out in its own
comment; denormalising `project_id` onto a dozen tables is a migration far larger than the feature. Rejected: a
grant lookup per resource read, which turns the projects page's bulk reads (`dashboard` spec, "reads its lists
in bulk") into one query per row.

Row-level security therefore stays per organization, and `project_members` is one more tenant table under the
same policy. The narrowing inside an organization is `Service`'s, as the delta says: "all three read through
`Service` and the rule lives there".

### `Service` narrows at the place each resource is resolved

Every project-scoped resource already reaches `Service` through a small set of resolving reads:
`ResolveProject`, `ResolveEnvironment`, `ResolveApplication`, `Application`, `Deployment`, `Database`,
`Backup`, `BackupSchedule`, `Domains`, `Variables`, `Tags`, the settings and the tasks of an application. Each
learns the project id of what it found (an environment's `project_id`, an application's environment, a
deployment's application) and asks one helper, `reaches(p, projectID)`, which answers `store.ErrNotFound`: the
door's 404, the same error a foreign organization's row gives. Listings filter by the same helper and answer
`[]`. A project id is resolved with reads the store already has; where a resource is two hops from its project
the store gains a method that returns the project id with the row, so no read is added per item of a list.

Organization-scoped answers that embed project-scoped rows are filtered too: `ApplicationsOnHost` (the host
page and `get_host`), `FleetOverview`, `ListApplications` without a project, `Variables` and `Tags` without a
scope, the subscriber feed's project fragments and the `machinator://` resources that carry applications. A
container, a stack and an event are host or organization data and are not narrowed; an event's message may
name an application, and the delta now says so rather than leaving it to be found.

Rejected: checking in the handlers and tools. Three doors would each have to remember, and CLAUDE.md makes
`Service` the only door for exactly that reason. Rejected: trusting the list above to be complete. A table
test drives every route of the API's route table whose pattern names a project-scoped resource, and every
dashboard page and form that takes one, with a principal that reaches a different project, and fails on any
answer but 404; a route added later without the check fails there.

### The effective role is enforced in `Service`, for a person

`Service`'s project-scoped writes (deploy, rollback, domains, backup, verify, restore, settings, running a
task, variables, tags, and the project, environment and application writes) call `mayOperate(p, projectID)`.
For a principal whose reach is everything it is true. Otherwise it needs the role in `Reach` to be `operator`
or above, and answers `ErrForbidden`: a 403, since the member can see the project (`.claude/rules/go.md`: "an
action refused on a resource the caller can see is a 403"). `requireOperator` stays as the dashboard's coarse
gate on the organization role. The projects page asks the same question per project to decide whether to draw
a button (`dashboard` spec, "a viewer SHALL see no button for a gated write").

A variable at the organization scope has no project id, and every project's deploys resolve it
(`Service.ResolvedVariables`), so `mayOperate` has nothing to ask about and a narrowed principal writing one
would reach projects it cannot see. Writing one therefore needs a reach of everything and answers
`ErrForbidden` otherwise: `SetVariable` and `ImportVariables` at the organization scope, and `DeleteVariable`,
which takes an id and so reads the variable's scope before it decides. That refuses a member below `admin`, a
restricted token and a consented token of such a member. All of them still list organization-scope variables,
secrets redacted as for anyone, because those variables are injected into the applications of the projects
they do reach; that they can see them is why the refusal is a 403 and not a 404. Rejected: hiding them from a
narrowed principal, which hides what its own deploys run with.

### Every organization-scoped write is sorted: shared deploy inputs need every project, the rest keeps the role

The variable is one of a class. Every write in the API's route table that names no project was read against
one question: does it change what another project's deploy builds from, pulls, is configured with or is
backed up to? Where it does, it is a shared deploy input and needs a reach of everything, through one helper,
`requireEveryProject(p)`, which answers `ErrForbidden` (`forbidden: this needs access to every project`, or
the restricted token's own message). Where it does not, it stays with the organization role for a member and
for a token a member consented to, and the delta says so as a limit, not as an oversight. A restricted token
is refused every row of the table, the lower six included (below).

| Organization-scoped write | A member below `admin`, or a token one consented to | Why |
|---|---|---|
| variables at the organization scope (set, import, delete) | 403 | injected into every project's deploys |
| git sources (add, delete) | 403 | another project's applications build from one by id; deleting it stops their deploys, and a new one holds a deploy key or an installation that reads repositories of every project |
| image registries (`CreateRegistry`, `DeleteRegistry`) | 403 | another project's deploys pull with one; deleting it stops them, and adding one for a host name already held decides whose credential is used |
| storage targets (`AddStorageTarget`, `DeleteStorageTarget`) | 403 | every project's backups are written to one and restored from it |
| tags of kind `host` | organization role | a host is in no project; tags of kind `project`, `environment` and `application` go through `reaches` and `mayOperate` like the thing they are on |
| a host's units, containers and stacks (start, stop, restart, enable, disable), its engines, its agent update, its Docker cleanup schedules and runs | organization role | a host is in no project, and a container does not say whose it is |
| a host's proxy, wildcard domain and tunnel; tunnel credentials | organization role | they belong to the host; an application's own domains are project-scoped and already narrowed |
| cloud credentials and cloud servers (provision, delete) | organization role | a server is a host before it is anything else |
| checks, alert rules, notification channels and their test, notification routes, snoozes, status pages | organization role | alerting watches hosts and the organization; the delta already keeps them visible to every member |
| runbooks (add, change, delete, run) | organization role | a run's steps that name an application are checked against the requester's and the approver's reach (`tasks.md` 3.4); a step that runs a command on a host is host-level |

The four refused rows are still listed to a narrowed principal, their secrets never included, as today: an
application in a project it does reach is created naming a git source and a registry by id, and its page shows
them. What it cannot do is add or remove one; an `admin` does that, as with an organization-scope variable.

Why the host rows are not refused. Under this change every member below `admin` is narrowed, whether or not
the organization uses grants at all. Refusing them host writes would leave nobody between `viewer` and `admin`
who can restart a unit, which is what the `operator` role is for in the monitoring half of machinator. The
honest statement is therefore a limit: an `operator` with a grant on one project, and a consented token of
theirs, can stop a container on a host, and that container may belong to an application of a project they
cannot see. They cannot read that application, deploy it, change its settings or learn its variables, and the
next section is what makes that true: starting and stopping a container stays with the role, reading inside
one does not. Isolating the workloads of projects from each other on shared hosts is not something a grant
does; separate organizations do. Rejected: narrowing the start, stop and restart of a container by the
application that owns it. The mapping exists (below), but a stopped container tells its caller nothing, and
an operator on call has to be able to restart what is on a host.

### A door that reads inside a container asks for the container's project

The first version of this section said a narrowed member cannot learn another project's variables, and the
confirm round of PR #185 (F12) showed it false: `terminalOpenerOf` (`internal/hub/terminals.go`) checks the
organization role alone, so an `operator` with one grant opens a terminal in another project's container and
types `env`. Every door that returns what is inside a container, or a shell on the host, was read:

| Door | `Service` | Reads |
|---|---|---|
| `POST /hosts/{host}/containers/{container}/terminal` (dashboard only; a token never opens one) | `OpenTerminal` with a container | environment, files, anything a shell reaches |
| `POST /hosts/{host}/terminal` (dashboard only) | `OpenTerminal` with no container | the whole host: every container, every compose file, every volume |
| `GET /api/hosts/{host}/containers/{container}/logs`, the tool `container_logs` | `ContainerLogs` | output, which prints what an application was configured with more often than it should |
| `POST /api/hosts/{host}/containers/{container}/tail`, `GET /hosts/{host}/containers/{container}/tail` | `TailContainerLogs` | the same output, followed |
| `GET /api/streams/{id}`, `GET /ui/stream?stream=` | `WatchStream` | whatever the stream carries: a container tail, a terminal's output, a deploy's build log |
| `POST /ui/terminals/{id}/input`, `POST /ui/terminals/{id}/close` | `SendTerminalInput`, `CloseTerminal` | a shell somebody else opened, typed into or ended by its id |
| `GET /api/incidents/summary`, the tool `incident_summary` | `IncidentSummary`, through `incidentLogs` | the trailing log lines of every container on the host that is not running |

Read and left with the role, because none returns environment, files or output: the container and stack
listings (name, image, state, labels, health), `…/containers/{container}/metrics`, and the unit doors. One
more is left with the role although it does show something of a container, and is a stated limit beside the
journal (below): `GET /api/hosts/{host}/processes`.

One helper answers all of them, `containerReach(ctx, p, host, container)`:

- The owner is resolved for every caller, a principal whose reach is everything included: the helper returns
  it, and what it returns is what a stream or a terminal session records (below). Such a principal passes
  whatever the owner is; only the refusal is skipped for it, never the resolving.
- The container is found in the host's stored snapshot and its owner resolved the way `Stacks`
  already resolves it (`internal/hub/stacks.go`): the compose project label's trailing id, matched against
  the organization's application ids and managed database ids. An application or a database gives a project,
  and the helper asks `reaches` and, for the terminal, `mayOperate`. A refusal is `ErrForbidden` with
  `forbidden: this needs access to the container's project`: a 403, since the container is in a listing the
  caller can read.
- A container that belongs to nothing machinator deployed (a discovered stack, a plain `docker run`, a name
  not in the snapshot), and the host terminal, need a reach of everything, through `requireEveryProject`.
  Nobody can say whose such a container is, and a shell on the host is every project at once.

`ContainerLogs` takes no principal today (`internal/hub/commands.go`); it gains one, and it has three
callers, not two: the API handler, the tool, and `incidentLogs` (`internal/hub/aiops.go`), which fetches the
trailing lines of every container that is down for the incident summary. `incidentLogs` takes the principal
and asks `containerReach` per container: one that is refused is skipped, with no error and no entry, and does
not count toward the cap on log subjects. The summary is therefore never a 403 for a narrowed member, and it
never carries another project's lines. `logs_available` keeps its one meaning, that the host answered: a
skipped container is a missing entry, as a container past the cap already is, and the container is still in
`containers_down`, which is the listing. Without this an `operator` with one grant stops another project's
container, which the role allows, and reads its last lines from the summary. Unit lines in the summary are
the journal and stay.

**A stream and a terminal carry the reach they were opened with, and are asked for it again by id.**
`streamOptions` and the terminal session gain one field, set where each is opened: a project id, or "every
project". A container tail records what `containerReach` resolved; a tail of an unowned container and a host
terminal record "every project"; a container terminal records its container's project; a deploy's build log
(`deploys.go`) records the deployment's project; a unit tail records nothing and stays the organization's.
`WatchStream` is the one place a stream is read, behind both `GET /api/streams/{id}` and the dashboard's
`GET /ui/stream?stream=` (`internal/hub/web/stream.go`), and it checks the field there: `reaches` for a
project, a reach of everything for "every project". `SendTerminalInput` and `CloseTerminal` check the same
field of their session, after `terminalOpenerOf`. So a stream id or a terminal id handed to somebody else
does not carry the reach of whoever opened it, and an `operator` given an admin's host-terminal id types
nothing into that shell.

A terminal is asked by id exactly what it is asked when it is opened. Opening one in a container needs
`reaches` and `mayOperate`, so a terminal's stream in `WatchStream` (the stream knows it is a terminal's),
`SendTerminalInput` and `CloseTerminal` ask both as well. An `operator` holding a `viewer` grant on a project
is refused the open there; handed the id of the owner's terminal in that project's container, they are
refused its output, its input and its close the same way. A tail and a build log are reads and ask `reaches`
alone.

A refusal by id never says more than "there is no such thing", and says it the way the door already says it
for an id that is gone. A container is in a listing the caller can read, so the open doors answer 403 and
disclose nothing. A stream id and a terminal id are in no listing, and a 403 would tell the caller that the id
is live and belongs to a project they do not reach:

- `WatchStream` and `SendTerminalInput` answer `store.ErrNotFound`, a 404, as they do today for an id that
  is unknown, ended or another organization's.
- `CloseTerminal` answers nil and does nothing, because that is what it answers today for an id that is
  unknown or already ended (`internal/hub/terminals.go`: ending an ended terminal "does nothing at all").
  Today it answers 404 for another organization's live id, which is the same leak one level up; that case
  becomes nil too, so close has one answer for every id the caller may not end.

A restricted token follows the same rules and so reads the logs of its own project's containers, which is
what a deploy token needs, and no others. The label is what the agent reports; forging one needs Docker on
the host, which is already everything.

**The sweep.** Before this section was closed the code was read for every other way out: the callers of
`ContainerLogs` (three, above) and `UnitLogs`; `TailContainerLogs` and `TailUnitLogs`; every `newStream`
(the tails, the terminal, the deploy build log) and both callers of `WatchStream`; `OpenTerminal`,
`SendTerminalInput`, `CloseTerminal`; the organization's subscriber feed, on which stream chunks travel and
which the dashboard and the API each filter to the one stream `WatchStream` admitted, while the MCP
subscribers (`registry.go`, `progress.go`) forward no chunk; and the agent's Docker calls. The agent reads
`logs` only for the two log commands, and its `inspect` returns the restart count, health, exit code and
restart policy, never `Config.Env`. No door returns a container's files. It runs `exec` in four places, not
one, as the first sweep said: the terminal (`internal/collect/terminal.go`), an application task
(`internal/deploy/task.go`, `compose exec -T`), the backup engines (`internal/backup/engines.go`) and the
proxy's own reload (`internal/proxy/proxy.go`). The task's is the one whose output travels, and the next
section follows it.

### No organization-scoped record carries what an application printed

The delta says an event's text is not narrowed. That is only safe while no event holds an application's
output, and the third confirm round of PR #185 (F23) found two records that do:

- `finishTask` (`internal/hub/tasks.go`) writes up to 2000 bytes of what a task printed into the message of
  its `task_succeeded` or `task_failed` event.
- A runbook run keeps each step's output in `Results[].Output` (`internal/hub/runbooks.go`): for a
  `run_application_task` step that is the task's output again, and for a failed `deploy_application` or
  `rollback_application` step it is the last line of the deployment's log.

Both are read by every member: `/api/events`, the event export, the dashboard feed, `incident_summary`'s
events, and `GET /api/runbook-runs/{id}`.

The decision is to keep the output off those records, not to filter their readers. An event does not stay in
the hub: the notifier sends its message to every channel a route names, and channels and routes stay with the
organization role, so an `operator` can add a channel and have every task's output delivered to it. A filter
on readers cannot reach a message that has left. It would also need a project on every event and every step
result and a check in each of five readers, and the next reader would be one more place to forget. Taking the
output out is one change at each of two writers, and the delta's sentence about events stays true as written.

- The task event becomes `task <name> of <application> on <host> succeeded` or `… failed`, and nothing else.
  The output moves to the task: `application_tasks.last_output` (migration 033, the same 2000 bytes),
  returned as `last_output` by the task reads. `ListApplicationTasks` and `ApplicationTask` resolve through
  the project already; `Service.ListAllApplicationTasks` (`internal/hub/tasks.go`), the projects page's one
  read for a whole organization, does not, and today only the page's grouping hides another project's
  tasks. It is narrowed by `reaches` like every other embedded list, so no reader hands out a `last_output`
  its caller could not read. The output is cut on a rune boundary, invalid UTF-8 is replaced and NUL bytes are dropped
  before it is stored: PostgreSQL refuses invalid UTF-8 and a NUL in `TEXT`, and the update that would fail is the one
  that also records the run's status. A manual run still
  answers its caller the full result, as today; that caller reached the application.
- A runbook step of the three application kinds records its outcome and where the output is: `task <name>
  of <application> succeeded` or `failed`, and `deployment <n> on <host> failed`, with no line of the log.
  The other step kinds are host-level (units, containers, cleanup, agent update) and keep Docker's and
  systemd's own output.
- Results written before the upgrade are cleaned once. `runbook_runs.results` is never pruned, so without that
  a narrowed member still reads old task output and old deploy log lines through `GET /api/runbook-runs/{id}`.
  Migration 033 sets `output` to the empty string in every stored result whose step kind is one of the three
  (a stored result carries its own step, kind included, as `model.RunbookStepResult` encodes it, so the
  statement reads nothing but the row); the step, its outcome and its time stay. `runbook_runs` has forced
  row-level security and the migration runner sets neither `app.org_id` nor `app.across` (`applyMigration`,
  `internal/hub/store/store.go`), so as the role the hub runs as, which is never a superuser, the statement
  alone would match no row and report success (F30, fifth round). The file therefore runs
  `SELECT set_config('app.across', 'on', true)` before it: the table's policy admits `app.across`, the third
  argument makes the setting local to the transaction, and `applyMigration` runs each file in one transaction
  of its own, so the setting ends with the migration and no pooled connection keeps it. It is the first
  migration to change rows of a tenant table; the two earlier data statements (002, 015) insert into tables
  above tenancy. Old task events are not rewritten: the event log is pruned by `hub.Config.Retention`, 48
  hours unless configured, and the README's upgrade note says that task output written before this release
  stays in the event log until then.

**The second sweep**, for anything that copies container, task, exec or deploy output into an
organization-scoped record. Each `emit` and each stored result in `internal/hub` that takes a command's
`Output` or `Error` was read:

| Where | What it records | Kept or changed |
|---|---|---|
| `tasks.go` `finishTask` | the task's output in an event | changed, above |
| `runbooks.go` `AppendRunbookRunResult`, `waitForDeployments` | step output; the deployment log's last line | changed for the three application kinds, above |
| `deploys.go` deploy and build events | `<kind> <n> of <application> succeeded` or `failed` | kept: no output; the log is on the deployment, read through its project, and its stream is narrowed |
| `databases.go` backup events | `backup of <database> wrote <key> (<n> bytes)` or `failed` | kept: no output; the log is on the backup row |
| `databases.go` `finishRestore` | `… failed: <the agent's error>`, which for a restore is `pg_restore`'s or `mysql`'s own message and can quote a row | changed: the event says `failed`, and the error is appended to the backup's log |
| `databases.go` `failDatabase` | Docker's error bringing up machinator's own compose file for a database | kept: it is about an image, a port or a volume, not an application's output |
| `commands.go` lifecycle and agent update, `cleanup.go`, `proxy.go`, `tunnels.go` | Docker's, systemd's or the tool's own outcome | kept: host-level |
| `terminals.go` | `terminal opened` and `closed`, and a refusal's reason | kept: never what was typed or printed |
| `alert/alert.go` notifications | an event's message, sent to channels | follows the events above; nothing is added |
| `aiops.go` incident summary, fleet overview, anomalies | events, the logs of the last section, applications already filtered, numbers | covered or unaffected |
| `uptime/probe.go` check results and alert texts | the probe's error (a timeout, a status code), never a response body | kept |
| `WorkNotice` on the feed, the `machinator://` resources | ids and states; applications already filtered | kept |

What an application prints therefore lives in four places after this change, each read through its project:
a container's logs, a deployment's log, a backup's log and a task's `last_output`.

What this takes from the `operator` role, and it is a real narrowing: a member below `admin` no longer opens
a host terminal at all, and no longer opens a terminal in, or reads the logs of, a container that machinator
did not deploy or that belongs to a project they hold no grant on. In an organization that uses no grants,
that is every container, until an admin grants them the projects. A consented token of theirs loses the same
logs, and the incident summary leaves out the same containers' lines. The owner has not decided this. It is
the fix the review asked for, it is recorded as open decision 9 in `proposal.md`, and `tasks.md` 0.1 holds the
build of this section until the owner answers.

**A unit's journal stays with the role.** No application is a systemd unit (`model.ApplicationKind` is
compose, image, static, dockerfile or buildpack), so a unit belongs to the host. One case leaks: a host whose
Docker daemon logs to journald puts container output in the journal, readable through `unit_logs`. That is a
host configured to do so, the delta says it, and the alternative (unit logs for owners and admins only) takes
the journal from every operator.

**The process list stays with the role too.** `GET /api/hosts/{host}/processes` returns the host's top
processes with each one's joined command line (`model.Process.Command`), and a container's processes are the
host's. A secret passed to a container as an argument is therefore readable by a narrowed member. It is a
stated limit for the reason the journal is: a process does not say whose it is, and the list is how an
operator finds what is eating a host. A secret belongs in a variable, which is injected as environment and
is not in a command line.

machinator's own command lines have to pass that test first, and today several do not: a managed database's
password and a tunnel's token among them. That is the change `secrets-off-argv`, the batch's fourth line,
which moves every secret machinator puts on a command line it builds into the environment or a file.

A restricted token writes inside its project and nowhere else (decision 7, owner, 2026-12-14: "Yes, both").
A member is narrowed by grants and keeps a role; a restricted token was made for one project and has no role
to keep, so the argument above does not hold for it. Every organization-scoped write in `Service` begins
with one helper, `refuseRestrictedToken(p)`, which answers `ErrForbidden` with
`forbidden: token is restricted to a project` when the principal's token has a `project_id`, before anything
the request named is looked up. `requireEveryProject` calls it first, so the upper four rows and the grant
operations give the same message; the lower six rows call it directly. That is every row of the table: a
host's units, containers, stacks, engines, agent update and cleanup; its proxy, wildcard domain and tunnel,
and tunnel credentials; cloud credentials and servers; host tags; checks, alert rules, channels and their
test, notification routes, snoozes and status pages; and runbooks, a run included even when every step names
the token's own project, since a run is an organization's act with an approver. What the token still writes
is what hangs off its project: the project, its environments and applications, their deploys, rollbacks,
settings, tasks, domains, variables, tags, databases, backups and schedules. Its reads are untouched: it still
lists hosts, containers, events and the shared deploy inputs, because a deploy's outcome is read there, and
reads the logs of its own project's containers under the next section's rule.
Rejected: refusing it the reads too, which leaves a deploy token unable to see why its deploy failed.

The sorting is kept from rotting by the completeness table (`tasks.md` 5.2). A write is a row of the route
table whose door is `doorAct`; a `doorRead` row is a read whatever its method, the two `POST …/tail` rows
included. The table is keyed by route and scope, not by route alone, because five routes serve both sides:
`PUT /api/variables`, `POST /api/variables/import` and `DELETE /api/variables/{id}` are one entry at the
organization scope (a shared deploy input) and one at the three project scopes (project-scoped), and `PUT`
and `DELETE /api/tags/{kind}/{id}/{tag}` are one entry for kind `host` (keeps the role) and one for the three
project kinds. Every entry whose scope is the organization and whose door is `doorAct` is in exactly one of
the two lists, and a route added later has no entry and fails. The same table sends a restricted token at
every such entry and fails on any answer but 403, so a write added later without the helper fails there too.

That an `operator` no longer adds or deletes a git source, a registry or a storage target is decision 8,
approved by the owner with the same words.

Rejected: a second middleware in `internal/hub/web` that resolves the project of each form. The project of an
application id is a store read, and the dashboard does not read the store.

### Managing access and creating a project need a reach of everything

The three grant operations and `Service.AddProject` are refused to every principal whose `Reach` is not
everything, whatever its scopes. A grant and a new project are the two ways reach widens, so a principal that
is narrowed cannot be the one to make either. The rule is on `Reach` and not on the kind of credential, so a
credential invented later is covered unless its authentication hands it `ReachAll()`.

- A person passes as `owner` or `admin`, the only roles whose reach is everything. A member below `admin` is
  refused project creation too, which an `operator` could do before this change: the project would be one its
  creator cannot see. The dashboard has no form that creates a project, so this is the API's and the tool's
  refusal alone.
- An unrestricted token made by `machinator token create` passes, listing grants with `read` and writing them
  with `act`. It is the organization's own credential, minted by the operator on the hub's machine, and can
  already delete the project a grant names.
- A restricted token is refused with 403 `forbidden: token is restricted to a project`.
- Any other narrowed principal is refused with 403 `forbidden: this needs access to every project`. That is
  `mcp-oauth`'s consented token for a member below `admin`. Without the refusal an `operator` with one grant
  consents, and the client then gives that member every project with `grant_project_access`, or makes a
  project with `create_project`.

Both refusals are checked before anything the request named is looked up, as the scope check is (`mcp` spec,
"Scopes are checked per tool at call time").

This is the owner's decision 3 (a restricted token is refused grant management and project creation) and
decision 4 (a consented token is bounded by its member's role and grants) read together, as finding F1 of
PR #185 asked: neither is changed, and the gap between them is closed. Nothing else widens reach over a
token: no API route and no tool adds a member, changes a role, creates an invitation or mints a token
(`internal/hub/api/table.go` and the tool list name none; decision 1 keeps it so). What goes beyond the two
decisions is the person side, an `operator` no longer creating projects, which the owner approved on
2026-12-14 as decision 6 ("Yes, owner or admin").

A restricted token reads hosts, units, containers, checks and events, which are organization-scoped (the
delta: "an application's project says nothing about which host it happens to run on"), and writes none of
them: every write outside its project is refused with the same message (decision 7, above).
`machinator token create --project` says both in its help text.

### Invitations are created by a person, and the accept page never stands in for a sign-in

The delta's new requirement carries the rules; the reasons are these.

- **No route and no tool.** A member can do what `Service` refuses every token (approve a runbook run, open a
  terminal, reset a second factor). A token that could invite an address it controls would hold all three.
  This is the `mcp` spec's "No tool and no API route manages a person's second factor" applied to the step
  before it. `Service.CreateInvitation`, `Invitations` and `RevokeInvitation` refuse a token principal.
- **An admin cannot invite an owner**, or an admin could make themselves one with a second mailbox.
- **One live link per address per organization**, replaced on re-invite, so "send it again" is one action and
  an old email stops working.
- **The existing-account case needs a session as that email.** Otherwise whoever reads a mailbox gets a
  session on an account that may be guarded by a second factor.
- **The new-account case ends in `afterPassword`**, the decision `SignIn` and `SignUp` already share, so the
  second-factor requirement holds with no third code path.
- **The path is spelled once.** `hub.InvitationPath` (`/invite/`) is what `internal/hub/web` mounts and what
  `hub.InvitationLink(publicURL, secret)` builds from (CLAUDE.md: "The endpoint path is spelled where it is
  mounted and nowhere else"). This change owns both and the page; `send-invitation-emails` calls the builder
  and never spells the path.

`Store.AcceptInvitation` is replaced by two methods, each one transaction: `AcceptInvitationAsNewUser(secret,
name, passwordHash)` inserts the user, the membership and the stamp, and fails on an email that already has a
user; `AcceptInvitationAsUser(secret, userID)` requires the user's email to equal the invitation's, inserts the
membership with `ON CONFLICT DO NOTHING` and stamps it. Both still answer `ErrNotFound` for an expired, used or
unknown secret, which the `testing` spec's two scenarios keep asserting.

### `/login` gains `next`, kept in a cookie

An invitation for an existing account, and `mcp-oauth`'s consent page after it, both send a visitor to sign in and
back. The return address has to survive the second step, so it is a cookie (`machinator_next`, `Path=/login`, ten
minutes) and not a hidden field on one form. Only a path beginning `/invite/` or `/oauth/authorize` is kept, and
only one of at most 2800 bytes, path and query as they arrived: the cookie carries it base64url-encoded, about
3740 bytes, which with its name and attributes stays under the 4096 a browser keeps for one cookie. A longer one
is dropped here, so a page that sends its own address checks the same constant first and says the request is too
long (`mcp-oauth`'s consent page does). Rejected: any same-origin path, which makes every future page a redirect
target nobody reviewed. `mcp-oauth` adds no code here; its prefix is in the list from the start.

## Data model

Migration `033_project_access.sql`, every statement guarded (`.claude/rules/go.md`, "Migrations"):

- `project_members (org_id, project_id, user_id, role, created_at)`, primary key `(project_id, user_id)`,
  index on `(org_id, user_id)`, `role` checked against `admin`, `operator`, `viewer`, foreign keys to
  `organizations(id)`, `projects(id)` and `memberships(org_id, user_id)`, all cascading; row-level security
  enabled and forced, with 002's policy.
- `tokens.project_id TEXT NULL REFERENCES projects(id) ON DELETE CASCADE`.
- `application_tasks.last_output TEXT NOT NULL DEFAULT ''`: what the last run printed, at most 2000 bytes,
  moved off the organization's event ("No organization-scoped record carries what an application printed").

- One statement on data: the output of stored runbook step results of the three application kinds is set to
  the empty string, as above. It is idempotent and the previous release reads an empty output as it reads any.

The three schema changes are additive and the data statement takes nothing the previous release needs, so
that release serves on the migrated schema. `invitations` does not change.

`model.Token` gains `project_id` (`""` when unrestricted), `model.ProjectMember` is the delta's six keys, and
`model.Principal` gains `Reach`, which is never encoded.

## Surface

| Door | What |
|---|---|
| API | `GET /api/project-members` (read), `POST /api/projects/{project}/members` (act), `DELETE /api/projects/{project}/members/{user}` (act) |
| MCP | `list_project_members` (read), `grant_project_access` (act), `revoke_project_access` (act); 143 becomes 146 |
| Dashboard | `GET /settings/members` and its four forms (grant, revoke a grant, invite, revoke an invitation), owner and admin only; `GET`/`POST /invite/{token}`, outside the session; a Members link in the nav |
| CLI | `machinator user invite --email E --role R [--org NAME]`; `machinator token create --project NAME`; `machinator token list` shows the project |

Every write records an `action` event through `Service.action`, naming `p.Actor()`:

| Write | Subject | Message |
|---|---|---|
| grant | the project's name | `granted <role> on <project> to <email>` |
| revoke | the project's name | `revoked access to <project> from <email>` |
| invite | the invited email | `invited <email> as <role>` |
| revoke an invitation | the invited email | `invitation for <email> revoked` |
| accept | the invited email | `<email> joined as <role>`, the actor being that email |

`machinator user invite` names the operating-system user as actor, as `user reset-two-factor` does
(`operatorActor`).

## Failure modes

- **A member's grants change mid-session.** Reach is read per request, so the next request sees it. A page
  already rendered may show a button that now answers 403 or 404.
- **A project is deleted.** Its grants and the tokens restricted to it go in the same transaction, by the
  foreign keys. Such a token then answers 401, not 404: the row is gone.
- **A member is removed.** Their grants go by the foreign key on `memberships`.
- **An owner or admin holds a grant.** It is stored and has no effect until they are demoted.
- **Two people accept one link at once.** The stamp is `WHERE accepted_at IS NULL` inside the transaction; one
  wins and the other gets the 404.
- **No public URL.** The link is the path alone, and the page and the CLI say that the address has to be put
  in front of it.
- **An invitation link in a browser history or a proxy log.** It is good once and for seven days; the page
  sends `Referrer-Policy: no-referrer` and the hub logs the route, never the token.
- **Rollback to the previous release.** It reads neither `tokens.project_id` nor `project_members`: a
  restricted token reaches the whole organization again, and every member is back at their organization role.
  The restricted tokens are revoked before an older release is installed (`machinator token list` shows the
  project, `machinator token revoke ID` ends one); the README's install section says so (`tasks.md` 11.2).
- **A check missed on a new project-scoped route.** The completeness test fails; until it is extended, the
  route is reachable inside the organization, never across it, because row-level security still holds.

## Testing

- `internal/hub/store` on `storetest.Open(t)`: the migration, the check constraint, both cascades, another
  organization's handle reading nothing, the schema test passing `project_members` untold, the two accept
  methods with two goroutines racing one link.
- `internal/hub`: a table of principals (owner, admin, operator with and without a grant, viewer with an
  `admin` grant, restricted and unrestricted token) against every resolving read and every project-scoped
  write, asserting found, `ErrNotFound` or `ErrForbidden`.
- `internal/hub/api` with `httptest`: the three routes, and the completeness table over the route table.
- `internal/hub/mcp` over the in-memory transport: the three tools, parity, the input schema file, the count.
- `internal/hub/web`: the members page per role, the accept page's five cases, `next`.
- `internal/cli` through `Run`: `user invite`, `token create --project`.
- `internal/e2e`: invite, accept, grant, and a restricted token over `/mcp`.
- A browser drive on a scratch database (`tasks.md` 9.4).

## Batch

`batch/people` is cut from master at 94f5c4f. Each change is a line, `feat/<change>`, with a draft pull request
into the batch branch, merged with `git merge --no-ff` when its quick part passes (`.claude/rules/gates.md`).

| Order | Line | Migration | Tools after it | Starts |
|---|---|---|---|---|
| 1 | `feat/project-access` | `033_project_access.sql` | 146 | at once |
| 2 | `feat/send-invitation-emails` | none | 146 | sections 1 to 3 at once; section 4 onward after line 1 has merged |
| 3 | `feat/mcp-oauth` | `034_mcp_oauth.sql` | 146 | tasks 2.1, 2.2, 2.3, 2.5, 3.1 and 4.1 at once; the rest after line 1 has merged |
| 4 | `feat/secrets-off-argv` | `035_stack_revision.sql` | 146 | at once; it waits on no other line and may merge in any position |

The migration numbers are fixed per line, not taken at merge time: the runner applies files in name order
whatever order they arrive in, and the history already has gaps (012, 018). Only `project-access` adds tools,
so the count is 146 in every order.

`single-sign-on` was the batch's fourth line until 2026-12-14, when the owner deferred it ("no SSO now"). It
is no part of this batch: nothing here waits on it, and its migration number is taken when it is built. The
fourth line is now `secrets-off-argv`, a security fix the plan review of PR #185 found (F26, F28, F29, F33):
it adds no `/api/` route and no tool, so the count stays 146.

What the lines share, and why this order has no conflict that needs a decision:

| File or area | Lines | How it is kept apart |
|---|---|---|
| `internal/hub/store/migrations/` | 1, 3, 4 | one new file each, fixed numbers |
| `internal/hub/store/tokens.go`, `model.Token`, `Service.AuthenticateToken` | 1 (`project_id`, `Reach`), 3 (`client_id`, `user_id`, refresh) | line 3 builds these parts on the batch branch after line 1 is in; its reach rule calls line 1's `GrantsForMember` |
| the `/login` limiter (`internal/hub/web/ratelimit.go`) | 1 (the accept page calls it), 3 (moves it to `internal/hub/netaccess`, because `POST /oauth/register` is served outside `internal/hub/web` and is limited the same way) | line 3 moves it after line 1 is in |
| `internal/hub/web/web.go` (the mux), `layout.html` (the nav), `handleLogin` | 1 (members, invite, `next`), 2 (page text), 3 (tokens, consent) | each adds its own handler file and template; the shared lines are single insertions, merged in order |
| `internal/hub/api/table.go`, `openapi`, the MCP tool table, `parity_test.go`, `tool_inputs.json`, the count | 1 only | lines 2 and 3 add no `/api/` route and no tool |
| `internal/cli/hub.go` (the mux and the flags) | 3 (mounts `internal/hub/oauth`), 2 (flag help text) | different lines of the file |
| `internal/cli/accounts.go` | 1 (`user invite`), 2 (its flags) | 2 builds its part after 1 is in |
| `openspec/specs/organizations/spec.md` at archive | 1, 2, 3 | deltas apply by requirement name; the hand edits are listed per change and made in line order |
| `internal/e2e/e2e_test.go`, `README.md` | all four | each adds its own section; the count assertion is line 1's |
| `internal/hub/databases.go` | 1 (`finishRestore`'s event, task 3.8), 4 (`databaseCompose`, the re-apply) | different functions of the file |
| `internal/model` `CommandResult` | 4 only (`stack_revision`) | |
| `internal/model` command kinds, the agent's dispatch | 4 only (`save_database`) | |
| `internal/hub/variables.go` | 1 (organization-scope writes need every project), 4 (a build-time name `docker` reads is refused) | different checks of the same write; line 4 adds one call to a function in `internal/model` |
| `internal/hub/web/web.go` (the mux), the platform operator's pages | 4 (one page and its two forms) | its own handler file and template; one line in the mux |
| `internal/deploy/deploy.go`, `internal/backup`, `internal/tunnel`, `internal/hub/cloud`, `deploy/install.sh` | 4 only | |
| `README.md`'s install section | 1 (rollback note), 3 (rollback note), 4 (upgrade step) | each adds its own paragraph |

**Who owns the invitation link.** This change owns the path, the builder (`hub.InvitationLink`), the page and
the doors that create an invitation, and returns the link to its caller. `send-invitation-emails` owns the
message and the sending, and reaches the link only through the builder. Each is tested without the other: the
page with a secret taken from `Store.CreateInvitation` in the test, no mail involved; the mailer against a
fake SMTP server and the message as a pure function of a link string, no page involved. One end-to-end test on
the batch branch, written by line 2 in its section 4, joins them: an invitation is created, the fake SMTP
server receives the message, the link in it is fetched and accepted.

**A grant bounds an OAuth token.** `mcp-oauth` issues tokens on a member's consent. Without a bound, an
`operator` with a grant on one project could consent their way to a token that reaches every project. Line 3
therefore records the consenting member on the token and has `AuthenticateToken` fill `Reach` from that
member's role and grants, with this change's `GrantsForMember`. That is why line 3 follows line 1. The same
`Reach` is what refuses such a token the grant operations and project creation (above), so line 1's rule
needs no knowledge of line 3's columns; line 3 adds the test that proves it for a consented token.

**One milestone.** After the last line merges: master is merged into `batch/people`, then the full gate, the
browser drives of all four changes, the Fable review and its one batch of fixes, each change archived in the commit
that ships it. The batch branch's pull request asks for the green light.
