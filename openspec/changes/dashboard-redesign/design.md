## Context

Read on 2026-12-15 at master 62c0bf9 and at `origin/batch/platform`, which this is planned against. The dashboard
is `internal/hub/web`: 29 templates, one stylesheet of 14 kB, HTMX 2.0.10 and uPlot 1.6.32 vendored under
`static/`. `parseTemplates` pairs each page with `layout.html` and `partials.html`; `routeMux` records every
pattern so a test can walk them. Nothing here was run against a host; the audit is from the templates and handlers.

## Audit

### Pages and routes

| Page | Route | Shows | Forms |
|---|---|---|---|
| Fleet | `GET /` | five tiles; a table of hosts | none |
| Host | `GET /hosts/{host}` | header, three charts, twelve sections | terminal, container terminal, engine set and remove |
| Tail | `GET /hosts/{host}/units/{unit}/tail`, `…/containers/{container}/tail` | a live log | none |
| Terminal | `POST /hosts/{host}/terminal`, `…/containers/{container}/terminal` | a shell | input, close |
| Projects | `GET /projects` | every project, environment, application, database, git source, registry | twelve kinds, below |
| Deployment | `GET /deployments/{id}` | image set, build log | none |
| Events | `GET /events` | snoozes, events | a filter (GET) |
| Checks | `GET /checks` | checks, status pages, alert rules | none |
| Runbooks | `GET /runbooks` | runbooks, runs waiting, recent runs | run, approve, reject |
| Status pages | `GET /status-pages`, `/status-pages/{id}` | pages, an editor | create, update, delete |
| Cloud | `GET /cloud` | cloud servers | provision, reboot, delete |
| Members | `GET /settings/members` | members, grants, invitations | grant, revoke, invite, revoke invitation |
| Security | `GET /settings/security` | second factor, members | enrol, confirm, replace, disable, codes, reset |
| Sessions | `GET /settings/sessions` | the viewer's sessions | sign out everywhere |
| Tokens | `GET /settings/tokens` (OAuth on) | tokens | revoke |
| Billing | `GET /settings/billing` (hosted) | plan, plans | checkout, cancel |
| Admin | `GET /admin`, `/admin/stacks` | organizations; stacks to re-apply | re-apply |
| Outside the gate | `/login`, `/login/two-factor…`, `/signup`, `/invite/{token}`, `/oauth/authorize`, `/status/{slug}` | sign-in, consent, a public page | their own |

The projects page's forms, per application or database: deploy, roll back, add domain, remove domain, create
preview, preview settings, remove preview, runtime settings, run task, back up, verify, restore.

### The worst problems

1. **A new organization is a dead end.** `/` shows five zeros and "no hosts yet". No page adds a host: only
   `machinator host add` does, with the database URL, on the hub. On the hosted hub the person who just signed up
   has no shell there. Projects, checks and API tokens are the same.
2. **`/projects` is the whole organization on one page.** Headings run `h2` project, `h3` environment, `h4`
   application, `h5` domains, then five unlabelled tables per application (deployments, settings, tasks, variables,
   previews), each with its form. Ten applications is about fifty tables. Nothing links to one application.
3. **Forms are inside the refreshing region.** `projects.html` wraps everything in `#live`, swapped whole every
   10 s, so an HTMX swap replaces the inputs and a half-typed domain is discarded. `host.html` keeps its engine
   form outside `#live`, which is the pattern. Read from the templates; `tasks.md` 4.6 confirms it in a browser.
4. **No feedback.** A success redirects to the top of `/projects` with nothing said. A refusal is
   `http.Error(w, "bad form", 400)`: one line of plain text on a blank page, the typed values gone.
5. **Navigation is one flat row.** Up to thirteen links plus a switcher and a button, in two cases (`Fleet` but
   `security`). `.nav` is a flex row with no wrap, so past its width it runs off the side. Sessions hide behind
   the email address. Nothing marks where you are but
   weight.
6. **The host page is twelve stacked sections** (applications, proxy, tunnel, units, discovered, stacks,
   containers, mounts, processes, ports, cleanup, engines), all read and rendered on every visit and every refresh.
