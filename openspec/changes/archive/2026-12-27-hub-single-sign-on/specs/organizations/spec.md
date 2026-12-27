## ADDED Requirements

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

## MODIFIED Requirements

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
