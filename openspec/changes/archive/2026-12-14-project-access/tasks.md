## Line and order

Line `feat/project-access`, branched from `batch/people`, with a draft pull request into it. It is the first of
the batch's four lines to merge (`design.md`, "Batch"). Migration `033_project_access.sql`; no change to
`go.mod`.

Rules the build must keep (CLAUDE.md and `.claude/rules/`): `Service` is the only door to the store and handlers
and tools are parse, call, encode; an action needs `act` and writes an `action` event naming the actor; a
secret is stored as its SHA-256 and shown once; another organization's or another project's resource is a 404
and a refused write on a visible one is a 403; SQL lives in `internal/hub/store`; an empty list is `[]`; tests
are table-driven with `t.Run` and a database comes from `storetest.Open(t)`; lines are at most 120 characters
and comments sparing. Never two `go test` runs in one tree. `design.md` holds the decisions these tasks lean
on.

## 0. Before building

- [x] 0.1 The owner answers open decision 9 of `proposal.md` (a member below `admin` loses the host terminal,
      and the terminal and logs of every container outside the projects they are granted). Until then task
      3.7, the 3.7 entries of 5.2, the terminal and tail clauses of 9.3 and 9.4 and the `web-terminal`,
      `api`, `mcp`, `ai-operations` and `dashboard` ("A tail is a page") edits of 12.1 are not built;
      everything else is, task 3.8 included, which does not wait on the answer. Verified by the decision's
      line in `proposal.md` carrying the owner's words and date, and, if the answer is no, by this change's
      design, delta and tasks being revised before 3.7 is started.

## 1. Model

- [x] 1.1 `internal/model`: `ProjectMember` (`project_id`, `project`, `user_id`, `email`, `role`,
      `created_at`); `Token` gains `ProjectID` as `json:"project_id"`; `Reach` (everything, or project id to
      role) with `Reaches(projectID)` and `RoleIn(projectID)`, its zero value reaching nothing and `ReachAll()`
      reaching everything; `Principal` gains `Reach`, not encoded; a `GrantRole` check that accepts `admin`,
      `operator`, `viewer`. Verified by table tests in
      `internal/model`: `RoleIn` for the eight pairs of organization role and grant role answers the weaker,
      `Reaches` for everything, one project and none, a `Token` with no project marshals `"project_id": ""`,
      and `owner` is not a grant role.

## 2. Store

- [x] 2.1 `internal/hub/store/migrations/033_project_access.sql`: `project_members` with its keys, index,
      check, three cascading foreign keys, forced row-level security and 002's policy; `tokens.project_id`;
      `application_tasks.last_output` (3.8); the one statement that empties `output` in stored
      `runbook_runs.results` whose step kind is `run_application_task`, `deploy_application` or
      `rollback_application`. For that statement the migration test seeds a run with five results (one of each
      application kind and a `restart_unit` and a `run_cleanup`, each with an output) before 033 and asserts
      after it that the three are empty, the two host-level ones are unchanged, every step, `ok` and
      `finished_at` is unchanged, and that applying 033's text a second time changes nothing. That test does
      not run as the fixture's superuser, which row-level security does not bind: it creates a role with
      `LOGIN`, without `SUPERUSER` and without `BYPASSRLS` (the way `probeRole` in `schema_test.go` creates
      one, name from random hex, dropped at cleanup), makes it the owner of a fresh database, and connects as
      it, so the role owns the tables as production's does and `CheckRoleSecurity` passes on the connection.
      Migrations 001 to 032 are applied as that role, two organizations each get a run seeded (under
      `app.across`), and 033 is applied through `applyMigration`. Asserted besides the above: both
      organizations' runs are emptied; the statement with the `set_config` line taken out changes no row under
      the same role (the control that shows the test would have caught F30); and
      `current_setting('app.across', true)` is not `on` on the same connection after the migration's
      transaction. Verified on `storetest.Open(t)`: the check refuses `owner`; deleting a membership removes
      that member's grants and deleting a project removes its grants and the tokens restricted to it; the
      schema test passes `project_members` with no entry in `aboveTenancy`, and fails when the policy is
      dropped (shown once, by hand); the migration tests; `make check`'s previous-release-on-new-schema gate.
