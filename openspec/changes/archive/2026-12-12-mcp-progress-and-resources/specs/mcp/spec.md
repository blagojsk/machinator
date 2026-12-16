## ADDED Requirements

### Requirement: A tool that answers before the work is done reports progress when asked to

Seven tools answer before the work they started has finished: `deploy_application`, `rollback_application`,
`create_database`, `backup_database`, `restore_backup`, `provision_server` and `start_runbook`. Each of them
SHALL send `notifications/progress` on the calling session — `ServerSession.NotifyProgress` — when, and only
when, the client's `tools/call` carried a progress token in its `_meta`, which the SDK exposes as
`CallToolParams.GetProgressToken`.

A notification SHALL be sent when the queued row the call created changes state, and the last one SHALL be
sent when the outcome event lands. The states are the ones already recorded: a deployment's `queued`,
`running` and its terminal state; a backup's `running` and its terminal state; a database's `creating` and
its terminal state; a provisioned server's `creating` and its terminal state; a runbook run's `running`, each
step it records, and its terminal state. A restore changes no row — the backup it reads stays as it was — so
`restore_backup` SHALL send exactly one notification, when the restore ends, saying `succeeded` or `failed`.

Each notification SHALL carry the progress token it was asked under and a `message` naming what changed and
its state in the same words the row uses, for example `deployment 12 on web-1: running`. `progress` SHALL be
the number of state changes reported so far on this call, so it rises by one with every notification as the
protocol requires, and `total` SHALL be set where the number of changes is known when the call starts: two
per queued row for a deploy or a rollback (`running`, then its terminal state), the run's steps plus two for
a runbook run, and one for a backup, a database, a server and a restore. A run that fails at its second step
ends below its `total`, and its last `message` says so. A deploy of one application to three hosts is one
call, three rows and one progress sequence with a `total` of six.

The window a call with a progress token stays open for SHALL be 10 minutes from the moment the rows were
queued, and SHALL end sooner when every row has reached a terminal state or the client cancels the call. When
it ends with work still running the call SHALL answer the rows as they stand, which is the answer a call
without a token gives, later.

`start_runbook` SHALL NOT wait on a person: a run of a runbook that needs approval (`Runbook.NeedsApproval()`: a
step with `needs_approval`, so the run is created with `approved_by` empty) is answered at once, token or no
token, with no notification, because approval takes as long as a person takes and no tool call waits on one. Every
run is stored `pending_approval` when it is inserted and a run of a runbook that needs none is approved by the same
call, so the status at creation cannot tell the two apart and SHALL NOT be what is read. Only a run of a runbook
none of whose steps needs approval reports progress.

A tool SHALL NOT invent progress: nothing is sent between two state changes, because a notification that says
only that time has passed teaches a model nothing and costs it context.

Progress SHALL be driven from the subscriber broker and from nothing else. `Emit` already publishes every
outcome event there; what it does not carry today is a row moving from `queued` to `running`, a runbook run
recording a step, or a restore ending, none of which is an event. The hub SHALL therefore publish a work
notice — the kind of row, its id, its new state and whether that state is terminal, and nothing more — to the
organization's subscribers at each of those state changes, from the code that writes the state, and after
`Emit` where the change has an outcome event. A work notice is not an event: it is not stored, raises no
alert and reaches no notification channel. A progress notification is therefore one more consumer of the
broker, beside `/ui/stream`, and never a second reading of a report. See the `hub` spec.

A subscriber whose buffer is full is dropped from that one push, so a call that asked for progress SHALL also
re-read its own rows through `Service` every 15 seconds and report a change it finds; it sends nothing when
it finds none.

#### Scenario: A call with no progress token behaves exactly as it does today
- **WHEN** `deploy_application` is called without a progress token
- **THEN** no progress notification is sent, and the call answers with the queued `Deployment` rows
  immediately

#### Scenario: A deploy with a progress token reports each state change
- **WHEN** `deploy_application` is called with a progress token and the deployment it queued moves from
  `queued` to `running` and then to a terminal state
- **THEN** the hub sends one `notifications/progress` carrying that token per state change
- **AND** the last one is sent when the outcome event lands

#### Scenario: A run that waits for a person is answered at once
- **WHEN** `start_runbook` is called with a progress token for a runbook that has a step needing approval
- **THEN** the call answers that run immediately, `pending_approval` with no `approved_by`, and sends no
  notification

#### Scenario: A run that needs no one is followed
- **WHEN** `start_runbook` is called with a progress token for a runbook none of whose steps needs approval
- **THEN** the run is created approved by the caller and the call stays open, sending a notification per state
  change

#### Scenario: The window closes on work still running
- **WHEN** `deploy_application` is called with a progress token and a row is still `running` after 10 minutes
- **THEN** the call answers the rows as they stand, and the deploy carries on to its own outcome

