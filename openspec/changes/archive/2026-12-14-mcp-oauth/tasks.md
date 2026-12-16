## Line and order

Line `feat/mcp-oauth`, branched from `batch/people`, with a draft pull request into it. It is the third of the
batch's four lines to merge (`project-access/design.md`, "Batch"). Tasks 2.1, 2.2, 2.3, 2.5, 3.1 and 4.1 touch
nothing `project-access` touches and start at once. Everything else is built after `feat/project-access` has
merged into `batch/people` and the batch branch has been merged into this line: section 1 moves a limiter that
line's accept page newly calls, 2.4 edits `tokenColumns`, `scanToken` and `model.Token` as its 2.3 does, and
section 5 onward builds on its reach. Migration `034_mcp_oauth.sql`; no change to `go.mod`.

Rules the build must keep (CLAUDE.md and `.claude/rules/`): a secret is stored as its SHA-256 and shown once,
and compared in constant time; `Service` is the only door to the store and handlers are parse, call, encode;
an endpoint path is spelled where it is mounted and nowhere else; every action writes an `action` event naming
the actor; `last_used` moves only when it is older than five minutes; a resource of another organization is a
404; a method that crosses organizations is on `Store.Across()` and named `…AcrossOrganizations`; no
dependency is added; tests are table-driven with `t.Run` and a database comes from `storetest.Open(t)`; lines
are at most 120 characters and comments sparing. Never two `go test` runs in one tree. `design.md` holds the
decisions these tasks lean on.

## 1. The limiter moves (after `project-access` has merged)

- [x] 1.1 `internal/hub/web/ratelimit.go` becomes `internal/hub/netaccess`'s `RateLimiter` (`NewRateLimiter`,
      `Allow`), with its clock still injected; `internal/hub/web` uses it from there with the numbers it has.
      Verified by the limiter's own tests moving with it and passing, and by `internal/hub/web`'s `/login`,
      second-step and `/settings/security` limit tests passing unchanged.

## 2. Store

- [x] 2.1 `internal/hub/store/migrations/034_mcp_oauth.sql`: `oauth_clients`, `oauth_codes` with forced
      row-level security and 002's policy, the five `tokens` columns, the two partial unique indexes and the
      check that `user_id` and `client_id` are NULL together. Verified on `storetest.Open(t)`: the schema test
      passes `oauth_codes` untold and `oauth_clients` through a new `aboveTenancy` entry with its reason, and
      fails with the entry removed (shown once, by hand); deleting a membership deletes that member's
      consented tokens and codes; a client a token names cannot be deleted; the migration tests; `make check`'s
      previous-release-on-new-schema gate.
- [x] 2.2 `internal/hub/store/oauth.go`: `CreateOAuthClient`, `OAuthClient(id)`, the client count,
      `OrgStore.CreateOAuthCode`, and `Across().ExchangeOAuthCodeAcrossOrganizations`, the one transaction of
      the design (read by hash, the checks handed in as a function, revoke the earlier grant, insert the token,
      delete the code). Verified by table tests: a good exchange leaves one live token and no code; a failed
      check leaves the code and no token; an expired code is `ErrNotFound`; two goroutines exchanging one code
      produce one token; a second exchange for the same member, client and organization revokes the first row.
- [x] 2.3 `Across().RefreshTokenAcrossOrganizations` and `RevokeByRefreshFamilyAcrossOrganizations`, the two
      statements of the design, over the `<family>.<secret>` form. Verified by table tests with an injected
      clock: a refresh replaces both hashes, keeps `refresh_family_hash` and moves both expiries; the old
      access secret no longer resolves through `TokenBySecret`; the old refresh secret presented again
      revokes the row and the new access secret stops resolving; after three refreshes the first, the second
      and the third secret each revoke the row (three cases, a fresh grant each); an unknown string, a string
      with no dot and another grant's family with a made-up second part leave every row of the first grant
      untouched; neither part of a secret is in the table in clear; a refresh past `refresh_expires_at`, for
      a revoked row or with another client id is refused; two goroutines refreshing with one secret, exactly one wins.
- [x] 2.4 `tokenColumns`, `scanToken` and `model.Token` carry `client`, `consented_by` and
      `refresh_expires_at`; `OrgStore.ListTokens` joins the client's name and the member's email;
      `OrgStore.TokensConsentedBy(userID)`. Verified by rows in `tokens_test.go`: a static token carries three
      empty values, a grant carries its client and email, and `TokenBySecret`'s statement count and its
      five-minute `last_used` rule are unchanged (the existing test).