7. **No hierarchy.** Fleet, Projects, Events, Checks and Admin have no `<h1>`. Tables follow tables with no title.
   The primary action (Deploy) is a bare button the same weight as Remove.
8. **Empty states are a grey cell.** "no hosts yet", "no projects configured", "no checks configured", inside a
   table with its headers. Three say which command to use; none offers a control.
9. **Destructive actions do not ask.** Restore, Roll back, Remove domain, Remove engine, Revoke and Sign out
   everywhere post at once; only cloud reboot and delete, deleting a status page and the second-factor reset have
   a `confirm()`.
10. **Mobile.** There is a viewport tag and no width media query in `app.css`. The bar and the ten-column tables
    push the page sideways.
11. **Accessibility.** Tables have no `scope`, the charts have no text value, there is no skip link and no focus
    style of the dashboard's own, and a tile looks the same at 0 failed units as at 5.

### Tasks that exist only in the CLI, the API or MCP

| Task | `Service` method | In this change |
|---|---|---|
| add a host | none; the CLI opens the store | yes, decision 3 |
| create an API token | none for a member; `CreateTokenAs` is the CLI's | no, decision 5 |
| create, rename, delete a project | `AddProject`, `UpdateProject`, `DeleteProject` | yes |
| add, rename, delete an environment | `AddEnvironment`, `UpdateEnvironment`, `DeleteEnvironment` | yes |
| add, change, delete an application | `AddApplication`, `UpdateApplication`, `DeleteApplication` | yes |
| set, delete a variable | `SetVariable`, `DeleteVariable` | yes |
| start, stop, restart a unit or container | `StartUnit` … `RestartContainer` | yes |
| add, delete a check | `AddCheck`, `DeleteCheck` | yes |
| channels, routes, alert rules, snoozes | `AddChannel`, `AddRoute`, `CreateAlertRule`, `AddSnooze` | no |
| git sources, registries, storage targets | `CreateDeployKeySource`, `CreateRegistry`, `AddStorageTarget` | no |
| create a database, a backup schedule, a task | `CreateDatabase`, `SetBackupSchedule`, `AddApplicationTask` | no |
| cloud and tunnel credentials | `AddCloudCredential`, `AddTunnelCredential` | no |
| runbook definitions, tags, hook secrets | `CreateRunbook`, `SetTag`, `CreateHookSecret` | no |
| proxy, wildcard, tunnel, cleanup, enable a unit | `SetHostWildcard`, `AddCleanupSchedule`, … | no |
| start, stop, restart a stack; update an agent | `RestartStack` and its two siblings, `UpdateAgent` | no |

## Directions

All three share the URLs, the components, the forms and every requirement about feedback, empty states,
accessibility and gates. The delta and the tasks are written for A. B and C also move what a page holds:

| Choice | Requirements restated | Tasks rewritten |
|---|---|---|
| A | none | none |
| B | the shell's grouping; "A project has a page…": the project page carries each application's domains and newest deployments, the application page the rest | 1.1 values, 2.1, 3.1 (cards), 4.1, 4.2 |
| C | the shell's grouping; "A project has a page…": every environment is listed at once and `env` goes; the fleet and host pages keep the host list beside the host | 1.1 values, 2.1, 3.1, 4.1, 5.1 |

| | A · Console | B · Overview | C · Workbench |
|---|---|---|---|
| Shell | sidebar, three groups, project list in it | top bar, six links and "More" | today's top bar, tidied |
| Page | table first, tabs per object | one status sentence, then cards | list on the left, detail on the right |
| Density | 13 px, 32 px rows | 15 px, cards | 14 px, 36 px rows |
| Twenty hosts | one screen | four screens | list scrolls, detail fixed |
| A new area | one line in a group | goes under "More" | bar wraps again |
| Phone | navigation collapses; tables scroll | reads best | list becomes a picker |
| Distance from today | large (shell and pages) | large (every table becomes cards) | small |
| Weakness | least calm on first sight | slow to scan; hides forms | wastes width on one-table pages |

