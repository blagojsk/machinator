## Line and order

Line `feat/preview-deployments`, branched from `batch/platform` (cut from master at f98798d), with a draft pull
request into it. It merges third in the batch's fixed order (`more-databases`, `provisioned-servers-in-projects`,
this line, `security-hardening`; `hub-backup` takes any position), after `more-databases` and
`provisioned-servers-in-projects` and before `security-hardening`. Migration `038_previews.sql` (task 0.2). No
change to `go.mod`.

What it may share or conflict with (`design.md`, "Batch", has the table):

- `hub-backup`: nothing. It was shrunk to host-run commands: no ticker in the hub, no route, no tool, no
  migration, and nothing in `internal/hub`.
- `security-hardening` (`039`, merging after this line): a rotation tick in `Service.Run`
  (`internal/hub/hub.go`), where this line adds a ticker of its own (3.6, one `case` each), and a schema test
  that fails on a `BYTEA` column nobody classified. This line adds none (`design.md`, "Data model"), so there
  is nothing to classify. This line reads a git source's sealed configuration only through
  `OrgStore.GitSourceConfig`, so a move of the secrets key needs nothing here.
- `more-databases` (`036`, merging first): a constant in `model.CommandKind` and an entry in `AllCommandKinds`,
  a `case` in the agent's `Execute` switch and in `timeoutFor` (`internal/agent/agent.go`),
  `internal/hub/databases.go` (other functions). Two things are shared and are built there, not here: the
  `compose … down` helper in `internal/deploy` and `removedOnPurpose` in `internal/hub/ingest.go`. This line
  calls the helper and adds its case to the function (tasks 3.11, 4.1), and builds either only in the fallback
  of task 0.3, when that line's destroy was left out. `more-databases`
  adds no remove button to `templates/projects.html`; the previews block of 8.1 is this line's alone.
- `provisioned-servers-in-projects` (`037`, merging second): the route table, the tool table and the tool
  count (`reboot_server`), `internal/hub/projects.go` and `internal/hub/store/projects.go` (other functions).
- All of them: `internal/e2e/e2e_test.go`, `README.md`, and the hand edits of the `api`, `mcp`, `store`, `cli`
  and `dashboard` specs at archive. The tool count is 146 today; `more-databases` makes it 147 and
  `provisioned-servers-in-projects` 148, so this line asserts 153 on `batch/platform` at its merge position, or
  whatever task 0.3 finds the batch count to be plus five (152 if `destroy_database` was left out).

Rules the build must keep (CLAUDE.md and `.claude/rules/`):

- Never add an endpoint or a tool that runs an arbitrary command on a host. The constants in
  `model.CommandKind` are the whole vocabulary; a new one is a new constant, a new agent handler, and an
  archived change that shipped it. `remove_application` is that one constant, and its arguments are fixed.
- Never pass a caller-supplied string to a shell. Arguments go to `exec.Command` as separate values, and a
  unit or container name is rejected by `model.ValidName` before it is used: rejected, never sanitised. Here
  a preview's name, its label, a branch and a commit are each rejected by their own check
  (`model.ComposeProject`, the label pattern, `model.ValidRef`, `model.ValidCommit`) before a row is written.
- Never perform an action without the `act` scope, and never without writing an `action` event that names the
  actor. Never store a token or a host secret in clear; the installation token of a poll is stored nowhere.
- Never open an inbound port on an agent. The agent only ever connects out to the hub.
- `Service` is the only door to the store for the API, MCP and the dashboard; handlers and tools are parse,
  call, encode. SQL lives in `internal/hub/store`. The endpoint path is spelled where it is mounted and
  nowhere else.
- Another organization's or another project's resource is a 404, and a refused write on a visible one is a
  403. An empty list is `[]`. A key is added, never renamed or removed.
- A clone credential reaches `git` through `GIT_ASKPASS` and is in no argument (`secrets-off-argv`); this line
  adds no second way to clone.
- Never modify `go.mod`, and add a migration only on the owner's yes (task 0.1). An applied migration is never
  edited; every statement guards itself.
- Tests are table-driven with `t.Run`; a database comes from `storetest.Open(t)`; GitHub is `httptest`; never
  two `go test` runs in one tree outside `make check`. `-count=1` is what makes a package run evidence.
- Lines are at most 120 characters, comments only where a why is not obvious, every exported identifier has a
  doc comment that starts with its name. No agent changes a DNS record or sets anything on GitHub.
- Never commit, push or tag unless asked. `design.md` holds the decisions these tasks lean on.

## 0. Before building

- [x] 0.1 The owner answers decisions 1 to 8 of `proposal.md`. Nothing is built before decision 1 (the
      migration) and decision 2 (`remove_application`) are yes. Decision 3 no: the plan is revised before 3.2.
      Decision 4 no: task 3.7, the `variables` delta and the capability's variables requirement are dropped.
      Decision 5 changed: the check of 3.1 and the entry of 5.3 change with it. Decision 6 without the poll: 3.4
      and 9.2 are dropped and the delta's poll requirement with them. Decision 7 changed: the defaults in 2.1
      and the delta's table. Decision 8 has no alternative planned: a no stops the line. Verified by each
      decision's line in `proposal.md` carrying the owner's words and date.
