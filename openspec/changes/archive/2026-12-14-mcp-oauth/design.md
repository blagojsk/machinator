## Context

The proposal and the deltas were drafted on 2026-09-20. This file records what was checked against master at
94f5c4f, what the deltas now say differently, and the decisions the tasks lean on.

What the code has today:

- `mcpserver.Handler` (`internal/hub/mcp/mcpserver.go`) reads the bearer token, calls
  `Service.AuthenticateToken` and writes `{"error": "unauthorized"}` with a 401 through `writeUnauthorized`.
  `internal/cli/hub.go` mounts it at `/mcp` behind `MACHINATOR_HUB_API_ALLOW`.
- `Store.TokenBySecret` resolves a token by the SHA-256 of its secret in one statement that also moves
  `last_used` under the five-minute rule, and excludes a revoked or expired row in its `WHERE`.
- `tokens` has a partial unique index on `(org_id, name)` among rows that are not revoked. A token's name is
  what `Principal.Actor()` writes into every `action` event.
- There is no API route for tokens: `machinator token create`, `list` and `revoke` open the database.
- The `/login` limiter (`internal/hub/web/ratelimit.go`) is unexported: 10 attempts per 15 minutes per key.
- The MCP Go SDK in `go.mod` is v1.8.0. `auth.RequireBearerToken`, `auth.ProtectedResourceMetadataHandler`,
  `oauthex.ProtectedResourceMetadata`, `oauthex.AuthServerMeta`, `oauthex.ClientRegistrationMetadata` and
  `oauthex.ClientRegistrationResponse` exist in it; it has no authorization server.
- `project-access`, the batch's first line, adds `Principal.Reach`, `OrgStore.GrantsForMember` and the `next`
  parameter of `/login`, with `/oauth/authorize` already in its list of prefixes.

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| three columns on `tokens` | five: `user_id` and `refresh_family_hash` too | the tokens page shows "the person who consented", and "a replaced refresh token revokes the grant" cannot be told from an unknown one without something every refresh secret of the grant shares |
| a grant is "an ordinary API token", organization-wide | it reaches what the consenting member reaches, re-read at each authentication | with `project-access`, an operator limited to one project could otherwise consent their way to every project |
| paths "in `internal/hub/api`'s route table" | a package of its own, `internal/hub/oauth`, and two pages in `internal/hub/web` | none is under `/api/`; the route table feeds the OpenAPI document and the parity test, which would each need exceptions for form-encoded, bearer-less endpoints; and `/oauth/authorize` needs the session, which only `web` has |
| "Revoke button behind the same role check every other dashboard write carries" | owner and admin revoke any token; a member below that sees and revokes their own grants | the proposal's own reason for the page is that a person withdraws what they consented to, and a viewer may consent to `read` |
| the token's name is not stated | `oauth:<client name>:<email>:<client id prefix>`, one live grant per member, client and organization | names are unique among live tokens, and the name is the actor in events |
| SDK v1.7.0 | v1.8.0 | `go.mod` |
| "the next unused migration" | `034_mcp_oauth.sql` | 033 is `project-access`'s |

## Decisions

### Where each endpoint lives

| Path | Package | Behind |
|---|---|---|
| `GET /.well-known/oauth-protected-resource`, `…/mcp`, `GET /.well-known/oauth-authorization-server`, `POST /oauth/register`, `POST /oauth/token` | `internal/hub/oauth` | `MACHINATOR_HUB_API_ALLOW`, as `/mcp` is |
| `GET`/`POST /oauth/authorize`, `GET /settings/tokens`, `POST /settings/tokens/{id}/revoke` | `internal/hub/web` | `MACHINATOR_HUB_DASHBOARD_ALLOW` and the session |

A client that may reach `/mcp` must reach the endpoints that give it a token, and a person consents from the
browser they use the dashboard in, so each group takes the allowlist of the door it serves. `oauth.Handler(svc,
issuer, …)` is one `http.Handler` whose paths are spelled in that package and mounted once in
`internal/cli/hub.go` (CLAUDE.md: "The endpoint path is spelled where it is mounted and nowhere else"); it
exports `ResourceMetadataURL(issuer)`, which the hub passes to `mcpserver.Options` for the challenge. With no
`MACHINATOR_HUB_PUBLIC_URL` the handler is not mounted and the two pages are not registered, so every path is
the mux's 404, as `/signup` is outside the hosted mode. Handlers are parse, call, encode; every rule below is in
`Service` (`internal/hub/oauth.go`).

