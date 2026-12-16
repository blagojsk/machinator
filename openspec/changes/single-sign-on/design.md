## Context

The proposal and the delta were drafted on 2026-09-20 and split from `two-factor` on 2026-12-10. This file
records what was checked against master at 94f5c4f, what the delta now says differently, the decisions the
tasks lean on, and the options for the one question that is the owner's.

What the code has today:

- A session belongs to a user, not to an organization: `Service.Viewer` resolves the cookie to the user and
  then to every membership they hold, and `is_admin` on the user opens `/admin`.
- `Service.afterPassword` is the one decision after a correct password: a pending sign-in when the user has a
  second factor or the hub requires one, a session otherwise. `Service.Viewer` ends a session whose user has
  no second factor on a hub that requires one. A pending sign-in is held in memory with the user id.
- A person who has enrolled is asked for their code whatever `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` says.
- Sealing derives a key per organization from `MACHINATOR_SECRETS_KEY` (`internal/hub/store/secrets.go`);
  `mach secrets rotate` walks a fixed list of sealed columns (`rotate.go`) and the users' TOTP secrets, and the
  hub refuses to start when a sealed row exists and no key is configured.
- `organizations` is above tenancy. Nothing sets a column on it but `AddOrganization` and the hosted mode.
- An organization's owner is, in the hosted mode, a customer: whoever signs up owns an organization.

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| a single sign-on "opens a session for that member" | the session is bound to that organization, the platform operator is refused, an existing account that is not a member is not joined, and a person in two organizations cannot manage their sign-in from it | a session reaches every organization of its user; an owner who points an issuer at a server of their own could otherwise sign in as anyone whose email they can state |
| five columns and two routes, nothing that sets the columns | `/settings/sso` for an owner and `machinator org sso` for the platform operator; no route under `/api/`, no tool | the delta mentions "the page that turns the requirement off" and names none |
| five columns on `organizations` | and two on `sessions`: `sso_org_id`, `sso_second_factor` | the binding above, and the open question below |
| a member who signs in this way "SHALL NOT be asked for this hub's second factor" | the delta says nothing until the owner answers | it is the open question, and as written it contradicts `two-factor` on a hub that requires one |
| `require_sso` refuses a password sign-in to a member below owner | per organization: a person is refused only when every membership is refused; otherwise the session leaves those organizations out | a session is per person, and a person may own one organization and operate another |
| nothing about rotation or start-up | the client secret is rotated and guarded as every sealed column is | a kind left out of a rotation is undecryptable the moment the new key is in use (`variables` spec) |
| `oidc_default_role` is any role | `admin`, `operator` or `viewer` | an issuer must not be able to mint an owner |
| "the next unused migration at build time" | `035_single_sign_on.sql` | 033 and 034 are the batch's first and third lines |

## Decisions

### OpenID Connect on the standard library, in a package that knows no user

`internal/oidc` takes an `*http.Client` and a clock and does four things: reads `<issuer>/.well-known/
openid-configuration` and refuses a document whose `issuer` is not the configured one; builds the
authorization URL (`response_type=code`, `scope=openid email`, `state`, `nonce`, `code_challenge` S256);
exchanges the code at the token endpoint with the client secret and the verifier; and verifies the ID token.
Verification is the signature against the issuer's key set, RS256 or ES256 only (`crypto/rsa`,
`crypto/ecdsa`), then `iss` equal to the issuer, `aud` holding the client id (and `azp` equal to it when there
are several), `exp` and `iat` within a minute of the clock, and `nonce` equal in constant time. An `alg` of
`none`, any HMAC algorithm and an unknown `kid` after one refetch of the key set are refused. It returns the
subject, the email, whether it is verified, and `amr`.

It is a few hundred lines over `encoding/json`, `crypto` and `net/http`, the measure `.claude/rules/go.md`
sets for a dependency, and `go.mod` does not change (CLAUDE.md, "Never, unless explicitly asked"). The shape is
`internal/totp`'s. Rejected: a library for OpenID Connect or JWT, a fourth dependency for one token format and
two algorithms. Rejected: trusting the ID token unverified because it arrived over TLS from the token
endpoint, which the standard allows; the delta says the hub reads the key set, and a check that costs one
cached fetch is not worth arguing away.

