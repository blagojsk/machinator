## Line and order

Sections 1 to 11 each ship on their own: a branch `feat/dashboard-<section>` from master with a draft pull
request, or lines of `batch/dashboard` if the owner wants one release. They are built in order; 6 to 10 need 4 and
5, and 11 needs all. No migration; no change to `go.mod`; no new file under `static/` but the stylesheet's rewrite.

Rules the build must keep (CLAUDE.md and `.claude/rules/`):

- HTMX and uPlot are the dashboard's whole front-end toolkit: no npm, no build step, no framework, no dependency.
- `Service` is the only door to the store for the API, MCP and the dashboard; handlers are parse, call, encode.
- Never perform an action without the `act` scope, and never without an `action` event that names the actor; a
  form reuses the `Service` method that already does both.
- Never store a token or a host secret in clear: store its SHA-256 and show the secret once, when it is created.
- Never add an endpoint that runs an arbitrary command; never pass a caller-supplied string to a shell; a unit or
  container name is rejected by `model.ValidName` before use, never sanitised.
- Every tenant page is scoped by organization; another owner's resource the caller may not see is a 404, never a
  403; an action refused on a resource the caller can see is a 403.
- `context.Context` first on I/O; errors wrapped with `%w` and tested with `errors.Is`; the clock injected; SQL
  only inside `internal/hub/store`; secrets compared in constant time.
- The endpoint path is spelled where it is mounted and nowhere else.
- Fakes only at process boundaries; a gate or a floor that changes is shown failing on a deliberate violation.
- One name per concept: host, unit, container, check, event, token, organization.
- Every exported identifier has a doc comment that starts with its name; comments only where a why needs one.
- Tests are table-driven with `t.Run`, drive the dashboard with `httptest` as a browser would, and get a database
  from `storetest.Open(t)`. Never two `go test` runs in one tree; `-count=1` is what makes a run evidence.
- Lines are at most 120 characters. Never commit, push, tag or mark a pull request ready unasked; never rebase.
- A change that reaches a screen is driven in a browser before its green light is asked for, against a hub on a
  scratch database, never a real one.

`design.md` holds the decisions these tasks lean on. Every test below fails before its task and passes after.

## 0. Before building

- [x] 0.1 The owner answers decisions 1 to 6 of `proposal.md`. Verified by the owner's answer recorded under Status
      with words and date. If decision 3 is no, section 10 and the host rows of the `dashboard` delta are
      removed and 3.2's first step shows the command; if decision 2 narrows, the matching section and requirement
      go; if decision 1 is B or C, the requirements and tasks in the table under Directions in `design.md` are
      rewritten first; if decision 4 is yes, a change of its own is proposed and the fifth write of "Runbook
      approval…" is dropped from this delta.
      Done 2026-12-15: the owner answered all of them at once, "Approve all", recorded under Status.
- [ ] 0.2 After `batch/platform` is in master, re-read `internal/hub/web/web.go`, `templates/projects.html`,
      `templates/host.html` and `openspec/specs/dashboard/spec.md` against `design.md`'s audit and this change's
      delta. Verified by `openspec validate dashboard-redesign --strict --no-interactive` and a note in
      `design.md`, under Context, of anything that moved.

## 1. Foundation (no visible change)

- [ ] 1.1 `internal/hub/web/static/app.css`: add the tokens, layout primitives and components of `design.md`
      above the existing rules, which stay. Verified by `internal/hub/web/contrast_test.go`
      (`TestPaletteContrast`): it parses the custom properties of both palettes and fails any text pair under
      4.5:1 or control pair under 3:1, from a table of the pairs the components use.
- [ ] 1.2 `internal/hub/web/templates/components.html` with `page-header`, `tabs`, `notice`, `empty`, `field`,
      `confirm`; `internal/hub/web/views.go` with `tabsView`, `emptyView`, `fieldView`, `headerView`;
      `templates.go` parses the new file with every page. Verified by `components_test.go`: each block renders
      from its view; `field` with an error carries `role="alert"` and an `aria-describedby` that names it.
- [ ] 1.3 `internal/hub/web/notices.go`: the fixed table of notice keys and sentences, and `page.Notice` filled
      from `?notice=` by `newPage`. Verified by `notices_test.go`: a known key renders its sentence in
      `role="status"`; `?notice=<script>` and an unknown key render nothing. A write whose answer shows a secret once
      renders its
      page with no redirect and no notice.
