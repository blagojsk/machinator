## MODIFIED Requirements

### Requirement: AI agents are first-class operators over the hub's MCP endpoint

Claude Code, Codex CLI and Antigravity CLI SHALL connect to the hub's `/mcp` endpoint over streamable HTTP with a bearer
token and get tools to read the fleet and, with the `act` scope, to change what the hub itself keeps: its checks, alert
rules, routes and snoozes among them. No tool SHALL change a host (see the `monitor-only` spec). Every change SHALL be
an event that names the token that made it.

#### Scenario: A token with the act scope changes what the hub keeps
- **WHEN** a token with the `act` scope snoozes a host
- **THEN** the snooze is stored and an event names the token

#### Scenario: A token with the act scope restarts a unit or a container
- **WHEN** a token with the `act` scope calls a tool that restarts a unit or a container
- **THEN** the tool answers `refused: machinator only monitors` and nothing reaches the host
