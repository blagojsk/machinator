## ADDED Requirements

### Requirement: Certificate variables for the agent and the hub

The agent and the hub SHALL read these variables, each with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_CERTS` | `--certs` | empty | comma-separated `name[@host:port]` entries; each is looked up hourly, a failed one every five minutes |
| `MACHINATOR_HUB_CERT_WARN` | `--cert-warn` | `336h` | how long before `not_after` a certificate raises `cert_expiring` |

An entry whose name is not a DNS name with a dot (an IP address is not one), whose address does not parse as
`host:port` with a numeric port, or whose name another entry already lists SHALL refuse to start the agent,
naming the entry.

#### Scenario: A bad entry
- **WHEN** the agent starts with `MACHINATOR_AGENT_CERTS=shop.example.com@127.0.0.1`
- **THEN** it exits with a usage error naming `shop.example.com@127.0.0.1`
