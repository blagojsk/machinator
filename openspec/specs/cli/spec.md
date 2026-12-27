# The command line

## Purpose

`machinator` — also invoked as `mach`, a symlink `make install` and the installer create, with usage and messages
following whichever name was invoked — is the operator's and the tenant's tool for the fleet's configuration. Most
subcommands open the database directly, so they work whether or not a hub is running; a smaller set drives a
running hub's command channel over `--hub`/`--token` exactly as the API and MCP do, because the work they queue —
a deploy, a cleanup run, a proxy or tunnel change — has no direct-to-database shortcut. It is also the self-update
mechanism for both the hub and its agents.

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

### Requirement: Self-update commands

`machinator host update <host> --version v --hub <url> --token <t>` and `machinator fleet update --version v --hub
<url> --token <t> [--org <name>]` SHALL reach a running hub over its own API with an API token, `act` scope
required, rather than the database — the command they issue only ever exists in that hub's in-memory queue for the
host it is polling. `fleet update` SHALL read every online host from `GET /api/hosts`, queue an update five at a
time, and wait for each host to report the new version (up to two minutes) before starting the next batch; `--org`
SHALL be accepted only for the printed header, since the token already names the one organization it acts in.
`machinator hub update [--version v] [--github-token <t>] [--releases-repo <owner/repo>]` SHALL download, verify
and swap the hub's own binary the same way an agent's `self_update` does, then print the `systemctl restart
machinator-hub` command an operator or a deploy pipeline still has to run — this command SHALL NOT touch systemd
itself. Run inside a container (detected by `/.dockerenv` or `MACHINATOR_IN_CONTAINER=1`), it SHALL instead print
the `docker compose pull && docker compose up -d` command to run and exit 0 without downloading anything.

#### Scenario: `fleet update` batches hosts five at a time
- **WHEN** `machinator fleet update --version v` is run against a hub with more than five online hosts
- **THEN** an update is queued for five hosts at a time
- **AND** the command waits up to two minutes per batch for each host to report the new version before queuing
  the next batch

#### Scenario: `hub update` inside a container prints compose commands instead of updating
- **WHEN** `machinator hub update` is run in a process where `/.dockerenv` exists or
  `MACHINATOR_IN_CONTAINER=1`
- **THEN** the command prints `docker compose pull && docker compose up -d` and exits 0
- **AND** it downloads nothing

#### Scenario: `hub update` never restarts systemd itself
- **WHEN** `machinator hub update` finishes downloading, verifying and swapping the binary outside a container
- **THEN** it prints the `systemctl restart machinator-hub` command for the operator to run
- **AND** it does not run that command itself

### Requirement: Docker cleanup scheduling

`machinator cleanup add --host <host> --kinds images,volumes --every 24h [--when-disk-over 85]` SHALL schedule
Docker cleanup on a host; `cleanup list [--host <host>]`, `cleanup remove <id> [--host <host>]` and `cleanup run
--host <host> --kinds images,volumes` (runs now, printing the bytes reclaimed) SHALL manage and drive it.
`cleanup` SHALL be a tenant's tool, not the operator's: it SHALL talk to a running hub over
`--hub`/`MACHINATOR_HUB_URL` and `--token`/`MACHINATOR_API_TOKEN` — an API token, `act` scope for add, remove and
run — the way the API and MCP do, rather than opening the database, because running a schedule now needs a live
agent on the other end of the broker. `cleanup remove` and a `cleanup list` with no `--host` SHALL search every
host the token can see for the schedule or the schedules asked for.

#### Scenario: `cleanup run` prints bytes reclaimed
- **WHEN** `machinator cleanup run --host <host> --kinds images,volumes` is run
- **THEN** the cleanup runs immediately on that host
- **AND** the command prints the number of bytes reclaimed

#### Scenario: `cleanup remove` searches every host the token can see
- **WHEN** `machinator cleanup remove <id>` is run with no `--host`
- **THEN** every host the token can see is searched for that schedule

### Requirement: The `remote` command family

