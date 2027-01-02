# The dashboard

## Purpose

A server-rendered dashboard, signed in behind a session, is where a person reads the fleet, and, on a growing
surface of pages, does the writes an AI operator either cannot do at all (approving a runbook run, opening a
terminal) or that the API and MCP already do (deploys, domains, databases).

## Requirements

### Requirement: The dashboard is server-rendered and signed in behind a session

The dashboard SHALL be served at `/` behind a session sign-in, rendered as `html/template` pages with uPlot for
charts, both embedded in the binary. `/login` SHALL take an email and a password and set the session cookie — see
the organizations spec for session mechanics. When single sign-on is configured, `/login` SHALL also carry the
plain link `Sign in with single sign-on` to `/login/oidc`; the organizations spec says what that does.

#### Scenario: Signing in
- **WHEN** a user submits a valid email and password to `/login`
- **THEN** the session cookie is set

#### Scenario: The link shows only where single sign-on is configured
- **WHEN** `/login` is requested on a hub with no issuer
- **THEN** the page carries no single sign-on link
- **AND** `/login/oidc` answers 404

### Requirement: Live fragments refresh from an SSE feed of the viewer's organization

Every live fragment SHALL refresh from `GET /ui/stream`, a Server-Sent Events feed of the viewer's organization
behind the same session and organization cookie as every other `/ui/*` route (401 without one, same as
`/ui/*/metrics.json`): an `event: event` frame for each event from the same sink `Emit` writes through, an `event:
sample` frame (`{"host":…,"at":…}`) for each report `Ingest` accepts, and an `event: ping` frame every 25 s so a
proxy in front of the hub does not decide an idle connection is dead.

#### Scenario: A request to /ui/stream without a session
- **WHEN** `GET /ui/stream` arrives without a session and organization cookie
- **THEN** it answers 401

#### Scenario: An idle stream connection
- **WHEN** an `/ui/stream` connection is open and idle
- **THEN** it receives an `event: ping` frame every 25 seconds

### Requirement: A page keeps its fragments live whether or not the stream itself is

A page's inline script SHALL open the stream once, throttle what it triggers to at most once every two seconds, and
fall back to polling every 10 s and retrying the stream every 30 s if it drops and cannot be reopened. At most five
streams SHALL be open per signed-in user at once; a sixth answers 429.

#### Scenario: The stream drops and cannot be reopened
- **WHEN** a page's `/ui/stream` connection drops and cannot be reopened
- **THEN** the page falls back to polling every 10 seconds and retries the stream every 30 seconds

#### Scenario: A sixth stream
- **WHEN** a signed-in user already has five streams open and opens a sixth
- **THEN** it answers 429

### Requirement: The fleet overview page shows every host with its application count

The fleet overview (`/`) SHALL list every host as a row carrying the number of applications its host page lists: the
ones machinator deployed there that the viewer reaches, and the discovered ones. The number SHALL be read for every
host in a constant number of statements.

#### Scenario: A host with discovered applications
- **WHEN** the fleet overview renders a host that has discovered applications
- **THEN** its row counts them, together with the applications machinator deployed there

### Requirement: The host page shows one host's metrics, units, containers, mounts and network posture

One host (`/hosts/{host}`) SHALL show CPU, memory and disk charts over the last hour or day — re-fetched on
the stream's own sample notice for that host, not on a timer — plus its units, its raw containers, each with
its latest CPU, memory, restart count and health (empty where not known, `none` shown as `none`), and mounts,
the latter badged when at the disk threshold, its top processes and listening ports from the last report, its
cleanup schedules, its proxy — whether the hub drives one there, the address it gives a certificate authority,
and the routes it is serving — see the proxy spec — its wildcard domain — see the wildcard-domains spec — its
tunnel, when it has no public address of its own: whether one is attached, what it is reached through (the
Cloudflare credential, or the relay host and the socket its forward lands on) and the names it carries,
read-only, since attaching one is `mach host tunnel attach`, the API and MCP — see the tunnels spec — and one
table of the applications that run on it: the ones machinator deployed, with the project each belongs to and,
for the ones with an instant address on this host, a link to it, and the discovered ones — see the
discovered-applications spec — with how each was found and the containers or the unit it runs as, a unit
linked to its log.

