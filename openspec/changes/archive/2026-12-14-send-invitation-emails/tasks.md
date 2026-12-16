## Line and order

Line `feat/send-invitation-emails`, branched from `batch/people`, with a draft pull request into it. It is the
second of the batch's four lines to merge (`project-access/design.md`, "Batch"). Sections 1 to 3 need nothing
from `project-access` and start at once; section 4 onward is built after `feat/project-access` has merged into
`batch/people` and the batch branch has been merged into this line. No migration, and no change to `go.mod`.

Rules the build must keep (CLAUDE.md and `.claude/rules/`): `Service` is the only door to the store; a secret
is stored as its SHA-256 and never logged, and the link is a secret; every action writes an `action` event
naming the actor; everything takes its config and its clock as parameters; tests are table-driven with `t.Run`,
fakes only at process boundaries, a database from `storetest.Open(t)`; lines are at most 120 characters and
comments sparing. Never two `go test` runs in one tree. `design.md` holds the decisions these tasks lean on.

## 1. The mailer

- [x] 1.1 `internal/hub/alert/sender.go`: `Mailer`, `NewMailer(smtpURL)` and `Mailer.Send(ctx, to, subject,
      body)`, holding the dialogue `emailSender.Send` has today; `emailSender` becomes a `Mailer` and a thin
      `Send` over it, and `alert.New` builds one `Mailer` for it. Verified by every existing case of
      `internal/hub/alert/sender_test.go` passing unchanged, and by new cases against the package's fake SMTP
      server: the envelope sender and recipient, the `From`, `To` and `Subject` headers and the body as the
      server received them, for `smtp://` with STARTTLS and for `smtps://`; the refusal when a server with a
      user configured offers no STARTTLS, and no AUTH.
- [x] 1.2 `Mailer.Send` refuses a `to` or a `subject` holding a CR or an LF before it dials. Verified by table
      cases asserting the error and that the fake server saw no connection, and by a case that an email
      channel whose `to` holds a line break now fails its delivery with that error.

## 2. The message

- [x] 2.1 `internal/hub/invitations_email.go`: `invitationEmail(organization, role, link, expires)` returning
      the subject `Invitation to <organization> on machinator` and the plain-text body of the design.
      Verified by a table test of exact subject and body for an owner and a viewer invitation, an
      organization name with a space and an apostrophe, and an expiry printed in UTC; the link is on a line
      of its own and appears once.
