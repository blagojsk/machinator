## ADDED Requirements

### Requirement: Machinator changes nothing outside itself

Machinator SHALL read hosts and report on them, and SHALL NOT change a host, or a server, a tunnel or a DNS record at a
provider. No flag, environment variable, token scope, role or stored row SHALL change that. Where another spec describes
a deploy, a rollback, a restart or any other lifecycle act, a cleanup, a managed database or its backup, a task, a
runbook run, a terminal, a domain, a proxy, a tunnel, a cloud server, a preview, a stack reapply, an engine
configuration or an agent update started from the hub, this requirement SHALL win over it: the act is refused or never
starts. An act that changes only the hub's own rows SHALL work as its spec says, and SHALL send nothing to a host or a
provider.

#### Scenario: A setting cannot bring acting back
- **WHEN** an agent runs with `MACHINATOR_AGENT_MONITOR_ONLY=false` and a token with the `act` scope asks for a restart
- **THEN** the hub refuses, and the agent would refuse it too

#### Scenario: An engine is removed
- **WHEN** an engine target is removed from a host
- **THEN** its row is gone and no command is queued

### Requirement: The hub queues no command but the log kinds

The hub SHALL queue `unit_logs`, `container_logs`, `stream_unit_logs` and `stream_container_logs` and no other kind, for
an agent host and for a host in SSH mode alike. Any other kind SHALL be refused where a command is made and again where
it is queued, before anything reaches the queue, with the error `refused: machinator only monitors`.

#### Scenario: Another kind reaches the queue
- **WHEN** any part of the hub asks the broker for a kind other than the four
- **THEN** it gets `refused: machinator only monitors` and the host's queue stays empty

#### Scenario: Logs are read
- **WHEN** a unit's or a container's log is asked for, or followed live
- **THEN** the command is queued and answered as before

### Requirement: An act is refused with one sentence at every door

A request for an act SHALL be refused with `refused: machinator only monitors` before any row is written, any provider
is called and any command is queued, and SHALL write no event. The checks of who is asking SHALL come first, so a caller
without the scope or the role still gets that refusal.

- The API SHALL answer 403 with `{"error": "refused: machinator only monitors"}`.
- The application and the GitHub deploy webhook SHALL answer the same 403 to every request, before any lookup and
  without reading the signature.
- An MCP tool SHALL stay in the catalogue and answer the sentence as its tool error.
- The dashboard SHALL show the sentence where it shows any other refusal.
- The CLI SHALL print it and exit 1, writing no row: `app deploy`, `app rollback`, `runbook run`, `runbook approve`,
  `host update`, `fleet update` and every other command that asks for an act. `hub update` SHALL work as before, since
  it updates the program it is.

Creating or changing a cleanup schedule, a backup schedule, an application task or an engine target SHALL be refused the
same way, since none would ever run; listing and removing them SHALL work. Rejecting a runbook run that waits for an
approval SHALL work.

#### Scenario: A deploy is asked for over the API
- **WHEN** a token with the `act` scope calls `POST …/applications/{app}/deploy`
- **THEN** the hub answers 403 with the sentence and no deployment row exists

#### Scenario: A read-only token calls an acting tool
- **WHEN** a token without the `act` scope calls `restart_unit`
- **THEN** the tool error is `forbidden: token lacks act scope`

#### Scenario: A server is asked for
- **WHEN** a person asks for a cloud server to be created, rebooted or deleted
- **THEN** the provider receives no request and the row is as it was

#### Scenario: A push webhook arrives
- **WHEN** a deploy webhook is called, with a valid signature, a wrong one or none, for an id that exists or not
- **THEN** every answer is the same 403

### Requirement: No loop of the hub acts

The hub SHALL NOT start queued deploys, approved runbook runs, due cleanups, due backups, due tasks, the polling of
cloud servers and previews, the removal of previews or the configuration of engines, neither when it starts nor on a
ticker, and SHALL log no error and write no event for what is stored and due. It SHALL prune no stored backup. It SHALL
still mark failed a runbook run a stopped hub left `running`, release ended snoozes, and run every loop that monitors.

#### Scenario: Schedules are due and nothing happens
- **WHEN** the hub runs with a queued deploy, an approved runbook run, and a cleanup, a backup and a task that are due
- **THEN** no command is queued, no row of them changes, and no event and no error is written

#### Scenario: A host with engine targets reports
- **WHEN** a host that has engine targets sends a report without an `engines_revision`
- **THEN** the report is stored and no command is queued