The page SHALL also show the host's compose stacks, with their state and `health`, above its raw containers, with
no verb — see the `compose-stacks` spec; a `health` beside each application and discovered application, and in the
projects page beside each application's name — see the `application-health` spec; and an Engines section listing the
host's engine targets with a chart of each series, a `present` false stretch drawn as a labelled gap, and, for an
owner, admin or operator, a form to set a target and a button to remove one, the URL field a password input never
filled from a stored value, which a viewer sees neither of — see the `engine-metrics` spec.

#### Scenario: The host's charts refresh on its own sample notice
- **WHEN** the stream carries a sample notice for the host the page shows
- **THEN** its CPU, memory and disk charts re-fetch, rather than on a timer

#### Scenario: A mount at the disk threshold
- **WHEN** a mount on the host has crossed the disk threshold
- **THEN** it is badged on the host page

### Requirement: The projects page lists every project's environments, applications, domains and databases

The projects page (`/projects`) SHALL show every project, its environments, the applications in them with their
hosts, tags and variables, every secret reading `<secret>`, each application's git source, base directory and watch
paths where it has them, and its last few deployments with a Deploy and a Roll back button for owner, admin and
operator, its domains with a form to add one and a button to remove one behind the same role, and each
environment's managed databases with the last backup and whether it has been verified, with Back up, Verify and
Restore buttons behind the same gate and no button that destroys a database, followed by the organization's git
sources read-only with the public key each
one's repository has to hold.

Under an application that has previews, has them on, or that the viewer may configure, it SHALL show the previews
(status, address as a link once there is one, last error and, behind the operator gate, a Remove button on an active
one), a form that creates one from a pull request number or from a branch and a label while previews are on, and, for
an owner or an admin, the settings form. Their routes are `POST /applications/{id}/previews`,
`POST /applications/{id}/previews/settings` and `POST /previews/{id}/remove`; each answers by the `Service` call the API
makes and writes the same `action` events, `preview settings of <base> changed by <actor>`, `preview <name> of <base>
created for pull request #<number> by <actor>` (or `for branch <ref>`) and `preview <name> of <base> removal requested
by <actor>`; a refusal the `preview-deployments` spec words is shown as that sentence.

#### Scenario: An owner, admin or operator sees deploy controls
- **WHEN** an owner, admin or operator views the projects page
- **THEN** each application's last few deployments show a Deploy and a Roll back button

### Requirement: The projects page reads its lists in bulk, never one query per application

The projects page SHALL read every application's newest five deployments in one query — ranked per application, so
an application deploying all afternoon cannot crowd a quiet one off the page — and SHALL read every domain, every
database, every recent backup and the organization's tasks in one more query each, grouping all of it in Go like
every other list on it, never a call per application.

#### Scenario: One application deploys all afternoon
- **WHEN** one application on the projects page has deployed repeatedly all afternoon
- **THEN** its deployments are still ranked to five per application, so a quiet application's deployments are not
  crowded off the page

### Requirement: Git sources are a read-only listing, not a form

Git sources on the projects page SHALL be a listing, not a form, for the same reason channels are not: creating one
generates or takes a private key, which `mach source add` and the API do, and no page needs to be the third way.

#### Scenario: Adding a git source
- **WHEN** an operator wants to add a git source
- **THEN** they use `mach source add` or the API, since the projects page offers no form for it

### Requirement: The deployment page shows one deployment's image set and build log

One deployment (`/deployments/{id}`) SHALL show its image set and its whole build log.

#### Scenario: Viewing a deployment
- **WHEN** a deployment page renders
- **THEN** it shows the deployment's image set and its whole build log

### Requirement: The event log and checks pages are read-only listings

The event log (`/events`) SHALL list events. The checks page (`/checks`) SHALL also list every threshold alert
rule, read-only — see the ai-operations spec; there is no editor for alert rules in the dashboard.
The event log page SHALL also list the organization's active
snoozes above the events, read-only, each with its level, host, subject, mode, `until`, `reason`, `min_severity` and
who set it, and under each the alerts it currently holds; adding and removing a snooze is the CLI's, the API's and
MCP's, as with channels.

