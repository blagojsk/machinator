## Context

What the code has today, and what each decision below starts from:

- `internal/hub/api/table.go` registers 150 routes and `internal/hub/mcp/mcpserver.go` 72 tools. The proposal
  was drafted at 147 and 69, before the three snooze routes and tools shipped; the deltas now say 150 and 72.
- The `mcp` spec carries the snooze tools in a requirement of their own, "in addition to the tool table".
- `unit-and-container-lifecycle` is built first in this batch and adds six routes and six tools, merged into the
  `api` and `mcp` tables by hand when it is archived.
- Every `Service` method the 56 tools need exists, and each one that writes already writes its `action` event
  through `Service.action` or `emit`, except `ResolvedVariables`, which writes none. No tool has to write one.
- `toolErr` in `internal/hub/mcp/tools.go` turns an error it does not know into a protocol failure
  (`jsonrpc.CodeInternalError`), which a model cannot read.
- The OpenAPI document (`GET /api/openapi.json`) is generated from the route table and carries every operation's
  door as `x-scope`.

No migration, no command kind and no change to `go.mod`.

## Decisions

### The number in the table's heading counts what the code registers

The heading says 134: 72 today, the six lifecycle tools, and 56 here. The three snooze rows move into the table
and "Snooze tools" is modified to say so, keeping its behaviour and scenarios. This leans on the new requirement
"The tool count is stated in the tool table's own heading and recounted on every change": a recount of the
registered tools has to equal the number beside the rows, and it cannot while three tools live outside them.

Rejected: a heading of 131 "plus the three snooze tools". That is the stale breakdown the removed count
requirement had, one requirement over.

### Both MODIFIED tables are written against the spec as it stands after the lifecycle change

A MODIFIED requirement replaces its whole block (`openspec/config.yaml`, archive guidance: "a MODIFIED
requirement that lost detail is fixed by hand"). The batch builds `unit-and-container-lifecycle` first, so this
change's route table and tool table carry its twelve rows. Task 6.1 diffs each block against the merged spec
before archiving, which also catches a row some other change added in between.

Rejected: writing against today's 72 and re-basing later. The re-base would be an edit to two contract tables
made at the moment nobody is reading them.

### Parity is a test, not a habit

One table-driven test in `internal/hub/mcp` reads the routes from the OpenAPI document the API itself serves
(built with `api.New` over the test's `Service`), keeps the operations whose `x-scope` is `read` or `act`, and
looks each one up in a table that maps `METHOD path` to the tool that mirrors it or to the exception's reason.
It fails on a route in neither, on a tool name the catalogue does not register, on a mirrored tool whose scope
differs from its route's, and on a registered tool no route maps to. This is what makes the requirement "A route
added to the API SHALL arrive with its tool, or with its name added to the exceptions" true for the next change
(CLAUDE.md: `Service` is the only door, so the two catalogues can only differ by omission).

The tool's scope is not in the SDK's tool list, so the test reads it from one unexported table in the package,
tool name to scope, that the act tools' own refusal test (below) walks as well.

Rejected: exporting the route table from `internal/hub/api`. The document is already the table's public form and
is what a client reads. Rejected: a test in `internal/e2e` only, which runs once per gate rather than with the
package being changed; `internal/e2e` keeps its count assertion.

### export_events answers a bounded page

`GET /api/events/export` streams from the store with no lower bound by default. A tool answer is one document
held in the hub's memory and then in a model's context, so the tool takes `limit` (default 1000, at most 5000)
and answers `{format, count, truncated, next_cursor, body}`; the requirement in the delta carries the shape. The
handler stops `Service.ExportEvents` by returning a sentinel error from its callback once the page is full and
one more event has been seen, which is what sets `truncated`.

The continuation is a cursor and not a timestamp. The store reads `events` `ORDER BY at ASC, id ASC` with
`at >= since` (`OrgStore.EventsForExport`), so a `next_since` equal to the last event's `at` would be read
inclusively and return the same events again; with `limit` 1 and two events at one instant the second call would
answer the first event forever. `next_cursor` is the last event's `at` (RFC 3339, to the microsecond the store
keeps) and `id`, encoded as one opaque string, and the next page reads `(at, id) > (cursor at, cursor id)`, the
keyset bound that matches the existing order. `OrgStore.EventsForExport` and `Service.ExportEvents` therefore gain
that bound as a parameter, the zero value meaning none, so the route and the CLI (`internal/cli/events.go`) pass
what they pass today and answer what they answer today; only the tool sets it. A `cursor` wins over `since`.

Rejected: `next_since` with an exclusive bound, which skips events that share the last instant. Rejected: an
offset, which moves when events are written between two calls.

`body` is the route's own bytes for the page, so the jsonl and csv encoders move to one place both the route and
the tool call (`internal/hub`, beside `ExportEvents`) rather than being written twice.

Rejected: no cap, since one call could hold every retained event of an organization twice over. Rejected: a
bare `[Event]` array, which cannot say it was cut and cannot carry csv. This is the one tool whose answer is not
its route's, and the proposal now says so.

### get_database never reaches the reveal

The route's handler reads `connection_url` through `Service.DatabaseURL`, which writes an `action` event saying
the url was revealed. The tool resolves the database with `ResolveDatabase` and answers the row with
`connection_url` empty; it has no `reveal` input and never calls `DatabaseURL` (`mcp` spec, "no tool returns a
connection URL").

### resolved_variables is act and writes no event

The route is `act` because it reads secrets in clear before `hub.Redact`, so the tool carries `act`.
`Service.ResolvedVariables` (`internal/hub/variables.go`) writes no `action` event and the tool does not add one:
a tool that wrote what its route does not would be the inversion this change exists to remove. It is the one act
tool of the 56 whose verification asserts no event.

### Secrets go in and never come out

`create_channel`, `create_tunnel_credential`, `create_storage_target` and `create_cloud_credential` take a
secret as input, as `create_git_source` and `create_registry` already do, and answer the stored row without it:
`Channel.Redacted()` for a channel, and for the rest the model type that has no secret field. `resolved_variables`
answers `hub.Redact(...)`, as its route does. A test per tool asserts the secret's bytes are absent from the
answer (CLAUDE.md, "show the secret once, when it is created" — and these are never shown at all).

### A refusal a caller can act on is a tool error

Each family's 400-class refusals are added to `toolErr` as tool errors carrying `err.Error()`, by the sentinel
errors `writeServiceError` and `writeBadRequest` in `internal/hub/api/respond.go` already map to 400. An error
left to the default is a protocol failure and is logged; every new family has one refusal test so that none is
left there by accident.

### Where the code goes

One file per family in `internal/hub/mcp`, beside the family's existing tools (`projects.go`, `databases.go`,
`cloud.go`, `tunnels.go`, `runbooks.go`, `gitsources.go`, `registries.go`), and new files for the families that
have none (`checks.go`, `channels.go`, `statuspages.go`, `cleanup.go`, `tags.go`). `update_application` shares
`create_application`'s input type and its mapping to `model.Application`, so the two cannot drift.

## Risks

- 134 tool definitions cost every connecting model context before it calls anything. Descriptions for the new
  tools are one or two sentences; a family's shared facts (what a delete takes with it, what is redacted) are
  said once, in the tool that needs them.
- `project-access` adds three tools of its own. Whichever change is archived second restates the heading from
  the recount.
