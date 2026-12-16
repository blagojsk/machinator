## Context

The proposal and the deltas were drafted on 2026-09-18. This file records what was checked against master at
94f5c4f, what the deltas now say differently, and the decisions the tasks lean on. No migration: the hub never
stores the link, and whether an email was sent is in the `action` event.

What the code has today:

- `internal/hub/alert/sender.go` holds `parseSMTPURL`, `smtpConfig` and `emailSender`, whose `Send` does the
  whole SMTP dialogue (implicit TLS or STARTTLS, AUTH only over TLS, the refusals when a server offers less)
  and writes a message built by `emailBody` from an alert's `Payload`. Its headers are written with `Fprintf`,
  so a value holding a line break would add a header.
- `alert.New` builds the email sender from `alert.Config.SMTPURL`; `internal/cli/hub.go` passes
  `--smtp-url` / `MACHINATOR_SMTP_URL` to it. `internal/hub` does not import `internal/hub/alert`.
- Nothing creates an invitation: `Store.CreateInvitation` has no caller outside its tests. The change
  `project-access`, the batch's first line, adds `Service.CreateInvitation`, the members page's form,
  `machinator user invite`, the page at `/invite/{token}` and the link builder `hub.InvitationLink`.
- `Service` already holds `publicURL` (`MACHINATOR_HUB_PUBLIC_URL`).

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| the configuration delta's table | re-based on the main spec, with only the `MACHINATOR_SMTP_URL` row changed | the table was copied in September and had no `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` row; archiving a MODIFIED block replaces the requirement, so it would have deleted that row |
| "sends when an invitation is created" with no word on what creates one | the hook is in `project-access`'s `Service.CreateInvitation`, and this change is built behind it | nothing creates an invitation today |
| the link's form is not stated | `<MACHINATOR_HUB_PUBLIC_URL>/invite/<token>`, built by `hub.InvitationLink`; no public URL means no email | an email needs an absolute address, and the hub knows its own only from that variable |
| nothing about a delivery that fails | the invitation stands, the link is returned, the answer and the event say the email was not sent | a mail server that is down must not be a reason an owner cannot invite |
| "the page that accepts an invitation is part of the change `project-access`" | also the doors that create one | as above |

## Decisions

**One SMTP dialogue, two callers.** The dialogue moves out of `emailSender.Send` into an exported
`alert.Mailer` with one method, `Send(ctx, to, subject, body string) error`, built by `alert.NewMailer(smtpURL)`
from the same `parseSMTPURL`. `emailSender` becomes a `Mailer` and the two lines that pick `to` from the
channel's config and the subject and text from the payload; its wire behaviour does not change, and the tests
in `sender_test.go` are what show it. The `organizations` delta asks for exactly this: "through the SMTP sender
already configured by `MACHINATOR_SMTP_URL` for notification channels of kind email". Rejected: a second SMTP
client in `internal/hub`, which would be the STARTTLS and AUTH refusals written twice and kept in step by hand.
Rejected: sending the invitation as an alert `Payload` through a channel; an invitation has one recipient who
is not a channel of the organization, and a route could then silence it.

**The mailer refuses a line break in any header value.** `Mailer.Send` returns an error before it dials when
`to` or `subject` holds a CR or an LF. The invited address is already checked by `project-access`
(`net/mail`, one plain address), and an organization's name is the operator's, but the function that writes
headers is where the rule belongs, and it then also covers a notification channel's `to`.

**`Service` takes the mailer as an interface.** `hub.Config` gains `Mailer`, an interface of that one method
declared in `internal/hub`; `internal/cli/hub.go` passes the `*alert.Mailer` it already has the URL for, and
nil means no SMTP server is configured. `internal/hub` still does not import `internal/hub/alert`, and a test
passes a fake. CLAUDE.md: "Everything takes its streams, its config and its clock as parameters".

