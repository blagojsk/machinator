## Line and order

Line `feat/change-password`, branched from master once batch 4 (`batch/platform`) is merged, or from the batch
branch the owner names, with a draft pull request. No migration; no change to `go.mod`. Order: store, service,
dashboard, command, guards, record. `design.md` holds the decisions these tasks lean on.

Rules the build must keep (CLAUDE.md, `.claude/rules/core.md`, `.claude/rules/go.md`):

- `Service` is the only door to the store; handlers are parse, call, encode.
- Never an action without an `action` event that names the actor.
- Never modify `go.mod` or add a migration unless explicitly asked. Never commit, push or tag unless asked.
- Never print or log a secret; a password is never a flag, an event field or a log attribute.
- Secrets are compared in constant time (`hmac.Equal`, `crypto/subtle`).
- SQL is hand-written and parameterised, inside `internal/hub/store`. `context.Context` first on I/O; errors
  wrapped with `%w` and tested with `errors.Is`; the clock is injected.
- Every exported identifier has a doc comment that starts with its name; one name per concept; `os.Stdout` and
  its kin in `main.go` and `internal/cli` only; logging through `log/slog`.
- Tests are table-driven with `t.Run`; a database comes from `storetest.Open(t)`; new behaviour comes with a
  test that fails without it. Never two `go test` runs in one tree outside `make check`; `-count=1` is what
  makes a run evidence.
- A change that reaches a screen is driven in a browser, on a scratch database, before the green light is asked
  for: the happy path, the refusal, and the role that must not see it.
- While the line is worked on: `make quick` and the tests of the code being changed. The full gate, the
  browser drive and the review run once, at the milestone.
- Lines are at most 120 characters; comments only when necessary.

## 0. Before building

- [x] 0.1 The owner answers the six decisions of `proposal.md`. Verified by the owner's answer recorded under Status
      with words and date, and, where an answer differs from the recommendation, by the design, the deltas
      and these tasks being revised before section 1 starts. On a no to decision 2: section 4, task 2.4 and
      `specs/cli/spec.md` are dropped, and `reset-password` is taken out of the `dashboard` delta (the fifth
      write), the `mcp` delta, the `organizations` delta (the pending sign-in) and `design.md`.
      Done 2026-12-15: the owner answered all of them at once, "Approve all", recorded under Status.
- [ ] 0.2 Batch 4 is in the tree the line branches from, and `internal/hub/twofactor.go`,
      `internal/hub/web/twofactor.go`, `internal/hub/store/users.go` and `internal/cli/accounts.go` are read
      again against it. Verified by `git log` of those four files since 62c0bf9, named in the pull request.

## 1. Store

- [ ] 1.1 `internal/hub/store/users.go`: `Store.SetPassword(ctx, userID, passwordHash, keep string) error`, one
      transaction through `inTx`: the hash is written, one row or `ErrNotFound`, then every session of the user
      whose `token_hash` is not `hashSecret(keep)` is deleted. Verified in `internal/hub/store/users_test.go`,
      table-driven: with `keep` set that session resolves and two others do not;
      with `keep` empty none does; `AuthenticateUser` takes the new password and refuses the old; an unknown id
      is `ErrNotFound` and deletes nothing; another user's sessions are untouched.
- [ ] 1.2 `internal/hub/store/users.go`: `Store.PasswordStamp(ctx, userID string) (string, error)`, the hex
      SHA-256 of `users.password_hash`. Verified: equal across two reads, different after `SetPassword`, never
      equal to or a substring of the stored hash, `ErrNotFound` for an unknown id.

- [ ] 1.3 `internal/hub/store/users.go`: `Store.ResetPassword(ctx, userID string) (string, error)`: a password from
      the generator `Store.CreateUser` uses, hashed and written through the transaction of `SetPassword` with no
      session kept, returned once. Verified in `users_test.go`: the returned password passes `AuthenticateUser`
      and the old one does not; it has the length `CreateUser`'s has; two calls return different passwords; every
      session of the user is gone and another user's are not; an unknown id is `ErrNotFound`, returns no
      password and deletes nothing.

## 2. Service

