## MODIFIED Requirements

### Requirement: What an earlier release stored is kept and harms nothing

The hub SHALL keep the tables of the removed features and every row in them, SHALL add no migration for their removal,
and SHALL keep deleting by age what an earlier release deleted by age, stored backups excepted. A value sealed under
the secrets key SHALL stay sealed, SHALL be rotated with the rest, and SHALL keep a hub from starting without its key,
as in 1.0.0, until the operator retires the key (`security` spec), which empties the value and keeps its row. An alert
rule on an engine metric SHALL stay listed and removable, and SHALL never fire or stop another rule from being
evaluated; a new one SHALL be refused as any unknown metric is.

The rows of projects, environments, applications and managed databases SHALL go on deciding what a narrowed member and a
restricted token reach, and which containers are machinator's own.

#### Scenario: A restricted token reads another project's container
- **WHEN** a hub holds two projects with an application each, deployed by an earlier release, and a token restricted to
  the first asks for the logs of the second's container, or follows them
- **THEN** it gets the 403 it got in 1.0.0, a stream's id of that container answers 404, and the host's containers are
  listed as before

#### Scenario: A narrowed member reads the container of their own project
- **WHEN** the same token, or a member with a grant on the first project alone, asks for the logs of the first's
  container, or follows them
- **THEN** both work

#### Scenario: An old deploy is not discovered
- **WHEN** a host runs containers that an earlier release deployed
- **THEN** they are not listed as a discovered application, and their stack names its owner

#### Scenario: The release before is put back
- **WHEN** 1.0.0 runs again on a database this release has used, and the secrets key was not retired
- **THEN** it starts, its agents report, and every row an earlier release stored is there

#### Scenario: A rule on an engine metric is stored
- **WHEN** the hub evaluates its alert rules and one names an engine metric
- **THEN** that rule opens nothing, the other rules are evaluated, and no error is logged
