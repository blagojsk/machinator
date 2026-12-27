# Testing

## Purpose

Testing covers one tier — `go test -race ./...` — where each package's tests get their
fixtures and their store from, the tenancy guarantees exercised in the store, the fixture PostgreSQL server, the
OrbStack machine used for checks that need a real Linux host, and what a new endpoint or tool must ship with.

## Requirements

### Requirement: One test tier

The whole project SHALL be exercised by one tier: `go test -race ./...`, run locally; `make check` runs it for every
package, `internal/e2e` included. There is no coverage floor; the manual run described for a hub and an agent
against a scratch database is the only check against a real Linux host.

#### Scenario: Running the whole suite

- **WHEN** a change is verified before a commit or a suggestion
- **THEN** `go test -race -count=1 ./...` is the command that exercises the whole project

### Requirement: Collector tests never touch the real system

`internal/collect` SHALL read fixtures from `testdata/`: a `/proc` tree, `systemctl` JSON, and Docker API
responses served by `httptest` over a Unix socket. No collector test SHALL touch the real system.

#### Scenario: A collector test runs

- **WHEN** an `internal/collect` test exercises a collector
- **THEN** the collector reads its `/proc` tree, `systemctl` JSON, or Docker API responses from `testdata/` and
  `httptest`, never from the real host

### Requirement: A Linux host is needed for real numbers

On macOS the `/proc` and systemd collectors SHALL report absence, and only the Docker collector SHALL produce
data; real numbers need a Linux host, and an OrbStack machine (`orb create ubuntu`) has systemd.

#### Scenario: Driving a hub and an agent on macOS

- **WHEN** a hub and an agent are run against a scratch database on macOS
- **THEN** the `/proc` and systemd collectors report absence and only the Docker collector produces data

#### Scenario: Real collector numbers are needed

- **WHEN** real `/proc` or systemd numbers are needed for a manual check
- **THEN** the check runs on a Linux host, such as an OrbStack machine created with `orb create ubuntu`

### Requirement: Two tests guard tenancy in the store

`internal/hub/store` SHALL carry two tests that guard tenancy. The schema test SHALL read `pg_tables`,
`pg_class` and `pg_policies` and SHALL assert that every table but the nine exceptions has `org_id`, has
row-level security enabled and forced, and has a policy, so a table added later without them fails. The
row-level-security test SHALL insert a host through one organization and count it on a raw connection: with no
`app.org_id` set (none), with another organization's `app.org_id` (none), and with its own (one); it asks as an
ordinary role created for the test, because the fixture's superuser is outside row-level security altogether and
would see everything.

#### Scenario: A tenant table ships without row-level security

- **WHEN** a table other than one of the nine exceptions has no `org_id`, no row-level security, or no policy
- **THEN** the schema test fails

#### Scenario: Reading a host with no organization set

- **WHEN** the row-level-security test reads the host on a raw connection with no `app.org_id` set
- **THEN** it counts none

#### Scenario: Reading a host with another organization's id set

- **WHEN** the row-level-security test reads the host on a raw connection with another organization's
  `app.org_id` set
- **THEN** it counts none

#### Scenario: Reading a host with its own organization's id set

- **WHEN** the row-level-security test reads the host on a raw connection with its own organization's
  `app.org_id` set
- **THEN** it counts one

### Requirement: Every endpoint and tool has a cross-organization test

Every endpoint and every tool SHALL have a cross-organization test: a token of one organization naming another's
host, check, project, environment, application, domain, tag, variable, database, storage target or backup gets
404, or a tool error that says not found. The two doors SHALL be tested the same way — a host token on `/api/*`
and an API token on `/api/agent/*` are both 401 — and so SHALL the dashboard's sign-in, expiry and switcher.

#### Scenario: A token names another organization's resource

- **WHEN** a token of one organization addresses another organization's host, check, project, environment,
  application, domain, tag, variable, database, storage target or backup
- **THEN** an endpoint answers 404 and a tool answers an error that says not found

#### Scenario: The wrong credential is used on either door

- **WHEN** a host token is presented on `/api/*`, or an API token is presented on `/api/agent/*`
- **THEN** both answer 401

### Requirement: The tables above tenancy have their own suite

The tables above tenancy SHALL have their own suite: unique names and emails, the email normalisation, a
password that is nowhere in clear, a session that expires and one whose user was deactivated, and an invitation
that is accepted exactly once and not after it expires — for both accept methods, `AcceptInvitationAsNewUser` and
`AcceptInvitationAsUser`, which the dashboard's `/invite/{token}` page and the store's own tests exercise.