- [ ] 2.1 `internal/hub/users.go`: `ErrPasswordUnchanged` (`the new password is the same as the current one`)
      and `Service.ChangePassword(ctx, v Viewer, keepSession, current, next, code string) error`, in the order
      of `design.md`: length, `checkPassword`, unchanged, a fresh `TwoFactorOf` and `takeCode` with recovery
      accepted, `store.PasswordHash`, `Store.SetPassword`, then one `action` event per `orgsOf` and the info
      log. Verified in `internal/hub/twofactor_test.go`, one table over the rows of the delta's table: each
      refusal returns its error, leaves the hash and every session as they were and records no event; a wrong
      password with a right code leaves the code usable; the happy path ends the other session, keeps
      `keepSession`, and writes one event per organization (two for a member of two, one in `default` for an
      operator who is a member of none) with actor and subject the email; a recovery code is marked used.
- [ ] 2.2 `internal/hub/twofactor.go` and `users.go`: `afterPassword` reads `Store.PasswordStamp` and hands it
      to `openPending`, the enrolment race's branch included; `pendingSignIn` carries it;
      `pendingUserRow` reads it again and closes and refuses a pending sign-in whose stamp differs. Every
      reader of a pending sign-in goes through `pendingUserRow`; one that does not is moved onto it. Verified
      by three tests that fail without it: a second step with a right code after `SetPassword` returns
      `ErrNoPendingSignIn` and opens no session; `ConfirmPendingEnrolment` on a hub that requires a second
      factor does the same and enables nothing; a pending sign-in with no change in between still completes.
- [ ] 2.3 A test that no secret leaves: `ChangePassword` (right, and each refusal) and, once 2.4 exists,
      `ResetPasswordByEmail` run against a `slog` handler that captures every record and against the events
      table; the test fails if the old password, the new one, the generated one, a stored hash or a stamp
      occurs in any record attribute, message or event field. Shown failing once, by hand, with the password
      added to the log line.
- [ ] 2.4 (decision 2) `internal/hub/users.go`: `Service.ResetPasswordByEmail(ctx, email, actor string)
      (string, error)`: `UserByEmail`, `Store.ResetPassword` (1.3), one `action` event per `orgsOf` naming
      `actor`. Verified: an unknown
      email wraps `store.ErrNotFound` and writes nothing; every session is gone; `totp_enabled` and the
      recovery codes are unchanged; the returned password signs in and the old one does not; the events are as
      the `cli` delta says.

## 3. Dashboard

- [ ] 3.1 `internal/hub/web/twofactor.go` and `web.go`: `POST /settings/security/password` registered beside
      the other Security writes; `handleSecurityPassword` runs `securityGuard`, compares the two new fields,
      calls `Service.ChangePassword` with the session cookie as `keepSession`, and redirects to
      `/settings/security?notice=password-changed`; `twoFactorProblem` maps `ErrPasswordTooShort` and
      `ErrPasswordUnchanged` to 400. Verified through `httptest` in `internal/hub/web/twofactor_test.go`: the
      delta's table row by row (status and sentence); `Cache-Control: no-store` on every answer; a second
      cookie jar signed in as the same person is redirected to `/login` afterwards while the first is served;
      the eleventh attempt answers 429 with the right password; ten wrong passwords here leave `/login` open
      for that email; `TestRoutesAreAllGated` covers the route and a request with no session is redirected;
      `TestSecurityWritesShareOneBudget` spends part of the budget on the new route.
- [ ] 3.2 `internal/hub/web/templates/security.html` and `securityPage`: a `Password` section above "Second
      factor" with the form of the `dashboard` delta (a hidden `autocomplete="username"` field holding the
      email, so a password manager updates the right entry; `code` only when `.Enabled`), the sentence that it
      signs the person out everywhere else, and the confirmation for `notice=password-changed`, with its link to
      `/settings/tokens` only where the hub registers that route (`svc.OAuthResource() != ""`, the nav's own
      condition), carried to the template as a field of `securityPage`.
      Verified in `twofactor_test.go` on the rendered page: the form and its field names for a `viewer`, an
      `owner` and the platform operator; no `code` field without a second factor and one with it; the
      confirmation for `notice=password-changed` with the link on a hub that has an OAuth resource and the same
      sentence with no link on one that has none; nothing for `notice=x`; no `value` attribute on a password
      field after a refused post.
- [ ] 3.3 `internal/hub/web/static/app.css` only if the form needs a rule the page's existing ones do not give;
      the hashed asset URL follows by itself. Verified by `static_test.go` passing.

