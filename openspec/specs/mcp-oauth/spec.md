# mcp-oauth Specification

## Purpose
MCP OAuth is the hub acting as an OAuth 2.1 authorization server for the MCP clients that cannot carry a
static bearer token: the two metadata documents a client discovers it through, dynamic client registration,
the authorization code flow with PKCE, refresh tokens, the consent page a person says yes on, and the page a
grant is revoked from. What it mints is an ordinary API token — organization-scoped, `read` and `act`,
recorded as its SHA-256 — so everything downstream of it is unchanged.

## Requirements

### Requirement: The authorization server serves only where a public URL is configured

Every path this capability adds SHALL be served only when `MACHINATOR_HUB_PUBLIC_URL` is set, and SHALL answer
a plain 404 otherwise. An OAuth issuer is an absolute URL that a client compares against the one it
discovered; a hub that does not know its own external address cannot publish one, and publishing a guess
would hand a client a mismatch it is required to refuse.

The issuer SHALL be exactly `MACHINATOR_HUB_PUBLIC_URL` with no trailing slash, and every endpoint URL in
either metadata document SHALL be built from it.

#### Scenario: A hub with no public URL serves none of this
- **WHEN** `MACHINATOR_HUB_PUBLIC_URL` is unset and a client requests any `/.well-known/oauth-*` or `/oauth/*`
  path
- **THEN** the hub answers a plain 404
- **AND** a static bearer token still authenticates at `/mcp` and under `/api/*` exactly as before

### Requirement: A client discovers the authorization server from the 401 at /mcp

`/mcp` SHALL answer an unauthenticated request with 401 and the header

```
WWW-Authenticate: Bearer resource_metadata="<issuer>/.well-known/oauth-protected-resource/mcp"
```

and SHALL keep the body it answers today, `{"error": "unauthorized"}`. The header SHALL be added at `/mcp`
alone: `/api/*` and `/api/agent/*` SHALL keep the bare 401 the `api` spec requires, because neither is a
protected resource a client is expected to negotiate for.

`GET /.well-known/oauth-protected-resource` and `GET /.well-known/oauth-protected-resource/mcp` SHALL both
answer an `oauthex.ProtectedResourceMetadata` document naming `<issuer>/mcp` as the resource,
`[<issuer>]` as `authorization_servers`, and `["read", "act"]` as `scopes_supported`. Both paths SHALL answer
the same document, since a client may ask for either.

`GET /.well-known/oauth-authorization-server` SHALL answer an `oauthex.AuthServerMeta` document carrying the
issuer, `<issuer>/oauth/authorize`, `<issuer>/oauth/token`, `<issuer>/oauth/register`,
`response_types_supported` `["code"]`, `grant_types_supported` `["authorization_code", "refresh_token"]`,
`code_challenge_methods_supported` `["S256"]`, `token_endpoint_auth_methods_supported` `["none"]` and
`scopes_supported` `["read", "act"]`.

All three documents SHALL be readable without any credential, SHALL be identical across requests for one
configuration, and SHALL be `application/json`.

#### Scenario: An unauthenticated MCP request names where to authenticate
- **WHEN** a request reaches `/mcp` with no bearer token
- **THEN** the hub answers 401 with the body `{"error": "unauthorized"}`
- **AND** the response carries a `WWW-Authenticate: Bearer` challenge whose `resource_metadata` is
  `<issuer>/.well-known/oauth-protected-resource/mcp`

#### Scenario: An API route's 401 is unchanged
- **WHEN** a request reaches a route under `/api/*` with no bearer token
- **THEN** the hub answers the same bare 401 it answers today, with no `WWW-Authenticate` header

#### Scenario: The two metadata documents name only what this hub implements
- **WHEN** a client reads `/.well-known/oauth-authorization-server`
- **THEN** `code_challenge_methods_supported` is `["S256"]` alone, `token_endpoint_auth_methods_supported` is
  `["none"]` alone, and `scopes_supported` is `["read", "act"]`

### Requirement: Registration creates a public client and never a secret

`POST /oauth/register` SHALL accept an `oauthex.ClientRegistrationMetadata` body and SHALL create a public
client: it SHALL answer `client_id`, the registered `redirect_uris`, `token_endpoint_auth_method` `none` and
no `client_secret`, because a public client proves itself with PKCE and a secret it could not keep would be
one more secret to store.

`redirect_uris` SHALL be required, and each SHALL be parsed as a URL and judged by its parts, never by how its
text begins: it SHALL be absolute, SHALL carry no fragment and no userinfo, SHALL be at most 512 characters,
and SHALL be either `https` with a host or `http` with a host that is exactly `127.0.0.1`, `[::1]` or
`localhost`, with any port. Anything else SHALL be refused with `invalid_redirect_uri`. A redirect URI SHALL be
compared at the authorization endpoint by exact string match — never by prefix, since a prefix match is how an
open redirect is built.