- [x] 0.2 Record the assignment: this line is third in the batch and takes `038_previews.sql`. Verified by the
      number in this file, `design.md` and `proposal.md` agreeing with `ls internal/hub/store/migrations` on
      `batch/platform`, where `036_` and `037_` are already present.
- [x] 0.3 Read `more-databases` as it merged, before 3.11 and 4.1. If its destroy was built (its sections 5 and 6),
      this line calls its `down` helper and adds a case to its `removedOnPurpose`, whose signature must carry the
      container's compose project label and not its name alone; if the merged signature is the name alone, this line
      widens it to take the `model.Container` and keeps that line's tests passing. If the owner answered that line's
      decision 5 with "leave it out", neither exists, and this line builds both:
      `down(ctx, log, project, composeFile string)` in `internal/deploy` (`-f` left out when the file is empty) in 4.1,
      and `removedOnPurpose(ctx, host, container model.Container) bool` (more-databases' shape, its task 6.3) in
      `internal/hub/ingest.go` in 3.11, with the service mutex `removalEndMu`, the withholding of `stack_degraded`
      for a stack whose every previous container was withheld, and the whole rule of 3.11 (the `removing`
      half, the finished-removal record, the resolve on finish), each with the tests those tasks name. Either way the
      tool count asserted in 6.3 is the count on `batch/platform` when this line merges plus five: 153 with that line's
      `destroy_database`, 152 without. Verified by a sentence under this task saying which of the two was found, with
      the helper's and the function's signatures as merged.

      Found, 2026-12-15: `more-databases` built its destroy, so this line builds neither. `down` is
      `func (d *Deployer) down(ctx context.Context, log *buildLog, project, composeFile string) (string, error)` in
      `internal/deploy/remove.go`, running `compose down --volumes --remove-orphans` with `-f` left out when the file
      is empty. `removedOnPurpose` is `func (s *Service) removedOnPurpose(ctx context.Context, host model.Host,
      container model.Container) bool` in `internal/hub/ingest.go`: it asks `databaseRemoved`, then each entry
      of the plain slice field `removalRules` (tests only), and the container it takes carries its labels, so no
      widening is needed. The preview rule is added to the built-in checks inside it, not through `removalRules`.
      `removalGuard(containers ...model.Container)` takes `removalEndMu` only for a managed database's container and
      is widened here to a preview's; `everyRemovedOnPurpose` wraps the `stack_degraded` path; `beginRemoval` and
      `endRemoval` are the destroy's own claim and are not used by this line. The mutex is `removalEndMu` as the plan
      names it, with the test hook `beforeRemovalEnd(side string)`. The batch count is 148, so this line asserts 153.

## 1. Model

- [x] 1.1 `internal/model/previews.go`: `Preview` and `PreviewSettings` with the delta's keys, `PreviewKind`,
      `PreviewStatus` and `PreviewRemovalReason` with `Valid`, `DefaultPreviewSettings()`,
      `PreviewSettings.Validate()` (the four ranges), `ValidPreviewLabel`, `PreviewName(base, kind, number,
      label)` and `PreviewSettingsFor(base RuntimeSettings, baseName, previewName string, kind ApplicationKind,
      cpus float64, memory uint64) RuntimeSettings`. Verified by table tests in
      `internal/model/previews_test.go`: names for a number and a label; labels `login`, `a`, `Feature_X`, `-x`,
      `x-`, `pr-12` and one of 21 characters, accepted or refused; a number of 0, a negative one and one of
      eleven digits refused; the copy has no build host; the copied settings lose `ports`, lose `/data:/data`
      and `./x:/y`, keep `data:/var/lib/x`, rename a generated application's service key, and take the smaller
      of each cap; a `Preview` with no application marshals `"application_id": ""`.
- [x] 1.2 `internal/model/projects.go`: `Application.PreviewOf` as `json:"preview_of"`.
      `internal/model/model.go`: `RemoveApplication CommandKind = "remove_application"`, added to
      `AllCommandKinds`, and the event kinds
      `EventPreviewRemoved`, `EventPreviewRemovalFailed`, `EventPreviewSkipped`. Verified by a row in
      `internal/model/model_test.go` that an application that is no preview marshals `"preview_of": ""`, and by
      the existing command-kind and event-kind tables passing with the new rows (shown failing once without).

## 2. Store

- [x] 2.1 `internal/hub/store/migrations/038_previews.sql`: the two tables of `design.md`'s data model, every
      statement guarded. Verified on `storetest.Open(t)` in `internal/hub/store/previews_test.go`: each check
      refuses its out-of-range value (`max_count` 0 and 21, `max_age_days` 0 and 91, `cpus` 0, `memory`
      16777215, an unknown `kind`, `status` and `removal_reason`); deleting an application named by a `previews`
      row as base or as its own is refused by the foreign key, which is `NO ACTION` and not `RESTRICT`; deleting
      an application deletes its `preview_settings`; the schema test (`schema_test.go`) passes both tables with
      no entry in `aboveTenancy` and fails when a policy is dropped (shown once, by hand); applying the file
      twice changes nothing; `make check`'s previous-release-on-new-schema gate.
- [x] 2.2 `internal/hub/store/previews.go` on `OrgStore`: `PreviewSettings(applicationID)` (defaults when no
      row), `SetPreviewSettings`, `Previews(filter)`, `PreviewByID`, `CreatePreview` (with the row's
      `repository`; the application row and the `previews` row in one transaction, reporting an existing row
      instead of failing on the unique key), `SetPreviewCommit` (compare-and-set, reporting whether it moved),
      `MarkPreviewRemoving(id, reason)`, `RevivePreview`, `TouchPreviewDeployed`, `SetPreviewDowned(id, at)`,
      `FailPreviewRemoval(id, error)` (which clears `downed_at`), `RemovingPreviewByApplication(applicationID)`,
      `PreviewsOnHost(hostID)`, `ReleasePreviewClaim(id)`, `FinishPreviewRemoval(id)` (the application, its
      domains, variables and tags and the row or its kept status, in one transaction),
      `DeleteIdlePreviews(baseApplicationID)`, `CountLivePreviews(baseApplicationID)`, `SetPreviewPoll`. On the
      across-organizations handle: `RemovingPreviewsAcrossOrganizations`, `ClaimPreviewRemoval(id, olderThan)`,
      `ExpiredPreviewsAcrossOrganizations(now)`, `PolledPreviewSettingsAcrossOrganizations`. Verified by table
      tests: two goroutines creating one pull request preview leave one row and one application; two goroutines
      setting one new commit, exactly one moves it; a claim younger than the age it is given is refused and an
      older one is taken, and a cleared claim is taken at once; finishing a `dismissed` pull request preview
      keeps the row with no application and finishing a `closed` one deletes it; another organization's handle
      reads nothing; every list is non-nil when empty.
- [x] 2.3 `internal/hub/store/projects.go`: the application reads carry `preview_of` by a left join, and
      `DeleteApplication`, `DeleteEnvironment` and `DeleteProject` delete `dismissed` and `expired` rows beneath
      them first and answer a typed `ErrHasPreviews` for the foreign key's refusal. Verified in
      `projects_test.go` by rows for each delete with an `active`, a `removing`, a `dismissed` and no preview,
      by a row that deleting the organization's row removes both tables' rows and its applications in one
      statement (the `NO ACTION` keys must not refuse it), and by `internal/hub/sqlcount_test.go` holding the
      projects page's query count where it is.
- [x] 2.4 The refusals of 3.9 are made in the store, because the management CLI writes it without `Service`
      (`w.org.UpdateApplication` in `internal/cli/projects.go`, `w.org.SetApplicationSettings` in
      `internal/cli/runtime.go`, the three `w.org.Delete…` calls): `OrgStore.UpdateApplication`,
      `SetApplicationSettings` and `DeleteApplication` answer a typed `store.ErrIsPreview` for a row a
      `previews` row names as its application, inside the statement's own transaction;
      `OrgStore.UpdateProject` and `UpdateEnvironment` answer `store.ErrHasPreviews` for a changed name with
      a live preview beneath. `CreatePreview` and `FinishPreviewRemoval` write and delete the application
      themselves and do not pass through those methods. Verified in `internal/hub/store/projects_test.go`
      by a row per method, each asserting the stored row byte for byte afterwards, and by the same rows
      for an application that is no preview, unchanged.

## 3. Service

- [x] 3.1 `internal/hub/previews.go`: `Service.PreviewSettings` (`reaches`) and `Service.SetPreviewSettings`
      (`requireOwnerOrAdmin`, the kind and host checks, the `preview` environment created when missing,
      disabling marks and deletes as the delta says, the `action` events). Verified in
      `internal/hub/previews_test.go` on `storetest.Open(t)` by a table of principals (owner, admin, operator
      with a grant, a token restricted to the project, an unrestricted `act` token) against the write: the
      first two and the last write, the others get `ErrForbidden` and no row; the 400s with their texts (an
      `image` application, a host with no wildcard domain, one with the proxy off, one attached to a tunnel
      and one attached to a relay); a
      preview given settings is refused; a second enable creates no second environment; disabling with two
      `active`, one `dismissed` and one `expired` row leaves two `removing` and no other.
- [x] 3.2 `Service.reconcilePullRequest`: the cases of the delta, the repository, base-branch, source-kind and
      fork conditions, the name check, the cap, `Service.Deploy` with the head commit, the `action` event.
      Verified by one table in `internal/hub/previews_test.go` over (row state: none, `active` same commit,
      `active` other commit, `removing`, `dismissed`, `expired` same commit, `expired` other commit) times (pull
      request: open, closed) asserting the row afterwards, the deployments queued (their `ref` being the head
      commit) and the events; and by rows for a fork, a head with no repository, another base branch, a
      deploy-key source, previews disabled, a name too long for a compose project, and a head commit that is not
      forty hex characters, each leaving no row and no deployment; a closed pull request still marks its row
      after the base application's `ref` was changed; a revival at the cap is skipped; a name already taken in
      `preview` is skipped with `preview_skipped`; at the cap, the same open pull request reconciled five times
      in one `Service` records one `preview_skipped` event, a second pull request records its own, and a new
      `Service` on the same database records one more; after one preview's removal has finished, the next
      reconciliation of the skipped pull request creates and deploys it; a pull request of another repository
      with the number of an existing row neither redeploys nor closes it. The table fails when the
      compare-and-set is replaced by a plain write, shown once with two goroutines.
- [x] 3.3 `internal/hub/gitsources.go`: `GitHubHookDeploy` takes the event name; `push` and the empty name go
      the old way and skip applications whose `PreviewOf` is set; `pull_request` is decoded into its own
      small struct (action, number, state, head ref, head sha, head and base repository full names, base ref)
      and handed to 3.2 with the actor `hook`; every other event returns an empty list. Verified in
      `internal/hub/gitsources_test.go`: the existing push tests pass unchanged with an empty event; a push
      to a preview's head branch queues nothing for the preview and still deploys a base on that branch;
      `opened`, `reopened` and `synchronize` reconcile as open, `closed` as closed, `labeled` and the event
      `issues` do nothing; a wrong signature with `pull_request` is `store.ErrNotFound` and the body is not
      decoded (a body that is not JSON gets the same answer); a closed organization is refused as today.
- [x] 3.4 `internal/hub/previewpoll.go`: `Service.pollPreviews(ctx)`: sources and repositories from
      `PolledPreviewSettingsAcrossOrganizations`, one token per source per cycle, the listing with its three
      pages, 3.2 per pull request with the actor `preview`, the single read before a removal, `polled_at` and
      `poll_error`, closed organizations skipped. The GitHub calls sit beside `installationToken` in
      `internal/hub/githubapp.go` and use the same base url and client. Verified with an `httptest` GitHub
      that records requests: an opened pull request gets a preview with no webhook; after the base
      application's source was pointed at another repository, the listing of the new repository (which has
      no pull request 12) leaves the old repository's row for pull request 12 `active`, and no single read
      is made for it; an organization that is
      closed gets no request at all (asserted on the recorded requests) and its `polled_at` does not move,
      while an open one beside it is polled; a pull request skipped at the cap is created by the poll cycle
      after a place was freed; a pull request absent
      from the listing and read as closed is marked `removing`; absent and read as open is left; a listing
      that answers 500, one that answers 403 with a rate-limit body and one with a fourth page each remove
      nothing and set `poll_error`; two applications on one repository cause one listing; the token appears
      in no log line (`slog` captured) and in no row; the request paths and the `Authorization` header are
      asserted on the wire.
