## Context

What the code has today, and what each decision below starts from:

- `go.mod` pins the MCP Go SDK at v1.8.0, not the v1.7.0 the proposal was drafted against. v1.8.0 carries
  everything named there, and also a second protocol generation (2026-07-28) in which every request is its own
  short session and subscriptions arrive as one `subscriptions/listen` request.
- `mcp.NewStreamableHTTPHandler` calls `getServer` on **every** request, to read the supported protocol versions,
  and again when a session is created. `Handler` in `internal/hub/mcp/mcpserver.go` builds a new `mcp.Server`
  each time. Only the server a session was created with is kept, and it keeps the principal of the request that
  created it.
- `Server.ResourceUpdated` notifies the sessions of that one server that subscribed to that exact URI string,
  and logs a line per call. The SDK removes a session's subscriptions when the session disconnects.
- `Service.Subscribe(orgID)` hands out a channel buffered at 64 that drops when full. It carries events, sample
  notices and stream chunks, and a deploy's build log is published to it chunk by chunk.
- `ClaimDeployment` moves a row from `queued` to `running` and publishes nothing. A runbook run records each step
  with a store write and no event. A restore changes no row; its outcome is an `action` event whose Subject is
  the database's name, not an id.
- `runbookDeployPoll` and `waitForDeployments` in `internal/hub/runbooks.go` already wait on deployment rows by
  re-reading them.
- The hub's `http.Server` has no `WriteTimeout`, on purpose, so a held response is not cut by the hub itself.

No migration: nothing is stored. A progress token, a subscription and a work notice live in memory. No tool, no
route, no command kind, no change to `go.mod`.

## Decisions

### A work notice on the subscriber broker is what drives progress

`hub.Update` gains a fourth field, `Work *WorkNotice{Kind, ID, State, Done}`, and the hub publishes one where it
writes a queued row's state (the `hub` delta lists the places). The tool handler subscribes to the broker
**before** it calls the `Service` method that queues the work, so a claim that happens between the two is not
lost, then keeps only the notices whose kind and id are its own rows.

This corrects the proposal, which said `Service` gains nothing and that `Emit` and the tickers were enough. They
are not: `queued` to `running` is not an event, and an outcome event names a host or a database, never the row
it settles, so a handler could not tell its own deployment's event from another's. It leans on the `hub` spec's
"The stream broker delivers a host's live output to watchers as one more kind of update": a new kind of update
is how the broker has grown before.

Rejected: an event for every state change. Events are stored, shown, alerted on and exported, and "deployment 12
is running" belongs in none of those. Rejected: polling alone, which is the loop the `mcp` spec's instructions
tell a model not to write, moved into the hub. Rejected: a callback registry inside `Service`, a second fan-out
beside the one that exists.

### A dropped notice costs fifteen seconds, not the call

The broker drops a push when a subscriber's 64-slot buffer is full, and a deploy's build log can fill it. The
handler therefore also re-reads its own rows through `Service`, as the calling principal, every 15 seconds, and
reports a change if it finds one. It sends nothing when the row has not moved, so the requirement "A tool SHALL
NOT invent progress" holds. A restore has no row to re-read: a dropped restore notice is found only when the
window closes, and the `action` event says how it went.

### The window is 10 minutes, and a person is not waited for

A call with a token stays open until every row is terminal, the client cancels, or 10 minutes pass. The hub's
deploy timeout is 20 minutes, so a slow deploy outlives the call; the call then answers the rows as they stand,
which is what a call without a token answers. Ten minutes is long enough for an ordinary deploy, backup or
server and short enough that a call is not a connection held for the length of the work.

`start_runbook` answers at once, with or without a token, a run of a runbook that needs approval
(`Runbook.NeedsApproval()`, `approved_by` empty after creation). It does not read the run's status: the store
inserts every run `pending_approval` (`AddRunbookRun`) and approves the one nobody has to allow in the same call,
so a check on `pending_approval` would match every run and no run would ever report progress. The drafted
delta would have held the call open for the whole window waiting on a person, which turns a call that answers
today into one that hangs. This is a decision the owner may want to reverse; it is one sentence in the delta and
one branch in the handler.

Nothing is sent between two state changes, so an intermediary that closes an idle response ends the call early.
That is the case the delta already covers: the client stops being told and the work carries on.

