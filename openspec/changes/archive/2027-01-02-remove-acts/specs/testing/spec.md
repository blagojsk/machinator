## ADDED Requirements

### Requirement: Encryption has a dedicated suite

The encryption SHALL have its own suite in `internal/hub/store`: a round trip; a ciphertext copied into another
organization on a raw connection failing to open; a second key failing to open; a store with no key refusing
every call that seals or opens a value; and a rotation after which the old key stops working and the new one starts.

#### Scenario: A ciphertext is read from another organization on a raw connection

- **WHEN** a ciphertext is copied into another organization and opened on a raw connection
- **THEN** it fails to open

#### Scenario: The encryption key is rotated

- **WHEN** the encryption key is rotated, in direct mode by replacing the key, in wrapped mode by `secrets rotate` or by
  promoting a next key file
- **THEN** in direct mode the old key stops working and the new key starts working
- **AND** in wrapped mode a value sealed before the rotation still opens, through the `previous` data key

#### Scenario: A store has no encryption key configured

- **WHEN** a store has no key configured
- **THEN** every call that seals or opens a value is refused

### Requirement: What stays is pinned, and what an earlier release stored is seeded

The routes, the tools, the commands and the pages SHALL each be pinned by name in `testdata/stays.txt` beside their
tests, so that one that disappears, and one that is added without being listed, fails them. A test of what the hub
still does with the rows of a removed feature SHALL take them from `storetest.EarlierRelease`, since no code writes
them any more.

#### Scenario: A route disappears
- **WHEN** a route named in `internal/hub/api/testdata/stays.txt` is no longer served
- **THEN** the package's tests fail and name it

#### Scenario: A stopped hub left a run running
- **WHEN** the hub starts on rows that hold a runbook run an earlier release left `running`
- **THEN** the test sees that run `failed`

### Requirement: A log stream is tested at every layer it crosses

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

## MODIFIED Requirements

### Requirement: Every endpoint and tool has a cross-organization test

Every endpoint and every tool SHALL have a cross-organization test: a token of one organization naming another's
host, check, project, environment, application or tag gets 404, or a tool error that says not found. The two
doors SHALL be tested the same way — a host token on `/api/*` and an API token on `/api/agent/*` are both 401 —
and so SHALL the dashboard's sign-in, expiry and switcher.

#### Scenario: A token names another organization's resource

- **WHEN** a token of one organization addresses another organization's host, check, project, environment,
  application or tag
- **THEN** an endpoint answers 404 and a tool answers an error that says not found

#### Scenario: The wrong credential is used on either door

- **WHEN** a host token is presented on `/api/*`, or an API token is presented on `/api/agent/*`
- **THEN** both answer 401

### Requirement: internal/e2e drives the whole system in one process

`internal/e2e` SHALL start a hub and an agent in one process, with fake collectors, and SHALL drive a report, a
diff, an event, a log command and its result through the real HTTP path, and — in a second pass over the same
wiring, in the hosted mode — a sign-up, a plan limit, a lapse and the reopening. It SHALL also ask for a removed
route, tool and page, and put an act in the broker by hand, which is refused.

It SHALL NOT run on GitHub; `make check` runs it with every other package (owner, 2026-11-09).

#### Scenario: The self-hosted end-to-end pass runs

- **WHEN** `internal/e2e` runs its first pass
- **THEN** a report, a diff, an event, a command and its result are driven through the real HTTP path between
  the in-process hub and agent

#### Scenario: The hosted-mode end-to-end pass runs

- **WHEN** `internal/e2e` runs its second pass over the same wiring in the hosted mode
- **THEN** a sign-up, a plan limit, a lapse and the reopening are driven through the real HTTP path

## REMOVED Requirements

### Requirement: The deploy executor is tested against a fake Runner

**Reason**: `internal/deploy` is gone.

**Migration**: none.

### Requirement: The task scheduler is tested against a fixture clock

**Reason**: tasks are gone.

**Migration**: none.

### Requirement: A runbook run is tested end to end against a fake agent

**Reason**: runbooks are gone.

**Migration**: "What stays is pinned, and what an earlier release stored is seeded" covers the runs an earlier release
left.

### Requirement: The stream is tested at every layer it crosses

**Reason**: its case of a build log is gone with deploys.

**Migration**: "A log stream is tested at every layer it crosses" keeps the rest.

### Requirement: Encryption and redaction have a dedicated suite

**Reason**: variables are gone, and with them their redaction and the order of their scopes.

**Migration**: "Encryption has a dedicated suite" keeps the rest.
