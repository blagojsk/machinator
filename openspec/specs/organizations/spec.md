# Organizations

## Purpose

An organization is the tenant: every host, token, check, event, alert, sample, unit, container, process,
listener, check result, channel and route belongs to exactly one, and nothing reaches from one into another.
This capability defines organizations, membership and roles, invitations, sessions, the platform operator, and
the row-level security that enforces the tenant boundary beneath every scoped query.

## Requirements

### Requirement: The organization, its members and their sessions are recorded in dedicated tables

The system SHALL record organizations, users, memberships, invitations, sessions, plans, billing events and hub
settings as follows:

| Table | Holds |
|---|---|
| `organizations` | id (8 hex), name (unique), created_at, plan_id (default `free`), disabled_at |
| `users` | id, email (unique, lower-cased), name, password_hash, is_admin, active, created_at |
| `memberships` | org_id, user_id, role (`owner`, `admin`, `operator`, `viewer`), created_at; primary key (org_id, user_id) |
| `invitations` | id, org_id, email, role, token_hash, expires_at, accepted_at |
| `sessions` | id, user_id, token_hash, expires_at, created_at, ip, user_agent |
| `plans` | id (slug), name, host_limit (0 = unlimited), price_minor, currency, provider_plan_ref, active, sort_order |
| `billing_events` | provider, event_id, handled_at; primary key (provider, event_id) |
| `hub_settings` | id (a boolean that can only be true), hosted, updated_at — one row, written by the hub at startup |

A user SHALL sign in to the dashboard and hold a role — owner, admin, operator or viewer — in each organization
they are a member of. `subscriptions` and `checkout_attempts` are tenant tables and live with the rest of them
in the store spec. `plans`, `billing_events` and `hub_settings` are not tenant tables: see the hosted-mode spec.

#### Scenario: A user holds a role per organization they belong to
- **WHEN** a user is a member of more than one organization
- **THEN** the user holds a role — owner, admin, operator or viewer — independently in each one

### Requirement: An SSH host is an ordinary, organization-scoped row

The system SHALL scope an SSH host like every other host: its `mode`, `ssh_address`, `ssh_user`, `ssh_port`,
`ssh_key_path` and `ssh_host_key` SHALL be columns on it, none of them a secret, and the SSH poller SHALL read
them only through `SSHHostsAcrossOrganizations` — named, like the tickers' own reads, so the one place it crosses
organizations is visible. Every report the SSH poller collects SHALL be written through the organization its
host belongs to.

#### Scenario: The SSH poller reads SSH hosts across every organization by a named method
- **WHEN** the SSH poller reloads its list of SSH hosts to poll
- **THEN** it reads them through `SSHHostsAcrossOrganizations`
- **AND** every report it collects is written through the organization the host belongs to

### Requirement: Tenancy is enforced twice, failing closed

The system SHALL enforce every tenant table's organization boundary twice: above the database, through
`Store.Org(id)`, the only handle those tables can be reached through, where every query it runs carries
`org_id = $n` in its own WHERE clause; beneath it, through PostgreSQL row-level security. Every tenant table
SHALL carry `org_id`, denormalised onto `samples`, `units`, `containers`, `processes`, `listeners` and
`check_results` as well, so that a policy is a comparison of one column on the row and never a join. Each of
those tables SHALL have `ROW LEVEL SECURITY` and `FORCE ROW LEVEL SECURITY` and one policy, the same expression
for `USING` and for `WITH CHECK`:

```sql
org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on'
```

`app.org_id` SHALL be set with `SET LOCAL` — as `set_config(..., true)`, so the organization is a parameter and
never interpolated — at the start of the transaction every scoped method runs in, and it therefore lives for
that one transaction and cannot leak onto the next borrower of a pooled connection. Unset, `current_setting`
yields NULL, `org_id = NULL` is NULL rather than true, and the table reads as empty: the policy fails closed,
which is what makes a forgotten WHERE clause a bug that returns nothing instead of a bug that returns everything.
`FORCE` is what makes the policies apply to the role that owns the tables, which on a self-hosted hub is the role
the hub connects as. A hub that connects as a superuser, or as a role with `BYPASSRLS`, is outside row-level
security by PostgreSQL's own rules and has only the first layer; the hub's database role SHALL be an ordinary
one.

#### Scenario: An unset organization parameter reads a tenant table as empty
- **WHEN** a query against a tenant table runs without `app.org_id` set for the transaction
- **THEN** the row-level security policy evaluates to false for every row
- **AND** the query reads back no rows rather than every organization's rows

### Requirement: The hub refuses to start under a database role that would bypass row-level security

The system SHALL check its own database role at startup: `Store.CheckRoleSecurity` SHALL query `pg_roles` for
`current_user` and refuse to start when it is a superuser or carries `BYPASSRLS`, naming which.
`MACHINATOR_HUB_ALLOW_BYPASSRLS=1` SHALL be the one override, for a development database whose only role is its
own superuser.

#### Scenario: The hub refuses to start as a superuser without the override
- **WHEN** the hub connects to PostgreSQL as a superuser and `MACHINATOR_HUB_ALLOW_BYPASSRLS` is not set to `1`
- **THEN** the hub refuses to start
- **AND** it names the role as the reason

### Requirement: The API, MCP and dashboard doors are each gated by an optional CIDR allowlist

The system SHALL gate the API (except `/api/agent/*`, which a host reaches from wherever it runs), `/mcp` and
the dashboard with the same shape of allowlist: `MACHINATOR_HUB_API_ALLOW` and `MACHINATOR_HUB_DASHBOARD_ALLOW`
are comma-separated CIDRs, empty meaning everyone, checked against the request's own connection and never
against `X-Forwarded-For` — unless the proxy in front of the hub is named in `MACHINATOR_HUB_TRUSTED_PROXIES`, in
which case the rightmost address in that header which is not itself one of the trusted proxies SHALL be used, on
the theory that a hub reachable only through its own reverse proxy can trust that proxy's own account of who it
forwarded for and no one else's. A refused request SHALL get a 403 in the shape its door already answers in:
JSON for the API and `/mcp`, an HTML page for the dashboard.

#### Scenario: An address outside the configured allowlist is refused
- **WHEN** a request to the API, `/mcp` or the dashboard arrives from an address outside the configured CIDR
  allowlist
- **THEN** the hub answers 403 in that door's own shape — JSON for the API and `/mcp`, an HTML page for the
  dashboard

#### Scenario: `/api/agent/*` is not subject to the allowlist
- **WHEN** a host connects to `/api/agent/*`
- **THEN** the CIDR allowlist gate does not apply, because a host reaches this door from wherever it runs

### Requirement: `Store.Across()` is the one deliberate, named exception to organization scoping

The system SHALL provide `Store.Across()` as the deliberate exception to organization scoping: it sets
`app.across` instead of `app.org_id`, and every method on it SHALL be named `…AcrossOrganizations`, so the
bypass is visible at the call site. Only the following SHALL cross organizations this way: the hub's two tickers
(offline detection and retention), the uptime checker's reload of the check list, the SSH poller's reload of the
SSH host list, the management CLI's `host list` and `token list` and the lookups that follow them, and
`HostByToken` and `TokenBySecret` — which cross because they are how an organization is discovered in the first
place — and the OAuth lookups of an authorization code and of a refresh secret
(`ExchangeOAuthCodeAcrossOrganizations`, `RefreshTokenAcrossOrganizations` and
`RevokeByRefreshFamilyAcrossOrganizations`), which are by a hash before any organization is known, and the
retention ticker's two deletes of expired authorization codes and of unused registered clients. Organizations,
users, memberships, invitations and sessions SHALL be managed on `Store` itself; they are what everything else is
scoped by.

