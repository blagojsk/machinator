# The product

## Purpose

Machinator is application monitoring for a fleet of VPSes, built so that AI agents are first-class operators
alongside people. This capability states what the product is, the stance it takes against the self-hosted
platform-as-a-service incumbents, and the business model that funds it.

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

### Requirement: Machinator's direction is to win on structure against the self-hosted platform-as-a-service incumbents

The system SHALL make every capability it exposes reachable by an AI operator through an MCP tool that checks a
scope and writes an event, with the deliberate exceptions — a streamed log, sealed configuration, a task's own
definition, a runbook approval and a person's second factor — named in the `mcp` spec and nowhere else, beside
the routes no API token can call and the capabilities already reachable through a tool that exists.

The reference point is the self-hosted platform-as-a-service as it exists today. Machinator does not chase its
breadth of one-click templates; it wins on structure: a control plane that is one static binary instead of a
framework stack with its own database, cache and websocket server, observability as the foundation rather than
an add-on, outbound agents rather than SSH-only push — with SSH as a second way in for the hosts that already
have it — and every capability reachable by an AI operator through a scope-checked, event-writing tool, the
thing an incumbent cannot retrofit.

What is built, each with a spec of its own: SSH mode, deploys, application runtime settings and scheduled
tasks, self-update, databases with backups, an OpenAPI document and remote CLI, the TLS-terminating proxy,
awareness of hosts other tools already manage, and AI operations — its reads, its threshold alert rules and
its runbooks behind a person's approval. Cloud provisioning, the Cloudflare tunnel and the hosted mode with
its payment adapter are built too, and none of the three has met a real account: each stays unverified until
`verify-cloud-providers`, `verify-cloudflare-tunnel` and `verify-agentaos-adapter` respectively settle it, and
the hosted mode takes no money before the last of those is done.

The order from here, with the one clause that puts each group where it is. **First what waits on nothing and
is small:** `publish-the-agent-image`, `send-invitation-emails`, `project-access`,
`two-factor`, `single-sign-on` and `mcp-parity` — unordered among themselves, except that
`send-invitation-emails` lands alongside `project-access`, which carries the page its link points at, and
`single-sign-on` lands after `two-factor`, which it has to agree with on a hub that requires a second factor.
**Then
monitoring depth**, which is what the product is for: `unit-and-container-lifecycle`, `compose-stacks`,
`application-health`, `engine-metrics` and `hub-backup`. **Then reach** — more hosts, more providers, more
ways in: `macos-agent`, `contabo-provider`, `provisioned-servers-in-projects`, `mcp-progress-and-resources`,
`mcp-oauth`, `preview-deployments` and `more-databases`. **Then what waits on a real account somebody has to
open:** `verify-agentaos-adapter`, `pay-per-host`, `verify-cloud-providers` and `verify-cloudflare-tunnel`,
and `security-hardening` beside them, because the key it moves guards real customers' secrets and there are
none of those until the first of the four has landed. **Last, deliberately:** `import-from-an-incumbent` and
`service-catalog`, both breadth, both cheap once everything above is solid and expensive before it.

The plan reaches every capability of the incumbents and goes past them: what is built, together with every
change named above, covers what they do today, and `import-from-an-incumbent` and `security-hardening` are
what they cannot.

#### Scenario: Every AI-operator capability carries a scope and an audit event
- **WHEN** an AI operator uses any capability the hub exposes
- **THEN** the capability requires a scope
- **AND** using it produces an audit event that names the actor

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