- [x] 2.2 `internal/hub/store/projectmembers.go` on `OrgStore`: `SetGrant` (an upsert that reports created or
      replaced), `DeleteGrant`, `Grants(projectID)` joined to the user's email and the project's name,
      `GrantsForMember(userID)`. Verified by table tests: create then replace, delete of a missing grant is
      `ErrNotFound`, a user who is not a member of the organization is `ErrNotFound`, another organization's
      handle reads nothing, an empty list is non-nil.
- [x] 2.3 `tokens.go`: `CreateToken` takes an optional project id, `tokenColumns` and `scanToken` carry it.
      Verified by rows in `tokens_test.go`: a restricted token round-trips through `TokenBySecret`, a project
      of another organization is refused, an unrestricted one carries `""`.
- [x] 2.4 `users.go`: `InvitationBySecret`, `Invitations(orgID)` (outstanding and unexpired, by email),
      `DeleteInvitation(orgID, id)`, `CreateInvitation` deleting an earlier outstanding one for the same
      organization and email in its transaction, and `AcceptInvitationAsNewUser` and `AcceptInvitationAsUser`
      replacing `AcceptInvitation`. Verified in `users_test.go` on `storetest.Open(t)`: the `testing` spec's
      two scenarios (accepted twice, accepted after expiry) for both methods; a new user, membership and stamp
      appear together and none appears when the insert of the membership is made to fail; an email that already
      has a user refuses the new-user method; a user with another email refuses the other; an existing member
      keeps their role; two goroutines on one secret, exactly one wins; a second invitation ends the first.
- [x] 2.5 The store reads the narrowing needs: a project id returned with an application, a deployment, a
      domain, a database, a backup, a task and a variable, without a query per row. Verified by the SQL-count
      test (`internal/hub/sqlcount_test.go`) holding the projects page's query count where it is today.

## 3. Service: reach

- [x] 3.1 `Service.AuthenticateToken` and `Service.Viewer` fill `Reach` as the design says. Verified in
      `internal/hub` on `storetest.Open(t)` by a table: owner and admin reach everything with no grant read;
      an operator with a `viewer` grant holds `viewer` there; a viewer with an `admin` grant holds `viewer`;
      an operator with no grant reaches nothing; a restricted token reaches its project; and `Viewer` makes
      exactly one grant read for a member below admin. The four internal principals of the design's table
      (`deploys.go` twice, `gitsources.go`, `runbooks.go`) and the management commands' `Service` set
      `ReachAll()`, and the tests' own principals go through one helper. Verified also by the existing webhook
      deploy, git push and runbook run tests passing, and by a test that a principal with a zero `Reach` lists
      no project and resolves none.
- [x] 3.2 `reaches` in every resolving read and every listing named in the design, the embedded lists
      included (`ApplicationsOnHost`, `FleetOverview`, `ListApplications`, `Variables`, `Tags`, the subscriber
      feed, the MCP resources). Verified by a table in `internal/hub` of principals against each read: found,
      `store.ErrNotFound` or a filtered list; a member with a grant on one of three projects lists one; a
      member with none lists `[]` and still reads hosts and events.
- [x] 3.3 `mayOperate` in every project-scoped write. Verified by the same table over the writes: an operator
      with a `viewer` grant gets `ErrForbidden` and nothing is written or queued; with an `operator` grant the
      write happens; with no grant it is `ErrNotFound`; a token whose reach is everything is unchanged.
- [x] 3.4 Runbooks: a run whose step names an application the requester does not reach is refused before it
      is queued, and an approver who does not reach it is refused the approval; the run itself then acts with
      `ReachAll()`. Verified by two cases in `internal/hub/runbooks_test.go`, or, if no step kind names a
      project-scoped resource, by a sentence in this task saying which kinds were read.
