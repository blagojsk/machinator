# Discovered applications

## Purpose

A host reached over SSH, or one the agent already monitors, is very often one another deployment tool already
manages. Discovered applications let machinator show that tool's applications on it, not bare containers, from
the same labels the tool already leaves on what it runs — never by naming the tool itself.

## Requirements

### Requirement: Discovered applications are classified from existing labels, never by naming the tool that set them

Machinator SHALL show a host's containers as another deployment tool's applications when that tool's own labels
are present, and SHALL classify them from those labels — never by naming the tool itself anywhere.

#### Scenario: A host already has containers labeled by another deployment tool
- **WHEN** a host reached over SSH, or one the agent already monitors, has containers carrying another
  deployment tool's own labels
- **THEN** machinator groups them into that tool's applications using those labels
- **AND** machinator does not name the tool anywhere

### Requirement: Each container is classified by the first rule that matches it, in order

Each container SHALL be classified by the first of the following rules that matches it, in order:

1. **Docker Compose's own project label**, `com.docker.compose.project` — its value is the application's
   `Name`, `Source` is `"compose"`, and `com.docker.compose.project.environment`, when present, is the
   `Environment`.
2. **A configured label key**, one of `MACHINATOR_HUB_APP_LABELS` (`--app-labels`, comma-separated, default
   empty, read by `machinator hub`) in order — the first one the container carries wins. Its value is the
   `Name`, the key itself is `Source`, and `<key>.environment`, when present, is the `Environment`.

The configured label key rule SHALL be the escape hatch for a tool that does not use Compose: an operator
points the hub at whatever label that tool already sets, and the hub never has to name it.

#### Scenario: A container carries both a Compose project label and a configured label key
- **WHEN** a container carries `com.docker.compose.project` and also matches a configured label key
- **THEN** it is classified by the Compose project label, since it is the first matching rule

#### Scenario: A container carries none of the configured label keys but one further down the list
- **WHEN** a container carries the second key in `MACHINATOR_HUB_APP_LABELS` but not the first
- **THEN** it is classified by the second key

### Requirement: A container matching neither rule stays a bare container

A container matching neither rule SHALL NOT be discovered — it stays a bare container on whatever page or tool
lists a host's containers, exactly as before this existed.

#### Scenario: A container carries no application labels at all
- **WHEN** a container carries neither `com.docker.compose.project` nor any configured label key
- **THEN** it is not discovered
- **AND** it still appears as a bare container wherever a host's containers are listed

### Requirement: Machinator's own applications and managed databases are excluded rather than shown twice

A container whose compose project label carries an application id this organization actually deployed there,
or a managed database id it actually runs there, SHALL be excluded from discovered applications rather than
shown twice, since it is machinator's own and not a discovery. `Service.DiscoveredApplications` SHALL read the
exclusion set from the applications actually deployed on the host and the databases actually running there
(`ApplicationsOnHost` and `DatabasesOnHost`) — see the `deploys` spec for where the first id lands in the project
name, and the `databases` spec for the second.

#### Scenario: A container's compose project name is an application this organization deployed
- **WHEN** a container's `com.docker.compose.project` value is an application id this organization actually
  deployed on that host
- **THEN** the container is excluded from discovered applications rather than shown as a discovery

### Requirement: Discovered applications are grouped and returned deterministically

Containers SHALL be grouped by `(Name, Environment, Source)`; the result SHALL be sorted by `Name`, then
`Environment`, then `Source`. `DiscoverApplications` in `internal/hub` SHALL be a pure function over a host's
containers and nothing else — it takes no store handle and makes no call — so a test can drive it with a slice
of `model.Container` and read back a slice of `model.DiscoveredApplication` (`Name`, `Environment`, `Source`,
`Containers`).

#### Scenario: Two containers share the same Name, Environment and Source
- **WHEN** two containers on a host classify to the same `(Name, Environment, Source)`
- **THEN** they are grouped into one discovered application
- **AND** the result is sorted by `Name`, then `Environment`, then `Source`

### Requirement: Container labels travel from the agent's own report into the store

Every container's own Docker labels SHALL travel with it in `Container.Labels` from `collect.Docker`, sanitized
to keys under 256 bytes and at most 64 of them — see the `agent` spec. The store SHALL keep them in
`containers.labels`; nothing about a unit, a process or a listener SHALL carry labels, since none of them has any.

#### Scenario: A container's labels reach the store
- **WHEN** the agent reports a container carrying Docker labels
- **THEN** those labels reach the store in `containers.labels`, and discovery classifies the container from them

### Requirement: Discovered applications are surfaced through the API, MCP, and the dashboard

Discovered applications SHALL be surfaced as `GET /api/hosts/{host}/discovered`, as `get_host`'s own
`discovered_applications`, through the read-only `list_discovered_applications` tool, and on the host page's
"Discovered applications" table, above its raw containers. The fleet overview's own host rows SHALL carry
`discovered`, a plain count.

Each discovered application SHALL carry `health`, derived from its own containers with no bound check — see the
`application-health` spec — and one whose `Source` is `compose` SHALL also carry `state`, the `running`, `partial`
or `stopped` of the stack it is the same grouping as — see the `compose-stacks` spec; `state` is absent from one
classified by a configured label key.

#### Scenario: A client reads a host's discovered applications
- **WHEN** a client calls `GET /api/hosts/{host}/discovered`, reads `get_host`'s `discovered_applications`, or
  calls the `list_discovered_applications` tool
- **THEN** it receives that host's discovered applications

#### Scenario: The fleet overview lists a host with discovered applications
- **WHEN** the fleet overview lists a host that has discovered applications
- **THEN** that host's row carries `discovered`, a plain count