- [x] 3.5 `Service.CreatePreview` and `Service.RemovePreview`: `mayOperate`, the body's either-or, the 409s and
      400s of the delta, a pull request read through 3.4's single read and reconciled with revival, a branch
      preview created and deployed at the branch, `RemovePreview` idempotent on `removing`. Also
      `Service.Previews` and `Service.Preview` narrowed by `reaches`, with `url` from the application's primary
      domain; `Service.Previews` is the one place that checks the filter and returns `ErrPreviewFilter`,
      declared in `internal/hub/previews.go` with the other errors of `design.md`'s table, so the route and the
      tool pass their inputs through and write no check of their own. Verified by a table of principals (owner,
      operator with an `operator` grant, operator with a `viewer` grant, operator with no grant, a token
      restricted to the project, one restricted to another): create and remove succeed for the first two and the
      fifth, are `ErrForbidden` for the third and `store.ErrNotFound` for the fourth and sixth with nothing
      written or queued; the list holds the project's previews or is empty; and by rows for each refusal text,
      among them `Service.Previews` with `application` and no `project`, `application` and `project` and no
      `environment`, and `environment` and no `project`, each `ErrPreviewFilter`, and with all three, with
      `project` and `environment`, and with `project` alone, each a list.
- [x] 3.6 `internal/hub/previewsweep.go`: `Service.sweepPreviews(ctx)`: expiry, then for each claimed `removing`
      row the wait on a running deployment, the missing-host case, the `remove_application` command through
      `runCommand` with the deploy timeout, `downed_at`, the finish on a later report that holds none of the
      project's containers, the route-set resend and the events. `deployCommand` fails a deployment of a preview
      that is not `active`. `finishDeployment` calls `TouchPreviewDeployed` on a preview's success.
      `Service.Run` gains one ticker, one minute, that starts 3.4 then 3.6 on a goroutine and skips a tick while
      the previous run has not returned; each removal runs on its own goroutine; the claim lasts the deploy
      timeout plus five minutes and is cleared when the command answers; both run once at start. Verified with a
      fake agent: an answering host gets exactly one command whose `deploy` key holds the five fields and no
      variable, the row then has `downed_at` and is still `removing`, and after a report without its containers
      the application, its domain and the row are gone and a `configure_proxy` was sent; a report after
      `downed_at` that still holds a container of the project clears `downed_at`, raises `attempts` and the
      command is sent a second time; a report older than `downed_at` finishes nothing; an offline host leaves
      `removing`, `attempts` 1, `last_error` set and one `preview_removal_failed` event, and sixty-one failures
      give two events (the first and the sixtieth after it) while sixty give one; an agent that answers "unknown
      command" is the same; a deleted host finishes with no command; with a deployment running no command is
      sent, and one is after it finishes; a queued deployment of a `removing` preview fails with `the preview is
      being removed`; a preview deployed fifteen days ago with `max_age_days` 14 on the injected clock becomes
      `expired` and its pull request's unchanged head does not bring it back while a new head does; a `Service`
      built after a row was marked removes it at start. With a fake agent that holds `remove_application` for
      the whole deploy timeout on the injected clock: a second sweep and a second `Service` on the same database
      send no second command, `Run`'s other tickers fire meanwhile (asserted on the dispatch ticker), and after
      the agent answers with a failure the next sweep sends it again at once, not after the claim's age. Each of
      the three guards fails its row when removed, shown once each.
