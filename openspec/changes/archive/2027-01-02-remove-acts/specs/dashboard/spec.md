## ADDED Requirements

### Requirement: The projects page lists every project's environments and applications

The projects page (`/projects`) SHALL show every project the viewer reaches with its description, its environments, and
the applications in them with their kind, `health` and hosts, and the tags of each. It SHALL be read-only: a project,
an environment or an application is removed with the CLI, the API or MCP, and none can be added or changed.

#### Scenario: An owner reads the projects page
- **WHEN** an owner views the projects page of a hub an earlier release deployed with
- **THEN** it lists the projects, their environments and their applications, and carries no form and no button

### Requirement: The projects page lists in bulk, never one query per application

The projects page SHALL read its projects, environments, applications, hosts and tags in one list each, grouping all of
it in Go like every other list, never a call per application.

#### Scenario: An organization with many applications
- **WHEN** the projects page renders for an organization with many applications
- **THEN** it asks `Service` for each of the five lists once

### Requirement: The status pages have a list and an editor

The dashboard SHALL serve the status pages (`/status-pages`) and each one's editor (`/status-pages/{id}`) — see the
status-pages spec.

#### Scenario: A page that went is asked for
- **WHEN** a signed-in owner requests `/status-pages` and then `/runbooks`
- **THEN** the first lists the status pages and the second answers 404

### Requirement: An invitation and a second-factor reset have no equivalent anywhere else

Two writes SHALL have no equivalent over the API or MCP, because `Service` itself refuses a token both of them.
Resetting a member's second factor is one: `/settings/security` and `machinator user reset-two-factor` SHALL be its only
doors. Creating an invitation is the other: `/settings/members` and `machinator user invite` SHALL be its only doors,
since an invitation makes a person a member, and an owner may reset a second factor — see the organizations spec for
both.

#### Scenario: A token cannot reset a second factor
- **WHEN** a token principal, whatever its scopes, asks `Service` to reset a member's second factor
- **THEN** `Service` refuses

## MODIFIED Requirements

### Requirement: The fleet overview page shows every host with its application count

The fleet overview (`/`) SHALL list every host as a row carrying the number of applications its host page lists: the
ones an earlier release deployed there that the viewer reaches, and the discovered ones. The number SHALL be read for
every host in a constant number of statements.

#### Scenario: A host with discovered applications
- **WHEN** the fleet overview renders a host that has discovered applications
- **THEN** its row counts them, together with the applications an earlier release deployed there

### Requirement: The host page shows one host's metrics, units, containers, mounts and network posture

One host (`/hosts/{host}`) SHALL show CPU, memory and disk charts over the last hour or day — re-fetched on
the stream's own sample notice for that host, not on a timer — plus its units, its raw containers, each with
its latest CPU, memory, restart count and health (empty where not known, `none` shown as `none`), and mounts,
the latter badged when at the disk threshold, its top processes and listening ports from the last report, and one
table of the applications that run on it: the ones an earlier release deployed, with the project each belongs to, and
the discovered ones — see the discovered-applications spec — with how each was found and the containers or the unit
it runs as, a unit linked to its log.

The page SHALL also show the host's compose stacks, with their owner, state and `health`, above its raw containers, with
no verb — see the `compose-stacks` spec; and a `health` beside each application and discovered application, and in the
projects page beside each application's name — see the `application-health` spec.

#### Scenario: The host's charts refresh on its own sample notice
- **WHEN** the stream carries a sample notice for the host the page shows
- **THEN** its CPU, memory and disk charts re-fetch, rather than on a timer

#### Scenario: A mount at the disk threshold
- **WHEN** a mount on the host has crossed the disk threshold
- **THEN** it is badged on the host page

### Requirement: Account and platform pages exist alongside the tenant pages

