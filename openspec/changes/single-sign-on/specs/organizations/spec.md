## ADDED Requirements

### Requirement: Single sign-on is configured per organization and matched by a verified email

The system SHALL configure OpenID Connect per organization, as columns on `organizations` — which carries no
`org_id`, no row-level security and no policy, so the provider can be found before any organization has been
resolved from a sign-in:

| Column | Holds |
|---|---|
| `oidc_issuer` | the issuer URL whose discovery document and key set the hub reads; empty means single sign-on is not configured |
| `oidc_client_id` | the client id registered at that issuer |
| `oidc_client_secret_ciphertext` | the client secret, sealed under the key derived from `MACHINATOR_SECRETS_KEY` with the organization id as the AEAD's additional data |
| `oidc_default_role` | the role a first sign-in creates a membership at, one of `admin`, `operator` and `viewer`; empty means no account is created and an invitation is required first |
| `require_sso` | whether every member but an owner must sign in through the issuer |

The flow SHALL be the Authorization Code flow with PKCE, on the standard library: `GET
/login/oidc/{organization}` SHALL start one attempt and send the browser to the issuer, and `GET
/login/oidc/callback` SHALL complete it. The attempt's state, nonce and PKCE verifier SHALL live in one
cookie of its own for at most ten minutes — long enough to sign in at an issuer that asks for a password and a
factor of its own — and SHALL be cleared on the callback whether it succeeded or not, since an attempt is used
once either way. The state SHALL be compared in constant time. An organization with no `oidc_issuer` SHALL
answer 404 on both routes, since a route that leads nowhere should not look like a server failure.

The callback SHALL match a member by the email the issuer states and has marked verified, and SHALL refuse an
unverified one, naming that as the reason. An email that matches no user SHALL create the user and a membership
at `oidc_default_role` when one is set, and SHALL otherwise be refused with a sentence saying an admin has to
send an invitation first. An email that matches a user who is not a member of the organization SHALL be refused
with the same sentence whatever `oidc_default_role` says: an issuer may introduce a person the hub has never
seen, and SHALL NOT attach itself to one it has. A user with `is_admin` set SHALL be refused: the platform
operator signs in with a password.

Whether a member who signs in this way is also asked for this hub's second factor is the open question in the
proposal. Until the owner answers it this requirement says nothing either way; `design.md` lists the options,
and the session records which of them applied (`sessions.sso_second_factor`).

#### Scenario: A verified email signs a member in through their organization's issuer
- **WHEN** the callback returns an identity whose email is verified and matches a member of the organization
- **THEN** the hub opens a session for that member, bound to that organization

#### Scenario: An unverified email is refused
- **WHEN** the issuer states an email it has not marked verified
- **THEN** the sign-in is refused and the refusal names the unverified address as the reason

#### Scenario: A first sign-in with no default role is refused
- **WHEN** the callback returns a verified email matching no user and `oidc_default_role` is empty
- **THEN** no user and no membership are created
- **AND** the refusal says an admin has to send an invitation first

#### Scenario: A stale or tampered attempt is refused
- **WHEN** the callback's state does not match the attempt's cookie, or the cookie has expired
- **THEN** the sign-in is refused and the cookie is cleared

### Requirement: A single sign-on session reaches the organization whose issuer vouched for it, and no other

The system SHALL record on a session opened through an issuer the organization it was opened for
(`sessions.sso_org_id`, NULL for a password sign-in), and SHALL resolve such a session to that one membership
alone: the person's other organizations SHALL NOT appear in the switcher, SHALL NOT be selectable, and
`/admin` SHALL answer as it does to a user who is not the platform operator. A session whose organization the
person is no longer a member of SHALL be ended.

What belongs to the person and not to the organization SHALL be out of such a session's reach when the person
is also a member of another organization: `/settings/sessions` and `/settings/security` SHALL answer 403 with
`sign in with your password to manage this`, and a pending sign-in opened through the issuer SHALL NOT enrol a
second factor for them, answering the same sentence. This is the rule the owner's reset of a second factor
already follows. A person who belongs to this organization alone SHALL reach both pages as before.

An issuer is configured by an organization's owner and says who a person is. Without this bound, an owner of
one organization could point its issuer at a server of their own, have it state another person's email, and
receive a session that reaches every organization that person belongs to.

