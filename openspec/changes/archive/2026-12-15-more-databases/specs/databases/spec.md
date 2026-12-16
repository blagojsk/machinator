## RENAMED Requirements

- FROM: `### Requirement: Three engines are the whole vocabulary`
- TO: `### Requirement: Four engines are the whole vocabulary`

## MODIFIED Requirements

### Requirement: Four engines are the whole vocabulary

Four engines SHALL be the whole vocabulary, checked in the database as well as in Go:

| Engine | Default image | Port | Superuser | Scheme of the connection URL |
|---|---|---|---|---|
| `postgresql` | `postgres:18-alpine` | 5432 | the database's name | `postgresql` |
| `mysql` | `mysql:8` | 3306 | `root` | `mysql` |
| `mariadb` | `mariadb:11.8` | 3306 | `root` | `mysql` |
| `redis` | `redis:7-alpine` | 6379 | none | `redis` |

A default image SHALL be a tag that names a release series, never `latest` and never `lts`; a caller's
`version` replaces the tag and SHALL match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`.

A MariaDB database's connection URL SHALL be `mysql://root:<password>@<host>:<port>/<name>`: MariaDB answers
the MySQL protocol, and `mysql` is the scheme the drivers an application is likely to carry accept. The scheme
SHALL be the engine's row above and SHALL NOT be derived from the engine's name.

A fifth engine SHALL require a new constant, the next migration's check, the argv that dumps and restores it,
the way its password reaches its tools under the `secrets-off-argv` spec, and a change that proposed it,
archived in the commit that ships it. Every place that differs per engine SHALL name each engine it handles
and SHALL refuse the rest; none SHALL treat an engine it does not name as another one.

#### Scenario: A database is created with an unsupported engine
- **WHEN** `CreateDatabase` is asked to create a database with an engine other than `postgresql`, `mysql`,
  `mariadb` or `redis`
- **THEN** it SHALL be refused, and the error SHALL list the four

#### Scenario: A MariaDB database is created
- **WHEN** a `mariadb` database is created with no `version`
- **THEN** its row SHALL carry the version `11.8`, its container SHALL run `mariadb:11.8`, and the connection
  URL shown once SHALL begin `mysql://root:`

#### Scenario: The store refuses an engine outside the vocabulary
- **WHEN** a `databases` row is written with an engine that is not one of the four
- **THEN** the table's check SHALL refuse it

#### Scenario: A builder meets an engine it does not name
- **WHEN** a per-engine command builder of `internal/backup` is given an engine outside the four
- **THEN** it SHALL build no command, and the backup, restore or verification SHALL be refused before anything
  runs

### Requirement: The generated compose file's naming and layout are contracts

The generated compose file SHALL be one service, `db`, with the engine's image, a named volume, the password as an
environment variable and, when one was asked for, a published port.

`container_name` SHALL be `machinator-db-<id>`, which is what a backup execs into, and the volume SHALL be
`machinator-db-<id>-data`, which is what survives the stack coming down.

The password SHALL NOT be in the compose file — it SHALL be `${MACHINATOR_DATABASE_PASSWORD}`, and the deploy's
variables SHALL put it in the `.env` beside it at mode 0600, exactly where an application's secrets land. PostgreSQL,
MySQL and MariaDB read it from their own environment variables: `POSTGRES_PASSWORD` beside `POSTGRES_USER` and
`POSTGRES_DB`, `MYSQL_ROOT_PASSWORD` beside `MYSQL_DATABASE`, and `MARIADB_ROOT_PASSWORD` beside
`MARIADB_DATABASE`. Redis reads none, so its `command:` SHALL be a fixed start
script that writes a configuration file holding `requirepass` inside the container from a variable of the
container's environment and hands over to the image's entrypoint; the password SHALL be in no `command:` and in no
argument of `redis-server`, which is what `ps` and `/proc` show. A MariaDB database's compose file SHALL hold no
`command:` at all.

The compose project name SHALL be `<project>-<environment>-db-<id>`, the same four-part rule an application's is:
`model.ComposeProject`, which the hub SHALL apply before the row exists, so names too long together are refused rather
than failing on the host. The generated file SHALL also get a directory of its own under the deploy root, keyed by
that project name — a database id is eight hex characters from a different table than an application id, and two of
them could otherwise name the same directory.

The volume SHALL go where the image wants it, which for PostgreSQL from 18 on is `/var/lib/postgresql` and not
`…/data`: the official image puts the cluster in a version-named subdirectory so `pg_upgrade --link` can see both
across one mount, and refuses to start on a volume mounted at the old path. MySQL's and MariaDB's SHALL be
`/var/lib/mysql` and Redis's `/data`.

