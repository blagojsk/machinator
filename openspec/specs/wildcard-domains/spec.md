# Wildcard domains and instant addresses

## Purpose

A wildcard domain lets every application deployed to one host get a served address automatically, with no DNS record
and no domain to type by hand for each application.

## Requirements

### Requirement: A wildcard domain is a property of one host, set by a plain write

A wildcard domain SHALL be a property of one host, `hosts.wildcard_domain` — not of the hub, and not of an
application: whichever DNS name the operator has pointed a `*.` record at that machine. Setting it SHALL be a plain
write; it SHALL ask Caddy for nothing and touch no certificate on its own.

What it changes SHALL be what every application deployed to that host gets automatically, and, unlike an operator's
own domain, machinator SHALL NOT have to be told about a DNS record it did not create — the wildcard is the promise
that `*.<wildcard_domain>` already resolves to the host, made once, and every label under it is free from then on.

Setting a host's wildcard domain SHALL NOT be retroactive: an application already running there SHALL get its address
at its next deploy, not the moment the wildcard is set — nothing walks the host's existing applications to backfill
one.

#### Scenario: A wildcard domain is set on a host with running applications
- **WHEN** a host's wildcard domain is set while applications are already running on it
- **THEN** none of those already-running applications SHALL get an instant address immediately
- **AND** each SHALL get one only at its next deploy

### Requirement: An instant address gets an ordinary certificate; there is no wildcard certificate

There SHALL be no DNS challenge of its own for a wildcard domain, and no wildcard certificate. An instant address
SHALL be a domain row like any other, and `internal/proxy` SHALL render it into the Caddyfile the same way; Caddy
SHALL ask its certificate authority for that one hostname over ordinary HTTP-01, exactly as it would for a domain an
operator typed by hand.

What the wildcard buys SHALL NOT be the certificate — one is never issued for `*.host1.example.com` itself — but
never having to add a DNS record again: every application gets a name already covered by the one record the operator
made when the wildcard was set.

#### Scenario: An application deploys to a wildcard host
- **WHEN** an application's instant address is created on a wildcard host
- **THEN** Caddy SHALL request an ordinary HTTP-01 certificate for that one hostname
- **AND** no wildcard certificate SHALL be requested for the host's wildcard domain itself

### Requirement: An application gets its instant address the moment a deploy to a wildcard host succeeds

An application SHALL get its instant address the moment a deployment to a wildcard host succeeds —
`ensureInstantDomain`, called from `finishDeployment` right beside the route-set resend a successful deploy already
triggers.

The domain SHALL be `<application>-<environment>.<the host's wildcard domain>`. `model.InstantLabel` SHALL lower-case
both names, collapse every run of characters outside `a-z0-9` to one hyphen, trim a leading or trailing hyphen from
each, and join them as one DNS label — the wildcard already supplies every label after it — truncating the
environment first and, only if the application alone overruns it, the application too, to the 63 characters a DNS
label allows.

It SHALL proxy to the application's own name on port 80, the same single-service, single-public-port assumption
`--port 80` nudges an operator's own domain toward: nothing here inspects a compose file to find what it actually
listens on.

A preview (the `preview-deployments` capability) SHALL get its address the same way and under the same label
rule, so a pull request preview of `web` is served at `web-pr-<number>-preview.<wildcard domain>`. What it
proxies to SHALL be taken from its base application, because a compose file names its services whatever the
application is called: the port SHALL be the port of the base application's primary domain when it has one
that is not a redirect, and 80 otherwise; the service SHALL be, for a `compose` preview, that domain's service
or else the base application's name, and for every other kind the preview's own name. A preview SHALL NOT
take a name another application already holds on that host: the row SHALL be left as it is and the preview's
`last_error` SHALL read `the address is already used on the preview host`.

The call SHALL be idempotent — a second deploy that finds the row already there changes nothing — and SHALL do
nothing at all for a host with no wildcard domain, or for an application whose name is not a valid compose service.

#### Scenario: A deploy to a wildcard host succeeds
- **WHEN** a deployment of an application to a host with a wildcard domain succeeds
- **THEN** `ensureInstantDomain` SHALL create the domain `<application>-<environment>.<wildcard domain>`
- **AND** the domain SHALL proxy to the application's own name on port 80

#### Scenario: A second successful deploy to the same wildcard host
- **WHEN** a second deployment succeeds for an application that already has an instant address
- **THEN** `ensureInstantDomain` SHALL make no change

#### Scenario: A deploy succeeds on a host with no wildcard domain
- **WHEN** a deployment succeeds on a host that has no wildcard domain set
- **THEN** no instant address SHALL be created

