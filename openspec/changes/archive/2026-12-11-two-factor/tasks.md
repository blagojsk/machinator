## 1. TOTP and recovery codes, without a database

- [x] 1.1 `internal/totp`: the code for a secret and a step, and verification of a candidate against the current
      step and one either side, returning the step that matched; constant-time comparison; the clock is a
      parameter. Verified by table tests with `t.Run` over RFC 4226 Appendix D's HOTP values and RFC 6238
      Appendix B's SHA-1 times (the six low digits), plus cases for one step early, one step late, two steps
      out, a five-digit and a non-digit input.
- [x] 1.2 Secret generation (20 bytes, base32 without padding) and the `otpauth://` URI with the issuer from
      `MACHINATOR_HUB_PUBLIC_URL`'s host or `machinator`. Verified by table tests: URI text for a plain email,
      an email with `+` and a public URL with a port; the secret decodes to 20 bytes.
- [x] 1.3 Recovery codes: ten codes of sixteen Crockford base32 characters (80 bits), the
      `xxxx-xxxx-xxxx-xxxx` form, and the normalisation before hashing. Verified by table tests: upper case,
      spaces, hyphens, `o`/`i`/`l` accepted as the code shown; a fifteen-character input refused; ten distinct
      codes per call.

## 2. Store

- [x] 2.1 The one migration, numbered the next unused at build time: the six `users` columns, the check that
      `totp_enabled` implies a secret, and `recovery_codes`. Verified on `storetest.Open(t)`: a test that the
      check refuses an enabled row with no secret and that deleting a user removes their codes; the existing
      migration tests; and `make check`'s previous-release-on-new-schema gate.
- [x] 2.2 `recovery_codes` joins `aboveTenancy` in `internal/hub/store/schema_test.go` with its reason. Verified
      by the schema test passing with it and failing when the entry is removed (shown once, by hand).
- [x] 2.3 Sealing a TOTP secret under the per-user key (salt `machinator/two-factor/v1`, info `user <id>`, user
      id as additional data), and the recovery-code key (same salt, info `recovery codes`) with HMAC-SHA256.
      Verified by table tests in `internal/hub/store`: round trip, another user's id fails with
      `store.ErrDecrypt`, a tampered byte fails, no key refuses; a code's stored value differs from its plain
      SHA-256 and is not found under another secrets key (F2).
- [x] 2.4 Store methods for: storing an unconfirmed secret with `totp_started_at`, confirming (flag, step and
      codes in one transaction), accepting a step by compare-and-set, using a recovery code once, replacing
      the codes, clearing a second factor with the user's sessions, counting unused codes, listing an
      organization's members with their flag, and counting a user's memberships. Verified on
      `storetest.Open(t)` with table tests, including two goroutines submitting the same step and the same
      recovery code, of which exactly one wins each.
