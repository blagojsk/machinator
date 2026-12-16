## Context

The proposal and the deltas were drafted on 2026-09-20, before `project-access` existed. This file records
what was checked against master at f98798d on 2026-12-14, what the deltas now say differently, the decisions
the tasks lean on, and how the line sits in `batch/platform`.

What the code has today, and what each decision below starts from:

- `Service.ProvisionServer(ctx, p, credential, name, region, size, image)` (`internal/hub/cloudservers.go`)
  opens with `refuseRestrictedToken(p)`, creates the host with `OrgStore.AddHost`, asks the provider, stores
  the row with `OrgStore.AddCloudServer`, and undoes host and provider-side server when a later step fails
  (`cleanupOrphanedProvisioning`). `DeleteServer` opens with the same refusal.
- `cloud_servers` (`019_cloud.sql`) carries `credential_id` and `host_id`, both `ON DELETE SET NULL`, and
  nothing about the hierarchy. The last migration is `035_stack_revision.sql`.
- `cloud.Provider` (`internal/hub/cloud/cloud.go`) is four methods; `hetzner.go` and `digitalocean.go`
  implement it, and five test packages carry a fake of it.
- `project-access` put a `Reach` in every principal. `Service.ResolveProject` already answers
  `store.ErrNotFound` for a project the principal does not reach, `Service.ResolveEnvironment` asks `reaches`
  first, and `mayOperate` adds the effective role (`internal/hub/reach.go`). The `project-access` spec lists
  "cloud credentials and cloud servers" among the organization-scoped writes that stay with the organization
  role and that a restricted token is refused.
- `OrgStore.RemoveHost` (`internal/hub/store/hosts.go`) is one `DELETE FROM hosts` and leaves the host's tags.
  It has six callers: `Service` three times, `machinator host remove`, and `machinator cloud server` twice.
- A host's tags are shown nowhere. `projects.html` draws the tags of projects, environments and
  applications; `host.html` and `fleet.html` draw none, and no host listing filters by tag. They are read
  only through `GET /api/tags`, `list_tags` and `machinator tag list`, and `Service.Tags` hands every tag of
  kind `host` to every member of the organization.
- `machinator cloud server add` provisions directly against the store, with no `Service` and no principal
  (`internal/cli/cloud.go`, `provisionCloudServer`), and writes no event.
- The API maps a provider's 429 and 5xx to 502 (`isProviderOutage`, `internal/hub/api/respond.go`) and
  already answers 409 for other conflicts.
- The catalogue holds 146 tools today (148 on `batch/platform` at this line's merge, after
  `more-databases`). The count is asserted as a number in `internal/hub/mcp/http_test.go`,
  `internal/e2e/e2e_test.go` and the `mcp` spec's heading, and spelled in words in `README.md` ("one hundred
  and forty-six tools"); `TestListTools` in `internal/hub/mcp/mcpserver_test.go` holds the sorted list of
  names.
- `OrgStore.DeleteCloudCredential` refuses with `ErrCloudCredentialInUse` while any server that is not
  `deleted` names the credential, so a `running` server always has one.