#### Scenario: An invitation is accepted twice

- **WHEN** an already-accepted invitation is accepted again, by `AcceptInvitationAsNewUser` or by
  `AcceptInvitationAsUser`
- **THEN** the second acceptance is refused with `ErrNotFound`

#### Scenario: An invitation is accepted after it expires

- **WHEN** an invitation is accepted after its expiry, by `AcceptInvitationAsNewUser` or by
  `AcceptInvitationAsUser`
- **THEN** the acceptance is refused with `ErrNotFound`

### Requirement: HTTP-layer hub packages are tested with httptest and a real store

`internal/hub`, `internal/hub/api` and `internal/hub/web` SHALL be tested with `httptest` against a real store.

#### Scenario: An API test runs

- **WHEN** `internal/hub/api` is tested
- **THEN** the test drives it through `httptest` against a real store

### Requirement: MCP tools are called through the SDK's in-memory transport

`internal/hub/mcp` SHALL call every tool through the SDK's in-memory transport.

#### Scenario: An MCP tool test runs

- **WHEN** `internal/hub/mcp` tests a tool
- **THEN** it calls the tool through the SDK's in-memory transport

### Requirement: SSH mode is tested against a real handshake and the collect fixture

`internal/hub/sshmode` SHALL run its tests against an SSH server built with `golang.org/x/crypto/ssh` on a
loopback listener in the test — a real handshake, no external sshd. It SHALL answer exec requests by running the
command through a real shell with `/proc` and `/etc` rewritten onto `testdata/host` and `df`, `uname`,
`systemctl` and `journalctl` taken from `testdata/bin`, and SHALL forward a `direct-streamlocal` channel to an
`httptest` Docker fake. The fixture SHALL be `internal/collect`'s own, so the report the hub collects over SSH is
asserted against exactly what the local collectors produce from the same files — listener owners included.
`MACHINATOR_DF`, `MACHINATOR_UNITS` and `MACHINATOR_RESTARTS` are the fixture's own knobs, set on the shell `run`
starts and read only by the fake `df` and `systemctl` under `testdata/bin`; they are not hub or agent
configuration, and the configuration spec's table stays the whole list of what the binary reads.

#### Scenario: A report collected over SSH is compared to a local collection

- **WHEN** `internal/hub/sshmode` collects a report over its loopback SSH server
- **THEN** that report matches exactly what `internal/collect`'s local collectors produce from the same
  `testdata/host` and `testdata/bin` fixtures, listener owners included

#### Scenario: The fixture programs take their inputs from the fixture's environment

- **WHEN** `testdata/bin/df` or `testdata/bin/systemctl` runs during a test
- **THEN** it reads `MACHINATOR_DF`, `MACHINATOR_UNITS` or `MACHINATOR_RESTARTS` from the environment `run` set
- **AND** no hub or agent code reads any of those three variables

### Requirement: Encryption and redaction have a dedicated suite

The encryption SHALL have its own suite in `internal/hub/store`: a round trip; a ciphertext copied into another
organization on a raw connection failing to open; a second key failing to open; a store with no key refusing
every variable call; and a rotation after which the old key stops working and the new one starts. Redaction
SHALL be asserted at every layer that could leak it — the store, the API, MCP and the dashboard — and the
resolution order SHALL be asserted as a table of the four scopes setting one name.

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
- **THEN** every variable call is refused

### Requirement: The deploy executor is tested against a fake Runner

`internal/deploy` SHALL drive the whole executor against a fake `Runner` that records every argv: the clone and
fetch argument lists, the `.env` written at 0600, the compose invocations, the rollback override's content, and
the refusal of a bad ref, url, path, commit or compose project name with no command run at all. The settings
override SHALL have a case per field, and a rollback SHALL assert that all three `-f` files reach compose; a task
SHALL assert the `exec -T <service> <argv…>` it becomes and the refusal of a bad argv, service or checkout with
no command run.

#### Scenario: A bad ref, url, path, commit or compose project name is given

- **WHEN** the deploy executor is given a bad ref, url, path, commit or compose project name
- **THEN** it refuses and no command is run against the fake `Runner`

#### Scenario: A rollback runs

- **WHEN** the deploy executor rolls back
- **THEN** all three `-f` files reach the compose invocation

#### Scenario: A task runs

- **WHEN** the deploy executor runs a task
- **THEN** it becomes `exec -T <service> <argv…>` against the fake `Runner`