Rejected: no bound, since a client that never cancels would hold a goroutine and a broker subscription per call.
Rejected: a keep-alive notification, which is progress invented.

### progress counts state changes

`ProgressNotificationParams.Progress` has to rise with every notification. Counting hosts finished would repeat
a value when a row only moves to `running`. So `progress` is the number of changes reported so far and `total`
the number expected where it is known at the start; the delta carries the numbers per tool.

### Subscribed sessions are registered when they subscribe, never when a server is built

`getServer` runs on every request, so a registry filled there would grow by one server per tool call. Instead
each server's `SubscribeHandler` adds its session to a registry held by `Handler`, keyed by organization, on the
session's first accepted subscription; the entry holds the server, the session, and for each URI the host id it
resolved to. It is removed by `UnsubscribeHandler` when the last URI goes, and by one goroutine per registered
session that waits on `ServerSession.Wait` and removes the entry when the session ends.

One goroutine per organization that has at least one entry reads `Service.Subscribe(orgID)` and fans out; it is
started with the first entry and stopped, and its broker subscription released, with the last. `ResourceUpdated`
is called only for URIs the registry says somebody holds, so an organization nobody subscribed in costs nothing
and the SDK's per-call log line is not written every ten seconds for every host.

A session the client abandons without closing stays registered until the hub restarts, exactly as the SDK's own
session table keeps it today. The 32-subscription cap bounds what one such session holds. Closing idle sessions
(`StreamableHTTPOptions.SessionTimeout`) would also cut off a client that only listens, and changes behaviour
for every existing client, so it is not done here; task 1.2 settles what the SDK does with a notification for a
session that has no open stream before the registry is built.

Rejected: one shared `mcp.Server` per token, which would make `ResourceUpdated` reach every session at once but
changes how every tool call is bound to its principal. Rejected: sweeping `Server.Sessions()` on a timer, which
finds dead sessions late and has to guess about a server that has not connected yet.

### A notification is coalesced per session and URI

A sample notice arrives per host every ten seconds, and each one changes `machinator://fleet`. Each registry
entry sends at most one notification per URI in any 5 seconds; a change inside the interval sets a flag and is
sent when the interval ends. The clock is injected, so the test does not sleep.

### What a subscription can and cannot disclose

- The organization is the principal's, bound when the session was created; no URI names one. Fan-out reads
  `Service.Subscribe` for that organization only, and the `hub` delta requires that a work notice, like an event,
  never crosses organizations.
- Subscribing needs the `read` scope and resolves `{host}` through `Service` as the principal, so a subscription
  to another organization's host is refused as not found, with the same error as a host that never existed.
- A notification carries the URI the client itself sent and nothing else. What changed is read back through
  `resources/read`, which is authenticated like any request.
- A token revoked after its session subscribed keeps receiving URI-only notifications on a stream that is
  already open until that stream closes; it can read nothing, since every new request is authenticated. This is
  the limit `/ui/stream` has for a session that is signed out mid-stream, and it is written here rather than
  discovered.
- A session acts as the principal it was created with. That is how every tool call already works and is not
  changed or widened here.

### No prompt, by construction

No prompt is registered and `ServerOptions.HasPrompts` stays false, so the SDK does not advertise the capability
(`mcp` delta, "The catalogue is tools and resources; no prompt is served"). A test reads the initialize result.

## Risks

- Built finding (task 1.2): the hub's stateful `NewStreamableHTTPHandler(..., nil)` does not serve the 2026-07-28
  protocol; a client that asks for it falls back to 2025-11-25 and subscribes with `resources/subscribe`, which is
  the path built. `subscriptions/listen` reaches `SubscribeHandler` only on a `Stateless: true` handler, where the
  subscribe is a held request; that is not built. A notification for a session with no stream open is dropped with
  a logged warning, never held, so nothing grows without bound.
- The cloud poll interval became `Config.CloudPollInterval` (zero means 30 seconds) so a test can drive
  `provision_server` without a half-minute wait. A runbook step is announced as `step_succeeded` or `step_failed`.
- A held call is a goroutine and a broker subscription for up to 10 minutes. The number of open calls is bounded
  only by what a token's clients open; if that becomes a problem the answer is a per-token cap, in a change of
  its own.