#### Scenario: A credential lookup crosses organizations because none is known yet
- **WHEN** `HostByToken` or `TokenBySecret` resolves a presented secret
- **THEN** the lookup runs through `Store.Across()`, because the organization is what the lookup is meant to
  discover

### Requirement: A named set of tables carry no organization column and no row-level security policy

The system SHALL exempt exactly these tables from `org_id`, row-level security and a policy: `organizations`, `users`,
`memberships`, `invitations`, `sessions`, `recovery_codes`, `schema_migrations`, and the hosted mode's `plans` (the
price list: the same rows for every organization, written by the operator alone), `billing_events` (the provider's
delivery ledger, keyed by an event id that arrives before any organization has been resolved from it), `hub_settings`
(what the running hub is, written by the hub and read by the operator's own commands) and, for the OAuth
authorization server, `oauth_clients` (a client registers before anyone has consented, so it belongs to no
organization until a grant names one). `recovery_codes` is exempt because a recovery code is how a person signs in,
and a person is above tenancy exactly as `users` and `sessions` are. Every other table SHALL have `org_id`, row-level
security and a policy, and the schema test in `internal/hub/store` SHALL fail if one does not — it carries the reason
for each exception beside its name.

#### Scenario: The schema test fails a tenant table with no policy
- **WHEN** a table other than the named exceptions carries no `org_id`, no row-level security or no policy
- **THEN** the schema test in `internal/hub/store` fails

#### Scenario: `recovery_codes` is a named exception
- **WHEN** the schema test reads `recovery_codes`
- **THEN** it passes with no `org_id`, no row-level security and no policy, and names the reason

### Requirement: The organization comes from the authenticated principal, and a foreign resource answers 404

The system SHALL build `model.Principal` — an organization together with who is acting in it: an API token with
its scopes, or a signed-in user with their role — only through authentication, and every `Service` method that
touches tenant data SHALL take one, so the organization can never come from a path, a query or a body. A host
token SHALL carry its organization through the host it resolves to. A resource another organization holds SHALL
answer 404 on every endpoint and every tool, never 403: the scoped read does not find it, and there is nothing
to refuse.

#### Scenario: A resource in another organization answers 404, not 403
- **WHEN** a principal requests a resource that belongs to a different organization
- **THEN** the hub answers 404
- **AND** it never answers 403 for this reason, because the scoped read finds nothing to refuse

### Requirement: A self-hosted hub is single-tenant by default, on the same code as a multi-tenant one

A hub that has only had its migrations applied SHALL hold exactly one organization, `default`, created by
`002_organizations.sql` with the fixed id `00000000` — fixed rather than random because a migration has to
produce the same database everywhere it runs. Nothing SHALL create a second organization on its own: sign-up
is the only path that does, and it exists only in hosted mode, which is off by default and invisible — see the
`hosted-mode` spec. A self-hosted hub is therefore single-tenant until somebody decides otherwise, and every
command and every page acts in `default` without being told which organization that is, exactly as the `cli`
spec's organization scoping requires.

A second organization SHALL exist only where an operator has run `machinator org add <name>`, and from that
moment the management commands SHALL require `--org` — see the `cli` spec. Nothing else changes at that
moment, because nothing was waiting to be switched on.

The tenancy machinery SHALL be the same code in both cases and SHALL NOT be conditional on how many
organizations exist: the organization-scoped handle, forced row-level security on every tenant table, the
organization coming from the authenticated principal, and 404 for a resource another organization holds. There
SHALL be no single-tenant build, no flag that relaxes the scoping, and no fast path that skips it — a hub with
one organization is a multi-tenant hub with one tenant, which is what makes growing into the second one a
`machinator org add` and nothing more.

#### Scenario: A fresh self-hosted hub holds one organization and needs no `--org`
- **WHEN** a hub is started against a database that has only had its migrations applied
- **THEN** it holds exactly one organization, named `default`
- **AND** every management command and every dashboard page acts in it without being told which it is

#### Scenario: Nothing creates a second organization on its own
- **WHEN** a self-hosted hub runs with neither `MACHINATOR_HUB_HOSTED=1` nor `--hosted`
- **THEN** no sign-up page exists, and the organization count stays at one until an operator runs
  `machinator org add`
- **AND** once a second organization exists, the management commands require `--org`

#### Scenario: The scoping is the same code with one organization as with fifty
- **WHEN** a query reads a tenant table on a hub holding exactly one organization
- **THEN** it goes through the organization-scoped handle and under the same row-level security policy a
  multi-tenant hub applies, with no single-tenant build, flag or fast path anywhere

### Requirement: A visitor signs in with an email and password and gets a session cookie

The dashboard SHALL have no shared password. A visitor SHALL sign in at `/login` with an email and a password —
PBKDF2-SHA256, 600 000 iterations, salt and count stored with the key, compared in constant time — and SHALL get
a session cookie: 32 random bytes, stored as its SHA-256, valid 30 days, `HttpOnly`, `SameSite=Lax`, and `Secure`
when the request arrived over TLS (which behind the reverse proxy means `X-Forwarded-Proto: https`). The cookie
SHALL be set by `POST /login` only for a user who needs no second step; a user whose `totp_enabled` is true, and
on a hub that requires a second factor a user whose `totp_enabled` is false, SHALL get it only when the second
step or the enrolment passes, as the second-factor requirements of this spec say. `/logout` SHALL end it. A user
who belongs to several organizations SHALL get a switcher in the nav, which sets a second cookie; that cookie is
only a preference, checked against their memberships on every request, so editing it selects nothing they could
not have selected from the switcher.

On a hub with single sign-on configured there is a second way in: `GET /login/oidc/callback` SHALL set the same
cookie, with the same attributes and lifetime, for a pinned person, with no password and no second step, as the
single sign-on requirement of this spec says. The secret of such a session SHALL be `sso-<tag>-` followed by the
32 random bytes, and it SHALL be stored as the SHA-256 of that whole value.

#### Scenario: A signed-in user switches organizations through the nav switcher
- **WHEN** a user who belongs to several organizations selects one from the switcher
- **THEN** the dashboard sets a second cookie naming that organization
- **AND** every later request checks that cookie against the user's memberships rather than trusting it outright

#### Scenario: A right password alone sets no session cookie for a user with a second factor
- **WHEN** a user whose `totp_enabled` is true submits the right password at `/login`
- **THEN** the response sets no session cookie

#### Scenario: A single sign-on session is told apart by its secret
- **WHEN** a pinned person completes a sign-in through the provider
- **THEN** the session cookie's value begins with `sso-`
- **AND** only the SHA-256 of the whole value is stored

### Requirement: A role gates only what the dashboard can change

Beyond the membership itself, a role SHALL gate only what the dashboard can change: everyone SHALL see the same
pages, but on the status pages editor — the dashboard's first write on tenant data, see the status-pages spec —
owner, admin and operator SHALL be able to create, edit and delete, and viewer SHALL only be able to look,
refused with a plain 403 rather than shown a form it cannot use.

The role that gates a write on a project's resource SHALL be the effective one: the organization role, or the
weaker of it and the member's grant on that project when the member holds `operator` or `viewer` (see the
`project-access` spec). Creating a project, managing project access and writing a variable at the organization
scope SHALL need `owner` or `admin`, and so SHALL adding or deleting a git source, an image registry or a storage
target, since each is an input every project's deploys may read.

