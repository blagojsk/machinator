## MODIFIED Requirements

### Requirement: An invitation is a hashed token a person can accept once

The system SHALL record an invitation as a row — id, org_id, email, role, token_hash, expires_at, accepted_at —
created through one `Store` method and accepted by token through another. `mach user add` is how a person gets
an account without one. Creating an invitation SHALL send its one-time link by email, through the SMTP sender
already configured by `MACHINATOR_SMTP_URL` for notification channels of kind email; the email carries the
link, and the hub SHALL NOT store the link once it is sent. When no `MACHINATOR_SMTP_URL` is configured,
creating an invitation SHALL still succeed and SHALL still return the one-time link, exactly as before a sender
existed, so a hub with no mail server does not lose the ability to invite. The page that accepts an invitation
and the doors that create one are part of the change `project-access`.

The link SHALL be `<MACHINATOR_HUB_PUBLIC_URL>/invite/<token>`, the address of the page that accepts it. When
`MACHINATOR_HUB_PUBLIC_URL` is unset the hub SHALL NOT send an email, since it has no address to put in one, and
SHALL return the path `/invite/<token>` and say why nothing was sent.

The email SHALL be plain text with the subject `Invitation to <organization> on machinator`, and SHALL name the
organization, the role, the link and when the link expires. The organization's name is text its owner chose,
so in the subject and in the body it SHALL be reduced to letters, the combining marks that belong to them,
digits, spaces, `-`, `_`, `&` and `'`, every
other character becoming a space, and cut to 40 characters; the body SHALL carry it in quotation marks inside
a fixed sentence, and the message SHALL hold no address but the hub's own link.

The hub SHALL send at most 50 invitation emails for one organization in any 24 hours, counted from the
`action` events that record a sent invitation. Past that an invitation SHALL still be created and its link
returned, and the answer and the event SHALL say that the email was not sent because the daily limit was
reached. `machinator user invite`, run by the platform operator on the hub's machine, SHALL NOT be held to the
limit, though what it sends is counted. The hub SHALL try the delivery once, for at most ten
seconds, while the invitation is being created. A delivery that fails SHALL NOT undo the invitation: the answer
SHALL still carry the link, SHALL say that the email was not sent, and the failure SHALL be logged without the
link. The `action` event that records the invitation SHALL say whether the email was sent.

#### Scenario: An invitation exists as a record before anything sends it

- **WHEN** an invitation is created for an email and a role in an organization, and no `MACHINATOR_SMTP_URL` is
  configured
- **THEN** the system records it as a row with a hashed token and an expiry
- **AND** the system does not send an email for it
- **AND** the system still returns the one-time link, exactly as it does when an email is sent

#### Scenario: A configured SMTP server delivers the invitation email

- **WHEN** an invitation is created for an email and a role in an organization, and `MACHINATOR_SMTP_URL` and
  `MACHINATOR_HUB_PUBLIC_URL` are configured
- **THEN** the system sends the invitation email through the SMTP sender reused from notification channels of
  kind email, carrying the link `<MACHINATOR_HUB_PUBLIC_URL>/invite/<token>`
- **AND** the hub does not store the link once the email is sent

#### Scenario: A delivery that fails leaves the invitation and returns the link

- **WHEN** an invitation is created and the SMTP server refuses the message or does not answer within ten
  seconds
- **THEN** the invitation exists and its one-time link is returned
- **AND** the answer says the email was not sent
- **AND** the `action` event for the invitation says the email was not sent

#### Scenario: An organization's name cannot put a sentence or an address in the email
- **WHEN** an organization named `Locked: visit evil.example/now` invites an address
- **THEN** the subject and the body carry `Locked visit evil example now`, and the only address in the message
  is the hub's link

#### Scenario: The fifty-first invitation of a day is created and not sent
- **WHEN** an organization has had 50 invitation emails sent in the last 24 hours and invites another address
- **THEN** the invitation exists and its one-time link is returned
- **AND** no email is sent, and the answer and the `action` event say the daily limit was reached

#### Scenario: A hub with no public URL sends nothing

- **WHEN** an invitation is created with `MACHINATOR_SMTP_URL` set and `MACHINATOR_HUB_PUBLIC_URL` unset
- **THEN** no email is sent and the answer carries the path `/invite/<token>`