#### Scenario: Nothing is sent while a state has not changed
- **WHEN** a queued row sits in one state for some minutes
- **THEN** no progress notification is sent for that interval

### Requirement: A progress token binds to one call and never to the work

A progress token SHALL bind to the tool call that carried it and to nothing else. A client that disconnects,
cancels, or lets the call's deadline pass SHALL stop receiving notifications, and the queued work SHALL carry
on unaffected — a deploy is a row in the database drained by a ticker, not something a client holds open.
Re-reading the outcome afterwards SHALL be what it is today: `get_deployment`, `list_backups`,
`list_cloud_servers`, `get_runbook_run`.

The hub SHALL NOT store a progress token, and a token SHALL never be reused for a later call.

#### Scenario: A client disconnects mid-deploy
- **WHEN** a client that asked for progress disconnects before the deploy finishes
- **THEN** the deploy carries on to its own outcome and the outcome is read later through `get_deployment`

### Requirement: Three resources serve the fleet as documents a client can subscribe to

The system SHALL serve exactly these resources, and each SHALL answer `application/json` mirroring the API's
own JSON for the same read:

| URI | Scope | Content |
|---|---|---|
| `machinator://fleet` | read | the `FleetOverview` `fleet_overview` answers — see the `ai-operations` spec |
| `machinator://hosts/{host}` | read | one `Host` as `get_host` answers it, `mode` included; a resource template, `{host}` an id or a name |
| `machinator://events` | read | the organization's recent events, the same rows `list_events` answers with its own defaults |

`machinator://hosts/{host}` SHALL be registered as a resource template, `Server.AddResourceTemplate`, and the
other two as plain resources, `Server.AddResource`. A resource SHALL read through `Service` on behalf of the
request's own principal, so the organization comes from the token and never from the URI: a host in another
organization SHALL be not found, exactly as `get_host` answers it, and its existence SHALL NOT be disclosed.

Reading a resource SHALL require the `read` scope, checked in the handler before any call to `Service`, and
SHALL be refused with the error `forbidden: token lacks read scope` — one message, spelled in one place,
mirroring the act tools' own refusal. Subscribing SHALL require the same scope and be refused the same way.
A URI that is none of the three, or a host that is not found, SHALL be answered with the protocol's own
resource-not-found error, for a read and for a subscription alike.

A resource SHALL add nothing a tool does not already answer. Three documents exist rather than one per tool
because a document is the thing a client subscribes to; a fourth is added only when something would subscribe
to it.

#### Scenario: A client reads the fleet overview as a resource
- **WHEN** a client reads `machinator://fleet`
- **THEN** the hub answers the same `FleetOverview` JSON `fleet_overview` answers, for the token's own
  organization

#### Scenario: A host in another organization is not found
- **WHEN** a client reads `machinator://hosts/{host}` naming a host in another organization
- **THEN** the read answers not found, and says nothing that distinguishes it from a host that never existed

#### Scenario: A token without the read scope is refused
- **WHEN** a token without the `read` scope reads any resource
- **THEN** the read answers `forbidden: token lacks read scope`, before `Service` is reached

### Requirement: A subscribed client is told when a resource changes, from the subscriber broker

The system SHALL accept `resources/subscribe` and `resources/unsubscribe` — `ServerOptions.SubscribeHandler`
and `UnsubscribeHandler` — and SHALL send `notifications/resources/updated` through `Server.ResourceUpdated`
when the document behind a subscribed URI changes.

What counts as a change SHALL be read from the subscriber broker and from nothing else: `Subscribe(orgID)`
already hands out every event and sample notice in one organization, and this endpoint SHALL be one more
consumer of it. An event or sample notice naming a host SHALL update `machinator://hosts/{host}` and
`machinator://fleet`; an event SHALL update `machinator://events`. See the `hub` spec.

Because the SDK asks for an `mcp.Server` on every request and keeps one per session, and
`Server.ResourceUpdated` reaches only the sessions that server holds, the system SHALL keep a registry of
subscribed sessions per organization in `internal/hub/mcp` and SHALL fan a change out to each of them. A
session SHALL enter the registry when it first subscribes and SHALL leave it when it unsubscribes from its
last URI or when it ends; a server that nobody subscribed through is never in it, so a request that only calls
a tool leaves nothing behind. This is machinery, not contract: no client can observe it, and it exists
because the SDK's subscription state lives on the server object.

A subscription SHALL be to a URI as the client spelled it. `machinator://hosts/{host}` SHALL be resolved
through `Service` when the subscription is made, so a host subscribed to by name and by id is two
subscriptions to one host and each is notified under its own URI. One session SHALL hold at most 32
subscriptions; the next is refused with the error `too many subscriptions: at most 32 per session`.