- Both the hub binary (`defaultCloudProviders`, `internal/hub/hub.go`) and the CLI (`cloudProviderFor`,
  `internal/cli/cloud.go`) build provider clients from the constant base URLs. Only `hub.Config.CloudProviders`
  is a seam, and only a test sets it.

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| two tags, `project:<name>` and `env:<name>`, written on the new host | no tag; the placement is the two columns, read through reach (proposal decision 2) | a host tag is read by every member, so it names a project to members who are answered 404 for it; nothing draws a host's tags; a rename leaves them wrong |
| "the tags exist so that a host list, a tag filter and the dashboard show the placement" | the `/cloud` table shows it, to whoever reaches the project | no host list, filter or page reads host tags |
| a check that `environment_id` is NULL wherever `project_id` is | no check; `AddCloudServer` enforces it where the row is written | deleting a project nulls the two columns through two foreign keys in an order PostgreSQL does not promise, and a check would refuse one order |
| a project "the organization does not hold" answers 404 | and so does one the caller does not reach; a `viewer` grant is a 403 | `project-access` shipped; `ResolveProject` already narrows |
| every read returns `project_id` and `environment_id` | `""` to a caller that does not reach the project | an id a caller is answered 404 for should not arrive by another door |
| host tags are deleted with the host "because provisioning tags it" | they are deleted with the host because a person can tag one today | the gap is real without this change; the rule moves into `RemoveHost` |
| surfaces of the reboot "exactly two", no page | three: the route, the tool and a button on `/cloud` (decision 4) | CLAUDE.md: an AI operator does nothing a person cannot |
| refused "for a server that is not `running`" | 409 with a sentence | a refusal needs a status and a text to be a contract |
| three providers in the reboot table, one conditional | two | `contabo-provider` is not built and not in this batch; a spec row that exists "only where" is not a contract |
| catalogue `Calls` column edited at archive | a MODIFIED requirement in this delta | it is a two-row table nobody else in the batch edits |
| `mach cloud server add` gains flags, no `cli` delta | a MODIFIED `cli` requirement | the `cli` spec spells that command's flags verbatim |
| the `action` event of a reboot, unplaced in time | written before the provider is asked | `DeleteServer` does the same, for the same reason: no accepted action without its actor |

## Decisions

### The placement is two columns on `cloud_servers`, and nothing on the host