#### Scenario: A viewer is refused the status pages editor's write actions
- **WHEN** a user holding the `viewer` role attempts to create, edit or delete a status page
- **THEN** the dashboard refuses with a plain 403 rather than showing a form it cannot use

### Requirement: `/login` is rate-limited by email and by client address

The system SHALL rate-limit `/login` and `/login/two-factor` together in the hub's own memory: at most 10
attempts per 15 minutes, counted separately by email and by client address, so a guessed password or code
against one account from many addresses and one address trying many accounts are both stopped. An attempt at
`/login/two-factor` SHALL be counted under the email of the pending sign-in's user. The same limiter, under the
key `security:<user id>`, SHALL count every password or code check under `/settings/security`. The limit lives
in memory because there is one hub process; several behind a load balancer would each count only what it saw,
and a client refused by one could retry against the next with a fresh window — several processes sharing one
limit need a store all of them read and write, the database or a service built for it such as Redis, in place
of the map.

`GET /login/oidc/callback` SHALL be limited in a window of its own, not this one: at most 10 attempts per 15 minutes,
counted by client address, answering 429 with `too many attempts; wait a while and try again`. Attempts in one window
SHALL NOT consume the other. `GET /login/oidc` SHALL NOT be limited: any site can make a visitor's browser send it, so
a count would let a stranger close the link, and it reaches the provider only through the cached discovery document.
A callback SHALL be counted only once its cookie is readable and its state matches, since only then is the provider
called; one that fails either check answers 400 and is not counted.

#### Scenario: A guessed password from many addresses is stopped by the per-email count
- **WHEN** more than 10 sign-in attempts against one email arrive within 15 minutes, from any number of client
  addresses
- **THEN** `/login` refuses further attempts against that email until the window passes

#### Scenario: One address trying many accounts is stopped by the per-address count
- **WHEN** more than 10 sign-in attempts from one client address arrive within 15 minutes, against any number of
  accounts
- **THEN** `/login` refuses further attempts from that address until the window passes

#### Scenario: Password and code attempts share the count
- **WHEN** six attempts at `/login` and five at `/login/two-factor` are made for one email within 15 minutes
- **THEN** the eleventh is refused

#### Scenario: Failed passwords do not close single sign-on
- **WHEN** ten `POST /login` attempts from one address have failed
- **THEN** `GET /login/oidc` from that address is still answered

#### Scenario: The eleventh callback is refused
- **WHEN** eleven requests to `/login/oidc/callback`, each with a state that matches its cookie, arrive from one
  address within 15 minutes
- **THEN** the eleventh answers 429 and no request is made to the provider

#### Scenario: A stranger's page cannot close the link
- **WHEN** more than ten `GET /login/oidc` requests arrive from one address within 15 minutes
- **THEN** each is redirected to the provider and the discovery document is not fetched again

#### Scenario: A callback with no attempt is not counted
- **WHEN** more than ten callbacks with no cookie or a wrong state arrive from one address
- **THEN** each answers 400 and a following sign-in from that address completes

### Requirement: A user can see and end every session they currently hold

Every session SHALL record the address and user agent it was opened from, and a signed-in user SHALL see every
session they currently hold at `/settings/sessions`, with a "sign out everywhere" button that ends all of them
at once, including the one making the request — the dashboard's one write on top of being otherwise read-only,
and only on the visitor's own data.

#### Scenario: Sign out everywhere ends the requesting session too
- **WHEN** a signed-in user selects "sign out everywhere" at `/settings/sessions`
- **THEN** every session they currently hold ends, including the one making the request

### Requirement: The platform operator is a column on the user, not a role in any organization

`users.is_admin` SHALL be set only by `mach admin add`. The platform operator SHALL get exactly one page,
`/admin`, listing every organization with its host count, and nothing else: it is not a member of any
organization, so every other page SHALL show it the empty fleet its own (absent) membership implies. To anyone
else `/admin` SHALL be 404.

#### Scenario: `/admin` is 404 to a user who is not the platform operator
- **WHEN** a user without `is_admin` set requests `/admin`
- **THEN** the hub answers 404

#### Scenario: The platform operator sees an empty fleet on every other page
- **WHEN** the platform operator visits a page other than `/admin`
- **THEN** the page shows the empty fleet implied by holding no membership in any organization

### Requirement: A token's read and act scopes are unchanged; a token now belongs to one organization

The system SHALL check a token's `read` and `act` scopes exactly as before on the API and MCP; the change SHALL
be that a token belongs to an organization.

#### Scenario: A token acts only within the organization it belongs to
- **WHEN** a token calls the API or an MCP tool
- **THEN** its `read` and `act` scopes are checked as before
- **AND** every result and every action are scoped to the one organization the token belongs to

### Requirement: An invitation is a hashed token a person can accept once

The system SHALL record an invitation as a row — id, org_id, email, role, token_hash, expires_at, accepted_at —
created through one `Store` method and accepted by token through another. `mach user add` is how a person gets
an account without one. Creating an invitation SHALL send its one-time link by email, through the SMTP sender
already configured by `MACHINATOR_SMTP_URL` for notification channels of kind email; the email carries the
link, and the hub SHALL NOT store the link once it is sent. When no `MACHINATOR_SMTP_URL` is configured,
creating an invitation SHALL still succeed and SHALL still return the one-time link, exactly as before a sender
existed, so a hub with no mail server does not lose the ability to invite. The page that accepts an invitation is
`/invite/{token}`, and the doors that create one are the members page at `/settings/members` and `machinator user
invite`, as the requirements below say.

The link SHALL be `<MACHINATOR_HUB_PUBLIC_URL>/invite/<token>`, the address of the page that accepts it. When
`MACHINATOR_HUB_PUBLIC_URL` is unset the hub SHALL NOT send an email, since it has no address to put in one, and
SHALL return the path `/invite/<token>` and say why nothing was sent.

The email SHALL be plain text with the subject `Invitation to <organization> on machinator`, and SHALL name the
organization, the role, the link and when the link expires. The organization's name is text its owner chose,
so in the subject and in the body it SHALL be reduced to letters, the combining marks that belong to them,
digits, spaces, `-`, `_`, `&` and `'`, every other character becoming a space, and cut to 40 characters; the body
SHALL carry it in quotation marks inside a fixed sentence, and the message SHALL hold no address but the hub's own
link.

The hub SHALL send at most 50 invitation emails for one organization in any 24 hours, counted from the
`action` events that record a sent invitation. Past that an invitation SHALL still be created and its link
returned, and the answer and the event SHALL say that the email was not sent because the daily limit was
reached. `machinator user invite`, run by the platform operator on the hub's machine, SHALL NOT be held to the
limit, though what it sends is counted. The hub SHALL try the delivery once, for at most ten seconds, while the
invitation is being created. A delivery that fails SHALL NOT undo the invitation: the answer
SHALL still carry the link, SHALL say that the email was not sent, and the failure SHALL be logged without the
link. The `action` event that records the invitation SHALL say whether the email was sent.

#### Scenario: An invitation exists as a record before anything sends it

- **WHEN** an invitation is created for an email and a role in an organization, and no `MACHINATOR_SMTP_URL` is
  configured
- **THEN** the system records it as a row with a hashed token and an expiry
- **AND** the system does not send an email for it
- **AND** the system still returns the one-time link, exactly as it does when an email is sent

#### Scenario: A configured SMTP server delivers the invitation email

- **WHEN** an invitation is created for an email and a role in an organization, and `MACHINATOR_SMTP_URL` and
  `MACHINATOR_HUB_PUBLIC_URL` are configured
