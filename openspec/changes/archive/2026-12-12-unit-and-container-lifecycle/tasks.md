No migration: a command is never stored, and `024_runbooks.sql` checks only that `steps` is a JSON array, so the
six kinds and the six step kinds live in Go alone. No `design.md`: every verb is `restart_unit`'s path with another
word in it, and the proposal and the spec carry the reasons.

Rules the build must keep (CLAUDE.md): the constants in `model.CommandKind` are the whole vocabulary; a name is
refused by `model.ValidName`, never sanitised, and reaches `exec.Command` as its own argument; `systemctl` and the
Docker socket are reached from `internal/collect` only; `Service` is the only door to the store and handlers and
tools are thin; no change to `go.mod`; tests are table-driven with `t.Run` and a database comes from
`storetest.Open(t)`. Never two `go test` runs in one tree.

## 1. Model

- [x] 1.1 `internal/model/model.go`: the constants `StartUnit`, `StopUnit`, `EnableUnit`, `DisableUnit`,
      `StartContainer` and `StopContainer` (`start_unit` … `stop_container`), each in `AllCommandKinds`; none of
      them `Streams()`. Verified by `TestAllCommandKindsIsComplete` (it parses the file and fails on a constant
      left out of the list) and by six new rows in the `Valid` table of `internal/model/model_test.go`.
- [x] 1.2 `internal/model/runbooks.go`: step kinds `StepStartUnit`, `StepStopUnit`, `StepEnableUnit`,
      `StepDisableUnit`, `StepStartContainer` and `StepStopContainer`, in `RunbookStepKinds` in the order the
      `ai-operations` delta spells them; `Validate` requires a host and a unit, or a host and a container, through
      the existing `requireHost` and `requireName`; `Describe` renders `<kind> <target> on <host>`. Verified by
      rows in the table of `internal/model/runbooks_test.go`: each kind valid with its targets, refused without a
      host, refused without its name, refused for a name `ValidName` rejects (`--force`), and the unknown-kind
      refusal listing all thirteen kinds.

## 2. Collectors

- [x] 2.1 `internal/collect/systemd.go`: `Start`, `Stop`, `Enable` and `Disable`, each `ValidName` first, then
      `s.run.Run(ctx, "systemctl", "<verb>", unit)` with the verb a constant in this file, returning the combined
      output whether or not it worked, as `Restart` does. One unexported helper carries the four; `Restart` may
      move onto it. Verified in `internal/collect/systemd_test.go` by a table over the four verbs with
      `fakeRunner`: the exact argv (`systemctl stop nginx.service`), the output returned on success, the output
      and an error on failure, and for an invalid name `model.ErrInvalidName` with the runner never called.
- [x] 2.2 `internal/collect/docker.go`: `Start` (`POST /containers/<name>/start`) and `Stop`
      (`POST /containers/<name>/stop?t=10`). 204 answers `started <name>` / `stopped <name>`; 304 answers
      `<name> is already running` / `<name> is already stopped` with a nil error; any other status is an error
      carrying Docker's body. `statusError` treats 304 as a failure today, so the 304 branch is checked before it
      and `statusError` itself is left as it is for every other caller. Verified in
      `internal/collect/docker_test.go` by a table over both verbs against an `httptest` socket: method, path and
      query asserted, then 204, 304, 404 and 500, and an invalid name refused before any request is made.

- [x] 2.3 `internal/collect`: `Systemd` refuses `Stop` and `Disable` of its own unit and `Docker` refuses `Stop` of
      its own container, returning `ErrOwnUnit` (`refused: the agent's own unit`) and `ErrOwnContainer`
      (`refused: the agent's own container`) before `systemctl` runs or a request is made. Each takes the path it
      reads as an injected field, empty meaning no check: `/proc/self/cgroup` (cgroup v2 line
      `0::/system.slice/<unit>`; the requested unit matches with or without `.service`) and
      `/proc/self/mountinfo` (the `/docker/containers/<64 hex>/` path of `/etc/hostname` or `/etc/hosts`; the
      requested name or id prefix is resolved to a full id by `GET /containers/<x>/json`, and only when the file
      names an own container). `internal/agent`'s wiring sets both paths; `internal/hub/sshmode` sets neither, so
      SSH mode never refuses on the hub's own cgroup. `Start`, `Enable` and the other unit and container methods
      are not checked. Verified in `internal/collect/systemd_test.go` and `docker_test.go`, table-driven over
      fixture files under `testdata/` (a cgroup file naming `machinator-agent.service`, one naming another unit,
      one for a container scope and an empty one; a mountinfo naming a 64-hex container, one for a host process
      and an empty one): the own unit refused for `stop` and `disable` with `fakeRunner` never called, with and
      without `.service`; `start` and `enable` of it not refused; another unit not refused; the own container
      refused by full id, by 12-character prefix and by name (an `httptest` inspect answering its id) with no stop
      request made; another container not refused; a missing or empty path not refused. The tests fail without the
      check, which runs `systemctl stop` or posts the stop.
