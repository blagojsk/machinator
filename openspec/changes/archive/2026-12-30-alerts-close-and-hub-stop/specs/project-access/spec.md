## MODIFIED Requirements

### Requirement: Grants are managed by owners and admins, and every change records an action event

The system SHALL let a member holding `owner` or `admin` in the organization create a grant, list the
organization's grants and revoke a grant, and SHALL refuse those three to everyone else. The same three
operations SHALL be reachable three ways and no further: over the API, through the MCP tools, and on the
dashboard's members page at `/settings/members`, where a member's row carries the projects they hold and the
role on each. Every one of them SHALL go through `Service`, so a tool cannot see or do what the API would not.

A grant change is an action: over the API and MCP it SHALL require the `act` scope, and the system SHALL
record an `action` event naming the actor on every grant created and every grant revoked, exactly as creating
a project does.

The routes and tools SHALL be these, each scoped to the caller's organization, so a project or a member of
another organization answers 404:

| Route | Door | Tool | Answers |
|---|---|---|---|
| `GET /api/project-members` | read | `list_project_members` | `[ProjectMember]`; the query or input `project` narrows it to one project |
| `POST /api/projects/{project}/members` | act | `grant_project_access` | body or input `user` (an email or a user id) and `role`; the `ProjectMember`, 201 when created and 200 when the role was replaced |
| `DELETE /api/projects/{project}/members/{user}` | act | `revoke_project_access` | 204; 404 when there is no such grant |

A `ProjectMember` SHALL be `project_id`, `project`, `user_id`, `email`, `role` and `created_at`. A `user` who
is not a member of the organization SHALL answer 404, and a `role` outside `admin`, `operator` and `viewer`
SHALL answer 400.

Managing grants and creating a project SHALL need a principal that reaches every project, whatever its
scopes, because a grant and a new project are the two ways reach widens. A person SHALL therefore need `owner`
or `admin` for all three operations and for creating a project. A token carries no role: one that reaches
every project SHALL manage grants with its scopes alone, since it is the organization's own credential and may
already delete the project a grant names. A token restricted to one project SHALL be refused all three with
403 `forbidden: token is restricted to a project`. Any other principal that does not reach every project — a
token issued on the consent of a member below `admin` included, see the `mcp-oauth` spec — SHALL be refused
with 403 `forbidden: this needs access to every project`. Both refusals SHALL come before anything the request
named is looked up, and SHALL apply to `POST /api/projects` and `create_project` the same way.

A variable at the organization scope belongs to no project and is resolved into every project's deploys.
Setting, importing or deleting one SHALL need a principal that reaches every project and SHALL answer 403
otherwise. A principal that does not SHALL still list organization-scope variables, secrets redacted as for
anyone, since they are injected into the applications it does reach.

The same SHALL hold for every other organization-scoped resource that another project's deploys or backups
consume: adding or deleting a git source, an image registry or a storage target SHALL need a principal that
reaches every project and SHALL answer 403 otherwise, and such a principal SHALL still list them, their
secrets never included, since its own applications name them.

Every other organization-scoped write SHALL stay with the organization role for a member, and for a token issued on a
member's consent, and SHALL NOT be narrowed by a grant. That is a stated limit of this capability and not an omission.
It covers: a host's units, containers and stacks, its engines, its agent update and its Docker cleanup; a host's proxy,
wildcard domain and tunnel, and tunnel credentials; cloud credentials and cloud servers, a reboot included; tags on a
host; checks bound to no application, alert rules, notification channels, notification routes, alerts, snoozes and
status pages; and runbooks, whose steps that name an application are checked against the reach of the person who asks
for the run and of the person who approves it. A member holding `operator` with a grant on one project, and a token
issued on their consent, SHALL therefore each be able to act on a host, a container on it included, whichever project's
application that container serves. They SHALL NOT thereby read, deploy or configure that application, and what follows
is what holds them to it. Grants separate what members see and operate in projects; they do not isolate workloads on a
shared host.