- [x] 3.7 `internal/hub/databases.go`: `resolveVariables` drops organization- and project-scope rows for an
      application whose `PreviewOf` is set (decision 4). Verified in `internal/hub/variables_test.go`: with
      one variable at each of the four scopes and a managed database in `preview`, a preview's deploy command
      and its resolved read carry the environment's, the application's and the database's and neither of the
      others; the base application's are unchanged; the test fails with the filter removed.
- [x] 3.8 `internal/hub/proxy.go`: `ensureInstantDomain` takes a preview's service and port from its base as
      the `wildcard-domains` delta says. Verified in `internal/hub/proxy_test.go` by the delta's two
      scenarios and four more rows: a base whose primary domain is a redirect, a base with no domain, an
      application that is no preview (unchanged), and a preview whose address another application holds on
      the host, which leaves that row byte for byte, gives the preview no address and sets `last_error`.
- [x] 3.9 `internal/hub/projects.go`: the store's refusals of 2.4 surface as `ErrIsPreview` and
      `ErrHasPreviews` (checked in `Service` first, so no `action` event is written, and held by the store
      for every other caller). `UpdateApplication` and `DeleteApplication` on a preview answer
      `ErrIsPreview`, and so does `Service.SetApplicationSettings` (`internal/hub/runtime.go`), which is a
      door of its own; the three deletes answer `ErrHasPreviews` from 2.3; `UpdateProject` with a new name,
      and `UpdateEnvironment` of the `preview` environment with a new name, answer `ErrHasPreviews` while a
      preview beneath is `active` or `removing`, and a description alone still changes. The settings row:
      for a preview, settings that add `8080:80`, a `/data:/data` volume and `cpus` 8 are refused through
      `Service`, through `PUT …/applications/{app}/settings`, through the settings tool and through the
      dashboard form, the stored settings are byte for byte what they were, and the test fails with the
      check removed. Verified by rows in
      `internal/hub/projects_test.go`, each asserting nothing was deleted and no `action` event written, and
      that a deploy, a rollback, a variable and a domain on a preview's application still succeed.

