## ADDED Requirements

### Requirement: Every signed-in page shares one shell with grouped navigation

Every page behind `requireViewer` SHALL render inside one shell from `layout.html`: a link that skips to the main
content as the first focusable element, one `<nav aria-label="Main">`, one `<main id="main">` and exactly one `<h1>`
naming the page. The navigation SHALL group its links under three headings, `Operate` (Fleet, Events, Checks,
Runbooks), `Deliver` (Projects, Status pages, Cloud) and `Organization` (Members, Tokens, Billing), with Admin apart
from the three for the platform operator, SHALL show a link only to a viewer who may open its page, as today, and
SHALL mark the link of the page's section with `aria-current="page"`: a child page marks its parent's
(`/hosts/{host}` and its tail pages Fleet, `/projects/{project}`, `/applications/{id}` and `/deployments/{id}`
Projects, `/status-pages/{id}` Status pages, `/admin/stacks` Admin). The organization switcher, the viewer's email,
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
linking to `GET /projects/{project}`, followed by the organization's git sources and registries read-only as today.

`GET /projects/{project}` SHALL show one project, addressed by id or name, and one of its environments at a time,
chosen by the query parameter `env` (an environment's name; the first environment when it is absent): that
environment's applications with kind, health, hosts and newest deployment, a Deploy button per application for a
viewer who may operate in the project, and the environment's managed databases with the Back up, Verify and Restore
buttons as today. A project the viewer does not reach, and an `env` the project does not have, SHALL answer 404.

`GET /applications/{id}` SHALL show one application with its source, hosts, Deploy and Roll back, and one section at
a time chosen by the query parameter `tab`, one of `overview` (the default: domains and the newest five
deployments), `deployments`, `variables`, `settings`, `tasks` and `previews`, each holding what the projects page
shows for that application today, every secret reading `<secret>`. An application in a project the viewer does not
reach SHALL answer 404, and a `tab` outside the list SHALL answer the default.

Every existing write on an application (`POST /applications/{id}/deploy`, `/rollback`, `/domains`,
`/domains/{domain}/delete`, `/settings`, `/tasks/{task}/run`, `/previews`, `/previews/settings`,
`POST /previews/{id}/remove`) SHALL keep its path, gate and `Service` call. Its redirect SHALL change from
`/projects` to the application's page, except the task run, which still redirects to the event log.

#### Scenario: A project page shows one environment
- **WHEN** an operator requests `/projects/storefront?env=staging`
- **THEN** the page lists the applications and databases of `staging` only, with links to the other environments

#### Scenario: A project outside the viewer's grants
- **WHEN** a member holding `viewer` with no grant on a project requests its page or one of its applications
- **THEN** the dashboard answers 404

#### Scenario: Adding a domain returns to the application
- **WHEN** an operator posts a valid domain to `/applications/{id}/domains`
- **THEN** the answer is a 303 to `/applications/{id}` and the page shows the domain and a notice

### Requirement: The host page shows one section at a time

`GET /hosts/{host}` SHALL keep its header and its CPU, memory and disk charts on every view, and SHALL show the
rest one section at a time, chosen by the query parameter `tab`: `units` (the default), `containers` (containers,
compose stacks and discovered applications), `applications`, `network` (proxy, tunnel and listening ports),
`storage` (mounts and cleanup schedules), `processes` and `engines`. A `tab` outside the list SHALL answer the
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

The fleet overview SHALL show a numbered list of first steps until all three are done: add a host, create a
project, add a check. Each step SHALL read as done once its own condition holds (the organization has a host, a
project, a check) and SHALL show only the controls its viewer may use. With no host the list replaces the tiles
and the table; with one it sits above them.

#### Scenario: A new organization's fleet overview
- **WHEN** the owner of an organization with no host, project or check requests `/`
- **THEN** the page shows the three steps, none done, and no host table

#### Scenario: A host and nothing else
- **WHEN** the owner of an organization with one host, no project and no check requests `/`
- **THEN** the host table is shown, step 1 reads done and steps 2 and 3 do not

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
redirect and no notice. The writes that are not such a form keep their answers: opening a terminal (200, the
terminal), a terminal's input and close (204), billing checkout (a redirect to the provider), the OAuth consent
decision (a redirect to the client), signing out everywhere or replacing a second factor (a redirect to
`/login`), and switching organization (`POST /organization`, a redirect to the new organization's fleet page with
no notice).

A write that `Service` refuses for what was typed (a 400 today) SHALL re-render the page the form is on, with the
same status, the refusal's message in an element with `role="alert"` linked to its field by `aria-describedby`
where one field is at fault, and every other typed value kept; a password or secret field SHALL come back empty.
A 403 and a 404 SHALL stay the dashboard's plain ones.

#### Scenario: A domain that is not a hostname
- **WHEN** an operator posts the domain `not a host` to `/applications/{id}/domains`
- **THEN** the answer is a 400 that renders the application's page with the message beside the domain field
- **AND** the host, service and port they typed are still in the form

#### Scenario: A write that shows a secret does not redirect
- **WHEN** an owner adds a host
- **THEN** the answer is a 200 page with the token and `Cache-Control: no-store`, not a 303

#### Scenario: An unknown notice key
- **WHEN** a viewer requests `/projects?notice=<script>`
- **THEN** the page renders no notice

### Requirement: A form is never inside a region that refreshes itself

No `<form>` holding an `<input>` a person types or picks in, a `<select>` or a `<textarea>` SHALL be a descendant
of an element that HTMX swaps on a timer or on `machinator:update`, so a refresh never discards what a person is
typing. A form that is one button (Deploy, Restart, Terminal) MAY sit in a live table; its button SHALL carry an
`id` that is stable across refreshes, which is what lets HTMX put the focus back on it after a swap.

#### Scenario: A refresh while typing
- **WHEN** a person has typed half a domain into the add-domain form and the page's live region refreshes
- **THEN** the typed text and the focus are unchanged

#### Scenario: A refresh while a button has the focus
- **WHEN** the keyboard focus is on the Restart button of a unit's row and the live region refreshes
- **THEN** the focus is on that row's Restart button afterwards

### Requirement: A write that destroys or interrupts asks first

Every dashboard control that deletes a record, removes a domain, restores a backup, rolls an application back,
stops or restarts a unit or a container, reboots or deletes a cloud server, or resets a second factor SHALL ask
the person to confirm, naming the object, before the request is sent. With scripts disabled the control SHALL
still work.

#### Scenario: Restoring a backup
- **WHEN** an operator presses Restore beside a backup
- **THEN** a confirmation names the database and the backup's age, and nothing is posted until it is accepted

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

### Requirement: Projects, environments and applications are created, changed and deleted on the dashboard

The dashboard SHALL offer these forms, each a thin handler over the `Service` method named, which keeps its own
guard and writes its own `action` event naming the signed-in person:

| Route | `Service` method | Shown to |
|---|---|---|
| `POST /projects` (`name`, `description`) | `AddProject` | `owner`, `admin` |
| `POST /projects/{project}` (`name`, `description`) | `UpdateProject` | may operate in the project |
| `POST /projects/{project}/delete` | `DeleteProject` | may operate in the project |
| `POST /projects/{project}/environments` (`name`) | `AddEnvironment` | may operate in the project |
| `POST /environments/{id}` (`name`) | `UpdateEnvironment` | may operate in the project |
| `POST /environments/{id}/delete` | `DeleteEnvironment` | may operate in the project |
| `POST /environments/{id}/applications` | `AddApplication` | may operate in the project |
| `POST /applications/{id}` | `UpdateApplication` | may operate in the project |
| `POST /applications/{id}/delete` | `DeleteApplication` | may operate in the project |

The application form SHALL carry the fields `machinator app add` takes, under the same names with `-` written
`_`: `name`, `kind` (one of `compose`, `image`, `static`, `dockerfile`, `buildpack`), `source_ref`, `source_url`,
`source_path`, `hosts` (one checkbox per host of the organization), `source` (a git source), `base_dir`, `watch`,
`dockerfile`, `context`, `build_dir`, `builder`, `registry` and `build_host`. It SHALL add no field and no
validation of its own: what `Service` refuses, the form shows.

`POST /projects` SHALL sit behind the owner-or-admin gate and every other route behind `requireOperator`. Past the
gate the answer is `Service`'s: a project, environment or application of another organization, or in a project the
viewer does not reach, SHALL answer 404 (`store.ErrNotFound`), and one the viewer reaches with a role below
`operator` there SHALL answer 403 (`hub.ErrForbidden`). A name already taken (a project in the organization, an
environment in its project) SHALL answer 400 and re-render the form with `Service`'s sentence, never a 500; that
refusal is `store.ErrNameTaken`, an invalid input (a field, a path, a bound, a scope) is `store.ErrInvalid`, a
write refused because a preview holds the object SHALL answer 409 with its sentence, and any other error no
refusal class names SHALL stay a logged 500 that shows no cause. A rename to a taken name is the same 400 as the
add. A delete SHALL ask
first and SHALL name what goes with it.

#### Scenario: An admin creates a project
- **WHEN** a member holding `admin` posts `name=storefront` to `/projects`
- **THEN** `Service.AddProject` creates it with `production` and `staging`, and the answer is a 303 to its page
- **AND** an `action` event names the admin as actor

#### Scenario: An operator cannot create a project
- **WHEN** a member holding `operator` requests `/projects`, and then posts to it anyway
- **THEN** the page shows no New project control, and the post answers 403

#### Scenario: An operator adds an application
- **WHEN** an operator with a grant on the project posts a name, the kind `dockerfile`, a `source_url` and one host
  to `/environments/{id}/applications`
- **THEN** `Service.AddApplication` creates it and the answer is a 303 to `/applications/{id}`

#### Scenario: A host from another organization
- **WHEN** the application form is posted with a host id that belongs to another organization
- **THEN** `Service` answers not found and no application is written

#### Scenario: A path outside the repository
- **WHEN** an operator posts `base_dir=../x` to `/environments/{id}/applications`
- **THEN** the answer is a 400 that renders the application form with the sentence, never a 500

#### Scenario: A project with a live preview
- **WHEN** an operator renames a project whose application has a live preview
- **THEN** the answer is a 409 with `the application still has previews` on the form

#### Scenario: A project name already taken
- **WHEN** an admin posts the name of an existing project to `/projects`
- **THEN** the answer is a 400 that renders the form with the sentence that the project exists, and nothing is
  written

#### Scenario: Deleting a project asks first
- **WHEN** an operator presses Delete on a project's page
- **THEN** a confirmation names the project and says its environments, applications, tags and variables go with it

### Requirement: Variables are set and deleted on the dashboard

The `variables` section of `GET /applications/{id}` SHALL list the variables that resolve for the application,
each with its scope, and SHALL offer `POST /variables` (`scope`, `scope_id`, `name`, `value`, `secret`,
`build_time`) over `Service.SetVariable` and `POST /variables/{id}/delete` over `Service.DeleteVariable`, both
behind `requireOperator`. The scope choices SHALL be the application, its environment and its project, and the
organization for a viewer `Service` lets write that scope. A secret's value SHALL never be rendered: it reads
`<secret>` in the list, and the form to replace it starts empty. Both forms SHALL carry `application`, the id of the
application whose page they are on; the handler SHALL resolve it through `Service.Application`, a 404 when the
viewer does not reach it, and SHALL redirect to `/applications/{id}?tab=variables`, never to a posted address.
A variable or a scope of another organization, or in a project the viewer does not reach, SHALL answer 404; a
scope the viewer reaches and may not write SHALL answer 403, which for the organization scope is every member
below `admin`.

#### Scenario: An operator sets a secret
- **WHEN** an operator posts `name=API_KEY`, a value and `secret=on` at the application scope
- **THEN** `Service.SetVariable` stores it, the list shows `API_KEY` reading `<secret>`, and the `action` event names
  the variable and not its value

#### Scenario: An operator cannot write the organization scope
- **WHEN** a member holding `operator` posts a variable with `scope=organization`
- **THEN** the dashboard answers 403 and nothing is stored

### Requirement: Units and containers are started, stopped and restarted on the host page

The `units` and `containers` sections of the host page SHALL carry, for a viewer who may operate, a Start, a Stop
and a Restart button per row, each a form behind `requireOperator`:

| Route | `Service` method |
|---|---|
| `POST /hosts/{host}/units/{unit}/start` | `StartUnit` |
| `POST /hosts/{host}/units/{unit}/stop` | `StopUnit` |
| `POST /hosts/{host}/units/{unit}/restart` | `RestartUnit` |
| `POST /hosts/{host}/containers/{container}/start` | `StartContainer` |
| `POST /hosts/{host}/containers/{container}/stop` | `StopContainer` |
| `POST /hosts/{host}/containers/{container}/restart` | `RestartContainer` |

A host of another organization SHALL answer 404. A name `model.ValidName` rejects SHALL answer 400 before anything
is queued. Stop and Restart SHALL ask first. The
answer SHALL be a 303 back to the section with a notice when the command reports `ok`, and the section re-rendered
with the command's error and output when it does not. The `action` event is `Service`'s, as over the API.

#### Scenario: An operator restarts a failed unit
- **WHEN** an operator confirms Restart beside `backup.service` on `web-2`
- **THEN** `Service.RestartUnit` queues the command and an `action` event names the operator and the unit

#### Scenario: A viewer sees no buttons
- **WHEN** a member holding `viewer` requests the host page, and then posts a restart anyway
- **THEN** the rows carry no Start, Stop or Restart, and the post answers the plain 403

#### Scenario: An offline host
- **WHEN** an operator restarts a container on a host that is offline
- **THEN** the section is re-rendered with the error `Service` returned and no notice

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

### Requirement: The projects page reads its lists in bulk, never one query per application

The projects page, the project page and the application page SHALL each read what they list in bulk: the newest
five deployments per application in one query — ranked per application, so an application deploying all afternoon
cannot crowd a quiet one off the page — and every domain, every database, every recent backup and the tasks in one
more query each, grouping all of it in Go like every other list, never a call per application. The number of
queries a page runs SHALL NOT grow with the number of projects, environments or applications it lists.

#### Scenario: One application deploys all afternoon
- **WHEN** one application on a project's page has deployed repeatedly all afternoon
- **THEN** its deployments are still ranked to five per application, so a quiet application's deployments are not
  crowded off the page

#### Scenario: Twenty projects
- **WHEN** `/projects` renders for an organization with twenty projects
- **THEN** it runs the same number of queries as for an organization with two

### Requirement: The dashboard's tenant writes arrived in a fixed order and every other page is read-only

The status pages editor is the dashboard's first write on tenant data beyond `/settings/sessions`'s one write on
the visitor's own; the deploy and database buttons are the second, the domain form is the third, the settings form
and the task's Run button are the fourth, the cloud page is the fifth, the billing page is the sixth, the runbooks
page is the seventh, the terminal is the eighth — see the web-terminal spec — the members page is the ninth, and
revoking a token on `/settings/tokens` is the tenth. The project, environment and application forms are the
eleventh, the variable form is the twelfth, the unit and container buttons are the thirteenth, the check form is
the fourteenth and the host form is the fifteenth. `/settings/security` writes no tenant data: like
`/settings/sessions`, its writes are on a person's own sign-in, and its one write on another person, the owner's
reset of a member's second factor, is on a row above tenancy and is recorded as an `action` event in the owner's
organization — see the organizations spec. Every other page SHALL be read-only: channels, routes, alert rules,
snoozes, git sources, registries, storage targets, runbook definitions and API tokens have no form, and the CLI
and the API already write them; each earns a page in a change of its own.

#### Scenario: Channels and routes have no dashboard page
- **WHEN** an operator wants to configure a channel or a route
- **THEN** they use the CLI or the API, since the dashboard offers no page for either

#### Scenario: The security page is not a tenant write
- **WHEN** a member holding `viewer` enrols a second factor at `/settings/security`
- **THEN** the write is accepted, because it is on their own sign-in and not behind `requireOperator`

### Requirement: Every tenant write sits behind the same operator gate

Every tenant write SHALL sit behind the `requireOperator` gate, except billing, creating a project
(`POST /projects`) and adding a host (`POST /hosts`), which sit behind the owner-or-admin one, and the four writes
under `/settings/members`, which sit behind `requireManager`; the preview routes and revoking a token on
`/settings/tokens` are gated by `Service` alone. A viewer SHALL see no button for
a gated write, a member below `admin` SHALL see none for an owner-or-admin write, and either posting anyway SHALL
get the dashboard's plain 403.

#### Scenario: A viewer views a page with a gated write
- **WHEN** a viewer views a page that carries a write gated by `requireOperator`
- **THEN** they see no button for it

#### Scenario: A viewer posts a gated write directly
- **WHEN** a viewer posts to an endpoint gated by `requireOperator`
- **THEN** the dashboard answers its plain 403

#### Scenario: An operator posts an owner-or-admin write
- **WHEN** a member holding `operator` posts to `/projects` or `/hosts`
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

### Requirement: Runbook approval, a terminal and a second-factor reset have no equivalent anywhere else

Five writes SHALL have no equivalent over the API or MCP, because `Service` itself refuses a token all of them.
Approving a runbook run is one: this page and `mach runbook approve` SHALL be its only doors — and the nav SHALL
carry a badge with how many runs are waiting, since a plan nobody looks at is a plan that never runs — see the
ai-operations spec. Opening a terminal is the second, and it SHALL have no second door at all — see the
web-terminal spec. Resetting a member's second factor is the third: `/settings/security` and
`machinator user reset-two-factor` SHALL be its only doors — see the organizations spec. Creating an invitation
is the fourth: `/settings/members` and `machinator user invite` SHALL be its only doors, since an invitation makes
a person a member and a member may do all three of the others — see the organizations spec. Registering an agent host
by name is the fifth: `POST /hosts` and `machinator host add` SHALL be its only doors until a change of its own
gives it a route and a tool. Cloud provisioning (`POST /api/cloud/servers`) also adds a host, with the server it
creates, and is not this write.

#### Scenario: The nav shows how many runs are waiting
- **WHEN** one or more runbook runs are `pending_approval`
- **THEN** the nav carries a badge with how many are waiting

#### Scenario: A token cannot reset a second factor
- **WHEN** a token principal, whatever its scopes, asks `Service` to reset a member's second factor
- **THEN** `Service` refuses

#### Scenario: A token cannot register an agent host by name
- **WHEN** a token principal with the `act` scope asks `Service.AddHost` to register an agent host
- **THEN** `Service` refuses

### Requirement: The host page shows one host's metrics, units, containers, mounts and network posture

One host (`/hosts/{host}`) SHALL show CPU, memory and disk charts over the last hour or day — re-fetched on the
stream's own sample notice for that host, not on a timer — plus its units, the applications an existing deployment
tool already manages on it grouped from their labels — see the discovered-applications spec — above its raw
containers, each with its latest CPU, memory, restart count and health (empty where not known, `none` shown as
`none`), and mounts, the latter badged when at the disk
threshold, its top processes and listening ports from the last report, its cleanup schedules, its proxy — whether
the hub drives one there, the address it gives a certificate authority, and the routes it is serving — see the
proxy spec — its wildcard domain — see the wildcard-domains spec — its tunnel, when it has no public address of
its own: whether one is attached, what it is reached through (the Cloudflare credential, or the relay host and
the socket its forward lands on) and the names it carries, read-only, since attaching one is `mach host tunnel
attach`, the API and MCP — see the tunnels spec — and the applications that run on it with the project each
belongs to and, for the ones with an instant address on this host, a link to it. It SHALL show these one section
at a time, chosen by the query parameter `tab` — see "The host page shows one section at a time".

The page SHALL also show the host's compose stacks, with their state and `health`, above its raw containers, with
no verb — see the `compose-stacks` spec; a `health` beside each application and discovered application, and on the
project and application pages beside each application's name — see the `application-health` spec; and an Engines
section listing the host's engine targets with a chart of each series, a `present` false stretch drawn as a
labelled gap, and, for an owner, admin or operator, a form to set a target and a button to remove one, the URL
field a password input never filled from a stored value, which a viewer sees neither of — see the
`engine-metrics` spec.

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

### Requirement: The projects page lists every project's environments, applications, domains and databases

**Reason**: one page that lists every project, environment, application, domain, deployment, setting, task,
variable and database of an organization, with every form inline, is the usability problem this change exists to
fix.

**Migration**: `GET /projects` stays and becomes the list of projects. Everything the old page showed is on
`GET /projects/{project}` and `GET /applications/{id}` ("A project has a page and an application has a page"),
behind the same roles, and every write keeps its path.
