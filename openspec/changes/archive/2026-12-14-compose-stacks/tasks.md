## Line and order

Line `feat/compose-stacks`, branched from `batch/health`, with a draft pull request into it. It is the first of
the batch's three lines to merge: `application-health` section 9 and `engine-metrics`' recount are built after
it. No migration, and no change to `go.mod`.

Rules the build must keep (CLAUDE.md): the constants in `model.CommandKind` are the whole vocabulary; a name is
refused by `model.ValidName`, never sanitised, and nothing a caller supplied reaches a shell or a Docker
`filters` value; the Docker socket is reached from `internal/collect` only; `Service` is the only door to the
store and handlers and tools are parse, call, encode; every verb needs `act` and leaves an `action` event naming
the actor; another organization's host or stack is 404; an empty list is `[]`; tests are table-driven with
`t.Run` and a database comes from `storetest.Open(t)`; lines are at most 120 characters and comments sparing.
Never two `go test` runs in one tree. `design.md` holds the decisions these tasks lean on.

## 1. Model

- [x] 1.1 `internal/model/model.go`: the constants `StartStack`, `StopStack` and `RestartStack` (`start_stack`,
      `stop_stack`, `restart_stack`), each in `AllCommandKinds`, none of them `Streams()`; the event kinds
      `EventStackDegraded` (`stack_degraded`) and `EventStackRecovered` (`stack_recovered`). Verified by
      `TestAllCommandKindsIsComplete` and three new rows in the `Valid` table of `internal/model/model_test.go`.
- [x] 1.2 `internal/model/projects.go`: `Stack` (`host_id`, `project`, `environment`, `owner`, `state`,
      `services`, `containers`), the `StackOwner` constants `application`, `database`, `discovered` and the
      `StackState` constants `running`, `partial`, `stopped`; `DiscoveredApplication` gains `State` as
      `json:"state,omitempty"`. Verified by a table test that marshals a `Stack` with no services and no
      containers to `[]` for both, and a `DiscoveredApplication` without a state to JSON with no `state` key.

## 2. Collector and agent

- [x] 2.1 `internal/collect/docker.go`: `StartStack`, `StopStack` and `RestartStack(ctx, project)`, over one
      unexported helper: `ValidName` first, then `GET /containers/json?all=1` with the labels read before
      `sanitizeLabels`, the containers whose `com.docker.compose.project` equals `project` selected by string
      comparison, each sent the request `Start`, `Stop` and `Restart` send, at most 4 at a time, under a
      20-second deadline derived from `ctx`. The output is the delta's lines sorted by container name; the
      error is non-nil when any line is a failure, a `no answer` or a
      `not reached`, and `no containers in stack <project>`
      when nothing was selected. Verified in `internal/collect/docker_test.go` against an `httptest` socket by
      a table over the three verbs: the list request carries no `filters` query and the project string appears
      in no request line; exactly the project's containers receive `POST …/start`, `…/stop?t=10` or
      `…/restart?t=10` and a container of another project receives none; 204 and 304 lines; one container
      answering 500 gives its line, `ok` false, and the others still acted on; never more than 4 requests in
      flight (a counting handler); a handler that blocks past a shortened deadline gives `no answer: <name>` for
      each call already sent and `not reached: <name>` for each never sent, and returns inside it; a container
      carrying 70 labels whose project label sorts after the
      64th is still selected; an invalid name returns `model.ErrInvalidName` with no request made; an empty
      selection.
- [x] 2.2 The own-stack refusal: `StopStack` and `RestartStack` return `ErrOwnStack` (`refused: the agent's own
      stack`) before any start, stop or restart request when a selected container's id is the one the
      mountinfo path names; `StartStack` is not checked; no path set means no check. Verified in
      `docker_test.go` with the mountinfo fixtures under `testdata/` the lifecycle change added: refused for
      `stop` and `restart` with only the list request made, not refused for `start`, not refused when the own
      container is in another project, not refused with no path. The test fails without the check, which posts
      the stops.
      Under `network_mode: container:X` the mountinfo names X, so the check refuses X and every container
      joined to X's network (`Docker.ownIDs`, shared with `Stop`), and their projects: rows in the same test fail
      without it, the stop posted for the sharer's project.
- [x] 2.3 `internal/agent/agent.go`: `DockerCollector` gains the three methods and `Execute` three cases
      shaped as `StartContainer`'s (`docker not available` when the collector is nil); `timeoutFor` is
      unchanged. Verified in `internal/agent/agent_test.go` by a table over the three kinds through `Execute`
      with the package's fake: the fake saw exactly the target, a collector error becomes `ok` false with its
      output kept, a nil collector answers `docker not available`, the target `--force` answers `invalid
      target` with nothing called, and the target `my_app` is passed through.
