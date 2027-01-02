# project-access Specification

## Purpose
Project access narrows what a member of an organization reaches inside it: a grant names one member, one
project and one role, and a member below admin reaches only the projects they hold a grant on. This capability
defines the grant table and its row-level security, the rule that combines an organization role with a grant,
what a member without a grant is answered, who may manage grants, and the project restriction an API token may
carry.

## Requirements

### Requirement: A grant is one row naming a member, a project and a role

The system SHALL record a grant in a `project_members` table, named for the pair it joins exactly as
`memberships` is, and SHALL carry it in the next unused migration:

| Table | Holds |
|---|---|
| `project_members` | org_id, project_id, user_id, role (`admin`, `operator`, `viewer`), created_at; primary key (project_id, user_id), indexed on (org_id, user_id) |

`org_id` SHALL reference `organizations(id)` and cascade, `project_id` SHALL reference `projects(id)` and
cascade, and `(org_id, user_id)` SHALL reference `memberships(org_id, user_id)` and cascade — the membership,
not the user, is what a grant may be held by, so nobody outside the organization can hold one. `role` SHALL be
checked in the database against `admin`, `operator` and `viewer`: `owner` is not grantable, because owning an
organization is not something a project confers. The index on `(org_id, user_id)` SHALL serve the read that is
asked once per request, "which projects does this member reach", which the primary key does not.

`project_members` SHALL be a tenant table like every other: `org_id NOT NULL`, `ROW LEVEL SECURITY`, `FORCE ROW
LEVEL SECURITY` and one policy, the same expression for `USING` and for `WITH CHECK` as the `organizations`
spec states for every tenant table, so the schema test in `internal/hub/store` passes it without being told
about it. It SHALL be reached only through the organization-scoped handle.

#### Scenario: A grant is recorded for one member on one project
- **WHEN** an owner grants a member the `operator` role on a project
- **THEN** the system writes one row in `project_members` naming that organization, project, user and role

#### Scenario: A grant naming the `owner` role is rejected by the database
- **WHEN** a row is written to `project_members` with a `role` outside `admin`, `operator` and `viewer`
- **THEN** the database's check constraint rejects the write

#### Scenario: A grant in another organization is not readable
- **WHEN** a query reads `project_members` under a different organization's scoped handle
- **THEN** the row-level security policy evaluates to false for that row and the read returns nothing

### Requirement: A grant lives and dies with the membership and the project it names

The system SHALL delete every grant a member holds in an organization when their membership in it is removed,
and every grant on a project when the project is deleted, in the same transaction as the removal — the
cascading foreign keys on `project_members` SHALL be what says so, so neither depends on a caller remembering
it. A person removed from an organization and invited back SHALL start with no grants at all.

#### Scenario: Removing a member takes their grants with them
- **WHEN** a member is removed from an organization
- **THEN** every row in `project_members` naming that organization and that user is deleted in the same
  transaction

#### Scenario: Deleting a project takes its grants with it
- **WHEN** a project is deleted
- **THEN** every grant on that project is deleted in the same transaction

### Requirement: A token may be restricted to one project, and then sees and acts on that project alone

The system SHALL add a nullable `project_id` to `tokens`, referencing `projects(id)` and cascading, so that
deleting a project takes the tokens restricted to it. NULL SHALL mean unrestricted — every token that exists
today and every token created without naming a project — which is what makes this column change nothing for
anything already issued.

A restricted token SHALL see and act on its one project alone: every other project, and everything that hangs off
it, SHALL answer 404 to it under the requirement above, and its `read` and `act` scopes SHALL be checked unchanged
inside the project it names. Outside projects it SHALL read what any token of its organization reads and SHALL
write nothing, as the requirement on grants states for every organization-scoped write. The restriction SHALL
narrow and never widen: a restricted token carries no role and gains nothing it did not already have.

#### Scenario: A restricted token reads only its own project
- **WHEN** a token restricted to a project lists projects
- **THEN** the listing carries that one project and nothing else

#### Scenario: A restricted token is answered 404 for another project
- **WHEN** a token restricted to one project requests an application in a different project of the same
  organization
- **THEN** the hub answers 404

#### Scenario: A token created without a project is unrestricted
- **WHEN** an API token is created without naming a project
- **THEN** its `project_id` is NULL and it reaches every project in its organization exactly as before

### Requirement: The organization role and the project grant decide one effective role

The system SHALL decide what a member may do inside a project from two things and nothing else: the role they
hold in the organization — `owner`, `admin`, `operator` or `viewer`, see the `organizations` spec — and the
grant they hold on that project, if any.

- A member holding `owner` or `admin` in the organization SHALL reach every project in it without a grant, at
  their organization role. The organization's own shape is theirs to manage, and a grant that could hide a
  project from the person who may delete the organization would only be a lock with its key beside it.
- A member holding `operator` or `viewer` SHALL reach only the projects they hold a grant on.
- Inside a project a member reaches by a grant, the role they act under SHALL be the **weaker of the two**:
  the organization role and the grant's role are each a ceiling, so a grant narrows what a member reaches and
  never widens it. A `viewer` granted `admin` on a project is a viewer there; an `operator` granted `viewer`
  is a viewer there.