## 4. Command (decision 2)

- [ ] 4.1 `internal/cli/accounts.go`: `user reset-password --email E`, shaped as `runUserResetTwoFactor`:
      `ResetPasswordByEmail` with `operatorActor()`, then `password reset for <email>` and `password: <p>` on
      stdout; `reset-password` in `user`'s usage text. No flag takes a password. Verified through `Run` in
      `internal/cli/twofactor_test.go`: each scenario of the `cli` delta, including that `--password x` fails
      as an unknown flag and changes nothing, and that stderr and the captured log hold no password.

## 5. Guards

- [ ] 5.1 `internal/hub/mcp/parity_test.go`: a test that fails if any tool name or any route pattern of
      `internal/hub/api/table.go` contains `password` (none does today; a database's or a registry's password
      is an input key, which the test does not read). Verified by the test passing, and failing once by hand
      with a dummy `change_password` tool. Checked on master and on `origin/batch/platform` at planning. The
      tool count is unchanged everywhere it is asserted.

## 6. Record

- [ ] 6.1 `README.md`: the Security page changes a password; `machinator user reset-password` beside
      `user reset-two-factor`, with the Docker Compose form of the command. Verified by reading the rendered
      section and `make quick` (columns).
- [ ] 6.2 The comment on `web.New` in `internal/hub/web/web.go` still describes the registered paths.
      Verified by reading it against the mux.
- [ ] 6.3 An issue is opened for the limit `design.md` records under "A stream outlives its session":
      `/ui/stream` is not closed when its session ends. Verified by the issue's number in the pull request.

## 7. The whole system

- [ ] 7.1 `mkdir -p logs && make check > logs/check.log 2>&1`, in the background, exit code read, on the line
      with current master merged in.
- [ ] 7.2 Browser drive on a scratch database (CLAUDE.md, "Drive a hub and an agent against a scratch
      database"), hub built from the line, two browsers signed in as one owner. What it must show: the form
      on `/settings/security`; a wrong current password answers `that password is not right` and nothing
      changes; an 11-character new password and two different new fields each get their sentence; the right
      values land on the confirmation with its link to `/settings/tokens`; the first browser still works and
      the second is at `/login` on its next click; the old password is refused at `/login` and the new one
      accepted; `/events` shows `password changed for <email>` with the owner as actor and no password; after
      enrolling a second factor the form has a code field, a post without it is refused and with a current
      code it passes; the eleventh attempt inside fifteen minutes answers the too-many-attempts sentence; a
      member holding `viewer` sees and can use the form, and an `owner`'s member list offers nothing about a
      member's password. The eleventh-attempt step runs last, or as a second person, since every step before it
      spends the same budget of ten. Then `machinator user reset-password --email` for that owner: the printed password
      signs in, the browsers are signed out, `/events` shows `password reset for <email>` naming the program
      and account. Reported as what was seen.

## 8. Archive

- [ ] 8.1 `openspec archive change-password`, in the commit that ships it; the merged `organizations`,
      `dashboard`, `mcp` and `cli` specs are read once and a MODIFIED block that lost detail is fixed by hand.
- [ ] 8.2 Hand edits the deltas do not carry, because their requirements are long and other lines add to them:
      `openspec/specs/product/spec.md`, the list of deliberate exceptions gains "a person's password";
      `openspec/specs/dashboard/spec.md`, "Account and platform pages exist alongside the tenant pages" says
      `/settings/security` shows the person's own password form and second factor. Verified by
      `openspec validate --all --strict --no-interactive`.

- [ ] 8.3 Whichever of this change and `dashboard-redesign` archives second restates "Runbook
      approval, a terminal and a second-factor reset have no equivalent anywhere else" as six writes, the
      fifth a password and the sixth adding a host, carrying the scenarios "A token has no way to change a
      password" and "A token cannot register an agent host by name". Verified by
      reading the merged requirement and by `openspec validate --all --strict --no-interactive`. The product-spec
      line for a host is `dashboard-redesign`'s own (its 12.2), the one for a password is 8.2.

## 9. Ritual

- [ ] 9.1 `gofmt -l .` prints nothing; `go vet ./...`; `go test -race -count=1 ./...` inside `make check`
      only; `make install-check`; `openspec validate --all --strict --no-interactive`. No tool was added, so
      there is no recount.