- [x] 2.4 `internal/agent/fleet_test.go`: the three kinds join `monitorOnlyKinds` as `false`, and the "was
      refused but something ran" check counts the fake's stack calls. Verified by
      `TestMonitorOnlyRefusesEveryKindButLogs`, shown failing once with a kind marked `true`. The fakes in
      `internal/agent/agent_test.go`, `fleet_test.go` and `internal/e2e/e2e_test.go` gain the methods.
- [x] 2.5 SSH mode needs no code: `dockerCollector` in `internal/hub/sshmode/remote.go` embeds `*collect.Docker`
      and sets no mountinfo path. Verified by a case beside the lifecycle one in
      `internal/hub/sshmode/poll_test.go`: `Service.StopStack` against the `sshtest` server posts the stop for
      each container of the project and answers `ok`.

## 3. Grouping and state

- [x] 3.1 `internal/hub/stacks.go`: `Stacks(containers, ownApplicationIDs, ownDatabaseIDs) []model.Stack`, pure,
      taking no store handle: grouped by `com.docker.compose.project`, environment from
      `com.docker.compose.project.environment`, service from `com.docker.compose.service` or the container's
      name, `model.IsVerifyContainer` names left out, owner from `composeProjectTrailingID` against the two
      sets, state from the delta's table, sorted as the delta says. Verified in `internal/hub/stacks_test.go`
      by a table: two containers of one project are one stack; five services with one exited is `partial`;
      none running is `stopped`; `restarting`, `paused`, `created` and `dead` each count as not running; no
      service label falls back to the name; a project ending in an application id this host deployed is
      `application`, in a database id `database`, in neither `discovered`; a container with no project label
      is in no stack; no containers gives an empty, non-nil slice.
- [x] 3.2 `DiscoverApplications` sets `State` on each `compose`-sourced row from the same state function, and
      leaves it empty for a row classified by a `MACHINATOR_HUB_APP_LABELS` key. Verified by rows in
      `internal/hub/discover_test.go`: a compose row carries `partial`, a label-key row carries none, and an
      own application's project is still excluded.
- [x] 3.3 `Service.Stacks(ctx, p, hostID)` and `Service.Stack(ctx, p, hostID, project)` in `stacks.go`: the
      host's stored containers and the two own-id sets, read as `DiscoveredApplications` reads them; `Stack`
      returns `store.ErrNotFound` for a project the snapshot does not hold. Verified on `storetest.Open(t)`:
      a host with an own application's project, a managed database's and a foreign one lists three stacks with
      the three owners; another organization's principal gets `ErrNotFound` for the same host id.

## 4. Events

- [x] 4.1 `internal/hub/ingest.go`: `diffContainers` passes the previous and the new snapshot to `diffStacks`,
      which emits `stack_degraded` (warning, Subject the project, Message naming the services not running)
      for a stack leaving `running`, `stack_recovered` (info) for one returning to it, nothing for a stack not
      in the previous snapshot, and for a stack absent from the new one `stack_degraded` (`… is gone`) if it
      was `running` and `stack_recovered` (`… was removed`) otherwise; nothing at all when the report's Docker
      is unavailable. Verified in `internal/hub/ingest_test.go` on `storetest.Open(t)` by a table of report
      sequences asserting the events: running to partial raises one `stack_degraded` naming the service and
      one `container_exited`; partial to stopped raises no stack event; back to running raises
      `stack_recovered`; a first report of a stopped stack raises nothing; a stopped stack whose containers
      vanish raises `stack_recovered`; a running stack that vanishes raises `stack_degraded`; `docker: false`
      after running stacks raises no stack event; `containers_failed` raises none and keeps the snapshot.
- [x] 4.2 `internal/hub/store/alerts.go`: `AlertOpen(ctx, kind, hostID, subject)`, whether an unresolved alert
      exists for the three (if `application-health` merged first it is already there: keep that one).
      `diffStacks` calls it only for a stack absent from the previous snapshot that reports `running`, and
      raises `stack_recovered` when it answers true. Verified in `alerts_test.go` (true after `OpenAlert`,
      false after `ResolveAlert`, false for another subject or organization) and by rows in 4.1's table driven
      through a real notifier: a running stack removed and reported running again raises `stack_degraded`
      then `stack_recovered` and leaves no alert open; a first-seen running stack with no alert open raises
      nothing; a first-seen stopped stack raises nothing.
- [x] 4.3 `internal/hub/alert/alert.go`: `{EventStackDegraded, EventStackRecovered}` joins `eventPairs`.
      Verified in `internal/hub/alert` by rows in the pairing table test: `stack_degraded` opens one alert and
      notifies a matching route once, a second `stack_degraded` for the same host and project is silent,
      `stack_recovered` resolves it; and by an `internal/hub` test that a stopped stack pruned away leaves no
      open alert.

