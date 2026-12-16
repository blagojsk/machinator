## Line and order

Line `feat/application-health`, branched from `batch/health`, with a draft pull request into it. Sections 1 to
8 are built in parallel with `compose-stacks`. Section 9 is built only after `compose-stacks` has merged into
`batch/health` and `batch/health` has been merged into this line; if it has not, stop there and say so rather
than building a stack type here. This line merges into `batch/health` second. One migration,
`031_application_health.sql`; no change to `go.mod`; no tool, route or command kind is added, so the tool count
stays what the batch branch holds.

Rules the build must keep (CLAUDE.md): the Docker socket is reached from `internal/collect` only; `Service` is
the only door to the store and handlers and tools are parse, call, encode; SQL lives in `internal/hub/store`
only; creating a check needs `act` and writes an `action` event naming the actor, as it does today; an
application or a check in another organization is 404, never 403; an empty list is `[]`; a key is added, never
renamed or removed; tests are table-driven with `t.Run` and a database comes from `storetest.Open(t)`; lines
are at most 120 characters and comments sparing. Never two `go test` runs in one tree. `design.md` holds the
decisions these tasks lean on.

## 1. Model

- [x] 1.1 `internal/model/model.go`: `Container.Health` (`json:"health"`), the constants `HealthHealthy`,
      `HealthUnhealthy`, `HealthStarting` and `HealthNone`, and `NormalizeContainerHealth`, which answers one of
      the four or the empty string; `Container.ExitCode` (`*int`, `json:"exit_code"`); `Container.RestartPolicy`
      (`string`,
      `json:"restart_policy,omitempty"`), `ContainerExit` and `Container.Finished` (exited, `ExitCode` 0, policy
      empty, `no` or `on-failure`; owner, 2026-12-13, "By restart policy"); the event kinds
      `EventContainerUnhealthy` (`container_unhealthy`) and
      `EventContainerHealthy` (`container_healthy`); `Check.ApplicationID` (`json:"application_id"`). Verified
      in `internal/model/model_test.go` by a table over `NormalizeContainerHealth` (`healthy`, `unhealthy`,
      `starting` and `none` each answered as given, `HEALTHY`, an arbitrary string and empty answered empty) and
      by a container decoded from JSON with no `health` or `exit_code` key reading as the empty string and nil.
- [x] 1.2 `internal/model/projects.go`: `ApplicationHealth` with `healthy`, `degraded`, `down` and `unknown`;
      `Application.Health` and `DiscoveredApplication.Health` (`json:"health"`). Verified by a marshal test
      that both carry the key.

## 2. Migration and store

- [x] 2.1 `internal/hub/store/migrations/031_application_health.sql`, guarded throughout: `ALTER TABLE
      containers ADD COLUMN IF NOT EXISTS health TEXT NOT NULL DEFAULT ''` and `ADD COLUMN IF NOT EXISTS
      exit_code INTEGER` and `ADD COLUMN IF NOT EXISTS restart_policy TEXT`; `CREATE UNIQUE INDEX IF NOT EXISTS`
      on `applications(org_id, id)`; `ALTER TABLE checks ADD COLUMN IF NOT EXISTS application_id TEXT`; and,
      inside a `DO` block that first looks the constraint up in `pg_constraint`, `FOREIGN KEY (org_id,
      application_id) REFERENCES applications (org_id, id) ON DELETE SET NULL (application_id)`. Nothing else:
      no check constraint, no further index. Verified in `internal/hub/store` on `storetest.Open(t)`: the
      schema test passes; running the file's statements a second time changes nothing and fails nothing;
      deleting a bound application leaves the check with `application_id` NULL and `org_id` intact (the test
      fails on a plain `SET NULL`, which errors on the delete); an insert through a raw connection of a check
      row naming another organization's application is refused by the key; and `make check`'s step that serves
      the previous release on the migrated schema passes.
- [x] 2.2 `internal/hub/store/snapshots.go`: `containerColumns`, `insertContainers`, `ReplaceContainers` and
      `readContainers` carry `health`, `exit_code` and `restart_policy`. Verified in `snapshots_test.go` by a round
      trip of the
      four values and the empty string, of exit codes 0, 1 and NULL, and `ReplaceContainers` returning the
      previous healths.
- [x] 2.3 `internal/hub/store/checks.go`: `AddCheck` writes `application_id` (NULL for empty) and every check
      read scans it; `BoundCheckStates(ctx)` answers, for every enabled check with an `application_id`, the
      application id and whether its latest result failed — one query, a check with no result not down.
      Verified in `checks_test.go`: a bound check round-trips; `BoundCheckStates` over a fixture of an up, a
      down, a never-probed, a disabled and an unbound check answers the first three only, with one down; a
      second organization's handle sees none of them.