A database created under this requirement SHALL be recorded at stack revision 2, whatever its engine, and SHALL
never be listed among the stacks to re-apply.

#### Scenario: A database name and project name together would be too long
- **WHEN** `model.ComposeProject` is applied to a project, environment and database id combination that is too long
- **THEN** the request SHALL be refused before the row exists, rather than failing on the host

#### Scenario: A PostgreSQL 18 database is created
- **WHEN** a `postgresql` database using `postgres:18-alpine` is created
- **THEN** its volume SHALL be mounted at `/var/lib/postgresql`, not at a `…/data` path

#### Scenario: A MariaDB database's compose file holds no password
- **WHEN** the hub writes the compose file of a `mariadb` database
- **THEN** it SHALL hold `MARIADB_DATABASE`, `MARIADB_ROOT_PASSWORD: "${MACHINATOR_DATABASE_PASSWORD}"`, the volume at
  `/var/lib/mysql`, no `command:` and no password
- **AND** the row SHALL be at stack revision 2 and absent from the platform operator's list of stacks to re-apply

### Requirement: The agent's backup executor dumps, restores and health-checks each engine with its own argv

`internal/backup` SHALL be the agent's executor for this, beside `internal/collect` and `internal/deploy` for the same
reason: a collector reads what a host is, and this changes it. It SHALL take a `Runner` that streams standard output,
an `*http.Client` and a spool root (`MACHINATOR_AGENT_BACKUP_ROOT`, default `/var/lib/machinator/backups` — beside
the deploy root rather than in `/tmp`, which on many hosts is a tmpfs).

| Engine | Dumped with | Restored with | Asked whether it answers |
|---|---|---|---|
| `postgresql` | `pg_dump --format=custom --no-owner --username <n> --dbname <n>`, `PGPASSWORD` in an `--env-file` | `pg_restore --clean --if-exists --no-owner --username <n> --dbname <n>` on standard input | `pg_isready`, then `psql --command "SELECT count(*) FROM pg_tables"` |
| `mysql` | `mysqldump --single-transaction --user root --databases <n>`, `MYSQL_PWD` in an `--env-file` | `mysql --user root` on standard input | `mysql --user root --protocol tcp --host 127.0.0.1 --execute "SELECT 1"`, then `mysql --execute "SHOW TABLES"` |
| `mariadb` | `mariadb-dump --single-transaction --user root --databases <n>`, `MYSQL_PWD` in an `--env-file` | `mariadb --user root` on standard input | `mariadb --user root --protocol tcp --host 127.0.0.1 --execute "SELECT 1"`, then `mariadb --user root --database <n> --execute "SHOW TABLES"` |
| `redis` | `redis-cli --no-auth-warning --rdb -`, `REDISCLI_AUTH` in an `--env-file` | `CONFIG SET save ""`, `docker cp -` of a tar holding `dump.rdb`, then `docker restart` | `redis-cli PING`, then `DBSIZE` |

Each SHALL run inside `docker exec <container>`, and every argument SHALL reach the Runner as a value of its own. An
engine, a container name, a database name, an image tag or a database id that does not match its pattern SHALL be
refused before anything runs. The password SHALL never be an argument: it SHALL reach an engine's client through an
`--env-file` that `docker` reads, as `PGPASSWORD`, `MYSQL_PWD` for MySQL's and MariaDB's clients alike or, for
`redis-cli`, `REDISCLI_AUTH`, and a scratch
container through the same, as its own image's variables (`MARIADB_ROOT_PASSWORD` and `MARIADB_DATABASE` for
MariaDB); the file SHALL be of mode 0600, in a directory of its own, and
removed when the command returns. A scratch Redis server SHALL read its password from a configuration file written by
the same fixed start script as a managed one. The log SHALL redact the password wherever it would appear.

MariaDB's tools SHALL be called by their own names. The image `mariadb:11.8` carries no `mysqldump`, `mysql` or
`mysqladmin`, so a MariaDB database SHALL NOT be dumped, restored or probed with MySQL's argv, and a MySQL one SHALL
NOT with MariaDB's. Readiness is a TCP query as root, not `ping`, which exits 0 on access denied, and the image's
init server listens on a socket only, so a TCP query cannot pass against it.

