No migration: a progress token, a subscription and a work notice live in memory and nothing is stored. No tool is
added, so the tool count does not move. `design.md` records the decisions the tasks lean on, including two the
owner may want to reverse: the 10-minute window and `start_runbook` answering a run that waits for a person at
once.

Built last in this batch, after `unit-and-container-lifecycle` and `mcp-parity`.

Rules the build must keep (CLAUDE.md): resources and tools read through `Service`, the only door to the store,
as the request's own principal; a resource in another organization is not found; nothing here acts, so nothing
needs `act` and no `action` event is written; no change to `go.mod`; the clock is a parameter; tests are
table-driven with `t.Run`, on `storetest.Open(t)`, over the SDK's in-memory transport, and over `httptest` where
the streamable handler is what is under test. Never two `go test` runs in one tree.

## 1. Settle before building

- [x] 1.1 Read the SDK at the version in `go.mod` (v1.8.0) for the names the delta uses:
      `ServerSession.NotifyProgress`, `CallToolParams.GetProgressToken` (and how a typed tool handler reaches it
      through `*mcp.CallToolRequest`), `Server.AddResource`, `Server.AddResourceTemplate`,
      `ServerOptions.SubscribeHandler` and `UnsubscribeHandler`, `Server.ResourceUpdated`,
      `mcp.ResourceNotFoundError`, `ServerSession.Wait`. Verified by one throwaway in-memory test, kept if it
      earns its place, in which a server sends a progress notification and a resource update and a client
      receives both.
- [x] 1.2 Drive, over `httptest` and `mcp.NewStreamableHTTPHandler`, the three things `design.md` reads from the
      SDK's source rather than from a test: `getServer` is called on every request; a subscription made by a
      client speaking the 2026-07-28 protocol reaches `SubscribeHandler` and `Server.ResourceUpdated` as one made
      by an older client does; and what `ResourceUpdated` does for a subscribed session with no stream open
      (dropped, or held in memory). Verified by those tests. If the third answer is "held without bound", stop
      and put the finding to the owner with the options in `design.md` (an idle-session timeout among them)
      before section 4 is built.

## 2. The work notice

- [x] 2.1 `internal/hub/subscribe.go`: `Update.Work *WorkNotice` with `Kind`, `ID`, `State`, `Done`, and the six
      kinds as constants. `internal/hub/web/stream.go` ignores it (no frame). Verified by a table test in
      `internal/hub` that publishes each kind to two organizations' subscribers and finds it in one, and by a
      `web` test that a work notice writes nothing to `/ui/stream`.
- [x] 2.2 The hub publishes a work notice at every place the `hub` delta names, after the store write and after
      `Emit` where there is an outcome event: deployment claimed and finished; backup finished; a restore that
      is not a verification finished; database leaving `creating`; cloud server leaving `creating`; runbook run
      claimed, step recorded and ended. Verified on `storetest.Open(t)` by a table in `internal/hub`,
      one row per place, each driving the real path with a fake agent or the fake cloud provider and asserting
      the notice's kind, id, state and `Done`, that a verification publishes none, and that no row of the
      `events` table was written for a claim or a recorded step.

## 3. Progress

- [x] 3.1 One helper in `internal/hub/mcp` that the seven handlers share: given the request, the rows the call
      queued and how to re-read them, it returns at once when the request carries no progress token; otherwise
      it reports each state change through `NotifyProgress` and returns the rows as they stand when all are
      terminal, the context is cancelled or 10 minutes pass. The subscription to the broker is opened before the
      `Service` call that queues the work and released on every return path; the clock and the 15-second re-read
      interval are parameters. Verified by table tests with an injected clock and a fake source of notices:
      no token sends nothing and returns immediately; each notice for an own row sends one notification with the
      token, a `progress` one higher than the last and the delta's `total`; a notice for another row or another
      kind sends nothing; a dropped notice is found by the re-read and reported once; no change, no
      notification; the window's end returns the rows as they stand; and the broker has no subscriber left
      after each case.
- [x] 3.2 `deploy_application` and `rollback_application` use it. Verified in-memory with a fake agent: without
      a token the answer is the queued rows and no notification arrives; with one, a deploy to two hosts sends
      four notifications (`total` 4) whose messages name each deployment and its state, and the answer is both
      rows in a terminal state; a failed deploy's last message says `failed`.
- [x] 3.3 `create_database`, `backup_database` and `restore_backup` use it; `verify_backup` does not. Verified
      in-memory: each sends one notification at its outcome; `restore_backup`'s says `succeeded` or `failed` and
      its answer is the backup unchanged; `verify_backup` with a token sends none; and no notification or answer
      of `create_database` contains the connection url's bytes.
- [x] 3.4 `provision_server` uses it, against the fake provider. Verified in-memory: one notification when the
      server leaves `creating`, the answer the server as it then stands.
