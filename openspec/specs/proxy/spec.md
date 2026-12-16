# Proxy

## Purpose

A domain becomes a served address with a certificate nobody asked for. This capability describes how the hub keeps
domain configuration and drives one Caddy container per host to serve it, and how a route reaches an application's
containers on that host.

## Requirements

### Requirement: The hub sends a host its whole route set as one command, never a delta

The system SHALL let a domain become a served address with a certificate nobody asked for. Each host SHALL run one
Caddy container that the hub drives; the hub SHALL keep the domains and send the host its whole route set as one
`configure_proxy` command, exactly as a report is a snapshot and never a delta. The agent SHALL keep no state of its
own, so there is nothing to reconcile: the last snapshot a host received is the whole of what it serves, and a domain
the hub no longer knows about is gone after the next command rather than left in a file nobody is diffing.

#### Scenario: The hub removes a route by omitting it from the next snapshot
- **WHEN** the hub no longer knows about a domain that a host previously served
- **THEN** the next `configure_proxy` command SHALL omit that domain
- **AND** the host SHALL stop serving it after that command, with nothing left to reconcile against

### Requirement: The domains table and the host columns that support it

The store SHALL hold domain configuration in a `domains` table:

| Table | Holds |
|---|---|
| `domains` | id (8 hex), org_id, application_id, host_id, domain, service, port, is_primary, redirect_to, tls, instant, created_at; unique on (host_id, domain) |

`hosts` SHALL gain `proxy_enabled` and `proxy_email`: the proxy is a property of one machine, because one host serves
every application that named a domain on it.

`domains.host_id` SHALL carry a foreign key, unlike `deployments.host_id`: a deployment is the record of what ran
where and must outlive the host, while a domain is configuration for a machine and means nothing once that machine is
gone.

The column SHALL be named `is_primary`, not `primary`, for the reason `deployments.commit_sha` is not `commit`:
PRIMARY is a reserved word and a column that needs quoting at every call site is the mistake waiting to happen.

`redirect_to` SHALL be a foreign key onto `domains` itself, `ON DELETE SET NULL`, so deleting the target leaves a
domain pointing nowhere rather than a domain that silently disappeared. Such a dangling redirect SHALL remain visible
in a listing, since the row stays, but `HostRoutes` SHALL leave it out of what a host is actually sent: it answers
nothing until it is repointed or removed, and sending it would fail the whole route set rather than the one row.

#### Scenario: A redirect's target is deleted
- **WHEN** a domain that another domain's `redirect_to` points at is deleted
- **THEN** the redirecting domain's `redirect_to` SHALL become NULL rather than the row disappearing
- **AND** the redirecting domain SHALL stay visible in a listing
- **AND** `HostRoutes` SHALL exclude the now-dangling redirect from what the host is sent

### Requirement: A redirect is a domain, not a field on one

The system SHALL model a redirect as a domain row: `old.example.com` answers **308** to its target and needs a
certificate of its own to do it. A redirect SHALL carry no service and no port; setting one on a domain that has a
service or port SHALL clear them.

`SetDomain` SHALL refuse a redirect that would point at itself, directly or through a chain of other redirects — A
to B to A is the same loop as A to A, just slower to hit.

A redirect target on a different host than the redirect itself SHALL be answered for: `HostRoutes` SHALL resolve
`model.ServeTLS` over the target's own domain and `tls` column into `ProxyRoute.RedirectTLS`, since an agent rendering
the 308 cannot see a host it does not run on and would otherwise have to guess the scheme from the target's name
alone.

#### Scenario: A redirect would loop back to itself
- **WHEN** `SetDomain` is asked to create a redirect that would point back at itself, directly or through a chain of
  other redirects
- **THEN** the request SHALL be refused

#### Scenario: A redirect targets a domain on another host
- **WHEN** a redirect's target domain is served on a different host than the redirect itself
- **THEN** `HostRoutes` SHALL resolve the target's scheme through `model.ServeTLS` over the target's own domain and
  `tls` column
- **AND** carry it as `ProxyRoute.RedirectTLS` so the redirecting host does not have to guess it

### Requirement: The agent renders the Caddyfile and manages the proxy container

`internal/proxy` SHALL be the agent's second executor, beside `internal/deploy` and for the same reason: a collector
reads what a host is and this changes it. It SHALL take a `Runner` and the deploy root, so a test can drive it with a
fake and no Docker.

