# Architecture

## Purpose

This capability records machinator's topology — how the agent, the hub and SSH mode connect and share one
pipeline — the dependency list, and the design decisions on record, each with the reasoning that produced it
and, where a decision was revisited, whether it was PARKED (may return, under a stated condition) or CUT
(decided against, never re-proposed).

## Requirements

### Requirement: The agent connects outbound only and opens no port on the host

The agent SHALL connect outbound only: it posts a report every interval and holds a long-poll open for
commands. No port SHALL be opened on a host.

#### Scenario: An agent never listens
- **WHEN** the agent runs on a host
- **THEN** it opens no listening port
- **AND** it reaches the hub only by connecting out to post a report and hold a long-poll open for commands

### Requirement: Everything downstream of a report is transport-agnostic

Everything downstream of a report — ingest, diffing, events, the API, MCP and the dashboard — SHALL be
transport-agnostic, which is what lets SSH mode reuse all of it.

#### Scenario: The same pipeline serves both transports
- **WHEN** a report arrives, whether from an agent's outbound connection or from SSH mode
- **THEN** ingest, diffing, events, the API, MCP and the dashboard process it identically

### Requirement: The hub is the one process with state

The hub SHALL be the one process with state; a hub restart SHALL lose in-flight commands and nothing else.

#### Scenario: A hub restart loses only in-flight commands
- **WHEN** the hub process restarts
- **THEN** any in-flight commands are lost
- **AND** no other state is lost

### Requirement: TLS termination is the reverse proxy's job, not the hub's

TLS SHALL be the reverse proxy's job — the hub SHALL listen on plain HTTP and be put behind Caddy or nginx; the
agent's hub URL SHALL be `https://` in production.

#### Scenario: The hub speaks plain HTTP in production
- **WHEN** the hub is deployed in production
- **THEN** it listens on plain HTTP behind a reverse proxy that terminates TLS
- **AND** the agent is configured with an `https://` hub URL

### Requirement: SSH mode reverses only the connection direction and reuses the agent's pipeline

SSH mode SHALL be the second way to reach a host, and SHALL reverse only the direction: the hub SHALL hold one
SSH connection per SSH host and SHALL run the same collectors over it — the same `internal/collect` parsers,
reading through the seams the agent capability describes — so it produces the same report and hands it to the
same `Service.Ingest` the agent endpoint calls. Diffing, events, samples, alerting, retention and offline
detection SHALL therefore be shared, and nothing downstream of ingest SHALL know which mode a host is in;
`mode` on a host SHALL be the only thing that says.

#### Scenario: SSH mode produces the same report through the same ingest path
- **WHEN** a host is in SSH mode instead of agent mode
- **THEN** the hub builds its report with the same collectors and hands it to the same `Service.Ingest`

#### Scenario: Only the mode column reveals the transport
- **WHEN** inspecting how a host is reached
- **THEN** only the host's `mode` column says whether it is agent or SSH

### Requirement: Three external Go modules are the whole non-standard dependency list

The program SHALL import exactly three external Go modules: `pgx`, the official MCP SDK, and
`golang.org/x/crypto` for SSH mode's client. `go.mod` names a fourth, `golang.org/x/oauth2`, because the end-to-end
tests import it; the program links it only through the MCP SDK.

Docker's API is plain HTTP over a socket, systemd's CLI emits JSON, and an object store is three verbs and a
page of HMAC-SHA256, so none of them needs a client library; an SSH client is the one thing the standard
library does not have and nobody should write twice. The signature is the one of those three that cannot be
checked by reading it, which is why it is pinned to AWS's own published vectors.

#### Scenario: Docker and systemd are reached without a client library
- **WHEN** the system talks to Docker or to systemd
- **THEN** it uses `net/http` over Docker's socket and systemd's own CLI directly, without a client library

#### Scenario: The SSH signature is verified against published vectors
- **WHEN** the SSH client's signature logic is checked
- **THEN** it is pinned to AWS's own published vectors, since a signature cannot be verified by reading it

### Requirement: The dependency and library table is the authority on versions and sources

The system's libraries SHALL be exactly those recorded in this table, at these versions, from these sources:

| Coordinate | Version | Source | Status |
| --- | --- | --- | --- |
| Go toolchain | 1.27 | go.dev | `go.mod` |
| PostgreSQL (server) | 19 | every environment | consumed — the store |
| `github.com/jackc/pgx/v5` | 5.11.0 | proxy.golang.org | consumed — `internal/hub/store` |
| `github.com/modelcontextprotocol/go-sdk` | 1.8.0 | proxy.golang.org | consumed — `internal/hub/mcp` and `internal/hub/oauth` |
| `golang.org/x/crypto` | 0.59.0 | proxy.golang.org | consumed — `internal/hub/sshmode` |
| `golang.org/x/oauth2` | 0.35.0 | proxy.golang.org | tests only — `internal/e2e`; linked through the MCP SDK |
| HTMX | 2.0.10, vendored | jsDelivr, hash in `VENDOR.md` | consumed — the dashboard |
| uPlot | 1.6.32, vendored | jsDelivr, hash in `VENDOR.md` | consumed — the dashboard |

machinator consumes no libraries of the owner's other projects. `internal/payments` mirrors the Java payments adapter,
which is read as the wire reference and never linked — no row here, and nothing in `go.mod`.

#### Scenario: A new dependency is checked against this table
- **WHEN** a new dependency is proposed
- **THEN** it is weighed against this being the complete list of what the binary links

#### Scenario: The Java payments library is read, never linked
- **WHEN** `internal/payments` needs the payments wire behaviour
- **THEN** it mirrors the Java payments adapter as a reference rather than linking it as a Go module dependency

### Requirement: Agent mode came first; SSH mode is the second way to reach a host

SSH mode SHALL be built over the same collector seams as agent mode, so the agent and the hub build a report
with the same function and run a command with the same one.

Outbound-only agents need no keys on the hub and no open ports on the hosts, and a fleet view needs one place
with state. SSH mode is worth having for hosts already managed over SSH by other tools and costs little once
the collectors read through seams instead of paths, so it followed v0.1 as the second mode. The seams were cut
once, in `internal/collect`, and SSH mode is a transport and a poller over them — the agent and the hub build a
report with the same function and run a command with the same one, so the two modes cannot drift into two
answers about what a host is doing.

#### Scenario: Agent mode and SSH mode cannot disagree about a host
- **WHEN** the hub builds a report for an agent-mode host and for an SSH-mode host
- **THEN** both use the same function, so the two modes cannot drift into two answers about what a host is doing

### Requirement: A stream is one outbound request that the hub ends by closing the connection

A stream SHALL be one outbound request, and the hub SHALL end it by closing the connection. The agent SHALL
open nothing and SHALL listen on nothing: a stream SHALL be a chunked request body it writes into, exactly
like every other thing it says to the hub.

Ending it the other way took one discovery — `net/http`'s own client holds an early response back until the
request body it is still writing is finished, so answering alone never reaches the agent — and one line: the
answer carries `Connection: close`, the connection goes, and the agent's next write fails, which is the signal
its tail stops on. A long-lived stream's connection was never worth keeping anyway.

#### Scenario: The hub ends a stream with Connection: close
- **WHEN** the hub wants to end a live log stream
- **THEN** it answers with `Connection: close`
- **AND** the agent's next write fails, which is the signal its tail stops on

### Requirement: Commands travel by long-poll, not WebSocket

Commands SHALL travel by long-poll, not WebSocket.

It is plain HTTP end to end, survives every proxy, and costs no dependency; latency is bounded by the poll
wait.

#### Scenario: A command is delivered over a long-poll
- **WHEN** the hub delivers a command to an agent
- **THEN** it does so over a long-poll HTTP request, not a WebSocket

### Requirement: The store is PostgreSQL

The store SHALL be PostgreSQL, not SQLite. `Service` SHALL be the seam between the store and everything else.

Self-hosting needs a database, as the incumbents' do; in exchange the hub has no single-writer limit and
row-level security to enforce tenancy with. An embedded store is PARKED: a second `store` implementation on an
embedded database, so a one-host self-install needs no PostgreSQL. It waits because the people self-hosting a
fleet run a database already, and one dialect keeps the store simple. It reopens when the PostgreSQL
requirement measurably costs self-hosted adoption. Prerequisites (owner): none (Blagoj).

#### Scenario: The hub connects to PostgreSQL and migrates on start
- **WHEN** the hub starts with `MACHINATOR_DATABASE_URL` (or `--database-url`) set to a reachable PostgreSQL
  server
- **THEN** it opens a connection pool against that server and applies every migration `schema_migrations` has
  not yet recorded before serving any request

#### Scenario: The hub refuses to start without a reachable store
- **WHEN** `MACHINATOR_DATABASE_URL` is empty, or the URL it names cannot be connected to
- **THEN** the hub returns an error instead of serving — "--database-url is required" when the URL is missing,
  or a `store: connect` error wrapping what the connection attempt failed with

