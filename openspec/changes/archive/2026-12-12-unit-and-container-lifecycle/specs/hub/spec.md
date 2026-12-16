## MODIFIED Requirements

### Requirement: A request handler never waits on an agent beyond the command timeout

A request handler SHALL NOT wait on an agent beyond the command timeout for its kind. A host that is not polling
SHALL be answered inside that bound: `RunCommand` returns `ErrHostUnreachable`, which the API answers 503 and a
tool answers as a tool error, and a command whose result never arrives within the bound returns
`ErrCommandTimeout`, which the API answers 504. No request SHALL be left parked on a silent host.

`restart_unit`, `restart_container` and the six lifecycle kinds write an `action` event naming the actor even when
the command was delivered and no result arrived inside the bound (`ErrCommandTimeout`), because such a command
may have run: the event's Message SHALL be `<verb> of <target> requested by <actor>: no answer within <timeout>`,
the verb being `restart`, `start`, `stop`, `enable` or `disable`. A command that was never delivered
(`ErrHostUnreachable`) SHALL write none, since it changed nothing on the host. The error the caller receives is
the same in both cases.

#### Scenario: A restart is asked of a host that is not polling
- **WHEN** a request asks for a restart on a host whose last poll is older than the offline threshold
- **THEN** the hub answers inside the command timeout with `ErrHostUnreachable`
- **AND** the API renders that as 503
- **AND** no `action` event is written

#### Scenario: A restart is delivered and never answered
- **WHEN** a request asks for a restart on a host that is polling, and no result arrives inside the command
  timeout
- **THEN** the hub answers with `ErrCommandTimeout`, which the API renders as 504
- **AND** an `action` event is written naming the actor, with the message
  `restart of <target> requested by <actor>: no answer within <timeout>`
