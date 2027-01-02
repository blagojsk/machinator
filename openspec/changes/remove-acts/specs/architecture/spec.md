## ADDED Requirements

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

## MODIFIED Requirements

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

### Requirement: Each organization's encryption key is derived, not stored

The system SHALL derive a key per organization with HKDF-SHA256 over one master key and the organization id,
with the organization id also the AEAD's additional data.

A key per organization would be a table of keys to protect; deriving them means the environment carries one
secret and a ciphertext still cannot be moved between tenants. Where the master key comes from is in the `security`
spec.

#### Scenario: A ciphertext cannot be moved between organizations
- **WHEN** a ciphertext encrypted for one organization is placed under another organization's row
- **THEN** it cannot be decrypted, since the organization id is the AEAD's additional data

## REMOVED Requirements

### Requirement: The hub's own reverse proxy is distinct from the proxy it drives on hosts

**Reason**: machinator only monitors; the proxy on a host goes.

**Migration**: none. A proxy an earlier release started keeps running and is its owner's.

### Requirement: SSH mode refuses deploys, rollbacks and self-updates outright

**Reason**: machinator only monitors; no host is asked for one, in either mode.

**Migration**: none.

### Requirement: A web terminal is two outbound requests, one each way, and is for people only

**Reason**: machinator only monitors; the web terminal goes.

**Migration**: none.

### Requirement: Every variable's value is encrypted, secret or not

**Reason**: machinator only monitors; variables go, and no value is written or read.

**Migration**: none. Stored values stay sealed (`security` spec).

### Requirement: Secret redaction lives in the store, not in handlers

**Reason**: machinator only monitors; variables go, and `ListVariables` and `ResolveVariables` with them.

**Migration**: none.

### Requirement: A deployment's own row is its queue

**Reason**: machinator only monitors; deploys go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The webhook hook secret is sealed, not hashed

**Reason**: machinator only monitors; the deploy webhooks go.

**Migration**: none. A stored hook secret stays sealed (`security` spec).

### Requirement: A rollback pins digests instead of re-running the old deploy

**Reason**: machinator only monitors; rollbacks go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A managed database is created through the deploy path

**Reason**: machinator only monitors; managed databases go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A verified restore is the same run as a restore

**Reason**: machinator only monitors; managed databases and their backups go.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Deploys target single hosts, not a Swarm cluster

**Reason**: machinator only monitors; deploys go.

**Migration**: none.

### Requirement: SSH mode's transport and credential differ from agent mode

**Reason**: its scenario of a restart is gone.

**Migration**: "SSH mode differs from agent mode in transport and credential" takes its place.

### Requirement: Actions are a closed vocabulary

**Reason**: an AI agent restarts nothing any more.

**Migration**: "Commands are a closed vocabulary that only reads logs" takes its place.
