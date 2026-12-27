## Line and order

Line `feat/hub-single-sign-on`, with a draft pull request. No migration; no change to `go.mod` or `go.sum`.
`design.md` holds the decisions these tasks lean on.

Rules the build must keep (CLAUDE.md, `.claude/rules/core.md`, `.claude/rules/go.md`):

- Standard library and the three dependencies on record only; in particular not `golang.org/x/oauth2`.
- `Service` is the only door to the store; handlers are parse, call, encode.
- Secrets are compared in constant time and never logged or put in an error text.
- The clock and the `*http.Client` are injected. Every exported identifier has a doc comment.
- Tests are table-driven with `t.Run`; a database comes from `storetest.Open(t)`; never two `go test` runs in one
  tree outside `make check`.
- While the line is worked on: `make quick` and the tests of the package being changed.
- Lines are at most 120 characters; comments only for a non-obvious why.

## 8. Build, in order

- [x] 8.1 The change's record: proposal, design, tasks and the deltas of `organizations`, `configuration` and
      `dashboard`. Verified by `openspec validate --all --strict --no-interactive`.
- [x] 8.2 `internal/oidc/oidctest`: `New(t)` on a TLS test server serving discovery, a key set, an authorization
      endpoint and a token endpoint that checks `client_secret_basic` and the PKCE verifier; hooks that bend the
      discovery document, the claims, the header, the raw token and an endpoint's answer; a clock; `RotateKey`,
      `Down`, `Hits`, `Authorize`; `Listen(addr)` on loopback for the browser drive, with the `serve` command to run it.
      Verified by its use in 8.3.
- [x] 8.3 `internal/oidc`: `Config`, `New`, `Provider.AuthURL`, `Provider.Exchange`, `Identity`, `ErrUnavailable`,
      `ErrCodeRefused` and `ErrInvalidToken`, as `design.md` says. Verified by `go test -count=1 ./internal/oidc/...`:
      every refusal of the token and of discovery, the caches under an injected clock, the exact `Authorization`
      header, and no secret, code, verifier, nonce or token in any error.
- [x] 8.4 Store: `SingleSignOnPrefix`, `SingleSignOnTag`, `SingleSignOnSession`, `CreateSingleSignOnSession`;
      `createSession` takes the prefix. Verified in `users_test.go`: the value resolves through `SessionUser`; with
      the prefix removed, added to a password session or the tag swapped it is `ErrNotFound`; the row is listed by
      `SessionsForUser` and goes with `DeleteSessionsForUser`.
- [x] 8.5 Service (`internal/hub/singlesignon.go`): `SingleSignOn{Issuer, ClientID, ClientSecret, Subjects,
      Client}`, `Config.SingleSignOn`, the two paths, `SingleSignOnEnabled`, `StartSingleSignOn`,
      `FinishSingleSignOn` (state in constant time before anything goes out, exchange, pin, user, active,
      session, never through `afterPassword`), the five errors, and `Viewer` as `design.md` says. Verified on
      `storetest.Open(t)` with `oidctest`: a table over `FinishSingleSignOn` that also counts that no user or
      membership is created; a table over `Viewer` crossing the requirement with enrolment and every way a pin
      goes; the log holds no secret.
- [x] 8.6 Web: the two handlers and the callback's limiter beside `/login`, the attempt cookie, the link in
      `login.html`, and both routes answering 404 with no provider. Verified by
      `internal/hub/web/singlesignon_test.go`: the redirect and the cookie's attributes, the happy callback and its
      headers, the kept return address, every refusal of the `organizations` delta, its limit apart from
      `/login`'s, and `TestRoutesAreAllGated` unchanged.
- [x] 8.7 CLI (`internal/cli/singlesignon.go`): the flags, the refusals of the `configuration` delta before the
      store is opened, and the start-up line. Verified through `Run`: one row per refusal with the variable named
      and no secret, the flag over the variable, the parsing of the pairs, and a hub with an unreachable issuer
      starting and serving `/version`.
- [x] 8.8 The whole system (`internal/e2e/singlesignon_test.go`): a consent request started signed-out comes back
      through the test issuer to the consent page, on a hub that requires a second factor and a user with none; an
      unpinned subject ends on the 403 page and stays signed out. Verified in `make check`.
- [x] 8.9 Deploy files and docs: the variables in `deploy/hub.env.example`, `deploy/compose.yml` and its copy in
      `deploy/install.sh`, `deploy/compose.env.example`; in `README.md` the five rows and a "Single sign-on"
      section (redirect URI, finding subjects, the second factor, outbound HTTPS, the provider being down, rolling
      back). Verified by `make install-check`, a test naming the variables in the files, and `make quick`.
- [x] 8.10 The deferred change `single-sign-on`: a paragraph under `## Status` saying what now exists:
      `internal/oidc` with RS256 only, a hub-wide provider whose precedence over an organization's has to be
      decided there, and a second-factor answer for the hub-wide case only. Verified by `openspec validate`.
- [x] 8.11 Browser drive on a scratch database. Start the issuer with
      `go run ./internal/oidc/oidctest/serve -listen 127.0.0.1:9096` and the hub with `--public-url
      http://127.0.0.1:8080`, `--require-two-factor`, a secrets key, `MACHINATOR_HUB_OIDC_ISSUER=
      http://127.0.0.1:9096` and the client id and secret the program prints. Change who the issuer signs in with
      `GET http://127.0.0.1:9096/as?sub=<subject>&email=<email>`. See: the link; an unpinned sign-in showing the
      subject; a pinned person with no factor reaching the fleet; the platform operator reaching `/admin`; a consent
      request returning to the consent page; with the issuer stopped and the hub restarted, the link saying
      unavailable and the password working; an unpinned person seeing nothing change.
- [x] 8.12 Ritual, in the shipping commit: archive the change and read the merged requirements; `gofmt -l .`,
      `go vet ./...`, `go test -race -count=1 ./...`, `make install-check` and
      `openspec validate --all --strict --no-interactive`, all through `make check`;
      `git diff --stat master -- go.mod go.sum internal/hub/store/migrations` prints nothing; no tool was added.