- [x] 3.10 `internal/hub/tunnels.go`: `AttachTunnel` and `AttachRelay` answer `ErrHostHasPreviews` before
      the provider is called, for a host that enabled preview settings name and for a host that an `active`
      or `removing` preview's application names (one store read, `PreviewsOnHost(hostID)`, added to 2.2).
      Rows: settings disabled with one preview still `removing` on the host (refused); `host_id` changed to
      another host with one `active` preview left on the old one (refused on both); the old host after that
      preview's removal finished (attaches). The check sits in `Service` and
      nowhere else, which covers every caller: `AttachTunnel` and `AttachRelay` are called only by the API
      and MCP handlers, and `machinator host tunnel attach` calls the API route. The refusal is also driven
      through the real route in `internal/hub/api/tunnels_test.go` (409 `the host is a preview host`, no
      request to the fake provider), which fails with the check removed. Verified in
      `internal/hub/tunnels_test.go` with the recording fake provider: the attach is refused, the provider
      received no request and no `action` event was written; the same host with previews disabled attaches
      as before.
- [x] 3.11 `internal/hub/ingest.go` and `previewsweep.go`: the removed-on-purpose rule in `more-databases`'
      shape. (a) `removedOnPurpose(ctx, host, container model.Container) bool` gains the preview case: yes
      when the container's compose project ends in an application id and either a `removing` preview names
      that application (`RemovingPreviewByApplication`) or the hub finished removing that application from that
      host within ten minutes (`finishedRemovals`, keyed by organization, host and application id, written by the
      finish under `removalEndMu`); asked only when such a container has left the report.
      (b) The sweep's finish deletes and resolves:
      with the application and the row it resolves every open `container_exited` and `stack_degraded` alert
      of that compose project, writing the recovery events. (c) Ingest's ask-and-write for such a container
      and the finish's delete-and-resolve each run whole under `removalEndMu`, the service mutex
      `more-databases` built, held with no other lock. The function, the mutex and the rule are created here
      only in the fallback of 0.3. Verified in `internal/hub/ingest_test.go`, one `t.Run` each, the two
      orders driven by a hook each side waits at before it takes `removalEndMu`:
      - report before the finish: a report that drops the two running containers of a `removing` preview
        records neither event, and the finish that follows leaves no open alert;
      - report after the finish: an ingest held after its replace while the finish runs
        (`TestAReportInFlightAtTheFinishRaisesNothing`): neither event is recorded and no alert is open; with
        the record write removed the test fails;
      - a stack the hub never removed leaves (`TestAnUnrelatedStackThatVanishesStillAlerts`: `shop-preview-20250101`,
        `shop-preview-x-deadbeef`, `reports-20250101`, `shop-deadbeef`): both events;
      - the same application id on another host, and the same host past ten minutes
        (`TestFinishedRemovalIsRememberedPerHostAndForTenMinutes`): both events; inside the window, none;
      - a fresh `Service` on the same store after a finish raises nothing on the next report;
      - the store refuses a rename of a project with an `active` or `removing` preview
        (`internal/hub/store/previews_test.go`, `ErrHasPreviews`);
      - the two held at their hooks and released in each order: no open alert in either, asserted on the
        alert rows and not on the event count alone;
      - a preview with an open `container_exited` alert before it was marked: the finish resolves it and
        one `container_recovered` event is written;
      - an `active` preview and an ordinary application that exists drop their containers: both events, as
        today;
      - a report in which nothing left makes no extra query (`sqlcount_test.go` unchanged).
      Each of (a), (b) and (c) fails its row when removed, shown once each; the record's row fails with the write
      removed.