Redis SHALL be the one engine restored by copying a file rather than replaying a stream — an RDB is a snapshot —
which is why persistence is switched off first: the restart begins with a shutdown, and a shutdown with save points
configured would write the old data straight back over it.

#### Scenario: A dump or restore argument does not match its pattern
- **WHEN** an engine, container name, database name, image tag or database id given to the backup executor does not
  match its required pattern
- **THEN** the command SHALL be refused before anything runs

#### Scenario: A Redis database is restored
- **WHEN** a `redis` database is restored
- **THEN** persistence SHALL be switched off (`CONFIG SET save ""`) before the container is restarted
- **AND** the restore SHALL proceed by copying a `dump.rdb` file rather than replaying a stream

#### Scenario: A MariaDB database is backed up, verified and restored
- **WHEN** a `mariadb` database holding a table is backed up, the backup is verified, a row is then changed and the
  backup is restored
- **THEN** every command SHALL name `mariadb-dump` or `mariadb` and none `mysqldump`, `mysql` or
  `mysqladmin`, and the readiness probe SHALL be `mariadb --protocol tcp --host 127.0.0.1 --execute "SELECT 1"`
- **AND** no argument of any command SHALL hold the password, the scratch container `machinator-verify-<id>` SHALL
  be gone afterwards, and the table SHALL hold what the backup held

#### Scenario: An agent older than this capability is asked to back up a MariaDB database
- **WHEN** a `backup_database` command naming the engine `mariadb` reaches an agent that knows three engines
- **THEN** the agent SHALL refuse it before anything runs, the backup SHALL end `failed`, and its log SHALL say the
  engine is not one the agent knows

### Requirement: Removing a database removes only the hub's record; the container, volume and objects stay

Removing a database SHALL remove the hub's record of it, its schedule and the record of its backups, and nothing else.
The container SHALL keep running, the volume SHALL keep its data, and the objects SHALL stay in the bucket. That is
deliberate, and it stays deliberate now that bringing a stack down **is** a command kind machinator has: `stop_stack`
stops a compose project's containers and removes none of them — see the `compose-stacks` spec — so it is not what
would take a removed database's data away, and deleting somebody's data because a row was removed is not a thing to
do by inference. Removal is a record deletion; stopping a stack is an act on a host; one command that did both under
one name would be exactly the inference this refuses. Taking the container and the volume away is therefore an
act of its own with a name of its own, `destroy_database`, in the requirement below; a removal SHALL send no command
to any host.

`mach db remove` SHALL print the `docker rm -f` and `docker volume rm` commands that take the rest away, named after
the id the container and the volume carry, so what is left behind is said rather than discovered. It SHALL also name
the compose project the database's container belongs to — `<project>-<environment>-db-<id>`, the name
`model.ComposeProject` built — and say that `stop_stack` brings it down without removing it, so that an operator who
wants it stopped rather than deleted knows which of the two they are choosing. It SHALL name `mach db destroy` beside
them, as the way to have the hub take the container and the volume away, for a database whose record is still there.

A storage target SHALL NOT be removable while a backup or a schedule still names it: the rows would point at objects
nothing could find again, and the objects would stay in the bucket with nothing left to prune them. Adding or
deleting a storage target SHALL need a principal that reaches every project, since any project's database may name
it; a principal that does not SHALL still list storage targets, their secret never included.

#### Scenario: A database is removed
- **WHEN** a database is removed
- **THEN** the hub's record, its schedule and its backup records SHALL be deleted
- **AND** the database's container SHALL keep running, its volume SHALL keep its data, and its backup objects SHALL
  stay in the bucket
- **AND** no command SHALL be sent to any host

#### Scenario: mach db remove is run
- **WHEN** `mach db remove` removes a database
- **THEN** it SHALL print the `docker rm -f` and `docker volume rm` commands, named after the container and volume
  ids, needed to take the rest away
- **AND** it SHALL name the database's compose project and that `stop_stack` stops it without removing anything
- **AND** it SHALL name `mach db destroy` as what removes the container and the volume while the record exists

#### Scenario: A storage target still named by a backup or schedule is removed
- **WHEN** a storage target still named by a backup or a schedule is asked to be removed
- **THEN** the removal SHALL be refused

#### Scenario: A stack verb is used on a managed database
- **WHEN** `stop_stack` is called for the compose project of a managed database
- **THEN** its container is stopped and nothing is removed
- **AND** the hub's `databases` row is untouched, since stopping a stack is not removing a database

### Requirement: The API exposes databases, backups and storage targets, answering before the work is done

The API SHALL expose:

| Method and path | Scope | Returns |
|---|---|---|
| `GET …/environments/{env}/databases` | read | `[Database]`; no connection url on a listing, ever |
| `POST …/environments/{env}/databases` | act | the created `Database` (201) and its `connection_url`, the one time it is given without being asked for |
| `GET …/environments/{env}/databases/{db}` | read | `Database` with `connection_url` empty; `?reveal=true` fills it in and needs the `act` scope, answering 403 without it |
| `DELETE …/environments/{env}/databases/{db}` | act | 204; the hub's record only — the container and the volume stay |
| `POST …/environments/{env}/databases/{db}/destroy` | act | the `Database` (202), `connection_url` empty; the host is asked to remove the container and the volume, and the record goes when it has |
| `POST …/databases/{db}/backup` | act | the `Backup` (202), still `running`; body optional `{"target": "<id or name>"}` |
| `GET …/databases/{db}/backups?limit=100` | read | `[Backup]`, newest first |
| `GET/POST/DELETE …/databases/{db}/schedule` | read / act / act | `BackupSchedule`, the stored one (201), 204; a database has one, so POST replaces |
| `POST /api/backups/{id}/verify` | act | the `Backup` (202); the row becomes `verified` if the scratch copy answered |
| `POST /api/backups/{id}/restore` | act | the `Backup` (202); verified into a scratch container first, then put back |
| `GET /api/storage-targets` | read | `[StorageTarget]`, no secret access key in any of them |
| `POST /api/storage-targets` | act | the created `StorageTarget` (201), its secret written and never read back |
| `DELETE /api/storage-targets/{id}` | act | 204; 400 while a backup or a schedule still names it |

`{db}` SHALL accept a database id or its name, like every other resource in a path, and a database of another
environment or another organization SHALL answer 404. A database, a backup, a verification, a restore and a destroy
SHALL all answer before the work is done, exactly as a deploy does: `GET …/databases/{db}/backups` and the event log
are where the outcome is read, and a destroyed database is one `GET …/environments/{env}/databases` no longer lists.

The `engine` of `POST …/environments/{env}/databases` SHALL be one of `postgresql`, `mysql`, `mariadb` and `redis`.

#### Scenario: A database in another organization is requested
- **WHEN** a database belonging to another organization is requested by id or name
- **THEN** the response SHALL be 404

#### Scenario: A database's connection URL is requested without reveal scope
- **WHEN** `GET …/environments/{env}/databases/{db}?reveal=true` is called by a token without the `act` scope
- **THEN** it SHALL answer 403

#### Scenario: A backup schedule is set twice
- **WHEN** `POST …/databases/{db}/schedule` is called for a database that already has a schedule
- **THEN** the existing schedule SHALL be replaced, since a database has at most one

#### Scenario: A destroy answers before the host has
- **WHEN** `POST …/environments/{env}/databases/{db}/destroy` is called
- **THEN** it SHALL answer 202 with the `Database`, its `connection_url` empty, while the row still exists

## ADDED Requirements

### Requirement: Destroying a database is an act of its own that removes its container, volume and record

Destroying a database SHALL be asked for by name, on three doors that do nothing else, and SHALL never be a side
effect of a removal:

| Door | Scope | Answers |
|---|---|---|
| `POST …/environments/{env}/databases/{db}/destroy` | act | the `Database` (202), before the host has answered |
| `destroy_database`, input `project`, `environment`, `database` | act | nothing; `list_databases` and the event log are where the outcome is read |
| `mach db destroy NAME --project P --env E` | act | prints that the removal was queued on the host, that `mach db list` and the event log say how it went, and the bucket prefix; prints no command for an operator to run |

A destroy SHALL need the `act` scope and the right to operate in the database's project, exactly as a removal and a
restore do; a database of another organization SHALL answer 404. The dashboard SHALL offer no destroy. The tool
catalogue SHALL hold `destroy_database`, one tool more than before it, and its description SHALL say that the
container and the volume are removed from the host, that this cannot be undone, and that the objects in the bucket
stay.

`Service.DestroyDatabase` SHALL write an `action` event `database <name>: removal of its container and volume from
<host> requested by <actor>`, queue one `remove_database` command for the database's host, and answer before the host
has; nothing SHALL wait. When the host answers that it removed the database, the hub SHALL delete the record, its
schedule and the record of its backups, write a second `action` event (info) `database <name>, its container and its
volume removed from <host>; its backups stay under machinator/<org>/<database>/`, and publish a work notice of state
`removed`. When the host refuses, fails or does not answer in time, the hub SHALL keep the record exactly as it was and
write the second `action` event as a warning, `database <name>: removal from <host> failed: ` followed by one of three
sentences and no output of any tool: `the host did not answer`, `the host's agent is older than this release, nothing
was removed`, or `the host could not remove it`. The reason a host gave SHALL go to the hub's log. A destroy that
failed SHALL be one that can be asked for again.