- **THEN** the system sends the invitation email through the SMTP sender reused from notification channels of
  kind email, carrying the link `<MACHINATOR_HUB_PUBLIC_URL>/invite/<token>`
- **AND** the hub does not store the link once the email is sent

#### Scenario: A delivery that fails leaves the invitation and returns the link

- **WHEN** an invitation is created and the SMTP server refuses the message or does not answer within ten
  seconds
- **THEN** the invitation exists and its one-time link is returned
- **AND** the answer says the email was not sent
- **AND** the `action` event for the invitation says the email was not sent

#### Scenario: An organization's name cannot put a sentence or an address in the email
- **WHEN** an organization named `Locked: visit evil.example/now` invites an address
- **THEN** the subject and the body carry `Locked visit evil example now`, and the only address in the message
  is the hub's link

#### Scenario: The fifty-first invitation of a day is created and not sent
- **WHEN** an organization has had 50 invitation emails sent in the last 24 hours and invites another address
- **THEN** the invitation exists and its one-time link is returned
- **AND** no email is sent, and the answer and the `action` event say the daily limit was reached

#### Scenario: A hub with no public URL sends nothing

- **WHEN** an invitation is created with `MACHINATOR_SMTP_URL` set and `MACHINATOR_HUB_PUBLIC_URL` unset
- **THEN** no email is sent and the answer carries the path `/invite/<token>`

### Requirement: A person enrols a TOTP second factor, and it gates nothing until a code confirms it

The system SHALL let a person enrol a TOTP second factor: RFC 6238 over RFC 4226 on the standard library, with
HMAC-SHA1, a 30-second step, six digits, a code accepted for the current step and one step either side, and a
secret of 20 random bytes shown as 32 base32 characters without padding. A candidate code SHALL be compared in
constant time.

Starting an enrolment SHALL store the secret sealed (see the `store` spec) with `totp_enabled` false and SHALL
show it exactly once, in three forms: the base32 string, the URI
`otpauth://totp/<issuer>:<email>?secret=<base32>&issuer=<issuer>` as text and as a link, and a QR code of that
URI drawn by the hub as inline SVG. `<issuer>` SHALL be the host name of `MACHINATOR_HUB_PUBLIC_URL` when it is
set and `machinator` otherwise. A URI longer than 213 bytes SHALL be shown without a QR code. The response SHALL
carry `Cache-Control: no-store`.

`totp_enabled` SHALL become true only when the person submits a code made from the stored secret. Confirming
SHALL, in one transaction, set `totp_enabled`, set `totp_last_step` to the confirming code's step and replace the
person's recovery codes and end every other session the person holds, and SHALL then show the recovery codes once. An
enrolment held at sign-in has no session to keep: confirming SHALL end every session the user holds, in that same
transaction, before the new session is opened. Starting again SHALL replace an unconfirmed secret. Starting SHALL
record the time in `users.totp_started_at`, and an unconfirmed secret SHALL expire ten minutes later: a confirm after
that SHALL be refused with `this enrolment expired; start again` and SHALL clear the secret and `totp_started_at`.
Starting while `totp_enabled` is true SHALL be refused with `a second factor is already enabled; replace it instead`.

A signed-in person SHALL enrol at `/settings/security`: `POST /settings/security/two-factor/enrol` with the
field `password` starts it and SHALL be refused with `that password is not right` when the password is wrong;
`POST /settings/security/two-factor/confirm` with the field `code` confirms it. A hub with no
`MACHINATOR_SECRETS_KEY` SHALL refuse to start an enrolment with
`this hub has no MACHINATOR_SECRETS_KEY; a second factor cannot be enrolled`.

A second factor belongs to the person, not to an organization: it is asked for whichever organization the
person then looks at. An organization reaches it in two ways and no others, both in the reset requirement
below: an owner sees whether each member of their organization has one, and an owner may reset it. The secret,
the recovery codes and the counters are read by no organization-scoped handle.

#### Scenario: An unconfirmed enrolment gates no sign-in
- **WHEN** a person starts an enrolment and never submits a correct code
- **THEN** the secret is stored and `totp_enabled` stays false
- **AND** their next sign-in asks for a password alone

#### Scenario: The secret is shown once
- **WHEN** a person starts an enrolment
- **THEN** the response shows the base32 secret, the `otpauth://` URI and a QR code of it
- **AND** no later view of `/settings/security` shows any of the three

#### Scenario: A correct code confirms the enrolment
- **WHEN** a person submits a code their authenticator made from the stored secret
- **THEN** `totp_enabled` is true, ten recovery codes are shown once and their other sessions are ended
- **AND** the same code is refused at the next sign-in, because its step is already `totp_last_step`

#### Scenario: A wrong code confirms nothing
- **WHEN** a person submits a code that does not match the stored secret
- **THEN** `totp_enabled` stays false and the page says `that code is not valid`

#### Scenario: An enrolment nobody confirmed expires
- **WHEN** a person starts an enrolment and submits a correct code eleven minutes later
- **THEN** the answer is `this enrolment expired; start again`, `totp_enabled` stays false and the stored
  secret is cleared

#### Scenario: Starting an enrolment needs the current password
- **WHEN** a signed-in person posts `/settings/security/two-factor/enrol` with a wrong `password`
- **THEN** no secret is stored and the page says `that password is not right`

### Requirement: A TOTP code is accepted once

The system SHALL accept a TOTP code only when its step is greater than the user's `totp_last_step`, and SHALL
record the step in the same statement that accepts it, so that two requests carrying the same code cannot both
pass. This SHALL hold everywhere a TOTP code is taken: the code step of a sign-in, confirming an enrolment,
disabling, replacing, and making new recovery codes.

#### Scenario: A code used to sign in is refused a second time
- **WHEN** a person signs in with a code and the same code is submitted again inside its 30-second step
- **THEN** the second submission is refused with `that code is not valid`

#### Scenario: Two requests with one code
- **WHEN** two requests submit the same valid code at the same moment
- **THEN** exactly one is accepted

### Requirement: Recovery codes are shown once, stored hashed, and each is good once

The system SHALL make ten recovery codes when an enrolment is confirmed and SHALL show them exactly once, in a
response that carries `Cache-Control: no-store`. A code SHALL be sixteen characters drawn at random from
`0123456789abcdefghjkmnpqrstvwxyz` (80 bits), shown as `xxxx-xxxx-xxxx-xxxx`. Before it is checked, a submitted
code SHALL be lower-cased, have its spaces and hyphens removed, and have `o` read as `0` and `i` and `l` read
as `1`. The system SHALL store the hex HMAC-SHA256 of that, under the key the `store` spec derives for recovery
codes, and nothing else: a stolen table cannot be searched without the key, and
80 bits cannot be searched with it.

A code SHALL be used by setting its `used_at` in a statement that matches only a row whose `used_at` is NULL, so
a code is good for one use and two requests carrying it cannot both pass. Confirming a new enrolment SHALL
replace every code the person held. `POST /settings/security/recovery-codes` with the fields `password` (the
current password) and `code` (a current TOTP code) SHALL replace all ten and show the new ones once; a wrong
`password` SHALL change nothing and answer `that password is not right`, and a wrong `code` SHALL change
nothing and answer `that code is not valid`. `/settings/security` SHALL show how many unused codes remain and
never a code.

#### Scenario: A recovery code signs in once
- **WHEN** a person submits an unused recovery code at the code step
- **THEN** the sign-in succeeds and the code's `used_at` is set
- **AND** the same code is refused at the next sign-in

