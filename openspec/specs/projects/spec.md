# Projects, environments and applications

## Purpose

This capability defines the hierarchy inside an organization: the project that groups work, the environment
that is one deployment target inside it, the application that is one deployable thing in one environment, and
the tag that cuts across all of them. It states the tables, the naming and resolution rules, and what an
application record carries for a deploy to read.

## Requirements

### Requirement: The hierarchy is project, then environment, then application

The system SHALL record the hierarchy as follows:

| Table | Holds |
|---|---|
| `projects` | id (8 hex), org_id, name, description, created_at; unique on (org_id, name) |
| `environments` | id, org_id, project_id, name, created_at; unique on (project_id, name) |
| `applications` | id, org_id, project_id, environment_id, name, kind, source, hosts, source_id, base_dir, watch_paths, registry_id, build_host_id, created_at, updated_at; unique on (environment_id, name) |
| `tags` | org_id, kind, target_id, tag; primary key (org_id, kind, target_id, tag) |

A **project** SHALL group work; an **environment** SHALL be one deployment target inside it — `production` and
`staging` SHALL be created with every project and either may be removed; an **application** SHALL be one
deployable thing in one environment, on zero or more of the organization's hosts. A **tag** SHALL be the
cross-cutting view: one label on a project, an environment, an application or a host, whatever level the
question is asked at. An application that is a preview names its base in `preview_of` (the `preview-deployments`
spec): an application, an environment or a project with a live preview, `active` or
`removing`, SHALL NOT be deleted, and is refused with `the application still has previews`.

#### Scenario: Every project is created with a production and a staging environment
- **WHEN** a project is created
- **THEN** the system creates a `production` environment and a `staging` environment inside it
- **AND** either environment may later be removed

### Requirement: An application's kind is one of a closed set, checked in the database and in Go

`applications.kind` SHALL be one of `compose`, `image`, `static`, `dockerfile` or `buildpack`, checked in the
database as well as in Go; a sixth kind is a new constant, the next migration's check, and something that runs
it.

#### Scenario: The database rejects an application kind outside the closed set
- **WHEN** a row is written to `applications` with a `kind` outside `compose`, `image`, `static`, `dockerfile` or
  `buildpack`
- **THEN** the database's check constraint rejects the write

### Requirement: An application's source is a JSON object a deploy reads named keys from

`applications.source` SHALL be `jsonb`, an object and nothing more to this schema: `{"kind", "ref"}` is what
`app add` has always written, and a deploy reads `url`, `ref`, `path`, `image`, `dockerfile`, `context`,
`build_dir` and `builder` out of it — see the deploys spec — with no `ALTER TABLE` for any of them.

#### Scenario: A deploy reads deploy-specific keys out of the same source column without a schema change
- **WHEN** a deploy needs `url`, `ref`, `path`, `image`, `dockerfile`, `context`, `build_dir` or `builder`
- **THEN** it reads the key out of `applications.source`
- **AND** no migration is required to add a key the deploy needs

### Requirement: `registry_id`, `build_host_id` and `source_id` name related records without a join

`applications.registry_id` SHALL name the registry its images are reached with and `build_host_id` the host
that builds them — see the build-packs spec. `applications.source_id` SHALL name the git source the repository
is cloned with and SHALL be NULL for an application that needs none — see the git-sources spec.

#### Scenario: An application with no git source has a NULL `source_id`
- **WHEN** an application needs no repository to be cloned
- **THEN** `applications.source_id` is NULL

### Requirement: `applications.base_dir` and `watch_paths` locate the application inside its repository

`applications.base_dir` SHALL be the directory inside the repository the application lives in, which the
compose path is relative to; `applications.watch_paths` SHALL be `text[]` of the repository paths a push has to
touch for a webhook to deploy it — see the git-sources spec.

#### Scenario: A push outside the watched paths does not trigger a webhook deploy
- **WHEN** a webhook delivery's changed paths touch none of `applications.watch_paths`
- **THEN** the push does not deploy this application

### Requirement: `applications.hosts` names the hosts an application runs on, without a foreign key

`applications.hosts` SHALL be `text[]` of host ids and is not a foreign key — PostgreSQL has none for an array
element — so a removed host leaves an id that matches no host, which reads as "runs on nothing" rather than as
a broken row. A host record SHALL gain nothing from any of this: the relation lives on the application, and
`Service.ApplicationsOnHost` SHALL be a read of that column over a GIN index, never a join.

#### Scenario: Removing a host leaves its applications reading as running on nothing
- **WHEN** a host id is removed while an application still names it in `applications.hosts`
- **THEN** the application row is unchanged and simply runs on nothing at that id
- **AND** no foreign-key error is raised by removing the host

### Requirement: A tag names a target in one of four tables, and deleting the target deletes its tags

`tags.target_id` SHALL carry no foreign key, because it names a row in one of four tables and `kind` says
which. Two things SHALL stand in for one: `Service.SetTag` SHALL refuse a target the organization does not
hold, and deleting a project, an environment, an application or a host SHALL delete its tags in the same
transaction.

A host SHALL be the fourth, not an exception to the other three. The rule SHALL live in
`OrgStore.RemoveHost`, the one statement every removal of a host goes through — `machinator host remove`,
`Service.DeleteServer`, `machinator cloud server remove` and the cleanup after a failed provisioning — so no
caller has to remember it. A tag on a host has been writable through `set_tag`,
`PUT /api/tags/{kind}/{id}/{tag}` and `machinator tag add` since tags existed, and a removed host left it
behind, naming nothing.

#### Scenario: Deleting a project deletes its own tags in the same transaction
- **WHEN** a project is deleted
- **THEN** every tag naming that project is deleted in the same transaction

#### Scenario: `Service.SetTag` refuses a target outside the caller's organization
- **WHEN** `Service.SetTag` is called with a target id the calling organization does not hold
- **THEN** the call is refused

#### Scenario: Removing a host deletes its own tags in the same transaction
- **WHEN** a host that carries a tag is removed, whether by `machinator host remove` or by deleting the
  provisioned server it was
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

### Requirement: Every write to the hierarchy records an action event naming the actor

The system SHALL record an `action` event naming the actor on every write to a project, an environment, an
application or a tag, exactly as creating a check does.

#### Scenario: Creating an application records an action event
- **WHEN** an application is created
- **THEN** the system records an `action` event naming the actor who created it
