## MODIFIED Requirements

### Requirement: The stream is tested at every layer it crosses

The stream SHALL have a test at every layer it crosses: the broker's fan-out, its drop of a watcher that stopped
reading and its four endings; the API's Server-Sent Events route relaying an agent's own chunked request and
ending when the last watcher lets go; the agent's tail stopping when the hub closes the stream; the SSH poller's
follow through the `sshtest` fixture, including a log fetch that still runs while a tail is open; the dashboard's tail
page; and one end-to-end step over the real HTTP path.

#### Scenario: A watcher stops reading

- **WHEN** a stream watcher stops reading
- **THEN** the broker drops it

#### Scenario: The last watcher lets go

- **WHEN** the last watcher of an agent's chunked stream lets go
- **THEN** the API's Server-Sent Events route ends

#### Scenario: The build log's progress writer fails

- **WHEN** a deploy is asked for
- **THEN** it is refused, so no build log reaches a writer and this case has no test

## REMOVED Requirements

### Requirement: The web terminal is tested at each of those layers too

**Reason**: no terminal can be opened any more.
**Migration**: the refusal is tested where every refusal is, by the walk over the acts.
