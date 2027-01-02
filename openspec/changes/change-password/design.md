## Context

Checked against master at 62c0bf9. Of the files the tasks name, `origin/batch/platform` (f31ea43) differs in
five: `internal/hub/users.go` (one method added), `internal/hub/web/web.go` (four routes added),
`internal/hub/store/twofactor.go` (the key ring of `security-hardening`), `internal/hub/mcp/parity_test.go` and
`README.md`. None of those edits is to a function named below.

- `users.password_hash` is `pbkdf2-sha256$<count>$<salt>$<key>`, 600 000 iterations, made by `hashPassword`
  and exported as `store.PasswordHash` (`internal/hub/store/password.go`, `users.go`). `verifyPassword`
  compares in constant time. `Store.AuthenticateUser` verifies a decoy for an unknown email and returns one
  error for every failure.
- `Service.checkPassword` (`internal/hub/twofactor.go`) is the password half of every Security page write: it
  calls `AuthenticateUser` with the viewer's email and logs a refusal at warn, never the value.
  `Service.takeCode` uses up a TOTP step or a recovery code in one statement.
- `server.securityGuard` (`internal/hub/web/twofactor.go`) sets `Cache-Control: no-store`, parses the form and
  counts one attempt under `security:<user id>`, 10 per 15 minutes, before anything is checked.
- A session is a row of `sessions` keyed by the SHA-256 of its cookie. `Store.ConfirmTOTP` deletes every
  session of a user but the one whose cookie is `keep`; an empty `keep` deletes them all.
- A pending sign-in (a right password waiting for its second step or its enrolment) is not a row: it lives in
  `Service.pending`, in the hub's memory, for ten minutes. A command run at a prompt is another process and
  cannot reach it.
- `Service.orgsOf` is where an event about one user goes: each organization they belong to, or `default`.
- `MinPasswordLength` (12) and `ErrPasswordTooShort` are the invitation's rule (`internal/hub/invitations.go`);
  `/signup` holds the same one.
- The session cookie is `SameSite=Lax` and `HttpOnly`; no dashboard form carries a separate token against
  cross-site posts.

## Decisions

### The form is on `/settings/security`, and its route is one of that page's writes

`POST /settings/security/password` with `password`, `new_password`, `new_password_again` and, for a person
with a second factor, `code`. It leans on the `dashboard` requirement "The security page's writes are on a
person's sign-in": not tenant data, not behind `requireOperator`, a `viewer` included. Being under
`/settings/security` it inherits `securityGuard`, the gate test `TestRoutesAreAllGated`, and, when
`single-sign-on` is built, that change's refusal of an issuer session on this page.

Rejected: a page of its own (`/settings/password`). It would need its own guard and limit key, and the page a
person looks for a password on is the one named Security.

### The checks run in the order that spends nothing on a refused request

1. `securityGuard`: `no-store`, the form, one attempt counted. Over the limit nothing is checked.
2. The handler compares the two new fields. This is a property of the form, so it is the handler's.
3. `Service.ChangePassword(ctx, viewer, keepSession, current, next, code)`:
   the new password's length (`ErrPasswordTooShort`); the current password (`checkPassword`,
   `ErrPasswordWrong`); new equal to current (`ErrPasswordUnchanged`, compared with
   `subtle.ConstantTimeCompare`, possible only now that the current one is known right); then, when a fresh
   `Store.TwoFactorOf` says a second factor is enabled, `takeCode` with recovery codes accepted
   (`ErrCodeInvalid`); then `store.PasswordHash` and `Store.SetPassword`.

The code is last so a refused request never uses up a TOTP step or a recovery code. The slow hash of the new
password is made only after every check passed. A too-short new password is refused before the current one is
looked at, which tells a stolen session nothing.

`Service` is the only door to the store and the handler stays parse, call, encode (CLAUDE.md, "The hub").

Rejected: `checkOwnFactor`. It answers `ErrNotEnrolled` to a person with no second factor, and most people
changing a password have none.

### No new comparison of secrets

