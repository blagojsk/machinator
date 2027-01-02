# Projects, environments and applications

## Purpose

This capability defines the hierarchy inside an organization: the project that groups work, the environment inside it,
the application in one environment, and the tag that cuts across all of them. It states the tables and the naming and
resolution rules. An earlier release made these records; they are read and removed, and none can be made or changed.

## Requirements

### Requirement: `applications.hosts` names the hosts an application runs on, without a foreign key

`applications.hosts` SHALL be `text[]` of host ids and is not a foreign key — PostgreSQL has none for an array
element — so a removed host leaves an id that matches no host, which reads as "runs on nothing" rather than as
a broken row. A host record SHALL gain nothing from any of this: the relation lives on the application, and
`Service.ApplicationsOnHost` SHALL be a read of that column over a GIN index, never a join. A host that is removed and
added again has a new id, so its old applications SHALL then be listed as discovered.

#### Scenario: Removing a host leaves its applications reading as running on nothing
- **WHEN** a host id is removed while an application still names it in `applications.hosts`
- **THEN** the application row is unchanged and simply runs on nothing at that id
- **AND** no foreign-key error is raised by removing the host

### Requirement: A tag names a target in one of four tables, and deleting the target deletes its tags

`tags.target_id` SHALL carry no foreign key, because it names a row in one of four tables and `kind` says
which. Two things SHALL stand in for one: `Service.SetTag` SHALL refuse a target the organization does not
hold, and deleting a project, an environment, an application or a host SHALL delete its tags in the same
transaction.

A host SHALL be the fourth, not an exception to the other three. The rule SHALL live in `OrgStore.RemoveHost`, the
one statement every removal of a host goes through, `machinator host remove` among them, so no caller has to
remember it. A tag on a host has been writable through `set_tag`, `PUT /api/tags/{kind}/{id}/{tag}` and
`machinator tag add` since tags existed, and a removed host left it behind, naming nothing.

#### Scenario: Deleting a project deletes its own tags in the same transaction
- **WHEN** a project is deleted
- **THEN** every tag naming that project is deleted in the same transaction

#### Scenario: `Service.SetTag` refuses a target outside the caller's organization
- **WHEN** `Service.SetTag` is called with a target id the calling organization does not hold
- **THEN** the call is refused

#### Scenario: Removing a host deletes its own tags in the same transaction
- **WHEN** a host that carries a tag is removed by `machinator host remove`
- **THEN** every tag of kind `host` naming that host is deleted in the same transaction
- **AND** a tag of kind `host` naming another host, and a tag of another kind whose target has the same id,
  are unchanged

### Requirement: Names are unique where they are meaningful, and are resolved to ids in one place per kind

A project's name SHALL be unique inside its organization, an environment's inside its project, and an
application's inside its environment. `{project}`, `{env}` and `{app}` SHALL each accept an id or a name,
resolved in `Service.ResolveProject`, `Service.ResolveEnvironment` and `Service.ResolveApplication` — and an
environment id belonging to another project SHALL answer 404 rather than being read out from under the project
the path named.

#### Scenario: An environment id from another project answers 404
- **WHEN** a request names a project and an environment id that belongs to a different project
- **THEN** the system answers 404 rather than resolving the environment under the named project

### Requirement: Projects, environments and applications are read and removed, and not made

The system SHALL record the hierarchy as follows:

| Table | Holds |
|---|---|
| `projects` | id (8 hex), org_id, name, description, created_at; unique on (org_id, name) |
| `environments` | id, org_id, project_id, name, created_at; unique on (project_id, name) |
| `applications` | id, org_id, project_id, environment_id, name, kind, source, hosts, source_id, base_dir, watch_paths, registry_id, build_host_id, created_at, updated_at; unique on (environment_id, name) |
| `tags` | org_id, kind, target_id, tag; primary key (org_id, kind, target_id, tag) |

A **project** SHALL group work; an **environment** SHALL belong to one project; an **application** SHALL be in one
environment, on zero or more of the organization's hosts. A **tag** SHALL be the cross-cutting view: one label on a
project, an environment, an application or a host, whatever level the question is asked at. No door SHALL create or
change a project, an environment or an application. Each SHALL be listed, read and removed, and what hangs under one
goes with it; see the `monitor-only` spec for what a removal leaves alone.

#### Scenario: A project is asked for
- **WHEN** a client posts to `/api/projects`
- **THEN** the hub answers 405 and no project exists

#### Scenario: A project is removed
- **WHEN** a project that an earlier release made is removed
- **THEN** its environments, its applications, its tags and its grants are gone with it

### Requirement: An application's kind is one of a closed set, checked in the database

`applications.kind` SHALL be one of `compose`, `image`, `static`, `dockerfile` or `buildpack`, checked in the
database.

#### Scenario: The database rejects an application kind outside the closed set
- **WHEN** a row is written to `applications` with a `kind` outside `compose`, `image`, `static`, `dockerfile` or
  `buildpack`
- **THEN** the database's check constraint rejects the write

### Requirement: What an earlier release deployed an application from is answered as it is stored

`applications.source` is a JSON object; `base_dir` and `watch_paths` say where the application is in its repository;
`source_id`, `registry_id` and `build_host_id` name the git source, the registry and the build host it was deployed
with. An `Application` SHALL carry all six as they are stored, for a client that reads them.

#### Scenario: An application of an earlier release is read
- **WHEN** an application that an earlier release deployed from a git source is read
- **THEN** its `source`, `base_dir`, `watch_paths`, `source_id`, `registry_id` and `build_host_id` are those of its row

### Requirement: Every removal in the hierarchy and every tag change records an action event naming the actor

The system SHALL record an `action` event naming the actor when a project, an environment or an application is removed
and when a tag is set or removed, exactly as creating a check does.

#### Scenario: Removing an application records an action event
- **WHEN** an application is removed
- **THEN** the system records an `action` event naming the actor who removed it