### Requirement: The task scheduler is tested against a fixture clock

The task scheduler SHALL be driven with the fixture's own clock: nothing is due before its first interval
elapses, what is due runs once, and the claim keeps the next sweep from running it again.

#### Scenario: A task's interval has not elapsed

- **WHEN** the fixture clock has not reached a task's first interval
- **THEN** the task does not run

#### Scenario: A due task is claimed

- **WHEN** a due task has run once and been claimed
- **THEN** the next sweep does not run it again

### Requirement: A runbook run is tested end to end against a fake agent

A runbook run SHALL be driven end to end against the fake agent in `internal/hub`: nothing reaches a host before
somebody approves, a token and a viewer are both refused the approval and an operator is not, the steps arrive
in order and stop at the first failure with each result recorded, the dispatcher picks up an approval written
the way the command line writes one, and the startup sweep fails a run a stopped hub left running.

#### Scenario: Approval is attempted by a token or a viewer

- **WHEN** a token or a viewer attempts to approve a runbook run
- **THEN** the approval is refused

#### Scenario: A step in the run fails

- **WHEN** a step in a runbook run fails
- **THEN** the run stops at that step and each result up to and including it is recorded

#### Scenario: A stopped hub left a run running

- **WHEN** the hub starts up after having stopped while a run was still running
- **THEN** the startup sweep fails that run

### Requirement: The agent loop is tested against an httptest hub

`internal/agent` SHALL run its loop against an `httptest` hub with fake collectors.

#### Scenario: An agent loop test runs

- **WHEN** `internal/agent`'s loop is tested
- **THEN** it runs against an `httptest` hub with fake collectors

### Requirement: internal/e2e drives the whole system in one process

`internal/e2e` SHALL start a hub and an agent in one process, with fake collectors, and SHALL drive a report, a
diff, an event, a command and its result through the real HTTP path, and — in a second pass over the same
wiring, in the hosted mode — a sign-up, a plan limit, a lapse and the reopening.

It SHALL NOT run on GitHub; `make check` runs it with every other package (owner, 2026-11-09).

#### Scenario: The self-hosted end-to-end pass runs

- **WHEN** `internal/e2e` runs its first pass
- **THEN** a report, a diff, an event, a command and its result are driven through the real HTTP path between
  the in-process hub and agent

#### Scenario: The hosted-mode end-to-end pass runs

- **WHEN** `internal/e2e` runs its second pass over the same wiring in the hosted mode
- **THEN** a sign-up, a plan limit, a lapse and the reopening are driven through the real HTTP path

### Requirement: The hosted mode is tested in both modes at once, at every layer

The hosted mode SHALL be tested in both modes at once: `internal/hub/store` for the plan limit, the sign-up
transaction and the subscription's own scoping; `internal/hub/billing` for the event-to-row mapping, over a fake
`payments.Provider` rather than the adapter, whose parsing has its own tests; `internal/hub/api` for the webhook
(a really signed body, a redelivery, a wrong secret) and the 402 both doors answer; `internal/hub/web` for
sign-up, the billing page's roles and the lapsed banner; and `internal/hub/mcp` for `get_organization` answering
in each mode. Every one of those SHALL also assert the self-hosted half — no `/signup`, no limit, no route.

#### Scenario: A webhook body is wrongly signed

- **WHEN** `internal/hub/api`'s webhook test presents a body with a wrong secret
- **THEN** the webhook is refused

#### Scenario: A plan limit is reached

- **WHEN** an organization on a plan reaches its limit
- **THEN** both doors answer 402

#### Scenario: The self-hosted half is asserted alongside the hosted one

- **WHEN** any of the hosted-mode layers above is tested
- **THEN** the same test also asserts the self-hosted half has no `/signup`, no limit, and no route for it

### Requirement: The stream is tested at every layer it crosses

The stream SHALL have a test at every layer it crosses: the broker's fan-out, its drop of a watcher that stopped
reading and its four endings; the API's Server-Sent Events route relaying an agent's own chunked request and
ending when the last watcher lets go; the agent's tail stopping when the hub closes the stream; the SSH poller's
follow through the `sshtest` fixture, including a restart that still runs while a tail is open; a deploy whose
build log reaches a progress writer step by step and finishes anyway when that writer fails; the dashboard's
tail page; and one end-to-end step over the real HTTP path.

#### Scenario: A watcher stops reading

- **WHEN** a stream watcher stops reading
- **THEN** the broker drops it

#### Scenario: The last watcher lets go