### Requirement: One hub serves many organizations

The hub SHALL be shared across many organizations rather than run as one hub process per customer.

A shared hub is what makes the hosted product one deployment and what lets teams inside one company share a
bill and a fleet; the alternative, a hub process per customer, was recorded and dropped. The cost is that every
query must be scoped, so scoping is structural — a handle built from the principal and row-level security
beneath it — never a filter remembered at each call site, which is where the incumbents' cross-tenant
advisories came from.

#### Scenario: Scoping is structural, not a remembered filter
- **WHEN** a query is scoped to an organization
- **THEN** it uses a handle built from the principal plus row-level security beneath it, never a filter
  remembered at each call site

### Requirement: The organization column lives on every tenant table directly

Every tenant table SHALL carry its own `org_id` column rather than reach its organization through a join.

`samples` and `check_results` could find their organization through their host or their check. Carrying the
column instead makes every policy a comparison on the row being read, keeps the planner out of it, and means a
new table is scoped by adding a column rather than by getting a join right.

#### Scenario: A new tenant table is scoped by a column
- **WHEN** a new tenant table is added
- **THEN** it is scoped by adding an `org_id` column, not by getting a join right

### Requirement: A scoped call runs inside its own transaction

Each organization-scoped call SHALL run inside its own transaction, since `SET LOCAL` needs one.

A session-level setting on a pooled connection would outlive the request that set it. The cost is a `BEGIN` and
a `COMMIT` around reads that used to be one statement, which a hub answering tens of requests a second does not
notice.

#### Scenario: SET LOCAL cannot outlive its request
- **WHEN** the store scopes a call to an organization with `SET LOCAL`
- **THEN** that call runs inside its own transaction, so the setting cannot outlive the request that set it

### Requirement: The dashboard authenticates with a session cookie, not a shared password

The dashboard SHALL authenticate a signed-in viewer with a session cookie rather than a shared password. Which
organization is being looked at SHALL be a second cookie rather than a column on the session, checked against
the viewer's memberships on every request. The session's lifetime SHALL be fixed in code at 30 days.

The dashboard now shows one organization's fleet, so it has to know who is looking; a password everyone shares
cannot. The organization cookie is a preference, and checking it against memberships on every request means it
can be wrong without being dangerous. No deployment has yet had a reason to disagree with the fixed 30 days,
and an unused setting is a setting to get wrong.

#### Scenario: A wrong organization cookie is wrong without being dangerous
- **WHEN** a request names an organization through its cookie
- **THEN** the hub checks that cookie against the viewer's memberships on every request

### Requirement: org_id is a new key added to the API's JSON, never a replacement

`org_id` SHALL be a new key in the API's JSON, on a host, a token and a check.

A key is added and never renamed or removed, and a client that reads its own organization back is better off
than one that has to infer it.

#### Scenario: A host, token or check response carries org_id
- **WHEN** the API returns a host, a token or a check
- **THEN** the response includes an `org_id` key

### Requirement: users.active is enforced today, though no command sets it yet

`users.active` SHALL be enforced — an inactive user SHALL NOT be able to sign in or hold a session — but no
command SHALL flip it yet.

It lands with the member management of a future capability, and the column is here so that the sign-in path is
written once.

#### Scenario: An inactive user cannot sign in or hold a session
- **WHEN** a user's `active` column is false
- **THEN** that user cannot sign in and cannot hold a session, even though no command yet exists to set the
  column

### Requirement: Each organization's encryption key is derived, not stored

The system SHALL derive a key per organization with HKDF-SHA256 over one master key and the organization id,
with the organization id also the AEAD's additional data.

A key per organization would be a table of keys to protect; deriving them means the environment carries one
secret and a ciphertext still cannot be moved between tenants. Where the master key comes from is in the `security`
spec.

#### Scenario: A ciphertext cannot be moved between organizations
- **WHEN** a ciphertext encrypted for one organization is placed under another organization's row
- **THEN** it cannot be decrypted, since the organization id is the AEAD's additional data

### Requirement: applications.hosts is stored as an array, not a join table

`applications.hosts` SHALL be an array column, not a join table.

The question asked of it is "what runs on this host?", which a GIN index answers directly; a join table would
be a second row to keep in step for a relation that is never queried from the other side with anything but a
host id.