- [ ] 1.4 `internal/hub/store`: every taken-name refusal a form can hit matches `store.ErrNameTaken` through
      `nameTakenError` (`store/previews.go` on `batch/platform`), its text the sentence the add has always used:
      `AddHost`, `AddProject`, `AddEnvironment`, `AddCheck` and `AddApplication` (already), and the three renames,
      `UpdateProject`, `UpdateEnvironment` and `UpdateApplication`, which have no taken-name read today and surface
      the unique violation of `013_projects.sql`: each reads the name first, as its add does but excluding the row's
      own id (`AND id <> $n`), so an edit that keeps its name is not refused, and maps SQLSTATE 23505 on a lost race,
      with the add's sentence (`project %q already exists`, `environment %q already exists in
      this project`, `application %q already exists in this environment`). A lost race on any add is the same.
      Verified in `hosts_test.go`, `projects_test.go` and `checks_test.go`: each of the eight paths with a taken
      name satisfies `errors.Is(err, store.ErrNameTaken)` with that sentence; a failed query does not; each rename that
      keeps its own name (a description-only or hosts-only edit) succeeds.
- [ ] 1.5 `internal/hub/store`: one sentinel `store.ErrInvalid` and `store.Invalid(format, args...)`, which returns
      an error with exactly the text it is given and matches `ErrInvalid` through `Is`, as `nameTakenError` does.
      Every row of `design.md`'s table marked untyped as invalid input returns it, in the store (`requiredName`, the
      check name, url and bounds, the application kind, the source encoding, the variable scope, scope id and name)
      and in `hub` (`checkBuildFields` and the base directory and watch paths of `resolveApplicationFields`,
      `hub/variables.go:209`, the redirect self and loop refusals of `SetDomain`); `ErrBuildHostNeedsRegistry` and
      `ErrBuildHostIsTarget` stay as they are and the classifier names them. No sentence changes. Verified by one
      store or `hub` test case per such row: the old text, and `errors.Is(err, store.ErrInvalid)`.
- [ ] 1.6 `internal/hub/refusal.go`: `hub.Classify(err) (status int, text string, ok bool)`, the API's
      `writeMappedError` (`api/respond.go:127-219`) moved out of `internal/hub/api`: every case it maps today keeps
      its status and its fixed text (401, 402 and "subscription lapsed", 403 "forbidden", 404 "not found", 409,
      the 502, 503 and 504 outages, the logged 500s for `ErrNoSecretsKey` and `ErrDecrypt`), plus `store.ErrInvalid`
      and `store.ErrNameTaken` as 400 with their text; `ErrEngineKindChange` is 400 whatever the case order, and
      `ErrNoOnlineHost` is 503. The API calls it and keeps `writeRequestError`'s 400 fallback exactly as today: no
      API status changes, and flipping that fallback is deferred to issue #211. In `internal/hub/web`
      `formStatus(err) (int, string)` calls the same `Classify`; a refusal gives its status and sentence and the
      form is re-rendered for a 400, a 402 or a 409; only its fallback differs: a logged 500 through `serverError`
      with no cause on the page; a cancelled context answers nothing. Verified by `refusal_test.go`,
      table-driven from `design.md`'s table, one row per refusal (50), asserting status and text; by the API's
      existing tests passing unchanged; and by a case per form in `forms_test.go`.
- [ ] 1.7 Settle the plan review's last findings before 1.6 is built:
      - F2841: `Classify` also names, as 400, the seven sentinels `writeMappedError` does not map (the API answers
        them 400 only through its fallback): `ErrBuildHostNeedsRegistry`, `ErrBuildHostIsTarget`, `ErrInvalidPort`,
        `ErrHostNotInApplication`, `ErrInvalidRef`, `ErrNotRestorable` and `ErrNoStorageTarget` (rows 26, 27, 39,
        40, 42 and 45 of the table), listed as added 400 cases in 1.6 and in `design.md`.
      - F2842: the API applies `ErrInvalid` and `ErrNameTaken` only under `writeRequestError`, so a
        `writeServiceError` site keeps its logged 500 (`PUT /api/tags/{kind}/{id}/%20` stays a 500); or, if built
        otherwise, an `api` delta states that typed input refusals there become 400. Decided when built.
      - F2843: the API keeps the cancelled-context case, the plan-limit JSON body (`plan`, `host_limit`) and the
        logging of the two key failures around `Classify`, or `Classify`'s return is widened to carry them.
      - F2844: `design.md`'s "not in the table" sentence reads "anything `Classify` does not name is a logged 500 on
        the dashboard".
      Verified by `design.md` and 1.6 matching these, and `refusal_test.go` having a row for each of the seven
      sentinels.

## 2. Shell (every page, markup around the content only)

- [ ] 2.1 `templates/layout.html`: the chosen shell, the skip link, `<main id="main">`, grouped navigation with
      `aria-current="page"`, the collapsed navigation below 768 px in a `<details>`, the notice block, and
      `data-confirm` handled in the existing script. `handlers.go`: `page` gains what the navigation needs
      (direction A: the reachable projects' names, read once in `newPage`). Verified by `shell_test.go`: for
      every `GET` pattern `routeMux` recorded behind `requireViewer` that renders the layout (`/ui/stream`, the
      two `metrics.json` routes and the pages outside the gate are skipped by name, and a new pattern in neither
      list fails), per role, on the pages that role may open (owner, operator, viewer and the platform operator as a
      fourth
      viewer; the plain 403 of `/settings/members` for operator and viewer, `/admin`'s 404 for all but the platform
      operator and the conditional `/settings/tokens` and `/settings/billing` are asserted as what they are):
      one `<h1>`, one `aria-current` on the link of the page's
      section (a child page marks its parent's: `/hosts/{host}` and its tail pages Fleet, `/projects/{project}`,
      `/applications/{id}` and `/deployments/{id}` Projects, `/status-pages/{id}` Status pages, `/admin/stacks`
      Admin), the skip link first, and no Members, Admin or Billing link for a viewer who may not open it.
- [ ] 2.2 Every template that lacks one gets its `<h1>` through `page-header` (`fleet`, `projects`, `events`,
      `checks`, `admin`, `stacks`). Verified by 2.1's test.
- [ ] 2.3 The pages outside the gate (`login`, `signup`, `invite`, `twofactor`, `enrol`, `consent`, `message`,
      `statuspage`) get the shell without navigation. Verified by `shell_test.go`: `/login` has no `<nav`.
- [ ] 2.4 Browser drive, light and dark, 1280 and 375 px wide: every navigation link opens its page; Tab reaches
      the skip link first and every link in order; the collapsed navigation opens with scripts disabled.

## 3. Fleet and the empty state

- [ ] 3.1 `templates/fleet.html`, `handlers.go` (`handleFleet`): each tile links to the page behind its number
      and takes the `bad` state when it is not zero; offline hosts sort first; the table sits in `.scroll-x`; the
      fleet page lists no events (`store.EventFilter` cannot ask for a severity; the Events link stays).
      Verified by a new case in `web_test.go`: an offline host is the first row; the
      checks tile links to `/checks`.
- [ ] 3.2 The three first steps until all three are done, each reading done as its own condition holds (a host, a
      project, a check) from the organization-wide counts of 3.4, with controls by role; with no host they replace the
      tiles and the table. Verified by `TestFleetEmptyOrganization`: an owner with nothing sees three steps, none
      done, and no table; a viewer sees no form; an owner with one host and no project sees the table, step 1
      done and steps 2 and 3 open; with all three done no steps.
- [ ] 3.3 Browser drive: a scratch organization with nothing in it, at 1280 and 375 px.
- [ ] 3.4 `internal/hub/setup.go`: `Service.SetupCounts(ctx, p) (SetupCounts, error)` with the organization's host,
      project and check totals, counted without the viewer's grants (`ListProjects` and `Checks` filter by reach,
      `model.Status` has no such totals), readable by every member and refused to no one, read by `handleFleet`.
      Verified by `setup_test.go`: a member with no project grant sees the same counts as the owner of an
      organization that has a project and a check, and `TestFleetEmptyOrganization` shows no open step for them.

## 4. Projects and applications

- [ ] 4.1 `internal/hub/web/projectpages.go`: `handleProjects` becomes the list; `handleProject` serves
      `GET /projects/{project}` with `env`; both registered in `web.go`. `templates/projects.html` rewritten,
      `templates/project.html` new. Verified by `projects_test.go`: the list links each project; `?env=staging`
      lists staging only; an unreached project and an unknown `env` are 404.
- [ ] 4.2 `internal/hub/web/applications.go` and `templates/application.html`: `GET /applications/{id}` with
      `tab`; every block of the old projects page moves to its tab unchanged in content. Verified by
      `applications_test.go`: each tab shows its table and not another's; a secret reads `<secret>`; an unreached
      application is 404; an unknown `tab` is the overview.
- [ ] 4.3 `domains.go`, `deploys.go`, `runtime.go`, `previews.go`, `databases.go`: each handler redirects to the
      application or project page with its notice key, and re-renders that page with the message and the typed
      values on a 400. Verified by the existing `domains_test.go`, `deploys_test.go`, `runtime_test.go`,
      `previews_test.go`, `databases_test.go`, with the redirect target changed and one new case each for the
      re-rendered 400.
- [ ] 4.4 Roll back, Remove domain, Remove preview and Restore carry `data-confirm`. Verified by
      `applications_test.go` asserting the attribute names the object.
- [ ] 4.5 The page reads in bulk. Verified by a SQL-count test in the style of `internal/hub/sqlcount_test.go`:
      `/projects` runs the same number of queries for two projects as for twenty, and `/projects/{project}` the
      same for one application as for ten.
- [ ] 4.6 No typed form inside a live region, and an `id` on every button in one. Verified by `shell_test.go`
      (`TestNoTypedFormInLiveRegion`) over every rendered page, and by a browser drive: on master, type into the
      add-domain form and watch it clear within 10 s; on the branch, the text stays through three refreshes, and
      a focused Deploy button still has the focus after one.
- [ ] 4.7 Browser drive: deploy, add and remove a domain, save settings, run a task, on a scratch hub with one
      agent; each returns to the application's page with its notice; 375 px wide.

## 5. The host page

- [ ] 5.1 `handlers.go` (`handleHost`), `templates/host.html`: the `tab` parameter, each section's reads made
      only for its tab, `hx-get` carrying the tab, the newest value as text beside each chart. Verified by
      `web_test.go` (`TestHostPageTabs`): `?tab=containers` shows containers and no units; a SQL-count case shows
      the units tab does not read processes. The engine set and remove forms (`engines.go`) answer 303 to
      the `engines` tab with a notice, in place of `#engines`, and a refusal (an invalid engine name or kind, a
      url `NormalizeEngineURL` refuses) re-renders the `engines` tab with the message and the typed values, the
      URL field empty; a case in `web_test.go` asserts both.