A sample notice arrives for every host every ten seconds, so notifications SHALL be coalesced: one session
SHALL be sent at most one `notifications/resources/updated` per URI in any 5 seconds, and a change that
arrives inside that interval SHALL be sent when it ends rather than dropped, so the last change to a document
is always announced.

Fan-out SHALL carry the subscriber broker's own limits, which SHALL NOT be worked around here: it is per
organization, in this one process's memory, so a client connected to a second hub process behind a load
balancer is told only what that process published; and a subscriber whose buffer is full SHALL be dropped from
that one push rather than waited for. A notification is a hint to re-read, never the data itself, which is
what makes a dropped push cost a client nothing but a stale document until the next one.

#### Scenario: A subscribed client is told a host changed
- **WHEN** a client subscribed to `machinator://hosts/{host}` and the hub records an event naming that host
- **THEN** the hub sends `notifications/resources/updated` for that URI
- **AND** it sends one for `machinator://fleet` as well

#### Scenario: An unsubscribed client is told nothing
- **WHEN** a client unsubscribes from a URI and the document behind it changes afterwards
- **THEN** no notification is sent to that client

#### Scenario: A burst of changes is one notification
- **WHEN** a subscribed host reports three times and raises two events inside 5 seconds
- **THEN** the client is sent one notification for that URI at once and one more when the 5 seconds end

#### Scenario: A request that subscribes to nothing leaves nothing behind
- **WHEN** a thousand tool calls are made and their sessions end, none of them subscribing
- **THEN** the registry of subscribed sessions is empty

#### Scenario: A notification carries no data
- **WHEN** a subscribed client is notified that a resource changed
- **THEN** the notification names the URI and carries none of the document, which the client re-reads

### Requirement: The catalogue is tools and resources; no prompt is served

The system SHALL serve no prompt, and SHALL NOT advertise the prompts capability. This is the same refusal as
"No tool defines a task; an AI operator only runs what is already written down", read one level up: a prompt
is a server-authored plan a client runs, and machinator already has exactly one of those — the runbook, which
is stored, listed with its steps, approved by a person and recorded as an `action` event. A prompt would be a
second plan with none of that, and the reason to refuse it is the reason to refuse a task-defining tool.

#### Scenario: A client asks for the prompt list
- **WHEN** a client lists prompts against `/mcp`
- **THEN** no prompt is offered, and the prompts capability is not advertised

## MODIFIED Requirements

### Requirement: deploy_application and rollback_application answer with queued rows, not an outcome
`deploy_application` and `rollback_application` SHALL answer with the queued rows and not with an outcome — the
work takes minutes and no tool call waits on a host — so a model MUST read `get_deployment` to find out how it
went.

A call that carries a progress token SHALL be the one exception, and it changes nothing for a call that does
not: the call SHALL then stay open for at most 10 minutes, send `notifications/progress` as the queued
rows move, and answer with the rows as they finally stand, or as they stand when the 10 minutes end. The
default — no token, queued rows, `get_deployment` afterwards — SHALL remain what every call made today does,
and SHALL remain what a model reads in the tool's own description.

#### Scenario: A deploy tool call answers before the deploy runs
- **WHEN** `deploy_application` is called
- **THEN** it answers with the queued `Deployment` rows, and a model reads `get_deployment` afterward to learn
  how the deploy went

#### Scenario: A deploy tool call with a progress token answers with the finished rows
- **WHEN** `deploy_application` is called with a progress token and every queued row reaches a terminal state
  inside the call's window
- **THEN** it answers with those rows in their terminal state, having sent a progress notification per state
  change

### Requirement: Database and backup tools answer before the work is done, and no tool returns a connection URL
`create_database`, `backup_database`, `verify_backup` and `restore_backup` SHALL answer the same asynchronous
way, and `list_databases` and `list_backups` are where those outcomes are read. **No tool SHALL return a
connection URL.** It is the database's password, and the one read that hands it back is an endpoint a person
reaches with `mach db show --reveal`.

`create_database`, `backup_database` and `restore_backup` SHALL report progress when the call carried a progress
token, under the same rule as a deploy: the call stays open for at most 10 minutes and answers with the row as
it finally stands. `restore_backup` answers the backup it restored from, which a restore does not change; its
one notification is where the outcome is. `verify_backup` SHALL NOT, because its own outcome is one state change
and a notification saying so would arrive with the answer. A connection URL SHALL NOT appear in a progress
notification any more than in an answer.

#### Scenario: create_database never returns a connection URL
- **WHEN** `create_database` is called
- **THEN** the answer never includes a connection URL, unlike the API's own create-database endpoint

#### Scenario: A backup outcome is read from list_backups, not from the call that started it
- **WHEN** `backup_database` is called
- **THEN** it answers before the backup finishes, and its outcome is read afterward from `list_backups`

#### Scenario: A progress notification carries no connection URL
- **WHEN** `create_database` is called with a progress token
- **THEN** no notification it sends carries the database's connection URL