- [x] 2.4 `internal/hub/store`: `ContainersOnHosts(ctx, hostIDs)` answers the containers of several hosts in
      one query, keyed by host id; `AlertOpen(ctx, kind, hostID, subject)` answers whether an unresolved alert
      exists for the three — `compose-stacks` 4.2 plans the same function with the same signature, and the
      line that merges second keeps the one already on the batch branch. Verified in `snapshots_test.go`
      and `alerts_test.go`: two hosts' containers come
      back under their own ids and a third organization's host under none; `AlertOpen` is true after
      `OpenAlert`, false after `ResolveAlert`, false for another subject.

## 3. Collector and agent

- [x] 3.1 `internal/collect/docker.go`: `dockerInspect` reads `State.Health.Status` and `Stats` returns
      `(model.ContainerSample, string, error)`, the string through `NormalizeContainerHealth`, a successful
      inspect with no `Health` object reading `none`;
      `Exit(ctx, id)` (formerly `ExitCode`) reads `State.ExitCode` and `HostConfig.RestartPolicy.Name` for a
      container in state `exited` with a compose project label.
      The list response's `Status` text is not parsed. Verified in `internal/collect/docker_test.go` by rows in
      `TestDockerStats` against the `httptest` socket: an inspect with `State.Health.Status` `unhealthy`,
      `healthy` and `starting`; one with no `Health` object and one with `none`, both `none`; a failed inspect
      leaving the empty string; a list `Status` of `Up 3 hours (healthy)` with an inspect that carries no
      health still `none`; exactly one inspect request per call; and for `ExitCode`, an inspect answering
      `State.ExitCode` 0 and 1 read as such, a list `Status` of `Exited (0)` with an inspect answering 1 giving
      1, and a failed one an error.
- [x] 3.2 `internal/agent/agent.go`: `DockerCollector.Stats` takes the new signature and the interface gains
      `ExitCode`; `sampleContainers`
      returns the healths by container id beside the samples; `BuildReport` writes them onto
      `rep.Containers`, and sets `ExitCode` and `RestartPolicy` on each exited compose container through `Docker.Exit`
      (one inspect answers both), under the same bound of 4. The fakes in `internal/agent/agent_test.go`,
      `fleet_test.go` and
      `internal/e2e/e2e_test.go` follow. Verified in `internal/agent/agent_test.go` by a table through
      `BuildReport`: a running container whose `Stats` answers `unhealthy` is reported so; one whose `Stats`
      fails has an empty health and no sample; one whose `Stats` answers `none` is reported `none`; a stopped
      container has an empty health and `Stats` is never called for it; six running containers never have more
      than four `Stats` calls in flight; an exited compose container carries the exit code its inspect answered,
      one without a compose project label is never inspected, one whose inspect fails has a nil `ExitCode`, and
      running and exited inspects together never exceed four in flight.
- [x] 3.3 SSH mode needs no code beyond compiling against the new signature. Verified by a case in
      `internal/hub/sshmode/poll_test.go`: a report gathered through the `sshtest` server carries the health
      its fake Docker socket's inspect answered.

## 4. Ingest and alerting

- [x] 4.1 `internal/hub/ingest.go`, `diffContainers`: each reported health is normalised; before
      `ReplaceContainers`, a running container with an empty health and the same id as its stored row takes
      the stored health; after it, the table of `design.md` ("The health diff") decides the event, by name:
      `container_unhealthy` (warning, Subject the name, Message `<name> is unhealthy: <status>`),
      `container_healthy` (info). The `AlertOpen` read is made in exactly four cases and no other: a seen
      container reports `healthy` from `starting` or empty; a seen container reports `none` from anything but
      `none` (Message `<name> has no health check`); a container not seen under that name reports `healthy` or
      `none`; and a removed, stopped container raises `container_recovered`, where `container_healthy`
      (`<name> was removed`) is raised too when its alert is open. Verified
      in `internal/hub/ingest_test.go` on `storetest.Open(t)` by a table of report sequences asserting the
      events, the stored health after each and, through a store wrapper counting `AlertOpen`, how many reads each
      made: healthy to unhealthy; unhealthy to healthy; healthy, skipped
      (empty, same id), unhealthy raises on the third and stores `healthy` after the second; a first-seen
      unhealthy container raises nothing; starting raises nothing; starting to unhealthy raises; exited then
      running-and-unhealthy raises; unhealthy, exited, starting, healthy raises `container_healthy` at the end
      and nothing in between; starting to healthy with no alert open raises nothing and reads once; an image
      with no health check, always `none`, raises nothing and reads once at most, on its first report, and never
      again while it stays `none`; a skipped inspect (empty) between two `none` reports changes nothing and reads
      nothing; unhealthy, then the same name recreated under a new id reporting `none` with the alert open
      raises `container_healthy` saying it has no health check, and with no alert open raises nothing; a
      container that vanished while running and unhealthy, then unseen under a new id reporting `healthy`,
      raises `container_healthy`, and so does one reporting `none`, and with no alert open an unseen `healthy`
      raises nothing; a first-seen `healthy` container on a new host reads once and raises nothing; a recreated
      container (new id, empty health) does not inherit the old health; unhealthy, exited, removed raises
      `container_recovered` and `container_healthy`; a container that vanished while running raises neither; a
      report with `docker: false` raises neither; a report health of `bogus` is stored empty.