#### Scenario: The event log page shows a snooze and what it holds
- **WHEN** an active host snooze holds an open `unit_failed` alert and the event log page renders
- **THEN** it lists that snooze with the held alert under it and has no add or remove control

#### Scenario: The checks page lists alert rules read-only
- **WHEN** the checks page renders
- **THEN** it lists every threshold alert rule with no edit control

### Requirement: The status pages, cloud and runbooks pages are cross-referenced capabilities

The dashboard SHALL serve the status pages (`/status-pages`) and each one's editor (`/status-pages/{id}`) — see the
status-pages spec — the cloud page (`/cloud`) with a provision form that carries a placement select (a project, or a
project and an environment), a `Project` column, and a Reboot button beside Delete on a running server
(`POST /cloud/{id}/reboot`, behind `requireOperator`), credentials shown by name and provider only — see the
cloud-provisioning spec — and the runbooks page (`/runbooks`)
with every plan and its steps, the runs waiting for a person — read on their own rather than filtered out of the
history, so one nobody has decided is never pushed off the end of it — and the recent runs with each step's own
output, all visible to anyone signed in, with the Run, Approve and Reject buttons behind `requireOperator` like
every other write — see the ai-operations spec.

#### Scenario: A run waiting for a person is not filtered out of the history
- **WHEN** a runbook run is waiting for a decision
- **THEN** the runbooks page shows it among the recent runs rather than filtering it out

### Requirement: Account and platform pages exist alongside the tenant pages

`/settings/sessions` SHALL show the signed-in user's own sessions — see the organizations spec.
`/settings/security` SHALL show the signed-in user's own second factor and, to an owner, the reset of a
member's — see the organizations spec. `/settings/members` SHALL serve an owner or an admin, who manage project
grants and invitations there, and `/invite/{token}` SHALL serve a person an invitation was sent to, outside the
session — see the `organizations` and `project-access` specs. `/settings/tokens` SHALL list the organization's API
tokens and the OAuth grants among them, and `/oauth/authorize` SHALL serve the consent page of a client asking for
access, behind the session — see the `mcp-oauth` spec. `/admin/stacks` SHALL serve the platform operator alone, and
list the managed Redis databases and Cloudflare tunnels still started with a secret on their command line, each with
one action that re-applies it — see the `secrets-off-argv` spec. `/admin` SHALL serve the platform operator. In the
hosted mode only,
`/signup` and `/settings/billing` SHALL also serve — see the hosted-mode spec. The nav SHALL link to
`/settings/security` beside `/settings/sessions`.

#### Scenario: A signed-in user views their own sessions
- **WHEN** a signed-in user visits `/settings/sessions`
- **THEN** they see their own sessions

#### Scenario: A signed-in user views their own second factor
- **WHEN** a signed-in user visits `/settings/security`
- **THEN** they see whether their second factor is enabled

### Requirement: A disabled organization's pages still render

A disabled organization's pages SHALL all still render, with a banner linking to billing.

#### Scenario: Viewing a page for a disabled organization
- **WHEN** a signed-in user whose organization is disabled visits a dashboard page
- **THEN** the page renders with a banner linking to billing, rather than being blocked

### Requirement: Chart data answers 401 without a session, never a redirect

Chart data SHALL come from `/ui/*` JSON behind the same session as the pages. A request there without a session
SHALL answer 401 rather than redirecting, since a script fetches it.

#### Scenario: A script fetches chart data without a session
- **WHEN** a request to a `/ui/*` JSON endpoint arrives without a session
- **THEN** it answers 401 rather than redirecting to `/login`

### Requirement: The dashboard's tenant writes arrived in a fixed order and every other page is read-only