The current password goes through `AuthenticateUser`, as every other check on the page does, so the
constant-time compare is the one sign-in uses (`CLAUDE.md`, "Secrets and signatures are compared
in constant time"). The only new compare, new against current, is `subtle.ConstantTimeCompare` on two values the caller
supplied.

### The new password's rules are the invitation's, plus two that only a change can have

At least `MinPasswordLength` bytes, the same constant and the same sentence. Typed twice, because a mistyped
new password on this form locks the person out until the platform operator resets it. Different from the
current one, because a change that changes nothing still ends sessions and writes an event.

Rejected: composition rules or a deny-list. The invitation and `/signup` have neither, and a list is a file to
maintain or a dependency. Rejected: an upper bound. Sign-in and the invitation have none, PBKDF2 reduces a long
input to one hash first, and `ParseForm` already caps the body.

### A second factor is asked for when one is enabled

A current TOTP code or an unused recovery code, as disable and replace take. Without it, a thief holding a
session and the password (a phished pair, say) could move the account to a password only they know while the
second factor was never asked. A recovery code is accepted so a person who lost the device and signed in with
one can still change the password before replacing the factor.

An enrolment started and not yet confirmed gates nothing, here as at sign-in.

### One transaction writes the hash and ends the other sessions; the one making the change stays

`Store.SetPassword(ctx, userID, hash, keep)`: `UPDATE users SET password_hash`, one row or `ErrNotFound`, then
`DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`. It is `ConfirmTOTP`'s statement and its
reason: the other sessions were opened by someone who knew the old password, and the person asking is the one
who just proved the current one and, where enrolled, the factor. The handler passes its own session cookie as
`keep`; the reset passes none, which ends them all.

Rejected: ending this session too, as replace does. Replace has to, because the next sign-in must enrol; here
it would only make the person type the password they just chose. Rejected: a new cookie for the kept session.
Nothing about that session was disclosed by the change.

### A pending sign-in dies with the password that opened it

`pendingSignIn` gains the stamp of the user's password at the moment it was opened: `Store.PasswordStamp`, the
hex SHA-256 of `users.password_hash`, read by `afterPassword` and handed to `openPending`, which keeps its
signature otherwise. `pendingUserRow`, which every second step and pending enrolment goes
through, reads the stamp again and answers `ErrNoPendingSignIn` when it differs.

Without it, someone who knew the old password and reached the second step, or on a hub that requires a second
factor the enrolment page, inside the ten minutes before a change could still finish and get a session.

Rejected: deleting the user's entries from `Service.pending` on a change. `machinator user reset-password`
runs in another process and could not, and the reset is the case where the old password is most likely known
to someone else.

### The event names the person and the organizations the password guards

`model.EventAction`, subject and actor the person's email, message `password changed for <email>`, severity
info, one in each organization of `Service.orgsOf` (the organization `default` for a platform operator who is a
member of none). A password is the person's sign-in to every organization they belong to, which is where
`ResetTwoFactorByEmail` already writes. The reset writes `password reset for <email>` with the actor
`machinator (<account>)`, from `operatorActor`.

CLAUDE.md: never an action without an `action` event that names the actor. No password, no hash and no stamp
is in an event, a log attribute or an error; the service logs `hub: password changed` with the email.

### Wrong passwords are counted where the page already counts

Under `security:<user id>`, shared with the five second-factor routes: ten attempts in fifteen minutes on all
six together, right or wrong, then 429 and nothing checked. A wrong current password is logged at warn by
`checkPassword`.

Rejected: also counting under `email:<email>`, the key `/login` uses. A stolen session could then lock its
owner out of signing in by posting ten wrong passwords here.

### Nothing but a signed-in person changes a password (decision 1)

`ChangePassword` takes a `Viewer`, which only a session resolves to; there is no principal a token could pass.
No `/api/*` route and no tool is added, the tool count stays, and the `mcp` delta says it is deliberate.

### The operator's reset prints a generated password once (decision 2)

`machinator user reset-password --email <e>` opens the database directly, as `user reset-two-factor` does, and
calls `Service.ResetPasswordByEmail(ctx, email, actor)`, which calls `Store.ResetPassword` (the generator
`Store.CreateUser` uses, unexported in `store`, and `SetPassword` with no session kept), writes the events and
returns the password for the command to print. No flag takes a password: a secret on a command line is what
`secrets-off-argv` removed.

The second factor is untouched: the two resets are separate commands, and a person who lost both runs both.

Rejected: a one-time link, and a "must change at next sign-in" mark. Each needs a column or a table, and a
migration needs the owner's explicit yes (CLAUDE.md); decision 3 names the change that would carry the link.

### The answer after a change

303 to `/settings/security?notice=password-changed`. The page shows, for exactly that value and with a link
to `/settings/tokens` where the hub serves that page (`svc.OAuthResource() != ""`):
`Password changed. Your other sessions were ended; API tokens and connected clients are not affected.`

A redirect, so a reload does not post the old password again and spend an attempt. The query value selects a
fixed sentence and carries no data. `notice` and a fixed key are what `dashboard-redesign` plans for every
write ("A write answers on the page it was made from"); here it is one key, which that change's list absorbs.

## Surface

| Refusal | Status | Sentence |
|---|---|---|
| over the limit | 429 | `too many attempts; wait a while and try again` |
| the two new fields differ | 400 | `the two new passwords do not match` |
| new password under 12 | 400 | `the password needs at least 12 characters` |
| wrong current password | 401 | `that password is not right` |
| new equals current | 400 | `the new password is the same as the current one` |
| second factor enabled, code missing or wrong | 401 | `that code is not valid` |

Each is drawn on the Security page in its existing error line.

## Failure modes

- **Two changes at once with the same current password.** Both pass; the later write wins and each ends the
  other's session. The person signs in with the later password. Not guarded: both callers knew the password.
- **The hash is written and the event is not.** `Service.emit` logs a failed event write and goes on, as for
  every action in the hub. The change stands and the service log line `hub: password changed` remains.
- **The code is accepted and the write fails.** The TOTP step or recovery code is spent. The person retries
  with the next code; nothing else changed.
- **A sign-in in flight.** A sign-in whose old password was verified a moment before the change commits can
  still insert its session, or open its pending sign-in with the new stamp, a moment after. The window is the
  few milliseconds between two statements, the person in it already knew the old password, and nothing tells
  them when a change is about to happen; `/login`'s rate limit bounds the tries. Accepted. Closing it means
  carrying the stamp from the row `AuthenticateUser` verified into a conditional session insert, as
  `CreateSessionWithoutSecondFactor` does for an enrolment.
- **The hub restarts.** The attempt counts are in memory and start again, as for `/login`. Pending sign-ins
  are lost with it.
- **A stream outlives its session.** `/ui/stream` resolves the session once, when it opens, and "never ends on
  its own" (`internal/hub/web/stream.go`). A browser signed out by a change keeps receiving that organization's
  updates until its page closes or the hub restarts; every page load and every write from it, a terminal's
  keystrokes included, is refused. A terminal's output arrives on that stream, so a terminal left open there
  keeps printing until its own fifteen-minute idle limit ends it. "Sign out everywhere" and both second-factor
  resets have the same limit today. Not fixed here: closing a user's streams on session end is a change to
  the stream broker, raised as its own change (task 6.3).
- **A cross-site post.** The cookie is `SameSite=Lax` and the route needs the current password, which another
  site does not have.
- **The reset's password is seen.** It is on the operator's terminal and in whatever channel carries it to the
  person, until the person changes it. An enrolled second factor still stands in the way.
- **The person forgets the new password.** The platform operator resets it (decision 2).

## Rollback

Redeploy the previous release. No schema changed. Passwords set by this release are in the same format and
keep working; the route and the command are gone and nothing refers to them.

## Testing

Store tests on `storetest.Open(t)`; service tests in `internal/hub/twofactor_test.go`'s fixture with the
injected clock and `store.UseTestPasswordCost`; the route through `httptest` in
`internal/hub/web/twofactor_test.go`; the command through `Run` in `internal/cli/twofactor_test.go`. The
browser drive is at the milestone, on a scratch database (`tasks.md`, section 7).
