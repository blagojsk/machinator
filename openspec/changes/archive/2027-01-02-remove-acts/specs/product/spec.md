## ADDED Requirements

### Requirement: AI agents are first-class readers of the fleet over the hub's MCP endpoint

Claude Code, Codex CLI and Antigravity CLI SHALL connect to the hub's `/mcp` endpoint over streamable HTTP with a bearer
token and get tools to read the fleet and, with the `act` scope, to change what the hub itself keeps: its checks, alert
rules, routes and snoozes among them. No tool SHALL change a host (see the `monitor-only` spec). Every change SHALL be
an event that names the token that made it.

#### Scenario: A token with the act scope changes what the hub keeps
- **WHEN** a token with the `act` scope snoozes a host
- **THEN** the snooze is stored and an event names the token

#### Scenario: A token with the act scope asks for a restart
- **WHEN** a token with the `act` scope calls `restart_unit`
- **THEN** it is an unknown tool, and nothing reaches the host

### Requirement: Machinator's direction is depth of monitoring, all of it reachable by an AI operator

The system SHALL make every capability it exposes reachable by an AI operator through an MCP tool that checks a
scope, and SHALL write an event for every change one makes, with the deliberate exceptions named in the `mcp` spec and
nowhere else, beside the routes no API token can call and the capabilities already reachable through a tool that
exists.

Machinator wins on structure: a control plane that is one static binary, observability as the foundation, outbound
agents, with SSH as a second way in for the hosts that already have it, and every capability reachable through a
scope-checked tool. It deploys nothing and manages nothing on a host (`monitor-only` spec).

The hosted mode with its payment adapter is built and has not met a real account: it takes no money before
`verify-agentaos-adapter` has settled it. What is planned is in `openspec/changes`.

#### Scenario: Every AI-operator capability carries a scope and an audit event
- **WHEN** an AI operator uses a capability the hub exposes
- **THEN** the capability requires a scope
- **AND** using it to change what the hub keeps produces an audit event that names the actor

## REMOVED Requirements

### Requirement: AI agents are first-class operators over the hub's MCP endpoint

**Reason**: the restart tools are gone, and its scenario with them.

**Migration**: "AI agents are first-class readers of the fleet over the hub's MCP endpoint" takes its place.

### Requirement: Machinator's direction is to win on structure against the self-hosted platform-as-a-service incumbents

**Reason**: it lists deploys, databases, a proxy, tunnels and cloud servers, which are gone, and an order of
work that is done or dropped.

**Migration**: "Machinator's direction is depth of monitoring, all of it reachable by an AI operator" takes its place.
