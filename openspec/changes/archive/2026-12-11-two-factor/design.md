## Context

The owner decided the scope and the enforcement on 2026-12-10, in chat: TOTP only, with single sign-on split out
into the change `single-sign-on`; a hub setting, `--require-two-factor` / `MACHINATOR_HUB_REQUIRE_TWO_FACTOR`,
off by default; exactly one migration. This file records the calls those decisions left open, the
rule or requirement each one leans on, and what each one rejects.

What the code has today, and what each decision below starts from:

- `Service.SignIn` and `Service.SignUp` (`internal/hub/users.go`, `internal/hub/hosted.go`) are the two callers
  of `Store.CreateSession`. `Service.Viewer` resolves a session cookie on every dashboard request.
- The `/login` rate limit is `loginLimiter` in `internal/hub/web/ratelimit.go`: 10 attempts per 15 minutes per
  key, in memory, and it counts every attempt, not only the failed ones.
- Sealing (`internal/hub/store/secrets.go`) derives a key **per organization**. A user has no organization.
- `events.org_id` is `NOT NULL`. The platform operator `ADMIN` is a member of no organization.
- The dashboard has no members page. `/settings/members` belongs to the unbuilt change `project-access`.

## Decisions

### TOTP parameters

RFC 6238 over RFC 4226: HMAC-SHA1, a 30-second step, six digits, and a code accepted for the current step and
one step either side. The secret is 20 random bytes (160 bits) from `crypto/rand`, shown as 32 base32 characters
without padding. A candidate code is compared with `subtle.ConstantTimeCompare` (`.claude/rules/go.md`, "Secrets
are compared in constant time"). The code lives in a new package, `internal/totp`, which takes the secret, the
code and the time as parameters and knows nothing about users (`CLAUDE.md`: "Everything takes its ... clock as
parameters").

SHA-1 is what every authenticator implements and what an `otpauth://` URI means when it names no algorithm. The
construction is a MAC over a counter, which SHA-1's collision weakness does not reach.

Rejected: SHA-256 or eight digits, which several authenticators silently ignore, producing codes that never
match; a wider window, which only gives a guesser more valid codes; a dependency for it, since it is a few dozen
lines over `crypto/hmac` and `go.mod` does not change (`CLAUDE.md`, "Never, unless explicitly asked").

### The secret is sealed under a key derived per user

`users.totp_secret_ciphertext` holds the secret sealed with AES-256-GCM, a fresh 12-byte nonce in front, as a
variable's value is (`variables` spec, "A variable's value is sealed with AES-256-GCM"). The key is derived from
`MACHINATOR_SECRETS_KEY` with HKDF-SHA256, salt `machinator/two-factor/v1`, info `user <id>`, and the user id is
the additional data. A row copied onto another user fails to open twice over, as a variable moved between
organizations does.

Rejected: the per-organization key. A user is above tenancy and may belong to several organizations or to none;
there is no organization to derive from. Rejected: a second key variable. One key to set, back up and rotate is
what the owner's script already handles.

Three things follow, and each is in the delta specs:

- `mach secrets rotate` re-encrypts the TOTP secrets too. The `variables` spec says why for the four kinds it
  names: a kind left out is undecryptable the moment the new key is in use. The run becomes resumable (below).
- The hub refuses to start when a user row holds a secret and no key is configured, the rule the `variables`
  spec already has for variables.
- The hub refuses to start with `--require-two-factor` and no key. Without the key nobody could enrol, and with
  the requirement on nobody could sign in either.

A hub that neither requires a second factor nor has a key still starts; enrolment there is refused with a
sentence naming the variable.

### Replay: the last accepted step is a column on the user

`users.totp_last_step` (`BIGINT NOT NULL DEFAULT 0`) holds the step number of the last code the hub accepted for
that user. A code is accepted only if its step is greater, and the acceptance is one statement:
`UPDATE users SET totp_last_step = $2 WHERE id = $1 AND totp_last_step < $2`, one row affected or the code is
refused. So a code is good once, two requests racing with the same code cannot both pass, and a code seen over a
shoulder is dead as soon as it is used. Every place that accepts a TOTP code goes through it: the code step,
confirming an enrolment, disabling, replacing and making new recovery codes.

This is a third column beyond the two the owner's decision lists. It is in the same migration, and the proposal
says so.

Rejected: the hub's memory. A hub restart (every deploy) would forget the step and accept a code again inside
its 90 seconds, and the compare-and-set would need a lock of its own. Rejected: a table of used codes, which is
more schema for the same guarantee.

### Rotation can be run again

Today a rotation that fails part-way cannot be finished: the rows already rotated no longer open under the old
key, so a second run fails at the first organization (`internal/hub/store/variables.go`). Adding a fifth kind in
a transaction of its own would make that worse, with organizations on the new key and TOTP secrets on the old
and no command to complete it.

So every row, of every kind, is first opened under the new key. A row that opens is already rotated: it is
skipped and counted as skipped. A row that does not is opened under the old key and re-sealed; a row that opens
under neither stops the run. A run with the same `--new-key` after a failure therefore finishes what the first
one left, and a run on a hub already rotated changes nothing. The counts print re-encrypted and skipped per
table.

Rejected: one transaction for the whole hub, which the `variables` spec already rejects for the lock it holds.
Rejected: a ledger of rotated rows, which is state about state the ciphertext already carries.

Recovery codes cannot be rotated: they are a MAC under a key derived from the master key (below), and the hub does not
have the codes. A rotation that re-seals a secret deletes every recovery code, prints how many, and each person makes
new ones at `/settings/security`. A run whose `--new-key` is the key already in use rotates nothing and deletes no
code. A person is not locked out by this: the authenticator still works, because its secret was re-encrypted.

### The pending sign-in: no session until the second step passes

Between a correct password and a session there is a **pending sign-in**: 32 random bytes in a cookie,
`machinator_pending`, stored as its SHA-256 in the hub's memory with the user id, when it expires and how many
wrong codes it has seen. The cookie is `HttpOnly`, `SameSite=Lax`, `Secure` over TLS, with `Path=/login` and a
ten-minute `Max-Age`. A pending sign-in lasts ten minutes from the password, is not extended, dies after five
wrong codes, and is removed the moment it becomes a session.

It is not a row in `sessions`, so `Service.Viewer` cannot resolve it and no dashboard page, no `/ui/` fragment
and no `/settings` page can be reached with it. That is the owner's "no session usable for anything but
enrolment", made structural: the only routes that read the cookie are the ones under `/login/two-factor`.

One mechanism serves both cases. A person with a second factor is sent to `GET /login/two-factor`. A person
without one, on a hub that requires it, is sent to `GET /login/two-factor/enrol`. `Service.SignUp` (hosted mode)
goes through the same decision, so a new account on a hub that requires a second factor enrols before its first
session.

The state is in memory for the reason the login limiter's is (`organizations` spec, "`/login` is rate-limited by
email and by client address"): there is one hub process. A restart drops pending sign-ins, and the person types
their password again.

Rejected:
- A `pending` column on `sessions`. Every reader of `sessions` would have to remember to exclude it, and one
  that forgot would be a complete bypass. It is also a fourth schema change.
- A signed, stateless cookie. It cannot be ended after five wrong codes or used exactly once, and it needs a
  MAC key on hubs that have no secrets key.
- A session limited to the enrolment pages. It is the `pending` column again, enforced by a route list.

### The requirement is enforced where a session is resolved

`--require-two-factor` / `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` is a boolean, default off. The variable turns it on
with `1` and nothing else, as `MACHINATOR_HUB_HOSTED` does, so `false` or an empty string cannot read as on.

When it is on, two checks hold, and both are in `Service` (`CLAUDE.md`: "`Service` is the only door"):

1. Opening a session. `SignIn` and `SignUp` open a pending sign-in, never a session, for a user whose
   `totp_enabled` is false.
2. Resolving a session. `Service.Viewer` ends the session and answers `ErrUnauthorized` when the user's
   `totp_enabled` is false. `requireViewer` already turns that into a redirect to `/login`, or a 401 under
   `/ui/`.

The second check is what covers the 30-day sessions that exist when the flag is first set, a member
whose second factor an owner resets while they are signed in, and any future caller of `CreateSession` that
forgets the first check. The platform operator `ADMIN` is a user like any other here; nothing exempts
`is_admin`.

What a person with no second factor can reach on such a hub: `/login`, the routes under `/login/two-factor`,
`/logout`, `/static/`, a public `/status/{slug}`, and `/signup` in the hosted mode. Nothing else.

API tokens and the MCP endpoint are not affected. A token is an organization's credential, not a person's, it is
sent with every request and there is nobody at a prompt to type a code. `/api/*` and `/mcp` authenticate exactly
as before whatever the flag says. The agent's host token is the same.

When the flag is off, a person who has enrolled is still asked for their code: the second step keys off
`totp_enabled`, not off the flag.

Rejected: enforcing only in `handleLogin`. It misses `SignUp` and every session that predates the flag.
Rejected: deleting sessions when the flag is set, which is a production write to remember rather than a rule the
code keeps.

### The rate limit on the code step is the login limiter

`POST /login/two-factor` counts against the same `loginLimiter` and the same two keys as `POST /login`:
`email:<email>` and `ip:<address>`, 10 attempts per 15 minutes each. The email comes from the pending sign-in,
never from the form: a posted `email` field is ignored. The limiter counts every attempt, so a normal sign-in
with a second factor uses two of the ten. Over the limit the answer is 429 with the sentence `/login` already
uses.

Confirming an enrolment from a pending sign-in is not counted: the person was just shown the secret, so there is
nothing to guess.

Rejected: a second limiter with its own numbers for the code step. Two budgets for one account are more than
one budget.

### Wrong codes at the second step are logged, counted on the user and lock it

The limiter alone leaves about 770 guesses a day against one account, in memory, with nothing to show for
them. Three things are added.

**A log line.** Every wrong value at `POST /login/two-factor` is logged through `log/slog` at warn with the
user's email and the client address, never the value.

**A counter on the user.** `users.totp_failures` (`INTEGER NOT NULL DEFAULT 0`) counts consecutive wrong values
at the second step, TOTP or recovery code alike. A correct one sets it to 0. `users.totp_locked_until`
(`TIMESTAMPTZ`, NULL when not locked) is set by this schedule, in the statement that increments the counter:

| `totp_failures` reaches | Locked for |
|---|---|
| 5 | 15 minutes |
| 10 | 1 hour |
| 15 | 4 hours |
| 20, and every 5 after | 24 hours |

While `totp_locked_until` is in the future the second step refuses every value, a correct one included, with 429 and
`too many wrong codes; try again later`, and does not count it. The attempt is reserved before the value is checked,
in one statement that refuses while locked, so parallel requests cannot verify more than the budget; a correct value
clears the count and the lock. Both columns are in the database, not in memory, so a hub restart does not hand a
guesser a new budget. They are in the one migration.

In the long run a guesser gets five codes a day. They need the password first, so a stranger cannot lock a
person out; a person locked by somebody who holds their password has a larger problem, and now hears of it.

**An event.** Each time a lock starts the hub writes an event of a new kind, `two_factor_locked`, severity
warning, subject the user's email, message `second factor locked until <time> after <n> wrong codes`. It is
written in every organization the user is a member of, and in `default` (id `00000000`) for a user who is a
member of none, the same rule the CLI reset uses. It is an ordinary event, so an organization's routes can send
it to a channel.

An owner's reset and the CLI reset set `totp_failures` to 0 and `totp_locked_until` to NULL with the rest.

Rejected: an event for every wrong code. One person mistyping would fill the event log, and the log line
already records each. Rejected: the counter in memory, for the restart. Rejected: locking the password step
too; that would let anyone who knows an email lock its owner out.

### One attempt limit per user for everything under `/settings/security`

A stolen session must not be a way to guess six digits, or the password, without limit. Every `POST` under
`/settings/security` that checks a password or a code, which is enrol, confirm, disable, replace and
recovery-codes, first counts one attempt against one key, `security:<user id>`, in the same `loginLimiter` type
with the same numbers: 10 attempts per 15 minutes, counted whether or not the attempt was right. Over the limit
the answer is 429 with `too many attempts; wait a while and try again`, and nothing is checked. The five routes
share the key, so the budget is per person, not per form.

Every one of them also asks for the current password, so a session alone changes nothing about the second
factor: enrol and replace already did; disable and recovery-codes now do. A wrong password or code on any of
them is logged at warn with the user's email.

The owner's reset checks no secret and is not counted.

Rejected: counting only failures. The existing limiter counts attempts, and a second counting rule in one type
is a place to get it wrong. Rejected: the lock of the section above for these routes; that lock keeps a person
from signing in, and a stolen session should not be able to cause it.

### Recovery codes

Ten codes, made when an enrolment is confirmed and shown exactly once. Each is sixteen characters from
Crockford's base32 alphabet (`0123456789abcdefghjkmnpqrstvwxyz`), 80 bits from `crypto/rand`, shown as
`xxxx-xxxx-xxxx-xxxx`. Before it is checked, input is lower-cased, spaces and hyphens are dropped, and `o` reads
as `0`, `i` and `l` as `1`.

What is stored is the hex HMAC-SHA256 of the normalised code, under a key derived from `MACHINATOR_SECRETS_KEY`
with HKDF-SHA256, salt `machinator/two-factor/v1`, info `recovery codes`. `CLAUDE.md` says "Store its SHA-256";
this is that hash with a key, and it is stricter. A plain SHA-256 over 50 bits, the first plan, can be searched
offline in about a GPU-day for every user at once. With 80 bits the search is out of reach, and with the key a
stolen table cannot be searched at all without the hub's environment file too. The key always exists where a
code does, because enrolment needs it.

A code is used with one statement: `UPDATE recovery_codes SET used_at = $3 WHERE user_id = $1 AND code_hash = $2
AND used_at IS NULL`, one row affected or the code is refused. At the code step the one field takes either
kind: exactly six digits is a TOTP code, anything else is tried as a recovery code.

`POST /settings/security/recovery-codes`, with the current password and a current TOTP code, replaces all ten.
Confirming a new enrolment replaces them too. A key rotation deletes them ("Rotation can be run again").

Rejected: a per-code salt with a slow hash. The lookup is by hash, and 80 random bits need no stretching.
Rejected: longer codes; sixteen characters in four groups is what a person will still type from paper.
Rejected: showing the codes again later, which would mean storing them in a form that can be shown.

### Enrolment needs a correct code before it is enabled

Starting an enrolment makes a secret, stores it sealed with `totp_enabled` false and shows it once: the base32
string, the `otpauth://` URI and the QR code. Nothing asks for a code at sign-in until `totp_enabled` is true,
and it becomes true only when the person submits a code made from that secret. Confirming, in one transaction:
sets `totp_enabled`, sets `totp_last_step` to the confirming code's step, replaces the recovery codes. It then
ends the person's other sessions, in the same transaction, and shows the recovery codes once. At sign-in there is
no session to keep, so it ends every session the user holds before opening the new one.

There are two doors to the same two `Service` calls:

- `/settings/security`, for a signed-in person on a hub that does not require a second factor. Starting asks for
  the current password, so a stolen session cannot put its own authenticator on the account.
- `/login/two-factor/enrol`, for a pending sign-in on a hub that requires one. The password was typed a moment
  ago. Confirming also turns the pending sign-in into a session, and the response is the page with the recovery
  codes and a link to `/`.

Starting again replaces an unconfirmed secret. Starting while a second factor is enabled is refused: the secret
column holds one secret, and overwriting an enabled one before the new one is confirmed could lock the person
out.

An unconfirmed secret expires ten minutes after it was made. `users.totp_started_at` (`TIMESTAMPTZ`, NULL when
there is none) records when; a confirm after that is refused with `this enrolment expired; start again`, and the
refusal clears the secret. An enrolment somebody walked away from therefore cannot be confirmed days later by
whoever holds the session, and the secret does not sit in the row for good. Ten minutes is the pending
sign-in's lifetime, so the forced enrolment has one clock, not two.

The URI is `otpauth://totp/<issuer>:<email>?secret=<base32>&issuer=<issuer>`. The issuer is the host name of
`MACHINATOR_HUB_PUBLIC_URL` when that is set and `machinator` otherwise, so the owner's authenticator tells
one hub's entry from another's. The algorithm, digits and period are left out because they are the defaults, and a
shorter URI is a smaller QR code.

A page that shows a secret or recovery codes is sent with `Cache-Control: no-store`.

Rejected: keeping the unconfirmed secret outside the database (in memory, or sealed in a hidden form field).
Either works, but it makes `totp_enabled` redundant, and the owner's decision names the flag.

### Disabling and replacing

`POST /settings/security/two-factor/disable` takes the current password and a current TOTP code or an unused
recovery code. It clears `totp_enabled`, the secret, `totp_started_at`, `totp_last_step`, the failure counter
and lock, and every recovery code. While the hub requires a second factor it is refused with
`this hub requires a second factor; it cannot be turned off`, and the page shows no button for it (owner's
decision 2).

A person on such a hub still gets a new phone. `POST /settings/security/two-factor/replace` takes the current
password and a current TOTP code or an unused recovery code, clears the same things and ends every session the
person holds. They sign in again with their password and, if the hub requires a second factor, are sent to
enrolment before they get a session. Nobody holds a session without a second factor at any point, which is what
the requirement is for.

Both count against the per-user attempt limit above.

Rejected: enrolling the new authenticator beside the old one and switching on confirmation. It needs a second
secret column. Rejected: leaving a required hub with no way to change authenticators short of an owner's reset.
Rejected: disable on a code alone; a code can be guessed through a stolen session, a password and a code
together cannot within the limit.

### The owner's reset

A member holding `owner` in an organization may reset the second factor of another member of **that**
organization, from a section of `/settings/security` that lists the organization's members with whether each has
a second factor. `POST /settings/security/members/{user}/reset-two-factor` clears `totp_enabled`, the secret,
`totp_started_at`, `totp_last_step`, the failure counter and lock and every recovery code, ends every session
the member holds, and writes one `action` event in that organization: subject the member's email, actor the
owner's email (`CLAUDE.md`: never "without writing an `action` event that names the actor").

The rules, in the order they are checked:

| Case | Answer |
|---|---|
| the actor is not signed in | redirect to `/login` |
| `{user}` is not a member of the actor's current organization | 404 |
| the actor's role there is not `owner` | 403 |
| `{user}` is the actor | 400; a person uses disable or replace on their own |
| `{user}` is the platform operator (`is_admin`), or is also a member of another organization | 409, one sentence for both, naming the CLI command |
| `{user}` has no second factor | redirect back, nothing written |
| otherwise | reset, event, redirect back |

A user is above tenancy, so a second factor protects every organization the user belongs to. An owner of one
organization who reset a member of two would weaken that person's sign-in to the other, which is the "never
across organizations" of the owner's brief. Such a member is reset from the CLI.

The 409 says `this member's second factor is reset by the platform operator, with machinator user
reset-two-factor` and nothing more. It does not say why, so an owner does not learn from it that a member
belongs to another organization, or is the platform operator.

The platform operator `ADMIN` is normally a member of no organization, so an owner gets 404. But
`machinator user add` joins any existing email to an organization (`internal/cli/accounts.go`), the operator's
included, and an owner of that organization could then reset the one account that sees every organization. So
an `is_admin` target is refused whatever its memberships, and is reset from the CLI only. `ADMIN` has no reset
button of its own: `/admin` is one read-only page (`organizations` spec, "The platform operator is a
column on the user"). `ADMIN`'s way to reset anybody, itself included, is the CLI command below.

The section lives on `/settings/security`, not on a members page, because `/settings/members` is
`project-access`'s to add. When that page exists the button may move there.

The reset has no API route and no MCP tool. It is a person's judgement that another person is who they say they
are, made outside the hub, the way approving a runbook run is a person's (`dashboard` spec, "Approving a runbook
run and opening a terminal have no equivalent anywhere else"). A token that could remove a person's second
factor would make every `act` token one password away from that person's account. The `mcp` delta names the
exception, as the `product` spec asks.

Rejected: `admin` may reset too. It is the one control that removes a factor; the smallest set of people holds
it. Rejected: an email to the member with a reset link, which makes the mailbox the second factor.

### The CLI escape hatch

`machinator user reset-two-factor --email <e>` opens the database directly, like `user add`, so it runs only
where `MACHINATOR_DATABASE_URL` is reachable: on the hub's host. There is no `remote` form of it. It clears the
same things an owner's reset does, the failure counter and lock included, ends the user's sessions and prints
`second factor reset for <email>`. The actor is `operatorActor()`, the program and the account it ran under.

The `action` event needs an organization. It is written once in every organization the user is a member of. For
a user who is a member of none, which is the platform operator, it is written in the organization `default` (id
`00000000`), which migration `002` creates and no command removes. An unknown email is an error; a user with no
second factor prints `<email> has no second factor` and writes nothing.

This is how the platform operator locked out gets back in, and how a member of several organizations is
reset.

Rejected: a flag that switches the requirement off for one start. It would let everyone in without a second
factor to rescue one person.

### What is an event and what is a log line

A reset by an owner or from the CLI is an `action` event: one person changed another's sign-in. A lock of the
second step is a `two_factor_locked` event. A person enrolling, disabling, replacing or using a recovery code
changes only their own sign-in, belongs to no one organization, and is logged through `log/slog` at info with
the user's email; a wrong password or code is logged at warn. No line carries a secret, a code or a password.
The settings page shows how many recovery codes are left.

### The QR code is drawn by the hub

Enrolment shows the base32 secret, the `otpauth://` URI as text and as a link (which opens an authenticator on a
phone), and a QR code of the URI as inline SVG. The encoder is a new package, `internal/qr`, on the standard
library: byte mode, error-correction level M, versions 1 to 10 (up to 213 bytes), the standard's eight masks and
its penalty rules. A URI too long for version 10 shows no QR code and the text still works. It is about 350
lines; `go.mod` does not change.

It is worth those lines because, where the flag is on, every person must enrol, and typing 32 characters into a phone is
where enrolment fails.

It is verified without a decoder: `internal/qr/testdata` holds module matrices made once by a reference
encoder, for fixed inputs at a forced version, level M and each of the eight masks, and for three inputs with
the mask the reference chose. The reference encoder is a tool run once on a developer's machine, with its name
and version recorded beside the fixtures; it is not a dependency of the module. A real code is scanned with a
phone once.

Rejected: a Go QR module (a fourth dependency, `CLAUDE.md`). Rejected: a JavaScript encoder in `/static/` (HTMX
and uPlot are the whole front-end toolkit, `CLAUDE.md`). Rejected: an image from an outside service, which
would send the secret off the hub. Text only stays the fallback: if the owner prefers it, group 6 of the tasks
is dropped and nothing else changes.

### One migration

The next unused number at build time (owner's decision 3; `CLAUDE.md` asks for the owner's word for a migration,
and this is it). It adds to `users`: `totp_secret_ciphertext BYTEA` (NULL when there is none), `totp_enabled
BOOLEAN NOT NULL DEFAULT FALSE`, `totp_started_at TIMESTAMPTZ`, `totp_last_step BIGINT NOT NULL DEFAULT 0`,
`totp_failures INTEGER NOT NULL DEFAULT 0`, `totp_locked_until TIMESTAMPTZ`, and a check that `totp_enabled`
implies a secret. The last three of those six came out of the review of 2026-12-10 (the expiry of an unconfirmed
secret and the lock); they are in the same one migration. It creates `recovery_codes (user_id, code_hash,
used_at)`, primary key `(user_id, code_hash)`, `user_id` referencing `users(id) ON DELETE CASCADE`.

`recovery_codes` has no `org_id`, no row-level security and no policy, and joins the named exceptions with its
reason in the schema test: a recovery code is how a person signs in, and a person is above tenancy, as `users`
and `sessions` are.  Every addition is nullable or defaulted, so the previous release serves on the migrated
schema (`.claude/rules/go.md`, "Expand, then contract"). The pending sign-in needs no table.

## Risks

- **The owner locked out.** The flag applies to `ADMIN`. The way back is the CLI command on the host.
- **A reset is only as good as the owner's check.** After a reset the password alone signs in (flag off) or
  enrols a new authenticator (flag on). The owner resetting must know the person asking is the member.
- **The hub's clock.** A hub more than a step out refuses good codes. The hosts run a time service; the
  rollout checks it.
- **In-memory state.** Pending sign-ins and the limiter are lost on restart, which costs a retyped password.
  Several hub processes would need both in a shared store, as the `organizations` spec already says of the
  limiter.

## Answered by the owner

Answered on 2026-12-10:

- The QR code is drawn by the in-repo encoder in `internal/qr` (owner, in chat).
- `totp_last_step` is the third column in the one migration, within the yes for one migration.
- A member of several organizations is reset from the CLI only, the strict reading of "never across
  organizations".
- The three lock and enrolment columns (`totp_started_at`, `totp_failures`, `totp_locked_until`) are in the same
  one migration, and a key rotation deleting every recovery code is accepted: the orchestrator's call within the
  owner's decisions, reported to the owner on 2026-12-10.

## Review of 2026-12-10

An independent review of the plan found ten things, all confirmed. Where each is answered:

| Finding | Answer |
|---|---|
| F1 | "One attempt limit per user for everything under `/settings/security`"; the password on disable and recovery-codes; the ten-minute expiry of an unconfirmed secret; tasks 3.3, 3.5, 5.3 |
| F2 | "Recovery codes": 80 bits, HMAC-SHA256 under a derived key; tasks 1.3, 2.3 |
| F3 | "The owner's reset": an `is_admin` target is refused; tasks 3.6, 5.4 |
| F4 | "Wrong codes at the second step are logged, counted on the user and lock it"; tasks 2.6, 3.2, 5.1 |
| F5 | "Rotation can be run again"; task 2.5 |
| F6 | task 4.3 reads `deploy/hub.env.example` in a test |
| F7 | task 5.1 varies the address and posts a foreign email |
| F8 | four MODIFIED requirements in the `organizations` and `dashboard` deltas; task 7.2 |
| F9 | the `organizations` delta's enrolment requirement and the generic 409 |
| F10 | task 5.3 asserts `Cache-Control: no-store` |

## Open questions for the owner

- Three more `users` columns in the one migration (`totp_started_at`, `totp_failures`, `totp_locked_until`):
  accepted, as `totp_last_step` was?
- A key rotation deletes every recovery code, since a keyed hash cannot be re-keyed without the code. Each
  person makes new ones afterwards. Accepted?