#### Scenario: What-runs-on-this-host is answered by the array
- **WHEN** the system answers "what runs on this host?"
- **THEN** it queries the `applications.hosts` array through a GIN index, not a join table

### Requirement: One remote command per report, framed by a nonce

The gather script SHALL stream every file in one exec request, separated by a newline, sixteen random bytes and
a space, since a /proc file stats as zero bytes and nothing can be length-framed before it is read, and reading
it twice reads two moments.

The newline the script prints after a file is the separator's own first byte, so a file's bytes arrive exactly
as they are, the NULs in `/proc/<pid>/cmdline` included. One exec per file would be hundreds of round trips an
interval; `tar` and every line-oriented tool lose either the NULs or the framing. What the framing does not
remove is one `cat` per file on the remote host — three per process — which a host with hundreds of processes
spends a fraction of a core on for a fraction of a second, once an interval. A busybox shell has no builtin
that reads raw bytes, so the fork is the price of reading /proc at all without installing something.

#### Scenario: One exec request gathers every file for a report
- **WHEN** SSH mode gathers /proc files for one report
- **THEN** it runs one exec request that streams every file separated by a newline, sixteen random bytes and a
  space

#### Scenario: NULs in cmdline survive the framing
- **WHEN** a gathered file's bytes include NULs, as in `/proc/<pid>/cmdline`
- **THEN** the framing preserves them exactly

### Requirement: The dashboard is server-rendered with no build step

The dashboard SHALL be built with `html/template`, HTMX and uPlot: one language, no build step, one binary.

#### Scenario: The dashboard adds no build tooling
- **WHEN** the dashboard is built or changed
- **THEN** it uses `html/template`, HTMX and uPlot only, with no separate build step

### Requirement: The hub does not terminate TLS

The hub SHALL NOT terminate TLS.

Every VPS deployment already has a reverse proxy that terminates TLS well.

#### Scenario: TLS termination is left to the existing reverse proxy
- **WHEN** the hub is deployed
- **THEN** TLS termination is left to the reverse proxy already in front of every VPS deployment

### Requirement: Documentation is two prose files and the record

The repository SHALL keep two prose files, as the sibling repositories do: README.md for the people who install
it, and CLAUDE.md for the rules. The record SHALL live in `openspec/` — one spec per capability, one change per
piece of planned work — and CLAUDE.md SHALL point at the record rather than give a third account of it.

A public tool needs a README.

#### Scenario: A third prose file is not added
- **WHEN** documentation is added to the repository
- **THEN** it goes into README.md, CLAUDE.md, or a spec or change under `openspec/`, never a new prose file

### Requirement: SSH mode differs from agent mode in transport and credential

What differs in SSH mode SHALL be the transport and the credential: the host SHALL present no token, the hub
SHALL authenticate with a key it reads from its own filesystem, and the host's public key SHALL be pinned on
first contact. Commands SHALL NOT wait for a poll in SSH mode — the connection is already open, so a log is
read at once. No port SHALL be opened on the hub either: it connects out, exactly as the agent does in the
other direction. A DSA (`ssh-dss`) key SHALL be refused, as the hub's own key and as a host's.

#### Scenario: A DSA key is refused
- **WHEN** the key file named for an SSH host holds a DSA key
- **THEN** the hub does not connect, and its error names the host and the file

#### Scenario: The hub authenticates to an SSH host with a pinned key
- **WHEN** the hub reaches a host over SSH mode
- **THEN** it authenticates with a key it reads from its own filesystem, not a token
- **AND** the host's public key was pinned on first contact

#### Scenario: A log of an SSH-mode host is read at once
- **WHEN** a log is asked for on an SSH-mode host
- **THEN** it is read at once, since the SSH connection is already open rather than waiting for a poll

### Requirement: Commands are a closed vocabulary that only reads logs

An agent SHALL run the four log kinds and nothing else. A `run_command` tool or endpoint for AI agents and scripts
SHALL NOT exist.

A general `run_command` would make the hub a remote shell for whoever holds a token. Arbitrary commands are
CUT — decided against; never re-propose. It does not wait: it would turn any leaked token into a shell on every
host.

#### Scenario: An arbitrary-command proposal is rejected
- **WHEN** a tool or endpoint is proposed that would run an arbitrary command on a host
- **THEN** it is rejected, since arbitrary commands are CUT

#### Scenario: A command is sent to an agent
- **WHEN** a hub sends an agent a kind other than `unit_logs`, `container_logs`, `stream_unit_logs` and
  `stream_container_logs`
- **THEN** the agent refuses it
