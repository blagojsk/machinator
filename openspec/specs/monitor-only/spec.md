# monitor-only Specification

## Purpose

What machinator never does, and how every door says so: it reads hosts and reports on them, and changes nothing on a
host or at a provider. Where another spec describes an act, this one wins.

## Requirements

### Requirement: The hub queues no command but the log kinds

The hub SHALL queue `unit_logs`, `container_logs`, `stream_unit_logs` and `stream_container_logs` and no other kind, for
an agent host and for a host in SSH mode alike. Any other kind SHALL be refused where a command is made and again where
it is queued, before anything reaches the queue, with the error `refused: machinator only monitors`.

#### Scenario: Another kind reaches the queue
- **WHEN** any part of the hub asks the broker for a kind other than the four
- **THEN** it gets `refused: machinator only monitors` and the host's queue stays empty

#### Scenario: Logs are read
- **WHEN** a unit's or a container's log is asked for, or followed live
- **THEN** the command is queued and answered as before

### Requirement: No door offers an act

The API, MCP, the CLI and the dashboard SHALL offer no act on a host or at a provider, and nothing that exists only for
one. A removed route SHALL answer 404 as an unknown path does, or 405 where another method of its path stays; a removed
tool SHALL NOT be listed and SHALL be an unknown tool when called, and a removed CLI command SHALL be an unknown
command and exit 2. None SHALL answer `refused: machinator only monitors`, which is the broker's alone.

Gone with 2.0.0: unit, container and stack lifecycle; cleanup schedules and runs; the agent update from the hub, with
`GET /api/agent/release/{version}/{arch}`; deploys, rollbacks, runtime settings, variables, git sources, registries and
the two deploy webhooks; previews; domains, the proxy and wildcard domains; tunnels and tunnel credentials; managed
databases, backups and storage targets; tasks; runbooks; cloud servers and cloud credentials; the web terminal; engine
targets and engine series. Creating or changing a project, an environment or an application is gone too.

#### Scenario: A deploy is asked for
- **WHEN** a token with the `act` scope calls `POST …/applications/{app}/deploy`, or the tool `deploy_application`
- **THEN** the first answers 404 and the second is an unknown tool, and nothing is written

#### Scenario: A push webhook arrives
- **WHEN** a forge calls a deploy webhook of an earlier release
- **THEN** it gets 404

#### Scenario: What monitors is still there
- **WHEN** the routes, the tools, the commands and the pages are compared with those of 1.0.0
- **THEN** every one that is not named above is present with the same name, input and answer, a host's `proxy_enabled`,
  `tunnel_id` and `wildcard_domain` included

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

### Requirement: An agent and a hub of 1.0.0 work with this release

An agent of 1.0.0 SHALL report to this hub and answer its log commands, and an agent of this release SHALL do so with a
hub of 1.0.0. A key of a report or a command that a removed feature used SHALL be ignored where it arrives. An agent
SHALL answer every kind but the four log kinds with `refused: this agent is monitor-only`, one it has never heard of
included. A flag or a variable that an earlier release read for a removed feature SHALL be accepted, SHALL change
nothing and SHALL be named in the log once. A variable that only `deploy/compose.yml` passed on reaches no program and
is named nowhere.

#### Scenario: The hub is upgraded first
- **WHEN** an agent of 1.0.0 reports to this hub and its log is followed
- **THEN** both work

#### Scenario: An older hub asks for a deploy
- **WHEN** a hub older than 1.0.0 sends an agent of this release `deploy_application`
- **THEN** the agent answers `refused: this agent is monitor-only`

#### Scenario: A unit of an earlier install starts
- **WHEN** an agent is started with `--deploy-root` and `--act-units`
- **THEN** it starts, reports, and says once that they do nothing

### Requirement: Machinator holds no code that changes anything outside itself

Machinator SHALL read hosts and report on them, and SHALL NOT change a host, or a server, a tunnel or a DNS record at a
provider. No flag, environment variable, token scope, role or stored row SHALL change that. The program SHALL hold no
code that does. `hub update`, which a person runs on the hub's own host to replace the program it is, and what `hub
backup` writes to its bucket are the two exceptions.

#### Scenario: A setting cannot bring acting back
- **WHEN** an agent runs with `MACHINATOR_AGENT_MONITOR_ONLY=false` and an older hub sends it a restart
- **THEN** it refuses

### Requirement: Removing a project, an environment or an application removes its rows alone

Removing a project, an environment or an application SHALL remove the hub's rows alone, those that hang under it
included, and SHALL send nothing to a host and nothing to a provider. What a removed row named, a container, a DNS
record or a tunnel among them, SHALL stay as it is, and the CLI SHALL say so. Live previews of an application SHALL NOT
keep it from being removed: their rows go with it, and so do the applications that held them. The application that holds
a preview, and the environment it is in, SHALL be removable like any other, and the preview's row goes with it.

#### Scenario: A project whose domain is served through a tunnel is removed
- **WHEN** a project is removed that has a domain on a host behind a Cloudflare tunnel
- **THEN** its rows are gone, the provider receives no request and no command is queued

#### Scenario: An application with a live preview is removed
- **WHEN** an application is removed that has a preview an earlier release deployed
- **THEN** both are gone from the hub, no command is queued, and the CLI says that containers stay

### Requirement: The hub only monitors, and settles at its start what an older release left

Every ticker of the hub SHALL monitor, notify, or delete the hub's own history by age. When it starts, the hub SHALL
mark `failed` every deployment that is `queued` or `running`, every backup that is `running`, every runbook run that is
waiting for an approval, approved or `running`, and every cloud server left `creating` or `deleting`, so that none
starts if an older release is put back. It SHALL resolve the alert of a run that waited. It SHALL write one warning
event for each of them, once: `deploy_failed`, `backup_failed`, `runbook_failed` or `server_failed`, with the
application, database, runbook or server as its subject and with its host where there is a single one the hub knows. A
deployment for several hosts is one event. The event of a deployment that was `running` SHALL name each host that may be
half done, a removed one by its id, and a server's SHALL say that it may still exist at its provider. The rows and their
events SHALL be stored together or not at all. None of these events SHALL open an alert, since
nothing would resolve it.

#### Scenario: A hub older than 1.0.0 is upgraded straight to this release
- **WHEN** it starts with a deployment `queued`, a run that waits for an approval and a server `creating`
- **THEN** all three are `failed` with one warning event each, the run's alert is resolved, no command is queued, and a
  second start writes nothing

#### Scenario: A deployment was under way on two hosts
- **WHEN** the hub starts with a deployment `running` on one host and `queued` on another
- **THEN** one `deploy_failed` event for the application names the first host as one that may be half done, and opens no
  alert
