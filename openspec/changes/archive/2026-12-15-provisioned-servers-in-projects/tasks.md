## Line and order

Line `feat/provisioned-servers-in-projects`, branched from `batch/platform`, with a draft pull request into
it. It merges second in the batch's fixed order (`more-databases`, this line, `preview-deployments`,
`security-hardening`; `hub-backup` takes any position) and depends on no other line's code. One migration,
`037_cloud_server_placement.sql`, on the owner's yes (task 0.1); no change to `go.mod`.

What it may share or conflict with in the batch's other four lines (`design.md`, "Batch"):

- The migration numbers are fixed by the batch's order: `036_more_databases.sql`, this line's `037`,
  `038_previews.sql` (`preview-deployments`) and `039` (`security-hardening`, last so that its schema test
  classifies every `BYTEA` column the others add). `hub-backup` takes none (task 0.2).
- Any line that adds a tool or a route: the tool count. Today it is 146; `more-databases` merges first and
  makes it 147, so this line asserts 148 on `batch/platform` at its merge position, and `preview-deployments`
  makes it 153. Also `internal/hub/mcp/scopes.go`, `mcpserver.go`, `testdata/tool_inputs.json`,
  `internal/hub/api/table.go` and `respond.go`. These conflict textually and never in meaning; this line adds
  its tool to the count already on the batch branch.
- Any line that adds an event kind: the constant block in `internal/model/model.go`.
- `preview-deployments`: if it deletes environments, a server placed in one loses its `environment_id` by the
  foreign key, which is the behaviour specified here. This line does not edit
  `internal/hub/store/projects.go`.
- `security-hardening` (`039`, last): if it re-seals stored secrets, a cloud credential's token is one. This
  line reads it through `OrgStore.CloudCredentialToken` only and adds no other reader. Its schema test fails
  on a `BYTEA` column nobody classified; this line's two new columns are nullable `TEXT` foreign keys and add
  none.
- Every line: `README.md`, and the `api` and `mcp` main specs' tables, which are edited by hand at archive.