- [x] 2.5 Retention: `Across().DeleteExpiredOAuthCodesAcrossOrganizations` and
      `DeleteUnusedOAuthClients(olderThan)`, called from the retention ticker. Verified in `internal/hub/store`
      and `internal/hub` with an injected clock: a 61-second-old code goes; a 31-day-old client with no token
      goes, one with a revoked token stays, a 29-day-old one stays.

## 3. The metadata and registration

- [x] 3.1 `internal/hub/oauth`: `Handler(svc, issuer, trusted, limiter, logger)` and
      `ResourceMetadataURL(issuer)`; the three `GET` documents built from the issuer with the trailing slash
      cut, encoded from `oauthex.ProtectedResourceMetadata` and `oauthex.AuthServerMeta`. Verified with
      `httptest`: each body decodes into the SDK's type and equals the delta's values field by field; both
      protected-resource paths answer the same bytes; two requests answer identical bytes; the content type is
      `application/json`; no credential is needed; an issuer given with a trailing slash yields none.
- [x] 3.2 `POST /oauth/register` over `Service.RegisterOAuthClient`: the body's limits, the redirect URI
      rules, the name's cleaning, the 10 000 cap, the per-address limit, and the answer with no
      `client_secret`. Verified with `httptest` by a table: one `https` URI is 201 with a `client_id`,
      `token_endpoint_auth_method` `none` and no `client_secret` key; `http://127.0.0.1:7777/cb`,
      `http://[::1]:7777/cb`, `http://localhost/cb` and an `https` URI of exactly 512 characters are accepted;
      `http://example.com/cb`, `http://localhost.evil.example/cb`, `http://127.0.0.1.evil.example/cb`,
      `http://localhost@evil.example/cb`, `https://user@example.com/cb`, `http://LOCALHOST.evil.example/cb`,
      `https:///cb`, a relative URI, one with a fragment, one of 513 characters, none at all, eleven of them
      and a 17 KiB body are `invalid_redirect_uri` or `invalid_client_metadata`, and each leaves no row; a name
      of 200 characters with a newline is stored as 64 clean ones; the eleventh request from one address is
      429; at the cap the answer is 503.

## 4. The challenge at `/mcp`

- [x] 4.1 `mcpserver.Options` gains `ResourceMetadataURL`; `writeUnauthorized` adds `WWW-Authenticate: Bearer
      resource_metadata="<url>"` when it is set, and the 402 never carries it. Verified in
      `internal/hub/mcp/http_test.go`: with the option, no credential and a wrong one both answer 401 with the
      header and the body `{"error": "unauthorized"}`; without it there is no header; a lapsed organization's
      402 has none; and in `internal/hub/api` a 401 under `/api/` and under `/api/agent/` has none.
- [x] 4.2 `internal/cli/hub.go`: with a public URL the hub mounts `oauth.Handler` behind the API allowlist and
      passes the metadata URL to `/mcp`; without one it mounts nothing. Verified through the hub's handler in
      `internal/cli` or `internal/e2e`: without `--public-url` each of the five paths and `/oauth/authorize`
      answers 404 and a static token still lists tools at `/mcp`; with it the documents answer; an address
      outside `--api-allow` gets the API's 403 for `/oauth/token`.

## 5. Consent and the token endpoint (after `project-access` has merged)

- [x] 5.1 `Service.AuthorizeOAuth(ctx, viewer, request)` in `internal/hub/oauth.go`: the request checks of
      the delta, the organization chosen among the viewer's memberships, `act` dropped for a viewer role, the
      code row, and the `action` event `granted <scopes> to <client>`. Verified in `internal/hub` on
      `storetest.Open(t)` by a table: an unknown client and an unregistered redirect URI are errors that carry
      no redirect; a wrong `response_type`, challenge method or `resource` is refused; a viewer asking
      `read act` gets a code for `read` and a flag saying `act` was dropped; an organization the viewer is not
      a member of is refused; the event names the viewer's email; only the code's SHA-256 is in the table.
- [x] 5.2 `Service.ExchangeOAuthCode` and `Service.RefreshOAuthToken`, with the PKCE check in constant time,
      the token's name, and the event for a replaced refresh token. Verified in `internal/hub` by a table:
      RFC 7636's Appendix B verifier and challenge pass; a wrong verifier, client, redirect URI or resource is
      one indistinguishable error and the code still works with the right ones inside its 60 seconds; a code
      used twice fails the second time; the token's name is `oauth:<client>:<email>:<id prefix>`, and two
      clients registered under one name by one member both hold live grants; a replaced refresh secret writes
      the event and revokes.