`cloud_servers` gains `project_id` and `environment_id`. The `projects` spec ("`applications.hosts` names the
hosts an application runs on") says a host record gains nothing from the hierarchy, and a host can carry
applications of several projects, so a `project_id` on `hosts` would claim what is not true. `cloud_servers`
is the record of what was asked of a provider, and "what for" is part of the asking.

The placement is fixed at creation and is a record. Nothing reads it to decide access, a deploy target or a
bill. Moving a server between projects is left out: nothing depends on the value yet, so a wrong one costs
nothing but a wrong label, and a move verb would be a route, a tool and a page for that.

Rejected: a join table of servers to projects (a server is created for one purpose; many-to-many is the
application's relation, which exists); columns on `hosts` (above); a free-text label (the proposal's whole
point is that the hierarchy already exists).

### No tag is written (proposal decision 2)

The backlog draft wrote `project:<name>` and `env:<name>` on the host. Three facts from the code decide
against it:

- `Service.Tags` returns every tag of kind `host` to every member, and `project-access` answers 404 for a
  project a member holds no grant on "so that the project's existence is not disclosed". Batch 3's review
  found container logs and a task's output each to be a second door into a project (F12, F17, F23 of
  PR #185); an automatic tag carrying the project's name would be built as one.
- No page, listing or filter reads a host's tags, so the tags would show the placement to nobody.
- The draft itself had to state that renaming a project leaves the tag wrong.

The placement is therefore read where it is recorded, narrowed by reach, and drawn on `/cloud`.

If the owner keeps the tags instead, the build grows by: `OrgStore.AddHost` taking tags so host and tags are
one transaction; one `action` event per tag; the draft's requirement "The host a provisioned server becomes
is tagged" restored in the delta with a sentence stating the disclosure as a limit; the narrowing of
`project_id` dropped, since it would hide an id beside a tag that shows the name; and a fourth section in
`tasks.md`. `tasks.md` 0.1 stops the build until the answer is recorded, so neither shape is built by default.

### Removing a host removes its tags, in `RemoveHost`

Independent of the above: `set_tag` on a host works today, and `RemoveHost` leaves the row in `tags` behind.
The `DELETE FROM tags WHERE org_id = $1 AND kind = 'host' AND target_id = $2` goes inside `RemoveHost`'s own
transaction, before the `DELETE FROM hosts`, exactly as `DeleteProject` does it. One place covers all six
callers. Rejected: doing it in `Service` (the two CLI paths reach the store directly and would miss it); a
trigger (SQL behaviour lives in the store's Go, `.claude/rules/go.md`, "SQL is hand-written … inside the
store that owns the table").

The delete names `kind = 'host'`: ids are eight hex characters drawn per table, so a project and a host can
share one, and the scenario in the `projects` delta asserts the other kind's tag survives.

### No check ties the two columns; the store does

`CHECK (project_id IS NOT NULL OR environment_id IS NULL)` reads well and fails in use. Deleting a project
fires two referential actions that end on one `cloud_servers` row: `project_id` set null directly, and
`environment_id` set null after the cascade deletes the environment. If the first runs first, the row holds
an environment and no project for a moment, and a check constraint is not deferrable. PostgreSQL fires
referential triggers in name order, which follows creation order only by the accident of how their names
compare; deleting an organization reaches the same row a third way. A constraint whose effect is "deleting a
project fails, depending on object ids" is rejected.

Instead `AddCloudServer` writes the row with the placement taken from the tables themselves: the project id
through `(SELECT id FROM projects WHERE org_id = $org AND id = $project)` and the environment id through the
same shape with `AND project_id = $project`, and it compares what came back with what was asked, answering
`store.ErrNotFound` when either is missing. That is also what keeps another organization's project out: the
foreign key alone would accept any project id, and row-level security checks only `cloud_servers.org_id`.

No index is added on the two columns. `cloud_servers` holds one row per server ever provisioned by an
organization, and the only read by project is the referential action on a project's delete.

### Placement is decided by reach, before anything exists (proposal decision 3)

`ProvisionServer` gains, right after `refuseRestrictedToken` and the public-URL check and before the
credential is read:

1. an environment with no project is `ErrEnvironmentNeedsProject`, a 400;
2. `ResolveProject(ctx, p, project)`: 404 for another organization's and for an unreached one;
3. `mayOperate(p, project.ID)`: 403 for a `viewer` grant;
4. `ResolveEnvironment(ctx, p, project.ID, environment)`: 404 for one of another project.

This is the sorting `project-access` gave `SetTag` (`tasks.md` 3.6 there: "`host` by role, the three project
kinds by `reaches` and `mayOperate`"): the write stays organization-scoped, and the project it names is asked
for as any project-scoped write asks. A principal that reaches every project passes 3 on its scopes, as
`mayOperate` already says.

A restricted token is refused at the first line, its own project included. `project-access` decision 7 lists
cloud servers among the writes it never makes, and a machine is the organization's cost and the
organization's host, whatever it is labelled.

The signature becomes `ProvisionServer(ctx, p, hub.ProvisionRequest)`, a struct of the seven strings: seven
positional strings of one type is a call site where two swap unnoticed. Rejected: two more positional
parameters.

### Reads carry the placement only to who reaches the project

`ListCloudServers` and `ResolveCloudServer` blank `project_id` and `environment_id` on every server whose
project `p.Reach` does not reach, in one unexported helper both call, so the API, the two tools, the page
and `followServer`'s final read are covered together. The server stays in the listing: `project-access`
leaves out rows of project-scoped resources, and a cloud server is organization-scoped; only this one fact
about it is the project's. `publishWork` carries a server's id and status and no placement, so the work
notice needs nothing.

The provisioning `action` event keeps today's message and does not name the project: the event log is
organization-scoped, and the row says where the server is to whoever may know. Rejected: leaving the ids
un-narrowed as "a stated limit" (cheap to narrow, and the limit would be new, not inherited).

### A placement confers nothing

Stated in the delta because it is the question a reader asks next. A grant on `shop` does not open a terminal
on a host provisioned for `shop` (`containerReach` asks for every project on a host terminal, unchanged), and
deleting or rebooting a placed server asks the organization role and nothing of the project. `project-access`
says grants "do not isolate workloads on a shared host"; a label on the host's origin does not change what
runs on it.

### The reboot is a provider call, soft, with the action recorded first

`cloud.Provider` gains `RebootServer(ctx, id) error`. Hetzner Cloud: `POST /servers/{id}/actions/reboot`.
DigitalOcean: `POST /droplets/{id}/actions` with `{"type": "reboot"}`. Both are the providers' soft reboot.
A hard reset is not offered: it risks the data of whatever was writing, and it is a different verb.

`Service.RebootServer(ctx, p, idOrName)`:

1. `refuseRestrictedToken(p)`;
2. `ResolveCloudServer`: 404;
3. status not `running`: `ErrServerNotRunning`, 409;
4. `s.action(...)`: `cloud server <name> reboot requested by <actor>`;
5. `provider.RebootServer(ctx, srv.ProviderID)`, the client built by `cloudProviderFor` as every other call's;
6. on success, `server_rebooted` (info, `HostID` set): `cloud server <name> reboot accepted by <provider>`.

The event says "accepted", not "rebooted": an ACPI signal can be ignored, and the hub learns that the machine
came back only when its agent reports. The action is written before the call for the reason `DeleteServer`
gives in its own comment: CLAUDE.md allows no action without an event naming its actor, and a crash between
the provider's yes and the write would be one.

`running` is the row's status, not the host's liveness. Refusing a reboot of an offline host would refuse the
one case the verb exists for.

Nothing is locked and nothing is rate-limited here. Two reboots in a row are two provider calls; both
providers refuse an action while another is in progress, and that refusal comes back as the `cloud.Error` it
is.

No `model.CommandKind` is added: no agent is asked anything (CLAUDE.md, "the constants in `model.CommandKind`
are the whole vocabulary" is about what a host runs).

### The reboot has a button (proposal decision 4)

`POST /cloud/{id}/reboot` behind `requireOperator`, a form with a confirmation beside Delete on every
`running` row. The draft had the route and the tool alone. CLAUDE.md's first sentence is that an AI operator
can do anything a person can "and nothing a person cannot"; a person recovering a wedged host is looking at
the dashboard, not composing a request with a token. No CLI command: the management commands run on the hub's
host against the database, and `cloud server add` exists there because it must work with no hub running,
which a reboot does not need.

### The CLI mirrors the flow, as it does today

`provisionCloudServer` in `internal/cli/cloud.go` is its own copy of the flow against the store. It gains the
same order: resolve `--project` and `--env` with `orgWork.project` and `orgWork.environment` before the host
is created, and pass both ids to `AddCloudServer`. It has no principal, so nothing is narrowed, as for every
management command. `server list` appends `PLACEMENT` as the last column so no existing column moves.

Two things in that copy change with it. Today it returns on an `AddCloudServer` error with the provider's
server and the host both left behind; that was a database outage's corner, and the placement makes it
reachable by deleting a project at the wrong moment, so the copy gains the cleanup `Service` has: delete the
server at the provider, remove the host, return the error. And the function takes its `cloud.Provider` from
its caller, `runCloudServerAdd`, which builds it with `e.cloudProviders`: `env`, the struct every command
already takes its streams from, gains the builder, `defaultEnv` sets it to `cloudProviderFor`, and a test in the
package hands `runWith` an `env` whose builder returns a fake (`run` builds its own through a new
`defaultEnv`, and `runEnv` is already the `env` subcommand's name). That is the seam that adds no flag and no
global (CLAUDE.md, "everything takes … its config … as parameters"), and it lets one test drive the whole
command, so the ids `runCloudServerAdd` resolves are seen to reach the row. Rejected: a hidden `--base-url`
flag or an environment variable, which would be a way to send a credential's token to a host of the
caller's choosing; and injecting the provider into `provisionCloudServer` alone, which leaves the command's
own wiring untested.

One difference from `Service` stays. `Service.ProvisionServer` also cleans up when
`SetCloudServerProviderID` fails after the row is stored, and marks the row `failed`; the CLI copy does not,
before or after this change. Only a database failure between two writes reaches it, the placement does not
make it more likely, and a test would need a store that fails on demand, which this package has none of.
The row is then left `creating` with no provider id, as today.

## Data model

Migration `037_cloud_server_placement.sql` (second in the batch's fixed order; `tasks.md` 0.2),
every statement guarded (`.claude/rules/go.md`, "Migrations"), needing the owner's yes (proposal decision 1):

- `ALTER TABLE cloud_servers ADD COLUMN IF NOT EXISTS project_id TEXT REFERENCES projects(id) ON DELETE SET
  NULL`
- `ALTER TABLE cloud_servers ADD COLUMN IF NOT EXISTS environment_id TEXT REFERENCES environments(id) ON
  DELETE SET NULL`

No check, no index, no data statement, no change to the policy: the table's row-level security is by
`org_id` and both columns live under it. Both changes are additive and nullable, the previous release's
`INSERT` names neither column, so that release serves on the migrated schema (the gate's
previous-release-on-new-schema step).

`model.CloudServer` gains `ProjectID` as `json:"project_id"` and `EnvironmentID` as
`json:"environment_id"`, each `""` when NULL. `model` gains `EventServerRebooted = "server_rebooted"`.

## Surface

| Door | What |
|---|---|
| API | `POST /api/cloud/servers` body gains `project`, `environment`; `POST /api/cloud/servers/{id}/reboot` (act, 202) |
| MCP | `provision_server` input gains `project`, `environment`; `reboot_server` (act), input `server`; 146 becomes 147 alone, 148 at this line's merge |
| Dashboard | `/cloud`: the `placement` select, the `Project` column, the Reboot button; `POST /cloud/{id}/reboot` |
| CLI | `machinator cloud server add --project <p> --env <e>`; `server list` gains `PLACEMENT` |

Refusals, each a typed error in `internal/hub` mapped once in `internal/hub/api/respond.go`:

| Error | Status | Text |
|---|---|---|
| `ErrEnvironmentNeedsProject` | 400 | `an environment needs its project` |
| `ErrServerNotRunning` | 409 | `cloud server <name> is <status>, not running` |

Events:

| Write | Kind | Subject | Message |
|---|---|---|---|
| provision | `action` | the server's name | unchanged from today |
| reboot asked | `action` | the server's name | `cloud server <name> reboot requested by <actor>` |
| reboot accepted | `server_rebooted` | the server's name | `cloud server <name> reboot accepted by <provider>` |

## Failure modes

- **The project is deleted between the reach check and the row.** `AddCloudServer` answers
  `store.ErrNotFound`; the existing `cleanupOrphanedProvisioning` deletes the provider's server and removes
  the host; the caller gets 404. The window is one provider call wide.
- **The project is deleted later.** Both columns go null by the foreign keys; the server, its host and its
  status are untouched. A `deleted` row then no longer says where it was, which is the price of a foreign
  key over a dangling id.
- **The environment is deleted, the project is not.** `environment_id` goes null alone.
- **A member's grant is revoked.** Reach is read per request: the next read shows them the server as
  unplaced. Nothing else changes for them, since the placement gave them nothing.
- **The provider refuses or times out the reboot.** The `action` event stands, no `server_rebooted` event,
  the caller gets the provider's message (502 for its 429 and 5xx). Nothing is retried: a reboot repeated by
  a ticker is a machine restarted when nobody asked.
- **The provider accepts and the machine ignores the signal.** `server_rebooted` is in the log and the host
  never goes offline. The event's wording covers it; a force-off is the answer and is out of scope.
- **The credential was removed.** It cannot be for a `running` server: `DeleteCloudCredential` refuses
  while a server that is not `deleted` names it. No refusal is specified for it; a row forced into that
  state by hand fails where `cloudProviderFor` reads the token, as every other provider call would.
- **A reboot of a healthy host.** It goes offline and back; the alert rule on offline hosts fires and
  resolves as for any outage. Not suppressed: a snooze is the existing tool for a planned one.
- **Unverified adapters.** Either reboot call may be wrong against the real API in a way `httptest` cannot
  show. The failure is a `cloud.Error` and a machine that did not reboot; nothing is destroyed. The existing
  requirement "Neither cloud provider adapter has been verified" covers it, and `verify-cloud-providers`
  gains the reboot by the interface gaining it.
- **A host removed while a tag write is in flight.** `SetTag` resolves the host first and then inserts; a
  removal between the two leaves one orphan tag, as today. Not closed here.

## Rollback

Installing the previous release over the migrated schema is safe: it reads and writes neither column, new
rows get NULL, and placements already stored are kept and ignored. Nothing has to be undone first, and no
credential or token changes meaning. The reboot route and tool disappear with the binary. The migration is
not reversed; a later release that drops the columns would be its own migration.

## Testing

- `internal/hub/store` on `storetest.Open(t)`: the migration applied twice; `AddCloudServer` with a project,
  with an environment of another project, with another organization's project; both delete orders ending
  with NULLs and the server intact; `RemoveHost` taking the host's tags and no other's.
- `internal/hub/cloud` through `httptest`: each client's `RebootServer`, method, path and body asserted
  against a fixture under `testdata/`, and a provider failure becoming a `cloud.Error` with no token in it.
- `internal/hub`: a table of principals (owner, operator with an `operator` grant, operator with a `viewer`
  grant, operator with no grant, restricted token, unrestricted token) against provision-with-placement,
  the two reads and reboot, with the fake provider's call counts asserted.
- `internal/hub/api` with `httptest`, `internal/hub/mcp` over the in-memory transport, `internal/hub/web`
  per role, one pass in `internal/e2e`.
- `internal/cli`: the usage errors through `Run`; the whole `cloud server add` through `runWith` with a fake
  provider builder on `env`, and `cloud server remove` and `cloud options` through it too, so each of the
  three places a provider is built is seen to use the builder; the cleanup by calling
  `provisionCloudServer` with a fake.
- A browser drive against a hub a test builds with the fake provider, `TestDriveCloudPage` in
  `internal/e2e/drive_test.go`, since the binary has no seam for one (`tasks.md` 9.2).

## Batch

`batch/platform` carries five lines: this one, `hub-backup`, `security-hardening`, `more-databases` and
`preview-deployments`. The other four were being planned in parallel with this file, so what follows names
what this line touches that another may, not what the others decided:

| Shared thing | This line | Who else may touch it |
|---|---|---|
| the migration number | `037_cloud_server_placement.sql` | `more-databases` `036`, `preview-deployments` `038`, `security-hardening` `039`; `hub-backup` none |
| the tool count, `scopes.go`, `mcpserver.go`, `testdata/tool_inputs.json` | one tool; 148 on `batch/platform` at this line's merge | `more-databases` (147, merges first), `preview-deployments` (153, merges after) |
| `security-hardening`'s `BYTEA` inventory test (`039`, last) | two nullable `TEXT` foreign keys; no `BYTEA`, no sealed column, nothing to classify | it fails on a `BYTEA` column nobody classified |
| `internal/hub/api/table.go`, `respond.go` | one route, three error cases | any line that adds a route |
| `internal/model/model.go` event kinds | one constant | any line that adds an event |
| `README.md` | the cloud section and the count | every line |
| the `api` and `mcp` main specs' tables | one row each, at archive | every line that adds a route or a tool |
| `OrgStore.RemoveHost` | one statement | none expected |
| `internal/hub/store/projects.go` | not edited | `preview-deployments`, if it creates and deletes environments |

None of these is a design conflict. The batch's order is fixed (`more-databases`, this line,
`preview-deployments`, `security-hardening`; `hub-backup` in any position), and the migration numbers and the
count follow from it: this line adds its tool to the count already on the batch branch
(`.claude/rules/gates.md`: generated and shared files are committed once on the batch branch). An environment
`preview-deployments` deletes while a server names it sets that server's
`environment_id` null, which is the behaviour specified here.

`security-hardening` re-seals what `MACHINATOR_SECRETS_KEY` protects; a cloud credential's token is one of
those values. This line reads the token through `CloudCredentialToken` as every provider call does and adds
no second reader.

`contabo-provider` is outside the batch. Its delta says "the same four-method `Provider`"; when it is
planned, that becomes five and its client implements `RebootServer`.