- [x] 2.4 The refusal arrives as the result the spec names. Verified in `internal/agent/agent_test.go`, through
      `Execute` with fixture paths: `stop_unit` and `disable_unit` of the own unit answer `ok` false with `error`
      `refused: the agent's own unit` and `stop_container` of the own container `refused: the agent's own
      container`; and in `internal/hub` that the failed `action` event for such a result names the actor. A case
      beside "a restart travels the same queue" in `internal/hub/sshmode/poll_test.go` stops a unit named like the
      hub's own through the `sshtest` server and is not refused.

## 3. Agent

- [x] 3.1 `internal/agent/agent.go`: `SystemdCollector` gains `Start`, `Stop`, `Enable`, `Disable` and
      `DockerCollector` gains `Start`, `Stop`; `Execute` gains six cases shaped as `RestartUnit` and
      `RestartContainer` are (`systemd not available` / `docker not available` when the collector is nil); they
      keep the ordinary `commandTimeout`, so `timeoutFor` does not change. The unit allowlist is not consulted,
      as it is not for a restart. Verified in `internal/agent/agent_test.go` by a table over the six kinds through
      `Execute` with the package's fakes: the fake saw exactly the target, a collector error becomes `ok` false
      with its output kept, a nil collector answers the two sentences above, and an invalid target answers
      `invalid target` with nothing called.
- [x] 3.2 `internal/agent/fleet_test.go`: the six kinds join `monitorOnlyKinds` as `false`, and the
      "was refused but something ran" check counts the fakes' new start, stop, enable and disable calls too, so a
      monitor-only agent that ran one would fail it. Verified by `TestMonitorOnlyRefusesEveryKindButLogs`, which
      fails on a kind missing from the table, and by showing it fail once with a kind marked `true`.
- [x] 3.3 SSH mode needs no code: `systemdCollector` and `dockerCollector` in `internal/hub/sshmode/remote.go`
      embed the collectors and inherit the methods. Verified by a new case beside "a restart travels the same
      queue" in `internal/hub/sshmode/poll_test.go`: `Service.StopUnit` against the `sshtest` server runs
      `systemctl stop nginx.service` and answers `ok`.

## 4. Service

- [x] 4.1 `internal/hub/commands.go`: `StartUnit`, `StopUnit`, `EnableUnit`, `DisableUnit`, `StartContainer` and
      `StopContainer`, each `(ctx, p, host, name)`, over the helper `restart` generalised to take the kind. The
      `action` event is written once a result has come back, Subject the unit or container, Message
      `<verb> of <target> requested by <actor>: ok` or `…: failed: <error>` with the verb `start`, `stop`,
      `enable` or `disable` (`restart` keeps its sentence). A command the hub delivered and that got no answer
      before the timeout (`ErrCommandTimeout`) also writes one, `<verb> of <target> requested by <actor>: no answer
      within <timeout>`, and the caller still receives `ErrCommandTimeout`; one never delivered
      (`ErrHostUnreachable`) writes none. The helper is shared, so `restart_unit` and `restart_container` change
      the same way, as the `hub` delta says. No scope check is added here: the doors check it, and a runbook run
      carries out its steps as the person who approved it. Verified in `internal/hub` on `storetest.Open(t)`, in
      the style of `broker_test.go`, by a table over the six and the two restarts: the queued command's kind and
      target, one `action` event with the actor, Subject and message asserted for `ok` and for a failed result,
      one event with the `no answer within` message when the fake agent never answers inside a shortened command
      timeout (the test fails on the old rule, which wrote none), no event when the host is not polling
      (`ErrHostUnreachable`), and an invalid name refused with `model.ErrInvalidName` before anything is queued.
- [x] 4.2 `internal/hub/runbooks.go`: `runStep` gains the six cases, each resolving the host and calling the
      method of 4.1; `stepTimeout` keeps the command timeout for them. Verified in
      `internal/hub/runbooks_test.go`: a run of `stop_unit` then `disable_unit` executes both in order against a
      fake agent and records two step results, and a failed `stop_unit` stops the run before `disable_unit`.
