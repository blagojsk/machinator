## Context

What the hub has when this change starts:

- A session is one row holding the SHA-256 of a random secret. `Service.Viewer` resolves the cookie to the user
  and every membership they hold, and ends a session whose user has no second factor on a hub that requires one.
- `Service.afterPassword` is where every password proof ends: a pending sign-in when the user has a factor or the
  hub requires one, a session otherwise.
- `/login` keeps a valid `?next=` in a cookie with `Path=/login`, and only its own invitation and authorize
  pages are accepted there.
- `internal/oidc` does not exist. `golang.org/x/oauth2` is an indirect dependency; importing it would make it
  direct, which is a `go.mod` change.

One word in code, flags, errors and specs: *issuer*, as the deferred change `single-sign-on` uses it. The
dashboard says "single sign-on".

## Decisions

### One provider for the whole hub, named by its operator

The `configuration` spec is where a hub-wide choice lives, so the provider is five variables, four of them with a
flag. Rejected: the deferred change's provider per organization, which is chosen by an organization's owner, binds
sessions, creates accounts and refuses the platform operator; none of that fits a provider the operator chooses
for people who already have accounts.

The two can coexist. This change starts at exactly `GET /login/oidc`; the deferred change's
`GET /login/oidc/{organization}` is a different pattern, and `callback` stays the one literal under it. A start
route named `/login/oidc/start` is rejected: it would collide with an organization called `start`.

### The link is the operator's pin, and email is never matched

`MACHINATOR_HUB_OIDC_SUBJECTS` holds `email=subject` pairs, and the hub matches the ID token's `sub` against them
and nothing else. The first link is made like this: the operator configures the provider with no pins; each person
signs in once and is refused with their subject on the page; the operator adds `email=subject` and restarts.

Rejected: matching the provider's email, even once. Whoever can make the provider state a given address would
become that hub user, the platform operator included, and providers differ on whether they say an address is
verified. A "trust the provider's email" setting shows the risk and does not remove it. Rejected: links stored in
the database, which need a migration (CLAUDE.md, "Never, unless explicitly asked"), a command and two store
methods to save a restart per person.

A pinned platform operator gets the session a password and a code would give. Whoever can write the hub's
environment can already run `machinator admin add` on the same host, so the pin adds no power. No user and no
membership is created from the provider; a person joins by invitation or `machinator user add` as before, and is
pinned afterwards.

### The provider's sign-in stands in for the second factor

A sign-in through the provider opens a session directly, with no pending sign-in, whether or not the person has a
TOTP factor and whether or not the hub requires one. A pinned person who signs in with a password is treated
exactly as today. Rejected: asking for this hub's code as well, which asks twice. Rejected: reading `amr` or
`acr`, `prompt=login` or `max_age`; the operator chose the provider and trusts its sign-in, and a later setting can
demand a claim.

So a hostile provider, or an administrator of it, can sign in as any pinned person with no further factor. That is
what trusting its second factor means, and it cannot be narrowed here.

### The session is marked by its secret, not by a column

The secret is `sso-<tag>-` followed by 32 random bytes in hex, where the tag is the first 16 hex characters of
SHA-256 over the issuer, a zero byte and the subject. The stored hash is of the whole value, so prefix and tag are
authenticated by the row lookup: a password session's cookie cannot be turned into one, and a tag cannot be
swapped, without a SHA-256 preimage. `Service.Viewer` ends an `sso-` session unless the provider is on and the tag
equals the tag of the pin the user's email has now. Removing a pin, pinning the email to another subject, changing
the issuer and turning the provider off therefore end the sessions made under the old state at their next request,
with no command. Rejected: a `sessions` column, which needs a migration.

The lifetime is `SessionTTL`, 30 days, like every session. "Sign out everywhere" and the two-factor resets end
these sessions like any other. `/settings/security` writes still ask for the password.

### Password sign-in stays for everybody

It needs nothing from the provider, so it is the way in when the provider is down. Rejected: closing it to pinned
people, or requiring single sign-on of anyone.

### Hosted mode is refused

`--hosted` with a provider configured refuses to start: a hub-wide provider is the self-hosted operator's, and the
hosted mode's answer is the deferred per-organization change.

### Nothing is fetched at start

Discovery runs at the first sign-in and is cached for an hour; a failure is remembered for a minute. Rejected: a
start-up check of the provider. A hub that waited on its provider could not start during the provider's outage,
and password sign-in, the recovery path, would be down with it.

While the document is cached, a provider that has gone down is still redirected to, and the browser shows its own
error; the sign-in page says `single sign-on is unavailable; sign in with your password` when the hub itself cannot
reach what it needs.

### OpenID Connect on the standard library, in a package that knows no user

`internal/oidc` takes an `*http.Client` and a clock: discovery, the authorization URL (`response_type=code`,
`scope=openid email`, `state`, `nonce`, `code_challenge` S256), the code exchange with `client_secret_basic`, and
verification of the ID token. `.claude/rules/go.md` asks whether a dependency is more than a few hundred lines of
standard library; this is not, and `go.mod` does not change. Rejected: an OpenID Connect or JWT library, and
`golang.org/x/oauth2`. Rejected: trusting the token unverified because it came over TLS from the token endpoint.