- A grant SHALL narrow project-scoped resources alone. Hosts, tokens, checks bound to no application, events,
  alerts and channels are organization-scoped and SHALL stay visible to every member of the organization at their
  organization role, because an application's project says nothing about which host it happens to run on.
- A write the effective role does not allow, on a project the member does reach, SHALL be refused with a 403
  and never a 404: the member can see the project, so there is something to refuse.
- An organization-scoped answer that carries project-scoped rows — the applications on a host, the fleet
  overview's count of them, `GET /api/applications`, `GET /api/tags` — SHALL leave out the rows of projects the
  caller does not reach. An event's text is not narrowed: the event log is organization-scoped, and a message that
  names an application stays readable to every member.
- An organization-scoped record SHALL therefore never carry what an application printed. An event and the
  notification sent from it SHALL name an application and what happened to it, and SHALL NOT carry its output, which
  SHALL be read through its project alone, in its container's logs.

#### Scenario: An organization admin reaches a project with no grant on it
- **WHEN** a member holding `admin` in the organization reads a project they hold no grant on
- **THEN** the project is read normally, at the `admin` role

#### Scenario: An operator with no grant reaches no project
- **WHEN** a member holding `operator` in the organization lists projects and holds no grant
- **THEN** the list is `[]`

#### Scenario: The grant's role is the ceiling when it is the weaker of the two
- **WHEN** a member holding `operator` in the organization holds a `viewer` grant on a project
- **THEN** they act under the `viewer` role inside that project

#### Scenario: The organization role is the ceiling when it is the weaker of the two
- **WHEN** a member holding `viewer` in the organization holds an `admin` grant on a project
- **THEN** they act under the `viewer` role inside that project

#### Scenario: A viewer grant refuses a removal with 403
- **WHEN** a token with the `act` scope, issued on the consent of an `operator` who holds a `viewer` grant on a
  project, removes an application inside it
- **THEN** the hub answers 403 and the application is still there

#### Scenario: A host stays visible to a member who reaches no project
- **WHEN** a member holding `viewer` in the organization and no grant reads the organization's hosts
- **THEN** the hosts are read normally, because a host is organization-scoped and not project-scoped

### Requirement: A project a member holds no grant on answers 404 to every read and every write

The system SHALL answer 404 — never 403 — for every read and every write on a project a member reaches no way,
exactly as a resource in another organization is answered, so that the project's existence is not disclosed. The
rule SHALL cover the project itself and everything that hangs off it: the environments, applications and tags of
the `projects` spec. It SHALL apply on the API, on every MCP tool and on every dashboard page alike, because all
three read through `Service` and the rule lives there.

A listing SHALL omit what the member does not reach rather than refusing the listing, and SHALL be `[]` when
they reach nothing.

#### Scenario: Reading a project without a grant answers 404
- **WHEN** a member holding `operator` in the organization and no grant on a project requests it by id or by
  name
- **THEN** the hub answers 404
- **AND** it never answers 403 for this reason, because the resolved read finds nothing to refuse

#### Scenario: Removing an application in a project without a grant answers 404
- **WHEN** a token issued on the consent of an `operator` who holds no grant on the project removes an application
  inside it
- **THEN** the hub answers 404 and the application is still there

#### Scenario: A listing omits what the member does not reach
- **WHEN** a member holding a grant on one of three projects lists applications
- **THEN** the listing carries only the applications of the project they hold a grant on

### Requirement: Owners and admins manage grants, and every change records an action event

The system SHALL let a member holding `owner` or `admin` in the organization create a grant, list the
organization's grants and revoke a grant, and SHALL refuse those three to everyone else. The same three
operations SHALL be reachable three ways and no further: over the API, through the MCP tools, and on the
dashboard's members page at `/settings/members`, where a member's row carries the projects they hold and the
role on each. Every one of them SHALL go through `Service`, so a tool cannot see or do what the API would not.

A grant change is an action: over the API and MCP it SHALL require the `act` scope, and the system SHALL record an
`action` event naming the actor on every grant created and every grant revoked, exactly as creating a check does.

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

Managing grants SHALL need a principal that reaches every project, whatever its scopes, because a grant is how
reach widens. A person SHALL therefore need `owner` or `admin` for all three operations. A token carries no role:
one that reaches every project SHALL manage grants with its scopes alone, since it is the organization's own
credential and may already delete the project a grant names. A token restricted to one project SHALL be refused
all three with 403 `forbidden: token is restricted to a project`. Any other principal that does not reach every
project — a token issued on the consent of a member below `admin` included, see the `mcp-oauth` spec — SHALL be
refused with 403 `forbidden: this needs access to every project`. Both refusals SHALL come before anything the
request named is looked up.

Every other organization-scoped write SHALL stay with the organization role for a member, and for a token issued on a
member's consent, and SHALL NOT be narrowed by a grant. That is a stated limit of this capability and not an omission.
It covers tags on a host, checks bound to no application, alert rules, notification channels, notification routes,
alerts, snoozes and status pages. Grants separate what members see and do in projects; they do not isolate workloads
on a shared host.