A destroy SHALL be refused, with nothing queued and no event written, in five cases:

| Case | Answer |
|---|---|
| the status is `creating` and the row is younger than the hub's deploy timeout and its grace | 409, `ErrDatabaseCreating`, `the database is still being created` |
| a restore of it has not ended | 409, `ErrRestoreInFlight` |
| a destroy of it has not ended | 409, `ErrDatabaseRemoving`, `the database is already being removed` |
| a re-apply of its stack has not ended | 409, `ErrStackReapplying` |
| its host is not reporting | what `ErrHostUnreachable` already answers |

The cases SHALL be tested in this order: the status, then the host, then the three in-flight cases together. A
destroy of a database whose host is not reporting while a restore of it is in flight is therefore answered as the
host's case is, and when more than one in-flight case holds, the restore's answer comes first, then the re-apply's,
then the destroy's.

A row that is still `creating` after that time is one whose deploy was lost, and it SHALL be destroyable like any
other. While a destroy of a database has not ended, a restore of it and a re-apply of its stack SHALL each be
refused with `ErrDatabaseRemoving`: a re-apply saves and then deploys, and a destroy between the two would delete
the record and leave the deploy to bring up a container on an empty volume that no record names. A
backup that is running when the container goes SHALL end `failed`, and its row SHALL go with the record.

Ingest SHALL NOT be told that a destroy is in flight: while the record exists, a report that drops the container
SHALL raise `container_exited` and `stack_degraded` as for any database. A destroy that ends ok SHALL, after it has
deleted the record, resolve what is open, as the requirement "A managed stack removed on purpose leaves no alert
open" says. A destroy that does not end ok SHALL change no alert: when the container went all the same, as when the
command timed out at the hub and finished on the host, the two alerts stand, since the database reads `running` and
is gone, and the next destroy, a no-op on the host, removes the record and resolves them. A hub that restarts while
a destroy is in flight keeps the record, and it is the same case: the alerts are open and a second destroy clears
both the record and them.

The objects in the bucket SHALL stay: they are the last copy of the data, and the prune is the only thing that
deletes one. The `action` event that ends a destroy and the output of `mach db destroy` SHALL name where they are,
`machinator/<org>/<database>/`, since the record that listed them goes.

#### Scenario: A database and its data are destroyed
- **WHEN** `POST …/databases/{db}/destroy` is called with the `act` scope for a running database whose host is
  reporting
- **THEN** the answer SHALL be 202 with the row, an `action` event SHALL name the caller, and one `remove_database`
  command SHALL be queued for the database's host
- **AND** once the host has answered ok, the row, its schedule and its backup rows SHALL be gone, the container and
  the volume SHALL be gone from the host, a second `action` event SHALL say so and name the bucket prefix, and the
  objects SHALL still be in the bucket

#### Scenario: The host cannot remove the database
- **WHEN** a destroy is queued and the host answers that it failed, or answers nothing before the command's time is
  up
- **THEN** the row, its schedule and its backup rows SHALL be as they were, an `action` event of severity warning
  SHALL say which of the three things happened, and a second destroy SHALL be accepted

#### Scenario: The host's agent does not know the command
- **WHEN** a destroy reaches a host whose agent is older than this capability
- **THEN** nothing SHALL be removed on the host, the row SHALL stay, and the `action` event SHALL say the host's
  agent is older than this release

#### Scenario: A destroy is asked for while the database is busy
- **WHEN** a destroy is asked for while the database was created a minute ago and is `creating`, while a restore of
  it has not ended, or while another destroy of it has not ended
- **THEN** the API SHALL answer 409, the MCP tool SHALL answer a tool error, nothing SHALL be queued and no event
  SHALL be written

#### Scenario: A destroy is asked for while the stack is being re-applied
- **WHEN** a destroy is asked for a Redis database while the platform operator's re-apply of its stack has not
  ended, or a re-apply is asked for while a destroy of the database has not ended
- **THEN** the destroy SHALL be refused with `ErrStackReapplying` and the re-apply with `ErrDatabaseRemoving`,
  and nothing SHALL be queued for either

