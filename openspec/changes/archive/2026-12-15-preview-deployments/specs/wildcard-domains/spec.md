## MODIFIED Requirements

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