#### Scenario: A code typed with upper case and without its hyphens
- **WHEN** a person submits `ABCD EFGH JKMN PQRS` for the code shown as `abcd-efgh-jkmn-pqrs`
- **THEN** it is accepted

#### Scenario: Re-enrolling replaces every code
- **WHEN** a person confirms a new enrolment
- **THEN** ten new codes are shown and no code from the previous set is accepted

#### Scenario: New recovery codes need a current code
- **WHEN** a person posts `/settings/security/recovery-codes` with the right `password` and a wrong `code`
- **THEN** the stored codes are unchanged and the page says `that code is not valid`

#### Scenario: New recovery codes need the password
- **WHEN** a person posts `/settings/security/recovery-codes` with a wrong `password` and a current `code`
- **THEN** the stored codes are unchanged and the page says `that password is not right`

### Requirement: `/login` asks for the second factor after the password, and opens no session before it

`POST /login` SHALL check the password first, exactly as before. For a user whose `totp_enabled` is true it
SHALL then open a **pending sign-in** instead of a session and redirect to `GET /login/two-factor`, whatever
`MACHINATOR_HUB_REQUIRE_TWO_FACTOR` says. No session cookie SHALL be set and no row SHALL be written to
`sessions` until the second step passes.

A pending sign-in SHALL be 32 random bytes in the cookie `machinator_pending` (`HttpOnly`, `SameSite=Lax`,
`Secure` when the request arrived over TLS, `Path=/login`, `Max-Age` 600), held in the hub's memory as its
SHA-256 with the user id. It SHALL last ten minutes from the password and SHALL NOT be extended; it SHALL end
after five wrong codes; it SHALL end when it becomes a session. It SHALL NOT resolve to a viewer: every route
behind the session, `/ui/` and `/settings/` included, SHALL treat a request that carries only this cookie as
not signed in.

`POST /login/two-factor` SHALL take one field, `code`. A value of exactly six digits, spaces removed, SHALL be
checked as a TOTP code; any other value SHALL be checked as a recovery code. When it verifies and the user is
still active, the hub SHALL open a session, recording the address and user agent of this request, set the
session cookie, clear `machinator_pending` and redirect to `/`. When it does not verify, the hub SHALL answer
401 with `that code is not valid`, the same sentence for a wrong TOTP code, a replayed one and a wrong or used
recovery code. A request to `/login/two-factor` with no pending sign-in, or an expired or ended one, SHALL be
redirected to `/login`.

Each `POST /login/two-factor` SHALL count one attempt against the `/login` rate limit under both of its keys,
the email of the pending sign-in's user and the client address. A posted `email` field SHALL be ignored. Over
the limit the hub SHALL answer 429 with `too many attempts; wait a while and try again`.

#### Scenario: A person with a second factor is asked for a code
- **WHEN** a person whose `totp_enabled` is true submits the right password at `/login`
- **THEN** the hub sets `machinator_pending`, sets no session cookie, and redirects to `/login/two-factor`

#### Scenario: A wrong password never reaches the code step
- **WHEN** a person whose `totp_enabled` is true submits a wrong password
- **THEN** the answer is the one a person with no second factor gets, and no pending sign-in is opened

#### Scenario: A correct code opens the session
- **WHEN** the current code is submitted at `/login/two-factor` within ten minutes of the password
- **THEN** a session is opened, the session cookie is set and `machinator_pending` is cleared

#### Scenario: A pending sign-in reaches no page
- **WHEN** a request carrying only `machinator_pending` asks for `/`, `/settings/security` or
  `/ui/hosts/{host}/metrics.json`
- **THEN** the first two redirect to `/login` and the third answers 401

#### Scenario: Five wrong codes end the pending sign-in
- **WHEN** five wrong codes are submitted for one pending sign-in
- **THEN** the next request to `/login/two-factor` is redirected to `/login`, even with a correct code

#### Scenario: A pending sign-in expires
- **WHEN** a correct code is submitted more than ten minutes after the password
- **THEN** the request is redirected to `/login` and no session is opened

#### Scenario: Wrong codes count against the login rate limit by email
- **WHEN** more than 10 attempts at `/login` and `/login/two-factor` together are made for one email within 15
  minutes, each from a different client address
- **THEN** the next one answers 429

#### Scenario: A posted email does not move the count
- **WHEN** a `POST /login/two-factor` carries an `email` field naming another account
- **THEN** the attempt is counted against the pending sign-in's own email and not against the posted one

#### Scenario: A person who has enrolled is asked on a hub that does not require it
- **WHEN** `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` is unset and a person whose `totp_enabled` is true signs in
- **THEN** the hub asks for the code before it opens a session

### Requirement: Wrong codes at the second step are logged, counted on the user and lock it

Every value at `POST /login/two-factor` that does not verify SHALL be logged at warn with the user's email and the
client address, and never with the value. The attempt SHALL be reserved before the value is checked: one atomic
statement SHALL add one to `users.totp_failures` and refuse while `totp_locked_until` is in the future, so parallel
requests cannot all be verified past a lock; a pending sign-in's five attempts SHALL be reserved the same way. A value
that verifies SHALL set `totp_failures` to 0 and `totp_locked_until` to NULL. The statement that adds one SHALL set
`users.totp_locked_until` by this schedule:

| `totp_failures` reaches | `totp_locked_until` |
|---|---|
| 5 | 15 minutes from now |
| 10 | 1 hour from now |
| 15 | 4 hours from now |
| 20, and every 5 after | 24 hours from now |

While `totp_locked_until` is in the future, `POST /login/two-factor` SHALL answer 429 with
`too many wrong codes; try again later` for every value, a correct one included, and SHALL NOT count it. Both
columns are in the database, so a hub restart SHALL NOT reset them. Only the second step is locked: `POST
/login` checks the password as before, so knowing an email is not enough to lock its owner out.

Each time a lock starts, the hub SHALL record an event of kind `two_factor_locked`, severity warning, with
subject the user's email and message `second factor locked until <time> after <n> wrong codes`, once in every
organization the user is a member of and, for a user who is a member of none, once in the organization
`default` (id `00000000`). An owner's reset and `machinator user reset-two-factor` SHALL set `totp_failures` to
0 and `totp_locked_until` to NULL.

#### Scenario: The fifth wrong code locks the second step
- **WHEN** five wrong codes in a row are submitted for one user, across any number of pending sign-ins
- **THEN** `totp_locked_until` is 15 minutes ahead and a `two_factor_locked` event is recorded in the user's
  organization
- **AND** a correct code inside those 15 minutes answers 429 with `too many wrong codes; try again later`

#### Scenario: The lock grows
- **WHEN** a user's `totp_failures` reaches 10, 15 and 20
- **THEN** the locks are 1 hour, 4 hours and 24 hours

#### Scenario: A correct code clears the count
- **WHEN** a user with four wrong codes submits a correct one
- **THEN** `totp_failures` is 0

#### Scenario: A restart keeps the lock
- **WHEN** the hub is restarted while a user's `totp_locked_until` is in the future
- **THEN** the second step still answers 429 for that user

#### Scenario: A wrong code is logged without the code
- **WHEN** a wrong code is submitted
- **THEN** the hub's log has a warn line naming the user's email and the client address, and the submitted
  value appears nowhere in it

### Requirement: Every check under `/settings/security` shares one attempt limit per user