## 5. Service verbs

- [x] 5.1 `internal/hub/commands.go`: `StartStack`, `StopStack` and `RestartStack(ctx, p, host, project)`:
      `ValidName` (`model.ErrInvalidName`), then `Stack` on the snapshot (`store.ErrNotFound`), then the
      `restart` helper with the kind. The helper's message for the three is `<verb> of stack <project>
      requested by <actor>: <outcome>`; every other kind's sentence is unchanged. Verified in `internal/hub`
      by three rows added to the table of `broker_test.go` that already drives the eight acting kinds, each
      against a host whose snapshot holds the project: the queued kind and target, one `action` event with
      actor, Subject and message for `ok` and for a failed result, the `withdrawn: no agent took it within` event
      when the fake agent never polls (the queue is empty afterwards) and the `no answer within …; the agent may
      still run it` event when an agent took the command and never answered, no event when the host is not
      polling; plus cases of their own: a project the
      snapshot does not hold is `ErrNotFound` with nothing queued and no event, `--force` is
      `model.ErrInvalidName` with nothing queued, a project named `my_app` is acted on, and an
      `application`-owned and a `database`-owned stack are both acted on with the `databases` row untouched.

## 6. API

- [x] 6.1 `internal/hub/api/table.go` and `hosts.go`/`actions.go`: the five routes of the delta's table, the
      two reads door `read` beside `GET /api/hosts/{host}/discovered`, the three verbs door `act` beside the
      container verbs, each with a summary and path parameters; `stop`'s summary says a cleanup schedule's
      prune removes a stopped stack's containers and, in an `all` run, their volumes. Verified with `httptest`
      in `internal/hub/api`: the list answers `[]` for a host with no compose containers and the three owners
      for the fixture of 3.3; the item answers the stack and 404 for a project not on the host; a table over
      the three verbs: 200 `ok` true, 200 `ok` false with `error` set, 403 `forbidden: act scope required`
      for a read-only token against a host that does not exist, 404 for a host in another organization, 404
      for a project not on the host, 400 for `--force`, 503 for a host that is not reporting, 504 inside a
      shortened command timeout. `TestRouteTableMatchesMux` and `TestOpenAPIDocument` pass with the rows.

## 7. MCP

- [x] 7.1 `internal/hub/mcp/tools.go`, `mcpserver.go` and `scopes.go`: `list_stacks` (`host`), `get_stack`
      (`host`, `stack`), and `start_stack`, `stop_stack`, `restart_stack` (`host`, `stack`), the three verbs
      `requireAct` first, then `ResolveHost`, then the method of 5.1. `stop_stack`'s description says nothing
      is removed, that a cleanup schedule's prune removes a stopped stack's containers and an `all` prune their
      volumes, and that a stopped `application` stack comes back at its next deploy; `start_stack`'s and
      `restart_stack`'s say containers are acted on in no dependency order. `get_host`'s answer, and so the
      `machinator://hosts/{host}` resource, gains `stacks`, `[]` for a host with none. The `instructions`
      constant names the three verbs beside the container verbs. Verified over the SDK's in-memory transport
      in `internal/hub/mcp` by a table over the five: the reads decoded from structured content and equal to
      what the routes answer for the same fixture; the verbs `ok` with the fake agent's output,
      `forbidden: token lacks act scope` for a read-only token naming a host that does not exist, `not found`
      for a host in another organization and for a project not on the host, `invalid name` for `--force` as a
      tool error, `host unreachable: not reporting`; a test reading the three descriptions through `ListTools`
      for the sentences above; `get_host` and a read of `machinator://hosts/{host}` both carrying `stacks`.
- [x] 7.2 Parity and progress: five rows join `mirrored` in `internal/hub/mcp/parity_test.go`, none joins
      `exceptions`, and `testdata/tool_inputs.json` gains the five tools' property names. The three verbs do
      not call `startProgress`. Verified by the parity test, the act-tool table test of `mcp-parity` 2.2 and
      the input-schema test passing, the parity test shown failing once with one row removed, and an
      in-memory call of `stop_stack` that carries a progress token receiving no `notifications/progress` and
      the same result as one without.
- [x] 7.3 The tool count goes from 134 to 139 everywhere it is asserted: the `want` list of `TestListTools`,
      `internal/hub/mcp/http_test.go`, `internal/e2e/e2e_test.go` (comment and assertion) and `README.md`
      ("one hundred and thirty-four tools"). Verified by those tests passing at 139 and failing at 134 (shown
      once).

## 8. CLI