- [x] 4.3 State events stay ingest's: none of the six methods writes `unit_failed`, `container_exited` or a
      recovery. Verified by an `internal/hub` test: `StopContainer` answers `ok` and the event log holds the
      `action` event alone; a report showing the container stopped then raises `container_exited`, and one
      showing it running again raises `container_recovered`.

## 5. API

- [x] 5.1 `internal/hub/api/actions.go` and `table.go`: the six routes of the spec's table, door `act`, each
      beside its restart neighbour, with a summary and path parameters so the OpenAPI document describes them.
      Handlers are parse, call, encode. Verified with `httptest` in `internal/hub/api` by a table over the six:
      200 with `ok` true; 200 with `ok` false and `error` set when the host's tool failed; 403
      `forbidden: act scope required` for a read-only token, against a host that does not exist as well; 404 for
      a host in another organization; 400 for an invalid name; 503 for a host that is not reporting; 504 when no
      result arrives inside a shortened command timeout. `TestRouteTableMatchesMux` and `TestOpenAPIDocument`
      pass with the new rows.

## 6. MCP

- [x] 6.1 `internal/hub/mcp/tools.go` and `mcpserver.go`: the tools `start_unit`, `stop_unit`, `enable_unit`,
      `disable_unit` (`host`, `unit`) and `start_container`, `stop_container` (`host`, `container`), each
      `requireAct` first, then `ResolveHost`, then the method of 4.1. `stop_unit`'s description says an enabled
      unit comes back at the next boot and names `disable_unit`; `disable_unit`'s says a running unit keeps
      running and names `stop_unit`; `enable_unit`'s says it does not start the unit now. The `instructions`
      constant names the six beside `restart_unit`. Verified over the SDK's in-memory transport in
      `internal/hub/mcp` by a table over the six, in the shape of `TestRestartUnit`: `ok` with the fake agent's
      output, `forbidden: token lacks act scope` for a read-only token naming a host that does not exist,
      `not found` for a host in another organization, `host unreachable: not reporting`, and a test that reads
      the three descriptions through `ListTools` for the sentences above.
- [x] 6.2 The tool count goes from 72 to 78 everywhere it is asserted: the `want` list of `TestListTools`,
      `internal/hub/mcp/http_test.go` (`len(tools) != 72`), `internal/e2e/e2e_test.go` (the comment and the
      assertion in step 8) and `README.md` ("seventy-two tools", and the six names in its list of `act` tools).
      Verified by those tests passing at 78 and failing at 72 (shown once).

## 7. The whole system

- [x] 7.1 `internal/e2e/e2e_test.go`: beside the existing `restart_unit` calls, an `act` token calls `stop_unit`
      over MCP against the suite's real agent and the event log then holds the `action` event naming the token;
      the runbook the suite creates gains a `stop_unit` step. Verified by `internal/e2e` passing, run inside
      `make check` and never beside another `go test`.

## 8. Record

- [x] 8.1 The README names the lifecycle verbs where it names `restart_unit` for SSH mode and the agent image
      ("units and restarts"). Verified by reading the rendered sections.
- [x] 8.2 At archive, by hand, in the commit that ships the change: the `api` spec's route table gains the six
      rows beside the restart rows; the `mcp` spec's tool table gains the six rows and its count requirement
      reads 78 with the lifecycle tools in its breakdown; the `product` spec and any other spec that lists the
      command kinds or the `act` tools is read once for the new names. `mcp-parity` is written against this
      merged state and replaces both tables whole, so the six rows are checked present in its two MODIFIED
      blocks before it is archived. Verified by `grep -c` over the four main specs, one name at a time, each at
      the count given and none at zero: in `openspec/specs/api/spec.md` the paths `units/{unit}/start`,
      `units/{unit}/stop`, `units/{unit}/enable`, `units/{unit}/disable`, `containers/{container}/start` and
      `containers/{container}/stop` count 1 each (`restart` paths do not match them); in
      `openspec/specs/mcp/spec.md`, with the backticks so that `restart_unit` does not match, `` `start_unit` ``,
      `` `stop_unit` ``, `` `enable_unit` ``, `` `disable_unit` ``, `` `start_container` `` and
      `` `stop_container` `` count 1 each; in `openspec/specs/agent/spec.md` the same six names count 1, 3, 1, 2,
      2 and 2, and in `openspec/specs/ai-operations/spec.md` 2, 4, 2, 4, 2 and 2, each equal to its count in this
      change's delta of that spec; and by `openspec validate --all --strict --no-interactive`.

## 9. Ritual

- [x] 9.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. The tool-count recount: six tools
      were added, so the count is 78 in `TestListTools`, `http_test.go`, `internal/e2e` and the `mcp` spec, and
      `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agrees.
