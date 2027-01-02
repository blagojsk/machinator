## Status

**Answered 2026-12-15.** The owner, in chat: "Approve all". Every decision below is answered as recommended:
direction A at B's type size, and decision 4's departure from the product rule (no API route or MCP tool for
adding a host in this change) is accepted.

Planned 2026-12-15. Nothing is built.

It is planned against `origin/batch/platform` (unmerged), which lands first and changes `projects.html`,
`cloud.html`, `web.go` and adds `previews.go`; `tasks.md` 0.2 re-reads the audit once it has merged.

**Cut 2027-01-02.** Since 2.0.0 machinator only monitors: no project, environment, application or variable is made or
changed, and no unit or container is started or stopped. The forms for those are no longer planned, and neither is
anything for a page that went. What is left: the shell, the pages, the empty states, the feedback, accessibility, the
check form and the host form. The decisions below are as they were answered, less what went.

Three mockups, one per direction, are kept outside the repository: `direction-a-console.html`,
`direction-b-overview.html` and `direction-c-workbench.html`. Each is one static file showing the fleet overview,
one project with two applications, and a brand-new organization, in light and dark.

### Decisions for the owner

1. **The direction.** A, Console: a sidebar shell with grouped navigation and the project list in it, compact
   rows. B, Overview: top navigation, cards, one sentence of status first. C, Workbench: today's top bar over a
   list-and-detail split. Recommended: **A**, at B's type size for body text. Nine destinations do not fit a top
   bar on a laptop, and the sidebar is the one shell where a new area costs one line. `design.md` has the
   trade-offs, and the table of what B or C would rewrite in this plan, which is written for A.
2. **How far the dashboard goes towards the CLI in this change.** Recommended: checks (add, delete) and a
   first host (decision 3), and no more. The first is an existing `Service` method. Left for changes of their own:
   channels and routes, alert rules, snoozes and tags.
3. **Adding a host from the dashboard.** Today an agent host is registered by name only by `machinator host add`,
   which opens the database from a shell on the hub; no `Service` method, route or tool does it. A person who signs up
   on the hosted hub therefore reaches an empty fleet page and cannot go further alone. Recommended: yes, a new
   `Service.AddHost` for `owner` and `admin`, agent hosts only, the token shown once. No migration. If the answer is no,
   step 1 of the empty state shows the command and who to ask.
4. **Whether adding a host also gets an API route and an MCP tool.** The product rule gives an AI operator what a
   person has, so the recommendation departs from it and needs the owner's yes: not in this change. It moves the
   tool count and the parity test and deserves its own proposal. Registering an agent host by name stays with
   `POST /hosts` and `machinator host add`, the third write with no API or MCP equivalent
   (delta, "An invitation…"; the `mcp` delta names it). The gap is not new: `machinator host add` has no route or tool
   either.
5. **Creating an API token from the dashboard.** `machinator token create` is the only way to make one outside
   OAuth consent, so a hosted member cannot connect a script or the CLI's `remote`. Recommended: its own change,
   after `security-hardening`, which adds token expiry and rotation; not here.
6. **Light and dark.** Recommended: follow `prefers-color-scheme` as today, with no switch. A switch needs a
   cookie or a column to remember it.

None of the recommendations needs a migration or a change to `go.mod`.

## Why

**What.** The dashboard gets one shell, a small design system, a page per project, per application and per host
section in place of three very long pages, real empty states, feedback after every write, WCAG 2.1 AA, and forms
for the tasks a person needs first and can do today only from a shell.

**Why now.** The owner signed in to a hub and said "The UI is terrible". The audit of 2026-12-15 in
`design.md` agrees and says where: a flat bar of up to thirteen links with no grouping; `/projects` rendering
every project, environment, application, deployment, setting, task and variable of the organization on one page
with twelve kinds of form inline, inside a region that re-renders every ten seconds; a host page of twelve stacked
sections; a 400 that is one line of plain text on a white page; and a new organization that sees "no hosts yet" and
no way to add one.

**What it builds on.** The `dashboard` spec's pages, gates and live stream, all built. Every new form but one is
a handler over a `Service` method the API and MCP already call, so the guard, the `act` scope's equivalent on a
session, and the `action` event are the ones that exist. HTMX and uPlot stay the whole front-end toolkit.

**Why it waits.** On `batch/platform` merging.

## What Changes

- Adds a shared shell to `layout.html`: grouped navigation, a skip link, one `<h1>` per page, a collapsed
  navigation below 768 pixels, a notice region. Which shell is decision 1.
- Rewrites `static/app.css` as tokens, layout primitives and components, and adds `templates/components.html`,
  parsed with every page. No new asset, no build step, no script library.
- Adds routes: `GET /projects/{project}`, `GET /applications/{id}`, and the query parameters `env` on the first
  and `tab` on `GET /hosts/{host}`. `GET /projects` becomes a list.
- Adds write routes over existing `Service` methods: `POST /checks` and `POST /checks/{id}/delete`.
- Adds `POST /hosts` and the method `Service.AddHost` behind it (decision 3). No command kind, no tool, no API
  route, no table, no migration; the `mcp` delta records that no tool or route registers a host by name.
- Changes the answer to a refused form from a plain-text 400 to the page with the message beside the field.
- Moves every form out of the self-refreshing regions, and makes every destructive control ask first.
- Types the store's and the hub's input refusals (`store.ErrInvalid`, `store.ErrNameTaken` for every taken name)
  and moves the API's error mapping into one classifier the dashboard shares. No API status changes. No new table,
  no migration, no tool, no route; the CLI and the agent are untouched.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `mcp`: no tool and no API route registers an agent host by name, on purpose (decision 4).
- `dashboard`: gains the shell, the project and application pages, the host page's sections, empty states, write
  feedback, the accessibility bar and the check and host forms; the requirement that `/projects` lists everything
  is removed, and four requirements that enumerate writes, gates and token-refused writes are restated, as is the
  host page's ("The host page shows one host's metrics, units, containers, mounts and network posture", one
  section at a time).

## Not in this change

Flipping the API's `writeRequestError` fallback from a 400 that shows the cause to a logged 500: issue #211.

## Prerequisites

`batch/platform` merged to master. `change-password`, planned beside this, MODIFIES the same `dashboard`
requirement "An invitation and a second-factor reset have no equivalent anywhere else" with a
different third write: the second to archive restates it as four writes carrying both scenarios (`tasks.md` 12.3).

## Impact

`internal/hub/web` (templates, `static/app.css`, handlers, `templates.go`, `web.go`) and one method in
`internal/hub`. Bookmarks to `/projects` still work. Tests that assert the text of an
empty table change with the page they cover. `change-password`, planned beside this, adds a form to
`/settings/security`; whichever lands second takes the other's markup.