Registration SHALL be rate-limited per address exactly as `/login` is, since it is an unauthenticated write, and SHALL
take a body of at most 16 KiB and at most 10 redirect URIs. Once 10 000 clients are stored it SHALL answer 503
`temporarily_unavailable` until the retention ticker has deleted the unused ones. A registered client that no grant
names SHALL be deleted by the retention ticker after 30 days — it is the store's job, run from the one ticker, and
nothing else deletes.

| Table | Holds |
|---|---|
| `oauth_clients` | id (the `client_id`), name, redirect_uris, created_at, last_used |

`oauth_clients` SHALL NOT be a tenant table: a client registers before anyone has consented, so it belongs to
no organization until a grant names one, and the `organizations` spec's list of tables outside row-level
security SHALL name it. What a client may reach is decided entirely by the token a person consents to issue.

#### Scenario: A host that only begins like loopback is refused
- **WHEN** a client registers `http://localhost.evil.example/cb`, `http://127.0.0.1.evil.example/cb` or
  `http://localhost@evil.example/cb`
- **THEN** the hub answers `invalid_redirect_uri` and stores no client

#### Scenario: Registration answers a client id and no secret
- **WHEN** a client posts a valid registration with one `https` redirect URI
- **THEN** the hub answers a `client_id`, that redirect URI, `token_endpoint_auth_method` `none`, and no
  `client_secret`

#### Scenario: A redirect URI that is neither https nor loopback is refused
- **WHEN** a registration names a redirect URI that is neither `https` nor a loopback `http` address
- **THEN** the hub refuses it with `invalid_redirect_uri`

### Requirement: Authorization is a signed-in person's consent, bounded by their own role

`GET /oauth/authorize` SHALL require the dashboard's own session cookie and SHALL send an unsigned-in visitor
to `/login` and back, because consenting is a person's act and nothing else may perform it — the same rule
that keeps a runbook approval out of the tool catalogue.

It SHALL take `client_id`, `redirect_uri`, `response_type=code`, `code_challenge`, `code_challenge_method=S256`,
`state`, `scope` and `resource`, and SHALL refuse the request before showing anything when `client_id` is
unknown, `redirect_uri` is not one the client registered, `response_type` is not `code`,
`code_challenge_method` is not `S256`, or `resource` is not `<issuer>/mcp`. A refusal for an unknown client or
an unregistered redirect URI SHALL be shown to the person and SHALL NOT be redirected anywhere, since there is
no address it is safe to send it to.

A request whose path and query together are longer than the 2800 bytes `/login` keeps as a return address (the
`organizations` spec) SHALL be refused the same way, shown and not redirected, whether or not the visitor holds
a session, and SHALL NOT be sent to `/login`, so that a person never signs in only to find the request gone.

The page SHALL show, most prominently, the host and port of the redirect URI the grant would be sent to, or that
it is an application on this computer when that host is loopback, since the client's name is whatever a stranger
registered. The heading SHALL read `<host> is asking for access to <organization>`, `<host>` being the redirect URI's
host and port, and the registered name SHALL appear below it in the sentence `It calls itself "<name>"`. The page SHALL
also show the organization the grant would act in and the scopes asked for, and SHALL let the person choose the
organization when they are a member of more than one. The scopes granted SHALL be bounded by the person's own role in
that organization: a member who may not act SHALL NOT be able to grant `act`, and a scope asked for and not grantable
SHALL be dropped rather than refusing the whole request, with the page saying so. The page SHALL also say that the grant
reaches the projects the person reaches and no others.

`POST /oauth/authorize` SHALL be the decision. Approving SHALL write one `oauth_codes` row and redirect to the
registered `redirect_uri` with `code` and the `state` it was given, unchanged. Refusing SHALL redirect with
`error=access_denied` and the same `state`.

| Table | Holds |
|---|---|
| `oauth_codes` | hash (SHA-256 of the code), client_id, org_id, user_id, scopes, redirect_uri, code_challenge, resource, expires_at, created_at |

A code SHALL live 60 seconds, SHALL be usable once, and SHALL be stored as its SHA-256 — never in clear, like
every other secret machinator holds. `oauth_codes` SHALL be a tenant table with `org_id NOT NULL`, row-level
security forced, and the one policy every tenant table carries, so the schema test passes it without being
told about it.

#### Scenario: An unsigned-in visitor is sent to sign in first
- **WHEN** a client sends a person to `/oauth/authorize` and they hold no session
- **THEN** the hub sends them to `/login` and back to the consent page afterwards

#### Scenario: The page says where the grant goes, not only what the client calls itself
- **WHEN** a client registered as `GitHub` with the redirect URI `https://evil.example/cb` sends a person to
  the consent page