#### Scenario: A destroy is asked for while the host is not reporting
- **WHEN** a destroy is asked for a database whose host is offline
- **THEN** it SHALL be refused as `ErrHostUnreachable` is answered, nothing SHALL be queued, no event SHALL be
  written and the record SHALL stay

#### Scenario: A restore is asked for while a destroy is in flight
- **WHEN** a restore of a database is asked for while a destroy of it has not ended
- **THEN** it SHALL be refused with `ErrDatabaseRemoving`, answered 409 by the API, and nothing SHALL be queued

#### Scenario: A destroy times out at the hub and finishes on the host
- **WHEN** the hub stops waiting for a `remove_database` command, and a report that arrived while it waited no
  longer carried the container
- **THEN** the record SHALL stay, the closing `action` event SHALL be a warning, and `container_exited` and
  `stack_degraded` SHALL be emitted for the container and its stack, so both alerts are open
- **AND** a second destroy SHALL end ok, remove the record and resolve both

#### Scenario: A database whose deploy was lost is destroyed
- **WHEN** a destroy is asked for a database that has been `creating` for longer than the deploy timeout and its
  grace
- **THEN** it SHALL be accepted and run as any other

#### Scenario: A destroy is asked for without the right to
- **WHEN** a token with only the `read` scope, or a principal that may not operate in the database's project, asks
  for a destroy
- **THEN** it SHALL be refused as a removal is, and a database of another organization SHALL answer 404

#### Scenario: A model destroys a database
- **WHEN** `destroy_database` is called by a caller with the `act` scope
- **THEN** one `remove_database` command SHALL be queued and the result SHALL hold no connection URL
- **AND** the route and the tool SHALL be a pair the parity between the API and the catalogue accounts for

### Requirement: remove_database takes one managed database's container, volume and directory off its host

`remove_database` SHALL extend `model.CommandKind`. Its Target SHALL be the database's container name,
`machinator-db-<id>`, and it SHALL carry nothing else: no project, no path, no volume name and no secret. The agent
SHALL take the id out of the Target, SHALL refuse a Target that is not `machinator-db-` followed by eight lower-case
hex characters before anything runs, answering `not a managed database's container`, and SHALL build every name it
acts on from that id alone:

1. the directory under the deploy root whose name ends `-db-<id>` and matches the compose project pattern, if there
   is exactly one; its name is the compose project, since that is how the directory was named when the database
   was deployed;
2. when that directory holds a compose file that declares `container_name: "machinator-db-<id>"`, `docker compose
   -p <project> -f <file> down --volumes --remove-orphans`, which stops the container, removes it, its network and
   its volume; a directory whose compose file does not name that container is not this database's, and it SHALL be
   neither brought down nor removed;
3. `docker rm --force --volumes machinator-db-<id>` and `docker volume rm --force machinator-db-<id>-data`, whether
   or not step 2 ran, so a database whose directory is gone is removed too;
4. two listings that say what is left: `docker ps --all --filter name=^machinator-db-<id>$ --format {{.Names}}` and
   `docker volume ls --filter name=machinator-db-<id>-data --format {{.Name}}`, each read line by line for the exact
   name;
5. the directory itself, which holds the `.env` with the database's password, and only when both listings ran and
   neither held the name, so that a removal that did not finish keeps its compose file for the next attempt.

Only a listing that exited zero and does not hold the name SHALL count as "not there". A listing that failed, for
any reason, says nothing about the container or the volume: the command SHALL then answer an error naming the
listing and SHALL leave the directory. An absent object SHALL never be inferred from a failed command.

With two or more directories whose names end `-db-<id>` and match the pattern, the agent SHALL NOT choose: it SHALL
skip step 2, run steps 3 and 4, remove neither directory, and answer an error naming them.

Every argument SHALL reach the Runner as a value of its own. `internal/deploy` SHALL be the executor, because the
deploy root is its own. The command SHALL be bounded at the deploy timeout: stopping an engine may take as long as
its `stop_grace_period`.

The command SHALL answer ok when both listings of step 4 ran and found nothing and, after step 5, no directory
that is this database's exists, including when none of the three existed to begin with; a repeat SHALL therefore
answer ok. It SHALL
answer an error, naming what is left, when any of the three is still there. It SHALL remove nothing whose name it did
not build from the id: no other container, no other volume and no object in any bucket. An agent in monitor-only
mode SHALL refuse it as it refuses every other kind that changes a host.

The hub SHALL send `remove_database` only from `Service.DestroyDatabase`, for a database row it holds, and no
endpoint and no tool SHALL take a container or a volume name to remove.

