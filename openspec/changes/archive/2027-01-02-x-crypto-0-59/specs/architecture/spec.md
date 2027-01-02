## MODIFIED Requirements

### Requirement: SSH mode's transport and credential differ from agent mode

What differs in SSH mode SHALL be the transport and the credential: the host SHALL present no token, the hub
SHALL authenticate with a key it reads from its own filesystem, and the host's public key SHALL be pinned on
first contact. Commands SHALL NOT wait for a poll in SSH mode — the connection is already open, so a restart
runs at once. No port SHALL be opened on the hub either: it connects out, exactly as the agent does in the
other direction. A DSA (`ssh-dss`) key SHALL be refused, as the hub's own key and as a host's.

#### Scenario: A DSA key is refused
- **WHEN** the key file named for an SSH host holds a DSA key
- **THEN** the hub does not connect, and its error names the host and the file

#### Scenario: The hub authenticates to an SSH host with a pinned key
- **WHEN** the hub reaches a host over SSH mode
- **THEN** it authenticates with a key it reads from its own filesystem, not a token
- **AND** the host's public key was pinned on first contact

#### Scenario: An SSH-mode restart runs at once
- **WHEN** a restart command is issued to an SSH-mode host
- **THEN** it runs at once, since the SSH connection is already open rather than waiting for a poll

### Requirement: The dependency and library table is the authority on versions and sources

The system's libraries SHALL be exactly those recorded in this table, at these versions, from these sources:

| Coordinate | Version | Source | Status |
| --- | --- | --- | --- |
| Go toolchain | 1.27 | go.dev | `go.mod` |
| PostgreSQL (server) | 19 | every environment | consumed — the store |
| `github.com/jackc/pgx/v5` | 5.11.0 | proxy.golang.org | consumed — `internal/hub/store` |
| `github.com/modelcontextprotocol/go-sdk` | 1.8.0 | proxy.golang.org | consumed — `internal/hub/mcp` |
| `golang.org/x/crypto` | 0.59.0 | proxy.golang.org | consumed — `internal/hub/sshmode` and `internal/tunnel` |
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