#### Scenario: A single sign-on session does not reach a second organization
- **WHEN** a person who is a member of two organizations signs in through the issuer of the first
- **THEN** the session reads the first organization alone
- **AND** posting the second organization's id to `/organization` changes nothing

#### Scenario: A person in two organizations cannot manage their sign-in from a single sign-on session
- **WHEN** a person who is a member of two organizations signs in through the issuer of the first and requests
  `/settings/sessions` or `/settings/security`
- **THEN** the dashboard answers 403 with `sign in with your password to manage this`

#### Scenario: An existing account that is not a member is not joined
- **WHEN** the callback returns a verified email that belongs to a user who is not a member of the
  organization, and `oidc_default_role` is `viewer`
- **THEN** no membership is created and the refusal says an admin has to send an invitation first

#### Scenario: The platform operator is refused
- **WHEN** the callback returns a verified email that belongs to a user with `is_admin` set
- **THEN** no session is opened

### Requirement: An owner configures single sign-on on the dashboard, and no token can

`/settings/sso` SHALL show a member holding `owner` their organization's issuer, client id, default role and
whether single sign-on is required, never the client secret, and SHALL take a form that sets, changes or
removes them. Every write SHALL need the owner's current password, SHALL go through `Service`, and SHALL
record an `action` event naming the owner. Anybody else SHALL get the dashboard's plain 403. The platform
operator SHALL be able to do the same with `machinator org sso set`, `show` and `clear`, which open the
database directly.

The issuer SHALL be an `https` URL, and saving SHALL read its discovery document first and refuse an issuer
whose document does not name it. Saving SHALL be refused, with a sentence naming the variable, when
`MACHINATOR_SECRETS_KEY` or `MACHINATOR_HUB_PUBLIC_URL` is unset: the first seals the client secret and the
second is what the redirect URI `<MACHINATOR_HUB_PUBLIC_URL>/login/oidc/callback` is built from. The hub SHALL
refuse to start when a client secret is stored and no secrets key is configured, and `mach secrets rotate`
SHALL re-encrypt the client secrets with everything else it re-encrypts.

There SHALL be no API route and no MCP tool for any of this, and `Service` SHALL refuse a token: whoever sets
an organization's issuer decides who its members are.

#### Scenario: An owner configures an issuer
- **WHEN** an owner submits the issuer, the client id, the client secret and their current password
- **THEN** the secret is stored sealed, the page shows the issuer and never the secret, and an `action` event
  names the owner

#### Scenario: An admin is refused
- **WHEN** a member holding `admin` requests `/settings/sso`
- **THEN** the dashboard answers 403

#### Scenario: A token is refused by the service
- **WHEN** a principal that is a token, whatever its scopes, reaches the service's single sign-on settings
- **THEN** the service refuses it

### Requirement: An organization may require single sign-on of every member but its owners

The system SHALL let an organization with an issuer configured set `require_sso`, and SHALL then refuse a
password sign-in at `/login` to every member of it holding `admin`, `operator` or `viewer`, pointing them at
the issuer instead. An `owner` SHALL always be able to sign in with a password: an organization whose issuer
has broken must still have somebody who can reach the page that turns the requirement off.

A person who belongs to several organizations SHALL be refused at `/login` only when every membership they hold
is one this rule refuses. Otherwise the password session SHALL open and SHALL leave out the organizations that
require single sign-on of them, wherever a session is resolved, so a session opened before the requirement was
set stops reaching the organization too.

#### Scenario: A member below owner is sent to the issuer
- **WHEN** a member holding `operator` in an organization with `require_sso` set signs in at `/login` with a
  password
- **THEN** the hub refuses and points them at their organization's issuer

#### Scenario: An owner signs in with a password despite the requirement
- **WHEN** a member holding `owner` in an organization with `require_sso` set signs in at `/login` with a
  password
- **THEN** the sign-in proceeds exactly as it would without the requirement

#### Scenario: A password session leaves out an organization that requires single sign-on
- **WHEN** a person who is `owner` of one organization and `operator` of another that has `require_sso` set
  signs in with a password
- **THEN** the session opens and reads the first organization alone

#### Scenario: `require_sso` cannot be set without an issuer
- **WHEN** an organization with an empty `oidc_issuer` sets `require_sso`
- **THEN** the change is refused, since it would lock every member below owner out
