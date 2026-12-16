# Status pages

## Purpose

A status page is a public, unauthenticated view of a curated set of checks, so an organization can share uptime
with visitors who hold no credentials for anything else in the dashboard.

## Requirements

### Requirement: A status page is public and unauthenticated

A status page SHALL be served at `/status/{slug}` by `internal/hub/web`, outside the dashboard's session gate,
registered directly on its outer mux rather than on the sub-mux `requireViewer` wraps. A disabled page and an
unknown slug SHALL both answer a plain 404, so a visitor cannot tell one from the other. `Cache-Control: public,
max-age=30` SHALL be set on every response, page and JSON alike.

#### Scenario: A disabled page
- **WHEN** a visitor requests a status page that has been disabled
- **THEN** it answers the same plain 404 an unknown slug would

#### Scenario: An unknown slug
- **WHEN** a visitor requests `/status/{slug}` for a slug that does not exist
- **THEN** it answers a plain 404

### Requirement: The status page shows an overall line and one row per check

The page SHALL show the page's title and description, an overall line ("all systems operational" or "N of M checks
failing"), and one row per check in the order it lists them: the check's name, its current state from the latest
result, a 90-day bar — one cell per day, aggregated per day in SQL with `date_trunc('day', at, 'UTC')`, green when
every probe that day succeeded, amber when at least half did, red when most failed, grey when the check has no data
that day — its uptime percent over the trailing 30 and 90 days, and its latest latency. The live region SHALL
refresh over HTMX every 60 s, and the page SHALL share the dashboard's stylesheet but not its nav: a status page is
reached by anyone with its slug, and the nav's links lead to pages a visitor holds no credentials for.

#### Scenario: A day with no data
- **WHEN** a check has no data for a given day in its 90-day bar
- **THEN** that day's cell is grey

#### Scenario: Most probes failed on a day
- **WHEN** most of a check's probes on a given day failed
- **THEN** that day's cell is red

#### Scenario: At least half the probes succeeded on a day
- **WHEN** at least half of a check's probes on a given day succeeded, but not all
- **THEN** that day's cell is amber

### Requirement: A machine-readable JSON view answers the same content

`GET /status/{slug}.json` SHALL be served by the same handler as the HTML page (`{slug}` is one path segment either
way, so a JSON request arrives with `.json` still on the end of it, and the handler tells the two apart by that
suffix), and SHALL answer the same content shaped for a machine: title, description, `operational`, and one object
per check with `name`, `up`, `known` (false for a check that has never run, in which case `up` carries no meaning),
`days` (`date`, `status`), `uptime_30d`, `uptime_90d` and `latency_ms`.

#### Scenario: A check that has never run
- **WHEN** the JSON view includes a check that has never run
- **THEN** its `known` is `false` and its `up` carries no meaning

### Requirement: The public view is assembled through one cross-organization lookup and then scoped again

`hub.Service.StatusPageView` SHALL assemble the page from `Store.Across().StatusPageBySlugAcrossOrganizations` — a
slug carries no organization, so this is the one cross-organization read the public path needs — and then, through
`Store.Org(page.OrgID)`, the same org-scoped `CheckByID`, `LatestCheckResult`, `DailyCheckSummary` and
`UptimePercent` the checks page and the API already read through: the bypass is that one lookup, and everything
after it is scoped again.

`DailyCheckSummary(checkID, days)` SHALL return a check's probes bucketed by day for the trailing `days` calendar
days, oldest first, a day with no probes simply absent from the result. `UptimePercent(checkID, since)` SHALL
return the share of probes since `since` that succeeded, 0 to 100, and SHALL read a check with no probes at all as
100 — nothing is recorded as down.

#### Scenario: A check with no probes at all
- **WHEN** `UptimePercent` is asked about a check with no probes at all
- **THEN** it returns 100, since nothing is recorded as down

#### Scenario: A day with no probes in the daily summary
- **WHEN** `DailyCheckSummary` covers a day with no probes
- **THEN** that day is simply absent from the result

### Requirement: Status pages are managed through the API, MCP, the CLI and the dashboard editor

Status pages SHALL be managed through `GET/POST/PUT/DELETE /api/status-pages`, `list_status_pages` over MCP
(read-only: creating and editing a page is not something an AI agent needs to do unattended), `machinator
status-page` — see the cli spec — and the dashboard's own editor. The checks page SHALL link every status page so
an operator can reach what visitors see.

#### Scenario: An AI agent lists status pages
- **WHEN** an MCP client calls `list_status_pages`
- **THEN** it reads the organization's status pages
- **AND** no MCP tool exists to create, edit or delete one

### Requirement: The dashboard editor lists and edits a page's checks as an ordered list

The dashboard's editor SHALL be `GET /status-pages`, the organization's pages with a "New page" form, and `GET
/status-pages/{id}`, one page's slug, title, description and its checks as an ordered list, with the organization's
other checks addable. Reordering SHALL work two ways over the same form: native HTML5 drag-and-drop, a few lines of
inline JavaScript in `statuspage-editor.html`, and move-up/move-down buttons that submit without it. Every submit —
Save, a move, an add or a remove — SHALL post the whole form, including the checks in their current order,
straight through `hub.Service.UpdateStatusPage`; there SHALL be no unsaved, client-only state to lose.

#### Scenario: Reordering without JavaScript
- **WHEN** an operator reorders a page's checks using the move-up or move-down buttons
- **THEN** the reorder submits without relying on JavaScript

#### Scenario: A move submits the whole form
- **WHEN** an operator submits a move, an add or a remove on the editor
- **THEN** the whole form, including the checks in their current order, posts through `hub.Service.UpdateStatusPage`

### Requirement: The editor's handlers reuse exactly the Service calls the API uses

Every handler SHALL read and write through exactly the `Service` calls `internal/hub/api`'s own handlers use —
`AddStatusPage`, `UpdateStatusPage`, `DeleteStatusPage` and the new `StatusPage` (a single org-scoped lookup by id,
the read the API never needed) — so a page held by another organization SHALL be 404 there exactly as it is
everywhere else, and every write's action event SHALL be the one `Service` already writes, not a second one.

#### Scenario: A page held by another organization
- **WHEN** an operator's editor requests a status page held by another organization
- **THEN** it answers 404, exactly as the API would

### Requirement: Only owner, admin and operator may write a status page; a viewer may only look

Status pages introduce roles on the dashboard for the first time. Owner, admin and operator SHALL be able to
create, edit and delete a status page; viewer SHALL be able only to look. A viewer's list and editor SHALL render
with no form at all rather than a disabled one, and a write attempted
anyway — `POST /status-pages`, `POST /status-pages/{id}` or its `/delete` — SHALL answer the dashboard's plain 403,
from a `requireOperator` gate next to `requireViewer` in `internal/hub/web/auth.go`, reusable by whatever the
dashboard changes next. The platform operator SHALL be a member of no organization, so `/status-pages` SHALL be as
empty for it as every other page.

#### Scenario: A viewer views the editor
- **WHEN** a viewer opens the status pages list or a page's editor
- **THEN** it renders with no form at all, rather than a disabled one

#### Scenario: A viewer posts a write anyway
- **WHEN** a viewer posts to `POST /status-pages`, `POST /status-pages/{id}` or its `/delete`
- **THEN** the dashboard answers its plain 403

#### Scenario: The platform operator views status pages
- **WHEN** the platform operator visits `/status-pages`
- **THEN** it is empty, since the platform operator is a member of no organization