- [x] 3.5 Organization-scope variables: `SetVariable` and `ImportVariables` at the organization scope and
      `DeleteVariable` of an organization-scope variable need a reach of everything; `DeleteVariable` reads
      the scope by the id first. Verified in `internal/hub/variables_test.go` by a table of principals (an
      owner, an operator with one grant, a restricted token with `act`, an unrestricted token) against the
      three writes: the two narrowed ones get `ErrForbidden` and the variable is unchanged, the other two
      write; the narrowed ones still list the organization's variables with secrets redacted; a
      project-scope write by the operator on its granted project is unchanged.
- [x] 3.6 `requireEveryProject(p)` in the other shared deploy inputs: the git source writes, `CreateRegistry`,
      `DeleteRegistry`, `AddStorageTarget`, `DeleteStorageTarget`; and `SetTag` and its delete sorted by kind
      (`host` by role, the three project kinds by `reaches` and `mayOperate`). Verified in `internal/hub` by
      one table of the design's ten rows against four principals (an owner, an operator with one grant, a
      restricted token with `act`, an unrestricted token): for the four refused rows the two narrowed
      principals get `ErrForbidden`, nothing is written, no `action` event is recorded, and both still list
      the resource; for the six rows that keep the role each of the four principals is accepted, with one
      representative write per row (a unit restart, a proxy switch, a server delete against the fake
      provider, a channel add, a runbook add, a host tag). A `viewer` with a grant is refused all ten by
      role, as before. The table fails if a refused row loses its check, shown once by removing one.
      Decision 7 changes the restricted token's column: `refuseRestrictedToken(p)` opens every
      organization-scoped write, so that token is refused all ten rows, the six that keep the role included,
      with `forbidden: token is restricted to a project`; the operator with one grant is still accepted on
      those six. Rows added for it, each asserting the message, that nothing was done and that no command
      reached the fake agent: a unit restart, a container stop, a stack restart, an engine delete, an agent
      update, a cleanup run, a proxy switch, a wildcard set, a tunnel attach, a tunnel credential add, a
      cloud server provision and delete, a check add, an alert rule add, a channel add and test, a route
      add, a snooze, a status page add, a runbook add and a runbook run whose steps name only the token's
      own project, a host tag. And what it keeps: it lists hosts, containers, events, registries and git
      sources, and deploys, sets a variable on and tags an application of its own project.