Discovery documents and key sets are cached in memory per issuer for an hour. Every response is read to at
most 1 MiB, under a ten-second timeout, and redirects are not followed.

### The issuer is fetched by the hub, so it is treated as an address somebody chose

The issuer must be `https`. In the hosted mode, where the person who sets it is a customer, the client's
dialler refuses loopback, private, link-local and unspecified addresses at connect time (`net.Dialer.Control`,
after resolution, so a name that resolves inward is refused too). A self-hosted hub does not: its issuer is
often on the same private network, and the person who sets it runs the hub. Saving the settings performs the
discovery and refuses an issuer that does not answer as itself, so a typo is caught at the form and not at the
first sign-in.

### A single sign-on session is bound to one organization

`sessions.sso_org_id` is set when a session is opened through an issuer. `Service.Viewer`, for such a session,
resolves that one membership: `Organizations` holds it alone, the organization cookie cannot select another,
`User.IsAdmin` is cleared on the viewer, and a membership that no longer exists ends the session. A user with
`is_admin` set is refused at the callback outright. The two-factor reset already draws this line: an owner may
not reset a member who belongs to another organization or is the platform operator (`organizations` spec, "An
owner resets a locked-out member's second factor"), because what guards a person's sign-in guards every
organization they are in. An issuer is the same power, held by the same owner.

Rejected: refusing single sign-on to anyone who belongs to a second organization, as the reset does. It would
make single sign-on unusable for a consultant in two organizations, where binding the session costs them
nothing but a second sign-in. Rejected: trusting issuers because an owner configured them; in the hosted mode
an owner is whoever signed up.

Organizations are not the whole of it. A session also reads and ends the person's other sessions
(`/settings/sessions`), and a pending sign-in can enrol a second factor on the person's row with no password
asked. For a person who belongs to this organization alone, those are theirs and the issuer's organization is
the only one affected. For a person who is also a member of another, a bound session and a pending sign-in
opened through an issuer are refused both pages and the enrolment, with `sign in with your password to manage
this`: the reset's rule again. On a hub that requires a second factor such a person enrols once through a
password sign-in. A person created by a first single sign-on has a password nobody holds, so the writes on
`/settings/security` that ask for one are closed to them; enrolment from the pending sign-in is their way in.

### Matching, and the first sign-in

The callback takes the email only when the issuer marks it verified (`email_verified` true, as a boolean or
the string `"true"`, which some issuers send). Then, in order: a user with `is_admin` is refused; a user who
is a member of this organization signs in; a user who is not a member is refused with `an admin has to send an
invitation first`, whatever the default role, so an issuer never attaches itself to an account that exists; an
email with no user becomes a user and a member at `oidc_default_role` when one is set, in one transaction, and
is otherwise refused with the same sentence. A user created here gets a random password hash nobody holds.
The membership's creation records an `action` event, `<email> joined through single sign-on as <role>`, its
actor that email.

### `require_sso` is enforced where a session is resolved

As `two-factor` did for its requirement, the rule lives in `Service.Viewer` and not only at `/login`: a
password session leaves out every organization that has `require_sso` set and in which the user's role is below
`owner`. `POST /login`, after a correct password, refuses with `your organization requires single sign-on` and
a link to `/login/oidc/<name>` only when that leaves the user nothing and they are not the platform operator.
The check runs after the password so the answer tells a stranger nothing. This covers the sessions that exist
when an owner switches the requirement on. API tokens are not touched, as with the second factor: a token is
the organization's credential.

`require_sso` without an issuer is refused by `Service` and by a `CHECK` in the migration, and removing the
issuer clears it in the same statement.

### The settings have two doors, and neither is a token's

`/settings/sso` is for a member holding `owner` in their current organization, asks for their current password
on every write, as `/settings/security` does, and counts against the same per-user attempt limit. A stolen
session must not be enough to point an organization's sign-in somewhere else. `machinator org sso set --org
NAME --issuer URL --client-id ID --client-secret-file PATH [--default-role R] [--require]`, `show` and `clear`
are the platform operator's, opening the database as `machinator org add` does; the secret is read from a file
so it is in no shell history. No route under `/api/` and no tool: `Service.SetSingleSignOn` refuses a token
principal, and the `mcp` spec's reasoning for the second factor applies word for word. The tool count stays
146.

Every write records an `action` event naming the owner, or the operating-system user for the command:
`single sign-on configured: issuer <url>`, `single sign-on required`, `single sign-on no longer required`,
`single sign-on removed`. The client secret is in none of them and is never shown again.

### The client secret is sealed as a variable is

`oidc_client_secret_ciphertext` is sealed with the organization's key and the organization id as additional
data, the functions `variables` already uses (`sealValue`, `openValue`). `RotateSecretsKey` gains the column,
in a transaction of its own as the users' TOTP secrets have, since `organizations` is not reached through an
organization-scoped handle; a row that opens under the new key is skipped, so a run can be repeated. The
start-up check that refuses a hub with sealed rows and no key counts this column. Saving without a key is
refused with a sentence naming `MACHINATOR_SECRETS_KEY`.

### The attempt is one cookie, and the routes need a public URL

`machinator_oidc` (`HttpOnly`, `SameSite=Lax`, `Secure` over TLS, `Path=/login/oidc`, `Max-Age` 600) holds the
organization id, the state, the nonce and the PKCE verifier, as the delta says. The callback is a top-level
navigation from the issuer, which `Lax` allows. It is cleared on every callback. The redirect URI is
`<MACHINATOR_HUB_PUBLIC_URL>/login/oidc/callback`; without the variable both routes answer 404 and the settings
refuse to save. `GET /login/oidc/{organization}` takes the organization's name; the literal `callback` wins the
mux's precedence, so an organization of that name cannot configure single sign-on and is told so. Both routes
count against the `/login` limiter by address. The login page gains one field, the organization's name, which
goes to the start route.

### What the hub's second factor does after a single sign-on: the owner's question

Everything above ends in one function, `Service.afterSingleSignOn(user, organization, amr)`, which returns the
same `SignInResult` `afterPassword` does: a session, or a pending sign-in for the code step or for enrolment.
A pending sign-in gains the organization it was opened for, so the session it becomes is bound like any other.
`sessions.sso_second_factor` records that the issuer's sign-in stood in for the hub's factor, and
`Service.Viewer`'s existing check (`requireTwoFactor && !user.TwoFactor` ends the session) lets such a session
through. The column and the plumbing are built whatever the answer; the three options differ only in the body
of that function, and task 4.3 is the only one that waits.

| Option | A person with the hub's factor enrolled | A person without, on a hub that requires one |
|---|---|---|
| A. The issuer's sign-in always satisfies it | not asked | not asked; `sso_second_factor` is set |
| B. The hub always asks for its own | asked for the code | sent to enrol, then asked every time |
| C. Trust the issuer's `amr` | not asked when `amr` names a second factor, asked otherwise | the same: let in when `amr` names one, sent to enrol otherwise |

- **A** is the delta's first draft and the least friction. The cost is that "every person has a second factor"
  stops being something the hub can show: an issuer that takes a password alone lets a person in to a hub with
  one factor, and in the hosted mode the issuer is the customer's choice, not the platform operator's.
- **B** keeps the requirement literally true and needs no judgement about any issuer. The cost is two prompts
  for everyone whose issuer already asked for a factor, which is most of the people single sign-on is for, and
  every person created by a first sign-in meets an enrolment page before anything else.
- **C** asks the issuer what it did. `amr` (RFC 8176) lists the methods used; `mfa`, `otp`, `hwk`, `swk`,
  `sms`, `tel`, `fpt`, `face` or `iris` beside another, or `mfa` alone, means a second factor was present. The
  cost is that `amr` is optional: issuers that omit it fall back to B's behaviour, which is safe but may
  surprise. A customer's own issuer can claim what it likes, but a bound session reaches only that customer's
  organization, so the claim can weaken nothing but their own.

**Recommended: C.** It is the only option under which the requirement stays true wherever the hub can know it
and no one is asked twice for nothing, and its failure direction is B's, the safe one. If the owner prefers a
rule that needs no reading of claims, B is the answer; A is not recommended while the requirement is on.

## Data model

Migration `035_single_sign_on.sql`, every statement guarded:

- `organizations`: `oidc_issuer TEXT NOT NULL DEFAULT ''`, `oidc_client_id TEXT NOT NULL DEFAULT ''`,
  `oidc_client_secret_ciphertext BYTEA`, `oidc_default_role TEXT NOT NULL DEFAULT ''` checked against `''`,
  `admin`, `operator` and `viewer`, `require_sso BOOLEAN NOT NULL DEFAULT FALSE`, and a check that
  `require_sso` implies a non-empty issuer.
- `sessions`: `sso_org_id TEXT NULL REFERENCES organizations(id) ON DELETE CASCADE`,
  `sso_second_factor BOOLEAN NOT NULL DEFAULT FALSE`.

No table is added and row-level security is not touched: both tables are above tenancy and stay in the schema
test's `aboveTenancy`. Every lookup of an organization's settings is by the organization the principal or the
route's name resolved to. `organizationColumns` does not gain the ciphertext; it is read by one method.

## Surface

| Door | What |
|---|---|
| Sign-in | `GET /login/oidc/{organization}`, `GET /login/oidc/callback`; a field on `/login` |
| Dashboard | `GET`/`POST /settings/sso`, owner only, linked from the nav for an owner |
| CLI | `machinator org sso set`, `show`, `clear` |
| API, MCP | nothing |

## Failure modes

- **The issuer is down or its document changed.** The start route answers a page saying sign-in through the
  issuer is unavailable; an owner still signs in with a password and can turn the requirement off.
- **The issuer rotates its keys.** An unknown `kid` refetches the key set once, at most once a minute.
- **The issuer sends no `email_verified`.** Refused, naming the unverified address. Issuers that never send the
  claim cannot be used until a change adds a per-organization override; the settings page says so.
- **The clock is off by more than a minute.** Every ID token is refused; the log names `exp` or `iat`.
- **The callback arrives without the cookie**, after ten minutes or in another browser: refused, cookie
  cleared, a link to start again.
- **The owner loses access to the issuer and is the only owner.** They sign in with a password. If they were
  created by a first sign-in and have none, the platform operator runs `machinator org sso clear`; a default
  role cannot be `owner`, so this needs a later promotion to arise.
- **A member is removed while signed in.** The bound session ends at the next request.
- **Rollback to the previous release.** It ignores `sso_org_id`, so a bound session would reach every
  organization of its user. The deploy note says to delete the sessions with `sso_org_id` set before a
  rollback; the routes that make new ones are gone with the binary.
- **A rotation fails part-way.** The client-secret transaction is repeatable, as the others are.

## Testing

- `internal/oidc`: an `httptest` TLS issuer with generated RSA and ECDSA keys; tables for each claim and each
  refusal; no database.
- `internal/hub/store` on `storetest.Open(t)`: the migration and its checks, sealing, rotation, the session
  columns.
- `internal/hub`: matching, the first sign-in, binding in `Viewer`, `require_sso` in `Viewer` and `SignIn`,
  the settings' refusals, and `afterSingleSignOn` per the owner's answer.
- `internal/hub/web`: the two routes against the fake issuer, the cookie, the settings page per role.
- `internal/cli` through `Run`: `org sso`, the start-up refusal.
- `internal/e2e`: one sign-in end to end.
- A browser drive against a real issuer running locally (`tasks.md` 6.4).