Rules the build must keep (CLAUDE.md and `.claude/rules/`): `Service` is the only door to the store for the
API, MCP and the dashboard, and handlers and tools are parse, call, encode; an action needs `act` and writes
an `action` event naming the actor; no endpoint or tool runs an arbitrary command on a host, and no
`model.CommandKind` is added here; no caller-supplied string reaches a shell; a secret is never stored or
printed in clear, and `internal/hub/cloud` logs neither a request body nor a bearer token; another
organization's or an unreached project's resource is a 404 and a refused write on a visible one is a 403;
refusals are typed errors mapped once by the HTTP layer; SQL is hand-written and parameterised in
`internal/hub/store`; the endpoint path is spelled where it is mounted and nowhere else; a key is added to a
contract, never renamed or removed, and an empty list is `[]`; one name per concept (a *host* is a machine;
"cloud server" is the provider's record of one); every exported identifier has a doc comment that starts
with its name; clock, streams and config are parameters; tests are table-driven with `t.Run`, fixtures under
`testdata/`, a database from `storetest.Open(t)`, a provider through `httptest` and never the network;
never two `go test` runs in one tree, and `-count=1` on a run offered as evidence; lines are at most 120
characters and comments sparing; a migration is guarded, immutable once shipped, and needs the owner's yes,
as does `go.mod`; never commit, push or mark a pull request ready unasked; no AI attribution anywhere. No
host and no cloud API is contacted by the build or its tests. `design.md` holds the decisions these tasks
lean on.

## 0. Before building

- [x] 0.1 The owner answers decisions 1 to 4 of `proposal.md`. Verified by each of the four lines carrying
      the owner's words and date. Each other answer is planned, with the files below revised, before
      anything is built, and nothing in sections 1 to 9 starts before this task is checked:
      - A no to 1 (no migration) removes tasks 0.2, 1.1, 2.1, 2.2, 4.1 to 4.3, 5.1, 6.1, 7.1, 8.1 and 8.2,
        the placement parts of 9.1, 9.2, 10.1, 11.1 and 11.2 and the `store` edit of 11.1; from the
        `cloud-provisioning` delta the requirements "A provisioned server names a project and an
        environment" and "A placement is written and read through project reach", the select and the
        `Project` column of "The cloud page places a server, shows its placement and reboots it" with their
        scenarios, the placement paragraph and its two scenarios in the MODIFIED "Provisioning creates the
        machinator host before the provider is asked" (which then leaves the delta, being unchanged), and
        the placement paragraph and scenario of the MODIFIED "Deleting a server removes the machinator host
        and marks the row deleted"; the whole `cli` delta; and the placement lines of `proposal.md` and
        `design.md`. Tasks 2.3, 3, 4.4, 5.2, 6.2 and 8.3 stay, less their placement rows: in 4.4 "an
        operator with no grant reboots a server placed in `billing`" becomes "reboots a server"; in 9.2 the
        seeded server is unplaced and the operator's `billing` check goes; 5.2 and 6.2 carry none.
      - A "keep the tags" to 2 is planned as `design.md` ("No tag is written") lists, with the delta revised.
      - A different answer to 3 revises tasks 4.1, 4.2, 5.1 and 5.2 (the restricted-token row of each), 8.1
        and 9.2 and the delta's requirement "A placement is written and read through project reach".
      - A no to 4 (no reboot) removes tasks 1.2, 3.1, 3.2, 4.4, 5.2, 6.2 and 8.3, the reboot parts of 9.1,
        9.2, 10.1, 11.1 and 11.2 and all of 11.3; the case "`cloud server reboot` is an unknown command" of
        7.1 and the sentence "There SHALL be no `server reboot` command" of the `cli` delta; the decision-3
        row for a restricted token placing into its own project stays, in 5.1; from the delta the
        requirement "A server can be rebooted at
        its provider", the Reboot button and its two scenarios in the cloud-page requirement, and both
        MODIFIED provider requirements ("A provider is reached only from `internal/hub/cloud`" and "The
        provider catalogue is Hetzner Cloud and DigitalOcean"), which then leave the delta. The line then
        adds no tool, so the batch's counts fall by one from this line on: 147 after this line instead of
        148 and 152 after `preview-deployments` instead of 153, in this file, in `design.md` and in the
        other lines' plans, which the orchestrator is told before any of them asserts a count.
      - A "route and tool, no button" to 4 removes task 8.3, the Reboot button's sentences and two scenarios
        in the cloud-page requirement, the third row of the reboot requirement's surface table, the Reboot
        clause of the `dashboard` edit in 11.1 and the reboot part of 9.2; the counts do not move.
- [x] 0.2 Record the assignment: this line is second in the batch and takes `037_cloud_server_placement.sql`.
      Verified by the file's name in 2.1 and by no two files on `batch/platform` sharing a number.

## 1. Model

- [x] 1.1 `internal/model/cloud.go`: `CloudServer` gains `ProjectID` (`json:"project_id"`) and
      `EnvironmentID` (`json:"environment_id"`), after `HostID`. Verified by a table test in
      `internal/model`: a server with no placement marshals `"project_id": ""` and `"environment_id": ""`,
      and every key the struct had before is still there under the same name.
- [x] 1.2 `internal/model/model.go`: `EventServerRebooted = "server_rebooted"` beside `EventServerDeleted`.
      Verified by the tests of 4.4, which read the event by that kind. No test in `internal/model`
      enumerates the event kinds, so none gains a row.

## 2. Store

- [x] 2.1 `internal/hub/store/migrations/037_cloud_server_placement.sql`: the two
      `ALTER TABLE cloud_servers ADD COLUMN IF NOT EXISTS` statements of `design.md` ("Data model") and
      nothing else. Verified in `internal/hub/store` on `storetest.Open(t)`, in a new
      `cloudplacement_migration_test.go` shaped like `projectaccess_migration_test.go`: applying the file's
      text a second time changes nothing; a row written before the migration reads back with both columns
      NULL; the schema test (`schema_test.go`) still passes `cloud_servers` untold; and `make check`'s
      previous-release-on-new-schema step, at the batch's milestone.
- [x] 2.2 `internal/hub/store/cloud.go`: `AddCloudServer` writes `project_id` and `environment_id` through
      the two organization-scoped subselects of `design.md` ("No check ties the two columns") and answers
      `ErrNotFound`, writing no row, when a named project is not the organization's, a named environment is
      not in that project, or an environment is named with no project; the column list and the scan that
      `ListCloudServers`, `CloudServerByID`, `CloudServerByName` and
      `CloudServersInFlightAcrossOrganizations` share carry both, NULL read as `""`. Verified by rows added
      to `internal/hub/store/cloud_test.go`: a placement round-trips through all three reads; another
      organization's project id is `ErrNotFound` and no row exists afterwards; an environment of another
      project is `ErrNotFound`; an environment alone is `ErrNotFound`; deleting the project leaves the
      server with both columns NULL and every other column unchanged, for a `running` server and for a
      `deleted` one; deleting the environment alone leaves `project_id`; a server
      with no placement is unchanged from today. The project-delete case fails if a check constraint is
      added back, shown once by hand and noted in the pull request.
- [x] 2.3 `internal/hub/store/hosts.go`: `RemoveHost` deletes the tags of kind `host` naming the host inside
      its transaction, before the host. Verified in `internal/hub/store/hosts_test.go`: a host with two tags
      is removed and `Tags` returns neither; a second host's tag and a `project` tag whose target id equals
      the removed host's id are both still there; removing a host that does not exist is `ErrNotFound` and
      deletes no tag; another organization's handle removes nothing. The first case fails without the
      change.

## 3. Provider clients

- [x] 3.1 `internal/hub/cloud/cloud.go`: `Provider` gains `RebootServer(ctx context.Context, id string)
      error`, documented as the provider's soft reboot. `hetzner.go`: `POST /servers/{id}/actions/reboot`
      with no body. `digitalocean.go`: `POST /droplets/{id}/actions` with `{"type": "reboot"}`. Both through
      the package's shared request helper in `http.go`, so a failure is a `cloud.Error`. Verified in
      `hetzner_test.go` and `digitalocean_test.go` through `httptest`, table-driven: the method, the path and
      the exact body received; a 2xx answer taken from a fixture under `internal/hub/cloud/testdata/` is nil;
      a 404, a 422 and a 503 are each a `cloud.Error` carrying the provider's message and status; the error's
      text contains neither the bearer token nor the request body. No test opens a connection that is not
      `httptest`'s.
- [x] 3.2 Every fake of `cloud.Provider` gains `RebootServer`, recording the ids it was called with and able
      to answer an error. There are five, each a `fakeCloudProvider`: `internal/hub/cloudservers_test.go`,
      `internal/hub/web/cloud_test.go`, `internal/hub/api/cloud_test.go`, `internal/hub/mcp/cloud_test.go`
      and `internal/e2e/e2e_test.go`. `lockedProvider` in `internal/hub/mcp/progresstools_test.go` wraps the
      `mcp` fake method by method and gains the method too; `noOptions` in `cloudmgmt_test.go` embeds the fake
      and needs nothing. Verified by `go vet ./...` compiling every test package.

## 4. Service

- [x] 4.1 `internal/hub/cloudservers.go`: `ProvisionRequest` (`Credential`, `Name`, `Region`, `Size`,
      `Image`, `Project`, `Environment`) and `ProvisionServer(ctx, p, req)`; `ErrEnvironmentNeedsProject`;
      the four placement steps of `design.md` ("Placement is decided by reach") before the credential is
      read; the resolved ids passed to `AddCloudServer`; an `ErrNotFound` from it taking the existing
      `cleanupOrphanedProvisioning` path. The `action` message is unchanged. Verified in
      `internal/hub/cloudservers_test.go` on `storetest.Open(t)` with the fake provider, by one table of six
      principals (an owner; an operator with an `operator` grant on `shop`; an operator with a `viewer` grant
      on `shop`; an operator with no grant; a token restricted to `shop` with `act`; an unrestricted token
      with `act`) against five requests (no placement; `shop`; `shop` and `production`; `shop` and an
      environment id of `billing`; `production` alone), asserting for each cell the error (`nil`,
      `store.ErrNotFound`, `ErrForbidden`, `ErrTokenRestricted`, `ErrEnvironmentNeedsProject`), the stored
      row's two columns, and for every refused cell that the organization has no new host, the fake's
      `CreateServer` count is zero and no `action` event was written. One more case deletes the project from
      inside the fake's `CreateServer`: the call answers `store.ErrNotFound`, the fake's `DeleteServer` was
      called with the created id, and the host is gone.
- [x] 4.2 `ListCloudServers` and `ResolveCloudServer` blank the two ids for a principal that does not reach
      the project, through one unexported helper. Verified in the same file: with one server placed in
      `shop`, one in `billing` and one unplaced, each of the six principals of 4.1 lists three servers; the
      owner and the unrestricted token read all ids; the operator granted on `shop` (either role) and the
      token restricted to `shop` read `shop`'s ids and `""` for `billing`'s; the operator with no grant reads
      `""` for both; `ResolveCloudServer` by id and by name agrees with the listing for each. The stored rows
      are unchanged by any read.
- [x] 4.3 The other callers of `ProvisionServer` compile against the new signature (5.1, 6.1, 8.1). Verified
      by `go vet ./...`.
- [x] 4.4 `Service.RebootServer(ctx, p, idOrName) (model.CloudServer, error)` in
      `internal/hub/cloudservers.go`, in the six steps of `design.md` ("The reboot is a provider call"), with
      `ErrServerNotRunning`. Verified in
      `internal/hub/cloudservers_test.go` by a table: a `running` server is rebooted once at the fake, by its
      provider id, and the event log holds an `action` event whose actor is the principal and a
      `server_rebooted` event carrying the host id, in that order; each of `creating`, `deleting`, `deleted`
      and `failed` answers `ErrServerNotRunning` naming the status with no call and no event; `DeleteCloudCredential`
      for the credential of a `running` server is still `store.ErrCloudCredentialInUse`, which is why a
      reboot has no case for a missing credential; another organization's server id is
      `store.ErrNotFound`; a restricted token is `ErrTokenRestricted` with no call and no event; an operator
      with no grant reboots a server placed in `billing`; the fake answering a 503 `cloud.Error` returns it,
      leaves the `action` event and writes no `server_rebooted`; the row's status is `running` after every
      case; and no command reached the fake agent.

## 5. API

- [x] 5.1 `internal/hub/api/cloud.go`: `cloudServerRequest` gains optional `Project` (`json:"project"`) and
      `Environment` (`json:"environment"`); `createCloudServer` passes a `hub.ProvisionRequest`.
      `internal/hub/api/respond.go` maps `ErrEnvironmentNeedsProject` to 400. Verified in
      `internal/hub/api/cloud_test.go` with `httptest`: the delta's scenarios for a placed server, an
      unplaced one, an environment alone (400 and the exact text), another organization's project (404), an
      environment of another project (404); `GET /api/cloud/servers` and `GET /api/cloud/servers/{id}` carry
      both keys, `""` for an unplaced server; the OpenAPI test (`openapi_test.go`) shows the two request
      properties as optional and the two response properties present; and in `reach_test.go`,
      `TestOrganizationWritesRefuseARestrictedToken` gains a provision naming the token's own project,
      answered 403 `forbidden: token is restricted to a project` with no host created.
- [x] 5.2 `internal/hub/api/table.go`: `POST /api/cloud/servers/{id}/reboot`, `doorAct`, status 202,
      response `model.CloudServer`; handler `rebootCloudServer` in `cloud.go`; `respond.go` maps
      `ErrServerNotRunning` to 409. Verified in `cloud_test.go`: 202 and
      the server for a `running` one; 403 for a token without `act` with the fake uncalled
      (`TestCloudRequiresActScope` gains the row); 409 and the exact text for a `creating` one; 404 for
      another organization's id (`TestCloudCrossOrganizationIsNotFound` gains the row); 502 when the fake
      answers 503. In `reach_test.go`, `TestEveryRouteHasAProjectAccessDecision` passes with the route
      matched by the existing `cloud` pattern, and `TestOrganizationWritesRefuseARestrictedToken` gains the
      reboot, answered 403 `forbidden: token is restricted to a project`.

## 6. MCP

- [x] 6.1 `internal/hub/mcp/cloud.go`: `provisionServerIn` gains optional `project` and `environment` with
      their `jsonschema` sentences; `descProvisionServer` says a project needs the caller to operate in it.
      Verified in `internal/hub/mcp/cloud_test.go` over the in-memory transport: a placed provision answers
      the server with both ids; a project the token's reach does not hold answers the tool's not-found
      error; `list_cloud_servers` and `get_cloud_server` carry both keys; `followServer`'s answer is narrowed
      as 4.2 says; and `TestToolInputsAreTheTablesInputs` passes with `testdata/tool_inputs.json` carrying
      the two new inputs.
- [x] 6.2 `reboot_server`: `rebootServerIn` with `server`, `descRebootServer` (a soft reboot at the provider,
      for a host whose agent has stopped answering; `act`; records an action event; the host goes offline
      and returns), the handler in `cloud.go`, `mcp.AddTool` in `mcpserver.go`, `model.ScopeAct` in
      `scopes.go`. Verified in `cloud_test.go`: the tool reboots a `running` server and answers it; a
      read-only token gets the scope error and the fake is uncalled (`TestEveryActToolRefusesAReadOnlyToken`
      covers it once the tool is registered); a `creating` server answers an error naming the status;
      `TestToolsMirrorRoutes` passes with the route and the tool paired and no new exception; `TestListTools`
      (`mcpserver_test.go`) gains `reboot_server` in its sorted list of names; the count is 148 in
      `http_test.go` (147 on `batch/platform` before this line merges, from `more-databases`).

## 7. CLI

- [x] 7.1 `internal/cli/cloud.go`: `cloud server add` gains `--project` and `--env`; `--env` without
      `--project` is a usage error saying `--env needs --project`. `cloudProviderFor` builds the real client
      from the constant base URLs, so the builder becomes a seam: `env` (`internal/cli/cli.go`) gains
      `cloudProviders func(model.CloudProvider, string) (cloud.Provider, error)`, and
      `defaultEnv` sets it to `cloudProviderFor`. `defaultEnv(stdin, stdout, stderr) env` is new and
      unexported, and is the one place an `env` is built outside a test; `run` calls it and hands the result
      to a new unexported `runWith(ctx, e, args) int`, which holds what `run` did after building its `env`
      (`runEnv` is taken: it is the `env` subcommand in `projects.go`). The three call sites of
      `cloudProviderFor` in `cloud.go` go through the builder, each reached differently: `runCloudOptions`
      has `e` in scope and calls `e.cloudProviders`; the call inside `provisionCloudServer` moves out to
      `runCloudServerAdd`, as below; and `deleteCloudServerAtProvider`, which has no `env`, takes the builder
      as a parameter, handed down from `runCloudServerRemove`'s `e.cloudProviders` through
      `deleteCloudServer`, both of whose signatures gain it. `runCloudServerAdd` resolves the placement
      with `orgWork.project` and `orgWork.environment`, then the credential, builds the provider with
      `e.cloudProviders`, and calls
      `provisionCloudServer(ctx, provider cloud.Provider, cred, name, region, size, image, projectID,
      environmentID, publicURL, installerURL, githubToken)`, which creates the host, asks the provider and
      stores the row. No flag, environment variable or package variable is added for a base URL. When
      `AddCloudServer` fails after the provider created the server, `provisionCloudServer` now deletes that
      server at the provider and removes the host before returning the error, as
      `Service.cleanupOrphanedProvisioning` does; today it returns with neither undone. A failure of
      `SetCloudServerProviderID` is left as it is today, with no cleanup: the placement does not make it
      more reachable, and `design.md` states the limit. `server list`
      appends a `PLACEMENT` column from `orgWork.projectNames` and `environmentNames`;
      `printCloudServerUsage` names the flags. Verified in `internal/cli/cloud_test.go` (package `cli`) on
      `storetest.Open(t)`. Through `runWith` with an `env` whose builder returns a fake `cloud.Provider`
      defined in the test file, the whole command: `cloud server add … --project shop --env production`
      stores a row carrying the ids of `shop` and of its `production` environment, read back through the
      store, and `server list` then prints `shop/production`; this is the case that fails if
      `runCloudServerAdd` passes `""` for either id. Through `Run`, for what is decided before a provider is
      built: `--env` alone is
      the usage error and `host list` shows no host; an unknown `--project`, and an `--env` that is not in
      the project, are refused naming it with no host created; `cloud server reboot` is an unknown command;
      and, with rows written through the store, the header row of `server list` ends `ID  PLACEMENT`, a
      placed server shows `shop/production` and an unplaced one `-`. By calling `provisionCloudServer` with
      a fake `cloud.Provider` defined in the test file: a placement is stored with both ids; a fake whose
      `CreateServer` deletes the project before answering makes the call fail, with the fake's `DeleteServer`
      called for the created id, no host left and no `cloud_servers` row; and a fake whose `CreateServer`
      fails leaves no host, as today. One test asserts the wiring: the builder of `defaultEnv(nil, nil,
      nil)`, asked for `hetzner`, returns a client of the type `cloud.NewHetzner` returns, and no method of
      it is called. Building a client dials nothing; no test sends a request to a real base URL. No test
      of `cloud server remove` or `cloud options` reaching a provider exists today, so two new `runWith`
      cases, with the same fake builder, cover the other two call sites: `cloud server remove <server>` for
      a server the `add` case created calls the fake's `DeleteServer` once with that server's provider id,
      removes its host and leaves the row `deleted`; and `cloud options --credential <c>` prints the
      regions, sizes and images the fake's `Options` returns, under `REGIONS`, `SIZES` and `IMAGES`. Each
      fails if its command builds its client any other way than through the builder it was handed.

## 8. Dashboard

- [x] 8.1 `internal/hub/web/cloud.go` and `templates/cloud.html`: `cloudPage` gains the placement options
      (every project `hub.CanOperate` is true for, with its environments, read through `Service` once for
      the page) and the echoed `Placement`; `handleCreateCloudServer` splits `placement` on `/` into
      a `hub.ProvisionRequest`; a refused submission redraws with the error and the chosen option selected.
      Verified in `internal/hub/web/cloud_test.go`: an owner's page offers every project and environment; an
      operator granted on `shop` alone is offered `shop` and its environments and not `billing`; a posted
      `shop/<production id>` stores both ids; a posted id of `billing` from that operator's session redraws
      with an error and creates no host; a viewer's page has no form.
- [x] 8.2 The `Project` column: `cloudServerRow` gains `Placement`, resolved from the lists already read for
      the page, never a lookup per row, `-` when the ids are `""`. Verified in `cloud_test.go`: the owner
      sees `shop / production`, `billing` and `-` for three servers; the operator granted on `shop` sees
      `shop / production`, `-` and `-`; and a page with two servers and a page with twenty make the same
      number of queries, counted the way `internal/hub/sqlcount_test.go` counts them.
- [x] 8.3 `POST /cloud/{id}/reboot` in `internal/hub/web/web.go` behind `requireOperator`,
      `handleRebootCloudServer`, and the Reboot form with its `confirm` on every `running` row for a role
      that may write. A refusal redraws the page with the sentence. Verified in `cloud_test.go`: an owner's
      post reboots at the fake and redirects to `/cloud`; a viewer's post is 403 and the fake is uncalled; a
      viewer's and an operator's page are compared for the button; a `deleted` and a `creating` row carry no
      Reboot button for anyone; a post for a `creating` server redraws with the 409's sentence; another
      organization's id is 404.

## 9. The whole system

- [x] 9.1 `internal/e2e/e2e_test.go`, the cloud step: provision with `project` and `environment` over the
      API, read them back over `/mcp`, reboot over `/mcp`, and find the `action` and `server_rebooted` events
      in `GET /api/events`; the tool count is 148. Verified by the step failing when the reboot route is
      unmounted, shown once by hand.
- [x] 9.2 A browser drive at the batch's milestone, never against a real account. The built binary cannot
      serve it: `hub.New` falls back to `defaultCloudProviders`, the real base URLs, and no flag changes
      that. The driven hub is therefore built by a test, `TestDriveCloudPage` in a new
      `internal/e2e/drive_test.go`, skipped unless `MACHINATOR_DRIVE_ADDR` names a `127.0.0.1` address: it
      opens `storetest.Open(t)`, builds the hub and the dashboard the way `e2e_test.go` does with
      `Config.CloudProviders` returning the package's `fakeCloudProvider`, seeds an owner, an operator
      granted `operator` on `shop` alone and a viewer, the projects `shop` and `billing`, one credential, a
      `running` server placed in `billing` and a `creating` one, listens on that address, and prints the
      three sign-ins it generated with `t.Log` before it starts serving, which `-v` shows at once. It then
      serves until SIGINT or until `MACHINATOR_DRIVE_FOR` has passed (a Go duration, 20 minutes when unset),
      whichever is first, shuts the listener down and returns, so the test passes and `storetest`'s cleanup
      drops its database; it never runs into the test's own `-timeout`, which would panic past the cleanup
      and leave the database behind. It is run alone, as
      `MACHINATOR_DRIVE_ADDR=127.0.0.1:18080 go test -v -count=1 -timeout 30m -run TestDriveCloudPage
      ./internal/e2e/`, with no other `go test` in the tree; it refuses any address that is not loopback,
      and a `MACHINATOR_DRIVE_FOR` of 25 minutes or more, which would outlast that `-timeout`. Verified
      once by a run with `MACHINATOR_DRIVE_FOR=2s`: the sign-ins appear, the test ends `PASS`, and
      `docker exec machinator-test-postgres psql -U postgres -lqt` lists no database it left. As an owner:
      `/cloud` offers the projects in the `placement` select; a server
      provisioned into `shop / production` shows that in the `Project` column; Reboot on a `running` row asks
      for confirmation, returns to `/cloud` with the row still `running`, and `/events` shows the reboot's
      two events with the owner's email on the `action`. The refusal: a hand-posted reboot of a `creating`
      server shows the 409's sentence on the page. As an operator granted `operator` on `shop` and nothing
      on `billing`: the select offers `shop` and not `billing`, and a server placed in `billing` shows `-`.
      The role that must not see it, a `viewer`: the table is there, and the page has no provision form, no
      Delete and no Reboot button; a reboot posted from that session's cookie answers 403. Reported as what
      was seen, with the three roles named.

## 10. Documentation

- [x] 10.1 `README.md`: the cloud provisioning section gains `--project` and `--env` on the
      `cloud server add` example, a sentence that a server's placement is read only by who reaches the
      project, and the reboot (route, tool and button, soft only, unverified against a real account); the
      tool count, which `README.md` spells in words ("one hundred and forty-six tools" today), reads "one
      hundred and forty-eight tools". Verified by reading the rendered section, by
      `grep -c 'one hundred and forty-eight tools' README.md` printing 1 and by
      `grep -c 'forty-six\|forty-seven' README.md` printing 0.

## 11. Archive

- [x] 11.1 At archive, by hand, in the commit that ships the change: the `mcp` spec's tool table gains
      `reboot_server` (act; `server`, an id or a name), its `provision_server` row gains the optional
      `project` and `environment`, and its heading's count is the batch's total; the `api` spec's route
      table gains `POST /api/cloud/servers/{id}/reboot` (act; 202 with the `CloudServer`) and its
      `POST /api/cloud/servers` row the two optional body keys; the `store` spec's migration list gains the
      file and its `cloud_servers` columns the two ids; the `dashboard` spec's "The status pages, cloud and
      runbooks pages are cross-referenced capabilities" says the cloud page carries a placement select, a
      `Project` column and a Reboot button beside Delete; the `project-access` spec's list of
      organization-scoped writes that keep the role reads "cloud credentials and cloud servers, a reboot
      included". Verified by `grep -c` in each main spec for each new name, with the backticks, none at
      zero, and by `openspec validate --all --strict --no-interactive`.
      Done 2026-12-15: `mcp` (`reboot_server`, `provision_server`'s `project` and `environment`, heading 153 as the
      batch ends at), `api` (`POST /api/cloud/servers/{id}/reboot` and the two body keys), `store` (migration list and
      the two `cloud_servers` ids), `dashboard` (placement select, `Project` column, Reboot) and `project-access`
      edited by hand; `grep -c` of each new name is above zero and `openspec validate` passes for every spec.
- [x] 11.2 After archiving, read the merged `cloud-provisioning` spec once against this delta: the four
      MODIFIED requirements kept every sentence they had on master, the batch-3 cloud-init text of
      "Provisioning creates the machinator host before the provider is asked" included, and the purpose line
      is corrected by hand to say a server is created, placed, rebooted and deleted. Verified by the diff.
      Done 2026-12-15: the merged `cloud-provisioning` spec was read against `git diff`; the four MODIFIED
      requirements kept every sentence they had, the batch-3 cloud-init text included, and the purpose line says a
      server is created, placed, rebooted and deleted.
- [x] 11.3 `contabo-provider`'s delta says "the same four-method `Provider`". It is another change's file and
      is not edited by this line; the archive commit's message names it, so whoever plans that change makes
      it five. Verified by the sentence in the commit message.
      Done 2026-12-15: the archive commit's message names `contabo-provider`'s delta and its "same four-method
      `Provider`".

## 12. Ritual

- [x] 12.1 While the line is worked on: `make quick` and the tests of the packages changed, one run at a
      time, each with `-count=1`: `go test -race -count=1 ./internal/model/ ./internal/hub/store/
      ./internal/hub/cloud/ ./internal/hub/ ./internal/hub/api/ ./internal/hub/mcp/ ./internal/hub/web/
      ./internal/cli/`. The line is merged into `batch/platform` on that, with `git merge --no-ff`.
      Done by the full gate recorded on #200 at the batch tip, and the Fable review rounds recorded there.
- [x] 12.2 Once, on `batch/platform` with current master merged in: `gofmt -l .`, `go vet ./...`,
      `go test -race -count=1 ./...`, `make install-check` and
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. The tool-count recount: one
      tool was added by this line, so the count is 146 plus `more-databases`' one and this line's one: 148
      as a number in `http_test.go`, `internal/e2e` and the `mcp` spec's heading, and in words in
      `README.md` (10.1); `TestListTools` in `mcpserver_test.go` lists `reboot_server`;
      `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agrees, and the parity test passes with no route
      unaccounted for.
      Done by the full gate recorded on #200 at the batch tip, and the Fable review rounds recorded there.