- [x] 5.3 `Service.AuthenticateToken` for a token with a `user_id`: `Reach` from the member's role and grants,
      `act` dropped for a viewer. Verified in `internal/hub` by a table: an owner's grant reaches everything;
      an operator's with one project grant lists that project, and `[]` after the grant is revoked, with no
      new token; a member demoted to viewer keeps `read` and is refused an act tool; a removed member's token
      is unauthorized; a static token makes one statement, as before (the SQL-count test). And the bound on
      managing access, with real consented tokens and `act` held: an operator's with one grant is refused
      `GrantProjectAccess` for its own member on a second project, `RevokeProjectAccess`, `ProjectMembers`,
      `AddProject` and `SetVariable` at the organization scope, each `ErrForbidden` with nothing written; an
      admin's does all five. The same first case once over `/mcp`: `grant_project_access` and
      `create_project` answer the tool error for 403.
- [x] 5.4 `POST /oauth/token` in `internal/hub/oauth`, form-encoded, over 5.2. Verified with `httptest`: the
      code grant answers `access_token`, `token_type` `Bearer`, `expires_in` 3600, `refresh_token` and
      `scope`, with `Cache-Control: no-store`; the access secret authenticates at `/mcp` and lists the same
      146 tools a static token lists; the refresh grant answers a new pair; every refusal is 400 with
      `{"error": "invalid_grant"}` or `unsupported_grant_type` and nothing else in the body; a JSON body is
      refused.

## 6. The consent page

- [x] 6.1 `internal/hub/web/oauth.go` and `templates/consent.html`: `GET /oauth/authorize` redirects a visitor
      with no session to `/login?next=…` with the whole query, or answers 400 `request too long` with no
      `Location` when the path and query pass the `next` limit of `project-access` 8.2, with a session or
      without; it shows the redirect URI's host and port in the heading (`an application on this computer
      (port N)` for loopback), the client's name as `It calls itself "…"`, the organization (a chooser for
      several), the scopes and the sentence about projects, with `X-Frame-Options: DENY`;
      `POST /oauth/authorize` approves or refuses. Verified in `internal/hub/web` with `httptest`: the
      redirect and the return through `next`, a pending second step included; an unknown client and an
      unregistered redirect URI render a refusal with status 400 and no `Location`; approving redirects to the
      registered URI with `code` and the `state` unchanged; refusing with `error=access_denied` and the
      `state`; a viewer's page says `act` is not theirs to give; a POST that changes `redirect_uri` from the
      form is refused; the platform operator with no membership is told there is no organization. Also: a
      client registered as `GitHub` at `https://evil.example/cb` renders `evil.example` inside the `<h1>` and
      `GitHub` outside it; `http://127.0.0.1:7777/cb` renders the loopback sentence with `7777`; a request
      with a registered 512-character redirect URI and a 512-character `state` goes to `/login`, through the
      password and the second step, and returns to the consent page with every parameter byte for byte; a
      request whose path and query together, `/oauth/authorize?` included, are 2801 bytes gets the 400 both
      with no session cookie and with a live one; one of exactly 2800 bytes so counted does not, and with no
      session it reaches `/login`, is kept there and comes back whole. Both lengths are built by padding
      `state`, and the test measures the string it sends.

## 7. The tokens page

- [x] 7.1 `Service.Tokens(viewer)` and `Service.RevokeToken(viewer, id)` with the delta's visibility rule and
      the `action` event `token <name> revoked`. Verified in `internal/hub`: an owner and an admin list every
      token, an operator only their own grants; an operator revoking a static token or another member's grant
      gets `ErrNotFound`; a token of another organization is `ErrNotFound`; a token principal is refused; the
      event names the viewer.
- [x] 7.2 `internal/hub/web/tokens.go` and `templates/tokens.html`: `GET /settings/tokens` and `POST
      /settings/tokens/{id}/revoke`, linked from the nav. Verified in `internal/hub/web`: the columns of the
      delta, a grant's client and consenting person, no secret anywhere in the page, the Revoke button absent
      on a revoked row; after a revoke the access secret answers 401 at `/mcp` and the refresh secret
      `invalid_grant`.
- [x] 7.3 `machinator token list` shows a grant's client and person. Verified through `Run` in
      `internal/cli`.