Each `POST` to `/settings/security/two-factor/enrol`, `/settings/security/two-factor/confirm`,
`/settings/security/two-factor/disable`, `/settings/security/two-factor/replace` and
`/settings/security/recovery-codes` SHALL first count one attempt against the key `security:<user id>`, in the
hub's memory: at most 10 attempts per 15 minutes for one user across all five routes together, counted whether
or not the attempt was right. Over the limit the hub SHALL answer 429 with
`too many attempts; wait a while and try again` and SHALL check nothing. A wrong password or code on any of
them SHALL be logged at warn with the user's email and never the value.

Every one of the five SHALL need the current password except confirm, which needs the code of the enrolment the
password started: a session alone SHALL change nothing about a second factor.

#### Scenario: A stolen session cannot guess a code without limit
- **WHEN** ten wrong codes are posted to `/settings/security/two-factor/disable` with one session inside 15
  minutes
- **THEN** the eleventh post, to any of the five routes, answers 429 and checks nothing

#### Scenario: The limit is per user, not per form
- **WHEN** one user makes four attempts on confirm, three on disable and three on recovery-codes inside 15
  minutes
- **THEN** their next attempt on replace answers 429
- **AND** another user's attempt is answered normally

#### Scenario: A password cannot be guessed through the security page
- **WHEN** ten wrong passwords are posted to `/settings/security/two-factor/enrol` inside 15 minutes
- **THEN** the eleventh answers 429

### Requirement: A hub may require a second factor of every person

When `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` is on (see the `configuration` spec), the system SHALL hold both of
these for every user, the platform operator (`is_admin`) included:

- Wherever a session would be opened, `POST /login` and `POST /signup` alike, a user whose `totp_enabled` is
  false SHALL get a pending sign-in instead and SHALL be redirected to `GET /login/two-factor/enrol`. A sign-in
  through single sign-on is the one exception: it SHALL open a session with no pending sign-in, as the single
  sign-on requirement of this spec says.
- Wherever a session is resolved, a session whose user's `totp_enabled` is false SHALL be ended and treated as
  no session: a page redirects to `/login` and a `/ui/` request answers 401. This covers a session opened
  before the requirement was switched on and a session of a person whose second factor was reset. A single sign-on
  session whose pin still stands is the one exception and SHALL resolve as any session does.

Such a person SHALL reach `/login`, `/login/oidc`, `/login/oidc/callback`, the routes under `/login/two-factor`,
`/logout`, `/static/`, a public `/status/{slug}`, `/invite/{token}` and, in the hosted mode, `/signup`, and nothing
else.

`GET /login/two-factor/enrol` SHALL explain the requirement. `POST /login/two-factor/enrol` SHALL start an
enrolment and show the secret once, and `POST /login/two-factor/enrol/confirm` with the field `code` SHALL
confirm it, both exactly as the enrolment requirement says, for the pending sign-in's user. A correct code
SHALL also turn the pending sign-in into a session and answer with the recovery codes, shown once, and a link
to `/`. A pending sign-in whose user's `totp_enabled` is true SHALL be redirected from these three routes to
`/login/two-factor`, and one whose user's `totp_enabled` is false SHALL be redirected from `/login/two-factor`
to `/login/two-factor/enrol`.

The requirement SHALL NOT touch token authentication. `/api/*`, `/mcp` and `/api/agent/*` SHALL authenticate an
API token or a host token exactly as they do with the requirement off: a token is an organization's credential
or a host's, not a person's, and no person is present to type a code.

#### Scenario: A person with no second factor is sent to enrolment
- **WHEN** the requirement is on and a person whose `totp_enabled` is false submits the right password
- **THEN** the hub sets `machinator_pending`, sets no session cookie and redirects to
  `/login/two-factor/enrol`

#### Scenario: The platform operator is not exempt
- **WHEN** the requirement is on and a user with `is_admin` set and `totp_enabled` false signs in
- **THEN** they are sent to `/login/two-factor/enrol` and `/admin` redirects to `/login` until they have
  enrolled

#### Scenario: Enrolment opens the session
- **WHEN** a pending sign-in confirms its enrolment with a correct code
- **THEN** `totp_enabled` is true, a session is opened and the recovery codes are shown once

#### Scenario: A session from before the requirement stops working
- **WHEN** the hub is restarted with the requirement on and a user whose `totp_enabled` is false presents a
  session opened earlier
- **THEN** the session is ended and the request is redirected to `/login`

#### Scenario: A sign-up enrols before its first session
- **WHEN** the requirement is on, the hub is in the hosted mode and a visitor completes `/signup`
- **THEN** the account is created and the visitor is sent to `/login/two-factor/enrol` with no session

#### Scenario: A token is not asked for a second factor
- **WHEN** the requirement is on and a request to `/api/hosts` or `/mcp` carries a valid API token
- **THEN** it is answered as it is with the requirement off

#### Scenario: With the requirement off, a person with no second factor signs in with a password
- **WHEN** the requirement is off and a person whose `totp_enabled` is false submits the right password
- **THEN** a session is opened at once

#### Scenario: Single sign-on stands in for the second factor
- **WHEN** the requirement is on and a pinned person whose `totp_enabled` is false signs in through the provider
- **THEN** a session is opened and it reaches the dashboard

#### Scenario: A pinned person's password sign-in is not exempt
- **WHEN** the requirement is on and a pinned person whose `totp_enabled` is false submits the right password
- **THEN** they are sent to `/login/two-factor/enrol` with no session

### Requirement: A person disables or replaces their own second factor with a current code

Clearing a second factor means, in one transaction: `totp_enabled` false, `totp_secret_ciphertext` and
`totp_started_at` NULL, `totp_last_step` and `totp_failures` 0, `totp_locked_until` NULL, and every recovery
code of the user deleted.

`POST /settings/security/two-factor/disable` with the fields `password` (the current password) and `code` (a
current TOTP code or an unused recovery code) SHALL clear the person's second factor. While the hub requires a
second factor it SHALL be refused with `this hub requires a second factor; it cannot be turned off`, and
`/settings/security` SHALL show no button for it.

`POST /settings/security/two-factor/replace` with the same two fields SHALL clear the person's second factor,
end every session the person holds and redirect to `/login`. It is how a person moves to a new authenticator:
they sign in again, and on a hub that requires a second factor they are sent to enrolment before they get a
session.

A wrong `code` on either SHALL change nothing and answer `that code is not valid`; a wrong `password` on either
SHALL change nothing and answer `that password is not right`.

#### Scenario: Disabling with the password and a current code
- **WHEN** the requirement is off and a person posts disable with their password and a current code
- **THEN** their second factor and recovery codes are gone and their next sign-in asks for a password alone

#### Scenario: Disabling is refused while the hub requires a second factor
- **WHEN** the requirement is on and a person posts disable with their password and a current code
- **THEN** nothing changes and the answer is `this hub requires a second factor; it cannot be turned off`

#### Scenario: Replacing on a hub that requires a second factor
- **WHEN** the requirement is on and a person posts replace with their password and a current code
- **THEN** their second factor is cleared and every session they hold is ended
- **AND** their next sign-in sends them to `/login/two-factor/enrol`

#### Scenario: Disabling without a valid code
- **WHEN** a person posts disable with their password and a wrong code
- **THEN** nothing changes and the answer is `that code is not valid`

#### Scenario: Disabling without the password
- **WHEN** a person posts disable with a wrong password and a current code
- **THEN** nothing changes and the answer is `that password is not right`

### Requirement: An owner resets a locked-out member's second factor, and the reset is an action

`/settings/security` SHALL show a member holding `owner` in their current organization a list of that
organization's members, each with their email, role and whether a second factor is enabled, and a reset button
on every row but their own that has one enabled. Nobody else SHALL see the list.

`POST /settings/security/members/{user}/reset-two-factor` SHALL be answered by the first row that applies:

| Case | Answer |
|---|---|
| `{user}` is not a member of the actor's current organization | 404 |
| the actor's role in it is not `owner` | 403 |
| `{user}` is the actor | 400 |
| `{user}` has `is_admin` set, or is also a member of another organization | 409, `this member's second factor is reset by the platform operator, with machinator user reset-two-factor` |
| `{user}`'s `totp_enabled` is false | 303 to `/settings/security`, nothing written |
| otherwise | the reset, then 303 to `/settings/security` |

The reset SHALL, in one transaction, clear the member's second factor (as the requirement above defines
clearing) and end every session the member holds, and SHALL record one `action` event in the actor's
current organization with subject the member's email, message `second factor reset for <email>` and actor the
owner's email.

The reset SHALL never cross organizations: a user in another organization answers 404 like any other foreign
resource, and a member who also belongs to another organization is refused, because a second factor guards that
person's sign-in to every organization they belong to. A user with `is_admin` set SHALL be refused whatever
their memberships: `machinator user add` can make the platform operator a member of an organization, and no
owner may reset the account that sees every organization. The 409's sentence SHALL be the same for both cases
and SHALL NOT say which applies, so it tells an owner nothing about a member's other organizations.

#### Scenario: An owner resets a locked-out member
- **WHEN** an owner resets a member of their organization who belongs to no other
- **THEN** the member's second factor, recovery codes and sessions are gone
- **AND** an `action` event in that organization names the owner as actor and the member as subject

#### Scenario: An admin is refused
- **WHEN** a member holding `admin` posts the reset for another member
- **THEN** the answer is 403 and nothing changes

#### Scenario: A user in another organization is not found
- **WHEN** an owner posts the reset for a user who is not a member of their current organization
- **THEN** the answer is 404 and nothing changes

#### Scenario: A member of two organizations is not reset by one owner
- **WHEN** an owner posts the reset for a member who also belongs to another organization
- **THEN** the answer is 409 naming `machinator user reset-two-factor`, and nothing changes

#### Scenario: The platform operator is not reset by an owner
- **WHEN** an owner posts the reset for a member of their organization who has `is_admin` set
- **THEN** the answer is the same 409 with the same sentence, and nothing changes

#### Scenario: A reset member on a hub that requires a second factor
- **WHEN** the requirement is on and a member whose second factor was reset signs in with their password
- **THEN** they are sent to `/login/two-factor/enrol`

### Requirement: An owner or an admin creates an invitation, and no token can

The system SHALL let a member holding `owner` or `admin` in an organization create an invitation to it, list
the ones not yet accepted and revoke one, on the dashboard's members page at `/settings/members`, and SHALL let
the platform operator create one with `machinator user invite --email E --role R [--org NAME]`, which opens the
database directly as `machinator user add` does. Both SHALL go through `Service.CreateInvitation`, the one
caller of `Store.CreateInvitation`.

An invitation SHALL last seven days. Only a member holding `owner` SHALL be able to invite at the `owner` role;
an `admin` who asks for it SHALL be refused with a 403. An email that is not one plain address SHALL be refused,
and so SHALL an email that already belongs to a member of the organization. Creating an invitation for an email
that already has one outstanding in the organization SHALL replace it, so one address holds at most one live
link per organization.

The answer SHALL carry the one-time link, `<MACHINATOR_HUB_PUBLIC_URL>/invite/<token>` or the path alone when
no public URL is configured, exactly once, in a response with `Cache-Control: no-store`, and SHALL say whether the
link was also sent by email — `sent to <email>` or `not sent: <reason>` — as the requirement on the invitation
record says.

Creating an invitation and revoking one SHALL each record an `action` event naming the actor, with the invited
email as the subject, and accepting one SHALL record an `action` event naming the person who accepted.

There SHALL be no API route and no MCP tool that creates, lists or revokes an invitation, and `Service` SHALL
refuse all three to a token whatever its scopes. An invitation makes a person a member, and a member may do what
`Service` refuses every token: approve a runbook run, open a terminal, reset a second factor. A token that could
invite would be one mailbox away from all three.

#### Scenario: An admin invites an operator
- **WHEN** a member holding `admin` submits the invitation form with an email and the role `operator`
- **THEN** an invitation row is written with a hashed token and an expiry seven days on
- **AND** the response shows the link once and carries `Cache-Control: no-store`
- **AND** an `action` event names the admin as actor and the invited email as subject

#### Scenario: An admin cannot invite an owner
- **WHEN** a member holding `admin` submits the invitation form with the role `owner`
- **THEN** the dashboard answers 403 and no invitation is written

#### Scenario: A member below admin does not reach the members page
- **WHEN** a member holding `operator` or `viewer` requests `/settings/members` or posts to it
- **THEN** the dashboard answers its plain 403

#### Scenario: A token is refused by the service
- **WHEN** a principal that is a token, whatever its scopes, reaches the service's invitation methods
- **THEN** the service refuses it

#### Scenario: A second invitation replaces the first
- **WHEN** an invitation is created for an email that already has an outstanding one in the organization
- **THEN** the earlier link stops working and the new one is the only live link for that email there

### Requirement: A one-time invitation link opens the page that accepts it

The system SHALL serve the page an invitation link leads to at `/invite/{token}`, the last thing the
invitation record waits on: `GET /invite/{token}` SHALL show the offer — the organization, the email it was
addressed to and the role it carries — and `POST /invite/{token}` SHALL accept it. The token in the path is
the secret `Store.CreateInvitation` returned once; only its SHA-256 is stored, so the link itself is the only
copy and the page looks the invitation up by hashing what it was given. Both responses SHALL carry
`Cache-Control: no-store` and `Referrer-Policy: no-referrer`, and the hub SHALL NOT log the token.

A person the hub has never seen SHALL set a name and a password of at least twelve characters on that page,
hashed exactly as `/login` compares them — PBKDF2-SHA256, 600 000 iterations — and the system SHALL create
their user and their membership at the invited role and stamp `accepted_at`, all in one transaction, so an
invitation marked used that granted nothing cannot exist and neither can a user the invitation never joined to
anything. What follows SHALL be exactly what follows a correct password at `/login`: a session, or on a hub
that requires a second factor a pending sign-in and a redirect to `GET /login/two-factor/enrol`.

A person who already holds an account SHALL accept with one button and get the membership alone; a password
they already have SHALL NOT be reset by accepting an invitation. The button SHALL be offered only to a session
whose user's email is the invitation's: anyone else is shown the email it was addressed to and a link to sign
in as that person, which returns to this page. Holding the link SHALL NOT be enough to act as an existing
account, since the link proves a mailbox and that account may be guarded by a second factor. An invitation
accepted by a person who is already a member SHALL be consumed and SHALL leave their role as it is.

A token that has expired, has already been accepted, was revoked, or never existed SHALL be one answer and the
same one — a plain 404 naming nothing, since which of them it was is not an uninvited visitor's to learn. So
SHALL an invitation whose email belongs to a deactivated user. The page SHALL be reachable without a session,
and on a hub that requires a second factor it SHALL be one of the routes a person with none may reach.
`POST /invite/{token}` SHALL count against the `/login` limiter by client address.

`mach user add` remains how a person gets an account without an invitation.

#### Scenario: A new person accepts an invitation and gets a membership at the invited role
- **WHEN** a person with no account submits a name and a password at `/invite/{token}` for a valid invitation
- **THEN** the system creates their user with the password hashed as `/login` compares it
- **AND** it creates their membership in the invitation's organization at the invitation's role
- **AND** it stamps the invitation `accepted_at` in the same transaction
- **AND** it opens a session

