# The command line

## Purpose

`machinator` — also invoked as `mach`, a symlink `make install` and the installer create, with usage and messages
following whichever name was invoked — is the operator's and the tenant's tool for what the hub keeps. Most
subcommands open the database directly, so they work whether or not a hub is running; `remote` talks to a running
hub over `--hub`/`--token` exactly as the API and MCP do. It is also the self-update mechanism for the hub.

## Requirements

### Requirement: Organization management

`machinator org add <name>` SHALL create an organization, and `machinator org list` SHALL show every organization
together with its host count.

#### Scenario: Listing organizations shows host counts
- **WHEN** an operator runs `machinator org list`
- **THEN** the output shows each organization together with the number of hosts it holds

### Requirement: Member and platform-operator management

`machinator user add --org <org> --email <e> --name <n> --role owner|admin|operator|viewer` SHALL create a member
of an organization and print a generated password once. When the email is already known to the hub, the command
SHALL instead grant that person the new membership and print nothing. `machinator admin add --email <e>
--name <n>` SHALL create the platform operator the same way, with no membership in any organization.

#### Scenario: A known email gains a membership instead of a new account
- **WHEN** `machinator user add` is run with an email the hub already knows
- **THEN** the existing person gains the new membership
- **AND** no password is printed

#### Scenario: A new member's password is printed once
- **WHEN** `machinator user add` is run with an email the hub does not know
- **THEN** the command creates the member and prints a generated password
- **AND** the password is never shown again

`machinator user invite --email <e> --role owner|admin|operator|viewer [--org <org>] [--smtp-url <url>]
[--public-url <url>]` SHALL create an invitation to the organization, as the platform operator, and print the
one-time link once with the moment it stops working. `--smtp-url` and `--public-url` default to
`MACHINATOR_SMTP_URL` and `MACHINATOR_HUB_PUBLIC_URL`; the command SHALL print `sent to <email>` or `not sent:
<reason>` before the link, and a `--smtp-url` that cannot be parsed SHALL be a usage error naming the flag. It
opens the database directly as `machinator user add` does, goes through `Service.CreateInvitationAs`, and records
an `action` event naming the operating-system account that ran it. It SHALL have no `remote` form.