- [ ] 5.2 Browser drive: every tab, the charts' range buttons, a live update arriving while a tab is open.

## 6. Forms: projects, environments, applications

- [ ] 6.1 `internal/hub/web/projectforms.go`, routes in `web.go`: the nine routes of the delta's table over
      `AddProject`, `UpdateProject`, `DeleteProject`, `AddEnvironment`, `UpdateEnvironment`, `DeleteEnvironment`,
      `AddApplication`, `UpdateApplication`, `DeleteApplication`; forms in `projects.html`, `project.html`,
      `application.html`. Verified by `projectforms_test.go`, one `t.Run` per route and role: an admin creates a
      project and an `action` event names them; an operator's `POST /projects` is 403; an operator with a grant
      adds an application; a host id of another organization is refused; a viewer is 403 on all nine; a project
      out of reach is 404; a project name and an environment name already taken, at create and at rename, a
      taken application name, an empty project name, and a rename of an application to a sibling's name each
      re-render the form with 400 (1.6); a project, environment or application edited with its name unchanged is
      saved; `base_dir=../x`, a watch path, a dockerfile, context or build directory,
      a builder and a build host with no registry or one that is also a target each re-render the application
      form with 400 and their sentence; renaming or deleting a project or environment with a live preview, and
      editing a preview's application, answer 409 with the sentence on the form.