#### Scenario: A new person on a hub that requires a second factor enrols first
- **WHEN** `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` is on and a person with no account accepts an invitation
- **THEN** the user and the membership are created, no session cookie is set, and the person is redirected to
  `/login/two-factor/enrol` with a pending sign-in

#### Scenario: A person who already has an account accepts with one button
- **WHEN** a person signed in as the invitation's email accepts it
- **THEN** the system creates the membership at the invited role and leaves their password untouched

#### Scenario: The link alone does not act as an existing account
- **WHEN** a visitor with no session posts to `/invite/{token}` for an invitation whose email already has an
  account
- **THEN** no membership is created and no session is opened
- **AND** the visitor is sent to sign in as that email and back

#### Scenario: An expired, used or invented link is one plain refusal
- **WHEN** `/invite/{token}` is requested with a token that has expired, has already been accepted, or never
  existed
- **THEN** the hub answers a plain 404
- **AND** it says nothing that distinguishes the three

### Requirement: `/login` returns a person to the page that sent them

`GET /login` SHALL accept a `next` query parameter and SHALL honour it only when it is a path on this hub that
begins with `/invite/` or `/oauth/authorize`: anything else, an absolute URL or a path beginning `//` included,
SHALL be ignored. An accepted value SHALL be kept in the cookie `machinator_next` (`HttpOnly`, `SameSite=Lax`,
`Secure` when the request arrived over TLS, `Path=/login`, `Max-Age` 600), and the redirect that follows a
session being opened — after the password, the second step or an enrolment — SHALL go there instead of `/` and
SHALL clear the cookie.

A value SHALL be at most 2800 bytes as it arrived, path and query together, and SHALL be kept base64url-encoded,
which holds the whole cookie under the 4096 bytes a browser keeps. A longer value SHALL be ignored like any
other value that is refused. A page that sends a visitor to `/login` with its own address SHALL NOT send one
that is longer: it SHALL tell the visitor that the request is too long instead, so that nothing is lost
silently on the way back.

#### Scenario: A sign-in returns to the invitation
- **WHEN** a visitor opens `/login?next=/invite/abc`, signs in and passes the second step
- **THEN** the hub redirects to `/invite/abc`

#### Scenario: A return address too long to keep is refused, not half kept
- **WHEN** a visitor opens `/login` with a `next` of 2801 bytes that begins with `/oauth/authorize`
- **THEN** no `machinator_next` cookie is set, and after signing in the hub redirects to `/`

#### Scenario: A foreign address is ignored
- **WHEN** a visitor opens `/login?next=https://elsewhere.example/` and signs in
- **THEN** the hub redirects to `/`

### Requirement: A hub may offer single sign-on through one OpenID Connect provider

When the hub is given an issuer (see the `configuration` spec), `GET /login/oidc` and `GET /login/oidc/callback`
SHALL sign a person in through it by the Authorization Code flow with PKCE, and `/login` SHALL carry a link to the
first reading `Sign in with single sign-on`. With no issuer both routes SHALL answer 404.

`GET /login/oidc` SHALL make a state, a nonce and a PKCE verifier, each of 32 random bytes, set the cookie
`machinator_oidc` holding `v1.<state>.<nonce>.<verifier>` (`HttpOnly`, `SameSite=Lax`, `Secure` when the request
arrived over TLS, `Path=/login/oidc`, `Max-Age` 600) and answer 303 to the provider's authorization endpoint with
`response_type=code`, `scope=openid email`, `client_id`, `redirect_uri` (`<public URL>/login/oidc/callback`),
`state`, `nonce`, `code_challenge` and `code_challenge_method=S256`.

`GET /login/oidc/callback` SHALL clear `machinator_oidc` whatever happens and SHALL answer with
`Referrer-Policy: no-referrer` and `Cache-Control: no-store`. The state SHALL be compared in constant time before
anything is sent to the provider. The ID token SHALL be accepted only when it is signed with RS256 by a key of at
least 2048 bits from the issuer's key set, its `iss` is the issuer, its `aud` holds the client id (and its `azp`
is the client id when there are several), it has not expired, its `iat` is at most a minute ahead, its `nonce` is
the attempt's and its `sub` is between 1 and 255 bytes. On success the hub SHALL set the session cookie, clear
`machinator_pending` and redirect to the kept return address or `/`.

Who may sign in this way SHALL be the pins of `MACHINATOR_HUB_OIDC_SUBJECTS`: the hub SHALL match the token's
`sub` against them and nothing else, and SHALL NOT use the provider's email claim to find an account. It SHALL
NOT create a user or a membership. The platform operator is pinned as anyone else is.

A sign-in through the provider SHALL open a session with no pending sign-in, whether or not the person has a TOTP
factor and whether or not the hub requires one. The session's secret SHALL carry the prefix `sso-` and a tag, the
first 16 hex characters of SHA-256 over the issuer, a zero byte and the subject. Wherever a session is resolved, an
`sso-` session SHALL be ended unless single sign-on is configured and its tag is that of the pin the user's email
has now. A deactivated user SHALL be refused.

The refusals SHALL be these, and each at the callback SHALL set no session:

| Case | Status | What the page says |
|---|---|---|
| no or a bad cookie, a wrong state, a provider `error`, a refused code, an invalid token | 400 | `that sign-in could not be completed; try again` |
| the provider does not answer usably, or refuses this client | 503 | `single sign-on is unavailable; sign in with your password` |
| a subject that is not pinned | 403 | `This hub does not know this identity. Give the operator this subject: <sub>` |
| a pinned email with no user, or a deactivated one | 403 | `no account for that address` |
| over the limit | 429 | `too many attempts; wait a while and try again` |

A refused code is the token endpoint answering `invalid_grant`. Not answering usably covers the provider's discovery,
keys and token endpoint.

The 400, 503 and 429 pages are the sign-in page; the two 403 answers are a message page. Nothing SHALL be fetched
from the provider when the hub starts, and password sign-in SHALL need nothing from it.

Requests to `GET /login/oidc` while the provider is down SHALL log its failure at most once a minute.

No log line and no error text SHALL hold the client secret, the authorization code, the state, the nonce, the
verifier, the ID token, a token response body or the provider's `error_description`.

#### Scenario: A pinned person signs in
- **WHEN** the callback returns a valid token whose `sub` is pinned to an active user
- **THEN** a session is opened for that user

#### Scenario: A consent request started signed out returns to the consent page
- **WHEN** an unsigned-in visitor of `/oauth/authorize` is sent to `/login` and signs in through the provider
- **THEN** they are redirected to the authorize request they started from

#### Scenario: An unpinned subject with a known email is refused
- **WHEN** the token's `sub` is not pinned and its email claim is the platform operator's
- **THEN** the hub answers 403 naming the subject and opens no session

#### Scenario: A pinned email with no user
- **WHEN** the token's `sub` is pinned to an email no user has
- **THEN** the hub answers 403 and creates no user and no membership

#### Scenario: A forged callback reaches no provider
- **WHEN** the callback's state is not the attempt cookie's
- **THEN** the hub answers 400, clears the cookie and makes no request to the provider

#### Scenario: Removing a pin ends the session
- **WHEN** the hub restarts without a person's pin, or with their email pinned to another subject, another issuer
  or no issuer
- **THEN** their single sign-on session is ended at its next request

#### Scenario: The provider is down
- **WHEN** the hub cannot read the provider's discovery document and `GET /login/oidc` is requested
- **THEN** it answers 503, and `POST /login` with a password works as before
