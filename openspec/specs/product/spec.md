# The product

## Purpose

Machinator is application monitoring for a fleet of VPSes, built so that AI agents are first-class operators
alongside people. This capability states what the product is, the direction it takes, and the business model that
funds it.

## Requirements

### Requirement: Machinator is application monitoring for a fleet of VPSes with one binary playing every role

The system SHALL monitor a fleet of VPSes through an agent on each host that reports what runs there —
systemd units, Docker containers, host metrics — to a hub, which keeps the history, detects state changes,
runs HTTP uptime checks, raises alerts, and exposes everything three ways: an HTTP API, an MCP endpoint, and a
dashboard. One binary SHALL play every role: `machinator hub`, `machinator agent`, and the management
subcommands.

#### Scenario: An agent reports what runs on its host
- **WHEN** an agent runs on a host
- **THEN** it reports systemd units, Docker containers and host metrics to the hub

#### Scenario: The hub exposes the fleet three ways
- **WHEN** the hub has ingested what its agents report
- **THEN** it exposes the fleet through an HTTP API, an MCP endpoint, and a dashboard

### Requirement: Self-hosting is free forever and the source is open

The source SHALL be open and self-hosting SHALL be free, forever. Buy Me a Coffee SHALL be the only
sponsorship channel: `.github/FUNDING.yml` and the README SHALL name it (`blagojsk`), and neither SHALL carry a
GitHub Sponsors or Patreon link.

The business model is the incumbents', at lower prices.

#### Scenario: An operator self-hosts without a license fee
- **WHEN** an operator installs and runs machinator on their own infrastructure
- **THEN** no license fee applies, indefinitely

#### Scenario: Sponsorship names one channel
- **WHEN** `.github/FUNDING.yml` and the README's support section are read
- **THEN** both name Buy Me a Coffee with the handle `blagojsk` and no other sponsorship channel

### Requirement: The paid product is one shared, multi-tenant hosted hub, billed by organization

The paid product SHALL be the hosted hub: one shared, multi-tenant hub in which every customer is an
organization, with sign-up, plans and billing in the hub itself and switched on only where configured, so the
price can sit under the incumbents' hosted offers while covering the fleet sizes it targets.

That mode exists — see the hosted-mode spec — and takes no money until the change `verify-agentaos-adapter` has
settled the payment adapter against a real account.

#### Scenario: Hosted-mode billing stays off until configured
- **WHEN** the hub is not configured to run in hosted mode
- **THEN** sign-up, plans and billing stay switched off

### Requirement: The whole product, hosted mode included, is one open repository under Apache 2.0

The system SHALL ship as one repository, fully open, under Apache 2.0, the hosted mode included; only the
marketing site SHALL live elsewhere. The repository SHALL go public when Blagoj decides, not on a milestone.

#### Scenario: Repository visibility is a deliberate decision, not a milestone trigger
- **WHEN** deciding whether to make the repository public
- **THEN** the decision rests with Blagoj alone
- **AND** no milestone by itself triggers publication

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