- [x] 3.12 The deploy a preview is owed (`design.md`, "A deploy that is owed is a mark on the row"):
      `CreatePreview` and `SetPreviewCommit` write `claimed_at` in the statement that states the fact, and
      `OrgStore.QueueOwedPreviewDeploy` locks the row, inserts the rows through the helper `AddDeployments` uses
      and clears the mark in one transaction. Verified by the store tests
      `TestPreviewOwedDeployIsRecordedWhereTheFactIsStated` and `TestQueueOwedPreviewDeploy` (a removing row drops
      the mark and queues nothing; a failure leaves it owed), and by `TestPreviewDeployConcurrentRequests`, eight
      requests leaving one deployment row.
- [x] 3.13 The sweep pass: `sweepPreviews` queues every `active` row owed for more than a minute, as the actor
      `preview`, and writes `last_error` only when the text differs. Verified by `TestPreviewDeployOwedAfterCancel`,
      `TestPreviewDeployOwedAcrossRestart`, `TestPreviewDeployRequestRacesSweep`,
      `TestPreviewDeployOwedFailureIsWrittenOnlyWhenItDiffers` and `TestPreviewNewHeadKeepsCommitWhenQueueFails`.
- [x] 3.14 The old mechanism is removed: `retryFirstDeploy`, `ClearPreviewError`, the commit put-back in
      `reconcileOpen`, the commit clear in `createPreview`, and `queuePreviewDeploy` with its own read of the
      application. A manual failure is `ErrPreviewDeploy` and leaves the deploy owed. Verified by
      `TestPreviewDeployOwedAfterFailedApplicationRead`, `TestFirstDeployThatCannotBeQueuedStaysOwed` and the 503
      tests of the API, the dashboard and the MCP server.

## 4. Agent

- [x] 4.1 `internal/deploy/remove.go`: `Deployer.Remove(ctx, spec, progress)`: the compose project from
      `model.ComposeProject`, `docker compose -p <project> down --volumes --remove-orphans` through the `Runner`
      through the `down` helper `more-databases` built in `internal/deploy` (called with no compose file; this
      task writes that helper only in the fallback of 0.3), then the checkout (`<root>/<application id>`), the
      generated directory (`<root>/<project>`) the key file (`<root>/<application id>` + `KeyFileSuffix`) and a
      static application's Dockerfile (`<root>/<application id>` + `StaticDockerfileSuffix`), each resolved and
      required to sit directly under the root. Verified in `internal/deploy/remove_test.go` with the recording
      `Runner` and `t.TempDir`: the argument list is exactly those six values; the four paths are gone, the
      static Dockerfile's row being a `static` application's, and a sibling application's directory is
      untouched; nothing to remove is success; an application id of `../x`, a project name with an upper-case
      letter and an empty environment are each refused before the `Runner` is called; a failing `down` returns
      the error and deletes nothing. `internal/hub/argvaudit_test.go` passes with the new call.
- [x] 4.2 `internal/agent/agent.go`: `remove_application` in the dispatch and in the deploy-timeout case,
      calling 4.1 and returning its log as the result's output. Verified in `internal/agent/agent_test.go`:
      a command of the kind with a `deploy` key reaches `Remove`; one with no `deploy` key is refused; an
      unknown kind still answers as before.

## 5. API

