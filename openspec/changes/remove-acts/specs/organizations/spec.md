## MODIFIED Requirements

### Requirement: A role gates only what the dashboard can change

Beyond the membership itself, a role SHALL gate only what the dashboard can change: everyone SHALL see the same
pages, but on the status pages editor — the dashboard's first write on tenant data, see the status-pages spec —
owner, admin and operator SHALL be able to create, edit and delete, and viewer SHALL only be able to look,
refused with a plain 403 rather than shown a form it cannot use.

The role that gates a write on a project's resource SHALL be the effective one: the organization role, or the
weaker of it and the member's grant on that project when the member holds `operator` or `viewer` (see the
`project-access` spec). Managing project access SHALL need `owner` or `admin`.

#### Scenario: A viewer is refused the status pages editor's write actions
- **WHEN** a user holding the `viewer` role attempts to create, edit or delete a status page
- **THEN** the dashboard refuses with a plain 403 rather than showing a form it cannot use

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
no public URL is configured, exactly once, in a response with `Cache-Control: no-store`, and SHALL say whether the
link was also sent by email — `sent to <email>` or `not sent: <reason>` — as the requirement on the invitation
record says.

Creating an invitation and revoking one SHALL each record an `action` event naming the actor, with the invited
email as the subject, and accepting one SHALL record an `action` event naming the person who accepted.

There SHALL be no API route and no MCP tool that creates, lists or revokes an invitation, and `Service` SHALL
refuse all three to a token whatever its scopes. An invitation makes a person a member, and an owner may do what
`Service` refuses every token: reset a second factor. A token that could invite would be one mailbox away from it.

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
