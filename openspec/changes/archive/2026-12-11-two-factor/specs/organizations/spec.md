## ADDED Requirements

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
codes from `MACHINATOR_SECRETS_KEY`, and nothing else: a stolen table cannot be searched without the key, and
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
  false SHALL get a pending sign-in instead and SHALL be redirected to `GET /login/two-factor/enrol`.
- Wherever a session is resolved, a session whose user's `totp_enabled` is false SHALL be ended and treated as
  no session: a page redirects to `/login` and a `/ui/` request answers 401. This covers a session opened
  before the requirement was switched on and a session of a person whose second factor was reset.

Such a person SHALL reach `/login`, the routes under `/login/two-factor`, `/logout`, `/static/`, a public
`/status/{slug}` and, in the hosted mode, `/signup`, and nothing else.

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

#### Scenario: A signed-in user switches organizations through the nav switcher
- **WHEN** a user who belongs to several organizations selects one from the switcher
- **THEN** the dashboard sets a second cookie naming that organization
- **AND** every later request checks that cookie against the user's memberships rather than trusting it outright

#### Scenario: A right password alone sets no session cookie for a user with a second factor
- **WHEN** a user whose `totp_enabled` is true submits the right password at `/login`
- **THEN** the response sets no session cookie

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

### Requirement: A named set of tables carry no organization column and no row-level security policy

The system SHALL exempt exactly these tables from `org_id`, row-level security and a policy: `organizations`,
`users`, `memberships`, `invitations`, `sessions`, `recovery_codes`, `schema_migrations`, and the hosted mode's
`plans` (the price list: the same rows for every organization, written by the operator alone), `billing_events`
(the provider's delivery ledger, keyed by an event id that arrives before any organization has been resolved
from it) and `hub_settings` (what the running hub is, written by the hub and read by the operator's own
commands). `recovery_codes` is exempt because a recovery code is how a person signs in, and a person is above
tenancy exactly as `users` and `sessions` are. Every other table SHALL have `org_id`, row-level security and a
policy, and the schema test in `internal/hub/store` SHALL fail if one does not — it carries the reason for each
exception beside its name.

#### Scenario: The schema test fails a tenant table with no policy
- **WHEN** a table other than the named exceptions carries no `org_id`, no row-level security or no policy
- **THEN** the schema test in `internal/hub/store` fails

#### Scenario: `recovery_codes` is a named exception
- **WHEN** the schema test reads `recovery_codes`
- **THEN** it passes with no `org_id`, no row-level security and no policy, and names the reason
