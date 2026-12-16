## Status

Approved 2026-12-11 (owner: "Proposed order (Recommended)", issue #178); batch 3, `batch/people`; nothing is
built yet. It is the third line of the batch, built on `project-access`, and holds migration
`034_mcp_oauth.sql`.

The owner asked for migration `034_mcp_oauth.sql` on 2026-12-14 ("Yes, all three", for 033, 034 and 035).

The owner approved the plan's five product decisions on 2026-12-14 ("Yes, approve all five"). Two are this
change's:

4. A token a person consented to is bounded by that member's role and project grants, re-read at each
   authentication.
5. Owners and admins see and revoke any token; other members see and revoke only their own grants.

The review of PR #185 (finding F1) follows from decision 4 and from `project-access`'s decision 3: a consented
token is refused grant management and project creation unless its member is an owner or an admin, because only
their reach is everything.

## Why

**What.** The hub as an OAuth 2.1 authorization server for the MCP clients that cannot carry a static bearer
token: protected resource metadata at `/.well-known/oauth-protected-resource`, authorization server metadata,
dynamic client registration, the authorization code flow with PKCE, and refresh tokens — issuing the same
organization-scoped tokens with the same `read` and `act` scopes every other client uses, after a person has
said yes on a consent page in the dashboard.

**Why this shape.** A static bearer token is the right credential for a CLI on an operator's own machine and
the wrong one for an assistant somebody else hosts: there is no safe way to paste a long-lived `act` token
into a service, and no way to see afterwards which of them holds one. The MCP authorization specification
already says what a remote client expects, and it is the ordinary OAuth 2.1 shape — discover the resource,
discover the authorization server, register, send the person to `/oauth/authorize`, exchange a code with a
PKCE verifier, refresh. What the hub adds is that consent is a signed-in person's act and the thing it mints
is an ordinary row in `tokens`: organization-scoped, scope-checked per tool, revocable, and stored as its
SHA-256 like every other token machinator holds.

**No new dependency.** The MCP Go SDK at v1.8.0 carries the client half of this — `auth.AuthorizationCodeHandler`,
its token sources, `oauthex.RegisterClient` — and, on the server side, only `auth.RequireBearerToken` and
`auth.ProtectedResourceMetadataHandler`. There is no authorization server in it. So the authorization
endpoint, the token endpoint, dynamic client registration and PKCE verification are written here, against the
standard library: PKCE S256 is `crypto/sha256` and `encoding/base64`, an opaque secret is `crypto/rand`, and
the two metadata documents are `encoding/json` over `oauthex.ProtectedResourceMetadata` and
`oauthex.AuthServerMeta`, which the SDK already defines. `golang.org/x/oauth2` is not adopted: it is a client
library, it would be a fourth dependency, and nothing here needs it.

**What is deliberately not built.** No JWT: access tokens stay opaque, because the hub is its own resource
server and a token it can look up is a token it can revoke in one write. No OpenID Connect provider role: the
hub does not become an identity provider for anything else, has no `id_token`, no UserInfo endpoint and no
signing key to rotate. The change `single-sign-on` is the hub as an OpenID Connect *client* —
a member signing in through somebody else's identity provider — which is this arrow pointing the other way,
and neither change depends on the other.

**Why it waits.** On nothing technical. Every piece of it is the standard library over tables that look like
the ones the store already has, and the tokens it issues are the tokens the API already authenticates. It
waits because it is worth building when a remote MCP client is what somebody is actually connecting — a
hosted assistant rather than a CLI — and until then a static bearer token is simpler for everybody.

## What Changes

- Adds `GET /.well-known/oauth-protected-resource` and `GET /.well-known/oauth-protected-resource/mcp`,
  naming `/mcp` as the protected resource and this hub as its authorization server.
- Adds `GET /.well-known/oauth-authorization-server`, naming the endpoints below, `code` as the only response
  type, `S256` as the only code challenge method, and `read` and `act` as the scopes supported.
- Adds `POST /oauth/register`, dynamic client registration for public clients only — no client secret is
  issued, so none is stored — rate-limited per address like `/login`.
- Adds `GET`/`POST /oauth/authorize`, a consent page in the dashboard behind the person's own session cookie,
  and `POST /oauth/token` for the authorization code exchange and the refresh.
- Adds `/settings/tokens`, the dashboard page the organization's API tokens are listed and revoked on, which
  does not exist today — `mach token list` and `mach token revoke` are the only doors — and which is where a
  person sees and withdraws what they consented to.
- Adds two tables in migration `034_mcp_oauth.sql`, `oauth_clients` and `oauth_codes`, and five columns on
  `tokens`: `client_id`, `user_id`, `refresh_hash`, `refresh_family_hash` and `refresh_expires_at`, so one token
  row is one grant. `user_id` is the member who consented, which the tokens page shows and which bounds what
  the grant reaches; `refresh_family_hash` is what lets any replaced refresh token be recognised.
- Bounds a grant by the member who gave it: it reaches the projects that member reaches under
  `project-access`, re-read at each authentication.
- Adds an `action` event naming the actor on every grant issued and every grant revoked.
- Adds a `WWW-Authenticate` header to `/mcp`'s 401 alone, which is how a client discovers any of the above.
- Changes nothing for a static bearer token: it authenticates at `/mcp` and under `/api/*` exactly as it does
  today, and a hub with no `MACHINATOR_HUB_PUBLIC_URL` set serves none of this.
- Adds no command kind, no MCP tool and no dependency.

## Capabilities

### New Capabilities

- `mcp-oauth`: the hub as an OAuth 2.1 authorization server for MCP clients — the two metadata documents,
  dynamic client registration, the authorization code flow with PKCE, refresh tokens, the consent page, and
  the tokens page a grant is revoked from.

### Modified Capabilities

- `api`: `/mcp`'s 401 gains a `WWW-Authenticate` challenge naming the protected resource metadata URL. Every
  other refusal, under `/api/*` and `/api/agent/*` alike, is the same bare 401 it is today.
- `mcp`: client configuration gains a second way in — a client that discovers and registers rather than being
  handed a token. The static bearer token's own configuration is unchanged.

## Prerequisites

none (Blagoj); `organizations` carries the sign-in session the consent page sits behind, and `api` and `store`
carry the `tokens` table this issues into. Both are built.

## Impact

Builds on `api`, `organizations`, `store`, `dashboard` and `project-access`. Adds two tables and five columns
in `store`. The three `/.well-known` paths, `POST /oauth/register` and `POST /oauth/token` are served by a new
package, `internal/hub/oauth`, mounted beside `/mcp` behind the same address allowlist; none of them is under
`/api/`, so the API's route table, its OpenAPI document and the tool parity test do not change.
`/oauth/authorize` and `/settings/tokens` are dashboard pages in `internal/hub/web`, behind the session.
`internal/hub/mcp` changes in one place only: the 401 it already writes gains a header.

`MACHINATOR_HUB_PUBLIC_URL` becomes what switches this on, since an OAuth issuer is an absolute URL and there
is nothing to publish without one. A hub without it SHALL answer 404 at every path above, which is what a
self-hosted hub reached only over a private address gets by default.
