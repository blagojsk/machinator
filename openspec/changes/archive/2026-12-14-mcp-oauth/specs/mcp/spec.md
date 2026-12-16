## MODIFIED Requirements

### Requirement: Client configuration uses the same bearer token as the API
Once a token exists, a client SHALL be configured with that bearer token against `/mcp`:

```bash
claude mcp add --transport http machinator https://hub.example.com/mcp --header "Authorization: Bearer <token>"
```

Codex CLI MUST take the same URL and header under `[mcp_servers.machinator]` in `~/.codex/config.toml`;
Antigravity CLI under `serverUrl` and `headers` in `.agents/mcp_config.json`.

A client that cannot be handed a token SHALL have a second way in and no third: it points at `/mcp`, reads the
challenge on the 401, discovers the authorization server, registers itself, sends a person to consent, and
exchanges a code for a token of exactly the kind above. See the `mcp-oauth` spec. Both ways SHALL arrive at
the same place — an organization-scoped token carrying `read`, `act` or both — so nothing downstream of
authentication knows which way a caller came, and the tool catalogue, the scope checks and the `action` events
are the same either way.

#### Scenario: The same token configures every client
- **WHEN** an operator configures Claude Code, Codex CLI or Antigravity CLI against `/mcp`
- **THEN** each uses the same bearer token, carried as an `Authorization: Bearer <token>` header (or its
  client's equivalent field), against the same `/mcp` URL

#### Scenario: A client that was handed no token discovers how to get one
- **WHEN** a client reaches `/mcp` with no credential and the hub has a public URL configured
- **THEN** the 401 names where its protected resource metadata lives, and the client follows it to the
  authorization server rather than being told only that it is unauthorized

#### Scenario: A tool call is checked the same way however its token was issued
- **WHEN** a tool is called with a token a person consented to and with one `machinator token create` printed
- **THEN** the catalogue is the same, the scope check is the same check, and the `action` event has the same
  form, its actor the token's name
- **AND** the two differ only in what the `mcp-oauth` spec bounds: the projects the consented token reaches
  and whether it still carries `act`, both read from the member who gave it
