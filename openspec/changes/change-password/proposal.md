## Status

**Answered 2026-12-15.** The owner, in chat: "Approve all". Every decision below is answered as recommended.

Planned 2026-12-15, against master at 62c0bf9 and `origin/batch/platform` at f31ea43, which adds to three of the
files this touches and changes none of the code it builds on (`design.md`, "Context"). Nothing is built. No
migration and no change to `go.mod`: `users.password_hash` and `sessions` already hold everything.

The deltas are written to the recommendations, which the owner approved. It is built after batch 4
(`batch/platform`) is in master, on the line the owner names.

## Decisions for the owner

1. **No API route and no MCP tool changes a password.** The product rule is that an AI operator does what a
   person can through the hub. A token is not a person: it belongs to an organization, has no password and no
   session, and the `mcp` spec already keeps a person's second factor out of its reach for the same reason. A
   route would also be a second place to guess a password, outside the session that the page requires.
   Recommendation: none, written into the `mcp` and `dashboard` specs as deliberate, like the second factor. The
   alternative, a route that takes the current and the new password with an `act` token, gives an operator
   nothing it needs and gives a leaked token a password oracle.
2. **The platform operator's reset: `machinator user reset-password --email <e>`.** It runs on the hub's host
   like `user reset-two-factor`, sets a generated password, prints it once as `user add` does, ends every session
   of that person and records an `action` event. The second factor is left alone. The person then changes it on
   the Security page. Recommendation: yes, in this change; it is what the owner would have needed had
   the printed password been lost. Its cost: the operator sees the password until the person changes it. The
   alternative that avoids that, a one-time link the person opens to set their own, needs a table for the link
   (a migration) and is decision 3's follow-up.
3. **An organization's owner does not reset a member's password on the dashboard, yet.** An owner who sets or
   sees a member's password can sign in as them wherever no second factor is enrolled, and the member may belong
   to other organizations (the reason `reset-two-factor` refuses such a member). The safe shape is a link sent
   to the member's own mailbox, which needs a migration and the SMTP of `send-invitation-emails`.
   Recommendation: not in this change; a locked-out member is reset by the platform operator (decision 2), and
   a `password-reset-link` change is proposed when the hosted product has members who lock themselves out.
4. **Tokens and OAuth grants survive a password change.** They are rows of the organization, not of the person's
   sign-in, and an agent mid-task should not stop because its consenting member changed a password.
   Recommendation: keep them; the confirmation on the page says so and, where the hub serves
   `/settings/tokens`, links it, and each is revoked there. The alternative is to revoke every grant the person
   consented to.
5. **The rules of the change itself**, as `specs/organizations/spec.md` writes them: the current password is
   always asked; the new one needs at least 12 characters (the invitation's rule), is typed twice and differs
   from the current one; a person with a second factor also gives a current code or an unused recovery code;
   every other session of the person ends and the one making the change stays; one `action` event per
   organization the person belongs to. Recommendation: as written.
6. **No email tells the person their password changed.** It is the usual way to notice a takeover, but SMTP is
   optional on a hub and the mail's wording and failure handling are a change of their own. Recommendation: not
   here; the `action` event is the record. Say if it should be in.

## Why

The owner signed in to a hub for the first time and found no way to change the password `machinator user add`
had printed. There is none: no page, no API route, no MCP tool and no command, on master or on
`origin/batch/platform`. A password is set once today, when the account is made, and never again: generated and
printed by `user add` / `admin add`, or chosen, at least 12 characters, on the invitation page and on `/signup`.

Everything the change needs exists. `Store.AuthenticateUser` checks a password in constant time
(`internal/hub/store/password.go`); `/settings/security` already asks for the current password before each
second-factor write, counts every attempt against one per-user limit and shows nothing cacheable
(`internal/hub/web/twofactor.go`); `Store.ConfirmTOTP` already ends every session but one in the transaction
that changes the user; `Service.ResetTwoFactorByEmail` and `machinator user reset-two-factor` are the shape of
an operator's reset and of its `action` events.

## What Changes

- **A route**: `POST /settings/security/password`, and a form for it on `/settings/security`. No new page.
- **`Service.ChangePassword`**, for a signed-in person only (it takes a `Viewer`, so no token reaches it), and
  **`Store.SetPassword`**, one transaction that writes the hash and ends the person's other sessions.
  **`Store.ResetPassword`** generates a password, sets it the same way and returns it once.
- **A pending sign-in is bound to the password that opened it** (`Store.PasswordStamp`): after a change or a
  reset, a second step or an enrolment still waiting on the old password is refused.
- **A command** (decision 2): `machinator user reset-password --email <e>`, through
  `Service.ResetPasswordByEmail`. No `remote` form.
- **`action` events**: `password changed for <email>` and `password reset for <email>`. Neither a password nor
  a hash is in an event or a log line.
- No table, no migration, no command kind, no tool, no API route, no dependency.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `organizations`: a person changes their own password; a pending sign-in ends with its password; the
  per-user attempt limit covers a sixth route.
- `dashboard`: the Security page gains the write; it is the fifth write with no API or MCP equivalent.
- `mcp`: no tool and no API route changes or resets a password, on purpose.
- `cli`: `machinator user reset-password` (decision 2).

## Prerequisites

Batch 4 (`batch/platform`) merged. `dashboard-redesign`, planned beside this, may move or restyle
`security.html`: whichever lands second adapts the form's markup; the route, the fields and the sentences here
do not change. Both also MODIFY the `dashboard` requirement "Runbook approval, a terminal and a second-factor
reset have no equivalent anywhere else", each adding a different fifth write (a password here, adding a host
there): the second to archive restates it as six writes carrying both scenarios (`tasks.md` 8.2 and 8.3).

## Impact

- `internal/hub/store` (`users.go`), `internal/hub` (`users.go`, `twofactor.go`), `internal/hub/web`
  (`twofactor.go`, `web.go`, `templates/security.html`), `internal/cli` (`accounts.go`), `README.md`.
- Rollback is the previous release: it reads the same `password_hash`, so a password changed by this release
  still signs in.
- Known limit, unchanged by this: a `/ui/stream` connection opened by a session that is then ended stays open,
  read-only, until the browser closes it (`design.md`, "Failure modes").