### Recommendation

**A, with B's 15 px body text on prose and forms.** machinator is an operations tool looked at many times a day
and during incidents, where scanning thirty rows beats reading six cards; and the navigation already holds twelve
destinations with more planned (`service-catalog`, `preview-deployments`), which only a grouped sidebar absorbs.
B's status sentence and its empty state are taken into A whichever is chosen. C is the cheapest, and it keeps the
problem the owner named: it still looks like today.

## Decisions

### One route map, whichever shell

`/projects`, `/projects/{project}?env=`, `/applications/{id}?tab=`, `/hosts/{host}?tab=`. Every view has an
address, as the `dashboard` spec already asks of a tail ("A tail is a page"). A section is a query
parameter and not a path, because the existing writes already own `/applications/{id}/…` and
`/hosts/{host}/…`, and because a live region's `hx-get` can carry the same query the page was asked with.
Rejected: HTMX-swapped tabs with no URL; a tab one cannot link to or reload is the present problem again.

### Forms are plain POSTs; HTMX stays what it is today

HTMX keeps the live regions and nothing else. Forms post and redirect, so they work with scripts off and every
handler stays parse, call, encode (CLAUDE.md, "The hub"). Rejected: `hx-post` with fragment answers, which doubles
every handler's outputs for little gain on pages this small.

### Feedback without state

Leans on "Never … modify `go.mod`, or add a migration" (CLAUDE.md). Success is a 303 with `?notice=<key>`; the key
indexes a fixed table of sentences in Go. Failure re-renders the page with the message and the typed values. Rejected:
a flash cookie (a second thing to sign and expire) and a session column (a migration). A notice is never text from the
request, so it cannot be used to show a visitor a sentence of an attacker's choosing.

### New forms add no door

Each handler calls the `Service` method the API calls; the guard and the `action` event are inside it (CLAUDE.md,
"Never perform an action … without the `act` scope", whose equivalent for a session is the role `Service` reads
from the principal). Where `Service` checks a role (projects, variables, hosts), the dashboard's gate
(`requireOperator`, owner-or-admin) only hides what `Service` would refuse. For the unit, container and check
forms it is not so:
`StartUnit` to `RestartContainer`, `AddCheck` and `DeleteCheck` call only `refuseRestrictedToken`, so for a
session `requireOperator` is the only guard, and each of those eight routes is tested for a viewer's 403.
`Service.AddHost` is the one new method: it wraps `OrgStore.AddHost`, which `cloudservers.go` already
calls from inside `Service`, behind `requireOwnerOrAdmin` and a refusal of every token, and writes the event the
CLI path lacks. Names go through `model.ValidName` before use, rejected and never sanitised.

### Every refusal a form can hit

The rounds of review found these one at a time; this is the whole class, read from `origin/batch/platform` for every
`Service` method a planned or an existing dashboard form calls. Today the dashboard turns what it recognises into a
plain-text 400 and everything else into a logged 500, and the API's `writeRequestError` turns every untyped error
into a 400 that shows its text. One classifier serves both: `hub.Classify` in `internal/hub/refusal.go` is the
API's `writeMappedError` (`api/respond.go:127-219`) moved, every case it maps today with its status and fixed text
unchanged, plus `store.ErrInvalid` and `store.ErrNameTaken` as 400. The API keeps `writeRequestError`'s 400
fallback exactly as today; only the dashboard's fallback is a logged 500 that shows no cause. Flipping the API's
fallback is deferred to issue #211. A row marked untyped is typed in `tasks.md` 1.4 and 1.5, its
sentence unchanged; anything not in the table is a logged 500 and never shows its cause.