#### Scenario: A compose preview's first deploy succeeds
- **WHEN** the first deployment of the preview `web-pr-12` succeeds, its base `web` being a `compose` application
  whose primary domain proxies to the service `frontend` on port 3000
- **THEN** the domain `web-pr-12-preview.<wildcard domain>` SHALL be created
- **AND** it SHALL proxy to the service `frontend` on port 3000

#### Scenario: Two projects preview the same application name and number on one host
- **WHEN** a preview's instant address is already a domain of another application on the preview host
- **THEN** that domain SHALL be left unchanged
- **AND** the preview SHALL have no address and its `last_error` SHALL say the address is already used

#### Scenario: A dockerfile preview's first deploy succeeds
- **WHEN** the first deployment of the preview `api-pr-7` succeeds, its base being a `dockerfile` application
  with no domain of its own
- **THEN** its instant address SHALL proxy to the service `api-pr-7` on port 80

### Requirement: A custom domain takes over as primary only when the application's domains were all instant

`SetDomain` SHALL promote a newly-set domain to primary, and demote every instant domain of that application that was
primary, exactly when the application's existing domains, if it has any, are all instant — an application's first
domain of its own.

An application that already carries a real domain when a wildcard is set later SHALL keep whatever was primary before:
`ensureInstantDomain` SHALL only start a new instant row off primary when nothing of the application's is primary yet,
and SHALL never touch another domain's own flag.

Which domain is primary SHALL NOT change how a request is routed; it is only what a listing and the dashboard show
first.

#### Scenario: A custom domain is set for an application that only has instant addresses
- **WHEN** a custom domain is set for an application whose only existing domains are all instant
- **THEN** the new domain SHALL become primary
- **AND** every instant domain of that application that was primary SHALL be demoted

#### Scenario: A wildcard is set after an application already has a custom domain
- **WHEN** an application already has a non-instant domain and a wildcard is set on its host afterward
- **THEN** `ensureInstantDomain` SHALL NOT make the new instant domain primary
- **AND** SHALL NOT change which domain was already primary

### Requirement: Clearing or changing a host's wildcard domain removes the instant domains it had given out

Changing or clearing a host's wildcard domain SHALL remove the instant domains it had given out under the old one:
`RemoveInstantDomains` SHALL delete every row of that host with `instant` set, then send a route-set resend so the
host stops serving them. It SHALL remove nothing an operator set by hand: an instant row is the only kind this ever
touches.

An application redeployed afterward SHALL get a fresh instant address under whichever wildcard the host has by then,
or none if it now has none.

#### Scenario: A host's wildcard domain is cleared
- **WHEN** a host's wildcard domain is cleared or changed
- **THEN** `RemoveInstantDomains` SHALL delete every instant domain of that host
- **AND** the host SHALL be sent its route set again so it stops serving them
- **AND** no domain an operator set by hand SHALL be removed

### Requirement: A host's wildcard domain is exposed through the CLI, the API, and the proxy tool

`machinator host wildcard HOST <DOMAIN|->` and `GET`/`POST /api/hosts/{host}/wildcard`, `act` for the write, SHALL
read the domain whose wildcard a host answers under, or set or clear it — `-` and an empty string SHALL both mean
clear.

`enable_proxy`'s tool input SHALL gain an optional `wildcard`: a pointer, so a caller who leaves it out changes
nothing, an empty string clears it, and any other value sets it, all in the same call that turns the proxy on.

#### Scenario: An operator clears a host's wildcard domain via the CLI
- **WHEN** `machinator host wildcard HOST -` is run
- **THEN** the host's wildcard domain SHALL be cleared

#### Scenario: enable_proxy is called without the wildcard field
- **WHEN** `enable_proxy` is called with no `wildcard` field
- **THEN** the host's wildcard domain SHALL be left unchanged

#### Scenario: enable_proxy is called with an empty wildcard string
- **WHEN** `enable_proxy` is called with `wildcard` set to an empty string
- **THEN** the host's wildcard domain SHALL be cleared

### Requirement: Every domain listing marks whether a domain is instant

`list_domains` and every domain listing SHALL carry `instant` on each row. The host page's Applications table SHALL
gain an Address column: a link to the application's instant address, scheme included, once it has one, and `-` for one
that does not yet.

#### Scenario: An application has an instant address
- **WHEN** the host page's Applications table is rendered for an application that has an instant address
- **THEN** its Address column SHALL show a link to that address with its scheme

#### Scenario: An application has no instant address yet
- **WHEN** the host page's Applications table is rendered for an application with no instant address
- **THEN** its Address column SHALL show `-`
