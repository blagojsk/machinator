## MODIFIED Requirements

### Requirement: The dependency and library table is the authority on versions and sources

The system's libraries SHALL be exactly those recorded in this table, at these versions, from these sources:

| Coordinate | Version | Source | Status |
| --- | --- | --- | --- |
| Go toolchain | 1.27 | go.dev | `go.mod` |
| PostgreSQL (server) | 18 | every environment | consumed — the store |
| `github.com/jackc/pgx/v5` | 5.10.0 | proxy.golang.org | consumed — `internal/hub/store` |
| `github.com/modelcontextprotocol/go-sdk` | 1.7.0 | proxy.golang.org | consumed — `internal/hub/mcp` |
| `golang.org/x/crypto` | 0.56.0 | proxy.golang.org | consumed — `internal/hub/sshmode`, client and test server |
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