- [x] 4.2 `internal/hub/alert/alert.go`: `{EventContainerUnhealthy, EventContainerHealthy}` joins
      `eventPairs`. Verified by rows in the pairing table test in `internal/hub/alert`: the first
      `container_unhealthy` opens an alert and notifies a matching route once, a repeat is silent,
      `container_healthy` resolves it; and by an `internal/hub` test driving 4.1's exit-and-return sequence
      through a real notifier and asserting no alert is left open.

## 5. Checks bound to an application

- [x] 5.1 `internal/hub/reads.go`, `Service.AddCheck`: a non-empty `ApplicationID` is resolved through the
      organization-scoped handle first, `store.ErrNotFound` for one that is not the caller's; the `action`
      event is unchanged. `internal/hub/api/checks.go`: the body's optional `application`, an id, mapped onto
      it. Verified with `httptest` in `internal/hub/api`: `POST /api/checks` with `application` answers 201
      with `application_id` set; without it `application_id` is `""`; another organization's application id
      and one that does not exist both answer 404 and create nothing; a read-only token is 403;
      `GET /api/checks` carries `application_id` for both checks; deleting the application through its route
      leaves the check listed with `application_id` `""`.
- [x] 5.2 `internal/hub/mcp/checks.go`: `create_check` gains the optional `application`; `list_checks`
      carries `application_id`. `testdata/tool_inputs.json` gains `application` under `create_check`.
      Verified over the SDK's in-memory transport: `create_check` with `application` answers the check
      carrying it and equal to what the route answers; another organization's application is `not found`;
      `list_checks` carries the key; the input-schema test and the parity test pass.

## 6. Derivation

- [x] 6.1 `internal/hub/health.go`: `ApplicationHealth(containers, checks, offline)`, with `checks` one
      `CheckOutcome` (pending, passing, failing) per bound enabled check and a pending one counting for nothing
      (`BoundCheckState.Reported` carries it from the store); pure, the delta's
      table and nothing else. Verified in `internal/hub/health_test.go` by a table covering every row of the
      delta's table and every scenario: no containers and no checks is `unknown`; offline is `unknown` even
      with every container stopped; containers with none running is `down`; no containers and every check
      down is `down`; no containers and one of two checks down is `degraded`; one of three exited is
      `degraded`; all running and one `unhealthy` is `degraded`; all running and a check down is `degraded`;
      all running with empty health is `healthy`; `starting` counts as running and not unhealthy; an exited
      container whose health is `unhealthy` counts once, as not running; a container in state `exited` with
      `ExitCode` 0 beside a running service is `healthy`, and left out of the count whatever its health; one
      with `ExitCode` 1, and one with a nil `ExitCode`, beside a running service is `degraded`; a `dead` or
      `created` container with `ExitCode` 0 is not left out; an application whose only container exited 0 is
      `unknown`, and `down` when its only bound check is down; `none` counts like the empty string.
- [x] 6.2 `Service` fills `Health` wherever it returns an application — `ListApplications`,
      `ApplicationsOnHost`, `ResolveApplication`, `Application`, `AddApplication`, `UpdateApplication` — through
      one helper that takes the list, reads `ContainersOnHosts` for the hosts they name and `BoundCheckStates`
      once each, selects each application's containers by the compose project's trailing id, and treats the
      application as offline when it names at least one host and none is online. `DiscoveredApplications`
      fills each row's health from its own containers, no checks, offline when the host is. Verified in
      `internal/hub` on `storetest.Open(t)`: an application on two hosts with one container exited on one is
      `degraded`; with both hosts offline `unknown`; with a bound failing check and everything running
      `degraded`; with no containers reported and no checks `unknown`; a `health` set on the value passed to
      `UpdateApplication` is not what comes back; a discovered application with one unhealthy container is
      `degraded`; and, with a store wrapper counting queries, listing fifty applications makes the same number
      of reads as listing one.

