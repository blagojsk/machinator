# monitor-only Specification

## Purpose

What machinator never does, and how every door says so: it reads hosts and reports on them, and changes nothing on a
host or at a provider. Where another spec describes an act, this one wins.

## Requirements

### Requirement: Machinator changes nothing outside itself

Machinator SHALL read hosts and report on them, and SHALL NOT change a host, or a server, a tunnel or a DNS record at a
provider. No flag, environment variable, token scope, role or stored row SHALL change that. Where another spec describes
a deploy, a rollback, a restart or any other lifecycle act, a cleanup, a managed database or its backup, a task, a
runbook run, a terminal, a domain, a proxy, a tunnel, a cloud server, a preview, a stack reapply, an engine
configuration or an agent update started from the hub, this requirement SHALL win over it: the act is refused or never
starts. An act that changes only the hub's own rows SHALL work as its spec says, and SHALL send nothing to a host or a
provider.

#### Scenario: A setting cannot bring acting back
- **WHEN** an agent runs with `MACHINATOR_AGENT_MONITOR_ONLY=false` and a token with the `act` scope asks for a restart
- **THEN** the hub refuses, and the agent would refuse it too

#### Scenario: An engine is removed
- **WHEN** an engine target is removed from a host
- **THEN** its row is gone and no command is queued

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

### Requirement: An act is refused with one sentence at every door

A request for an act in the table below SHALL be refused with `refused: machinator only monitors` before its input is
judged, any row is written, any provider is called or any command is queued, and SHALL write no event. Everything that
says who is asking SHALL come first and answer as before: a missing credential, the `act` scope, a role, a restricted
token, and 404 for what the caller cannot see.

| Act | API | MCP tool |
|---|---|---|
| unit restart, start, stop, enable, disable | `POST /api/hosts/{host}/units/{unit}/<verb>` | `<verb>_unit` |
| container restart, start, stop | `POST /api/hosts/{host}/containers/{container}/<verb>` | `<verb>_container` |
| stack start, stop, restart | `POST /api/hosts/{host}/stacks/{stack}/<verb>` | `<verb>_stack` |
| agent update | `POST /api/hosts/{host}/update` | `update_agent` |
| engine target added or changed | `POST /api/hosts/{host}/engines` | `set_engine` |
| cleanup schedule added, cleanup run | `POST /api/hosts/{host}/cleanup`, `…/cleanup/run` | `create_cleanup_schedule`, `run_cleanup` |
| runbook added or changed | `POST /api/runbooks`, `PUT /api/runbooks/{id}` | `create_runbook`, `update_runbook` |
| runbook run, run approved | `POST /api/runbooks/{id}/run`, `POST /api/runbook-runs/{id}/approve` | `start_runbook`, none |
| task added, task run | `POST …/applications/{app}/tasks`, `…/tasks/{id}/run` | none, `run_application_task` |
| deploy, rollback | `POST …/applications/{app}/deploy`, `…/rollback` | `deploy_application`, `rollback_application` |
| deploy webhook secret | `POST …/applications/{app}/hook` | none |
| preview settings, preview added, preview removed | `PUT …/previews/settings`, `POST …/previews`, `DELETE /api/previews/{id}` | `set_preview_settings`, `create_preview`, `remove_preview` |
| domain set, domain removed | `POST …/applications/{app}/domains`, `DELETE …/domains/{id}` | `set_domain`, `remove_domain` |
| proxy on or off, wildcard domain | `POST /api/hosts/{host}/proxy`, `…/wildcard` | `enable_proxy`, none |
| tunnel or relay attached, detached | `POST /api/hosts/{host}/tunnel`, `DELETE` of the same | `attach_tunnel`, `detach_tunnel` |
| database added, destroyed, backed up, schedule set | `POST …/environments/{env}/databases`, `…/{db}/destroy`, `…/{db}/backup`, `…/{db}/schedule` | `create_database`, `destroy_database`, `backup_database`, `set_backup_schedule` |
| backup verified, restored | `POST /api/backups/{id}/verify`, `…/restore` | `verify_backup`, `restore_backup` |
| server provisioned, deleted, rebooted | `POST /api/cloud/servers`, `DELETE /api/cloud/servers/{id}`, `…/reboot` | `provision_server`, `delete_server`, `reboot_server` |
| terminal opened, stack or tunnel reapplied | the dashboard only | none |

Every other route and tool SHALL work as its spec says; what it changes is the hub's own rows.

- The API SHALL answer 403 with `{"error": "refused: machinator only monitors"}`.
- The application and the GitHub deploy webhook SHALL answer the same 403 to every request, before any lookup and
  without reading the signature.