- [x] 2.2 `hub.Config.Mailer`, an interface of `Send(ctx, to, subject, body string) error` declared in
      `internal/hub`, stored on `Service`; nil means none. Verified by `internal/hub` compiling without an
      import of `internal/hub/alert` (the module-dependency test, or `go list -deps` in the task's report)
      and by 4.1's tests passing a fake.
- [x] 2.3 `hub.mailName(organization)`, used by 2.1 for the subject and the body. Verified by a table of exact
      outputs: `Acme & Sons` and `O'Neil-2` unchanged; `Locked: visit evil.example/now` becomes
      `Locked visit evil example now`; `https://evil.example` holds no `:`, `/` or `.`; a name with CR, LF and
      a tab holds none and the message built from it passes `Mailer.Send`'s refusal of 1.2; a name in Cyrillic,
      one in Devanagari with vowel signs and one in Thai with tone marks are unchanged; 200 characters become
      40; a name of punctuation alone becomes `an organization`. And for every case, `invitationEmail`'s body
      holds exactly one `://`, the link's.

## 3. Configuration

- [x] 3.1 `internal/cli/hub.go`: the `--smtp-url` help text names invitation email and says an invitation is
      created but not sent without it; the hub passes its `*alert.Mailer` in `hub.Config`. Verified through
      `Run` in `internal/cli`: `machinator hub --help` carries the sentence, and a hub started with a bad
      `--smtp-url` still refuses to start with the message `alert.New` gives today.

## 4. Sending (after `project-access` has merged)

- [x] 4.1 `Service.CreateInvitation` sends after the row is written: the link from `hub.InvitationLink`, the
      message from 2.1, a ten-second context, the result carrying `Sent` and a reason, the failure logged at
      warn with the address and the error and never the link, and the `action` event's suffix. Verified in
      `internal/hub` on `storetest.Open(t)` by a table: a recording mailer receives one message to the invited
      address whose body holds `<public URL>/invite/<secret>`, and the SHA-256 of that secret is the row's
      `token_hash`; a failing mailer leaves the row, returns the link and `delivery failed`; a mailer that
      blocks returns inside a shortened deadline with the same; no mailer and no public URL each send
      nothing and give their reason; the event's message for all four; a log capture holding the address and
      not the secret. The test of the recording mailer fails without the call.
- [x] 4.2 The joining test in `internal/e2e/e2e_test.go`: a hub with a fake SMTP server and a public URL
      creates an invitation, the server receives the message, the link in its body is fetched over HTTP and
      accepted, and the new member holds the invited role. Verified by `internal/e2e` passing inside
      `make check`, never beside another `go test`.
- [x] 4.3 The daily cap: `hub.Config.InvitationEmailsPerDay`, `OrgStore.CountInvitationEmailsSince(since)`
      over the organization's `action` events, and the fourth reason. `internal/cli/hub.go` sets 50;
      `machinator user invite` leaves it zero. Verified in `internal/hub` on `storetest.Open(t)` with an
      injected clock and a cap of 3: three invitations are sent; the fourth is created, returns its link,
      reaches no mailer and gives `daily limit reached` in the answer and the event; inviting, revoking and
      inviting again three times reaches the cap all the same (the count is not the rows); a failed delivery
      does not count; another organization is not affected; 24 hours and a second later the next one is
      sent; a cap of zero sends ten, and those ten count against a `Service` with a cap. The store method has its own
      case for the two ends of the message it
      matches, which fails if `project-access`'s `invited ` or this change's `; email sent` is reworded.

## 5. Doors

- [x] 5.1 `internal/hub/web/members.go` and `templates/members.html`: after the invitation form the page
      says `sent to <email>` or `not sent: <reason>` above the link. Verified in `internal/hub/web` with a
      recording and a failing mailer in the fixture's `Service`: both sentences, the link present in both,
      `Cache-Control: no-store` kept. A third case with the cap reached: `not sent: daily limit reached`,
      the link present.
- [x] 5.2 `machinator user invite` gains `--smtp-url` and `--public-url` (`MACHINATOR_SMTP_URL`,
      `MACHINATOR_HUB_PUBLIC_URL`) and prints the same sentence before the link. Verified through `Run` in
      `internal/cli` against a fake SMTP server: the message is received and the output says `sent to`; with
      neither flag the output is the link and `not sent: no SMTP server configured`; a bad `--smtp-url` is a
      usage error naming it.
- [x] 5.3 Drive it in a browser, on a scratch database, with the hub's `--smtp-url` pointed at a local
      catch-all SMTP server and `--public-url` at the hub's own address: an owner invites an address, the
      page says `sent to`, the caught message shows the subject, the organization, the role and the link, and
      the link opens the accept page; with the SMTP server stopped the page says `not sent: delivery failed`
      within ten seconds and still shows the link; with no `--smtp-url` it says so; the events page shows the
      three `action` events with their suffixes; an operator gets 403 for the page. Verified by reporting what
      was seen, not by the suites.
      Driven on 2026-12-14. The ten-second bound was seen only on a refused connection, not on a server that
      hangs.

## 6. Record

- [x] 6.1 `README.md` and `deploy/` where `MACHINATOR_SMTP_URL` is described say it also carries invitation
      email. Verified by `grep -rn MACHINATOR_SMTP_URL README.md deploy` and reading each hit.

## 7. Archive

- [x] 7.1 Before archiving, compare the configuration delta's table with the main spec's row by row: every
      row but `MACHINATOR_SMTP_URL` must be identical to the main spec as it then stands, rows other changes
      added since included, and the delta is re-based if not. Verified by a `diff` of the two requirement
      blocks showing that one row and the one added scenario.
      Done before archiving: the `diff` of the two requirement blocks showed the `MACHINATOR_SMTP_URL` row and the
      one added scenario, and nothing else; no re-basing was needed.
- [x] 7.2 After archiving, read the merged `organizations` requirement "An invitation is a hashed token a
      person can accept once" against this change's MODIFIED block and against `project-access`'s added
      requirements: it names `/invite/{token}` and the members page as built, not as "part of the change".
      At archive, by hand: the `cli` spec's `user invite` gains the two flags, and the `dashboard` spec's
      members page the sentences `sent to <email>` and `not sent: <reason>` with the three reasons. Verified
      by the diff and by
      `openspec validate --all --strict --no-interactive`.
      Done: the merged requirement names `/invite/{token}`, the members page and `machinator user invite`, and
      "Nothing here sends it" in the creating requirement is replaced. The members page carries the two
      sentences with the four reasons the code has (`no SMTP server configured`, `no public URL configured`,
      `daily limit reached`, `delivery failed`; the task said three); the `cli` spec's `user invite` has the flags.

## 8. Ritual

- [x] 8.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added: the count
      stays 146, the number `project-access` left, and `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go`
      agrees. The line itself is merged on its quick part (`make quick`) and the tests of the packages it
      changed; the full gate runs once on `batch/people`.
      Done: `make check` exit 0 at 18c0f6b on 2026-12-14, recorded on PR #185.