- **WHEN** the last watcher of an agent's chunked stream lets go
- **THEN** the API's Server-Sent Events route ends

#### Scenario: The build log's progress writer fails

- **WHEN** a deploy's progress writer fails partway through the build log
- **THEN** the build still finishes

### Requirement: The web terminal is tested at each of those layers too

The web terminal SHALL be tested at each of the stream's layers too, with a fake program in place of `script`:
the escape filter as a table including sequences cut in half by a chunk boundary; `Service` for the token and
the viewer both refused, the command and its spec, the input channel and its second reader, the output held for
the first watcher, and each of the three limits reached by moving the fixture's own clock; the agent's own
both-ways path against an `httptest` hub; `internal/collect` for the exact `script` argv and a Docker exec whose
hijacked stream is answered by an `httptest` server; the dashboard's page, its input and its buttons behind a
session; and one end-to-end step where a person opens a shell, types a line, sees it echoed and closes it.

#### Scenario: An escape sequence is split across a chunk boundary

- **WHEN** an escape sequence arrives cut in half by a chunk boundary
- **THEN** the escape filter still handles it correctly

#### Scenario: A token or a viewer opens a web terminal

- **WHEN** a token or a viewer attempts to open a web terminal
- **THEN** `Service` refuses both

#### Scenario: A web terminal limit is reached

- **WHEN** the fixture clock is moved past one of the three web terminal limits
- **THEN** that limit is reached and enforced

### Requirement: A new endpoint or tool ships with a client-shaped test

A new endpoint or tool SHALL ship with a test that drives it the way a client would: through `Run` for the CLI,
over `httptest` for the API, through the SDK's in-memory transport for MCP. `internal/e2e` drives the whole
system in one process and grows with each capability.

#### Scenario: A new tool is added

- **WHEN** a new MCP tool is added
- **THEN** it ships with a test that calls it through the SDK's in-memory transport

#### Scenario: A new endpoint is added

- **WHEN** a new API endpoint is added
- **THEN** it ships with a test that drives it over `httptest`

#### Scenario: A new CLI command is added

- **WHEN** a new CLI command is added
- **THEN** it ships with a test that drives it through `Run`

### Requirement: Tests hash passwords at a lowered cost set once by storetest.Main

`storetest.Main` SHALL call `store.UseTestPasswordCost` before any test runs, which SHALL lower the PBKDF2 count
new password hashes are made with from 600 000 to 1 000 for the rest of the test binary.
`store.UseTestPasswordCost` SHALL panic when `testing.Testing()` reports the process is not a test binary, so a
hub always hashes at 600 000. The decoy hash a sign-in for an unknown email is checked against SHALL carry the
current count, so it costs what a real sign-in costs at either. A hash SHALL verify whatever count it was made
with, because the count is stored with it.

A production-cost hash under `-race` takes seconds on a CI runner, and every account a test creates or signs in
with pays it; at that cost the hash, not the behaviour under test, decided how long the suite took.

#### Scenario: A test binary hashes cheaply
- **WHEN** a store-backed test creates a user
- **THEN** the stored hash starts `pbkdf2-sha256$1000$`

#### Scenario: A hub cannot be built to hash cheaply
- **WHEN** `store.UseTestPasswordCost` is called outside a test binary
- **THEN** it panics, and new hashes stay at 600 000 iterations

#### Scenario: A production-cost hash verifies in a test binary
- **WHEN** a hash made at 600 000 iterations is checked while the test binary hashes at 1 000
- **THEN** the right password verifies and a wrong one does not

### Requirement: Each store-backed test gets a fresh database

Every package that needs a store SHALL get one from `storetest.Open(t)`: a fresh database created for the test
on a PostgreSQL 19 server and dropped afterwards. The server SHALL be `MACHINATOR_TEST_DATABASE_URL` when set
(`make check` sets it to a container of the tree's own), else a Docker container named `machinator-test-postgres`
that `storetest.Main` starts once and leaves running. A container of that name on another image SHALL be refused,
naming the command that removes it.

#### Scenario: The gate's server

- **WHEN** `MACHINATOR_TEST_DATABASE_URL` is set
- **THEN** `storetest.Open(t)` creates the test's fresh database on that server and drops it afterwards

#### Scenario: A package run with no server named

- **WHEN** `MACHINATOR_TEST_DATABASE_URL` is not set
- **THEN** `storetest.Main` starts the `machinator-test-postgres` Docker container once, leaves it running, and
  `storetest.Open(t)` creates the test's fresh database on it