- [x] 3.7 `containerReach(ctx, p, host, container)` in `OpenTerminal`, `ContainerLogs` (which gains the
      principal; its API handler, its tool and `incidentLogs` pass it) and `TailContainerLogs`; a stream
      and a terminal session record a project or "every project" where they are opened, the deploy build
      log its deployment's project, the helper resolving the owner for every opener, an everything-reach
      one included; `WatchStream`, `SendTerminalInput` and `CloseTerminal` check the record, a terminal's
      three with `mayOperate` as well as `reaches`; `WatchStream` and `SendTerminalInput` answer
      `store.ErrNotFound` and `CloseTerminal` answers nil and ends nothing, as it does for an ended id and,
      from now on, for another organization's; `terminalOpenerOf` keeps its two refusals and the reach
      check follows them. Verified in `internal/hub` on `storetest.Open(t)` with a fake agent, a host
      whose snapshot holds four containers (application A of project one, application B of project two, a
      managed database of project two, and one with no compose label), by a table of each door against six
      principals (an owner; an operator granted `operator` on project one; an operator granted `viewer` on
      project one; a token consented by the first operator; a token restricted to project one; an
      unrestricted token):
      - terminal in A's container: the owner and the first operator open it; the `viewer` grant gets
        `ErrForbidden`; every token gets `ErrTerminalIsAPersons`;
      - terminal in B's container, in the database's and in the unlabelled one, and the host terminal: the
        owner alone; both operators get `ErrForbidden`;
      - logs and tail of A's container: all six read them;
      - logs and tail of B's, of the database's and of the unlabelled container: the owner and the
        unrestricted token alone; the other four get `ErrForbidden` with
        `forbidden: this needs access to the container's project`, or the every-project message for the
        unlabelled one;
      - `WatchStream` by id, each for the first operator, the consented token and the restricted token: a
        tail the owner opened on B's container, one on the unlabelled container, the stream of a terminal
        the owner opened on the host and of one in B's container, and the build log of a deployment of B
        are each `store.ErrNotFound`; a tail on A's container and a unit tail are watched; the owner watches
        all of them. The same rows once through `GET /api/streams/{id}` in `internal/hub/api` and once
        through `GET /ui/stream?stream=` in `internal/hub/web`, each a 404 with no chunk written;
      - `SendTerminalInput` and `CloseTerminal` by the first operator on the id of the owner's host terminal
        and of the owner's terminal in B's container: the input is `store.ErrNotFound`; the close returns
        nil, exactly what it returns for an id that never existed and for one already ended (asserted side
        by side), and for a live terminal of another organization; nothing reaches the fake agent's input,
        the session is still open and no `terminal closed` event is written; on a terminal in A's container
        that the owner opened, both succeed;
      - the operator with the `viewer` grant on project one, on the owner's terminal in A's container:
        `WatchStream` of its stream and `SendTerminalInput` are `store.ErrNotFound`, `CloseTerminal` returns
        nil and the session stays open; the same principal watches a tail of A's container, which is a
        read;
      - the record: the owner opens a tail and a terminal on B's container and a tail on the unlabelled one,
        and the session and both streams hold project two, project two and "every project", read from the
        registry in the test and not inferred from a later refusal;
      - `IncidentSummary` of the host with A's and B's containers and the unlabelled one stopped: the owner
        gets three container log entries; the first operator, the consented token and the restricted token
        get A's alone, all three containers in `containers_down`, `logs_available` true, no error, and the
        fake agent was asked for A's logs only; with the cap on log subjects set to one, a refused container
        ahead of A does not use it up;
      - a container name that is not in the snapshot is refused to all but the owner and the unrestricted
        token.
      Every refused row also asserts that no command reached the fake agent and no `terminal opened` event
      was written. Unit logs and the container listing answer all six as before, one row each. A runbook
      step of a kind that reads a container's logs, if 3.4's reading finds one, asks the same helper for the
      requester and the approver. The table fails without the helper, shown once for the terminal and once
      for the logs by removing the call.

