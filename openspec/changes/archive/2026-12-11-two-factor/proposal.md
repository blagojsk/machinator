## Status

Planned 2026-12-10 on `feat/two-factor`; nothing is built. The scope and the enforcement are the owner's
decisions of 2026-12-10, in chat: TOTP only, single sign-on split out into the change `single-sign-on`, a hub
setting that requires a second factor and is off by default, and exactly one migration.

## Why

The dashboard is signed in to with an email and a password and nothing else. A hub
reaches every host it manages and can deploy to, restart and open a terminal on them, so one leaked password is the
whole
fleet. A second factor is what stands between the two.

What exists already and is built on: the password sign-in at `/login`, the session cookie and `sessions` table,
the in-memory rate limit on `/login` and `/settings/sessions` (`organizations` spec); `MACHINATOR_SECRETS_KEY`
with HKDF-SHA256 and AES-256-GCM for sealed values and `mach secrets rotate` (`variables` spec);
`operatorActor()` for an action taken at a prompt (`internal/cli`). Nothing here waits on anyone outside this
repository. The flag needs `MACHINATOR_SECRETS_KEY` in the hub's environment file, which only the owner
sets.

## What Changes

- **A second step at `/login`.** A person whose second factor is enabled is asked for a six-digit code, or a
  recovery code, after a correct password, and gets no session until one verifies. New routes:
  `GET /login/two-factor`, `POST /login/two-factor`.
- **A hub setting that requires it.** `--require-two-factor` / `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` (default
  off). When on, every person, the platform operator `ADMIN` included, who has no second factor is sent to
  enrolment right after a correct password and gets no session until it is done; a session whose user has no
  second factor is no session. New routes: `GET /login/two-factor/enrol`, `POST /login/two-factor/enrol`,
  `POST /login/two-factor/enrol/confirm`. API tokens and the MCP endpoint are not affected.
- **Enrolment and management at `/settings/security`.** The secret (base32, the `otpauth://` URI and a QR code
  the hub draws itself) and ten recovery codes are each shown exactly once. New routes: `GET
  /settings/security`, and `POST` to `/settings/security/two-factor/enrol`, `.../confirm`, `.../disable`,
  `.../replace` and `/settings/security/recovery-codes`.
- **An owner's reset** of a locked-out member's second factor, on the same page, recorded as an `action` event:
  `POST /settings/security/members/{user}/reset-two-factor`.
- **A CLI escape hatch**, local only: `machinator user reset-two-factor --email <e>`, which writes an `action`
  event. It is how the platform operator, or a member of several organizations, is let back in.
- **One migration**, the next unused number at build time (owner's decision 3; another branch is taking the
  number after `028`). It adds six columns to `users` (`totp_secret_ciphertext`, `totp_enabled`,
  `totp_started_at`, `totp_last_step`, `totp_failures`, `totp_locked_until`) and creates `recovery_codes`. The
  owner's decision lists the first two; `totp_last_step` refuses a replayed code and was accepted on
  2026-12-10; the other three came out of the review (an unconfirmed secret that expires, and the lock after
  wrong codes) and are an open question in the design. Every column is nullable or defaulted, so the previous
  release still serves on the migrated schema.
- **A new event kind**, `two_factor_locked`, written when wrong codes lock a person's second step.
- **Recovery codes are stored as HMAC-SHA256** under a key derived from `MACHINATOR_SECRETS_KEY`, 80 bits each.
- **Attempt limits.** The second step counts against the `/login` limiter and locks the user progressively
  after wrong codes; every password or code check under `/settings/security` shares one per-user limit.
- `recovery_codes` joins the named tables that carry no organization column and no row-level security policy.
- `mach secrets rotate` re-encrypts the stored TOTP secrets too, deletes the recovery codes (a keyed hash
  cannot be re-keyed), and becomes resumable: a run after a failure skips the rows already under the new key.
- The hub refuses to start when it requires a second factor, or holds an enrolled secret, and has no
  `MACHINATOR_SECRETS_KEY`.
- A QR encoder in `internal/qr`, standard library only. No dependency is added and `go.mod` does not change.
- No command kind and no MCP tool is added; the tool count stays 69.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `organizations`: the second step at `/login`, the pending sign-in, the hub-wide requirement, enrolment,
  recovery codes, disabling and replacing, the owner's reset; `recovery_codes` joins the exempt tables.
- `store`: the three `users` columns, the `recovery_codes` table and how the secret is sealed.
- `configuration`: `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` / `--require-two-factor` and the two start-up refusals.
- `cli`: `machinator user reset-two-factor`.
- `variables`: key rotation covers the TOTP secrets and can be run again after a failure.
- `dashboard`: `/settings/security` and its writes; the two requirements that count the dashboard's writes.
- `mcp`: no tool, and no API route, manages a person's second factor.

## Prerequisites

None; `organizations` and `variables` are built.

## Impact

`internal/hub` (sign-in, the pending sign-in, `Viewer`), `internal/hub/store` (one migration, users, recovery
codes, sealing, rotation), `internal/hub/web` (the routes and three templates), `internal/cli` (the flag and the
reset command), a new `internal/totp` and `internal/qr`. Single sign-on is the change `single-sign-on`, which
lands after this one.
