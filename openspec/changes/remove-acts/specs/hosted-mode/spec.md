## ADDED Requirements

### Requirement: A lapsed subscription disables the organization and keeps its data

A subscription that expires, exhausts dunning, or reaches the end of a period it was cancelled at SHALL disable the
organization; it SHALL never delete it. `disabled_at` SHALL be set, `/api/*`, `/api/agent/*` and `/mcp` SHALL answer
402 for its credentials, and the data SHALL be kept. An SSH host presents no credential at all, so there is no door
for the gate to sit behind: `SSHHostsAcrossOrganizations` SHALL exclude a disabled organization's hosts at the query
itself, and `sshmode.Poller`'s reload loop SHALL read that list on its own schedule, so a lapse SHALL simply stop the
hosts from being seen — their connections closed exactly as a removed host's would be — and reactivating the
organization SHALL let the next reload find them again. The dashboard SHALL NOT be gated: every page SHALL still
render and SHALL carry a banner linking to billing, because a customer has to be able to sign in and pay. A payment
that succeeds afterwards SHALL clear `disabled_at` on its own.

#### Scenario: A lapsed organization's API and MCP credentials answer 402
- **WHEN** an organization's subscription lapses and `disabled_at` is set
- **THEN** `/api/*`, `/api/agent/*` and `/mcp` answer 402 for that organization's credentials
- **AND** the organization's data is kept, not deleted

#### Scenario: A lapse stops an SSH host from being seen without a credential check
- **WHEN** an organization with an SSH host lapses
- **THEN** `SSHHostsAcrossOrganizations` excludes that organization's hosts
- **AND** the poller's reload loop closes those connections, the same as a removed host's

#### Scenario: The dashboard stays reachable during a lapse
- **WHEN** a disabled organization's owner signs in to the dashboard
- **THEN** every page still renders, carrying a banner that links to billing

#### Scenario: A later payment clears the disabled flag
- **WHEN** a disabled organization's subscription is paid successfully afterward
- **THEN** `disabled_at` is cleared

### Requirement: Hosted-mode payments settings

`MACHINATOR_HUB_PAYMENTS_PROVIDER` (`agentaos`, the only value; empty in the hosted mode means checkout is disabled
and the pages say so, which is how the mode is run before an account exists), `MACHINATOR_HUB_AGENTAOS_KEY`,
`MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` and `MACHINATOR_HUB_AGENTAOS_URL` SHALL all be in the Profiles table, in
`deploy/hub.env.example` and in `deploy/compose.env.example` — see the `configuration` spec. Checkout SHALL read
`MACHINATOR_HUB_PUBLIC_URL`, the setting OAuth and single sign-on read: it is this hub's own address, and neither a
request nor a provider callback should be trusted to state it. No provider key SHALL ever be logged.

#### Scenario: An empty payments provider disables checkout before an account exists
- **WHEN** `MACHINATOR_HUB_PAYMENTS_PROVIDER` is empty in a hosted hub
- **THEN** checkout is disabled
- **AND** the billing pages say so

#### Scenario: The callback URL comes from the hub's public URL
- **WHEN** checkout builds its callback URL
- **THEN** it starts with the value of `MACHINATOR_HUB_PUBLIC_URL`

## REMOVED Requirements

### Requirement: A lapsed subscription disables the organization without deleting data

**Reason**: the deploy hook that had a check of its own is gone.

**Migration**: "A lapsed subscription disables the organization and keeps its data" takes its place.

### Requirement: Hosted-mode payments configuration

**Reason**: the cloud provisioning it shared the public URL with is gone.

**Migration**: "Hosted-mode payments settings" takes its place.
