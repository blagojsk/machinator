## Status

Built and archived with its code on `batch/mcp-and-control` (#168), 2026-12-12.

## Why

**What.** Two things the Model Context Protocol has and machinator's endpoint does not use: progress
notifications for the tools that answer before the work is done, and resources — read-only documents a client
can fetch by URI and subscribe to, rather than polling a tool. `machinator://fleet` is the fleet overview,
`machinator://hosts/{host}` one host's current state, `machinator://events` the recent events.

**Why this shape.** Seven tools answer with a queued row and leave the outcome to a later read:
`deploy_application`, `rollback_application`, `create_database`, `backup_database`, `restore_backup`,
`provision_server` and `start_runbook`. A model that wants to know how one went has no choice today but to
call the matching read tool in a loop, which is the polling the `mcp` spec's own instructions tell it not to
do. A progress token is the protocol's answer: the client asks to be told, and the hub tells it, from the two
things the hub already has — the tickers that drain the queued rows, and `Emit`, the one sink every state
change goes through. Resources are the same argument for reading: a fleet overview a client can subscribe to
is one document that changes, not a tool call repeated every thirty seconds, and the subscriber broker that
already fans out events per organization is what feeds the `resources/updated` notification.

Resources read through `Service` on behalf of the same bearer token as every tool, so a resource cannot show
what a tool would not: a host in another organization is not found, and reading one needs the `read` scope,
refused in the handler exactly as an act tool refuses a token without `act`.

**No prompts.** The `mcp` spec's "No tool defines a task; an AI operator only runs what is already written
down" extends to prompts, and this change says so rather than leaving it to be inferred. A prompt is a
server-authored instruction a client runs; machinator has one such thing already, the runbook, and it is a
stored, versioned, approvable record with an audit trail. A second, parallel way for the server to hand a
model a plan — one with no steps to read, no approval and no `action` event — would be a task definition by
another name. The catalogue stays tools and resources.

**Why it waits.** On nothing technical. The MCP Go SDK at the version in `go.mod`, v1.8.0, already carries
everything this needs: `ServerSession.NotifyProgress` and `CallToolParams.GetProgressToken`, `Server.AddResource`
and `Server.AddResourceTemplate`, `ServerOptions.SubscribeHandler` and `UnsubscribeHandler`, and
`Server.ResourceUpdated` to fan a change out to the sessions subscribed to it. No SDK release is waited on and
no dependency is added. It waits only on being worth more than the changes queued ahead of it.

## What Changes

- Adds progress notifications to the seven tools that answer before the work is done, sent only when the
  client's call carried a progress token, and ending when the outcome event lands or the call's own deadline
  passes.
- Modifies what those tools answer **when a progress token is present**: the call stays open for at most
  10 minutes and answers with the row as it finally stands. A runbook run waiting for a person is answered at
  once either way. Without a token, nothing changes — the queued
  row comes back immediately, exactly as the spec requires today.
- Adds three MCP resources — `machinator://fleet`, `machinator://hosts/{host}` and `machinator://events` —
  served over `Service` under the calling token's own organization and `read` scope.
- Adds `resources/subscribe` and `resources/unsubscribe` support, fed from the subscriber broker, so a
  subscribed client is sent `notifications/resources/updated` when the document behind a URI changes.
- Adds a registry of subscribed sessions per organization in `internal/hub/mcp`, because the SDK keeps one
  `mcp.Server` per session and `Server.ResourceUpdated` reaches only the sessions that server holds.
- Adds a work notice to what the subscriber broker carries: the hub publishes one when a queued row changes
  state, since a deployment moving from `queued` to `running` is not an event today and nothing else says so.
- Adds the rule that the catalogue is tools and resources, and that no prompt is served.
- Adds no tool, no route, no command kind, no table and no migration.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `mcp`: gains progress notifications, three resources with subscriptions, and the rule that no prompt is
  served. The two requirements that say those seven tools answer before the work is done are narrowed to the
  case with no progress token, which is every call made today.
- `hub`: the subscriber broker carries a fourth kind of update, the work notice, published where a queued
  row's state is written.

## Prerequisites

none (Blagoj); the MCP Go SDK at v1.8.0 already carries progress notifications, resources, resource templates
and resource subscriptions.

## Impact

Builds on `mcp` and `hub` — the tickers that drain queued rows, `Emit`, and the subscriber broker. Touches
`internal/hub/mcp` and, for the work notice, the places in `internal/hub` that write a queued row's state:
`Service` gains no method, since every resource is a read that already exists, but `hub.Update` gains a
fourth field and the hub publishes to it.

Two limits carry over from what this builds on and SHALL be written into the spec rather than discovered.
The subscriber broker is per process and in memory, so a client connected to one hub process behind a load
balancer is notified only of what that process published — the same limit `/ui/stream` already has. And a
progress token binds to one call: a client that disconnects loses the notifications, and the queued work
carries on regardless, which is the behaviour a deploy must have.
