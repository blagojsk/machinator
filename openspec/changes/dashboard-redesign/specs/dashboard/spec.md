## ADDED Requirements

### Requirement: Every signed-in page shares one shell with grouped navigation

Every page behind `requireViewer` SHALL render inside one shell from `layout.html`: a link that skips to the main
content as the first focusable element, one `<nav aria-label="Main">`, one `<main id="main">` and exactly one `<h1>`
naming the page. The navigation SHALL group its links under three headings, `Operate` (Fleet, Alerts, Events,
Checks), `Applications` (Projects, Status pages) and `Organization` (Members, Tokens, Billing), with Admin apart
from the three for the platform operator, SHALL show a link only to a viewer who may open its page, as today, and
SHALL mark the link of the page's section with `aria-current="page"`: a child page marks its parent's
(`/hosts/{host}` and its tail pages Fleet, `/projects/{project}` and `/applications/{id}`
Projects, `/status-pages/{id}` Status pages). The organization switcher, the viewer's email,
Security, Sessions and Sign out SHALL be reachable from every page. Below a viewport width of 768 CSS pixels the
navigation SHALL collapse behind one control that works with scripts disabled.

The pages outside the gate (`/login`, `/signup`, `/invite/{token}`, the two-factor pages) and the public status
page SHALL keep a shell with no navigation.

#### Scenario: The current page is marked
- **WHEN** a signed-in viewer requests `/events`
- **THEN** the response carries one `<h1>`, and the Events link is the only one with `aria-current="page"`

#### Scenario: A child page marks its section
- **WHEN** a signed-in viewer requests a host's unit tail page
- **THEN** the Fleet link carries `aria-current="page"` and no other does

#### Scenario: A viewer below admin sees no Members link
- **WHEN** a member holding `operator` requests any page
- **THEN** the navigation carries no link to `/settings/members`

#### Scenario: The navigation on a narrow screen
- **WHEN** a page is shown at 375 CSS pixels wide with scripts disabled
- **THEN** the navigation is collapsed behind one control, and opening it shows every link

### Requirement: A project has a page and an application has a page

`GET /projects` SHALL list the organization's projects the viewer reaches, one row or card each, with its
description, tags, the number of environments and applications, and the worst health among its applications, each
linking to `GET /projects/{project}`.