The status pages editor is the dashboard's first write on tenant data beyond `/settings/sessions`'s one write on the
visitor's own; the deploy and database buttons are the second, the domain form is the third, the settings form and the
task's Run button are the fourth, the cloud page is the fifth, the billing page is the sixth, the runbooks page is the
seventh, the terminal is the eighth — see the web-terminal spec — the members page is the ninth, revoking a token on
`/settings/tokens` is the tenth, and closing an alert on `/alerts` is the eleventh. `/settings/security` writes no
tenant data: like `/settings/sessions`, its writes are on a person's own sign-in, and its one write on another person,
the owner's reset of a member's second factor, is on a row above tenancy and is recorded as an `action` event in the
owner's organization — see the organizations spec. Every other page SHALL be read-only, which is exactly why channels
and routes have no page either: configuring them is a write, and the CLI and the API already do it; a page for them
would only earn its place as the dashboard's write surface grows further.

#### Scenario: Channels and routes have no dashboard page
- **WHEN** an operator wants to configure a channel or a route
- **THEN** they use the CLI or the API, since the dashboard offers no page for either

#### Scenario: The security page is not a tenant write
- **WHEN** a member holding `viewer` enrols a second factor at `/settings/security`
- **THEN** the write is accepted, because it is on their own sign-in and not behind `requireOperator`

### Requirement: The members page is where an owner or an admin manages project access and invitations

`GET /settings/members` SHALL list the organization's members with the grants each holds, a grant being a project
and a role, and the invitations not yet accepted, and SHALL offer four forms, each through `Service` and each
recording an `action` event naming the signed-in person: `POST /settings/members/{user}/projects` grants a role on
a project, `POST /settings/members/{user}/projects/{project}/revoke` revokes a grant,
`POST /settings/members/invitations` creates an invitation and `POST /settings/members/invitations/{id}/revoke`
revokes one. The invitation's answer SHALL show the one-time link once, in a response with
`Cache-Control: no-store`, and above it one sentence on the email: `sent to <email>` when the hub sent it, or
`not sent: <reason>` with the reason one of `no SMTP server configured`, `no public URL configured`,
`daily limit reached` and `delivery failed`, so a link that went nowhere is never mistaken for one that was
delivered. The page and its forms SHALL be for a member holding `owner` or `admin`: any other
member's request SHALL get the dashboard's plain 403, and a user or an invitation of another organization SHALL
get the 404 page. The nav SHALL link to the page for a member who may open it.

The `action` events SHALL carry these messages, the subject being the one the table names:

| Write | Subject | Message |
|---|---|---|
| grant | the project's name | `granted <role> on <project> to <email>` |
| revoke a grant | the project's name | `revoked access to <project> from <email>` |
| invite | the invited email | `invited <email> as <role>`, then `; email sent` or `; email not sent: <reason>` |
| revoke an invitation | the invited email | `invitation for <email> revoked` |
| accept | the invited email | `<email> joined as <role>`, the actor being that email |

#### Scenario: An operator cannot open the members page
- **WHEN** a member holding `operator` requests `/settings/members` or posts to any of its four forms
- **THEN** the dashboard answers its plain 403

#### Scenario: An admin cannot invite an owner
- **WHEN** an admin posts an invitation at the `owner` role
- **THEN** the dashboard answers 403 and no invitation is created

#### Scenario: An invitation says whether its email was sent
- **WHEN** an owner invites an address on a hub with no SMTP server
- **THEN** the page shows `not sent: no SMTP server configured` above the link, and the `action` event ends with
  `; email not sent: no SMTP server configured`

#### Scenario: A grant is recorded with its actor
- **WHEN** an owner grants `viewer` on a project to a member
- **THEN** an `action` event names the owner as actor and carries `granted viewer on <project> to <email>`

### Requirement: Every tenant write sits behind the same operator gate

Every tenant write SHALL sit behind the `requireOperator` gate (billing behind the owner-or-admin one): a viewer
SHALL see no button for a gated write, and a viewer posting anyway SHALL get the dashboard's plain 403.

#### Scenario: A viewer views a page with a gated write
- **WHEN** a viewer views a page that carries a write gated by `requireOperator`
- **THEN** they see no button for it

#### Scenario: A viewer posts a gated write directly
- **WHEN** a viewer posts to an endpoint gated by `requireOperator`
- **THEN** the dashboard answers its plain 403