- **THEN** the page's heading names `evil.example`, and `GitHub` appears only as what the client calls itself

#### Scenario: A request too long to survive a sign-in is refused before it
- **WHEN** a visitor, signed in or not, opens `/oauth/authorize` with a path and query longer than 2800 bytes
- **THEN** the hub shows a refusal saying the request is too long and redirects nowhere

#### Scenario: A viewer cannot grant the act scope
- **WHEN** a member holding `viewer` in the chosen organization consents to a request asking for `read act`
- **THEN** the grant carries `read` alone, and the page says the `act` scope was not theirs to give

#### Scenario: An unregistered redirect URI is never redirected to
- **WHEN** `/oauth/authorize` is called with a `redirect_uri` the client did not register
- **THEN** the hub shows the person a refusal and redirects nowhere

#### Scenario: Refusing consent tells the client so
- **WHEN** a person refuses at the consent page
- **THEN** the hub redirects to the registered `redirect_uri` with `error=access_denied` and the `state` it
  was given

### Requirement: The token endpoint verifies PKCE by hand and issues an ordinary token row

`POST /oauth/token` SHALL accept `application/x-www-form-urlencoded` and SHALL support exactly two grants.

For `grant_type=authorization_code` it SHALL take `code`, `code_verifier`, `client_id`, `redirect_uri` and
`resource`, and SHALL issue nothing unless all of these hold: the code's SHA-256 names an unexpired, unused
row; that row's `client_id`, `redirect_uri` and `resource` match what was sent; and the base64url of
`SHA-256(code_verifier)`, unpadded, equals the stored `code_challenge`. The verification SHALL be written here
against `crypto/sha256` and `encoding/base64`, since the SDK carries PKCE for a client and not for a server.
The code SHALL be consumed in the same transaction that issues the token, so a code that issued nothing and a
code marked used cannot both exist.

For `grant_type=refresh_token` it SHALL take `refresh_token` and `client_id`, SHALL issue a new access secret and a new
refresh secret, and SHALL replace both hashes on the same row — a used refresh token SHALL never be accepted again. A
refresh token presented after it has been replaced, however many refreshes ago, SHALL revoke the grant it belonged to
and refuse, since the only way to hold a replaced refresh token is to have taken a copy of one. Every refresh secret of
one grant SHALL therefore have the form `<family>.<secret>`, the family value being the same random one for the grant's
whole life and drawn when the grant is issued and stored as its SHA-256, and a presented secret whose family names a
live grant and which is not that grant's current secret SHALL revoke it. A string that belongs to no grant SHALL revoke
nothing.

What is issued SHALL be a row in `tokens` and nothing new: `org_id` the organization consented in, `scopes` the
scopes granted, `hash` the SHA-256 of the access secret, `name` `oauth:<client name>:<email>:<the first eight
characters of the client id>`, and five added columns —

| Column on `tokens` | Holds |
|---|---|
| `client_id` | the `oauth_clients` row this grant was issued to; NULL for every token `mach token create` mints, which is every token that exists today |
| `user_id` | the member who consented; with `org_id` it references `memberships` and cascades, so a grant ends with the membership it was given under; NULL where `client_id` is |
| `refresh_hash` | SHA-256 of the refresh secret; NULL for a token with no refresh |
| `refresh_family_hash` | SHA-256 of the family value every refresh secret of this grant begins with, which is how a replaced one is recognised at any distance; NULL for a token with no refresh |
| `refresh_expires_at` | when the refresh secret stops working; NULL for a token with no refresh |

A member SHALL hold at most one live grant per client in one organization: consenting again SHALL revoke the
earlier row in the transaction that writes the new one, which is also what keeps the name unique among live
tokens.

A grant SHALL never reach more than the member who gave it. Each time it authenticates, the hub SHALL read
that member's role and, below `admin`, their project grants — see the `project-access` spec — and the token
SHALL reach those projects alone and SHALL carry `act` only while the member's role is `operator` or above.
Nothing is rewritten on the row: a member who gains or loses a grant changes what their tokens reach at the
next request. A grant given by a member below `admin` SHALL therefore be refused managing project access,
creating a project and writing an organization-scope variable, whatever scopes it carries, under the
`project-access` spec's rule for a principal that does not reach every project.

A member who has been deactivated SHALL hold no grant that works: their access secret SHALL NOT authenticate,
and the code exchange and the refresh SHALL be refused as `invalid_grant`.

One row SHALL therefore be one grant, which is what makes revoking it one write. The access secret SHALL
expire in one hour through the `expires_at` the `tokens` table already carries, and the refresh secret in 30
days. Neither secret SHALL be stored in clear and neither SHALL be shown again.

`last_used` SHALL move under the rule it already has: only when what is stored is older than five minutes, so
a client refreshing in a loop does not put a row write on every call.