- An MCP tool SHALL stay in the catalogue and answer the sentence as its tool error.
- The dashboard SHALL show the sentence where it shows any other refusal.
- The CLI SHALL print it and exit 1. The commands that write to the database or call a provider themselves SHALL refuse
  before they do: `app deploy`, `app rollback`, `app hook`, `app task add`, `runbook add`, `runbook run`, `runbook
  approve`, `cloud server add` and `cloud server remove`. So SHALL `host update` and `fleet update`, whichever release
  the hub runs. Every other command prints what the hub answers. `hub update` SHALL work as before, since it updates the
  program it is.

#### Scenario: A deploy is asked for over the API
- **WHEN** a token with the `act` scope calls `POST …/applications/{app}/deploy`
- **THEN** the hub answers 403 with the sentence and no deployment row exists

#### Scenario: Who is asking comes first
- **WHEN** a token without the `act` scope calls `restart_unit`, or a viewer of a project asks for its deploy
- **THEN** each gets the refusal it got before, and not the sentence

#### Scenario: A host the caller cannot see
- **WHEN** a token asks for a restart on a host of another organization
- **THEN** the hub answers 404

#### Scenario: A server is asked for
- **WHEN** a person asks for a cloud server to be created, rebooted or deleted, in the dashboard, over the API or with
  the CLI
- **THEN** the provider receives no request and no row changes

#### Scenario: A push webhook arrives
- **WHEN** a deploy webhook is called, with a valid signature, a wrong one or none, for an id that exists or not
- **THEN** every answer is the same 403

### Requirement: Removing a record removes the record alone

Removing a project, an environment, an application, a database's record, an engine target, a schedule, a task, a runbook
or a credential SHALL remove the hub's rows as its spec says, and SHALL send nothing to a host and nothing to a
provider. What a removed row named, a container, a DNS record or a tunnel among them, SHALL stay as it is, and the CLI
SHALL say so when it has removed a project, an environment or an application. An application with live previews SHALL
still refuse to be removed. A cloud or a tunnel credential SHALL be removed while a server or a host names it, whatever
another spec says, since neither can be deleted or detached any more and a provider's token could otherwise never leave
the hub: the server keeps its row, and the host is no longer shown as reached through a tunnel.

#### Scenario: A project whose domain is served through a tunnel is removed
- **WHEN** a project is removed that has a domain on a host behind a Cloudflare tunnel
- **THEN** its rows are gone, the provider receives no request and no command is queued

#### Scenario: A credential is removed while it is in use
- **WHEN** a cloud credential with a running server, or a tunnel credential a host is attached through, is removed
- **THEN** the credential is gone, the server's row stays, the host names no tunnel,
  and the provider receives no request

### Requirement: No loop of the hub acts

The hub SHALL NOT start queued deploys, approved runbook runs, due cleanups, due backups, due tasks, the polling of
cloud servers and previews, the removal of previews or the configuration of engines, neither when it starts nor on a
ticker, and SHALL log no error and write no event for a schedule that is due. It SHALL prune no stored backup.

When it starts, the hub SHALL mark `failed` every deployment that is `queued` or `running` and every runbook run that is
approved or `running`, so none is shown as under way for ever and none starts if an older release is put back. A cloud
server left `creating` or `deleting` SHALL be marked `failed` too, with an event that says it may still exist at its
provider. It SHALL write the events those failures write today, once. A run that waits for an approval stays, and can be
rejected. Every loop that monitors SHALL run as before, and ended snoozes SHALL be released.

#### Scenario: Schedules are due and nothing happens
- **WHEN** the hub runs with a cleanup, a backup and a task that are due
- **THEN** no command is queued, no row of them changes, and no event and no error is written

#### Scenario: A deploy was queued before the upgrade
- **WHEN** the hub starts with a deployment that is `queued` and one that is `running`
- **THEN** both are `failed`, and no command is queued

#### Scenario: A host with engine targets reports
- **WHEN** a host that has engine targets sends a report without an `engines_revision`
- **THEN** the report is stored and no command is queued

### Requirement: No engine is sampled

An agent learns which database or web server to sample from a command, so no agent SHALL sample one any more, as no
monitor-only agent did before. Stored engine samples SHALL stay readable until retention removes them. An alert rule on
an engine metric SHALL stay stored and, with no new sample, SHALL open nothing. The engines page SHALL say that engines
are no longer sampled.

#### Scenario: A hub with an engine rule is upgraded
- **WHEN** a host with engine targets reports after the upgrade and its agent has restarted
- **THEN** its report carries no engine sample, and a person who opens its engines reads that none is taken