`machinator remote <command> --hub URL --token TOKEN` SHALL generalise `cleanup`'s own client to the rest of the
API's read side and the three actions that change a host: `remote hosts`, `remote host <name>`, `remote events
[--since]`, `remote overview` (the fleet summary), `remote restart <host> <unit|container>` (a unit when the
target ends in a systemd suffix such as `.service` or `--unit` is given, a container otherwise), `remote logs
<host> <unit|container> [--since]`, `remote deploy <app> --project --env`, `remote deployments <app> --project
--env`, `remote stacks <host>` (the host's compose stacks — project, owner, state, services — then its cleanup
schedules or `no cleanup schedules`; `--json` prints `GET /api/hosts/{host}/stacks`'s body unchanged), and
`remote openapi`, which SHALL print the OpenAPI document behind the read door, not unauthenticated,
and SHALL take `--hub` and `--token` like every other subcommand — see the `api` spec. Every subcommand SHALL
print a table;
`--json` SHALL print the response body exactly as the hub sent it, still failing the process when the hub reports
a failed command, the same as the table output already does. `--timeout` SHALL override how long a subcommand
waits for the hub, in seconds, past its own default of the hub's 30-second command timeout plus a margin.

#### Scenario: `remote restart` picks a unit or a container by name shape
- **WHEN** `machinator remote restart <host> <target>` is run and `<target>` ends in a systemd suffix such as
  `.service`, or `--unit` is given
- **THEN** the restart targets a unit
- **AND** otherwise it targets a container

#### Scenario: `--json` still fails the process on a failed command
- **WHEN** `machinator remote restart <host> <unit>` is run with `--json` and the hub reports a failed command
- **THEN** the response body is printed exactly as the hub sent it
- **AND** the process still fails, the same as the table output would

#### Scenario: `remote openapi` requires the same authentication as every other subcommand
- **WHEN** `machinator remote openapi --hub URL --token TOKEN` is run
- **THEN** the document is returned only because the token authenticates the read door

### Requirement: Database and storage management

`mach db add|list|show|remove|destroy|backup|backups|verify|restore|schedule` SHALL manage databases, of the four
engines `postgresql`, `mysql`, `mariadb` and `redis`, and `mach storage
add|list|remove` the S3-compatible targets their backups go to. Like `cleanup`, both SHALL share `remote`'s own
client — `withRemoteClient`, `--hub`/`MACHINATOR_HUB_URL`,
`--token`/`MACHINATOR_API_TOKEN` and `--timeout` — rather than opening the database, because a backup needs a
live agent on the other end of the broker. `db add` SHALL print the connection URL once and `db show --reveal`
SHALL be the only way to see it again. `storage add` SHALL take the secret access key from
`--secret-access-key` or `MACHINATOR_STORAGE_SECRET_KEY`, so it need not be in shell history.

`db remove` deletes the hub's record only; `db destroy NAME --project P --env E` has the hub take the container and
the volume off the host and then the record, cannot be undone, and leaves the bucket's objects (the `databases` spec).

#### Scenario: A database's connection URL is printed once
- **WHEN** `mach db add` creates a database
- **THEN** the connection URL is printed once
- **AND** `mach db show --reveal` is the only later command that shows it again

#### Scenario: A storage secret key need not be typed on the command line
- **WHEN** `mach storage add` is run with `MACHINATOR_STORAGE_SECRET_KEY` set in the environment
- **THEN** the secret access key is read from the environment rather than requiring `--secret-access-key`

### Requirement: Project, environment, application and tag hierarchy

`machinator project add|list|remove`, `env add|list|remove --project`, `app add|list|set|remove|deploy|rollback|
deployments|hook` and `tag add|remove|list` SHALL manage the hierarchy. `app add --project P --env E --kind
compose|image|static|dockerfile|buildpack --source-url U --source-ref R --source-path P --hosts h1,h2` SHALL take
host names or ids and store ids.

#### Scenario: `app add` accepts host names and stores ids
- **WHEN** `app add` is run with `--hosts h1,h2` naming hosts by name
- **THEN** the application is stored with those hosts' ids, not their names

### Requirement: Variable and secrets management

`var set|list|unset|import`, `secrets rotate` and `secrets status` SHALL manage variables and the key they are
sealed under. `var list` SHALL show a secret as `<secret>`, like everything else that reads one. The variable
commands, `app hook`, `source add` and `registry add` SHALL need a secrets key: `--secrets-key`
(`MACHINATOR_SECRETS_KEY`) or `--secrets-key-file` (`MACHINATOR_SECRETS_KEY_FILE`), and against a hub in wrapped
mode the file (`security` spec). `source list`, `show` and `remove`, `registry list` and `remove` and `secrets
status` SHALL NOT need one, because none of them opens a ciphertext.

`secrets rotate --new-key <base64>` SHALL rotate a hub in direct mode and `secrets rotate` alone a hub in wrapped
mode, each refused in the other mode with the text the `variables` spec gives. `secrets status` SHALL print what
the `security` spec says and no key.

#### Scenario: `var list` never shows a secret's value
- **WHEN** `machinator var list` is run and one of the variables is a secret
- **THEN** that variable's value is shown as `<secret>`

#### Scenario: Commands that open no ciphertext need no secrets key
- **WHEN** `machinator source list`, `source show`, `source remove`, `registry list`, `registry remove` or
  `secrets status` is run
- **THEN** the command succeeds with no `--secrets-key`, `--secrets-key-file` or their variables given

#### Scenario: A variable is set with the key in a file
- **WHEN** `machinator var set NAME=value --secrets-key-file <path>` is run with `MACHINATOR_SECRETS_KEY` unset
- **THEN** the variable is stored sealed and `var list` shows it

#### Scenario: A variable command on a wrapped hub without the file
- **WHEN** `machinator var set NAME=value --secrets-key <base64>` is run against a hub in wrapped mode
- **THEN** it exits non-zero with `this hub keeps its data keys in the database; it needs --secrets-key-file
  (MACHINATOR_SECRETS_KEY_FILE)`

### Requirement: Application source and build configuration

`app add` and `app set` SHALL also take `--source` (a git source by id or name), `--base-dir` and `--watch` (a
comma-separated list of repository paths), and the build flags: `--dockerfile`, `--context`, `--build-dir` and
`--builder`, which are keys of the source object, and `--registry` and `--build-host`, which name rows. A build
host with no registry SHALL be refused here exactly as it is in `Service`.

#### Scenario: A build host with no registry is refused
- **WHEN** `app set --build-host <host>` is given for a build host that has no registry configured
- **THEN** the command is refused the same way `Service` would refuse it

### Requirement: Partial updates via `app set`

`app set` SHALL be a partial update, unlike `PUT /api/…/applications/{app}`, which is a replacement: the CLI SHALL
read the row and apply only the flags that were actually given, using `flag.FlagSet.Visit`, so that changing one
field cannot silently clear the rest. `--source ""` and `--watch ""` SHALL clear theirs.

#### Scenario: Changing one field leaves the rest untouched
- **WHEN** `app set` is run with only one flag given
- **THEN** only that field changes
- **AND** every other field on the application keeps its previous value

#### Scenario: An empty value clears a field
- **WHEN** `app set --source ""` or `app set --watch ""` is run
- **THEN** that field is cleared

### Requirement: Git source management

`machinator source add NAME --kind deploy-key|github-app` SHALL create a git source: a deploy key, whose public
line is printed once and readable again with `source show`, or a GitHub App from `--app-id`, `--installation-id`,
`--private-key <PEM file>` and `--webhook-secret`, whose webhook path is printed and whose key and secret are
never printed at all. `source list`, `source show NAME` and `source remove NAME` SHALL manage them, and add, show
and remove SHALL each write an `action` event naming `cli`.

#### Scenario: A deploy key's public line is readable again
- **WHEN** `machinator source add NAME --kind deploy-key` creates a deploy key
- **THEN** its public line is printed once at creation
- **AND** `machinator source show NAME` prints it again later

#### Scenario: Showing a git source writes an action event
- **WHEN** `machinator source show NAME` is run
- **THEN** an `action` event is written naming `cli`, the same as `source add` and `source remove` write

#### Scenario: A GitHub App's private key and webhook secret are never printed
- **WHEN** `machinator source add NAME --kind github-app --private-key <PEM file> --webhook-secret <s>` creates a
  source
- **THEN** the webhook path is printed
- **AND** the private key and the webhook secret are never printed, at creation or later

### Requirement: Registry credential management

`machinator registry add NAME --server S --username U --password P` SHALL store a registry credential and SHALL
need a secrets key, `--secrets-key` or `--secrets-key-file` (`security` spec), the same key a git source does.
`registry list` and `registry
remove NAME` SHALL manage them and SHALL need neither, because neither opens a ciphertext. There SHALL be no
`registry show`: a deploy key has a public half worth printing again and a registry has nothing of the kind — the
server and the username are already in the listing, and the password is shown to nobody after it is set.

#### Scenario: There is no way to read a registry's password back
- **WHEN** an operator looks for a `registry show` command
- **THEN** no such command exists
- **AND** the password is never shown again after `registry add` sets it

### Requirement: Domain and proxy management

`app domain add|list|remove`, `host proxy enable|disable` and `host wildcard` SHALL talk to a running hub over
`--hub`/`MACHINATOR_HUB_URL` and `--token`/`MACHINATOR_API_TOKEN` rather than opening the database, because
setting a domain or turning the proxy on sends the host a command through the hub's own broker.
`app domain add DOMAIN --project P --env E --app A --host H [--service S] [--port N] [--primary] [--redirect-to D]
[--no-tls]` SHALL add a domain; `host proxy enable HOST [--email you@example.com]` SHALL turn the proxy on.
`host wildcard HOST <DOMAIN|->` SHALL set, or with `-` clear, the domain whose DNS wildcard that host answers
instant addresses under, printing what it was set to or that it was cleared.

#### Scenario: Setting a host's wildcard domain
- **WHEN** `machinator host wildcard HOST example.com` is run
- **THEN** the wildcard domain is set to `example.com` and printed

#### Scenario: Clearing a host's wildcard domain
- **WHEN** `machinator host wildcard HOST -` is run
- **THEN** the wildcard domain is cleared
- **AND** the command prints that it was cleared

### Requirement: Tunnel credential and host tunnel management

`machinator tunnel credential add --provider cloudflare --name <n> --account-id <a> --zone-id <z> --token <t>`,
`credential list` and `credential remove <credential>` SHALL manage the accounts hosts with no public address are
reached through, never showing a token after it is set; `add` SHALL need a secrets key, `--secrets-key` or
`--secrets-key-file` (`security` spec), the same key a cloud credential does. `--provider relay` SHALL be refused: a
relay's
keypair is generated by attaching it, and there is nothing for a person to type. `host tunnel attach HOST
--credential C`, `host tunnel attach HOST --relay R` and `host tunnel detach HOST` SHALL talk to a running hub
over `--hub` and `--token`, because attaching reaches a provider and sends the host a command — see the `tunnels`
spec.

#### Scenario: A relay credential cannot be added by hand
- **WHEN** `machinator tunnel credential add --provider relay` is run
- **THEN** the command is refused, because a relay's keypair only comes from attaching it

#### Scenario: A tunnel credential's token is never shown again
- **WHEN** `machinator tunnel credential add --provider cloudflare` creates a credential
- **THEN** no later command shows its token again

### Requirement: Deployment and rollback commands

`app deploy APP --project P --env E [--ref REF]` and `app rollback APP --project P --env E [--to ID]` SHALL write
the queued deployment rows and the action event that names `cli` as the actor, and print them. `--ref` SHALL be
the branch, tag or commit that overrides the application's own for that one deploy, recorded on the row so the
hub that picks it up deploys what was asked for; the running hub SHALL dispatch them within five seconds, because
the command channel is the hub's and not the CLI's. `app deployments` SHALL show the history and `app hook` SHALL
print the webhook secret once. A database with no hub running SHALL hold the rows until one is. These SHALL be the
one place the CLI queues work for a hub to act on, rather than only changing what a hub later reads.

#### Scenario: A deploy overriding the application's ref
- **WHEN** `app deploy APP --project P --env E --ref REF` is run
- **THEN** the deployment row records `REF` as the override for that one deploy

#### Scenario: A deploy queued with no hub running is held until one starts
- **WHEN** `app deploy` writes a queued deployment row while no hub process is running against the database
- **THEN** the row is held
- **AND** the running hub that starts later dispatches it within five seconds of picking it up

#### Scenario: Deploy and rollback queue active work, unlike every other row this CLI writes
- **WHEN** `app deploy` or `app rollback` writes a queued deployment row
- **THEN** a running hub actively claims and dispatches it within five seconds
- **AND** this differs from every other row the project-hierarchy commands write, which a hub only reads later when
  something else asks for it

### Requirement: Organization scoping of the project hierarchy commands

Unlike `host list` and `token list`, the project, environment, application, tag, variable, source, registry,
domain, tunnel and deploy commands SHALL all act inside one organization rather than across the hub — a project
only means anything inside one — with `--org` following the same rule as the operator's commands. `secrets
rotate` SHALL be the exception, because it re-encrypts the whole hub.

#### Scenario: Project-hierarchy commands act inside one organization
- **WHEN** `machinator app list --org <org>` is run
- **THEN** it lists applications inside that one organization, never across the hub

#### Scenario: `secrets rotate` re-encrypts the whole hub, not one organization
- **WHEN** `machinator secrets rotate --new-key` is run
- **THEN** it re-encrypts every organization's secrets, unlike every other command in this family

### Requirement: Runbook management and human approval

`machinator runbook add --file <runbook.json> --org <org>` SHALL write down a plan — the file is one JSON object,
`{name, description, steps}` — and `runbook list`, `runbook show <runbook>`, `runbook remove <runbook>` and
`runbook run <runbook>` SHALL manage and start one; `runbook runs [--runbook <runbook>]` SHALL be the history.
`add` and `remove` SHALL write the same `action` event `Service` would, since no hub is in this process to write
it for them. `runbook approve <run>` and `runbook reject <run>` SHALL be the person's door an API token has no
equivalent of: they SHALL name the local user (`--user`, defaulting to the account running the command), write
the `action` event that records who decided, and leave the run for the hub that owns the command channel to claim
within five seconds — the same shape `app deploy` takes. See the `ai-operations` spec.

#### Scenario: An approval names the deciding user
- **WHEN** `machinator runbook approve <run>` is run with no `--user`
- **THEN** the action event records the account running the command as the decider

#### Scenario: An approved run is claimed by the hub within five seconds
- **WHEN** `machinator runbook approve <run>` records an approval
- **THEN** the hub that owns the command channel claims the run within five seconds

### Requirement: Cloud credential and server provisioning commands

`machinator cloud credential add --provider hetzner|digitalocean --name <n> --token <t>`, `credential list` and
`credential remove <credential>` SHALL manage provider accounts, never showing a token after it is set;
`credential`, `server add`, `server remove` and `options` SHALL need a secrets key, `--secrets-key` or
`--secrets-key-file` (`security` spec), the same key variables use, since each reads a credential's token. `machinator
cloud
server add --credential <c> --name <n> --region <r> --size <s> --image <i> --public-url <url> [--installer-url
<url>] [--github-token <t>] [--project <p>] [--env <e>]` SHALL provision a server the same way
`Service.ProvisionServer` does — the placement resolved first, the host created, the provider asked, the row
stored — directly against the database, so it works whether or not the hub is running; `server list` and
`server remove <server>` SHALL manage those, `remove` deleting the server at its provider too. `machinator cloud
options --credential <c>` SHALL list the regions, sizes and images that credential's own provider accepts. See
the `cloud-provisioning` spec.

`--project` and `--env` SHALL each take an id or a name. `--env` without `--project` SHALL be refused as a usage
error saying `--env needs --project`, and a project the organization does not hold, or an environment that is
not in that project, SHALL be refused naming it, before a host is created. `server list` SHALL print a
`PLACEMENT` column as its last column, after `ID`, so no column a script already reads moves:
`<project name>/<environment name>`, the project's name alone where there is no environment, and `-` where the
server has none. There SHALL be no `server reboot` command — see the
`cloud-provisioning` spec.

#### Scenario: `cloud server add` works with no hub running
- **WHEN** `machinator cloud server add --credential <c> --name <n> --region <r> --size <s> --image <i>
  --public-url <url>` is run against a database with no hub process attached
- **THEN** the host is created, the provider is asked to create the server, and the row is stored

#### Scenario: `cloud server remove` deletes the server at its provider
- **WHEN** `machinator cloud server remove <server>` is run
- **THEN** the server is deleted at its provider and the machinator host it reported as is removed
- **AND** the server row is kept, marked `deleted`, as the `cloud-provisioning` spec states for every
  deleted server

#### Scenario: `cloud server add` places a server
- **WHEN** `machinator cloud server add` is run with `--project shop --env production` and the rest of its
  required flags
- **THEN** the stored row carries the ids of `shop` and of its `production` environment
- **AND** `machinator cloud server list` prints `shop/production` in that server's `PLACEMENT` column

#### Scenario: `--env` without `--project` is a usage error
- **WHEN** `machinator cloud server add` is run with `--env production` and no `--project`
- **THEN** it exits with a usage error saying `--env needs --project`, and no host is created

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

### Requirement: Preview management `machinator app preview list [PROJECT]`, `app preview settings PROJECT ENV APP
[--enable|--disable] [--host H] [--max N] [--max-age-days N] [--cpus F] [--memory BYTES]`, `app preview add PROJECT
ENV APP (--pr N | --branch B --label L)` and `app preview remove ID` SHALL read and change the previews of an
application, behave as the `preview-deployments` spec says, and be listed in the usage text of `app`. `--enable` SHALL
need `--host`. A refusal the `preview-deployments` spec words, such as `the preview host needs a wildcard domain and
its proxy on`, SHALL be printed as that sentence and exit non-zero with nothing written. #### Scenario: Previews are
listed - **WHEN** `machinator app preview list` is run against an organization with no previews - **THEN** it prints
`no previews` and exits zero #### Scenario: Previews are enabled on a host that cannot serve them - **WHEN**
`machinator app preview settings P E A --enable --host H` names a host with no wildcard domain or with its proxy off -
**THEN** it prints `the preview host needs a wildcard domain and its proxy on` and exits non-zero ### Requirement: Hub
backup commands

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