Every refusal SHALL be the OAuth error body — `{"error": "invalid_grant"}` and its kin — and SHALL NOT say
which of the checks failed.

#### Scenario: A code redeemed with the wrong verifier is refused
- **WHEN** a code is presented with a `code_verifier` whose base64url SHA-256 is not the stored challenge
- **THEN** the hub answers `invalid_grant` and issues nothing
- **AND** the answer does not say which check failed

#### Scenario: A grant reaches only what its member reaches
- **WHEN** a member holding `operator` with a grant on one project consents, and the client lists projects
- **THEN** the listing carries that one project
- **AND** after the member's grant is revoked the same token lists `[]`

#### Scenario: A code cannot be redeemed twice
- **WHEN** a code that has already been exchanged is presented again
- **THEN** the hub answers `invalid_grant`

#### Scenario: A grant cannot widen the reach of the member who gave it
- **WHEN** a member holding `operator` with a grant on one project consents to `read act`, and the client
  calls `grant_project_access` for that member on another project, or `create_project`
- **THEN** the hub answers 403 and writes nothing

#### Scenario: A replaced refresh token revokes the grant
- **WHEN** a refresh token that has already been replaced by a refresh is presented
- **THEN** the hub refuses it and marks the `tokens` row revoked

#### Scenario: A refresh token replaced several refreshes ago still revokes the grant
- **WHEN** a grant has been refreshed three times and the first refresh token it was issued is presented
- **THEN** the hub refuses it and marks the `tokens` row revoked, and the current access secret stops working

#### Scenario: A made-up refresh token revokes nothing
- **WHEN** a string that is no grant's refresh token, past or present, is presented
- **THEN** the hub answers `invalid_grant` and no `tokens` row changes

#### Scenario: The token issued is an ordinary API token
- **WHEN** a grant is issued and the client calls a tool at `/mcp` with the access secret
- **THEN** `AuthenticateToken` resolves it exactly as it resolves a token `mach token create` printed, and
  every scope check, organization scope and `action` event is unchanged

### Requirement: A grant is visible and revocable on the dashboard, and every change is an action event

The dashboard SHALL serve `/settings/tokens`, listing the organization's API tokens — name, scopes,
`created_at`, `last_used`, `expires_at`, `revoked_at`, and, for a grant, the client that holds it and the
person who consented — with a Revoke button. A member holding `owner` or `admin` SHALL see every token of the
organization and SHALL be able to revoke any of them; a member below that SHALL see only the grants they
consented to themselves and SHALL be able to revoke those, and a token id that is not theirs SHALL answer 404.
The page does not exist today; `mach token list` and `mach token revoke` are the only doors, and a person who
consented in a browser should be able to withdraw it in the same browser.

Revoking SHALL mark the row revoked without deleting it, exactly as `machinator token revoke` does, and SHALL
stop the access secret and the refresh secret together, since they are one row.

Revoking SHALL be a `POST /settings/tokens/{id}/revoke`. Issuing a grant and revoking one SHALL each record an
`action` event naming the actor — the person who consented, or the person who revoked — exactly as every other
action does, with these three messages:

| Write | Actor | Subject | Message |
|---|---|---|---|
| consent approved | the person's email | the grant's token name | `<email> granted <scopes> to <client> (<id8>)` |
| revoke on the page | the person's email | the token's name | `token <name> revoked` |
| a replaced refresh token presented | the token's name | the token's name | `grant revoked: a replaced refresh token was presented` |

`<id8>` is the first eight characters of the client's id, the same that the grant's name ends with, so that the
consent and every later event of the grant name one thing.

Registering a client, refusing consent and refreshing SHALL write none.

There SHALL be no `POST /oauth/revoke`: a client that wants to stop using a grant stops using it, and taking
one away is the act of the person who gave it. Adding the endpoint later is a change, not an oversight found
later.

#### Scenario: A person revokes a grant they consented to
- **WHEN** a person revokes a grant on `/settings/tokens`
- **THEN** the row is marked revoked, its access and refresh secrets both stop working, and an `action` event
  names them

#### Scenario: Consenting records an action event
- **WHEN** a person approves a consent request
- **THEN** the system records an `action` event naming them as the actor

### Requirement: A static bearer token is unaffected by any of this

A token `machinator token create` printed SHALL authenticate at `/mcp` and under `/api/*` exactly as it does
today: no discovery, no registration, no consent, no expiry it did not already have, and no `client_id`, which
is NULL on every row that exists. The `mcp` spec's own client configuration — one header against one URL —
SHALL remain the documented way to connect a CLI.

#### Scenario: A CLI configured with a static token keeps working
- **WHEN** a client is configured with `Authorization: Bearer <token>` against `/mcp` after this ships
- **THEN** it authenticates and sees the same catalogue, with nothing to discover and nobody to consent