### Requirement: Runbook approval, a terminal and a second-factor reset have no equivalent anywhere else

Four writes SHALL have no equivalent over the API or MCP, because `Service` itself refuses a token all of them.
Approving a runbook run is one: this page and `mach runbook approve` SHALL be its only doors — and the nav SHALL
carry a badge with how many runs are waiting, since a plan nobody looks at is a plan that never runs — see the
ai-operations spec. Opening a terminal is the second, and it SHALL have no second door at all — see the
web-terminal spec. Resetting a member's second factor is the third: `/settings/security` and
`machinator user reset-two-factor` SHALL be its only doors — see the organizations spec. Creating an invitation
is the fourth: `/settings/members` and `machinator user invite` SHALL be its only doors, since an invitation makes
a person a member and a member may do all three of the others — see the organizations spec.

#### Scenario: The nav shows how many runs are waiting
- **WHEN** one or more runbook runs are `pending_approval`
- **THEN** the nav carries a badge with how many are waiting

#### Scenario: A token cannot reset a second factor
- **WHEN** a token principal, whatever its scopes, asks `Service` to reset a member's second factor
- **THEN** `Service` refuses

### Requirement: The settings form's health-check field is the one place the dashboard takes a command

The settings form's health-check field SHALL be the one place the dashboard takes a command, and it SHALL be split
into an argv on arrival and never re-joined; `extra` SHALL NOT be on the form at all, so a page that cannot show it
cannot erase it either.

#### Scenario: Submitting the health-check field
- **WHEN** the settings form's health-check field is submitted
- **THEN** it is split into an argv on arrival rather than stored and re-joined as a string

### Requirement: Running a task redirects to the event log

Running a task SHALL redirect to the event log rather than back to the page, because that is where the run's own
output landed.

#### Scenario: Running a task from the dashboard
- **WHEN** an operator runs a task from the dashboard
- **THEN** they are redirected to the event log, where the run's own output landed

### Requirement: A tail is a page

Every unit, and every container on a host page that its viewer may read the logs of, SHALL carry a Tail link to
`/hosts/{host}/units/{unit}/tail` (and the
container twin), which starts the follow and renders a scrolling `<pre>` fed by `/ui/stream`'s `event: stream`
frames for that stream: a search box narrows what is already on screen without touching the host, `?match=`
narrows it on the host before it is sent, and Stop lets go of the connection, which ends the stream when nobody
else is watching. A deployment page SHALL do the same with its build log while the deploy is running, which only a
viewer who
reaches the deployment's project may open.

#### Scenario: Stopping a tail
- **WHEN** an operator clicks Stop on a tail page
- **THEN** the connection is let go
- **AND** the stream ends if nobody else is watching it

### Requirement: A tail names its stream on the layout's one stream connection

The page SHALL name its stream on the one `/ui/stream` connection the layout already opens — `?stream=<id>`, which
subscribes and watches in the same request — rather than opening a second, so that connection is the watch and
closing the page is what ends the stream. Stream frames (`event: stream`) SHALL be the one kind not put through the
two-second throttle: a throttle drops updates, and a dropped line is a line nobody ever sees.

#### Scenario: Closing a tail page
- **WHEN** an operator closes a tail page
- **THEN** the `/ui/stream` connection it named the stream on closes
- **AND** the stream ends

#### Scenario: A stream frame arrives during the throttle window
- **WHEN** an `event: stream` frame arrives less than two seconds after the last update was triggered
- **THEN** it is rendered anyway, rather than dropped by the two-second throttle

### Requirement: The host page shows pending updates and a required reboot

The page at `/hosts/{host}` SHALL show the host's `os_updates` when it has one: pending and security update counts, or
`unknown` with the time of the last check while the counts are `null`, and, when a reboot is required, since when and
for which packages. Every time in the updates and reboot rows SHALL be shown in UTC and say so.

#### Scenario: A reboot is required
- **WHEN** the host's `os_updates` has a `reboot_required_since`
- **THEN** its page says a reboot is required since that time and lists the packages

### Requirement: The security page's writes are on a person's sign-in, and the reset has no other door but the CLI