A check bound to an application SHALL follow that application's project. A principal that does not reach the
project SHALL be answered `not found`, never 403, when it binds a check to the application, and for such a check
when it lists checks, resolves one by id or name, reads its results or deletes it; nothing is written and no event
is recorded. A check bound to no application stays organization-scoped and every member sees it.

A door that returns what is inside a container SHALL ask for the project the container belongs to. Reading a
container's logs and following them SHALL each need a principal that reaches the project of the application or managed
database the container belongs to, and SHALL answer 403 otherwise, since the container is in a listing the caller can
read. A container that belongs to nothing an earlier release deployed SHALL need a principal that reaches every
project. The rule SHALL hold for a member, for a token issued on a member's consent and for a token restricted to one
project alike, on the API, the tool and the dashboard.

A stream of a container SHALL carry the reach it was opened with, a project, or every project for an unowned
container, and SHALL be asked for it again whenever it is read by id, over `GET /api/streams/{id}` or the dashboard's
feed. A principal that does not reach it SHALL be answered 404, as an id that does not exist is, since an id is in no
listing and any other answer would say that it is live. The project SHALL be resolved and recorded for every opener,
one that reaches every project included.

The incident summary SHALL leave out the log lines of every container its caller could not read the logs of
under this rule, without refusing the summary: `logs_available` SHALL still say only whether the host
answered, and the container SHALL still be listed among those that are down.

Listing a host's containers and stacks and reading a container's resource metrics SHALL stay
organization-scoped: they carry names, images, states and labels, and no environment, file or output. A unit's
journal SHALL stay with the organization role, because no application of a project is a systemd unit, and a
discovered one belongs to no project; a host whose Docker daemon writes container output to the journal
exposes that output there, and this capability does not narrow it. A host's process list SHALL stay with the
organization role as well: it carries each process's command line, a container's processes included, so a
secret passed as a container argument is readable there, and this capability does not narrow that either.

The limit SHALL NOT extend to a token restricted to one project. Such a token SHALL be refused every write that is
not on its project or on something that hangs off it — every organization-scoped write named above and the grant
operations — with 403 `forbidden: token is restricted to a project`, before anything the request named is looked
up, whatever its scopes. It SHALL keep its organization-scoped reads: hosts, units, containers and events stay
readable to it. A container's logs are read under the rule above, so it reads those of its own project's
containers and no others.

A write is a route that needs the `act` scope. A route that serves both an organization scope and a project
scope, as the tag routes do by the kind of thing tagged, SHALL be judged per scope. Every
organization-scoped write, so judged, SHALL be in exactly one of those two sets, and a test SHALL fail for a
route that is in neither.

#### Scenario: A check bound to another project's application is not found
- **WHEN** a member whose grant reaches only project `shop` binds a check to an application of project `billing`
- **THEN** the answer is `not found`, and no check and no event is written
- **AND** a check already bound to that application is absent from the member's list and is `not found` when
  resolved, read for results or deleted
- **AND** binding a check to an application of `shop` succeeds

#### Scenario: Another project's container logs are refused
- **WHEN** a member with a grant on one project, a token issued on their consent, or a token restricted to
  that project reads or follows the logs of a container of another project's application
- **THEN** the hub answers 403 and no command reaches the host

#### Scenario: A stream reached by its id asks again
- **WHEN** an owner follows the logs of another project's container, and a member holding `operator` with a grant on
  one project uses that stream's id
- **THEN** reading the stream answers 404, on the API and on the dashboard

#### Scenario: An incident summary leaves out what its caller may not read
- **WHEN** a member with a grant on one project asks for the incident summary of a host on which a container
  of another project's application is down
- **THEN** the summary is answered, lists that container as down, and carries no log lines of it

#### Scenario: An unowned container needs every project
- **WHEN** a member holding `operator` with grants reads the logs of a container machinator did not deploy
- **THEN** the hub answers 403
- **AND** an `admin` reads them

#### Scenario: A restricted token writes nothing outside its project
- **WHEN** a token restricted to one project, holding the `act` scope, adds a check bound to no application, a snooze,
  an alert rule, a status page or a notification channel
- **THEN** each is answered 403 `forbidden: token is restricted to a project` and nothing is done
- **AND** the same token still lists the hosts and their containers, and still removes an application of its own
  project

#### Scenario: A member below admin is refused the grant operations
- **WHEN** a member holding `operator` or `viewer` in the organization creates, lists or revokes a grant
- **THEN** the hub refuses, and the refusal names the role the operation needs

#### Scenario: A narrowed principal cannot widen its own reach
- **WHEN** a token that reaches one project, restricted to it or issued on the consent of an `operator` who
  holds one grant, calls `grant_project_access` with the `act` scope
- **THEN** the hub answers 403 and writes no grant

#### Scenario: A token without the act scope is refused a grant change
- **WHEN** a token without the `act` scope creates or revokes a grant
- **THEN** the call is refused with an error that says which scope it needs

#### Scenario: Revoking a grant records an action event naming the actor
- **WHEN** an owner revokes a member's grant on a project
- **THEN** the system records an `action` event naming the actor who revoked it
