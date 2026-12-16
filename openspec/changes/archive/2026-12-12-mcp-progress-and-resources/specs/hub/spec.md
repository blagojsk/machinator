## MODIFIED Requirements

### Requirement: The subscriber broker fans out events and sample notices per organization, in-memory, per process

`Subscribe(orgID)` SHALL hand its caller — the dashboard's `/ui/stream`, and the MCP endpoint for progress and
for resource subscriptions — a channel of every event, sample notice and work notice in that organization from
that moment on. `Emit` SHALL publish right after its own store write, so a subscriber SHALL be fed only what
already reached the database; `Ingest` SHALL publish a sample notice once every write of the report it accepted
has landed. Fan-out SHALL be per organization and SHALL live in this one process's memory only — a second hub
process behind a load balancer publishes only to the subscribers that connected to it — and a subscriber whose
buffer is full SHALL be dropped from that push rather than waited for.

A work notice SHALL say that a queued piece of work changed state, and nothing else: its `Kind` (`deployment`,
`backup`, `restore`, `database`, `cloud_server` or `runbook_run`), the row's `ID`, its new `State` in the words
the row uses, and `Done` when that state is terminal. The hub SHALL publish one, after the store write that
made the change and after `Emit` where the change has an outcome event, when: a deployment is claimed
(`running`) and when it finishes; a backup finishes; a restore that is not a verification finishes (`succeeded`
or `failed`, the backup's id); a database leaves `creating`; a provisioned server leaves `creating`; and a
runbook run is claimed, records a step (`step_succeeded` or `step_failed`), and ends. A work notice SHALL NOT be
stored, SHALL NOT reach the event handler and SHALL NOT be written to `/ui/stream`, which ignores it as it ignores
any update it has no frame for.

#### Scenario: A subscriber's buffer is full
- **WHEN** a subscriber's channel buffer is full at the moment an event or sample notice is published
- **THEN** that subscriber is dropped from that one push rather than blocking the publisher

#### Scenario: A deployment is claimed
- **WHEN** the dispatcher claims a queued deployment
- **THEN** the organization's subscribers receive a work notice of kind `deployment` with that row's id and the
  state `running`, and no event is written for it

#### Scenario: A work notice stays inside its organization
- **WHEN** a deployment in one organization changes state
- **THEN** no subscriber of another organization receives its work notice