Rejected: the API route table (see the table above). Rejected: all of it in `internal/hub/web`, which would
put the token endpoint behind the dashboard's allowlist and refuse a hosted assistant that `/mcp` admits.

The limiter moves, unchanged, to `internal/hub/netaccess` as `RateLimiter`, beside `ClientIP`, which it is
always used with; `web` uses it from there and `oauth` builds its own instance for `POST /oauth/register`.
Rejected: a copy in the new package: two limiters to keep in step.

### Secrets are opaque, hashed, and compared as hashes

The access secret is made as a token's is today. The refresh secret and the authorization code are 32 bytes
from `crypto/rand`, hex. All three are stored as SHA-256 and looked up by it (CLAUDE.md: "Never store a token
… in clear. Store its SHA-256"). The PKCE check is `base64.RawURLEncoding` of `sha256.Sum256(code_verifier)`
against the stored challenge with `subtle.ConstantTimeCompare` (`.claude/rules/go.md`). No JWT, no signing key:
the proposal's reasons stand.

### One row is one grant, and a second consent replaces the first

`Service.ExchangeOAuthCode` runs one transaction: read the code row by hash, check expiry, client, redirect URI,
resource and PKCE, revoke any live token with the same `org_id`, `client_id` and `user_id`, insert the token,
delete the code. A check that fails rolls the transaction back and answers `invalid_grant`; the code stays until
its 60 seconds end, so "a code that issued nothing and a code marked used cannot both exist" holds literally.
The name `oauth:<client name>:<email>:<first eight characters of the client id>` puts the client and the person
in every `action` event the grant causes, and the id's prefix keeps two registrations of one client (a second
machine, a reinstall) from colliding on the unique index. A client's name is what a stranger registered, so it
is cut to 64 characters and anything but letters, digits, space, `.`, `-` and `_` is dropped; an empty result is
`unnamed`. A hand-made token already named so makes the insert fail on the unique index, and the consent answers
`server_error`.

### A grant reaches what its member reaches

`tokens.user_id`, with `org_id`, references `memberships` and cascades: the grant ends with the membership.
`Service.AuthenticateToken`, for a token with a `user_id`, reads the membership's role and, below `admin`, the
member's grants (`project-access`'s `GrantsForMember`), fills `Principal.Reach` from them and drops `act` from
the principal's scopes when the role is `viewer`. The row is not rewritten. This is two indexed reads on the
requests of consented tokens only; a static token's path does not change and still makes one statement. The
`last_used` rule is `TokenBySecret`'s, untouched.

A consented token never manages access unless its member may. `project-access` refuses the three grant
operations, `create_project` and writes to organization-scope variables to every principal whose `Reach` is not
everything, and the `Reach` filled here is everything only for `owner` and `admin`. So an `operator` with one
grant who consents gets a token that cannot call `grant_project_access` for that member, whatever scopes it
holds; the answer is 403 `forbidden: this needs access to every project`. Nothing in this change implements
the refusal. Task 5.3 proves it with a consented token, because the rule is only as good as the `Reach` this
change fills.

Rejected: copying the grants onto the token at consent, which leaves a token reaching a project its member was
removed from. Rejected: restricting a consented token to one project with `tokens.project_id`, which cannot
express two grants.

### Refresh is one statement, and every replaced secret of a grant is recognised by its family

A refresh secret is two parts joined by a dot, `<family>.<secret>`, each 16 random bytes in hex. The family is
drawn once, when the code is exchanged, and every refresh secret the grant ever issues begins with it; the
second part is new each time. `refresh_family_hash` holds the SHA-256 of the family and `refresh_hash` the
SHA-256 of the whole string, so neither part is stored in clear.

A refresh is one `UPDATE tokens` that sets `hash` to the new access secret's hash, `refresh_hash` to the new
refresh secret's hash, `expires_at` to an hour on and `refresh_expires_at` to 30 days on, `WHERE refresh_hash`
is the presented string's hash, `client_id` is the one given, `revoked_at IS NULL` and `refresh_expires_at` is
in the future, `RETURNING` the row. One row means the new pair is answered. No row means a second statement,
`UPDATE tokens SET revoked_at = now WHERE refresh_family_hash = <hash of the presented family> AND revoked_at
IS NULL`: a row there is a secret of this grant that is no longer the current one, however many refreshes ago
it was replaced. The grant is revoked, and an `action` event says `grant revoked: a replaced refresh token was
presented`, its actor the token's name. Either way the answer is `invalid_grant`. Two refreshes racing with one
secret cannot both win the first statement.

