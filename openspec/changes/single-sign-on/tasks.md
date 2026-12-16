## Line and order

Line `feat/single-sign-on`, branched from `batch/people`, with a draft pull request into it. It is the last of
the batch's four lines to merge (`project-access/design.md`, "Batch"). Section 1, tasks 2.1 to 2.3 and section
3 touch nothing the other lines touch and start at once; task 2.4 and section 4 onward are built after
`feat/mcp-oauth` has merged into `batch/people` and the batch branch has been merged into this line, because
`createSession`, `SessionUser`, `Service.Viewer`, `afterPassword`, the pending sign-in and `handleLogin` are
changed by the lines before it. Task 4.3 waits on the owner's answer to the
proposal's open question and on nothing else. Migration `035_single_sign_on.sql`; no change to `go.mod`.

Rules the build must keep (CLAUDE.md and `.claude/rules/`): a secret is sealed with the hub's secrets key or
stored as its SHA-256, never in clear, never logged and never shown again; secrets are compared in constant
time; `Service` is the only door to the store and handlers are parse, call, encode; every action writes an
`action` event naming the actor; another organization's resource is a 404; no dependency is added; everything
takes its clock and its HTTP client as parameters; tests are table-driven with `t.Run`, fakes only at process
boundaries, a database from `storetest.Open(t)`; lines are at most 120 characters and comments sparing. Never
two `go test` runs in one tree. `design.md` holds the decisions these tasks lean on.

## 0. Before building

- [ ] 0.1 Fold review findings F2 and F8 of PR #185 (deferred with this change) into the design, delta and
      tasks before building. Verified by a Fable plan review of the result raising neither again.

## 1. OpenID Connect, without a database

- [ ] 1.1 `internal/oidc`: discovery (`Discover(ctx, issuer)`), refusing a document whose `issuer` differs,
      a body over 1 MiB and a redirect; the authorization URL with `state`, `nonce` and an S256 challenge.
      Verified by table tests against an `httptest` TLS server: a good document; a wrong `issuer`; a 404; a
      2 MiB body; a 302; the URL's query for a client id holding a space and a redirect URI with a path.
- [ ] 1.2 The code exchange and ID token verification: RS256 and ES256 against the key set, `iss`, `aud`,
      `azp`, `exp`, `iat`, `nonce`, the one refetch on an unknown `kid`, and the returned subject, email,
      verified flag and `amr`. Verified by table tests with keys generated in the test and an injected clock:
      a good RS256 and a good ES256 token; `alg` `none`, `HS256` signed with the public key's bytes, a
      tampered payload, a wrong `iss`, an `aud` without the client id, two audiences with no `azp`, an expired
      token, an `iat` five minutes ahead, a wrong `nonce`, an unknown `kid` before and after a key rotation at
      the fake issuer, `email_verified` as `true`, `"true"`, `false` and absent, `amr` absent and present.
- [ ] 1.3 The hosted-mode dialler: a `Control` function that refuses loopback, private, link-local and
      unspecified addresses, and the cache of documents and key sets for an hour. Verified by a table of
      addresses through the function, by a name resolving to `127.0.0.1` being refused through a client built
      with it, and by a counting fake issuer seeing one discovery for two sign-ins inside the hour and two
      across it with the injected clock.

## 2. Store

- [ ] 2.1 `internal/hub/store/migrations/035_single_sign_on.sql`: the five `organizations` columns with the
      two checks, and `sessions.sso_org_id` and `sso_second_factor`. Verified on `storetest.Open(t)`: the
      check refuses `require_sso` with an empty issuer and a default role of `owner`; deleting an
      organization deletes the sessions bound to it; the schema test still passes; the migration tests;
      `make check`'s previous-release-on-new-schema gate.
- [ ] 2.2 `internal/hub/store/sso.go`: `SetSingleSignOn` (sealing the secret under the organization's key
      with its id as additional data, keeping the stored secret when none is given), `SingleSignOn(orgID)`
      returning the settings without the secret, `SingleSignOnSecret(orgID)`, `ClearSingleSignOn` (which also
      clears `require_sso`), `SetRequireSingleSignOn`. Verified by table tests: round trip; another
      organization's id fails with `store.ErrDecrypt`; a tampered byte fails; no key is `ErrNoSecretsKey`;
      the ciphertext never equals the secret; clearing empties all five.
- [ ] 2.3 `rotate.go`: `RotateSecretsKey` re-encrypts `organizations.oidc_client_secret_ciphertext` in a
      transaction of its own, skipping a row that opens under the new key, and the counts print it; the
      sealed-rows-exist read that the start-up refusal uses counts the column. Verified by extending the
      rotation test: two organizations' secrets open under the new key and not the old; a second run
      re-encrypts 0 and skips 2; and a store with one client secret and no key reports that a key is needed.
