No migration: every tool is thin over a `Service` method that exists, and `GET /api/organization` reads what
`get_organization` already reads. `design.md` records the decisions the tasks lean on.

Built after `unit-and-container-lifecycle` in this batch: the catalogue is 78 tools when this starts and 134 when
it ends. If the lifecycle change has not landed, stop and say so rather than building against 72.

Rules the build must keep (CLAUDE.md): a tool is parse, call, encode over `Service`, which stays the only door to
the store; an act tool checks `requireAct` before any call to `Service` and its `Service` method writes the
`action` event naming the actor (`resolved_variables` alone writes none); no tool runs a command on a host or
adds a command kind; a secret is never answered; a resource in another organization is `not found`; no change
to `go.mod`; tests are table-driven with `t.Run`, on `storetest.Open(t)`, over the SDK's in-memory transport.
Never two `go test` runs in one tree.

## 1. The one route

- [x] 1.1 `GET /api/organization`, door `read`, in `internal/hub/api/table.go` beside `GET /api/status`, its
      handler calling `Service.Organization` and encoding the `OrganizationView`. Verified with `httptest` in
      `internal/hub/api`: a self-hosted hub answers `plan_id` `free`, `host_limit` 0 and `subscription_status`
      `"none"`; a hosted fixture answers its plan's limit and `hosts_used`; no bearer is 401; two organizations
      each read their own; `TestRouteTableMatchesMux` and `TestOpenAPIDocument` pass with the row.

## 2. The gate that keeps the two catalogues mirrors

- [x] 2.1 The parity test of `design.md` in `internal/hub/mcp`: the OpenAPI document served by `api.New` over the
      test's `Service`, every operation whose `x-scope` is `read` or `act`, and a table from `METHOD path` to a
      tool name or an exception with its reason, the exceptions being exactly the rows of the delta's table. One
      unexported table in the package names every tool's scope, reached by the tests, which are
      `package mcpserver_test`, through an `export_test.go`. Verified by the test failing, each shown once,
      for: a route in neither column, a tool name that is not registered, a tool whose scope differs from its
      route's (`resolved_variables` is `act` because the route is), and a registered tool no route maps to. It is
      written first and fails for the 56 missing tools until section 3 is done.
- [x] 2.2 One table test over every act tool in that scope table, old and new: called with a read-only token and
      arguments naming things that do not exist, each answers `forbidden: token lacks act scope`. Verified by the
      test, and by it failing once with `requireAct` removed from one handler.

## 3. The 56 tools

Each task is done when its tools are registered in `NewServer`, described in one or two sentences, and tested
over the in-memory transport for: the happy path decoded from structured content and equal to what the route
answers for the same fixture; `not found` for another organization's resource; one refusal the family's route
answers 400 to, arriving as a tool error and not a protocol failure; and, for each act tool except
`resolved_variables`, exactly one new `action` event whose actor is the token's name. `resolved_variables` is `act`
because its route is, but `Service.ResolvedVariables` (`internal/hub/variables.go`) writes no event, so its test
asserts the event log is unchanged by the call. An empty list is `[]`, never `null`.

- [x] 3.1 Hosts and events: `list_releases`, `mount_metrics` (the bare array, the tier in the text content, as
      `get_metrics` does), `get_proxy`, `export_events`. `export_events` follows the delta's own requirement:
      `limit` default 1000 and at most 5000, `{format, count, truncated, next_cursor, body}`, a `cursor` input that
      wins over `since`, and the jsonl and csv encoding shared with the route rather than written twice.
      `Service.ExportEvents` and `OrgStore.EventsForExport` gain the keyset bound `(at, id) > (cursor at, cursor
      id)` as a parameter, zero meaning none, so the route and `internal/cli/events.go` are unchanged in what they
      answer. Verified as above, plus for `export_events`: 1500 seeded events answer 1000 with `truncated` true,
      and a second call from `next_cursor` answers the remaining 500; `limit` 1 over three events sharing one
      instant answers three pages of one event each, then `truncated` false with an empty `next_cursor` (the test
      fails on a bare-timestamp cursor, which answers the first event again); a `cursor` with a `since` earlier
      than it starts after the cursor; a `cursor` the tool did not issue is refused with `cursor is not valid`;
      the route and the CLI export still answer every event from `since`, with the store test run once with the
      zero bound; `limit` 5001 and `format` `xml` are refused with the delta's two sentences; the csv `body` of an
      empty window is the header row; `body` for a fixture equals the bytes the route writes for it.
- [x] 3.2 Checks, channels, alert routes: `create_check`, `delete_check`, `create_channel`, `delete_channel`,
      `list_routes`, `create_route`, `delete_route`. Verified as above, plus: `create_channel` with a webhook url
      in `config` answers the channel redacted and the url's bytes are nowhere in the result; `delete_channel`
      removes its routes.
- [x] 3.3 Status pages and cleanup schedules: `create_status_page`, `update_status_page`, `delete_status_page`,
      `create_cleanup_schedule`, `delete_cleanup_schedule`. Verified as above, plus: `update_status_page`
      replaces the page whole (a check left out is gone), and a cleanup `kinds` value outside the four is refused.