A thief who refreshes twice, or twenty times, therefore still loses the grant the first time the real client
presents the secret it holds, and the other way round. A string that is not a secret of any grant revokes
nothing: the family is 128 random bits known only to the client, so it cannot be guessed to revoke somebody's
grant. Rejected: one generation back in a `refresh_prev_hash` column, the first design, which a thief outruns
by refreshing twice. Rejected: the token's id in the secret with "any wrong secret for a live row revokes".
Token ids are eight hex characters (`freeID`) and are shown on the tokens page and in `token list`, so anyone
who has seen one could revoke the grant.

The cost is the standard's: a client that loses the response to a refresh and retries revokes its own grant,
and the person consents again. Both lookups are by a hash across organizations, before any organization is
known, so they are `Store.Across()` methods named `…AcrossOrganizations`, as is the code lookup; the
`organizations` spec's list of what may cross gains them at archive.

### Consent is a page behind the session, and only that

`GET /oauth/authorize` sits inside `requireViewer`'s mux but redirects an unsigned-in visitor to
`/login?next=<this path and query>` rather than to bare `/login`. `project-access` keeps a `next` of at most
2800 bytes, so a request whose path and query are longer is not sent to `/login` to be dropped there: the page
answers 400 and tells the person the client's request is too long, signed in or not, so that one request has
one answer. Registration's 512-character limit on a redirect URI leaves an ordinary request far below that;
`state` is the client's and is not capped on its own, since the total already is. A second factor, where one is held or
required, is therefore passed before the page is ever shown. The form posts the same parameters back with the
chosen organization and scopes; `POST /oauth/authorize` validates all of it again, since a form is not a
promise.

The client's name is whatever a stranger registered, so it is not what the page leads with. The page leads
with where the grant will be sent: the host of the redirect URI, port included, in the page's heading
(`<host> is asking for access to <organization>`), or `an application on this computer (port N)` for a
loopback URI. The registered name follows, smaller, as `It calls itself "<name>"`. A registered name of
"GitHub" on a redirect URI at `evil.example` then reads as what it is.

`SameSite=Lax` keeps another site from posting it with the cookie, as for every other dashboard form,
and the page is sent with `X-Frame-Options: DENY` so it cannot be framed under somebody's button. The platform
operator with no membership has no organization to choose and is told so.

`Service.AuthorizeOAuth` takes the `Viewer`, never a principal: a token cannot consent, the rule that keeps a
runbook approval out of the catalogue (`mcp` spec, "No tool approves a runbook run").

### The tokens page is a dashboard write with no API mirror

`/settings/tokens` lists and revokes through `Service.Tokens` and `Service.RevokeToken`, which apply the
visibility rule of the delta and answer `store.ErrNotFound` for a token id that is not the caller's to see.
No route under `/api/` is added, so no tool is, and the count stays 146. Rejected: `GET /api/tokens` with a
tool. Listing tokens to a token is new surface nobody asked for, and revoking by token is a way for one leaked
credential to lock an organization's operators out.

### Limits on an unauthenticated write

`POST /oauth/register` takes at most 16 KiB, at most 10 redirect URIs of at most 512 characters each, and is
limited per address as `/login` is. A redirect URI is parsed with `net/url`, never matched as a prefix:
`http://localhost.evil.example/cb` begins with `http://localhost`. It is accepted when it is absolute, has no
fragment and no userinfo, and is either `https` with a host, or `http` with a host (`URL.Hostname()`, so
without the port) that is exactly `127.0.0.1`, `::1` or `localhost`. The 512 characters, down from the first
design's 2000, are what lets an authorization request survive the sign-in (`project-access` keeps a return
address of at most 2800 bytes; "Consent is a page", above). Past 10 000 stored clients it answers 503 until the
retention ticker has deleted the unused ones. Redirect URIs match by exact string, port included, as the delta
says; a command-line client on a new loopback port registers again, which dynamic registration exists for.