- [x] 2.5 `mach secrets rotate` re-encrypts `users.totp_secret_ciphertext` and deletes `recovery_codes` in one
      transaction of its own, prints both counts, and is resumable for every kind: a row that opens under the
      new key is skipped and counted. Verified by extending the rotation test on `storetest.Open(t)`: two
      enrolled users open under the new key and not the old; a run made to fail in the TOTP transaction (one
      user's ciphertext corrupted) leaves organizations rotated, and after the row is repaired the same command
      succeeds with every organization's rows counted as skipped; a third run re-encrypts 0; a run whose new
      key is the key in use deletes no recovery code. The resumed-run test fails against today's rotation
      (F5).
- [x] 2.6 The failure counter and lock: one `UPDATE` that adds one to `totp_failures` and sets
      `totp_locked_until` by the schedule, and the reset to 0 on a correct value. Verified on
      `storetest.Open(t)` by a table test with an injected clock over failures 1 to 25 asserting the lock at
      5, 10, 15, 20 and 25 (15 minutes, 1 hour, 4 hours, 24 hours, 24 hours) and none between, and that the
      values survive a fresh `Store` on the same database (F4).

## 3. Service

- [x] 3.1 The pending sign-in: created by `SignIn` and `SignUp` in place of a session, held in memory as a
      SHA-256 with the user id, ten minutes, five wrong codes, removed when it becomes a session; injected
      clock. Verified by `internal/hub` table tests on `storetest.Open(t)`: enrolled user gets a pending
      sign-in and no `sessions` row; expiry; the fifth wrong code ends it; a deactivated user is refused at
      the second step.
- [x] 3.2 The second step: a six-digit value as TOTP, anything else as a recovery code; replay refused; the
      session records this request's address and user agent. Every wrong value is logged at warn with the email
      and address and never the value, counted on the user, and locks the step by the schedule; a lock writes a
      `two_factor_locked` event (a new `model` event kind) in each of the user's organizations, or in `default`
      for a user in none; while locked a correct code is refused and not counted. Verified by `internal/hub`
      tests on `storetest.Open(t)` with an injected clock and a capturing `slog` handler: correct code,
      replayed code, code one step out, recovery code once and then refused; five wrong codes across two
      pending sign-ins lock for 15 minutes and write one event per organization; a correct code during the
      lock is refused and after it is accepted; the log holds the email and not the submitted value (F4).
- [x] 3.3 Enrolment start and confirm, for a viewer and for a pending sign-in; refusal without a secrets key
      and while already enabled; other sessions ended on confirm; an unconfirmed secret expires ten minutes
      after `totp_started_at` and the refusal clears it. Verified by `internal/hub` tests on
      `storetest.Open(t)` with an injected clock, including an unconfirmed enrolment that gates no sign-in and
      a correct code at eleven minutes answering `this enrolment expired; start again` (F1).
- [x] 3.4 The requirement: `Config.RequireTwoFactor`; `SignIn` and `SignUp` open a pending sign-in for a user
      with no second factor; `Viewer` ends and refuses a session whose user has none. Verified by `internal/hub`
      tests: a session opened with the requirement off is refused by a fresh `Service` with it on; a user with
      `is_admin` is not exempt; with it off, an enrolled user is still asked.
- [x] 3.5 Disable (refused under the requirement), replace (ends every session) and new recovery codes, each
      needing the current password and a current code. Verified by `internal/hub` table tests for each refusal
      sentence in the `organizations` delta, including a right code with a wrong password on disable and on
      recovery-codes changing nothing (F1).
- [x] 3.6 The owner's reset, with the rules of the delta's table and the `action` event; refused to a token
      principal. Verified by `internal/hub` tests on `storetest.Open(t)` with two organizations: owner resets a
      member (event's actor and subject asserted, failure counter and lock cleared), admin 403, foreign user
      404, self 400, member of two organizations 409, a user with `is_admin` whom `user add` joined to the
      organization 409 with the identical sentence (F3, F9), member with no second factor writes nothing, a
      token principal refused.

## 4. Configuration and CLI

- [x] 4.1 `--require-two-factor` / `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` (`1` and nothing else) and the two
      start-up refusals. Verified by `internal/cli` tests through `Run`: `false` reads as off, the flag wins,
      and each refusal's message, against `storetest.Open(t)`.
- [x] 4.2 `machinator user reset-two-factor --email <e>`, with usage text. Verified by `internal/cli` tests
      through `Run` on `storetest.Open(t)`: the platform operator (event in `default`), a member of two
      organizations (one event each), an unknown email (non-zero, nothing written), a user with no second
      factor, and a missing `--email` as a usage error.
- [x] 4.3 `deploy/hub.env.example` names the variable, commented out. Verified by a new `internal/cli` test
      that reads `deploy/hub.env.example` and fails unless it holds the line
      `# MACHINATOR_HUB_REQUIRE_TWO_FACTOR=1`; shown failing once with the line misspelt. `make install-check`
      does not read that file and is not the evidence (F6).

## 5. Dashboard

- [x] 5.1 `GET`/`POST /login/two-factor` and the `machinator_pending` cookie; the code step counted by the
      login limiter under the pending user's email and the client address. Verified by `httptest` tests in
      `internal/hub/web`: the redirect and cookies after a right password, 401 and the sentence on a wrong
      code, a pending cookie alone redirected from `/` and answered 401 under `/ui/`, and 429 with
      `too many wrong codes; try again later` while the user is locked. The limiter is proved per key (F7):
      eleven attempts for one email, each from a different address through a trusted proxy's
      `X-Forwarded-For`, so only the `email:` key can refuse the eleventh; eleven attempts from one address
      for different accounts, so only the `ip:` key can; and a post carrying an `email` field that names
      another account leaves that account's count untouched (its own sign-in is still answered normally).
- [x] 5.2 `GET`/`POST /login/two-factor/enrol` and `POST /login/two-factor/enrol/confirm`. Verified by
      `httptest` tests with the requirement on: an unenrolled user reaches only the routes the delta names
      (a table over every registered route), a correct code sets the session cookie and shows ten codes, the
      response carries `Cache-Control: no-store`, and `/signup` in the hosted mode leads to enrolment.
- [x] 5.3 `/settings/security` and its `POST` routes: enrol, confirm, disable, replace, recovery codes; the nav
      link; the per-user attempt limit under `security:<user id>`. Verified by `httptest` tests: each happy
      path, each refusal sentence, a `viewer` can enrol, the secret absent from a second `GET`; every response
      that shows a secret or recovery codes carries `Cache-Control: no-store` (F10); ten wrong codes on disable
      make the eleventh post to each of the five routes answer 429 while another user is answered normally;
      ten wrong passwords on enrol make the eleventh answer 429 (F1).
- [x] 5.4 The owner's member list and `POST /settings/security/members/{user}/reset-two-factor`. Verified by
      `httptest` tests for every row of the delta's table, that the two 409 cases (`is_admin`, another
      organization) have byte-identical bodies (F3, F9), and that an `admin` and the platform operator get no
      list.
- [x] 5.5 Token authentication is untouched. Verified by an `httptest` test with the requirement on: a valid
      API token on `/api/hosts`, an MCP call over the SDK's in-memory transport and a host token on
      `/api/agent/*` answer as they do with it off.

## 6. QR code

- [x] 6.1 `internal/qr`: byte mode, level M, versions 1 to 10, the eight masks and the penalty rules, and an
      SVG writer; a payload over 213 bytes is an error the page turns into "no QR code". Verified by table
      tests against module matrices in `internal/qr/testdata`, made once by a reference encoder (name and
      version recorded there) for fixed inputs at forced versions 1, 4, 7 and 10 under each mask, and for three
      inputs with the reference's own mask choice; plus the too-long case.
- [x] 6.2 The enrolment pages draw the QR code inline. Verified by the `httptest` tests of 5.2 and 5.3
      asserting an `<svg` in the start response only, and by scanning it with a phone in 8.1
      (the phone scan is the orchestrator's, still to do).

## 7. Record

- [x] 7.1 The `organizations`, `store`, `configuration`, `cli`, `variables`, `dashboard` and `mcp` deltas agree
      with what was built; the README's configuration table carries the variable. Verified by
      `openspec validate --all --strict --no-interactive`.
- [x] 7.2 At archive, by hand: the `store` spec's migration list gains the migration's line with its real
      number, the `configuration` spec's hub table gains the variable's row, the `product` spec's sentence of
      deliberate MCP exceptions gains "a person's second factor", and wherever the specs list event kinds
      `two_factor_locked` is among them. The four MODIFIED requirements the review asked for (F8) are read in
      the merged specs and checked for lost detail: `organizations` "A visitor signs in with an email and
      password and gets a session cookie" and "`/login` is rate-limited by email and by client address",
      `dashboard` "The dashboard's tenant writes arrived in a fixed order and every other page is read-only"
      and "Approving a runbook run and opening a terminal have no equivalent anywhere else"; likewise
      `variables`' rotation requirement and `organizations`' exempt-tables requirement. Verified by reading
      each merged requirement once (`openspec/config.yaml`, archive guidance) and by
      `openspec validate --all --strict --no-interactive`.

## 8. Browser drive and ritual

- [x] 8.1 Drive it in a browser against the local hub on a scratch database
      (`docker exec machinator-test-postgres createdb -U postgres scratch`), with `MACHINATOR_SECRETS_KEY` set
      to a key made for the drive. With the requirement off: enrol at `/settings/security` with a real
      authenticator (scan the QR code), sign out, sign in with a code, sign in with a recovery code, see a
      replayed code refused, five wrong codes lock the step and the event appear at `/events`, eleven posts
      to the security page answer 429, disable. As an owner: reset a member, see the event at `/events`. As an `admin`
      and as a `viewer`: no member list. With the requirement on: an unenrolled owner and the platform operator
      are each held at enrolment and `/` and `/admin` redirect to `/login`; disable is refused; replace leads
      back to enrolment; `machinator user reset-two-factor` lets a locked-out operator back in. Report what
      was seen, with screenshots on the pull request.
      Driven 2026-12-11 by the orchestrator; findings fixed in 08bfded.
- [ ] 8.2 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`. No tool was added, so the tool count stays 69 and
      the recount is the existing test passing.

## 9. Escape hatch

- [x] 9.1 The README's operations section carries the escape hatch,
      `machinator user reset-two-factor --email <e>`, run on the hub's host as the hub's user.
      Verified by reading the rendered README.