A check bound to an application SHALL follow that application's project. A principal that does not reach the
project SHALL be answered `not found`, never 403, when it binds a check to the application, and for such a check
when it lists checks, resolves one by id or name, reads its results or deletes it; nothing is written and no event
is recorded. A check bound to no application stays organization-scoped and every member sees it.

A door that returns what is inside a container SHALL ask for the project the container belongs to. Opening a
terminal in a container, reading a container's logs and following them SHALL each need a principal that
reaches the project of the application or managed database the container belongs to — and, for the terminal,
the effective role of `operator` there — and SHALL answer 403 otherwise, since the container is in a listing
the caller can read. A container that belongs to nothing machinator deployed, and a terminal on the host
itself, SHALL need a principal that reaches every project. The rule SHALL hold for a member, for a token
issued on a member's consent and for a token restricted to one project alike, on the API, the tool and the
dashboard.

A stream and a terminal session SHALL carry the reach they were opened with — a project, or every project
for an unowned container and for a host terminal — and SHALL be asked for it again whenever they are reached
by id: reading a stream, over `GET /api/streams/{id}` or the dashboard's feed, sending input to a terminal
and closing one. A deploy's build log SHALL carry its deployment's project. A principal that does not reach
it SHALL be answered as an id that does not exist is answered — 404 for a stream and for input, and for a
close the same empty success an already-ended terminal gets, with nothing ended — since an id is in no
listing and any other answer would say that it is live. A terminal reached by id SHALL be asked what opening
it asks: for a container's terminal the effective role of `operator` in the container's project as well as
reach, for its output stream, its input and its close alike. The project SHALL be resolved and recorded for
every opener, one that reaches every project included.

The incident summary SHALL leave out the log lines of every container its caller could not read the logs of
under this rule, without refusing the summary: `logs_available` SHALL still say only whether the host
answered, and the container SHALL still be listed among those that are down.

Listing a host's containers and stacks and reading a container's resource metrics SHALL stay
organization-scoped: they carry names, images, states and labels, and no environment, file or output. A unit's
journal SHALL stay with the organization role, because no application of a project is a systemd unit, and a
discovered one belongs to no project; a host whose Docker daemon writes container output to the journal
exposes that output there, and this capability does not narrow it. A host's process list SHALL stay with the
organization role as well: it carries each process's command line, a container's processes included, so a
secret passed as a container argument is readable there, and this capability does not narrow that either. What
machinator itself puts on a command line is the `secrets-off-argv` spec's rule, not this one's.

The limit SHALL NOT extend to a token restricted to one project. Such a token SHALL be refused every write
that is not on its project or on something that hangs off it — every write named in the paragraph above, the
shared deploy inputs, the grant operations and project creation — with 403
`forbidden: token is restricted to a project`, before anything the request named is looked up, whatever its
scopes. It SHALL keep its organization-scoped reads: hosts, units, containers, events and the listings of
shared deploy inputs stay readable to it. A container's logs are read under the rule above, so it reads those
of its own project's containers and no others.

A write is a route that needs the `act` scope. A route that serves both an organization scope and a project
scope — the variable writes, and tags by the kind of thing tagged — SHALL be judged per scope. Every
organization-scoped write, so judged, SHALL be in exactly one of those two sets, and a test SHALL fail for a
route that is in neither.

#### Scenario: A shared deploy input is not written by a narrowed principal
- **WHEN** a token restricted to one project, holding the `act` scope, adds or deletes an image registry, a
  git source or a storage target
- **THEN** the hub answers 403 and nothing is added or deleted
- **AND** the same token still lists them

#### Scenario: A check bound to another project's application is not found
- **WHEN** a member whose grant reaches only project `shop` binds a check to an application of project `billing`
- **THEN** the answer is `not found`, and no check and no event is written
- **AND** a check already bound to that application is absent from the member's list and is `not found` when
  resolved, read for results or deleted