- [ ] 6.2 The application form's fields are exactly the delta's list, which is `machinator app add`'s flags.
      Verified by `projectforms_test.go`: the rendered form's field names equal that list, no more and no fewer,
      and each reaches the `model.Application` handed to `Service` (a fake-free round trip: post, then read).
- [ ] 6.3 Deletes ask first and name what goes with them. Verified by `projectforms_test.go`.
- [ ] 6.4 Browser drive: from an empty organization, create a project, add an application, deploy it.

## 7. Forms: variables

- [ ] 7.1 `internal/hub/web/variables.go`, `application.html`: `POST /variables`, `POST /variables/{id}/delete`
      over `SetVariable` and `DeleteVariable`. Verified by `variables_test.go`: a secret is stored and reads
      `<secret>`; the event names the variable and not the value; `scope=organization` from an operator is 403;
      `application` out of reach is 404; a name such as `1x` re-renders the form with 400 (1.6); the redirect ignores
      any posted address.

- [ ] 7.2 Browser drive: set a secret and a plain variable, see the secret read `<secret>`, delete one; an
      operator's organization-scope post is the 403; a viewer sees no form.

## 8. Forms: units and containers

- [ ] 8.1 `internal/hub/web/hostactions.go`, `host.html`: the six routes over `StartUnit`, `StopUnit`,
      `RestartUnit`, `StartContainer`, `StopContainer`, `RestartContainer`. Verified by `hostactions_test.go`:
      each queues its command kind and writes an `action` event naming the member; a name `model.ValidName`
      rejects is 400 with nothing queued; a viewer is 403 on each of the six routes (`requireOperator` is the only
      role guard here, `design.md`, "New forms add no door"); an offline host re-renders the section with the error.