- [x] 3.4 Projects, environments, applications: `get_project`, `update_project`, `delete_project`,
      `list_environments`, `get_environment`, `create_environment`, `update_environment`, `delete_environment`,
      `get_application`, `update_application`, `delete_application`. `update_application` shares
      `create_application`'s input type and mapping. Verified as above, plus: `update_application` replaces the
      application whole; `delete_project` takes its environments, applications, tags and variables with it.
- [x] 3.5 Variables and tags: `delete_variable`, `import_variables`, `resolved_variables`, `list_tags`,
      `set_tag`, `remove_tag`. Verified as above, plus: `resolved_variables` and `import_variables` with `secret`
      true answer `<secret>` for every secret and the value's bytes are nowhere in the result;
      `resolved_variables` refuses a read-only token and writes no `action` event (the log holds the same events
      before and after the call); `set_tag` twice answers the same both times; `remove_tag`
      of a tag that is not there is `not found`.
- [x] 3.6 Alert rules, git sources, registries, tunnel credentials: `get_alert_rule`, `get_git_source`,
      `delete_git_source`, `delete_registry`, `create_tunnel_credential`, `delete_tunnel_credential`. Verified as
      above, plus: `get_git_source` answers the public key and no private material; each delete is refused with
      the route's own sentence while an application or a host still uses the thing; the tunnel credential's
      `token` is nowhere in the result.
- [x] 3.7 Databases, schedules, storage targets: `get_database`, `delete_database`, `get_backup_schedule`,
      `set_backup_schedule`, `delete_backup_schedule`, `list_storage_targets`, `create_storage_target`,
      `delete_storage_target`. `get_database` goes through `ResolveDatabase` and never `DatabaseURL`. Verified as
      above, plus: `get_database` answers `connection_url` empty, writes no event, and its input schema has no
      `reveal`; `create_storage_target`'s secret access key is nowhere in the result; `delete_storage_target` is
      refused while a backup or a schedule names it; `set_backup_schedule` twice leaves one schedule.
- [x] 3.8 Cloud: `list_cloud_credentials`, `create_cloud_credential`, `delete_cloud_credential`,
      `cloud_credential_options`, `get_cloud_server`, against the package's fake provider. Verified as above,
      plus: the credential's `token` is nowhere in any result, and `cloud_credential_options` answers
      `{regions, sizes, images}` each `[]` when the provider offers none.
- [x] 3.9 Runbooks: `get_runbook`, `update_runbook`, `delete_runbook`, `list_runbook_runs`. Verified as above,
      plus: `update_runbook` and `delete_runbook` are refused with `store.ErrRunbookInFlight`'s sentence while a
      run is outstanding; `list_runbook_runs` honours `runbook` and `limit` and is newest first.
- [x] 3.10 `toolErr` maps every 400-class sentinel the new families return to a tool error carrying its text.
      Verified by the refusal case of each task above asserting `IsError` with the sentence, and by a search of
      the test log for `mcpserver: tool call failed` finding none from those cases.

## 4. Count and prose

- [x] 4.1 The tool count is 134 everywhere it is asserted: the `want` list of `TestListTools`,
      `internal/hub/mcp/http_test.go`, `internal/e2e/e2e_test.go` (comment and assertion), and `README.md`'s
      sentence, which stops listing every `act` tool by name and points at the `mcp` spec's table instead.
      Verified by those tests passing at 134 and `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go`
      agreeing.
- [x] 4.2 The `instructions` constant says in one sentence that every API route a token may call has a tool, and
      keeps what it says about scope, events and asynchronous answers. Verified by an in-memory test reading the
      initialize result's instructions for that sentence.
- [x] 4.3 `internal/e2e`: an `act` token creates a check with `create_check` and deletes it with `delete_check`
      over `/mcp` against the suite's hub, and `GET /api/organization` answers the same body `get_organization`
      does. Verified by `internal/e2e` passing inside `make check`.

## 5. Record

- [x] 5.1 The `api` and `mcp` deltas agree with what was built: every tool's input in the delta's table is the
      input schema `ListTools` reports. Verified by a test that walks the registered tools' input schemas against
      a table of expected property names per tool, and by `openspec validate --all --strict --no-interactive`.

## 6. Archive

- [x] 6.1 Before archiving, diff each MODIFIED block against the merged spec it replaces: the route table in
      `openspec/specs/api/spec.md` and the tool table in `openspec/specs/mcp/spec.md` must differ from this
      change's blocks only by the rows this change adds (one route; 56 tools and the three snooze rows) and the
      heading's number. A row another change merged in the meantime is copied into the block first, and the
      heading restated from the recount. Verified by the two diffs, pasted into the pull request.
- [x] 6.2 After archiving, by hand: the `product` spec's sentence about MCP parity and its exceptions is read
      against the exception table; the merged "Snooze tools" and tool table requirements are read once for lost
      detail; "No tool and no API route manages a person's second factor" still reads true with its reference to
      the count. Verified by reading each and by `openspec validate --all --strict --no-interactive`.

## 7. Ritual

- [x] 7.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. The tool-count recount: 56 tools
      were added, so the count is 134 in the `mcp` spec's heading, `TestListTools`, `http_test.go` and
      `internal/e2e`, and the parity test of 2.1 passes with no route unaccounted for.