- [x] 8.1 `internal/cli/remote.go`: `mach remote stacks HOST [--json]`, in `runRemote`'s switch and
      `printRemoteUsage`: `GET /api/hosts/{host}/stacks` as a table of project, owner, state and services,
      then `GET /api/hosts/{host}/cleanup` as the host's cleanup schedules or `no cleanup schedules`; `--json`
      prints the first body unchanged. Verified through `Run` in `internal/cli/remote_test.go` against an
      `httptest` hub: both requests made with the bearer, the table and the schedules printed, `no stacks`
      and `no cleanup schedules` for an empty host, `--json` byte-equal to the body, and a 404 host reported
      as the error the other `remote` commands print.
- [x] 8.2 `internal/cli/databases.go`: `mach db remove` also prints the database's compose project
      (`model.ComposeProject` of the project, environment, `db` and the id) and that `stop_stack` stops it
      without removing anything. Verified by the `want` lines of the existing case in
      `internal/cli/databases_test.go`.

## 9. Dashboard

- [x] 9.1 `internal/hub/web/handlers.go` and `templates/host.html`: a Stacks table above Containers — project,
      owner, state, services — read through `Service.Stacks`, with the host's cleanup schedules named beside
      it (how many, which kinds, a link to the Cleanup schedules section) or nothing when there are none, and
      a compose-sourced row of Discovered applications showing its state. No form: the page offers no verb.
      Verified in `internal/hub/web/web_test.go`: the host page of a fixture with a `partial` stack shows the
      project, `partial` and the service names above the Containers heading; a host with a cleanup schedule
      names it in the Stacks section; a host with no stacks shows the empty row; a viewer of another
      organization gets the page's 404.
- [x] 9.2 Drive it in a browser, on a scratch database with a hub and an agent as CLAUDE.md describes, against
      a host running a real two-service compose project: the host page shows the stack `running`; after
      `docker stop` of one container and a report it shows `partial` and the events page shows
      `stack_degraded`; `stop_stack` over the API with an `act` token leaves it `stopped` with an `action`
      event naming the token; a read-only token is refused; a viewer sees the table and no control. Verified
      by reporting what was seen on each page, not by the suites.
      Seen on batch/health, drives at 33da9c4 (2026-12-12) and 2cc6a32 (2026-12-13), demo project `b2demo`: stacks
      `running`, partial/degraded and `stopped`, with the `stack_degraded` event; `stop_stack` and `start_stack` with
      an `act` token each wrote an `action` event, a read-only token got 403, an unknown project 404 and the agent's
      own stack was refused (also `stop_container` of the agent's own container, with the agent still running); the
      viewer saw no forms or controls.

## 10. The whole system

- [x] 10.1 `internal/e2e/e2e_test.go`: the suite's fake Docker reports two containers of one compose project;
      `list_stacks` over `/mcp` names it `running`; an `act` token calls `stop_stack` and the event log holds
      the `action` event naming the token; a later report with one container exited raises `stack_degraded`.
      Verified by `internal/e2e` passing inside `make check`, never beside another `go test`.

## 11. Record

- [x] 11.1 `README.md` names stacks where it names discovered applications and the lifecycle verbs. Verified by
      reading the rendered sections.
- [x] 11.2 At archive, by hand, in the commit that ships the change: the `agent` spec's command-kind table
      gains the three rows; the `api` spec's route table the five rows beside the container rows; the `mcp`
      spec's tool table the five rows, its heading reading the count the batch branch then holds (139 if this
      line merged alone, 143 with `engine-metrics`); the `hub` spec's alert requirement the pair
      `stack_degraded`/`stack_recovered` and its ingest requirement the stack diff; the `cli` spec `mach
      remote stacks`; the `dashboard` spec the host page's Stacks table; the `discovered-applications` spec the
      `state` key. Verified by `grep -c` in each main spec for each new name, none at zero — with the
      backticks, so that `stop_stack` is not counted inside another word — and by
      `openspec validate --all --strict --no-interactive`.
      Done by hand in the `agent`, `api`, `mcp` (heading now 143), `hub`, `cli`, `dashboard` and
      `discovered-applications` main specs.
- [x] 11.3 After archiving, read the merged `databases` requirement "Removing a database removes only the hub's
      record" once against this change's MODIFIED block for lost detail. Verified by the diff of the two.

## 12. Ritual

      Compared the merged `databases` requirement with the MODIFIED block (identical) and with the pre-change text
      (nothing lost; the "not a command kind" sentence is restated for `stop_stack`).
- [x] 12.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. The tool-count recount: five
      tools were added, so the count is 139 in `TestListTools`, `http_test.go`, `internal/e2e`, `README.md`
      and the `mcp` spec's heading, `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agrees, and the
      parity test passes with no route unaccounted for. If `engine-metrics` merged first, every one of those
      reads 143 and this task says so in its report.
      The full gate runs at the archive commit before the green light. `engine-metrics` merged first, so the count
      is 143 everywhere it is asserted.