- [x] 3.8 Output off the organization's records. `finishTask` writes `task <name> of <application> on <host>
      succeeded` or `failed` and stores the trimmed output with `FinishApplicationTask`, which gains the
      argument; `model.ApplicationTask` gains `LastOutput` as `json:"last_output"`. A runbook step of kind
      `run_application_task`, `deploy_application` or `rollback_application` records the design's outcome
      line and no output. `finishRestore`'s event says `failed` and the agent's error is appended to the
      backup's log. Verified in `internal/hub` on `storetest.Open(t)` with a fake agent whose task prints a
      sentinel line, whose deploy fails with the sentinel as its log's last line and whose restore fails with
      the sentinel as its error: after a scheduled run, a manual run, a runbook run of the three step kinds
      and the failed restore, the sentinel is in no row of `events`, in no `runbook_runs` result, in no
      message a recording notifier received and in no update published on the organization's feed; it is in
      the task's `last_output`, the deployment's log and the backup's log, each read by a principal that
      reaches the project and `store.ErrNotFound` to one that does not; the manual run's own answer still
      carries it. Each of the three writers fails the test when its old line is put back, shown once each.
      `Service.ListAllApplicationTasks` is narrowed by `reaches`: an operator with a grant on project one,
      a token they consented to and a token restricted to project one each get project one's tasks alone,
      with `last_output`, and none of project two's; the owner gets both. `trimOutput`, as a table of exact
      outputs: 2000 ASCII bytes are kept whole; 1999 ASCII bytes followed by a three-byte rune are cut to
      1999 bytes and valid UTF-8, with the truncation mark; a NUL in the middle is dropped; invalid UTF-8
      is replaced and stored; and for each, `FinishApplicationTask` succeeds against PostgreSQL and
      `last_status` is the run's.
      The `scheduled-tasks` and `ai-operations` deltas' wording is checked at 12.1.
## 4. Service: grants and invitations

- [x] 4.1 `Service.ProjectMembers`, `GrantProjectAccess`, `RevokeProjectAccess` in
      `internal/hub/projectmembers.go`: a person needs `owner` or `admin` (`ErrForbidden` otherwise), a
      restricted token is refused with `forbidden: token is restricted to a project`, the member is resolved
      by email or id inside the organization, the role is checked, and each write records the design's
      `action` event. All three and `AddProject` first refuse any principal whose `Reach` is not everything:
      a restricted token as above, any other with `forbidden: this needs access to every project`, a person
      below `admin` with `ErrForbidden`. Verified in `internal/hub`: the refusals per principal, among them a
      principal built with a token that names no project and a `Reach` of one project (what `mcp-oauth`
      issues), refused all three and `AddProject` with `act` held, and an `operator` person refused
      `AddProject`; the event's actor, subject and message for a grant, a replaced grant and a
      revoke; a member of another organization is `ErrNotFound`; `owner` as a role is refused.
- [x] 4.2 `Service.CreateInvitation`, `Invitations`, `RevokeInvitation` in `internal/hub/invitations.go`, with
      `hub.InvitationPath` and `hub.InvitationLink(publicURL, secret)`: seven days; one plain address
      (`net/mail`, no CR or LF); not already a member; an admin refused `owner`; a token refused whatever its
      scopes; the `action` events. A variant for the CLI takes the organization and an actor name. Verified in
      `internal/hub` by a table of principals and inputs, and of `InvitationLink` with a public URL, one with
      a trailing slash and none.
- [x] 4.3 `Service.Invitation(secret)` and `Service.AcceptInvitation`: the offer for a live link; for an
      unknown email a user with the password hashed as `/login` compares it, then `afterPassword`; for a known
      email the membership, only for a viewer whose email is the invitation's; a deactivated user is
      `ErrNotFound`; the `action` event naming the person. Verified in `internal/hub`: a new person gets a
      session; with `requireTwoFactor` a pending sign-in with `Enrol` true and no `sessions` row; an eleven
      character password is refused and nothing is written; a viewer with another email gets no membership;
      an expired, used, revoked and invented secret are one `ErrNotFound`.

## 5. API

- [x] 5.1 `internal/hub/api/table.go` and `projectmembers.go`: the three routes of the delta's table with
      their summaries, parameters, request and response types. Verified with `httptest`: the list answers
      `[]` and narrows by `project`; the grant answers 201 then 200; the delete 204 then 404; 400 for the
      role `owner`; 404 for a project or a user of another organization; 403 `forbidden: act scope required`
      for a read-only token; 403 `forbidden: token is restricted to a project` for a restricted token naming
      a project that does not exist. `TestRouteTableMatchesMux` and `TestOpenAPIDocument` pass with the rows.
- [x] 5.2 The completeness table: for every row of the route table whose pattern names a project-scoped
      resource, a request with a token restricted to another project answers 404, and a listing leaves the
      other project's rows out. Verified in `internal/hub/api`; the test fails when a row of the route table
      is in neither its project-scoped list nor its organization-scoped list, shown once by removing one.
      The table's organization-scoped list carries one more column, "needs every project", set for
      `POST /api/projects`, the three grant routes, the variable writes at the organization scope, and
      `POST` and `DELETE` of `/api/git-sources`, `/api/registries` and `/api/storage-targets`: each answers
      403 to the restricted token and to a token built with a `Reach` of one project. Every other
      organization-scoped write entry has the column unset and a reason in a word (`host`, `alerting`,
      `runbook`, `cloud`), and answers a token built with a `Reach` of one project and no `project_id` as it
      answers an unrestricted one; a write entry with neither the column nor a reason fails the test. Every
      organization-scoped write entry, whatever its column, answers the restricted token 403 with
      `forbidden: token is restricted to a project`.
      Terms, so the test can be written: a write is a row whose `Door` is `doorAct`, and every `doorRead` row is
      a read, the two `POST …/tail` rows included. An entry is a route and a scope: the three variable write
      routes are each two entries (scope `organization`, which needs every project, and the three project
      scopes, which are project-scoped and driven with a variable of each side), and `PUT` and `DELETE
      /api/tags/{kind}/{id}/{tag}` are each two (kind `host`, which keeps the role, and the three project
      kinds). Every other route is one entry. A `doorRead` entry at the organization scope answers the
      restricted token 200, except the container reads of 3.7 (`…/containers/{container}/logs`,
      `…/containers/{container}/tail`, `/api/streams/{id}`, `/api/incidents/summary`), which are a third list
      answered by the container's project: 403 for the first two, 404 for a stream, and for the summary a 200
      whose `logs` carry no line of another project's container. The test drives the whole route table and fails
      for a row with no entry, so a route added later without a decision fails here.

## 6. MCP

- [x] 6.1 `internal/hub/mcp`: `list_project_members` (`project`, optional), `grant_project_access`
      (`project`, `user`, `role`) and `revoke_project_access` (`project`, `user`), the two writes
      `requireAct` first. Verified over the SDK's in-memory transport: the reads equal what the routes answer
      for the same fixture; `forbidden: token lacks act scope` for a read-only token naming a project that
      does not exist; `not found` for a member of another organization; the restricted-token refusal; an
      `action` event naming the token after a grant.
- [x] 6.2 Parity and schemas: three rows join `mirrored` in `parity_test.go`, none joins `exceptions`, and
      `testdata/tool_inputs.json` gains the three tools. Verified by the parity test and the input-schema test
      passing, the parity test shown failing once with one row removed, and a case that a restricted token's
      `list_projects` carries one project and `get_application` on another project's application is `not
      found`.
- [x] 6.3 The tool count goes from 143 to 146 everywhere it is asserted: the `want` list of `TestListTools`,
      `internal/hub/mcp/http_test.go`, `internal/e2e/e2e_test.go` (comment and assertion) and `README.md`
      ("one hundred and forty-three tools"). Verified by those tests passing at 146 and failing at 143 (shown
      once).

## 7. CLI

- [x] 7.1 `internal/cli/accounts.go`: `machinator user invite --email E --role R [--org NAME]`, in `runUser`
      and `printUserUsage`, printing the link once and the expiry. Verified through `Run` in `internal/cli` on
      `storetest`: the printed link's secret accepts through the store; an unknown role and a missing email
      are usage errors; an existing member is refused with a sentence; the `action` event names the operator.
- [x] 7.2 `machinator token create --project NAME` and the project column of `machinator token list`; the
      flag's help says a restricted token reads hosts and events and writes only inside its project.
      Verified through `Run`: the help text, the created token's
      `project_id`, an unknown project refused, the list's column for a restricted and an unrestricted token.

## 8. Dashboard: the accept page and `next`

- [x] 8.1 `internal/hub/web/invite.go` and `templates/invite.html`: `GET` and `POST /invite/{token}` mounted
      from `hub.InvitationPath`, outside `requireViewer`, with `Cache-Control: no-store` and
      `Referrer-Policy: no-referrer`, the POST counted against the login limiter by address. Verified in
      `internal/hub/web` with `httptest`: the offer page names the organization, the email and the role; a
      new person's POST sets the session cookie and redirects to `/`; on a hub that requires a second factor
      it sets `machinator_pending` and redirects to `/login/two-factor/enrol`; a known email with no session
      shows the sign-in link with `next` and a POST creates nothing; a session as that email accepts with the
      button and switches the organization cookie; a session as someone else is told which address it is for;
      the five dead links answer one identical 404 body; the eleventh POST from one address answers 429.
- [x] 8.2 `next` on `/login`: read and checked on `GET /login`, kept in `machinator_next`, honoured by every
      redirect that follows a session being opened (password, second step, enrolment) and then cleared.
      Verified in `internal/hub/web`: `/invite/x` and `/oauth/authorize?a=b` are kept; `https://x`, `//x`,
      `/settings/security` and a value of 2801 bytes are dropped; a value of 2800 bytes is kept,
      base64url-encoded, in a `Set-Cookie` header under 4096 bytes, and comes back byte for byte in the
      redirect; the return survives the two-factor step. The limit is one exported constant in
      `internal/hub/web`, which `mcp-oauth`'s consent page reads.