- **AND** binding a check to an application of `shop` succeeds

#### Scenario: A member narrowed by grants still acts on a host
- **WHEN** a member holding `operator` in the organization, with a grant on one project, restarts a container
  on a host that also runs an application of a project they hold no grant on
- **THEN** the restart is accepted under their organization role
- **AND** that application still answers 404 to them

#### Scenario: A terminal in another project's container is refused
- **WHEN** a member holding `operator` in the organization, with a grant on one project, opens a terminal in
  a container of an application of a project they hold no grant on
- **THEN** the hub answers 403 and no terminal is opened on the host
- **AND** the same member opens one in a container of the project they are granted

#### Scenario: Another project's container logs are refused
- **WHEN** a member with a grant on one project, a token issued on their consent, or a token restricted to
  that project reads or follows the logs of a container of another project's application
- **THEN** the hub answers 403 and no command reaches the host

#### Scenario: A stream or a terminal reached by its id asks again
- **WHEN** an owner follows the logs of another project's container, or opens a terminal on a host, and a
  member holding `operator` with a grant on one project uses that stream's id or that terminal's id
- **THEN** reading the stream and sending input each answer 404, on the API and on the dashboard
- **AND** closing the terminal answers the empty success an already-ended terminal gets, and ends nothing

#### Scenario: A viewer grant does not reach a terminal by its id
- **WHEN** an owner opens a terminal in a container of project one, and a member holding `operator` in the
  organization with a `viewer` grant on project one uses that terminal's id
- **THEN** reading its stream and sending input answer 404, and closing it answers as for an ended terminal
  and ends nothing

#### Scenario: A task's output is not in the event log
- **WHEN** a scheduled task of an application runs and prints a line
- **THEN** the event says which task of which application succeeded or failed and carries no part of that
  line, and neither does the notification sent from it
- **AND** a caller that reaches the application's project reads the line as the task's `last_output`

#### Scenario: An incident summary leaves out what its caller may not read
- **WHEN** a member with a grant on one project asks for the incident summary of a host on which a container
  of another project's application is down
- **THEN** the summary is answered, lists that container as down, and carries no log lines of it

#### Scenario: A host terminal and an unowned container need every project
- **WHEN** a member holding `operator` with grants opens a terminal on a host, or reads the logs of a
  container machinator did not deploy
- **THEN** the hub answers 403
- **AND** an `admin` does both

#### Scenario: A restricted token writes nothing outside its project
- **WHEN** a token restricted to one project, holding the `act` scope, restarts a unit, stops a container,
  switches a host's proxy, deletes a cloud server, adds a notification channel or runs a runbook
- **THEN** each is answered 403 `forbidden: token is restricted to a project` and nothing is done
- **AND** the same token still lists the hosts and their containers, and still deploys an application of its
  own project

#### Scenario: A member below admin is refused the grant operations
- **WHEN** a member holding `operator` or `viewer` in the organization creates, lists or revokes a grant
- **THEN** the hub refuses, and the refusal names the role the operation needs

#### Scenario: A narrowed principal cannot widen its own reach
- **WHEN** a token that reaches one project, restricted to it or issued on the consent of an `operator` who
  holds one grant, calls `grant_project_access` or `create_project` with the `act` scope
- **THEN** the hub answers 403 and writes no grant and no project

#### Scenario: An organization-scope variable is not written by a narrowed principal
- **WHEN** a member holding `operator` with a grant on one project sets a variable at the organization scope
- **THEN** the hub answers 403 and the variable is unchanged
- **AND** the same member still lists the organization's variables

#### Scenario: A token without the act scope is refused a grant change
- **WHEN** a token without the `act` scope creates or revokes a grant
- **THEN** the call is refused with an error that says which scope it needs

#### Scenario: Revoking a grant records an action event naming the actor
- **WHEN** an owner revokes a member's grant on a project
- **THEN** the system records an `action` event naming the actor who revoked it