#### Scenario: A deployed database is removed from its host
- **WHEN** an agent runs `remove_database` for `machinator-db-<id>` whose stack is up
- **THEN** the container, the volume `machinator-db-<id>-data`, the compose project's network and the directory
  under the deploy root SHALL be gone, and the answer SHALL be ok

#### Scenario: The command is repeated
- **WHEN** `remove_database` runs a second time for the same id
- **THEN** it SHALL answer ok and remove nothing

#### Scenario: The directory is gone but the container is not
- **WHEN** `remove_database` runs for a database whose directory under the deploy root was deleted by hand
- **THEN** the container and the volume SHALL still be removed by name, and the answer SHALL be ok

#### Scenario: A Target that is not a database's container
- **WHEN** `remove_database` arrives with a Target of `nginx`, `machinator-db-`, `machinator-db-0a1b2c3d-data` or
  `machinator-db-../../etc`
- **THEN** the agent SHALL refuse it and run nothing

#### Scenario: Docker stops answering during the removal
- **WHEN** `remove_database` runs and the listing of containers or of volumes exits non-zero
- **THEN** the command SHALL answer an error naming the listing that failed, the directory SHALL still be there,
  and the hub SHALL keep the record

#### Scenario: Two directories carry the database's suffix
- **WHEN** the deploy root holds two directories ending `-db-<id>`
- **THEN** no `docker compose` SHALL be run, the container and the volume SHALL be removed by name, neither
  directory SHALL be removed, and the answer SHALL be an error naming both

#### Scenario: A directory that only looks like the database's
- **WHEN** the deploy root holds a directory ending `-db-<id>` whose compose file does not declare
  `container_name: "machinator-db-<id>"`
- **THEN** no `docker compose` SHALL be run for it and the directory SHALL be left as it is

#### Scenario: A neighbour is left alone
- **WHEN** `remove_database` runs for one database on a host that runs a second managed database and an application
- **THEN** the second database's container, volume and directory and the application's stack SHALL be untouched

### Requirement: A managed stack removed on purpose leaves no alert open

Ingest SHALL ask one question of every container that was running in the previous report and is absent from this
one, before it raises `container_exited` for it: was it removed on purpose. The question SHALL be one function,
`removedOnPurpose`, given the host and the container as the previous snapshot held it, which is its name and its
compose project label, so that a rule may match on either. It SHALL answer yes when any rule it holds does, and a
yes SHALL mean the event is not written. Ingest SHALL ask again where it raises `stack_degraded` for a stack that is
gone, and SHALL NOT write that event when every container the stack had is answered yes there; it SHALL NOT reuse
the answer it was given for `container_exited`. This capability adds the one rule below; a capability that removes
a stack it knows by its compose project adds its own rule to the same function and adds no second check to ingest.

The rule: ingest SHALL NOT raise `container_exited`, and SHALL NOT raise `stack_degraded`, for a container named
`machinator-db-<id>` that was running in the previous report and is absent from this one, when the organization
holds no `databases` row with that id and the hub finished destroying that database on that host within the last
ten minutes. A destroy's end SHALL record that finish, after it has deleted the row and even when the row was
already gone, keyed by the organization, the host and the database id, in a record a preview's finished removal
shares and never collides with. A container removed after a destroy otherwise opens a `container_exited` alert and
a `stack_degraded` alert that nothing can resolve, because the container never reports again. The rule SHALL NOT
depend on a destroy being in flight, and the hub SHALL keep no event back for one. A row that is gone without a
destroy that ended ok, or a finish older than ten minutes, SHALL NOT silence the container: it raises both events
as for any running container that is gone. A store error other than not found SHALL be logged and answer no.

A report may drop the container while a destroy is in flight and the record still exists. Ingest SHALL then raise
both events, and a destroy that ends ok SHALL, after it has deleted the record, read the organization's open alerts
and emit `container_recovered` for an open `container_exited` on the database's host whose subject is
`machinator-db-<id>`, and `stack_recovered` for an open `stack_degraded` on that host whose subject ends
`-db-<id>`, each with a message saying the database was removed. It SHALL emit neither when no such alert is open.
What is accepted: a destroy asked for on purpose can notify once that the container exited, and once for its stack,
when a report lands between the host's removal and the record's deletion, and resolves both as it ends.