`/settings/security` SHALL show the signed-in person whether their second factor is enabled, how many recovery
codes are unused, and whether this hub requires a second factor. Its writes SHALL be these and no others, each
through `Service`: starting and confirming an enrolment, disabling, replacing, making new recovery codes, and,
for a member holding `owner`, resetting another member's second factor. None of them is a write on tenant data
and none sits behind `requireOperator`: the first five act on the person's own sign-in whatever their role, a
`viewer` included, and the reset is gated on `owner`.

The platform operator SHALL see the page for their own second factor and no member list.

The owner's reset SHALL have no API route and no MCP tool, because `Service` refuses it to a token; the page and
`machinator user reset-two-factor` SHALL be its only doors.

A response that shows a secret or recovery codes SHALL carry `Cache-Control: no-store`, and the page SHALL
never show either again. Every write on the page but the reset SHALL need the current password or, for confirm,
the code of the enrolment the password started, and SHALL count against the per-user attempt limit of the
organizations spec.

#### Scenario: A viewer manages their own second factor
- **WHEN** a member holding `viewer` opens `/settings/security`
- **THEN** they can enrol, and they see no member list

#### Scenario: Only an owner sees the member list
- **WHEN** a member holding `admin` opens `/settings/security`
- **THEN** the page carries no member list and no reset button

#### Scenario: The page never shows a secret again
- **WHEN** a person who has enrolled opens `/settings/security`
- **THEN** it shows that a second factor is enabled and how many recovery codes remain, and no secret and no
  code

### Requirement: Static asset URLs carry the file's hash
Every URL under `/static/` that the dashboard writes SHALL carry `?v=` and the first 12 hex characters of the
SHA-256 of the file the binary embeds, computed once at start. A request whose `v` equals that value SHALL be
answered `Cache-Control: public, max-age=31536000, immutable`; a request with no `v`, or another value, SHALL be
answered `Cache-Control: no-cache`. A template naming a file the binary does not embed SHALL fail to execute.

#### Scenario: A release changes the stylesheet
- **WHEN** a browser that cached the old `app.css` loads a page from a hub whose `app.css` changed
- **THEN** the page names `app.css` with a new `v`, and the browser fetches it

#### Scenario: An old URL
- **WHEN** `/static/app.css` is requested with no `v` or a `v` of another build
- **THEN** it is served with `Cache-Control: no-cache`

### Requirement: A form shows a refusal and never the cause of a failure
The cloud provision form and the status page forms SHALL redraw with the text of a refusal, answering 400, or 502 for
a provider outage, as the `api` spec defines them. Any other failure SHALL answer 500 `internal error` and MUST be
logged with its cause.

#### Scenario: A refused submission
- **WHEN** a status page is saved without a title
- **THEN** the editor is drawn again with a text that says the title is missing

#### Scenario: A failing store
- **WHEN** the database fails while a status page is being saved
- **THEN** the dashboard answers 500 `internal error` and logs the cause

### Requirement: The alerts page lists the open alerts and closes one

`GET /alerts` SHALL list the organization's open alerts, oldest first, each with its kind, its host by name, its
subject, severity, message and the time it opened, and whether a snooze holds it, and SHALL say so when none is open.
The fleet overview's count of open alerts SHALL link to it. Each row SHALL offer a Close button to a member who may
operate, except an alert that waits on a decision. `POST /alerts/{id}/close` SHALL sit behind the operator gate every
tenant write sits behind and SHALL close the alert through `Service`, then return to the page. A refusal SHALL render
the page with the refusal's own text and 409, and an alert of another organization SHALL be the 404 page.

#### Scenario: An operator closes an alert
- **WHEN** an operator presses Close on the alert of a container that is gone
- **THEN** the page returns without that alert, and the event log names the operator

#### Scenario: The problem is still there
- **WHEN** an operator presses Close on the alert of a unit that is still failed
- **THEN** the page says `the problem is still there` and still lists the alert

#### Scenario: A viewer reads the page
- **WHEN** a member holding `viewer` opens `/alerts`
- **THEN** the alerts are listed with no Close button, and a close posted anyway is refused with 403
