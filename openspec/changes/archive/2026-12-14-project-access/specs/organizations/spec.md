## ADDED Requirements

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
no public URL is configured, exactly once, in a response with `Cache-Control: no-store`. Nothing here sends it:
delivery is the change `send-invitation-emails`.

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