## 7. Reads

- [x] 7.1 API: no handler changes shape beyond the keys `Service` now fills. Verified with `httptest` in
      `internal/hub/api` by a table over `GET /api/projects/{project}/environments/{env}/applications`,
      `…/applications/{app}`, `GET /api/applications`, `GET /api/hosts/{host}/discovered` and
      `GET /api/hosts/{host}/containers`: each carries `health` for a fixture with one unhealthy container
      (`degraded` on the application rows, `unhealthy` on the container row); a `PUT` carrying
      `"health":"healthy"` for a degraded application answers `degraded`; `TestOpenAPIDocument` passes with
      the schemas' new properties.
- [x] 7.2 MCP: verified over the in-memory transport that `list_applications`, `get_application`,
      `list_discovered_applications`, `get_host`'s `discovered_applications`, a read of
      `machinator://hosts/{host}` and `list_containers` carry the same values the routes answer for the same
      fixture.
- [x] 7.3 `internal/hub/aiops.go`: `IncidentSummary` gains `Applications []IncidentApplication` (`name`,
      `environment`, `health`), for a host only: its applications and its discovered applications, sorted by
      name, `[]` for a host with none, the key absent for a check. It reads the snapshot and makes no command.
      Verified in `internal/hub/aiops_test.go` and `internal/hub/api/aiops_test.go`: a host with one
      application and one discovered application answers both with their health; a host with neither answers
      `[]`; a check's summary has no `applications` key; the summary of a host that is not polling still
      carries `applications`; the `incident_summary` tool answers the same.

## 8. Dashboard

- [x] 8.1 `internal/hub/web`: the projects page shows each application's health beside its name; the host
      page shows it in its Applications table and its Discovered applications table, and a Health column in
      Containers (empty for a container whose health is not known, `none` shown as `none`). The four values and
      the four container values each get
      a class in `static/app.css`; no script is added. The projects page still reads in bulk. Verified in
      `internal/hub/web/projects_test.go` and `web_test.go`: a fixture with a degraded application shows
      `degraded` on `/projects` and on the host page; an unhealthy container shows `unhealthy` in its row; a
      viewer of another organization sees neither; the bulk-read test of the projects page still passes.
- [x] 8.2 Drive it in a browser, on a scratch database with a hub and an agent as CLAUDE.md describes, against
      a host running a real container whose health check can be made to fail (a `HEALTHCHECK` on a file that
      is then removed): the container row turns `unhealthy`, the events page shows `container_unhealthy`, the
      application or discovered application shows `degraded`; restoring the file shows `healthy` and
      `container_healthy`; a check bound to the application and pointed at a closed port shows the application
      `degraded` on `/projects`; a viewer sees the same pages and no new control. Verified by reporting what
      was seen on each page, not by the suites.
      Seen on batch/health, drives at 33da9c4 (2026-12-12) and 2cc6a32 (2026-12-13), scratch hub, throwaway
      PostgreSQL, the branch's own agent image: the `container_unhealthy` and `container_healthy` events and the
      health column; a check bound to an application turned it DOWN on `/projects`; an application with no containers
      and a bound check still running read UNKNOWN, then DOWN once the check failed; the viewer saw no forms or
      controls.

## 9. A stack's health — after `compose-stacks` is in the batch branch

- [x] 9.1 Merge `batch/health`, with `compose-stacks` in it, into this line (`git merge`, never a rebase), and
      resolve `internal/model`, `internal/hub/ingest.go`, `internal/hub/alert/alert.go` and `host.html` by
      keeping both sides. Verified by `make quick` and by the packages both lines touched passing with
      `-count=1`, one run at a time.
- [x] 9.2 `model.Stack` gains `Health` (`json:"health"`); `Service.Stacks` and `Service.Stack` fill it with
      `ApplicationHealth` over the stack's own containers, no checks, offline when the host is; the
      compose-sourced discovered application carries the same value its stack does. Verified in
      `internal/hub/stacks_test.go` and over `httptest` and the in-memory transport: a `running` stack with an
      unhealthy container is `running` and `degraded`; a `stopped` stack is `down`; a `partial` one
      `degraded`; a `stopped` stack whose containers all exited 0 is `unknown`; a stack on an offline host is
      `unknown`, whatever its state; `GET /api/hosts/{host}/stacks`, `…/stacks/{stack}`,
      `list_stacks`, `get_stack` and `get_host`'s `stacks` carry the key; the host page's Stacks table shows
      it, seen again in the browser of 8.2.