- [ ] 2.4 `users.go`: `createSession` takes the organization a session is bound to and the second-factor
      mark; `SessionUser` returns both with the user; `CreateUserWithMembership` (one transaction, a random
      password hash) for the first sign-in. Verified in `users_test.go`: a bound session returns its
      organization and mark; a password session returns neither; the user and the membership appear together
      and neither appears when the membership insert is made to fail.

## 3. Settings through `Service`

- [ ] 3.1 `internal/hub/sso.go`: `Service.SingleSignOn(viewer)`, `SetSingleSignOn`, `ClearSingleSignOn`,
      `SetRequireSingleSignOn`, for a viewer holding `owner` after their current password is checked, and a
      variant for the CLI taking the organization and an actor name. The refusals: a token principal; a role
      below `owner` (`ErrForbidden`); no secrets key; no public URL; an issuer that is not `https`; an issuer
      whose discovery fails or names another issuer; `require` with no issuer; an organization named
      `callback`. Each write records the design's `action` event. Verified in `internal/hub` on
      `storetest.Open(t)` with a fake issuer by a table over principals and inputs, asserting the stored row,
      the event's actor and message, that no event or log line holds the client secret, and that a wrong
      password changes nothing.

## 4. Signing in (after `mcp-oauth` has merged)

- [ ] 4.1 `Service.StartSingleSignOn(organizationName)` and `Service.FinishSingleSignOn(attempt, code, state)`:
      the attempt's values, the state compared in constant time, the exchange and verification through
      `internal/oidc`, and the matching rules of the design, ending in `afterSingleSignOn`. Verified in
      `internal/hub` on `storetest.Open(t)` with a fake issuer by a table: a member signs in; an unverified
      email is refused naming the address; an unknown email with a default role becomes a user and a member at
      it, with the `action` event; with no default role nothing is created and the refusal says an admin has to
      send an invitation first; a user of another organization is refused with the same sentence even with a
      default role set, and gains no membership; a user with `is_admin` is refused; a wrong state and a wrong
      nonce are refused; an organization with no issuer is `store.ErrNotFound`.
- [ ] 4.2 Binding: a session opened by 4.1 carries `sso_org_id`, and `Service.Viewer` resolves it to that
      membership alone, clears `IsAdmin` on the viewer and ends it when the membership is gone; a pending
      sign-in carries the organization so the session it becomes is bound too. Verified in `internal/hub`: a
      member of two organizations who signs in through the first has one organization, and asking for the
      second by id returns the first; `AdminOrganizations` answers `ErrForbidden`; removing the membership
      ends the session at the next `Viewer`; a password session of the same person still sees both; and for
      that person `Service.Sessions`, `SignOutEverywhere`, every `/settings/security` write and an enrolment
      from a pending sign-in opened through the issuer answer `ErrForbidden`, while a person who belongs to
      this organization alone is refused none of them (in `internal/hub/web`: the two pages answer 403 with
      `sign in with your password to manage this`).
- [ ] 4.3 `Service.afterSingleSignOn(user, organization, amr)`, per the owner's answer to the open question
      (`design.md`, options A, B and C; C is recommended), and the delta's sentence and scenario for it
      written in the same commit. Whatever the answer, `sessions.sso_second_factor` is set exactly when the
      issuer's sign-in stood in for the hub's factor, and `Service.Viewer` lets such a session through on a
      hub that requires a second factor. Verified in `internal/hub` by a table over the four cases (enrolled
      or not, hub requiring or not) crossed with `amr` absent, `["pwd"]` and `["pwd", "mfa"]`, asserting a
      session, a pending code step or a pending enrolment as the chosen option's row of the design's table
      says, the mark on the session, and that a session without the mark for a user without a factor is still
      ended by `Viewer` on a hub that requires one.
- [ ] 4.4 `require_sso`: `Service.Viewer` leaves out, for a password session, every organization that requires
      single sign-on of that member; `SignIn` refuses after a correct password when nothing is left, with the
      organizations' names for the link. Verified in `internal/hub` by a table: an operator of one requiring
      organization is refused with its name, and a wrong password for the same person gets the ordinary
      refusal with no name; an owner of it signs in; an owner of one and operator of a requiring other signs
      in and sees one; a session opened before the requirement was set loses the organization at its next
      request; the platform operator is never refused; a token of the organization is unaffected.

## 5. The routes

- [ ] 5.1 `internal/hub/web/oidc.go`: `GET /login/oidc/{organization}` and `GET /login/oidc/callback`,
      registered only with a public URL, the `machinator_oidc` cookie with the attributes of the design,
      cleared on every callback, both counted against the login limiter by address, ending in the same
      `finishPassword` that `/login` ends in (session cookie, or pending cookie and redirect), `next`
      honoured. Verified in `internal/hub/web` with `httptest` and a fake issuer: the start redirects to the
      issuer's authorization endpoint with the client id, the redirect URI and an S256 challenge, and sets
      the cookie; the callback sets the session cookie and redirects to `/`; an organization with no issuer
      answers 404 on the start; a callback with no cookie, an expired one and a wrong `state` are refused
      with the cookie cleared; an `error` parameter from the issuer shows a page and clears the cookie; the
      eleventh start from one address is 429; without a public URL both routes are 404.