## 9. Dashboard: the members page

- [x] 9.1 `internal/hub/web/members.go` and `templates/members.html`: `GET /settings/members` lists members
      with their role and their grants, the outstanding invitations, a grant form (project, role) per member
      below admin and an invitation form; the nav links to it for an owner or an admin. Verified in
      `internal/hub/web`: an owner and an admin see the page; an operator and a viewer get the plain 403; a
      member of another organization appears nowhere on it.
- [x] 9.2 The four forms: `POST /settings/members/{user}/projects` (grant), `POST
      /settings/members/{user}/projects/{project}/revoke`, `POST /settings/members/invitations`, `POST
      /settings/members/invitations/{id}/revoke`, each through `Service`. The invitation's answer shows the
      link once with `Cache-Control: no-store`. Verified in `internal/hub/web`: each write's row and its
      `action` event naming the viewer's email; an admin inviting an `owner` gets 403; an operator posting any
      of the four gets 403; a user or an invitation of another organization answers 404.
- [x] 9.3 The projects page and its forms under a narrowed viewer: only reachable projects are drawn, a
      `viewer` grant draws no button, and a posted deploy answers 403. The host page and the container tail
      page under the same viewer: the terminal button and the tail link are drawn only where 3.7 allows, the
      host terminal button for `owner` and `admin` alone, and a posted or fetched one that is not allowed
      answers 403. The task list of an application shows `last_output` (3.8). Verified in
      `internal/hub/web/projects_test.go` with an operator holding a `viewer` grant on one project and an
      `operator` grant on another; `/deployments/{id}` of an unreachable project answers the page's 404.