#### Scenario: An invitation's link is printed once
- **WHEN** `machinator user invite --email <e> --role operator` is run for an email that is not a member
- **THEN** the command prints the link `/invite/<token>` (with the hub's public URL before it when one is set)
  and when it expires
- **AND** an `action` event names the operating-system account as actor

### Requirement: Agent host management

`machinator host add <name> --org <org>` SHALL create a host and print its token once. `machinator host list`
SHALL show each host's mode alongside the rest, and `machinator host remove <host>` SHALL remove one.

#### Scenario: A host's token is printed once
- **WHEN** an operator runs `machinator host add <name> --org <org>`
- **THEN** the host is created and its token is printed
- **AND** the token is never shown again by any command

### Requirement: SSH host management and key trust

`machinator host add <name> --ssh <user>@<host>[:<port>] --key <path>` SHALL create an SSH host instead and SHALL
print no token, because there is none: the hub authenticates with the key at `<path>`, which MUST exist and is
recorded absolute, and the host's own public key is pinned by the poller on its first successful connection rather
than by this command, which does not connect. The target SHALL split at its last `@`, so a user name containing
one still works, and an IPv6 address is bracketed. `machinator host ssh-trust <host>` SHALL forget a pinned key so
the next connection pins whatever the host presents — the one way out of a refused connection, and deliberately a
person's decision.

#### Scenario: Adding an SSH host prints no token
- **WHEN** an operator runs `machinator host add <name> --ssh <user>@<host>:<port> --key <path>`
- **THEN** the host is created with no token, because SSH mode has none
- **AND** the host's public key is pinned only on the poller's first successful connection

#### Scenario: Forgetting a pinned key allows re-pinning
- **WHEN** `machinator host ssh-trust <host>` is run
- **THEN** the host's pinned key is forgotten
- **AND** the next connection pins whatever key the host presents

### Requirement: API token lifecycle

`machinator token create --name <name> --org <org> --scopes read,act [--expires <duration>|<Nd>] [--project <name>]`
SHALL print an API token once, with `--expires` empty by default meaning never and `--project` empty by default
meaning every project; a project that does not exist in the organization is an error and no token is made.
`machinator token list` SHALL show the project a token is restricted to (`all` when it is not), the client
that holds it and the person who consented to it (`-` for a token `token create` made), `expires_at` and
`revoked_at` alongside the rest. `machinator token revoke <id>` SHALL mark a token revoked without deleting its
row, and `machinator token rotate <id>` SHALL create a new secret under the same name, scopes and expiry and mark
the old id revoked once the new one exists, printing the new secret once.
`machinator token create` and each of these SHALL write an `action` event in the token's organization, naming the
operator as `user invite` does, with the token's name as its subject and the message `token <name> created`,
`token <name> revoked` or `token <name> rotated`; the event SHALL NOT contain the secret. A creation, a revoke
and a rotation SHALL be written in one transaction with their event.

#### Scenario: A token's secret is printed once
- **WHEN** an operator runs `machinator token create --name <name> --org <org> --scopes read,act`
- **THEN** the token secret is printed once
- **AND** it is never retrievable from the hub again

#### Scenario: A token restricted to a project says so
- **WHEN** an operator runs `machinator token create --name <name> --scopes read --project <name>`
- **THEN** the output says the token is restricted to that project
- **AND** `machinator token list` shows the project in its own column

#### Scenario: Rotating a token keeps its name, scopes and expiry
- **WHEN** an operator runs `machinator token rotate <id>`
- **THEN** a new secret is created under the same name, scopes and expiry as the old token
- **AND** the old token id is marked revoked only once the new secret exists

#### Scenario: A token command whose event cannot be written fails and says so
- **WHEN** `machinator token create`, `machinator token rotate` or `machinator token revoke` cannot write its event
- **THEN** the error is reported on stderr, the exit is non-zero and no secret is printed
- **AND** the change was written in the same transaction as its event, so nothing changed, and the same command run
  again completes and leaves exactly one event

#### Scenario: Creating, revoking or rotating a token leaves an event
- **WHEN** an operator runs `machinator token create`, `machinator token revoke <id>` or `machinator token rotate <id>`
- **THEN** an `action` event in the token's organization names the operator and the token

### Requirement: Notification channel management

`machinator channel add --name <name> --kind <kind> --config <json> --org <org>` SHALL create a notification
channel, its config the same JSON object the kind's row in the `hub` spec describes. `machinator channel list`
and `machinator channel remove <id>` SHALL manage them.

#### Scenario: A channel's config is the kind's own JSON shape
- **WHEN** `machinator channel add` is run with `--kind <kind> --config <json>`
- **THEN** the channel is created with that JSON object as its config

### Requirement: Alert route management

`machinator route add --channel <name> [--kind <kind>] [--host <host>] --min-severity <severity> --org <org>`
SHALL create a route. `machinator route list` and `machinator route remove <id>` SHALL manage those.

#### Scenario: A route filters by minimum severity
- **WHEN** `machinator route add` is run with `--min-severity <severity>`
- **THEN** the route is created with that minimum severity

### Requirement: Status page management

`machinator status-page add --slug <slug> --title <title> --org <org> [--description <text>] [--checks
<id,id,...>]` SHALL create a status page. `machinator status-page list` and `machinator status-page remove <id>`
SHALL manage those the same way.

#### Scenario: A status page is created with a set of checks
- **WHEN** `machinator status-page add` is run with `--checks <id,id,...>`
- **THEN** the status page is created carrying that set of checks

### Requirement: Threshold alert rule management

`machinator rule add --name <name> --org <org> --metric <metric> --op gt|lt --threshold <n> [--host <host>]
[--for <seconds>] [--severity info|warning|critical]` SHALL create a threshold alert rule; `machinator rule list`
and `machinator rule remove <id>` SHALL manage those the same way — see the `ai-operations` spec.

#### Scenario: A rule is scoped to one host
- **WHEN** `machinator rule add` is run with `--host <host>`
- **THEN** the rule is created against that host alone rather than every host in the organization

### Requirement: Organization scoping of management commands

`--org` MAY be left out while the hub has exactly one organization — which is every hub upgraded from v0.1, whose
rows are all in `default` — and MUST be given once there are more. The listings and the lookups that back
`remove`, `revoke` and `rotate` for organizations, members, hosts, tokens, channels, routes, status pages and
rules SHALL read across organizations and print which organization each row is in, because these are the
operator's tool and not a tenant's. All of the organization, member, host, token, channel, route, status page and
rule commands SHALL open the database directly, so they work whether or not the hub is running.

#### Scenario: A hub upgraded from v0.1 needs no `--org`
- **WHEN** a hub holds exactly one organization, `default`
- **THEN** the commands in this section accept no `--org` flag and act on `default`

#### Scenario: A multi-organization hub requires `--org`
- **WHEN** a hub holds more than one organization
- **THEN** the commands in this section require `--org` to be given

#### Scenario: These commands work whether or not the hub is running
- **WHEN** the organization, member, host, token, channel, route, status page and rule commands are run against a
  database with no hub process attached
- **THEN** they still succeed, because they open the database directly rather than reaching a running hub

### Requirement: Plan and organization-plan management

`machinator plan list` SHALL show the hosted mode's plans, and `machinator plan set <id> [--name <n>] [--host-limit
<n>] [--price <minor>] [--currency <code>] [--provider-ref <link>] [--active] [--sort <n>]` SHALL create or correct
one, changing only the flags actually given. `machinator org plan <org> <plan>` SHALL be the operator's override
that moves an organization onto a plan with no payment, and `machinator org enable <org>` SHALL clear a lapsed
subscription's `disabled_at`. Both `org plan` and `org enable` SHALL write an `action` event naming the program
and the account it was run under, since there is no authenticated identity at a prompt. All four SHALL exist in
both modes: a plan is a row either way, and the hosted switch is what decides whether anything enforces it — see
the `hosted-mode` spec.

#### Scenario: Moving an organization onto a plan writes an action event
- **WHEN** an operator runs `machinator org plan <org> <plan>`
- **THEN** the organization is moved onto that plan with no payment taken
- **AND** an `action` event is written naming the program and the account the command ran under

#### Scenario: Plan commands work on a self-hosted hub
- **WHEN** `machinator plan list` or `machinator plan set` is run on a hub not started in hosted mode
- **THEN** the command still succeeds, because a plan is a row whether or not anything enforces it

### Requirement: Event log export

`machinator events export --org <org> [--since <duration>|<Nd>|<RFC 3339>] --format jsonl|csv` SHALL read the
organization's event log directly from the database and write it to stdout in the format asked for, oldest first.
An empty `--since` SHALL export everything the retention window has not pruned yet.

#### Scenario: Exporting with no `--since` exports the retained history
- **WHEN** `machinator events export --org <org> --format jsonl` is run with no `--since`
- **THEN** every event the retention window has not pruned is written to stdout, oldest first

### Requirement: Binary name and usage text

`mach` SHALL be a symlink to the same binary, created by `make install` and by the installer, and usage and
messages SHALL follow whichever name was invoked.

#### Scenario: Usage text names the invoked binary
- **WHEN** the binary is invoked as `mach` rather than `machinator`
- **THEN** its usage and error messages name `mach`

### Requirement: Help text shows no value from the environment

A command's usage text SHALL NOT show the value of a text flag that was taken from the environment, whether the usage
was asked for with `-h` or follows a mistake in how the command was typed. It SHALL still name the variable, and
while the variable is unset SHALL show the flag's built-in default.

#### Scenario: Help on a host whose environment holds the database address
- **WHEN** `machinator host add -h` runs with `MACHINATOR_DATABASE_URL` set to an address with a password
- **THEN** the text names `MACHINATOR_DATABASE_URL` and shows neither the address nor the password

#### Scenario: A wrong flag
- **WHEN** a command is given a flag it does not have while a token is in the environment
- **THEN** the usage that follows the error does not show the token

#### Scenario: A built-in default
- **WHEN** `machinator hub -h` runs with no variable set
- **THEN** it shows the default listen address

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

### Requirement: The platform operator resets a second factor from the hub's own host

`machinator user reset-two-factor --email <e>` SHALL clear that user's second factor as the organizations spec
defines clearing (the secret, the flag, the counters, the lock and every recovery code), end every session the
user holds, and print
`second factor reset for <email>`. It SHALL open the database directly through `MACHINATOR_DATABASE_URL` /
`--database-url`, like `machinator user add`, and SHALL have no `remote` form, no API route and no MCP tool: it
runs where the database is reachable, which is the hub's host.

It SHALL record an `action` event with subject the user's email, message `second factor reset for <email>` and
as actor the program and the account it ran under: one event in every organization the user is a member of,
and, for a user who is a member of none (the platform operator), one in the organization `default` (id
`00000000`).

`--email` SHALL be required. An email the hub does not know SHALL be an error, `no user with email <e>`, with a
non-zero exit. A user whose `totp_enabled` is false and who has no stored secret SHALL print
`<email> has no second factor`, exit zero and write nothing.

#### Scenario: A locked-out platform operator is reset
- **WHEN** `machinator user reset-two-factor --email admin@example.com` runs for a user with `is_admin` set
- **THEN** their second factor, recovery codes and sessions are gone
- **AND** an `action` event in the organization `default` names the program and the account as actor

#### Scenario: A locked second step is unlocked
- **WHEN** the command runs for a user whose `totp_locked_until` is in the future
- **THEN** `totp_failures` is 0 and `totp_locked_until` is NULL

#### Scenario: A member of two organizations
- **WHEN** the command runs for a user who is a member of two organizations
- **THEN** each of the two organizations gets one `action` event

#### Scenario: An unknown email
- **WHEN** the command runs with an email the hub does not know
- **THEN** it exits non-zero with `no user with email <e>` and writes nothing

#### Scenario: A user with no second factor
- **WHEN** the command runs for a user who never enrolled
- **THEN** it prints `<email> has no second factor`, exits zero and records no event

### Requirement: Snooze management

`machinator snooze add --level org|host|subject [--host <host>] [--subject <name>] [--unsnooze] (--for <duration> |
--until <time>) [--reason <text>] [--min-severity <severity>] --org <org>` SHALL add a snooze;
`machinator snooze list --org <org>` and `machinator snooze remove <id> --org <org>` SHALL manage them, locally and
through `machinator remote`. `snooze list` SHALL print each snooze's held alerts under it.

#### Scenario: Snooze a host for planned work
- **WHEN** `machinator snooze add --level host --host web-2 --for 1h --reason upgrade --org acme` is run
- **THEN** the snooze is stored and printed with its id and `until`

### Requirement: host add --check says whether a host can be added, and adds nothing

`machinator host add NAME --org ORG --check` SHALL open the database as `host add` does and SHALL create nothing
and print no token. It SHALL exit 0 printing `host NAME can be added to ORG` when the name is free in that
organization and, where plan limits are enforced, the organization's plan allows one more host. It SHALL exit 1 with
`host "NAME" already exists` when the name is taken, and with the same plan-limit error `host add` gives when the
limit is reached. `--check` with `--ssh` SHALL be a usage error.

#### Scenario: The plan is full
- **WHEN** `host add web-3 --org acme --check` runs on a hosted hub where `acme` is on a plan of 2 hosts and has 2
- **THEN** it exits 1 with the plan-limit error, and `host list` is unchanged

#### Scenario: The name is free
- **WHEN** `host add web-3 --org acme --check` runs and nothing refuses it
- **THEN** it prints `host web-3 can be added to acme`, exits 0, and no host row exists for `web-3`

### Requirement: host rotate gives an agent host a new token and ends the old one

`machinator host rotate HOST --org ORG` SHALL replace the stored SHA-256 of an agent host's token with that of a new
16-byte random token, in one statement, and SHALL print `host NAME rotated in ORG (id ID)` and then `token: <secret>`,
once, as `host add` does. It SHALL write an `action` event in that organization, on that host, whose message is `rotated
the token of host NAME` and whose actor is the one `org plan` names, the program and the account it ran under; the token
and the event SHALL be stored together or not at all, and the event SHALL NOT carry the token or its hash. The old token
SHALL be refused from that moment, and the host's id, history and alerts SHALL be kept. A host in another organization
or one that does not exist SHALL exit 1 with `host "HOST" not found`, and an SSH host SHALL exit 1 with `host "HOST" is
reached over SSH and has no token`.

#### Scenario: A leaked token is replaced
- **WHEN** `host rotate web-1 --org acme` runs
- **THEN** a report carrying the old token is answered 401 and one carrying the printed token is accepted
- **AND** `web-1` keeps its id and its events, and gains one `action` event naming who ran the command

#### Scenario: An SSH host
- **WHEN** `host rotate web-2 --org acme` runs for a host added with `--ssh`
- **THEN** it exits 1 with `host "web-2" is reached over SSH and has no token` and changes nothing

### Requirement: docker-proxy is a subcommand that serves only under systemd

`machinator docker-proxy [--upstream PATH]` SHALL run the read-only Docker proxy of the `agent` spec ("machinator
docker-proxy serves a fixed read-only part of the Docker API"). It SHALL take no other flag and no argument, a usage
error otherwise; it SHALL open no database and read no hub address or token. The usage text SHALL name it in one line,
`docker-proxy the read-only Docker proxy a watched host's agent reads through`. Run without the socket systemd passes,
it SHALL exit 2 with `docker-proxy needs one unix socket from systemd`.

#### Scenario: Run from a shell
- **WHEN** `machinator docker-proxy` is run by hand
- **THEN** it exits 2 with `docker-proxy needs one unix socket from systemd`

#### Scenario: An argument it does not take
- **WHEN** `machinator docker-proxy --listen 127.0.0.1:2375` is run
- **THEN** it exits with a usage error and listens on nothing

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

### Requirement: `secrets retire` needs no key

`machinator secrets retire [--discard]` SHALL need the database alone, and neither `--secrets-key` nor
`--secrets-key-file`, so that a database restored without its key can be brought up. It SHALL act on the whole hub, as
`secrets rotate` does. What it does is in the `security` spec. With and without `--discard` it SHALL end with the
settings to take out before the hub is started: `MACHINATOR_SECRETS_KEY`, `MACHINATOR_SECRETS_KEY_FILE`,
`MACHINATOR_SECRETS_KEY_NEXT_FILE`, `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` and `MACHINATOR_HUB_REQUIRE_TWO_FACTOR`.

#### Scenario: A restored database whose key is lost
- **WHEN** `machinator secrets retire --discard` runs with no key setting and no user has a second factor on
- **THEN** it succeeds