- [ ] 5.2 `templates/login.html`: the single sign-on field, and the refusal of 4.4 with its link. Verified in
      `internal/hub/web`: the field posts to the start route for the name typed, and a refused member's page
      carries `/login/oidc/<name>`.

## 6. The settings page and the command

- [ ] 6.1 `internal/hub/web/sso.go` and `templates/sso.html`: `GET` and `POST /settings/sso`, the redirect URI
      shown for the owner to register at the issuer, the secret field always empty, a Remove button, and the
      sentences for a missing key, a missing public URL and an issuer that sends no `email_verified`. Verified
      in `internal/hub/web`: an owner sees and saves; an admin, an operator and a viewer get the plain 403 on
      both methods; the saved page never contains the secret; a wrong password answers 401 and changes
      nothing; the eleventh attempt is 429; the nav links to the page for an owner only.
- [ ] 6.2 `internal/cli/accounts.go`: `machinator org sso set|show|clear`, in `runOrg` and `printOrgUsage`,
      the secret read from `--client-secret-file`. Verified through `Run` in `internal/cli` on `storetest`:
      `set` then `show` prints the issuer, client id, default role and requirement and never the secret; a
      missing file and an `http://` issuer are refused; `clear` empties it; the `action` event names the
      operator.
- [ ] 6.3 `machinator hub` refuses to start when a client secret is stored and `MACHINATOR_SECRETS_KEY` is
      unset, with the message the variables' refusal gives. Verified through `Run` in `internal/cli`.
- [ ] 6.4 Drive it in a browser, on a scratch database, against a real OpenID Connect issuer run locally in a
      container, the hub started with `--public-url` and a secrets key: an owner configures the issuer at
      `/settings/sso` and the page shows no secret afterwards; a member signs in through the login page's
      field and lands on the fleet; the switcher shows one organization for a person who belongs to two; a
      new address is created at the default role, and with none set is told an invitation is needed; with
      the requirement on, an operator's password sign-in is refused with the link and the owner's still
      works; an admin opens `/settings/sso` and gets 403; the events page shows the configuration and the
      first sign-in with their actors; and the second-factor behaviour of 4.3 is seen once with the hub
      started with `--require-two-factor` and once without. Verified by reporting what was seen, not by the
      suites.

## 7. The whole system

- [ ] 7.1 `internal/e2e/e2e_test.go`: a fake issuer, an organization configured through `Service`, a sign-in
      driven over HTTP from the start route to a fleet page, and the second organization of the same person
      absent from that page's switcher. Verified by `internal/e2e` passing inside `make check`, never beside
      another `go test`.

## 8. Record

- [ ] 8.1 `README.md` names single sign-on where it names the dashboard's sign-in and the second factor, and
      the deploy notes say that sessions with `sso_org_id` set are deleted before a rollback past this
      version. Verified by reading the rendered sections.

## 9. Archive

- [ ] 9.1 At archive, by hand, in the commit that ships the change: the `organizations` spec's table of
      `organizations` and `sessions` columns gains the seven; its "A hub may require a second factor" says
      what 4.3 decided for a single sign-on session and lists `/login/oidc/{organization}` and
      `/login/oidc/callback` among the routes a person with no second factor may reach; its "A visitor signs
      in with an email and password" names the second way in; the `store` spec's migration list gains
      `035_single_sign_on.sql`; the `variables` spec's rotation requirement names the client secret among the
      kinds it re-encrypts and the start-up refusal counts it; the `dashboard` spec's "Account and platform
      pages" names `/settings/sso`, and its "have no equivalent anywhere else" gains the single sign-on
      settings; the `mcp` spec gains the sentence that no tool and no route sets an organization's issuer; the
      `cli` spec gains `org sso`. Verified by `grep -c` in each main spec for each new name, with the
      backticks, none at zero, and by `openspec validate --all --strict --no-interactive`.
      The same commit writes into the `organizations` spec, verbatim, what the delta leaves to the design:
      the `machinator_oidc` cookie's name and attributes, the four `action` messages and the refusal
      sentences.
- [ ] 9.2 Before archiving, the delta's paragraph that defers to the open question is replaced by the
      requirement text and scenarios 4.3 wrote, so no archived requirement points at a proposal. Verified by
      `grep -n "open question" openspec/specs/organizations/spec.md` printing nothing.

## 10. Ritual

- [ ] 10.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added: the count
      stays 146, the number `project-access` left, and `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go`
      agrees. `go.mod` and `go.sum` are unchanged (`git diff --stat master -- go.mod go.sum` prints nothing).
      The line itself is merged on its quick part (`make quick`) and the tests of the packages it changed;
      the full gate, the four browser drives and the review run once on `batch/people`.
