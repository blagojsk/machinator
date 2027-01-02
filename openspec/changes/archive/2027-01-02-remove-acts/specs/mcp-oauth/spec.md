## MODIFIED Requirements

### Requirement: Authorization is a signed-in person's consent, bounded by their own role

`GET /oauth/authorize` SHALL require the dashboard's own session cookie and SHALL send an unsigned-in visitor
to `/login` and back, because consenting is a person's act and nothing else may perform it — the same rule
that keeps an invitation out of the tool catalogue.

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

A grant SHALL never reach more than the member who gave it. Each time it authenticates, the hub SHALL read that
member's role and, below `admin`, their project grants — see the `project-access` spec — and the token SHALL reach
those projects alone and SHALL carry `act` only while the member's role is `operator` or above. Nothing is
rewritten on the row: a member who gains or loses a grant changes what their tokens reach at the next request. A
grant given by a member below `admin` SHALL therefore be refused managing project access, whatever scopes it
carries, under the `project-access` spec's rule for a principal that does not reach every project.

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
  calls `grant_project_access` for that member on another project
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