## Data model

Migration `034_mcp_oauth.sql`, every statement guarded:

- `oauth_clients (id, name, redirect_uris TEXT[], created_at, last_used)`: above tenancy, no row-level
  security; it joins `aboveTenancy` in the schema test with its reason.
- `oauth_codes (hash PRIMARY KEY, client_id, org_id, user_id, scopes TEXT[], redirect_uri, code_challenge,
  resource, expires_at, created_at)`: `org_id NOT NULL`, forced row-level security, 002's policy; foreign keys
  to `oauth_clients`, `organizations` and `memberships(org_id, user_id)`, cascading.
- `tokens`: `client_id` (references `oauth_clients`, restricting its delete), `user_id` (with `org_id`
  references `memberships`, cascading), `refresh_hash`, `refresh_family_hash`, `refresh_expires_at`, all NULL;
  unique partial indexes on `refresh_hash` and on `refresh_family_hash` where not NULL; a check that `user_id`
  and `client_id` are NULL together.

Everything is additive and NULL for existing rows, so the previous release serves on the migrated schema.
`model.Token` gains `client`, `consented_by` and `refresh_expires_at`, empty for a static token.

The retention ticker deletes `oauth_codes` past `expires_at` and `oauth_clients` older than 30 days that no
`tokens` row names, through `…AcrossOrganizations` methods beside the ones it already calls.

## Surface

No tool, no command kind, no `/api/` route. Pages: the consent page and `/settings/tokens`, linked from the nav
beside Sessions and Security.

`action` events, each through `Service.action` in the grant's organization:

| Write | Actor | Subject | Message |
|---|---|---|---|
| consent approved | the person's email | the client's name | `granted <scopes> to <client>` |
| revoke on the page | the person's email | the token's name | `token <name> revoked` |
| replaced refresh token | the token's name | the token's name | `grant revoked: a replaced refresh token was presented` |

Registering a client, refusing consent and refreshing write none: the first two change nothing a tenant holds,
and a refresh every hour per client would bury the log. Everything the token then does is recorded as any
token's actions are, under its name.

## Failure modes

- **No public URL.** Nothing is mounted; `/mcp`'s 401 carries no challenge; static tokens work as before.
- **The public URL is wrong.** The client compares the issuer it discovered with the one in the metadata and
  refuses; the hub cannot detect it. The documents are built from the variable alone, never from the request.
- **A code is intercepted.** Without the verifier it exchanges for nothing, and it is dead after 60 seconds.
- **A refresh response is lost.** The retry revokes the grant (above); the person consents again.
- **The member is removed, or demoted to viewer.** The token is deleted by the foreign key, or keeps `read`
  and loses `act` at its next request.
- **The organization's subscription lapses.** `AuthenticateToken` answers its 402 as for any token, with no
  challenge header.
- **Registration is flooded.** The per-address limit, the 10 000 cap and the 30-day deletion bound it. A
  hosted assistant that registers per user from one address is held to the limiter's 10 per 15 minutes; that
  number is raised only with evidence.
- **A hub restart.** Codes, clients and tokens are rows; only the limiter's counts are lost.
- **Rollback to the previous release.** It ignores the new columns, so a consented token would authenticate
  with organization-wide reach and its stored scopes. The new paths are gone with the binary, so no new grant
  can be made, but live ones are revoked before a rollback (`machinator token list` shows a grant's client
  and person, `machinator token revoke ID` ends one); the README's install section says so (`tasks.md` 9.2).

## Testing

- `internal/hub/store` on `storetest.Open(t)`: the migration, the schema test for both tables, the code and
  refresh statements with two goroutines racing, the cascades, retention.
- `internal/hub`: `Service` rules as tables (consent bounded by role, reach from grants, re-consent, refusals).
- `internal/hub/oauth` with `httptest`: the three documents decoded into the SDK's `oauthex` types and compared
  field by field, registration, the token endpoint's two grants and every refusal's body.
- `internal/hub/mcp`: the challenge header present and absent.
- `internal/hub/web`: the consent page and the tokens page per role.
- `internal/e2e`: the whole flow driven by the SDK's own client (`auth.AuthorizationCodeHandler`), which is
  the proof that a real MCP client can follow what the hub publishes.
- A browser drive (`tasks.md` 7.4).