`GET /projects/{project}` SHALL show one project, addressed by id or name, and one of its environments at a time,
chosen by the query parameter `env` (an environment's name; the first environment when it is absent): that
environment's applications with kind, health and hosts. A project the viewer does not reach, and an `env` the project
does not have, SHALL answer 404.

`GET /applications/{id}` SHALL show one application with its kind, health, hosts, tags and bound checks. An application
in a project the viewer does not reach SHALL answer 404. All three pages SHALL be read-only (`projects` spec).

#### Scenario: A project page shows one environment
- **WHEN** an operator requests `/projects/storefront?env=staging`
- **THEN** the page lists the applications of `staging` only, with links to the other environments

#### Scenario: A project outside the viewer's grants
- **WHEN** a member holding `viewer` with no grant on a project requests its page or one of its applications
- **THEN** the dashboard answers 404

### Requirement: The host page shows one section at a time

`GET /hosts/{host}` SHALL keep its header and its CPU, memory and disk charts on every view, and SHALL show the
rest one section at a time, chosen by the query parameter `tab`: `units` (the default), `containers` (containers,
compose stacks and discovered applications), `applications`, `network` (listening ports),
`storage` (mounts) and `processes`. A `tab` outside the list SHALL answer the
default. The page SHALL read only what the chosen section shows, and its live refresh SHALL re-fetch the same
section.

#### Scenario: The containers section
- **WHEN** a viewer requests `/hosts/web-1?tab=containers`
- **THEN** the page shows the host's header, charts, containers, stacks and discovered applications
- **AND** it does not list units, mounts or processes

### Requirement: An empty list says what belongs there and how to add it

A list with nothing in it SHALL show a sentence that names what the list holds and, where the viewer may add one
from the dashboard, the control that adds it; where only the CLI, the API or MCP adds one, it SHALL name the
command. It SHALL NOT show a table with headers and one cell of grey text.

The fleet overview SHALL show a numbered list of first steps until both are done: add a host, add a
check. Each step SHALL read as done once its own condition holds (the organization has a host, a check) and SHALL show
only the controls its viewer may use. With no host the list replaces the tiles and the table; with one it sits above
them.

#### Scenario: A new organization's fleet overview
- **WHEN** the owner of an organization with no host and no check requests `/`
- **THEN** the page shows the two steps, none done, and no host table

#### Scenario: A host and nothing else
- **WHEN** the owner of an organization with one host and no check requests `/`
- **THEN** the host table is shown, step 1 reads done and step 2 does not

#### Scenario: A viewer in a new organization
- **WHEN** a member holding `viewer` requests `/` in an organization with no host
- **THEN** the steps are shown with no form and no button

### Requirement: A write answers on the page it was made from

A dashboard form write whose result is a dashboard page SHALL, when it succeeds, answer 303 to that page, with the
query parameter
`notice` carrying a key from a fixed list in `internal/hub/web`; the page SHALL render that key's sentence in an
element with `role="status"`, and SHALL ignore a key that is not on the list. No text from the request SHALL be
rendered as a notice. A write whose answer shows a secret once (a new host's token, an enrolment's secret and
recovery codes, an invitation's link) SHALL instead answer 200 with that page, `Cache-Control: no-store` and no
redirect and no notice. The writes that are not such a form keep their answers: billing checkout (a redirect to the
provider), the OAuth consent decision (a redirect to the client), signing out everywhere or replacing a second factor (a
redirect to `/login`), and switching organization (`POST /organization`, a redirect to the new organization's fleet page
with no notice).

A write that `Service` refuses for what was typed (a 400 today) SHALL re-render the page the form is on, with the
same status, the refusal's message in an element with `role="alert"` linked to its field by `aria-describedby`
where one field is at fault, and every other typed value kept; a password or secret field SHALL come back empty.
A 403 and a 404 SHALL stay the dashboard's plain ones.

#### Scenario: A check without a url
- **WHEN** an operator posts a check with a name and an empty `url` to `/checks`
- **THEN** the answer is a 400 that renders the checks page with the message beside the url field
- **AND** the name and the intervals they typed are still in the form

#### Scenario: A write that shows a secret does not redirect
- **WHEN** an owner adds a host
- **THEN** the answer is a 200 page with the token and `Cache-Control: no-store`, not a 303

#### Scenario: An unknown notice key
- **WHEN** a viewer requests `/projects?notice=<script>`
- **THEN** the page renders no notice

### Requirement: A form is never inside a region that refreshes itself

No `<form>` holding an `<input>` a person types or picks in, a `<select>` or a `<textarea>` SHALL be a descendant
of an element that HTMX swaps on a timer or on `machinator:update`, so a refresh never discards what a person is
typing. A form that is one button (Delete beside a check) MAY sit in a live table; its button SHALL carry an
`id` that is stable across refreshes, which is what lets HTMX put the focus back on it after a swap.

#### Scenario: A refresh while typing
- **WHEN** a person has typed half a url into the add-check form and the page's live region refreshes
- **THEN** the typed text and the focus are unchanged

#### Scenario: A refresh while a button has the focus
- **WHEN** the keyboard focus is on the Delete button of a check's row and the live region refreshes
- **THEN** the focus is on that row's Delete button afterwards

### Requirement: A write that destroys asks first

Every dashboard control that deletes a record, revokes a token, a grant or an invitation, signs out everywhere or
resets a second factor SHALL ask the person to confirm, naming the object, before the request is sent. With scripts
disabled the control SHALL still work.

#### Scenario: Revoking a token
- **WHEN** a person presses Revoke beside a token
- **THEN** a confirmation names the token, and nothing is posted until it is accepted

### Requirement: The dashboard meets WCAG 2.1 level AA

Every dashboard page SHALL meet WCAG 2.1 level AA, in the light and in the dark palette. In particular:

| Criterion | What the dashboard does |
|---|---|
| 1.3.1 | every input has a `<label>`; every data table has `<th scope>`; headings descend without skipping |
| 1.4.1 | a state is never colour alone: a badge carries a word, and a glyph where two states share a hue |
| 1.4.3, 1.4.11 | text contrasts at 4.5:1 or more with its background, and a control's border or focus ring at 3:1 |
| 1.4.10 | at 320 CSS pixels wide nothing scrolls sideways except a table inside its own scrolling wrapper |
| 2.1.1 | every control is reached and worked with the keyboard, the tabs and the collapsed navigation included |
| 2.4.1, 2.4.7 | a skip link is first, and the focused element always shows a visible ring |
| 3.3.1, 3.3.2 | an error is text beside its field, and a required field says so in its label |
| 4.1.3 | a notice has `role="status"` and an error `role="alert"`; a live refresh leaves the focus where it was |

A chart SHALL have its newest value as text beside it. Motion SHALL stop under `prefers-reduced-motion: reduce`.

#### Scenario: Contrast of the palette
- **WHEN** the colour tokens of `app.css` are paired as the components pair them, in either palette
- **THEN** every text pair measures 4.5:1 or more and every control pair 3:1 or more

#### Scenario: A badge without colour
- **WHEN** the fleet overview is read with colours removed
- **THEN** an offline host still reads `offline`

### Requirement: A host is added on the fleet overview

The fleet overview SHALL offer `POST /hosts` (`name`) to a member holding `owner` or `admin`, behind the
owner-or-admin gate, over `Service.AddHost`, a new method that takes the viewer's principal, refuses a member
below `admin` and every token, calls the same `OrgStore.AddHost` that `machinator host add` calls, and records an
`action` event naming the actor and the host. The answer SHALL be a page with `Cache-Control: no-store` that shows
the host token exactly once, with the command that starts the agent with it. The token SHALL be stored as its
SHA-256 only, as today. A name `model.ValidName` rejects SHALL answer 400, a name the organization already has SHALL
answer 400 with
`Service`'s sentence on the form, and an organization at its plan's `host_limit` SHALL get the plan-limit
message on the form with status 402.

A host belongs to the organization of the session that added it and to no other. The form SHALL add an agent
host only. An SSH host stays `machinator host add --ssh`, which needs a key file on
the hub.

#### Scenario: An owner adds the first host
- **WHEN** the owner of an organization with no host posts `name=web-1` to `/hosts`
- **THEN** the response shows the token once and carries `Cache-Control: no-store`
- **AND** the stored row holds the token's SHA-256, and an `action` event names the owner and `web-1`

#### Scenario: An operator cannot add a host
- **WHEN** a member holding `operator` posts to `/hosts`
- **THEN** the dashboard answers 403 and no host is written

#### Scenario: A host name already taken
- **WHEN** an owner posts the name of an existing host to `/hosts`
- **THEN** the answer is a 400 that renders the form with the sentence that the host exists, and no host is written

#### Scenario: The plan's host limit
- **WHEN** an owner on a hosted hub whose organization is at its `host_limit` posts to `/hosts`
- **THEN** the answer is a 402 that renders the form with the plan-limit message, and no host is written

## MODIFIED Requirements

### Requirement: The projects page lists in bulk, never one query per application

The projects page, the project page and the application page SHALL each read the projects, environments, applications,
hosts and tags they show in one list each, grouping all of it in Go like every other list, never a call per
application. The number of queries a page runs SHALL NOT grow with the number of projects, environments or applications
it lists.

#### Scenario: An organization with many applications
- **WHEN** the projects page renders for an organization with many applications
- **THEN** it asks `Service` for each of the five lists once

#### Scenario: Twenty projects
- **WHEN** `/projects` renders for an organization with twenty projects
- **THEN** it runs the same number of queries as for an organization with two

### Requirement: The dashboard's tenant writes arrived in a fixed order and every other page is read-only

The status pages editor is the dashboard's first write on tenant data beyond `/settings/sessions`'s one write on
the visitor's own; the billing page is the second, the members page is the third, revoking a token on
`/settings/tokens` is the fourth, closing an alert on `/alerts` is the fifth, the check form is the sixth and the host
form is the seventh. `/settings/security` writes no tenant data: like
`/settings/sessions`, its writes are on a person's own sign-in, and its one write on another person, the owner's
reset of a member's second factor, is on a row above tenancy and is recorded as an `action` event in the owner's
organization — see the organizations spec. Every other page SHALL be read-only: channels, routes, alert rules,
snoozes and API tokens have no form, and the CLI
and the API already write them; each earns a page in a change of its own.

#### Scenario: Channels and routes have no dashboard page
- **WHEN** an operator wants to configure a channel or a route
- **THEN** they use the CLI or the API, since the dashboard offers no page for either

#### Scenario: The security page is not a tenant write
- **WHEN** a member holding `viewer` enrols a second factor at `/settings/security`
- **THEN** the write is accepted, because it is on their own sign-in and not behind `requireOperator`

### Requirement: Every tenant write sits behind the same operator gate

Every tenant write SHALL sit behind the `requireOperator` gate, except billing and adding a host
(`POST /hosts`), which sit behind the owner-or-admin one, and the four writes
under `/settings/members`, which sit behind `requireManager`; revoking a token on
`/settings/tokens` is gated by `Service` alone. A viewer SHALL see no button for
a gated write, a member below `admin` SHALL see none for an owner-or-admin write, and either posting anyway SHALL
get the dashboard's plain 403.

#### Scenario: A viewer views a page with a gated write
- **WHEN** a viewer views a page that carries a write gated by `requireOperator`
- **THEN** they see no button for it

#### Scenario: A viewer posts a gated write directly
- **WHEN** a viewer posts to an endpoint gated by `requireOperator`
- **THEN** the dashboard answers its plain 403

#### Scenario: An operator posts an owner-or-admin write
- **WHEN** a member holding `operator` posts to `/hosts`
- **THEN** the dashboard answers its plain 403

### Requirement: The event log is a read-only listing and the checks page adds and deletes checks

The event log (`/events`) SHALL list events. The checks page (`/checks`) SHALL also list every threshold alert
rule, read-only — see the ai-operations spec; there is no editor for alert rules in the dashboard.
The event log page SHALL also list the organization's active
snoozes above the events, read-only, each with its level, host, subject, mode, `until`, `reason`, `min_severity` and
who set it, and under each the alerts it currently holds; adding and removing a snooze is the CLI's, the API's and
MCP's, as with channels.

The checks page SHALL offer, behind `requireOperator`, `POST /checks` (`name`, `url`, `interval_seconds`,
`timeout_seconds`, `expect_status`, and `application`, an application id or empty) over `Service.AddCheck` and
`POST /checks/{id}/delete` over `Service.DeleteCheck`, which asks first. Both SHALL redirect to `/checks`, and each
`action` event is `Service`'s. A check, or an `application`, of another organization SHALL answer 404.

#### Scenario: The event log page shows a snooze and what it holds
- **WHEN** an active host snooze holds an open `unit_failed` alert and the event log page renders
- **THEN** it lists that snooze with the held alert under it and has no add or remove control

#### Scenario: The checks page lists alert rules read-only
- **WHEN** the checks page renders
- **THEN** it lists every threshold alert rule with no edit control

#### Scenario: An operator adds a check
- **WHEN** an operator posts `name=shop-home` and `url=https://shop.example.com/` to `/checks`
- **THEN** `Service.AddCheck` stores it, the answer is a 303 to `/checks`, and an `action` event names the operator

#### Scenario: A check bound to another organization's application
- **WHEN** an operator posts a check whose `application` is the id of an application in another organization
- **THEN** the dashboard answers 404 and no check is stored

### Requirement: An invitation and a second-factor reset have no equivalent anywhere else

Three writes SHALL have no equivalent over the API or MCP, because `Service` itself refuses a token all of them.
Resetting a member's second factor is one: `/settings/security` and `machinator user reset-two-factor` SHALL be its only
doors. Creating an invitation is the second: `/settings/members` and `machinator user invite` SHALL be its only doors,
since an invitation makes a person a member, and an owner may reset a second factor — see the organizations spec for
both. Registering an agent host by name is the third: `POST /hosts` and `machinator host add` SHALL be its only doors
until a change of its own gives it a route and a tool.

#### Scenario: A token cannot reset a second factor
- **WHEN** a token principal, whatever its scopes, asks `Service` to reset a member's second factor
- **THEN** `Service` refuses

#### Scenario: A token cannot register an agent host by name
- **WHEN** a token principal with the `act` scope asks `Service.AddHost` to register an agent host
- **THEN** `Service` refuses

### Requirement: The host page shows one host's metrics, units, containers, mounts and network posture

One host (`/hosts/{host}`) SHALL show CPU, memory and disk charts over the last hour or day — re-fetched on
the stream's own sample notice for that host, not on a timer — plus its units, its raw containers, each with
its latest CPU, memory, restart count and health (empty where not known, `none` shown as `none`), and mounts,
the latter badged when at the disk threshold, its top processes and listening ports from the last report, and one
table of the applications that run on it: the ones an earlier release deployed, with the project each belongs to, and
the discovered ones — see the discovered-applications spec — with how each was found and the containers or the unit
it runs as, a unit linked to its log. It SHALL show these one section at a time, chosen by the query parameter `tab` —
see "The host page shows one section at a time".

The page SHALL also show the host's compose stacks, with their owner, state and `health`, above its raw containers, with
no verb — see the `compose-stacks` spec; and a `health` beside each application and discovered application, and on
the project and application pages beside each application's name — see the `application-health` spec.

#### Scenario: The host's charts refresh on its own sample notice
- **WHEN** the stream carries a sample notice for the host the page shows
- **THEN** its CPU, memory and disk charts re-fetch, rather than on a timer

#### Scenario: A mount at the disk threshold
- **WHEN** a mount on the host has crossed the disk threshold
- **THEN** it is badged on the host page

## RENAMED Requirements

- FROM: `### Requirement: The event log and checks pages are read-only listings`
- TO: `### Requirement: The event log is a read-only listing and the checks page adds and deletes checks`

## REMOVED Requirements

### Requirement: The projects page lists every project's environments and applications

**Reason**: one page that lists every project, environment and application of an organization is hard to read.

**Migration**: `GET /projects` stays and becomes the list of projects. Everything the old page showed is on
`GET /projects/{project}` and `GET /applications/{id}` ("A project has a page and an application has a page"),
behind the same roles.