- [x] 7.4 Drive it in a browser, on a scratch database, with the hub's `--public-url` set to its own address
      and a real MCP client that speaks the flow (the SDK's client in a small test program, or an assistant's
      command-line client): the client is pointed at `/mcp` with no token, opens the consent page, the page
      asks for a sign-in first and comes back, shows the client and the scopes, and approving returns the
      client to a working session that lists tools; `/settings/tokens` shows the grant with the client and the
      person, and Revoke stops the client; a viewer's consent page offers `read` alone; an operator with one
      project grant gets a client that lists one project; the events page shows the consent and the revoke
      with their actors; a hub started without `--public-url` answers 404 at `/oauth/authorize`. Verified by
      reporting what was seen, not by the suites.
      Driven on 2026-12-14: consent, 146 tools, the tokens page, revoke taking 200 to 401, a viewer
      read-only, an operator seeing one project, and 404 without a public URL.

## 8. The whole system

- [x] 8.1 `internal/e2e/e2e_test.go`: against the suite's hub with a public URL, the SDK's
      `auth.AuthorizationCodeHandler` discovers the server from the 401, registers, is sent to
      `/oauth/authorize`, where the test signs in and approves over HTTP, exchanges the code and calls
      `list_hosts`; the test then forces a refresh and calls again, revokes on `/settings/tokens` and sees the
      401. Verified by `internal/e2e` passing inside `make check`, never beside another `go test`.

## 9. Record

- [x] 9.1 `README.md` gains the second way to connect a client beside the static token's `claude mcp add`
      line, and says `MACHINATOR_HUB_PUBLIC_URL` switches it on. Verified by reading the rendered section.
- [x] 9.2 The rollback note of the design's failure modes, in `README.md`'s install section beside
      `project-access`'s (its task 11.2): a release older than this one treats a consented token as an
      organization-wide static one, so every token `machinator token list` shows with a client is revoked
      with `machinator token revoke ID` before an older release is installed. Verified by `grep -n 'token
      revoke' README.md` hitting that section, and by running the two commands against the scratch hub of
      7.4 with one live grant, after which the grant's access secret answers 401.
      Driven on 2026-12-14: `token list` shows client and person; `token revoke` took a grant from 200 to
      401. Run with two live grants revoked in turn, not one.

## 10. Archive

- [x] 10.1 At archive, by hand, in the commit that ships the change: the `organizations` spec's "A named set
      of tables carry no organization column" names `oauth_clients` with its reason, and its "`Store.Across()`
      is the one deliberate, named exception" names the code and refresh lookups and the two retention
      deletes; the `store` spec's migration list gains `034_mcp_oauth.sql` and its `tokens` table the five
      columns; the `configuration` spec's `MACHINATOR_HUB_PUBLIC_URL` row says it also switches the
      authorization server on; the `dashboard` spec's "Account and platform pages" names `/settings/tokens`
      and `/oauth/authorize`, and its "tenant writes arrived in a fixed order" names revoking a token; the
      `cli` spec's `token list` names the two columns; the `hub` spec's retention requirement names the two
      deletes. Verified by `grep -c` in each main spec for each new name, with the backticks, none at zero,
      and by `openspec validate --all --strict --no-interactive`.
      The same commit writes into the `mcp-oauth` spec, verbatim, what the delta leaves to the design:
      `POST /settings/tokens/{id}/revoke`, the registration limits (16 KiB, 10 redirect URIs, 10 000 clients,
      the 503), the `<family>.<secret>` form of a refresh secret, the consent page's two sentences (`<host>
      is asking for access to <organization>` and `It calls itself "<name>"`) and the three `action`
      messages.
      Done in the archive commit, by hand, as listed; the `mcp-oauth` spec gained the registration limits, the
      `<family>.<secret>` form, the consent page's two sentences, the revoke route and the three `action` messages.
- [x] 10.2 After archiving, read the merged `api` requirement "One credential per door, both ways, and every
      refusal is the same 401" and the merged `mcp` requirement "Client configuration uses the same bearer
      token as the API" once against this change's MODIFIED blocks and against the main spec as it stood,
      for detail another line of the batch added in between. Verified by the diff of each.
      Done before and after archiving: both MODIFIED blocks differ from the main spec as it stood by added
      text alone, so nothing another line of the batch added was lost; the merged blocks were read once.

## 11. Ritual

- [x] 11.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added: the count
      stays 146, the number `project-access` left, in `TestListTools`, `http_test.go`, `internal/e2e`,
      `README.md` and the `mcp` spec's heading, `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agrees,
      and the parity test passes with no row added to `mirrored` or `exceptions`. `go.mod` and `go.sum` are
      unchanged (`git diff --stat master -- go.mod go.sum` prints nothing). The line itself is merged on its
      quick part (`make quick`) and the tests of the packages it changed; the full gate runs once on
      `batch/people`.
      Done: `make check` exit 0 at 18c0f6b on 2026-12-14, recorded on PR #185.