Configuring the proxy SHALL:

1. Render `<deploy root>/proxy/Caddyfile` from the route set, sorted by domain so the same set is always the same
   bytes, in place and never through a rename — the container bind-mounts that one file, and a rename would give the
   path an inode the running container cannot see.
2. Run or reuse one container named `machinator-proxy` from `caddy:2-alpine`, ports 80 and 443, the named volume
   `machinator-proxy-data` on `/data`, and the Caddyfile mounted read-only at `/etc/caddy/Caddyfile`. A container
   whose image or Caddyfile mount is not the one this agent would give it SHALL be replaced rather than reused: both
   are fixed at creation and no reload can change them.
3. Run `docker network connect <compose project>_default machinator-proxy` for every application a route reaches,
   idempotently — the network SHALL be inspected first and joined only when the proxy is not already on it. That is
   what makes `reverse_proxy <service>:<port>` resolve, since compose gives every service a network alias of its own
   name. A network that does not exist yet SHALL be treated as a note and not a failure — the route set may name an
   application not yet deployed there, and Caddy answers 502 for it until it is.
4. Run `caddy reload` when the container was already running; a container this command created has read the file
   already.

Two known gaps in this scheme remain unfixed: a compose file that names its own network, overriding the
`<project>_default` this agent assumes, is read the same as one not deployed at all; and two applications on one host
whose compose files happen to give a service the same name are both reachable by that name once the proxy joins both
networks, so which one `<service>:<port>` resolves to is Docker's embedded DNS to decide and not this agent's.

`docker container inspect` failing for a reason other than the container not existing — the daemon unreachable, a
permission error, a canceled context — SHALL be treated as a failure of this step and of `host proxy disable`, never
read as the container being absent: the ordinary first run is `docker`'s own "No such container", and nothing else
answers for what is actually running.

#### Scenario: The proxy container's image or mount does not match what this agent would create
- **WHEN** a container named `machinator-proxy` already exists but its image or Caddyfile mount differs from what this
  agent would give it
- **THEN** the agent SHALL replace the container rather than reuse it

#### Scenario: A route names an application not yet deployed to the network
- **WHEN** the route set names an application whose compose network does not yet exist on the host
- **THEN** joining that network SHALL be treated as a note and not a failure
- **AND** Caddy SHALL answer 502 for that route until the network exists

#### Scenario: Docker container inspect fails for a reason other than absence
- **WHEN** `docker container inspect` fails with an error other than "No such container" — the daemon unreachable, a
  permission error, a canceled context
- **THEN** the step SHALL be treated as a failure
- **AND** SHALL NOT be read as the proxy container being absent

### Requirement: Caddy owns the certificates

The system SHALL ask Caddy for a domain and nothing more; Caddy SHALL obtain and hold the certificates itself. They
SHALL live on the named volume `machinator-proxy-data`, which outlives the container and survives the proxy being
turned off, so enabling it again resumes rather than asks a certificate authority for everything a second time.

#### Scenario: The proxy is disabled and re-enabled
- **WHEN** a host's proxy is disabled and later re-enabled
- **THEN** certificates already obtained SHALL still be available from the named volume
- **AND** the host SHALL NOT have to request them again from a certificate authority

### Requirement: A domain that cannot get a certificate is served over plain HTTP

A route with `tls` false, or on a domain no certificate authority could answer a challenge for, SHALL be served on
port 80. Not public SHALL mean: no dot at all, or an ending of `.local`, `.internal` or `.orb.local`. Asking for a
certificate that cannot be issued fails on every renewal rather than once, and a host serving nothing while it retries
is worse than one serving over HTTP.

Such a site SHALL be written `http://name`, which is Caddy's own way of saying "no automatic HTTPS for this one";
`auto_https off` SHALL go in the global options block only when nothing on the host is served over TLS, since it is
global and has no per-site form and a mix would turn certificates off for the sites that need them.

`model.ServeTLS` SHALL be the one rule that decides this, and the CLI and the dashboard SHALL state it through the
same function: both SHALL show a domain as served over `https` or `http` rather than echoing its `tls` column, so a
listing describes a site and not a row.

#### Scenario: A domain has no public DNS name
- **WHEN** a domain has no dot at all, or ends in `.local`, `.internal` or `.orb.local`
- **THEN** it SHALL be served on port 80 as `http://name`
- **AND** no certificate SHALL be requested for it