- [x] 5.1 `internal/hub/api/table.go` and `previews.go`: the five routes of the delta's table with summaries,
      parameters, request and response types; `respond.go` maps the errors of `design.md`'s table. Verified with
      `httptest` in `internal/hub/api/previews_test.go`: each route's happy answer and status; `[]` for an empty
      list; the list narrowed by `project` and `environment` together; `?application=web` with no `project` or
      no `environment`, and `?environment=staging` with no `project` (an environment needs its project), each
      answer 400 from `Service.Previews`' check,
      `an application needs its project and environment, and an environment its project`;
      settings read as defaults; each refusal's status and text; 403 `forbidden: act
      scope required` for a read-only token on each write; a preview of another organization is a 404.
      `TestRouteTableMatchesMux` and `TestOpenAPIDocument` pass with the rows.
- [x] 5.2 `internal/hub/api/gitsources.go`: `githubHook` passes `X-GitHub-Event` to the service. Verified in
      `gitsources_test.go`: a signed `pull_request` `opened` answers 202 with one deployment; `closed` answers
      202 with `[]`; `issues` answers 202 with `[]`; an unsigned one answers 404; a push with no event header
      answers as it did.
- [x] 5.3 The completeness table (`internal/hub/api/reach_test.go`): the four application- and
      preview-scoped routes join the project-scoped list (a token restricted to another project gets 404, and
      `GET /api/previews` leaves the other project's rows out); the settings `PUT` is driven as an entry that
      needs every project (403 to the restricted token and to a token built with a reach of one project).
      Verified by the test passing, and failing with one of the five entries removed (shown once).

## 6. MCP

- [x] 6.1 `internal/hub/mcp/previews.go` and `mcpserver.go`: the five tools, the three writes `requireAct`
      first, an application named by `project`, `environment` and `application` as `deploy_application` names
      one (two applications called `web` in `production` and `staging` each get their own settings, asserted);
      `list_previews` with `application` and no `project` or no `environment`, and with `environment` and no
      `project`, answers `an application needs its project and environment, and an environment its project`, and
      the three inputs are required in the schema of the other three tools that take them. Verified over the
      SDK's in-memory transport in `previews_test.go`: each read equals what its route answers for the same
      fixture; `forbidden: token lacks act scope` for a read-only token on each write; `not found` for a preview
      of another project with a restricted token; an `action` event naming the token after `create_preview` and
      after `remove_preview`.
- [x] 6.2 Parity and schemas: five rows join `mirrored` in `parity_test.go`, none joins `exceptions`, and
      `testdata/tool_inputs.json` gains the five tools. Verified by the parity test and the input-schema test
      passing, the parity test shown failing once with one row removed.
- [x] 6.3 The tool count is the count on `batch/platform` when this line merges plus five (0.3). With both
      earlier lines' tools that is from 148 to 153, everywhere it is asserted: `TestListTools`, `http_test.go`,
      `internal/e2e/e2e_test.go` (comment and assertion) and `README.md`; if 0.3 found `destroy_database` left
      out, it is from 147 to 152. Verified by those tests passing at the batch count plus five and failing
      at the batch count (shown once), the two numbers written under this task as 0.3 found them.

## 7. CLI

- [x] 7.1 `internal/cli/previews.go`, routed from `runApp` in `projects.go` as `app preview`, in
      `printAppUsage`: `list [PROJECT]`, `settings PROJECT ENV APP [--enable|--disable] [--host H] [--max N]
      [--max-age-days N] [--cpus F] [--memory BYTES]`, `add PROJECT ENV APP (--pr N | --branch B --label L)`
      and `remove ID`, each through `Service`, the actor being `operatorActor`. Verified through `Run` in
      `internal/cli/previews_test.go` on `storetest`: `settings` with no flag prints the defaults; `--enable`
      without `--host` is a usage error; `add` with both `--pr` and `--branch`, and with neither, are usage
      errors; `add --branch` leaves a queued deployment the test reads from the store; `remove` leaves the
      row `removing`; `list` prints one line per preview with its status and address; each write's `action`
      event names the operator.
- [x] 7.2 The management CLI's own application commands on a preview. Verified through `Run` in
      `internal/cli/projects_test.go` and `runtime_test.go` on `storetest`: `machinator app set` renaming a
      preview's application, `machinator app settings set` adding `8080:80`, a `/data:/data` volume and `cpus`
      8 to one, `machinator app remove` of one, `machinator app remove` of a base with a live preview, and
      `machinator env remove` and `machinator project remove` above one are each refused with a non-zero exit
      and exactly one sentence, asserted per command and not as "any store error": the first three print
      `a preview is changed through its base application`, the other three
      `the application still has previews`; the rows are byte for byte what they were, and no `action` event is
      written. The first three (`app set`, `app settings set` and `app remove` of a preview) fail with the store
      check of 2.4 removed; the other three (`app remove` of a base, `env remove`, `project remove`) fail
      with 2.3's deletion of idle rows and its mapping of the foreign key to `ErrHasPreviews` removed, where
      the command then ends in an untyped database error and not the store's sentence.

## 8. Dashboard

- [x] 8.1 `internal/hub/web/previews.go` and `templates/projects.html`: per application on the projects page,
      its previews (name, pull request number or branch, status, address as a link, `last_error`, age), a
      Remove button and a create form for a viewer who may operate, and the settings form for an owner or an
      admin with `polled_at` and `poll_error`; the note that a preview is a copy taken when it is created,
      that `extra` is copied as written and that a compose service the settings do not name is not capped. A
      preview's application is drawn under its base and not as an application of its own. Routes
      `POST /applications/{id}/previews/settings`, `POST /applications/{id}/previews` and
      `POST /previews/{id}/remove`, each through `Service`. Verified in `internal/hub/web/previews_test.go`:
      an owner sees all three forms; an operator with a grant sees the list, Remove and create and no
      settings form, and a posted settings form answers 403; a `viewer` grant draws no button and each post
      answers 403; a member with no grant on the project sees nothing of it and each post answers 404; each
      write's row and its `action` event naming the viewer's email; a branch name of `<script>` is shown
      escaped.
- [x] 8.2 The query count of the projects page is asserted with previews present. Verified by
      `internal/hub/sqlcount_test.go` gaining a fixture of three applications with two previews each and the
      count not growing with the number of previews.

## 9. The whole system

- [x] 9.1 `internal/e2e/e2e_test.go`: against a hub and an agent with the suite's fake `docker` and an
      `httptest` GitHub, previews are enabled through `set_preview_settings` over `/mcp`, a signed
      `pull_request` `opened` is posted, the deployment succeeds and `GET /api/previews` shows the address;
      a signed `closed` is posted, the sweep runs, the fake `docker` recorded `compose -p … down --volumes
      --remove-orphans`, and the list is `[]`. Verified by `internal/e2e` passing inside `make check`, never
      beside another `go test`.
- [x] 9.2 The same suite with no webhook: the fake GitHub lists one open pull request, the poll creates the
      preview, the fake then answers the pull request as closed, and the preview is removed. Verified as 9.1.
- [x] 9.3 A browser drive against a scratch database (`CLAUDE.md`, "Drive a hub and an agent against a
      scratch database"), with a local agent, a host given a wildcard domain and an `httptest`-style fake
      GitHub started from the test helpers; no real host and no real GitHub. It must show:
      - as the owner, the projects page with the settings form; enabling with a host that has no wildcard
        domain shows `the preview host needs a wildcard domain and its proxy on`; enabling with one that has shows the
        settings saved and a `preview` environment;
      - a branch preview created from the form appears as `active` under its base with a deployment
        running, then with its address as a link once the deployment succeeded, and the address is the
        delta's label;
      - a fourth preview with `max_count` 3 shows
        `the application already has its maximum number of previews`;
      - Remove turns the row to `removing` at once and it is gone after the sweep; with the agent stopped it
        stays `removing` with the error shown, and goes after the agent is started again;
      - as an operator with a grant: the list, Remove and create, no settings form; as a member with a
        `viewer` grant: the list and no button; as a member with no grant: nothing of the project;
      - the events page holds the `action` events with their actors and no line of container output.
      Verified by reporting what each step showed, with the refusal texts copied from the screen.

## 10. Checks that guard the rules

- [x] 10.1 No caller string reaches a name or an argument. Verified by a table in
      `internal/hub/previews_test.go` of hostile inputs through each door of 3.2, 3.3 and 3.5 (a head branch
      of `--upload-pack=x`, `a;b`, `$(x)` and one with a newline; a label of `../x`; a head commit of
      `HEAD;x`; a repository full name with a slash too many): each is refused before a row is written, no
      command reaches the fake agent, and the refusal names the field.
- [x] 10.2 No secret in a new record. Verified by a test that runs a webhook, a poll and a removal with a
      sentinel installation token and a sentinel variable value and finds neither in any `events` row, any
      `previews` row, any captured `slog` line or any command but the deploy's own `clone_url`.

## 11. Record

- [x] 11.1 `README.md` names previews where it names deploys and git sources: what turns them on, the GitHub
      App permission and event the owner sets, the wildcard domain they need, the limits, and that a preview
      host should run nothing in production. Verified by reading the rendered sections.
- [x] 11.2 The rollback note of `design.md`'s failure modes, in `README.md`'s install section: before an
      older release is installed, previews are disabled on every application and `machinator app preview
      list` is read until it is empty; and the upgrade note that agents are updated before a preview can be
      removed from their host. Verified by `grep -n 'app preview list' README.md` hitting that section and by
      running the two commands of the note against the scratch hub of 9.3.

## 12. Archive

- [x] 12.1 At archive, by hand, in the commit that ships the change, against the main specs as the archive left
      them: the `mcp` spec's tool table gains the five rows and its heading the new count; the `api` spec's
      route table gains the five rows; the `store` spec's migration list gains the file and its tables section
      the two tables; the `cli` spec gains `app preview`; the `dashboard` spec's projects page gains the
      previews block and its three form routes with the `action` messages of `design.md`'s table; the `agent`
      spec's command-kind table ("The agent executes a fixed vocabulary of command kinds") gains
      `remove_application` with what it runs, its timeout requirement names it, and the `deploys` spec says the
      hub sends it for a preview alone; the `compose-stacks` requirement "A stack's state change is an event,
      and the container events beneath it stay" gains a sentence pointing at the removed-on-purpose case; the
      `tunnels` spec's attach requirement gains the refusal for a preview host; the `projects` spec's hierarchy
      requirement says an application, environment or project with a live preview is not deleted and names
      `preview_of`; the `variables` spec's resolution requirement arrives by this change's own MODIFIED delta
      (if decision 4 is yes); the specs that list event kinds gain the three. Verified by `grep -c` in each main
      spec for each new name, with the backticks, none at zero, and by `openspec validate --all --strict
      --no-interactive`.
      Done 2026-12-15: `mcp`, `api`, `store`, `cli` (new `Preview management` requirement), `dashboard`, `agent` (kind
      table and timeout), `deploys`, `compose-stacks`, `tunnels` and `projects` edited by hand; the three event kinds
      are named in the `preview-deployments` spec, the only spec that lists them; `grep -c` of each new name is above
      zero and `openspec validate` passes for every spec.
- [x] 12.2 After archiving, the merged `git-sources`, `wildcard-domains` and `variables` requirements are read once
      against the main specs as they stood: a MODIFIED requirement that lost a sentence another line added is
      fixed by hand. Verified by the diff of the three files.
      Done 2026-12-15: the merged `git-sources`, `wildcard-domains` and `variables` requirements were read against
      `git diff`; no sentence another line added was lost.

## 13. Ritual

- [x] 13.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`, `openspec
      validate --all --strict --no-interactive`, through `mkdir -p logs && make check > logs/check.log 2>&1`,
      its exit code read. The tool-count recount: five tools were added, so the count is the batch count task
      0.3 found plus five (153, or 152 if `destroy_database` was left out), in `TestListTools`, `http_test.go`,
      `internal/e2e`, `README.md` and the `mcp` spec's heading, `grep -c 'mcp.AddTool'
      internal/hub/mcp/mcpserver.go` agrees, and the parity test passes with no route unaccounted for. The line
      itself is merged on its quick part (`make quick`) and the tests of the packages it changed; the full gate
      runs once on `batch/platform`.
      Done by the full gate recorded on #200 at the batch tip, and the Fable review rounds recorded there.