So that no alert opens after the destroy has looked for it, two sequences SHALL each run whole under one lock:
ingest's asking the question and writing the event for a container named `machinator-db-<id>`, and the destroy's
deleting the record and resolving the open alerts. Either ingest writes first and the destroy resolves the alert, or
the destroy deletes and records first and ingest finds no row and the record, and writes nothing. What is accepted:
a hub that restarts between a destroy's ok end and the report that drops the container forgets the record, so that
report opens both alerts and nothing resolves them.

The rule SHALL read the store only when a container of that name shape has left a report, never on a report that
changes nothing. A database's container that leaves a report while its row exists SHALL raise both events exactly
as before, whether or not a destroy is in flight: until the record is gone that is a database somebody needs. An
alert that was already open for the container or the stack, because it had exited before it was removed, SHALL be
resolved by the removal as it is for any container.

#### Scenario: A destroyed database leaves no alert behind
- **WHEN** a running database is destroyed, the host answers ok, and the host's next report no longer carries its
  container
- **THEN** no `container_exited` and no `stack_degraded` event SHALL be written for it, and no alert SHALL be open
  for the container or its stack

#### Scenario: A report drops the container before the host has answered
- **WHEN** a destroy is in flight, a report without the container is ingested while the record still exists, and
  the host then answers ok
- **THEN** ingest SHALL write `container_exited` and `stack_degraded`, and the destroy SHALL emit
  `container_recovered` and `stack_recovered` after it has deleted the record, so that neither alert is open

#### Scenario: A report is ingested as the destroy ends
- **WHEN** a report without the container is ingested at the moment a destroy of that database ends ok
- **THEN** either both events SHALL be written and then resolved by the destroy, or none SHALL be written, and in
  neither order SHALL an alert stay open for the container or its stack

#### Scenario: A destroy that fails leaves the alerts standing
- **WHEN** a destroy times out at the hub, the host removes the container all the same, and a report without it is
  ingested
- **THEN** `container_exited` and `stack_degraded` SHALL be written and both alerts SHALL stay open, the record
  SHALL be as it was, and no recovery SHALL be emitted

#### Scenario: A second destroy closes the alerts an interrupted one left open
- **WHEN** a hub restarts while a destroy is in flight, the container's going opens `container_exited` and
  `stack_degraded`, and the destroy is then asked for again and ends ok
- **THEN** `container_recovered` and `stack_recovered` SHALL be emitted for them and neither alert SHALL be open

#### Scenario: A database's container vanishes while its record exists
- **WHEN** the container of a database whose row exists leaves a report
- **THEN** `container_exited` and `stack_degraded` SHALL be raised as for any running container that is gone

#### Scenario: A database removed record-only has its container vanish
- **WHEN** a database's row is deleted without a destroy that ended ok, and its container then leaves a report,
  as when an operator runs the printed `docker rm -f` on its host
- **THEN** `container_exited` and `stack_degraded` SHALL be raised for it

#### Scenario: The finished-removal record expires
- **WHEN** a destroy ended ok, and a report without the container is ingested more than ten minutes later
- **THEN** `container_exited` and `stack_degraded` SHALL be raised for it

#### Scenario: A finished removal on another host does not silence the name
- **WHEN** the hub finished destroying a database on one host, and a container of that name leaves a report of
  another host, or a preview's finished removal names the same id
- **THEN** `container_exited` and `stack_degraded` SHALL be raised for it

### Requirement: MongoDB, KeyDB, Dragonfly and ClickHouse are deliberately not here

This capability SHALL add no MongoDB, KeyDB, Dragonfly or ClickHouse engine, and none of the four is an oversight.
Each SHALL arrive as a change of its own that proposes its constant, the migration's check, its argv and, first, how
its password reaches its tools:

- **MongoDB**'s `mongodump`, `mongorestore` and `mongosh` read no password from an environment variable, so it fits
  neither the `--env-file` of PostgreSQL, MySQL and MariaDB nor Redis's start script as they stand; it needs a
  mechanism the `secrets-off-argv` spec does not yet have.
- **KeyDB and Dragonfly** answer the Redis protocol and would each need their own proof that `redis-cli --rdb -` and
  a copied `dump.rdb` restore them.
- **ClickHouse** is backed up with its own `BACKUP` statement to a disk or a bucket, not by a client writing a dump
  to standard output, which is a second executor and not a fifth row.

#### Scenario: Somebody asks for a MongoDB database
- **WHEN** `CreateDatabase` is asked for the engine `mongodb`, `keydb`, `dragonfly` or `clickhouse`
- **THEN** it SHALL be refused as any engine outside the vocabulary is, and adding one is a change that proposes it