- [x] 3.5 `start_runbook` uses it only for a run of a runbook for which `NeedsApproval()` is false, deciding on the
      runbook and never on the run's status, which is `pending_approval` for every run at insertion. Verified
      in-memory: a runbook whose steps need approval answers `pending_approval` at once with a token and sends
      nothing; a three-step runbook that needs none sends five notifications (`total` 5: running, three steps, the
      end); one that fails at its second step sends its last notification below `total` with a message naming the
      step. The second case fails if the handler tests the status, which would answer every run at once.
- [x] 3.6 A token binds to the call and to nothing else. Verified by an `httptest` test over the streamable
      handler: the client cancels mid-deploy, the handler returns, the broker has no subscriber left, and the
      deployment still reaches `succeeded` and is read with `get_deployment`; and by a search of the package for
      any store of a progress token outside the helper's own stack finding none.
- [x] 3.7 The descriptions of the seven tools and the `instructions` constant keep saying that the outcome is
      read afterwards, and add one sentence: a call that carries a progress token is told as the work moves and
      answers when it ends or after 10 minutes. Verified by an in-memory test reading `ListTools` and the
      initialize result.

## 4. Resources

- [x] 4.1 `machinator://fleet` and `machinator://events` with `AddResource`, `machinator://hosts/{host}` with
      `AddResourceTemplate`, each `application/json`, each handler checking the `read` scope before any call to
      `Service` (`forbidden: token lacks read scope`, spelled once) and then calling the method the matching tool
      calls: `fleet_overview`'s, `get_host`'s, and `list_events`' with its own defaults. Verified in-memory by a
      table: each resource's text equals the JSON of the matching tool's structured content for the same
      fixture; `ListResources` names two and `ListResourceTemplates` one; a token with no scope is refused with
      the sentence on all three; a host in another organization and a host that never existed answer the same
      resource-not-found error; an unknown `machinator://` URI answers it too; a host read by id and by name
      answers the same document; an organization with no events answers `[]`.
- [x] 4.2 The registry of `design.md`, held by `Handler` and passed to each server it builds: entries enter on a
      session's first accepted subscription and leave on its last unsubscribe or when `ServerSession.Wait`
      returns; one fan-out goroutine per organization with entries, stopped with the last. `SubscribeHandler`
      checks the `read` scope, accepts only the three URI shapes, resolves `{host}` through `Service`, and
      refuses the 33rd subscription of a session with `too many subscriptions: at most 32 per session`. Verified
      with `-race` by tests on the registry with fake sessions and by an `httptest` test: a thousand tool-call
      requests leave the registry empty; a subscribe adds one entry and its unsubscribe removes it; a session
      that ends without unsubscribing is removed; the per-organization goroutine and its broker subscription are
      gone when the last entry leaves; concurrent subscribe, unsubscribe and fan-out do not race.
- [x] 4.3 Fan-out and coalescing: an event or a sample notice naming a host updates that host's subscribed URIs
      and `machinator://fleet`; any event updates `machinator://events`; a work notice and a stream chunk update
      nothing. At most one notification per session and URI in any 5 seconds, a change inside the interval sent
      when it ends, on an injected clock. Verified in-memory with a client `ResourceUpdatedHandler`: an event on
      a subscribed host notifies the host URI and the fleet URI, each naming only the URI; a host subscribed by
      name and by id is notified under both; five changes inside 5 seconds are two notifications; after an
      unsubscribe none arrives; a subscriber in a second organization receives nothing for the first's host; a
      full broker buffer loses a push and the next change still notifies.
- [x] 4.4 `NewServer` keeps working for the existing in-memory tests. Verified by every existing test in
      `internal/hub/mcp` passing unchanged, the tool count included.

## 5. No prompt

- [x] 5.1 No prompt is registered and the prompts capability is not advertised, while the resources capability
      is, with `subscribe` true. Verified by an in-memory and an `httptest` test reading the initialize result's
      capabilities, and by `ListPrompts` answering none or the protocol's method-not-found.

## 6. The whole system

- [x] 6.1 `internal/e2e`: against the suite's hub and real agent over `/mcp`, a client reads `machinator://fleet`
      and gets the document `fleet_overview` answers, subscribes to the suite's host, and is notified after the
      agent's next report; a deploy called with a progress token against the suite's application receives at
      least a `running` and a terminal notification. Verified by `internal/e2e` passing inside `make check`, with
      the tool count assertion unchanged.

## 7. Record

- [x] 7.1 `README.md` says in its MCP section that the endpoint serves three resources a client can subscribe to
      and reports progress on request, and the `mcp` and `hub` deltas agree with what was built, limits
      included (10 minutes, 15 seconds, 5 seconds, 32). Verified by a test that reads those four numbers from
      the package's constants (through an `export_test.go`, the tests being `package mcpserver_test`) against
      the values in this list, and by
      `openspec validate --all --strict --no-interactive`.
- [x] 7.2 Archive in the commit that ships the change and read the merged requirements once: the two MODIFIED
      `mcp` requirements (deploy and rollback; databases and backups) and the `hub` broker requirement, for
      detail lost against what another change merged in between. Verified by reading each and by
      `make specs-check`.

## 8. Ritual

- [x] 8.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added: the recount is
      the existing count tests passing at the number `mcp-parity` left.