- [ ] 8.2 Browser drive with an agent: restart a unit and a container; the confirmation names each.

## 9. Forms: checks

- [ ] 9.1 `internal/hub/web/checks.go`, `templates/checks.html`: `POST /checks`, `POST /checks/{id}/delete` over
      `AddCheck` and `DeleteCheck`; the empty state of 3.2's third step links here. Verified by `checks_test.go`:
      an operator adds and deletes a check with an `action` event each; a viewer is 403 on both routes; an
      `application` of
      another organization is 404; a check name already taken and a check whose timeout is not under its interval
      re-render the form with 400 (1.6); alert rules still render with no control.

- [ ] 9.2 Browser drive: add a check, see it listed, delete it after the confirmation; a check whose timeout is
      not under its interval shows its 400 message on the form; a viewer sees no form.

## 10. Forms: a host (decision 3)

- [ ] 10.1 `internal/hub/hostadd.go`: `Service.AddHost(ctx, p, name)` behind `requireOwnerOrAdmin`, refused to
      every token, over `OrgStore.AddHost`, with an `action` event. Verified by `internal/hub/hostadd_test.go`:
      owner and admin succeed; operator, viewer and a token with `act` are refused; the row holds the SHA-256
      and not the token; a hosted organization at its limit gets `model.ErrPlanLimit`; the event names the actor.
- [ ] 10.2 `internal/hub/web/hosts.go`, `templates/host-added.html`, `fleet.html`: `POST /hosts` behind the
      owner-or-admin gate; the answer shows the token once with `Cache-Control: no-store` and the agent command.
      Verified by `hosts_test.go`: the token appears in that response and in no later page; an operator is 403;
      an invalid name is 400; a name already taken is 400 on the form (1.6); the plan limit is 402 on the form.
- [ ] 10.3 `internal/hub/mcp/parity_test.go` is unchanged and passes: `POST /hosts` is a dashboard route, not an
      API one. Verified by that test, by `proposal.md` decision 4 naming the exception and by the `mcp` delta
      recording it; `openspec/specs/product/spec.md`'s list of deliberate exceptions gains "registering an
      agent host by name" by hand at archive (12.2).
- [ ] 10.4 Browser drive: add a host on a scratch hub, start an agent with the token shown, see it online.

## 11. The remaining pages, and the old rules go

- [ ] 11.1 `events.html`, `checks.html`, `runbooks.html`, `statuspages.html`, `statuspage-editor.html`,
      `cloud.html`, `deployment.html`, `tail.html`, `terminal.html`: components, empty states, `data-confirm`,
      notices from their handlers. Verified by `shell_test.go` (`TestNoLegacyClasses`): no rendered page carries
      a class from the list the old rules defined; and by each page's existing test.
- [ ] 11.2 `members.html`, `security.html`, `sessions.html`, `tokens.html`, `billing.html`, `admin.html`,
      `stacks.html`, `partials.html`: the same. Verified as 11.1. `security.html` takes `change-password`'s
      `password-changed` key into the notice table of 1.3 (its sentence, and its link only where the hub serves
      `/settings/tokens`), if that change has landed; if not, it absorbs the key when it does.
- [ ] 11.3 Delete the old rules from `app.css`. Verified by 11.1's test and by the stylesheet holding no selector
      outside the tokens, primitives and components (`TestStylesheetHasNoStrays`).
- [ ] 11.4 Accessibility pass in a browser, both palettes: keyboard only through sign-in, deploy and add a
      domain; 320 px wide on fleet, a project, an application and a host; `prefers-reduced-motion`; a screen
      reader reads a notice and a field error.

## 12. The ritual, at each section's milestone

- [ ] 12.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check` and
      `openspec validate --all --strict --no-interactive`, all through the one gate so the fixture's PostgreSQL
      sees one run: `mkdir -p logs && make check > logs/check.log 2>&1`, and its exit code read. No tool was
      added, so the tool count is not recounted.
- [ ] 12.2 At archive, read the merged `dashboard` spec once; the README's dashboard paragraph and screenshots,
      if any, follow the pages. `openspec/specs/product/spec.md`'s list of deliberate exceptions gains
      "registering an agent host by name" by hand, whichever change archives first.
- [ ] 12.3 Whichever of this change and `change-password` archives second restates "Runbook approval, a terminal
      and a second-factor reset have no equivalent anywhere else" as six writes, the fifth a password and the
      sixth adding a host, carrying "A token has no way to change a password" and "A token cannot register an
      agent host by name". Verified by reading the merged requirement and by
      `openspec validate --all --strict --no-interactive`.