- Discovery is read at `<issuer without a trailing slash>/.well-known/openid-configuration`; its `issuer` must
  equal the configured one byte for byte, and its authorization, token and key endpoints must be `https`; `http`
  on a loopback host is allowed only when the issuer is itself `http` on one.
- Every response is read to at most 1 MiB, under a ten-second timeout, and redirects are not followed.
- The ID token has three segments; `alg` is exactly `RS256` and there is no `crit` header; the key is chosen by
  `kid`, or is the only RSA key when the token names none; the modulus is at least 2048 bits; `iss` equals the
  issuer; `aud` holds the client id, and `azp` equals it when there are several; `exp` is not past and `iat` is at
  most a minute ahead; `nonce` is compared in constant time; `sub` is non-empty and at most 255 bytes. An unknown
  `kid`, and a signature that fails for a token naming none, each refetch the key set once, at most once a
  minute.
- A provider that does not answer usably is `ErrUnavailable`, a refused client included, since the person can do
  nothing about it; `invalid_grant` from the token endpoint is `ErrCodeRefused`, since starting again helps; a token
  that fails a check is `ErrInvalidToken`. An error names the step, the status code and the provider's error code
  when that is at most 64 characters of `[a-z_]`, so a wrong client secret reads `invalid_client` in the log.
- ES256, `client_secret_post` and `private_key_jwt` are left out; each is one more case later.

The issuer is the operator's own choice on a self-hosted hub, so no outbound address filter is applied to it.

### The attempt is one cookie

`machinator_oidc` holds `v1.<state>.<nonce>.<verifier>` (`HttpOnly`, `SameSite=Lax`, `Secure` over TLS,
`Path=/login/oidc`, `Max-Age` 600) and is cleared on every callback. Rejected: holding attempts in the hub's
memory, which a stranger could fill. `Lax` cookies are sent on the callback, a top-level `GET` from the provider's
site; `form_post` is never requested, since `Lax` cookies are not sent on a cross-site `POST`, and `Strict` would
break the callback. The return address of `/login` (`Path=/login`) reaches the callback, so a consent request
started signed-out comes back to the consent page.

The entry is a plain link, not a form: where a reverse proxy adds `form-action 'self'`, some browsers block a form
whose submission redirects to the provider.

### A limiter of its own

The callback allows 10 per 15 minutes and client address, separate from the `/login` window as sign-up's is: mistyped
passwords must not close the provider's way in, nor the reverse. The cookie is unsigned, so each forged pair of cookie
and state makes the hub call the token endpoint. It is counted only once the two match, since only then is the
provider called: a stranger's link to the callback cannot spend a person's window. The start is not counted, for the
same reason: any page can make a visitor's browser send it, and it reaches the provider only through the discovery
cache. The limiter and that cache live in the one hub process, as the `/login` limiter does.

### Logging without secrets

Logged: issuer, subject, the provider's email claim as an attribute marked as the provider's word, the user's email,
the refusal's reason, and the provider's `error` parameter when it is at most 64 characters of `[a-z_]`. A provider
that cannot be reached is logged when it is asked, at most once a minute, and not for each request that meets the
remembered failure. Never logged and never in an error text: the client secret, the code, state, nonce, verifier, the
ID token, a token response body and `error_description`. A sign-in writes no `action` event, as a password sign-in
writes none, and the link is configuration and not a write through the hub.

## Takeover cases

| Case | What happens |
|---|---|
| The provider states a hub user's email under another subject | Refused: the subject is not pinned |
| A pinned subject, the user exists and is active | Signed in as that user, `is_admin` included |
| A pinned email with no user, or a deactivated one | Refused; nothing is created |
| A pin removed, changed, the issuer changed or the provider turned off | The `sso-` session ends at its next request |
| A stolen `sso-` cookie | As any session: "sign out everywhere", or removing the pin |
| An MCP grant consented to in an `sso-` session | Outlives the pin: it is a token, and is revoked as one |
| A forged or replayed callback: no cookie, wrong `state`, another browser | Refused before any request to the provider |
| A stolen authorization code | Useless without the verifier in the victim's cookie; the nonce ties the token |
| A token signed with `none`, HS256 or another key | Refused |
| `next` pointing off the hub | Unchanged: only the invitation and authorize pages |

Removing a pin ends sessions and no token. A grant consented to in an `sso-` session stays until it is revoked on
`/settings/tokens`, by the person who consented or by an owner or admin of that organization, or with
`machinator token revoke` by whoever runs the hub. Nothing here revokes it.

After a change of issuer the pins must be made again, since subjects are per issuer. The hub cannot tell that a
pin was written for the old one; the start-up line names the issuer beside the number of pins.

## Rolling back

No schema to undo. An earlier release ignores the variables and refuses unknown flags, so a unit that passes
`--oidc-` flags drops them first; the docs use variables. To an earlier release an `sso-` session is an ordinary
session: with the requirement on it ends one whose user has no factor, and keeps one whose user has a factor until
it expires. The rows cannot be told apart in SQL, so to be strict the pinned people use "sign out everywhere", or
their sessions are deleted by `user_id`, before the rollback.

## The browser drive

The drive runs against the test issuer of `internal/oidc/oidctest`, served in clear on a loopback address by
`internal/oidc/oidctest/serve`: an `http` issuer is allowed on a loopback host, and a browser and a separately
started hub would not trust a test certificate. No container image is needed.

## Other open changes

`change-password` modifies other requirements of `organizations` and `dashboard` than this change does.