`/settings/sessions` SHALL show the signed-in user's own sessions — see the organizations spec.
`/settings/security` SHALL show the signed-in user's own second factor and, to an owner, the reset of a
member's — see the organizations spec. `/settings/members` SHALL serve an owner or an admin, who manage project
grants and invitations there, and `/invite/{token}` SHALL serve a person an invitation was sent to, outside the
session — see the `organizations` and `project-access` specs. `/settings/tokens` SHALL list the organization's API
tokens and the OAuth grants among them, and `/oauth/authorize` SHALL serve the consent page of a client asking for
access, behind the session — see the `mcp-oauth` spec. `/admin` SHALL serve the platform operator. In the
hosted mode only,
`/signup` and `/settings/billing` SHALL also serve — see the hosted-mode spec. The nav SHALL link to
`/settings/security` beside `/settings/sessions`.

#### Scenario: A signed-in user views their own sessions
- **WHEN** a signed-in user visits `/settings/sessions`
- **THEN** they see their own sessions

#### Scenario: A signed-in user views their own second factor
- **WHEN** a signed-in user visits `/settings/security`
- **THEN** they see whether their second factor is enabled

### Requirement: The dashboard's tenant writes arrived in a fixed order and every other page is read-only

The status pages editor is the dashboard's first write on tenant data beyond `/settings/sessions`'s one write on the
visitor's own; the billing page is the second, the members page is the third, revoking a token on `/settings/tokens` is
the fourth, and closing an alert on `/alerts` is the fifth. `/settings/security` writes no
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

### Requirement: A tail is a page

Every unit, and every container on a host page that its viewer may read the logs of, SHALL carry a Tail link to
`/hosts/{host}/units/{unit}/tail` (and the
container twin), which starts the follow and renders a scrolling `<pre>` fed by `/ui/stream`'s `event: stream`
frames for that stream: a search box narrows what is already on screen without touching the host, `?match=`
narrows it on the host before it is sent, and Stop lets go of the connection, which ends the stream when nobody
else is watching.

#### Scenario: Stopping a tail
- **WHEN** an operator clicks Stop on a tail page
- **THEN** the connection is let go
- **AND** the stream ends if nobody else is watching it

### Requirement: A form shows a refusal and never the cause of a failure
The status page forms SHALL redraw with the text of a refusal, answering 400, as the `api` spec defines it. Any other
failure SHALL answer 500 `internal error` and MUST be logged with its cause.

#### Scenario: A refused submission
- **WHEN** a status page is saved without a title
- **THEN** the editor is drawn again with a text that says the title is missing

#### Scenario: A failing store
- **WHEN** the database fails while a status page is being saved
- **THEN** the dashboard answers 500 `internal error` and logs the cause

## REMOVED Requirements

### Requirement: The projects page lists every project's environments, applications, domains and databases

**Reason**: nothing is deployed, previewed, served or backed up any more, so the page has none of it and no button.

**Migration**: "The projects page lists every project's environments and applications" takes its place.

### Requirement: The projects page reads its lists in bulk, never one query per application

**Reason**: the deployments it ranked are no longer on the page.

**Migration**: "The projects page lists in bulk, never one query per application" takes its place.

### Requirement: Git sources are a read-only listing, not a form

**Reason**: machinator only monitors; git sources are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The deployment page shows one deployment's image set and build log

**Reason**: machinator only monitors; deploys are gone, and `/deployments/{id}` answers 404.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The status pages, cloud and runbooks pages are cross-referenced capabilities

**Reason**: machinator only monitors; the cloud and runbooks pages are gone, and `/cloud` and `/runbooks` answer 404.

**Migration**: "The status pages have a list and an editor" takes the place of what stays.

### Requirement: Runbook approval, a terminal and a second-factor reset have no equivalent anywhere else

**Reason**: machinator only monitors; runbooks and the web terminal are gone.

**Migration**: "An invitation and a second-factor reset have no equivalent anywhere else" takes its place.

### Requirement: The settings form's health-check field is the one place the dashboard takes a command

**Reason**: machinator only monitors; an application's runtime settings are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Running a task redirects to the event log

**Reason**: machinator only monitors; scheduled tasks are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.
