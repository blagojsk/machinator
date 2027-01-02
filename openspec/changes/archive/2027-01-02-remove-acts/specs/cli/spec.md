## ADDED Requirements

### Requirement: hub update replaces the hub's own binary

`machinator hub update [--version v] [--github-token <t>] [--releases-repo <owner/repo>]` SHALL download, verify
and swap the hub's own binary, then print the `systemctl restart
machinator-hub` command an operator or a deploy pipeline still has to run — this command SHALL NOT touch systemd
itself. Run inside a container (detected by `/.dockerenv` or `MACHINATOR_IN_CONTAINER=1`), it SHALL instead print
the `docker compose pull && docker compose up -d` command to run and exit 0 without downloading anything.

#### Scenario: `hub update` inside a container prints compose commands instead of updating
- **WHEN** `machinator hub update` is run in a process where `/.dockerenv` exists or
  `MACHINATOR_IN_CONTAINER=1`
- **THEN** the command prints `docker compose pull && docker compose up -d` and exits 0
- **AND** it downloads nothing

#### Scenario: `hub update` never restarts systemd itself
- **WHEN** `machinator hub update` finishes downloading, verifying and swapping the binary outside a container
- **THEN** it prints the `systemctl restart machinator-hub` command for the operator to run
- **AND** it does not run that command itself

### Requirement: The `remote` command family reads a hub and keeps its snoozes

`machinator remote <command> --hub URL --token TOKEN` SHALL cover the API's read side and its snoozes:
`remote hosts`, `remote host <name>`, `remote events [--since]`, `remote overview` (the fleet summary), `remote logs
<host> <unit|container> [--since]` (a unit when the target ends in a systemd suffix such as `.service` or `--unit` is
given, a container otherwise), `remote stacks <host>` (the host's compose stacks — project, owner, state, services;
`--json` prints `GET /api/hosts/{host}/stacks`'s body unchanged), `remote snooze list|add|remove`, and
`remote openapi`, which SHALL print the OpenAPI document behind the read door, not unauthenticated,
and SHALL take `--hub` and `--token` like every other subcommand — see the `api` spec. Every subcommand but
`remote openapi` SHALL print a table;
`--json` SHALL print the response body exactly as the hub sent it, still failing the process when the hub reports
a failed command, the same as the table output already does. `--timeout` SHALL override how long a subcommand
waits for the hub, in seconds, past its own default of the hub's 30-second command timeout plus a margin.

#### Scenario: `remote logs` picks a unit or a container by name shape
- **WHEN** `machinator remote logs <host> <target>` is run and `<target>` ends in a systemd suffix such as
  `.service`, or `--unit` is given
- **THEN** the unit's log is read
- **AND** otherwise the container's is

#### Scenario: `--json` still fails the process on a failed command
- **WHEN** `machinator remote logs <host> <unit>` is run with `--json` and the hub reports a failed command
- **THEN** the response body is printed exactly as the hub sent it
- **AND** the process still fails, the same as the table output would

#### Scenario: `remote openapi` requires the same authentication as every other subcommand
- **WHEN** `machinator remote openapi --hub URL --token TOKEN` is run
- **THEN** the document is returned only because the token authenticates the read door

### Requirement: Project, environment, application and tag commands list and remove

`machinator project list|remove`, `env list|remove --project`, `app list [--project P] [--env E] [--host H]`, `app
remove APP --project P --env E` and `tag add|remove|list` SHALL read and trim the hierarchy an earlier release
stored. A removal SHALL remove the hub's rows alone and SHALL say so in the line it prints, which ends with
`its containers, DNS records and tunnels stay as they are`.

#### Scenario: An application is removed
- **WHEN** `machinator app remove storefront --project shop --env production` is run
- **THEN** it prints `removed storefront from the hub; its containers, DNS records and tunnels stay as they are`
- **AND** no command is queued for any host

### Requirement: Secrets key commands

`secrets rotate` and `secrets status` SHALL manage the key that stored values are sealed under. `secrets rotate` SHALL
need it: `--secrets-key` (`MACHINATOR_SECRETS_KEY`) or `--secrets-key-file` (`MACHINATOR_SECRETS_KEY_FILE`), and
against a hub in wrapped mode the file (`security` spec). `secrets status` SHALL NOT need one, because it opens no
ciphertext.

`secrets rotate --new-key <base64>` SHALL rotate a hub in direct mode and `secrets rotate` alone a hub in wrapped
mode, each refused in the other mode with the text the `security` spec gives. `secrets status` SHALL print what
the `security` spec says and no key.

#### Scenario: `secrets status` needs no secrets key
- **WHEN** `machinator secrets status` is run with no `--secrets-key`, `--secrets-key-file` or their variables given
- **THEN** the command succeeds

### Requirement: Hub backup commands

`machinator hub backup`, `machinator hub restore [--key <object key>] [--file <base name>]` and
`machinator hub restore-drill` SHALL be management commands run on the hub's own host, dispatched before the
hub's own flags as `hub update` is, and listed in the usage text. They SHALL behave as the `hub-backup` spec
says and read the settings the `configuration` spec lists. None SHALL open the store, start a listener, or
reach a running hub; each works with the hub stopped.

They are the platform operator's commands on the hub's own host, with no token and no organization: none
changes a host through the hub or the hub's configuration, so none carries a scope or writes an `action`
event, as `hub update` does not. No route and no MCP tool SHALL run a hub backup, a restore or a drill: a token
belongs to one organization and the dump holds every organization's rows.

`hub restore` SHALL write the dump to its standard output and everything else to standard error. Each command
SHALL exit zero on success and non-zero otherwise, and an argument it does not know SHALL be refused.

#### Scenario: The commands are listed

- **WHEN** `machinator help` is run
- **THEN** its output names `hub backup`, `hub restore` and `hub restore-drill`

#### Scenario: A backup runs with the hub stopped

- **WHEN** `machinator hub backup` runs on a host whose hub is stopped and whose PostgreSQL is up
- **THEN** the dump is taken and uploaded

#### Scenario: Restore keeps its streams apart

- **WHEN** `machinator hub restore` runs without `--key`
- **THEN** standard output carries the dump's bytes and nothing else
- **AND** standard error carries the key that was taken

## MODIFIED Requirements

### Requirement: Organization scoping of the project hierarchy commands

Unlike `host list` and `token list`, the project, environment, application and tag commands SHALL all act inside
one organization rather than across the hub — a project only means anything inside one — with `--org` following
the same rule as the operator's commands. `secrets rotate` SHALL be the exception, because it re-encrypts the
whole hub.

#### Scenario: Project-hierarchy commands act inside one organization
- **WHEN** `machinator app list --org <org>` is run
- **THEN** it lists applications inside that one organization, never across the hub

#### Scenario: `secrets rotate` re-encrypts the whole hub, not one organization
- **WHEN** `machinator secrets rotate --new-key` is run
- **THEN** it re-encrypts every organization's secrets, unlike every other command in this family

## REMOVED Requirements

### Requirement: Self-update commands

**Reason**: `host update` and `fleet update` are gone: the hub updates no agent.

**Migration**: run `deploy/install.sh agent` on the host. "hub update replaces the hub's own binary" keeps `hub
update`.

### Requirement: Docker cleanup scheduling

**Reason**: machinator only monitors; the `cleanup` commands are gone.

**Migration**: none in machinator; prune on the host with Docker's own commands.

### Requirement: The `remote` command family

**Reason**: `remote restart`, `remote deploy` and `remote deployments` are gone, and `remote stacks` lists no
cleanup schedules.

**Migration**: "The `remote` command family reads a hub and keeps its snoozes" keeps the rest.

### Requirement: Database and storage management

**Reason**: machinator only monitors; the `db` and `storage` commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Project, environment, application and tag hierarchy

**Reason**: nothing can be deployed, so `project add`, `env add`, `app add`, `app set` and the deploy commands are
gone.

**Migration**: "Project, environment, application and tag commands list and remove" keeps the rest.

### Requirement: Variable and secrets management

**Reason**: the `var`, `source` and `registry` commands are gone.

**Migration**: "Secrets key commands" keeps `secrets rotate` and `secrets status`.

### Requirement: Application source and build configuration

**Reason**: machinator only monitors; `app add`, `app set` and the deploy commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Partial updates via `app set`

**Reason**: machinator only monitors; `app add`, `app set` and the deploy commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Git source management

**Reason**: machinator only monitors; the `source` commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Registry credential management

**Reason**: machinator only monitors; the `registry` commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Domain and proxy management

**Reason**: machinator only monitors; `app domain`, `host proxy` and `host wildcard` are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Tunnel credential and host tunnel management

**Reason**: machinator only monitors; `tunnel credential` and `host tunnel` are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Deployment and rollback commands

**Reason**: machinator only monitors; `app deploy`, `app rollback`, `app deployments` and `app hook` are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Runbook management and human approval

**Reason**: machinator only monitors; the `runbook` commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Cloud credential and server provisioning commands

**Reason**: machinator only monitors; the `cloud` commands are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables; a server is managed
at its provider.

### Requirement: Preview management `machinator app preview list [PROJECT]`, `app preview settings PROJECT ENV APP

**Reason**: machinator only monitors; the `app preview` commands are gone. This heading had also swallowed the
requirement on the hub backup commands.

**Migration**: none for previews. "Hub backup commands" states the other half, unchanged.