#### Scenario: Every domain on a host is non-public or has tls false
- **WHEN** nothing on a host is served over TLS
- **THEN** the rendered Caddyfile's global options block SHALL set `auto_https off`

### Requirement: A host needs the docker CLI to serve a proxy

The system SHALL require the `docker` CLI on a host to run the proxy, which a host that deploys already has. The
container agent (`Dockerfile.agent`) SHALL carry neither `docker` nor `git`, so it monitors but neither deploys nor
serves.

#### Scenario: The container agent is asked to serve a proxy
- **WHEN** a host running the container agent (`Dockerfile.agent`) is asked to configure a proxy
- **THEN** it SHALL be unable to do so, since it carries neither the `docker` CLI nor `git`

### Requirement: A configure_proxy result carries the Caddyfile's hash and its whole log

The result SHALL carry the Caddyfile's SHA-256 as `config_hash`, and the whole log — every command under the `$
command` line that produced it, exactly as a build log is. The hash SHALL be what says two hosts are serving the same
route set without shipping the file back.

#### Scenario: Two hosts are compared for the same route set
- **WHEN** an operator wants to know whether two hosts are serving the same route set
- **THEN** comparing each host's `config_hash` SHALL answer it without either Caddyfile being shipped back

### Requirement: Proxy configuration is an action, scoped, and reconfigures affected hosts on every relevant change

`Service.SetDomain`, `RemoveDomain`, `EnableProxy` and `DisableProxy` SHALL take `act`, write an `action` event naming
the actor, and then recompute that host's route set and send it. Reads SHALL be `Domains(app)`, `AllDomains()` — the
one the projects page makes for a whole fleet — `HostRoutes(host)` and `ProxyState(host)`.

A successful deploy or rollback on a proxy-enabled host SHALL send a route set too: a deploy replaces the containers
the proxy reaches and, the first time, creates the network it reaches them through.

A domain set on a host whose proxy is off SHALL be a row and nothing more; enabling the proxy later is what puts it
into service.

Deleting an application, an environment or a project SHALL take its domains with it through the foreign key rather
than through `RemoveDomain`; `DeleteApplication`, `DeleteEnvironment` and `DeleteProject` SHALL read the affected
domains first and send every host that served one of them its route set again once the delete has landed, so a host
does not keep serving what no longer exists indefinitely.

#### Scenario: An application is deleted while it has domains
- **WHEN** an application with one or more domains is deleted
- **THEN** its domains SHALL be deleted through the foreign key
- **AND** every host that served one of those domains SHALL be sent its route set again once the delete has landed

#### Scenario: A deploy succeeds on a proxy-enabled host
- **WHEN** a deploy or rollback succeeds on a host whose proxy is enabled
- **THEN** the hub SHALL send that host its route set again
- **AND**, the first time, create the network the proxy reaches the application's containers through

### Requirement: Nothing waits on an agent inside a proxy configuration request

Configuring a proxy SHALL pull an image the first time and ask for a certificate after that; a caller SHALL get its
row back before that work runs, and the outcome SHALL arrive as a `proxy_configured` (info) or `proxy_failed`
(critical) event. Neither SHALL be in the alerting vocabulary — like a deploy, this is an act that ended and not a
state that resolves itself — so `proxy_failed` reaches a channel through a route's minimum severity.

#### Scenario: A caller sets a domain
- **WHEN** a caller sets a domain on a proxy-enabled host
- **THEN** the call SHALL answer with the row before the host has necessarily finished configuring it
- **AND** the outcome SHALL be reported later as a `proxy_configured` or `proxy_failed` event

### Requirement: One host's proxy configurations are applied one at a time, in order

One host's configurations SHALL run one at a time, under a mutex per host held across the read as well as the send, so
that two changes in quick succession cannot be reordered by a race between two goroutines that carry no state of their
own. The timeout SHALL be taken from the lock rather than from when the goroutine was queued: one waiting behind
another has spent none of its own budget yet, and starting the clock earlier could hand it an already-expired context
the moment it got the lock, dropping the very change the lock exists to protect.

#### Scenario: Two changes to the same host's proxy arrive in quick succession
- **WHEN** two proxy configuration changes for the same host are made in quick succession
- **THEN** they SHALL be applied to the host in the order they were made, serialized by a per-host lock
- **AND** each change's command timeout SHALL begin when it acquires the lock, not when it was queued