- [x] 9.4 Drive it in a browser, on a scratch database with a hub as CLAUDE.md describes, two projects and
      four people: an owner invites an operator and sees the link; the link, opened in a private window, sets
      a password and lands on the fleet; the operator's projects page is empty and `/` still shows hosts; the
      owner grants `viewer` on one project and the operator sees it with no deploy button; the grant is raised
      to `operator` and the button deploys; on the host page that operator opens a terminal in the granted
      project's container and types a command, sees no terminal button on the other project's container or
      on the host, and gets 403 for the other container's tail page typed into the address bar, while the
      owner opens all three; a viewer opens `/settings/members` and gets 403; an invitation for
      an existing account asks for a sign-in and returns to the page; a used link shows the 404; the events
      page shows each `action` with its actor. Verified by reporting what was seen on each page, not by the
      suites.
      Driven on 2026-12-14 against a scratch hub; every step behaved as written, except three. The host shell
      could not run on the macOS test agent (no Linux `script -f`), so it was not seen. The existing-account
      case used a member of another organization, since a member of the same one is refused with 400 "already
      a member". The invitation link on the page is plain text, not a link.

## 10. The whole system

- [x] 10.1 `internal/e2e/e2e_test.go`: an invitation is created through `Service`, its link is fetched and
      accepted over HTTP, the new member is granted one project through `grant_project_access` over `/mcp`
      with an `act` token, the event log holds the three `action` events with their actors, and a token
      restricted to another project gets `not found` for the first project's application. Verified by
      `internal/e2e` passing inside `make check`, never beside another `go test`.

## 11. Record

- [x] 11.1 `README.md` names project access, the members page, `user invite` and `token create --project`
      where it names organizations and tokens. Verified by reading the rendered sections.
- [x] 11.2 The rollback note of the design's failure modes, in `README.md`'s install section where re-running
      `deploy/install.sh` is described as the way to change release: a release older than this one ignores
      project restrictions and grants, so `machinator token list` is read and every token with a project is
      revoked with `machinator token revoke ID` first. Verified by `grep -n 'token revoke' README.md` hitting
      that section, and by running the two commands of the note against the scratch hub of 9.4.
- [x] 11.3 The upgrade note for 3.8, in the same section: task output written to the event log before this
      release stays there until the log's retention removes it, and the output of old runbook step results
      is emptied by the migration. Verified by reading the rendered section.

## 12. Archive