**Sent once, inline, with a ten-second deadline.** `Service.CreateInvitation` writes the row, builds the link
and then sends, under a context ten seconds long, before it answers. The caller is a person who has just
pressed a button and wants to know whether to copy the link by hand, and the answer can say so only if the
send has finished. A failed or timed-out send is logged at warn with the address and the error, never the
link; the invitation and the link are returned with `Sent` false and a short reason. Rejected: a queue with
retries. It needs a table to hold the link or the secret, which the delta forbids ("the hub SHALL NOT store
the link"), and a second invitation is one click. Rejected: sending in a goroutine after answering, which can
only ever say "probably".

**No public URL, no email.** Without `MACHINATOR_HUB_PUBLIC_URL` the link is a path, and a path in an email
opens nothing. The hub sends nothing, returns the path and says why, as it already refuses to provision a
server without the variable (`ErrPublicURLRequired`). Rejected: taking the host from the request. Behind the
reverse proxy that is a header a visitor controls, and it would go into an email the hub signs with its own
From address.

**The message is a pure function.** `hub.invitationEmail(organization, role, link, expires)` returns the
subject and the body: plain text, the organization, the role, the link on a line of its own, the expiry in
UTC, and one sentence saying an unexpected invitation can be ignored. No HTML and no template file: the link
has to survive every mail client unmangled, and `emailBody` already sends plain text. The name of the person
who invited is left out.

**The organization's name is the one text in the message somebody chose, so it is cut down.** A name is free
text: `requiredName` only trims it, and on a hosted hub whoever signs up picks it (`store.SignUp`). Left as it
is, an organization called `Your account is locked, visit evil.example` puts that sentence in the subject of
a message the hub sends from its own address. `hub.mailName(organization)` is what the subject and the body
use: letters, combining marks and digits of any script (Unicode `L`, `M` and `N`: without the marks a name in
Devanagari or Thai falls apart at every vowel sign), the space, `-`, `_`, `&` and `'` are kept, every other
character
becomes a space (the dot among them, since mail clients turn `evil.example` into a link), runs of spaces
collapse, and the result is cut to 40 characters; an empty result is `an organization`. CR and LF go with the
rest, so task 1.2's refusal is never what stops an invitation. The body puts the name in double quotes inside
a fixed sentence, `You have been invited to join "<name>" on machinator as <role>.`, and the only address in
the message is the hub's own link. The stored name is not changed. Rejected: refusing such names at sign-up,
which is another change's requirement and would not cover names that already exist.

**At most 50 invitation emails per organization in 24 hours.** Nothing else bounds how many addresses one
organization can have the hub write to. The count is the organization's `action` events of the last 24 hours
whose message begins `invited ` and ends `; email sent`: the event is already the record of a send, it
outlives a revoked or replaced invitation (`invitations` has no creation time, and both delete the row), and
it survives a restart. Past the cap the invitation is still created and its link returned, with nothing sent
and the reason `daily limit reached`, the same shape as a failed delivery, so an owner is never stopped from
inviting, only from using the hub as a mailer. The number is `hub.Config.InvitationEmailsPerDay`: the hub
command sets 50, and zero means no cap, which is what the `Service` of `machinator user invite` has, since its
caller is the platform operator on the hub's machine; what it sends is still an `; email sent` event and so
counts toward the dashboard's 50. It is not a configuration variable. Rejected: an
in-memory counter like the sign-in limiter's, lost at each restart. Rejected: refusing the invitation itself,
which punishes a hub with no mail for a risk it does not have.

**The event says how it went.** `project-access` records `invited <email> as <role>`. This change appends
`; email sent` or `; email not sent: <reason>`, the reason being one of `no SMTP server configured`,
`no public URL configured`, `daily limit reached` and `delivery failed`. The SMTP error itself stays in the
log: it can hold a server's banner and an address.

**The CLI sends too.** `machinator user invite` opens the database directly and builds its own `Service`, as
`user reset-two-factor` does. It gains `--smtp-url` and `--public-url`, reading the same two variables, so an
operator inviting from a shell on the hub's machine gets the same email; the configuration delta's row says the
variable is read by that command. Without them it prints the link, exactly as `project-access` leaves it.

## Data model

None. No migration, no column, no table.

## Surface

No route, no tool and no page is added; the tool count stays 146.

| Where | What changes |
|---|---|
| `/settings/members`, after the invitation form | `sent to <email>` or `not sent: <reason>` above the link, which is still shown once |
| `machinator user invite` | the same line before the link; the flags `--smtp-url` and `--public-url` |
| `machinator hub --smtp-url` | the help text names invitation email |
| the `action` event of an invitation | the suffix above |

Row-level security is not touched: `invitations` is above tenancy, and every query on it carries `org_id`
(`project-access`). The one `action` event is the one `project-access` writes, in the inviter's organization,
naming the inviter.

## Failure modes

- **The SMTP server is down, slow or refuses the recipient.** Ten seconds at most, then the link is returned
  with `not sent: delivery failed`. The members page shows the link, so the owner can pass it on by hand.
- **The server offers no STARTTLS or no AUTH where they are required.** The mailer's existing refusals apply:
  the password and the link are never sent in clear to an authenticated relay.
- **The email arrives and the invitation is then replaced or revoked.** The old link answers the accept page's
  plain 404.
- **The email is read by somebody else.** For a new person the link is the whole credential, good once, for
  seven days; for an existing account it is not enough, since the page asks for a sign-in (`project-access`).
- **An organization is used to send mail to strangers.** The cap holds it to 50 messages a day, each a fixed
  text with a cleaned name and the hub's own link. What bounds the number of organizations one person makes
  is sign-up's own rule, not this change's.
- **The count's event was not written.** An `action` event that failed to write is one send uncounted; the
  cap is then off by that one, and the failure is in the log as for any event.
- **The message is filed as spam.** The hub cannot see it; the page shows the link either way.
- **A hub restart during the send.** The row is written and nothing was answered. The inviter invites again,
  which replaces the link.

## Testing

- `internal/hub/alert`: the existing `sender_test.go` cases pass unchanged through the extracted `Mailer`; new
  cases for `Mailer.Send` against the package's fake SMTP server (the message's headers and body as received,
  implicit TLS, STARTTLS, the two refusals, a CR or LF in `to` or `subject` refused before any dial).
- `internal/hub`: `invitationEmail` as a table of inputs and exact outputs; `Service.CreateInvitation` with a
  fake mailer that records, one that fails and one that blocks past a shortened deadline, and with no mailer
  and no public URL.
- `internal/hub/web` and `internal/cli`: the two sentences on the page and in the command's output.
- `internal/e2e`: the batch's joining test, an invitation created, received by a fake SMTP server, its link
  fetched and accepted.
- A browser drive of the members page (`tasks.md` 5.3).