| # | Refusal | Where (`origin/batch/platform`) | Today | Class |
|---|---|---|---|---|
| 1 | An empty host, project, environment, application or tag name | `store/store.go:362` (`requiredName`; `hosts.go:41,86`, `projects.go:75,201,263,359,433,613`) | untyped | 400 invalid |
| 2 | A host name taken | `store/hosts.go:65,107` | untyped | 400 taken |
| 3 | A project name taken, at create | `store/projects.go:96` | untyped | 400 taken |
| 4 | A project renamed to a taken name | `store/projects.go:201` (no read; unique violation, `013_projects.sql:23`) | raw constraint error | 400 taken: `project %q already exists` |
| 5 | An environment name taken, at create | `store/projects.go:279` | untyped | 400 taken |
| 6 | An environment renamed to a taken name | `store/projects.go:359` (`013_projects.sql:32`) | raw constraint error | 400 taken: `environment %q already exists in this project` |
| 7 | An application name taken, at create | `store/projects.go:498` | `store.ErrNameTaken` | 400 taken |
| 8 | An application renamed to a taken name | `store/projects.go:612` (`013_projects.sql:58`) | raw constraint error | 400 taken: `application %q already exists in this environment` |
| 9 | A check name taken | `store/checks.go:56` | untyped | 400 taken |
| 10 | A check with no name | `store/checks.go:35` | untyped | 400 invalid |
| 11 | A check with no url | `store/checks.go:37` | untyped | 400 invalid |
| 12 | A check interval under the minimum | `store/checks.go:39` | untyped | 400 invalid |
| 13 | A check timeout under the minimum | `store/checks.go:41` | untyped | 400 invalid |
| 14 | A check timeout not under its interval | `store/checks.go:43` | untyped | 400 invalid |
| 15 | An application kind that is not one | `store/projects.go:439,619` | untyped | 400 invalid |
| 16 | An application source that cannot be encoded | `store/projects.go:763` | untyped | 400 invalid |
| 17 | Application settings that do not validate | `store/projects.go:446`; `model/runtime.go:135` | `model.ErrInvalidSettings` | 400 invalid |
| 18 | A variable scope that is not one (store) | `store/variables.go:24` | untyped | 400 invalid |
| 19 | A variable scope with no scope id | `store/variables.go:29` | untyped | 400 invalid |
| 20 | A variable name that is not valid | `store/variables.go:32` | untyped | 400 invalid |
| 21 | A variable scope that is not one (hub) | `hub/variables.go:209` | untyped | 400 invalid |
| 22 | An application base directory outside the repository | `hub/projects.go:385` | untyped | 400 invalid |
| 23 | A watch path outside the repository | `hub/projects.go:393` | untyped | 400 invalid |
| 24 | A dockerfile, build context or build directory outside the repository | `hub/projects.go:430` | untyped | 400 invalid |
| 25 | A builder that is not an image reference | `hub/projects.go:434` | untyped | 400 invalid |
| 26 | A build host with no registry | `hub/projects.go:415` | `hub.ErrBuildHostNeedsRegistry` (mapped by MCP only) | 400 invalid |
| 27 | A build host that is also a target | `hub/projects.go:420` | `hub.ErrBuildHostIsTarget` (mapped by MCP only) | 400 invalid |
| 28 | A project or environment with a live preview renamed or deleted | `store/projects.go:217,255,374,411,678` | `store.ErrHasPreviews` | 409 preview conflict |
| 29 | A preview's application edited or deleted | `store/projects.go:476` (`refusePreviewApplication`; `637,660,796`) | `store.ErrIsPreview` | 409 preview conflict |
| 30 | A check bound to another organization's application | `hub/reads.go:371` | `store.ErrNotFound` | 404 |
| 31 | A project, environment or application out of reach | `hub/projects.go:41,132,236` | `store.ErrNotFound` | 404 |
| 32 | A role below operator, or a token, on a write | `hub/reach.go:16,18`; `refuseRestrictedToken` | `hub.ErrForbidden` | 403 |
| 33 | A hosted organization at its host limit | `store/hosts.go` (`withinPlanLimit`) | `*model.PlanLimitError` | 402 |
| 34 | A unit, container or stack name that is not valid | `hub/commands.go:63-112,158` | `model.ErrInvalidName` | 400 invalid |
| 35 | An engine kind, database or url refused | `hub/engines.go:75-111`; `model/engines.go:151-164` | `model.ErrInvalidEngine` | 400 invalid |
| 36 | An engine name that is not valid | `hub/engines.go:84` | `model.ErrInvalidName` | 400 invalid |
| 37 | An engine with no secrets key to seal its url | `store.ErrNoSecretsKey` | `store.ErrNoSecretsKey` | logged 500 (as the API's `respond.go:177-182`) |
| 38 | An engine whose kind would change | `store/engines.go:21` | `store.ErrEngineKindChange` | 400 invalid (it also matches `ErrInvalidEngine`; the case order makes it 400 either way) |
| 39 | A domain that is not a hostname, or a service name or port that is not valid | `hub/proxy.go:138,175,179` | `model.ErrInvalidName`, `hub.ErrInvalidPort` | 400 invalid |
| 40 | A domain on a host the application does not run on | `hub/proxy.go:146` | `hub.ErrHostNotInApplication` | 400 invalid |
| 41 | A domain that redirects to itself or loops | `hub/proxy.go:154,159` | untyped | 400 invalid |
| 42 | A ref that is not a branch, tag or commit | `hub/deploys.go:73` | `hub.ErrInvalidRef` | 400 invalid |
| 43 | An application with no hosts, or nothing to roll back to | `hub/deploys.go:31,34,119,129` | `hub.ErrNoHosts`, `hub.ErrNothingToRollBackTo` | 400 invalid |
| 44 | A task with no online host | `hub/tasks.go:186` | `hub.ErrNoOnlineHost` | 503 |
| 45 | A backup with nothing to restore, or no storage target | `hub/databases.go:30,33` | `hub.ErrNotRestorable`, `hub.ErrNoStorageTarget` | 400 invalid |
| 46 | A restore in flight, or a database being removed | `hub/databases.go:36,39` | `hub.ErrRestoreInFlight`, `hub.ErrDatabaseRemoving` | 409 conflict |
| 47 | A preview request refused for what was asked | `hub/previews.go:23-59` | `hub.IsPreviewInvalid` | 400 invalid |
| 48 | A preview conflict (the host holds previews, previews disabled, the limit, the label taken) | `hub/previews.go:31,39,41,55` | `hub.IsPreviewConflict` (`ErrHostHasPreviews`, `ErrPreviewsDisabled`, `ErrPreviewLimit`, `ErrPreviewLabelTaken`) | 409 preview conflict |
| 49 | A preview deploy that could not be queued | `hub/previews.go:57` | `hub.ErrPreviewDeploy` | 503 |
| 50 | An organization whose subscription has lapsed | `hub/hub.go:58` | `hub.ErrOrganizationDisabled` | 402 |

### The design system

Leans on "HTMX and uPlot are the dashboard's whole front-end toolkit" (CLAUDE.md). One stylesheet, `static/app.css`,
in four ordered parts (tokens, primitives, components, and the old rules until section 11); one template file of
shared blocks. No preprocessor, no utility framework, no icon font: glyphs are text characters with `aria-hidden`.

**Tokens** (custom properties on `:root`, dark values under `prefers-color-scheme: dark`):

| Group | Tokens |
|---|---|
| Colour | `--bg`, `--surface`, `--sunken`, `--text`, `--muted`, `--border`, `--accent`, `--accent-text`, `--focus` |
| Status | `--ok`, `--ok-bg`, `--warn`, `--warn-bg`, `--bad`, `--bad-bg`, `--idle`, `--idle-bg` |
| Space | `--space-1` to `--space-6`: 4, 8, 12, 16, 24, 32 px |
| Type | `--font`, `--font-mono`; `--text-sm` 12, `--text-md` 15 (decision 1), `--text-lg` 18, `--text-xl` 24 |
| Shape | `--radius` 6 px, `--row` 32 px, `--shell-nav` 216 px |

**Layout primitives**: `.shell` (navigation and main), `.stack` (vertical rhythm), `.cluster` (a wrapping row),
`.grid` (auto-fit columns), `.split` (two columns that stack below 768 px), `.scroll-x` (a table's wrapper).

**Components**, each one class and its modifiers: `btn` (`primary`, `danger`, `sm`), `badge` (`ok`, `warn`, `bad`,
`idle`), `stat`, `meter` (the native `<meter>` element, so no `style` attribute), `panel`, `table`, `tabs`,
`field` (label, input, hint, error), `notice` (`status`,
`alert`), `empty`, `steps`, `crumbs`, `code`.

**How templates share them.** `templates/components.html` is added to the three files `parseTemplates` gives every
page. It defines `page-header`, `tabs`, `notice`, `empty`, `field` and `confirm`. Each takes one typed value built
in the handler (`tabsView`, `emptyView`, `fieldView` in a new `views.go`); there is no `dict` helper and no logic
in a block beyond a range and an if. Small things (`badge`, `btn`) are classes, not blocks. The existing template
functions (`percent`, `bytes`, `relTime`, `static`) stay.

**Confirmation** is one attribute, `data-confirm="…"`, read by five lines added to the script `layout.html`
already carries; the inline `onsubmit="return confirm(…)"` strings go. Without scripts the form posts, as today.

**Charts** keep uPlot; their colours come from the tokens, read with `getComputedStyle`.

### Accessibility is tested, not reviewed

Three Go tests in `internal/hub/web` carry most of the table in the spec: one computes the WCAG contrast ratio of
every token pair from `app.css` in both palettes; one walks every `GET` pattern `routeMux` recorded behind
`requireViewer` that renders the layout (not the stream, the two `metrics.json` routes or the pages outside the
gate, which it names and which fail the test when a new pattern is in neither list) and asserts one `<h1>`, a
skip link, `aria-current` on one link, a label for every input and `scope` on every `<th>`; one
asserts that no form with a typed input, a `<select>` or a `<textarea>` is inside an element with `hx-trigger`,
and that every button inside one has an `id`. HTMX restores the focus after a swap to the element with the same
`id`, which is how a focused Deploy or Restart button survives a refresh; 4.6 drives it. Keyboard order, reflow
at 320 px and focus are driven in a
browser at each section's milestone (`.claude/rules/core.md`, "A change that reaches a screen is driven in a
browser").

### Rolled out by section, not at once

`tasks.md` sections 1 to 11 each leave master shippable, in order:

1. **Foundation**: tokens and components are added to `app.css` beside the old rules; nothing looks different.
2. **Shell**: `layout.html` changes, so every page gets the new navigation the same day, with its old content
   inside it. This is the one unavoidable all-pages step, and it is markup around `{{template "content" .}}` only.
3. **Fleet**, then **projects and applications**, then **the host page**: one page family per section.
4. **Forms** for projects, variables, units and containers, checks, a host: one group per section.
5. **The remaining pages**, then the old rules are deleted from `app.css`.

Each section is a branch from master with its own milestone, or lines of one batch branch if the owner wants one
release (`.claude/rules/gates.md`). Old and new class names coexist until section 11; no page is half-styled,
because a page moves whole.

## Risks

- **Scope.** Twenty-nine templates and about twenty routes. The sections are the control: stopping after any of them
  leaves a working dashboard.
- **Query counts.** Splitting `/projects` must not turn bulk reads into per-row ones; the restated requirement and
  the existing SQL-count test style (`sqlcount_test.go`) hold it.
- **Tests tied to markup.** `web_test.go` (1500 lines) asserts strings; each section pays for the pages it moves.
- **`AddHost` on a hosted hub** spends a plan slot; it is owner-or-admin, refused to tokens, and answers the
  existing `ErrPlanLimit`.
- **Overlap.** `change-password` edits `security.html`; `preview-deployments` and `service-catalog` add to the
  application page and should target its tabs once section 4 lands.
- **A planned Content-Security-Policy** (none exists today beyond `frame-ancestors` on the consent page) would
  forbid the inline scripts `layout.html`, `host.html`, `tail.html` and `terminal.html` already carry. This change
  adds five lines to one of them and no new inline script or style attribute.