- [x] 12.1 At archive, by hand, in the commit that ships the change: the `mcp` spec's tool table gains the
      three rows and its heading reads 146; the `api` spec's route table gains the three rows; the `store`
      spec's migration list gains `033_project_access.sql` and its `tokens` table `project_id`; the `cli` spec
      gains `user invite` and `token create --project`; the `dashboard` spec's "tenant writes arrived in a
      fixed order" names the members page as the ninth, "Account and platform pages" names `/settings/members`
      and `/invite/{token}`, and "have no equivalent anywhere else" gains creating an invitation; the `mcp`
      spec gains the sentence that no tool creates an invitation; the `organizations` spec's "A hub may
      require a second factor" lists `/invite/{token}` among the routes a person with none may reach, and its
      "A role gates only what the dashboard can change" says the role inside a project is the effective one
      and that creating a project, managing access and writing an organization-scope variable need `owner` or
      `admin`; the `variables` spec's write requirement says the same of the organization scope, and the
      specs that own git sources, image registries and storage targets say it of adding and deleting one;
      and the specs that describe the container reads name the container's project and the every-project
      case, each where the read is described: the `api` spec's rows for
      `GET /api/hosts/{host}/containers/{container}/logs`, `POST …/containers/{container}/tail`,
      `GET /api/streams/{id}` and `GET /api/incidents/summary`, and its streaming-pair requirement, which
      says a stream of another organization is a 404 and gains the unreached project; the `mcp` spec's
      rows for `container_logs` and `incident_summary`; the `ai-operations` spec's "incident_summary
      assembles everything known about one host or check", which gains the skipped containers; and the
      `web-terminal` spec's "A terminal is opened from a host's page with a POST" (who may open one) and
      "A terminal's output stream is a person's, and only theirs" (the stream, input and close by id).
      `unit-and-container-lifecycle` has no requirement on logs and is not edited. The `dashboard` spec's
      "A tail is a page" says every container carries a Tail link; it gains "that its viewer may read the
      logs of", and its deployment build log sentence the deployment's project. For task 3.8: the
      `ai-operations` spec's requirement on a run's step results says an application step records its
      outcome and no output, and the `store` spec's `application_tasks` columns gain `last_output`; the
      `scheduled-tasks` requirement arrives by this change's own MODIFIED delta and is read once after the
      archive against the main spec as it stood. Also for 3.8: the `databases` spec's
      event requirement, whose `backup_failed` is to name "the reason it failed", and its scenario, say the
      reason is in the backup's log and the event names the database and the outcome; the same for a failed
      restore and verification.
      Verified by `grep -c` in each main spec for each new name, with the backticks, none at zero, and by
      `openspec validate --all --strict --no-interactive`.
      The same commit writes into the `dashboard` spec, verbatim, what the delta leaves to the design: the
      four form routes of 9.2 and the `action` messages of the design's table.
      Done in the archive commit, by hand, against the main specs as the archive left them. The container
      reads (`api`, `mcp`, `ai-operations`, `web-terminal`, `dashboard` "A tail is a page") were already in
      the main specs from 86ba900; the `web-terminal` host-shell clause is corrected to owner or admin alone.
- [x] 12.2 After archiving, read the merged `organizations` requirement "An invitation is a hashed token a
      person can accept once" once: if `send-invitation-emails` has not archived yet it still says the page is
      part of a change, and the sentence is corrected by hand to name `/invite/{token}`. Verified by the diff.
      Done: the sentence now names `/invite/{token}`, the members page and `machinator user invite`.
- [x] 12.3 The `testing` spec's invitation scenarios name the two accept methods. Verified by reading the
      merged requirement against 2.4's tests.
      Done: the two scenarios name `AcceptInvitationAsNewUser` and `AcceptInvitationAsUser`, as 2.4's tests do.

## 13. Ritual

- [x] 13.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. The tool-count recount: three
      tools were added, so the count is 146 in `TestListTools`, `http_test.go`, `internal/e2e`, `README.md`
      and the `mcp` spec's heading, `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agrees, and the
      parity test passes with no route unaccounted for. The line itself is merged on its quick part
      (`make quick`) and the tests of the packages it changed; the full gate runs once on `batch/people`.
      Done: `make check` exit 0 at 18c0f6b on 2026-12-14, recorded on PR #185.