- [x] 9.3 `internal/hub` (`Stacks`, the stack-state derivation) and `internal/hub/ingest.go` (`diffStacks`): a
      container in state `exited` with `ExitCode` 0 and a restart policy of empty, `no` or `on-failure` is left out
      of a stack's `state`, by the same predicate `ApplicationHealth` uses (`model.Container.Finished`, which both
      call; an `always` or `unless-stopped` container that exited 0 is not left out, owner, 2026-12-13), so a stack
      whose only non-running
      containers exited 0 is `running` and one whose containers all did is `stopped`; `diffStacks` derives its
      states from the same function, so no `stack_degraded` is raised for the first and `stack_recovered` is
      not owed for it. The container stays in the stack's `containers` and `container_exited` is unchanged.
      Verified in `internal/hub/stacks_test.go` and `ingest_test.go` on `storetest.Open(t)`: a stack of two
      running containers and one exited 0 is `running`; one exited 1 is `partial`; a nil `ExitCode` is
      `partial`; all containers exited 0 is `stopped`; a `restarting` or `dead` container with `ExitCode` 0
      is not left out; a running stack whose service exits 0 raises `container_exited` and no `stack_degraded`;
      one whose service exits 1 raises both; a `partial` stack whose failing service is removed and whose
      remaining non-running container exited 0 raises `stack_recovered`; the predicate is the one function
      `ApplicationHealth` calls, shown by a table run against both; and the 4.1 and 4.2 tables of
      `compose-stacks` still pass.

- [x] 9.4 Owner decision 2026-12-13, "By restart policy": `collect.Docker.Exit` returns the exit code and
      `HostConfig.RestartPolicy.Name` from the one inspect; the agent sets `Container.RestartPolicy`;
      `containers.restart_policy` joins migration 031 in place; `carryHealth` carries the stored policy with the
      stored exit code; `Container.Finished` replaces every bare exit-0 test. Verified by tables over
      `Finished` (each policy by exit 0, 1 and nil), `ApplicationHealth` (exit 0 under `always` is `degraded`, under
      `no` finished), `Stacks` and ingest (an `unless-stopped` container exited 0 degrades its stack), the
      collector reading the policy from `testdata/docker_inspect_exited_0_always.json`, the store round trip of
      the column and the ingest carry.

## 10. The whole system

- [x] 10.1 `internal/e2e/e2e_test.go`: the suite's fake Docker answers a health for one container; a report
      turning it `unhealthy` raises `container_unhealthy`, `list_containers` over `/mcp` carries it, and a
      check created with `create_check` and `application` is listed with its `application_id`. Verified by
      `internal/e2e` passing inside `make check`, never beside another `go test`.

## 11. Record

- [x] 11.1 `README.md` says, where it describes checks and applications, that a check may be bound to an
      application and that an application has a health. Verified by reading the rendered sections.
- [x] 11.2 At archive, by hand, in the commit that ships the change: the `hub` spec's ingest requirement gains
      the health diff and its alert requirement the pair `container_unhealthy`/`container_healthy`; the `mcp`
      spec's `create_check` row gains `application`, its heading's count unchanged; the `api` spec's
      `POST /api/checks` row the body key; the `store` spec the two columns, the index and migration 031; the
      `agent` spec the report's `health`; the `dashboard` and `discovered-applications` specs the key.
      Verified by `grep -c` in each main spec for `container_unhealthy`, `container_healthy`,
      `application_id` and `health`, none at zero, and by
      `openspec validate --all --strict --no-interactive`.
      Done by hand in the `hub`, `mcp`, `api`, `store`, `agent`, `dashboard` and
      `discovered-applications` main specs.
- [x] 11.3 After archiving, read the merged `ai-operations` requirement "incident_summary assembles everything
      known about one host or check" against this change's MODIFIED block for lost detail. Verified by the
      diff of the two.

## 12. Ritual

      Compared the merged `ai-operations` requirement with the MODIFIED block (identical) and with the pre-change
      text (only additions: `applications` and two scenarios).
- [x] 12.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added: the recount
      is that `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go`, `TestListTools`, `http_test.go`,
      `internal/e2e` and the `mcp` spec's heading still agree on the number the batch branch held before this
      line merged.
      The full gate runs at the archive commit before the green light.
