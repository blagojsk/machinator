## Context

The proposal and its delta were a backlog entry of 2026-09-13. This file records what was checked against
`batch/platform` at f98798d on 2026-12-14, what the delta now says differently, the decisions the tasks lean
on and, under `## Batch`, what this line shares with the other lines of batch 4.

What the code has today, and what each decision below starts from:

- `model.DatabaseEngine` has three constants and one table, `engineDefaults` (repository, tag, port, user,
  data directory). `DatabaseURL` uses the engine's name as the URL's scheme (`internal/model/databases.go`).
- `021_databases.sql` checks `engine IN ('postgresql', 'mysql', 'redis')` inline, so the constraint is
  PostgreSQL's default name for it, `databases_engine_check`.
- `databaseCompose` (`internal/hub/databases.go`) switches on the engine with no default: an engine it does not
  name gets no environment and so no password.
- `internal/backup/engines.go` has seven per-engine builders. In six of them `default:` is Redis, and in
  `restoreCommand` it is MySQL. `validate` refuses an engine that is not `Valid()` before any of them runs.
- A password reaches a client through `--env-file` (`PGPASSWORD`, `MYSQL_PWD`, `REDISCLI_AUTH`) and a scratch
  container through the same; `argvaudit_test.go` fails a builder that puts a sentinel password in an argument
  and fails a command-building function it was not told about.
- `AddDatabase` writes every new row at stack revision 2. The platform operator's list is `engine = 'redis'`
  at revision 1 (`035_stack_revision.sql`, `internal/hub/stackreapply.go`).
- `Service.DeleteDatabase` deletes the row; the schedule, the backup rows and an engine target that names the
  database go by foreign key. Nothing is sent to the host. `mach db remove` prints two commands.
- A generated compose file lives in `<deploy root>/<compose project>/` with a `.env` of mode 0600 beside it
  holding the password (`Deployer.prepareGenerated`). The compose project is
  `<project>-<environment>-db-<id>`, built from the names as they were when the database was created.
- Ingest raises `container_exited` (warning) for a container that was running and is gone, and
  `stack_degraded` for its stack. Neither is ever resolved, because the container never reports again. A
  container that had already exited when it was removed raises `container_recovered` (`internal/hub/ingest.go`).
- The dashboard lists databases on the projects page with Back up, Verify and Restore. It has no form that
  creates one and no button that removes one. The engine is printed from the row, so no template names one.
- `delete_database` exists and the catalogue holds 146 tools; the parity test maps the `DELETE` route to it.
- Engine metrics read a managed database only when it is `postgresql` (`Service.managedPostgreSQL`).

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| five engines, "each lands by demand" | `mariadb` alone; the other four named as out, with the reason for each | no demand is on record; MariaDB is the one that needs no new way to hand over a secret |
| "PostgreSQL, MySQL and Redis are already built", MySQL offered as a candidate | MySQL is built and stays as it is | `mysql:8` has been an engine since `021` |
| "each further engine is a constant, a migration's check and the argv" | also its compose case, its URL scheme, its scratch variables, the audit test and three literal engine lists | the fall-throughs above |
| ADDED "Additional managed database engines" beside "Three engines are the whole vocabulary" | that requirement renamed to four and modified | two requirements that contradict each other would both be the record |
| ADDED "Hub-driven database and volume removal": a removal removes the volume | removal keeps its meaning and its text; a destroy with a route, a tool and a command of its own removes container, volume, directory and record | the main spec refuses deleting data "by inference", and refuses "one command that did both under one name" |
| a first draft of this plan: `destroy` as a parameter of `DELETE`, `delete_database` and `mach db remove` | a door of its own, and 147 tools | that draft had to delete the spec's "under one name" sentence, and `internal/hub/api/table.go`'s route entry holds one `Status` and one `Response`, where the parameter needed 204 and 202 |
| "the hub brings the database down and removes its volume itself" | a new command kind, `remove_database`, with its constant, handler and this archived change | CLAUDE.md: the command kinds are the whole vocabulary; `stop_stack` removes nothing and `docker_prune` is not targeted |
| nothing about alerts | a database's container that leaves after a destroy the hub finished within ten minutes, with no record naming it, raises no `container_exited` and no `stack_degraded`, and a destroy that ends ok resolves any open | every destroy would otherwise leave two alerts nothing resolves |
| nothing about the `.env` | the directory holding it is removed with the stack | it holds the password in clear at 0600 |
| "a migration's check" | `036_more_databases.sql`, asked for in the proposal | 035 is `secrets-off-argv`'s |

## Decisions

### MariaDB is the engine, and the only one

**Leans on:** the `secrets-off-argv` requirement "No command machinator builds carries a secret as an
argument", and the `databases` requirement that a new engine is a change that proposes it.

The five candidates sort by how their password reaches their tools, which is the constraint batch 3 made
binding. The table is from the planner's knowledge of the tools, not from a run: MariaDB's row is checked by
task 0.2, and each other row by the change that proposes that engine.

| Engine | Password to its client | Dump to standard output | Verdict |
|---|---|---|---|
| MariaDB | `MYSQL_PWD` in the environment | `mariadb-dump` | fits the existing path as a row |
| MongoDB | no environment variable; a flag, a prompt, a URI or a `--config` file | `mongodump --archive` | needs a new mechanism |
| KeyDB | `REDISCLI_AUTH` if the image ships a client that reads it | `--rdb -` unproven | its own proof |
| Dragonfly | as KeyDB | its own snapshot format by default | its own proof |
| ClickHouse | `CLICKHOUSE_PASSWORD` | none; `BACKUP … TO` a disk or bucket | a second executor |

MariaDB is also the one the existing `mysql` engine cannot stand in for: that engine runs Oracle's image, and
`version` replaces a tag, not a repository.

**Rejected:** MariaDB and MongoDB together. MongoDB's secret would have to be written to a file inside the
container by a fixed script, as Redis's `requirepass` is, for three tools and a JavaScript shell. That is a
design of its own, with its own audit rows, and it should not ride on a line whose other half removes data.
**Rejected:** treating MariaDB as a `version` of `mysql` (`--version` cannot change the repository, and the
client names differ, so every builder would branch on the image string).

### The facts about the image are probed before anything is built

The plan was written without running a container. Five facts about `mariadb:11.8` are assumptions until task
0.2 has shown them on the gate's own Docker: the image ships `mariadb-dump`, `mariadb` and `mariadb-admin` and
no `mysql*` names; its clients read `MYSQL_PWD`; it initialises from `MARIADB_ROOT_PASSWORD` and
`MARIADB_DATABASE`; `root` may connect over the local socket with that password; and a TCP query as `root`
fails while the server is not accepting connections. (`mariadb-admin ping` was dropped: it exits 0 on access denied.)

If `MYSQL_PWD` is not read, the build stops and this design is revised before task 1.1: the fallback is a
client option file written inside the container by a fixed script holding no value, which is a mechanism the
`secrets-off-argv` spec would have to gain, and that is the owner's call again. **Rejected:** trusting recalled
client behaviour; the last change in this area (the PostgreSQL 18 data directory) was found on a real image.

### One row per engine, and no engine is another's default

**Leans on:** the delta's "Every place that differs per engine SHALL name each engine it handles".

`engineDefaults` gains `scheme`, so `DatabaseURL` stops using the engine's name as the scheme: `mariadb` is
`mysql`. The seven builders of `internal/backup/engines.go` and `clientEnv`, `readyEnv` and `scratchEnv` name
all four engines; what is left of `default:` builds nothing, and the caller refuses. `validate` already refuses
an unknown engine, so the empty default is unreachable in production and is there for the next engine: a fifth
constant added without its cases fails `TestCommandsPerEngine`, which walks `model.DatabaseEngines`, where
today it would be dumped with `redis-cli`.

`databaseCompose` gains the MariaDB case and a default that returns an error, which `CreateDatabase` meets
before the row is written. **Rejected:** a shared `mysqlFamily` helper that maps both engines onto one argv
with a program-name parameter: the two tables are four lines each, and the delta forbids the cross-over the
helper would make easy.

MariaDB's volume is `/var/lib/mysql`, its port 3306, its user `root`, its default tag `11.8`. A dump is
`mariadb-dump --single-transaction --user root --databases <n>`, the restore `mariadb --user root` on standard
input, readiness `mariadb --user root --protocol tcp --host 127.0.0.1 --execute "SELECT 1"` (not `ping`, which exits 0
on access denied; the image's init server is socket-only, so a TCP query as root cannot pass against it), and
the check `SHOW TABLES` in the database. They are
MySQL's rows with MariaDB's program names, and they inherit MySQL's one known limit, which this change does
not alter: a `--databases` dump drops and recreates each table it holds, so a table created after the dump
survives a restore.

### The connection URL says `mysql://`

**Leans on:** the `databases` requirement that an application receives `DATABASE_URL_<NAME>`.

The URL is a contract with whatever driver the application carries. MariaDB answers the MySQL protocol, an
application moved from the `mysql` engine keeps the URL it had, and `mysql` is the scheme the hub already
writes for that protocol. Which drivers accept `mysql://`, `mariadb://` or both was not checked for this
plan; the recommendation rests on the first three reasons and is an assumption about the fourth. A variable
set by hand under the same name still wins, which is the way out for an application that wants the other
scheme. This is decision 4 of the proposal. **Rejected:** a second variable
(`MARIADB_URL_<NAME>`): one database, one name.

### The migration only widens a check

**Leans on:** `.claude/rules/go.md` ("Every migration guards itself", "Expand, then contract").

`036_more_databases.sql` is two statements: `ALTER TABLE databases DROP CONSTRAINT IF EXISTS
databases_engine_check`, then `ADD CONSTRAINT databases_engine_check CHECK (engine IN ('postgresql', 'mysql',
'mariadb', 'redis'))`. Run twice it drops and adds the same constraint. The table is small and the lock is
short. The release before this one writes only the three it knew, all of which the new check accepts, so the
gate's previous-release-on-new-schema run serves. No status is added: a destroy in flight is held in memory,
as a restore in flight is. **Rejected:** dropping the check and trusting Go; the spec says the vocabulary is
"checked in the database as well as in Go".

### Destroying data is an act with a name of its own

**Leans on:** CLAUDE.md ("an AI operator can do anything a person can through it, and nothing a person
cannot"; an action needs `act` and an `action` event naming the actor), and the `databases` requirement on
removal: "Removal is a record deletion; stopping a stack is an act on a host; one command that did both under
one name would be exactly the inference this refuses."

A destroy is `POST …/environments/{env}/databases/{db}/destroy`, the tool `destroy_database` and `mach db
destroy`. `DELETE`, `delete_database` and `mach db remove` keep their meaning, their answers and their text,
except that `mach db remove` now also names `mach db destroy`. The requirement on removal therefore stays as
the main spec has it, with two sentences added and none taken away.

The right is a removal's: `mayOperate` in the database's project. A restore already lets the same principal
overwrite the same data, so a stricter right here would protect nothing a restore does not already expose. A
model may call the tool, because a person may run the command.

The parity test maps the new route to the new tool, and the count becomes 147 on this line. Another line of
the batch adds tools too (`provisioned-servers-in-projects` one, `preview-deployments` five); this line merges
first, so it asserts 147 and the lines after it assert 148 and 153.

**Rejected:** a `destroy` parameter on the existing three doors, which was this plan's first draft. It keeps
the count at 146, and it is one command doing both under one name: the delta had to drop the spec's sentence
to allow it, a caller that sends an unexpected query string to a `DELETE` deletes a volume, and the route's
entry in `table.go` would have to answer 204 or 202 from one `Status` field. **Rejected:** every removal
destroys (the backlog's wording): a caller written against today's `DELETE` would start deleting volumes on
upgrade. **Rejected:** a dashboard button: the dashboard has no database removal at all today, and a destroy
from a page needs a typed confirmation that is a design of its own. **Rejected:** a typed-name confirmation
on the API: the API has none anywhere, and calling a route named `destroy` is the confirmation.

### `remove_database` carries an id and nothing else

**Leans on:** CLAUDE.md ("Never add an endpoint or a tool that runs an arbitrary command on a host", "Never
pass a caller-supplied string to a shell", "rejected, never sanitised").

The kind is named for what it does on the host, as `preview-deployments`' `remove_application` is: it takes
the container, the volume and the directory away and knows nothing of the record. The destroy is that plus
the record, which is why the tool and the route carry the other word.

The command's Target is `machinator-db-<id>` and there is no spec beside it. `model.DatabaseIDFromContainer`
takes the id out or refuses, and the agent builds the container name, the volume name and the directory's
suffix from it. Nothing a caller typed reaches the host: the id is eight hex characters the hub generated.

The directory is found by its suffix, `-db-<id>`, and not by a project name the hub sends, because the compose
project was built from the project's and the environment's names at creation and either may have been renamed
since. The directory's own name is the compose project it was brought up under, so `docker compose -p <name>
-f <file> down --volumes --remove-orphans` removes the container, the network and the volume in one step.
The step runs only when the compose file in that directory declares `container_name: "machinator-db-<id>"`,
which is the hub's own line: a directory that merely ends the same way (an application named `db` whose id
happens to match) is not brought down and not deleted.
The by-name `docker rm --force --volumes` and `docker volume rm --force` then run regardless: they are what
removes a database whose directory was deleted by hand, and they make a repeat a no-op that answers ok. The
directory goes last, after the two listings below have both run and found nothing, so a failure before it
leaves the compose file for the next attempt.

`internal/deploy` is the executor, because the deploy root is its own and `compose` is its helper. It reaches
Docker through the `docker` CLI and its `Runner`, as every deploy does. The command is bounded at the deploy
timeout (15 minutes on the agent, 20 at the hub), as `save_database` is: Redis's `stop_grace_period` is five
minutes.

Success is judged by what is left, not by the exit codes of the removing steps. After them the executor
lists: `docker ps --all --filter name=^machinator-db-<id>$ --format {{.Names}}` and `docker volume ls --filter
name=machinator-db-<id>-data --format {{.Name}}`, comparing each line with the exact name, since the volume
filter matches a substring. A listing that exits zero and does not hold the name is the only thing that means
"not there". A listing that fails means nothing is known: the command answers an error and keeps the
directory. Only then is the directory removed, and ok answered. **Rejected:** `docker container inspect` and
`docker volume inspect`, the first draft: both exit non-zero for "no such object" and for a daemon that is
restarting alike, so a daemon restart mid-command would have read as "both gone", the agent would have
answered ok and the hub would have deleted the record of a database still on the host. Telling the two apart
there means matching Docker's error text.

**Rejected:** carrying a `DeploySpec` with the project and the environment: two more
caller-shaped strings on a destructive command, and wrong after a rename. **Rejected:** `stop_stack` followed
by `docker_prune`: a prune takes every unused volume on the host. **Rejected:** putting the removal in
`internal/backup` beside the scratch container's `docker rm`: it does not know the deploy root.

### The record goes after the host has answered, and a failure changes nothing

`Service.DestroyDatabase` checks the right, refuses the five busy cases, claims the database in an in-memory
set (the shape `beginRestore` has), writes the first `action` event, queues the command on a detached
goroutine and answers. On ok it deletes the row, resolves any alert open for the container or its stack,
and releases the claim; on anything else it leaves the row as it was and releases the claim. The claim is
there to refuse a second destroy, a restore and a re-apply, and for nothing else: ingest does not read it.
No status is
written while it runs: `removing` would be a fifth status, a second check to widen and a state a restarted
hub would have to recover from.

The events' texts are the delta's, word for word. A failure's event ends in one of three fixed sentences and
carries no output of any tool, as a re-apply's does, and the host's own words go to the hub's log.

`creating` is refused only while the row is younger than the deploy timeout and its grace. Nothing in the hub
moves a `creating` row but the goroutine that sent its deploy (`startDatabase`), so a hub that restarted
mid-create leaves the row `creating` for good. Refusing on the status alone would make exactly the database
most in need of cleaning up the one that cannot be destroyed. **Rejected:** a claim set for creates in
flight: it is lost at the same restart that strands the row.

**Rejected:** deleting the row first. A host that then fails leaves a container and a volume no record names,
which is today's default and the thing the operator asked not to have. **Rejected:** waiting for the host
before answering: the `databases` spec says nothing waits.

Ingest is not told that a destroy is in flight. While the row exists, a report that drops the container
writes `container_exited` and `stack_degraded` as it does for any database, and both alerts open. Nothing in
the product closes an alert by hand, so a destroy that ends ok closes them: after the row is deleted it reads
`OpenAlerts`, and for an open `container_exited` on the host with the container's name, and an open
`stack_degraded` on the host whose subject ends `-db-<id>`, it emits the recovery of each. The subject is
matched by its suffix and not rebuilt, because the project's and the environment's names may have changed
since the stack was named. On the ordinary path the host answers before its next report, the row is gone
when that report is read, the finished-removal rule below says nothing, and no alert was ever open.
The cost is the other path: a report that lands in the seconds between the host's removal and the row's
deletion sends one exited notification, and one for the stack, that the destroy then resolves. That is
decision 7 of the proposal.

A destroy that does not end ok does nothing about alerts. If the container went all the same, as when the
command timed out at the hub and finished on the host, ingest has written or will write both events, and
they stand: the row reads `running`, the container is gone, and that is a broken database somebody should
hear about. The next destroy is a no-op on the host, removes the row and resolves both.

A hub that restarts while a destroy is in flight forgets the claim and nothing else, since nothing else was
in memory. The host finishes the removal and the row stays. The gap, stated and accepted: such a row reads
`running` with no container until somebody destroys it again. It is not silent. The report that dropped the
container opened both alerts whether it was read before the restart or after, because the row was there
both times. The second destroy answers ok at once, because the command is idempotent, removes the row and
resolves them. **Rejected:** a pass at hub start that raises for `running` databases missing from their
host's snapshot. There is nothing left for it to find, since ingest already raised, and it cannot tell a
container that is gone from one the store has not seen yet. **Rejected:** withholding the events while a
destroy is in flight and handing them back when it fails. It saves the one notification above and costs a
handoff between ingest and the destroy's end in memory, lost at a restart; four review rounds each found a
new interleaving in it. **Rejected:** persisting the claim: it is the `removing` status this design refuses,
under another name.

A stack re-apply (`ReapplyDatabaseStack`) and a destroy exclude each other. The re-apply saves and then
deploys; a destroy that ran between the two would delete the row and the deploy would then bring a container
up on an empty volume with no record. `DestroyDatabase` refuses with `ErrStackReapplying` while
`StackKey(model.StackDatabase, id)` is claimed, `ReapplyDatabaseStack` refuses with `ErrDatabaseRemoving`
while the removal claim is held. The three in-flight sets are today under two mutexes, `restoreMu` and
`reapplyMu`, so a check under one and a claim under the other would let both sides pass. The removal set is
therefore written only with both held, always taken in the order `restoreMu` then `reapplyMu`, and read
under either. `DestroyDatabase` does its three in-flight checks and its claim as one critical section with
both held, after the host has been read, with no I/O inside. `beginRestore` reads the removal set under
`restoreMu`, and `claimReapply` reads it under `reapplyMu`, each inside the section that takes its own claim.

### One ordering rule, and the invariant it holds

The invariant: once a destroy has ended ok, no `container_exited` and no `stack_degraded` alert is open for
that database's container or stack, and no later report leaves one open.

One rule holds it. Two sequences each run whole under one mutex of the service, `removalEndMu`, which is held with no
other lock: in ingest, for a container named `machinator-db-<id>` that left a report, asking `removedOnPurpose` (which
reads the row and the record of finished removals) and writing the event; and at a destroy's ok end, deleting the row,
recording the finish and resolving the open alerts. So there are two orders and no third. Ingest first: the event is
written and the alert opens before the destroy reads `OpenAlerts`, and the destroy resolves it. Destroy first: ingest
finds no row and the record, and writes nothing. The interleaving this rules out is ingest reading a row that exists,
the destroy deleting it and finding no alert, and ingest then opening one that nothing closes.

`stack_degraded` is decided later in a report than `container_exited`, and ingest takes the mutex and asks
again there; a destroy that ends between the two leaves the container's alert to be resolved and the
stack's never written. Ingest takes the mutex only when a container of that name shape left the report, so
no other report waits on it. It is one process's mutex, like the restore and re-apply claims.

### A managed stack removed on purpose leaves no alert open

**Leans on:** the `databases` requirement "The verify container is a deliberate, name-shaped exception to the
container state diff", which is the precedent, and the `compose-stacks` requirement on a stack that is gone.

`compose down` stops the container and removes it, so sooner or later a report lacks a container that was
running, and without a rule ingest raises `container_exited` and `stack_degraded` for a database nobody has
any more, both open for good. Ingest therefore asks one function, `removedOnPurpose(ctx, host, container)`,
where `container` is the previous snapshot's record: its name and its compose project label. It is a short
list of rules, any of which may say yes, and a yes means the event is not written. The shape is for
`preview-deployments`, which merges after this line and knows a preview by its compose project and not by a
container name: it adds a rule that matches on the project and touches neither the loop nor the stack check.

This line's one rule, `databaseRemoved`, matches on the name and ignores the project: the name is
`machinator-db-<id>`, the organization holds no `databases` row with that id, and the hub finished destroying
that database on that host within `finishedRemovalWindow` (ten minutes). The finish is the hub's own record, kept
in memory under `removalEndMu` and written by `deleteDestroyed` after it deletes the row, even when the row was
already gone; it is the record a preview's finished removal uses, keyed by a kind so that a database's id and a
preview's application id never meet. The rule knows nothing of a destroy in flight. A store error other than not
found logs and answers no. The store is read only when a container of that name shape has left a report, so a
quiet report costs no query and `sqlcount_test.go` does not move.

For the stack, the question is asked again where `stack_degraded` is raised for a stack that is gone, once
for each container the stack had: a stack all of whose previous containers are answered yes there raises
nothing. The answers given for `container_exited` earlier in the report are not reused.

The rule reaches no further than a destroy, which is decision 7 of the proposal: a database removed record-only, or a
row deleted any other way, whose container later vanishes, by the printed `docker rm -f` or otherwise, does alert,
`container_exited` and `stack_degraded`, because the hub finished no removal of it. The same holds once the window has
passed. The accepted gap: a hub that restarts between a destroy's ok end and the report that drops the container
forgets the record, so that report opens both alerts and nothing resolves them; a preview's record has the same gap. A
container that merely exits is still reported, as `exited`, and still raises `container_exited`, and its removal
resolves that alert as it does for any container.

**Rejected:** stopping the stack, waiting for a report that shows it exited, then removing it, so that the
removal resolves what the stop opened: every destroy would notify twice and take
a report interval longer. **Rejected:** deleting the container from the stored snapshot when the command
answers: it races the report that is already on its way.

### Nothing on the dashboard changes, and the drive shows that it need not

The projects page prints `{{.Engine}} {{.Version}}`, so a MariaDB database reads `mariadb 11.8` with no
template change, and its three buttons post to routes that take a database id. `/admin/stacks` lists Redis at
revision 1 and nothing else. The browser drive (task 8.2) is therefore evidence that the existing page works
for the fourth engine and that a destroy leaves no row, no container and no open alert behind.

## Backup and restore per engine

| Engine | Client password | Scratch container | Dump | Restore | Ready | Check |
|---|---|---|---|---|---|---|
| `postgresql` | `PGPASSWORD` | `POSTGRES_PASSWORD`, `POSTGRES_USER`, `POSTGRES_DB` | `pg_dump --format=custom` | `pg_restore --clean --if-exists` on stdin | `pg_isready` | `psql` count of `pg_tables` |
| `mysql` | `MYSQL_PWD` | `MYSQL_ROOT_PASSWORD`, `MYSQL_DATABASE` | `mysqldump --single-transaction --databases` | `mysql` on stdin | `mysql --protocol tcp --host 127.0.0.1 --execute "SELECT 1"` | `SHOW TABLES` |
| `mariadb` (new) | `MYSQL_PWD` | `MARIADB_ROOT_PASSWORD`, `MARIADB_DATABASE` | `mariadb-dump --single-transaction --databases` | `mariadb` on stdin | `mariadb --protocol tcp --host 127.0.0.1 --execute "SELECT 1"` | `SHOW TABLES` |
| `redis` | `REDISCLI_AUTH` | the fixed start script | `redis-cli --rdb -` | `CONFIG SET save ""`, copy `dump.rdb`, restart | `PING` | `DBSIZE` |

The `mariadb` row is new and the `mysql` readiness probe changed, from `mysqladmin ping` to the TCP `SELECT 1`;
the other two rows are unchanged. All four are restated so the fall-through tests have one table to be read
against. A MariaDB restore is verified in `machinator-verify-<id>` running the same
`mariadb:<version>` before it touches the database, as every restore is. `waitReady`'s two answers in a row
apply as for every engine; for MariaDB the TCP `SELECT 1` probe cannot pass against the image's init server, which
listens on a socket only, so it is the probe and not the second answer that tells the two servers apart. A dump is
restored only by the engine and version on the database's own row, so a MariaDB dump is never fed to `mysql` nor
the reverse.
`save_database` stays Redis-only and refuses `mariadb` as it refuses `mysql`.

## Data model

`036_more_databases.sql` widens `databases_engine_check`. No table, no column, no index. `engine_targets` is
untouched: its check allows a managed database only for `postgresql`, and `Service.managedPostgreSQL` refuses
a `mariadb` database as it refuses a `mysql` one.

## Surface

| Door | Change |
|---|---|
| `POST …/environments/{env}/databases` | `engine` accepts `mariadb` |
| `DELETE …/environments/{env}/databases/{db}` | none |
| `POST …/environments/{env}/databases/{db}/destroy` | new; `act`; 202 and the row |
| `create_database` | `engine` description names four |
| `delete_database` | the description names `destroy_database` |
| `destroy_database` | new; `project`, `environment`, `database`; the 147th tool |
| `mach db add` | `--engine` help and usage name four |
| `mach db remove` | its text also names `mach db destroy` |
| `mach db destroy` | new |
| the dashboard | none |
| `model.CommandKind` | `remove_database` |

## Failure modes

- **An agent older than this release is asked to back up a MariaDB database.** Its `validate` refuses the
  engine before anything runs. The backup ends `failed` with that in its log and `backup_failed` is written.
  The database itself came up, because the compose file is the hub's and the agent only deploys it. The README
  says agents are updated first (task 8.1).
- **An agent older than this release is sent `remove_database`.** It answers the unknown-kind refusal; the
  event says the host's agent is older and nothing was removed; the row stays.
- **A monitor-only agent.** It refuses the kind, as it refuses a deploy; the event says the host could not
  remove it.
- **The host is offline.** Refused at the door with `ErrHostUnreachable`; nothing is queued.
- **`compose down` fails half-way** (the daemon restarts, the volume is busy). The by-name steps still run;
  what is left is named in the answer; the row stays; the directory and its compose file stay; a second
  destroy picks up where the first stopped.
- **Something else uses the volume.** `docker volume rm` refuses while any container mounts it. The command
  answers an error naming the volume and the row stays. The hub removes no container it did not name.
- **A directory ends `-db-<id>` and is not the database's.** Its compose file does not declare the
  database's container name, so it is neither brought down nor deleted; the by-name steps still run.
- **Docker stops answering between the removal and the listings.** A listing fails; the command answers an
  error, the directory stays and the hub keeps the row. Nothing is taken as removed that was not seen gone.
- **A destroy is asked while the stack is being re-applied, or the reverse.** Each is refused with the
  other's error and nothing is queued.
- **Two directories end `-db-<id>`.** Ids are unique per table, so this needs a hand-made directory. The
  executor does not guess: it skips the compose step, runs the by-name steps and removes neither directory,
  and answers an error naming both.
- **A backup or a verification is running when the destroy is asked.** It is not refused. The dump or the
  scratch run fails when the container goes, the backup row ends `failed`, and the row goes with the record.
  A restore in flight is refused, because half a restore followed by a removal says nothing useful.
- **A scheduled backup comes due while a destroy is in flight.** It is queued and fails; the row goes.
- **The hub restarts mid-destroy, or the command times out at the hub and finishes on the host.** See "The
  record goes after the host has answered": the row stays and reads `running`, ingest raises both events
  for the container that went, and the next destroy is a no-op on the host that removes the row and resolves
  what is open.
- **The hub restarts mid-create.** The row stays `creating`. Once it is older than the deploy timeout and its
  grace it can be destroyed, which removes whatever the lost deploy left on the host.
- **A report arrives between the removal and the row's deletion.** Ingest raises both events and the
  destroy's end resolves them: one exited notification, and one for the stack, for a database removed on
  purpose (decision 7). With two hubs the mutex of "One ordering rule" does not span them: a second hub that
  reads the row just before the first deletes it, and writes just after the first resolved, leaves two
  alerts open that nothing in the product closes. The in-memory claim has the same two-hub limit for restores.
- **An application still reads `DATABASE_URL_<NAME>`.** The variable is generated at each deploy from the rows
  that exist, so the next deploy no longer injects it; a running application keeps the old value and fails to
  connect. A destroy does not look for readers; the event log names who asked.
- **The objects in the bucket.** They stay and no row lists them. The answer and the CLI name the prefix.
- **A fifth engine added without its cases.** `TestCommandsPerEngine` and the compose test fail on it.

## Rollback

The previous release serves on the widened check and knows three engines. With no MariaDB database nothing
differs. With one:

- the row lists and reads, its engine printed as stored;
- `Engine.Valid()` is false, so the older hub's `engineDefaults` lookups return zero values: a re-deploy of an
  application in that environment would inject a `DATABASE_URL_<NAME>` with the scheme `mariadb`, no path and
  port 0 unless a public port is set. A variable set by hand under that name wins, and that is the remedy;
- a backup is still sent, and an agent of this release still performs it, while an older agent refuses it;
- the container keeps running untouched: nothing in a rollback sends a command.

So before an older release is installed, each MariaDB database either gets its URL set by hand as an
environment-scope variable or is destroyed. The README's install section says so (task 8.1). `remove_database`
needs no rollback step: the older hub never sends it and the older agent refuses it.

The migration is not reversed. Narrowing the check again would fail on any `mariadb` row and is not attempted.

## Migration of existing data

None. No existing row changes, no stack is re-applied, and every MariaDB database is created at stack
revision 2.

## Testing

- `internal/model`: the engine table per engine (image, port, data directory, scheme, URL); the id taken out
  of a container name and the refusals; `AllCommandKinds` holds `remove_database`.
- `internal/hub/store` on `storetest.Open(t)`: 036 accepts `mariadb`, refuses `mongodb`, runs twice; the
  schema test; `make check`'s previous-release-on-new-schema gate.
- `internal/backup`: `TestCommandsPerEngine` and `TestDumpCommandPerEngine` over four engines and an unknown
  one; `TestBackupVerifyAndRestoreAgainstRealContainers`, which walks `model.DatabaseEngines` and so runs
  MariaDB against `mariadb:11.8` with a generated password and one holding a space and a hash.
- `internal/hub`: the compose text per engine; the argv audit with MariaDB's builders; create, destroy and
  each refusal against a fake broker; the ingest rule's cases and the two orders of a destroy's end;
  a real-container test that deploys a
  generated database stack with `deploy.New(collect.ExecRunner{}, t.TempDir())` and removes it.
- `internal/deploy`: the removal's argv through a recording runner, and the Target refusals.
- `internal/agent`: dispatch, timeout and the monitor-only refusal for the new kind.
- `internal/hub/api` with `httptest`, `internal/hub/mcp` over the in-memory transport, `internal/cli`
  through `Run`: `mariadb` accepted, the destroy on each door, the count 147 and the parity test passing.
- `internal/e2e`: a MariaDB database created, backed up and destroyed through the API against a fake agent.
- A browser drive on a scratch database (task 8.2).

## Batch

`batch/platform` is cut from master at f98798d. This line is `feat/more-databases`, with a draft pull request
into the batch branch, merged with `git merge --no-ff` when its quick part passes (`.claude/rules/gates.md`).
The batch's order is fixed: this line first, then `provisioned-servers-in-projects`, `preview-deployments` and
`security-hardening`; `hub-backup` may merge in any position. This line waits on no other.

**The migration number.** `036_more_databases.sql`. The other lines take `037_` (`provisioned-servers-in-projects`),
`038_previews.sql` (`preview-deployments`) and `039_` (`security-hardening`, last so that its new schema test
classifies every `BYTEA` column the others add). `hub-backup` takes none. The file's content does not depend on
its number or on any other line's migration.

**The tool count.** This line adds one route and one tool, `destroy_database`: 147 on `batch/platform` at its
merge. `provisioned-servers-in-projects` makes it 148 and `preview-deployments` 153; each line asserts its own
number at its merge position and no line asserts one that depends on a line that merges after it.

**Shared code this line builds.** The `compose … down` helper in `internal/deploy` (task 5.1) and
`removedOnPurpose` in `internal/hub/ingest.go` (task 6.3) are built here, because this line merges first.
`preview-deployments` calls the helper, adds its rule to `removedOnPurpose`, and builds neither.

**What moves if the owner narrows this line.** Decision 7 moves nothing to another line: the function and
its finished-removal rule (task 6.3) are what the destroy needs, and its alternative is a replan of section 6 here.
Decision 5(c), leaving the destroy out, drops sections 5 and 6 whole.
Then this line adds no tool and builds neither shared piece, and both move to `preview-deployments`: it
builds the `down` helper in `internal/deploy` as its own first task and `removedOnPurpose` with its own rule
as the only one, taking the function's signature, the stack check and the ingest tests of 6.3 from this
file. The counts become 146 here, 147 after `provisioned-servers-in-projects` and 152 after
`preview-deployments`, and each of those two lines' assertions is lowered by one before it is built.

What this line shares with the four it was planned beside:

| File or area | This line | Other line | How it is kept apart |
|---|---|---|---|
| `internal/hub/store/migrations/` | `036_more_databases.sql` | `provisioned-servers-in-projects` (`037`), `preview-deployments` (`038`), `security-hardening` (`039`) | one new file each, numbers fixed by the batch's order |
| `internal/model/model.go` (`CommandKind` constants, `AllCommandKinds`) | `remove_database` | `preview-deployments` (`remove_application`) | each adds its own constant and list entry; a conflict in the list keeps both |
| `internal/agent/agent.go` (`Execute`'s switch, `timeoutFor`) | one case each | `preview-deployments`, the same | different cases of the same switch |
| `internal/deploy` | `RemoveDatabase` and the `compose … down` helper | `preview-deployments`, which brings an application's stack down | this line builds the helper; the other calls it and adds none |
| `internal/hub/ingest.go` (a running container that is gone) | `removedOnPurpose`, with the rule for `machinator-db-<id>` | `preview-deployments`: a preview torn down while running opens the same two alerts | this line builds the function; the other adds its case to it |
| `internal/backup` | `engines.go` builders, `validate` | `hub-backup` (adds `List` in `s3.go`; a host-run command that takes no `internal/hub` code and does not reuse the storage targets) | different files and functions; `hub-backup` adds no engine and this line does not touch `s3.go` |
| `internal/hub/store/databases.go`, `credentials_ciphertext` | read only | `security-hardening` (where the key lives, re-sealing on rotation) | this line adds no sealed column and no new read of one |
| `internal/hub/api/table.go`, the OpenAPI document, `internal/hub/mcp/mcpserver.go`, `parity_test.go`, `internal/hub/mcp/testdata/`, every place that asserts the tool count | one route, one tool (147) | `provisioned-servers-in-projects` (a reboot route and tool, 148), `preview-deployments` (five routes and tools, 153) | appended entries; each line asserts its own count at its merge position; generated files are committed once on the batch branch after the last line merges |
| `internal/cli/databases.go` | `db add` help, `db remove` text, `db destroy` | none | |
| `templates/projects.html` | not touched: this line adds no button | `preview-deployments` adds its own previews block | |
| `README.md` | the databases section, the install section's rollback note | every line | each adds its own paragraph |
| the `databases` spec at archive | one renamed, five modified, four added | `hub-backup` has a capability of its own | deltas apply by requirement name |
| the `agent`, `store`, `api`, `mcp`, `cli`, `secrets-off-argv`, `engine-metrics` specs at archive | hand edits (task 9.1) | any line that adds a route, a tool, a kind or a migration | made in merge order, each line its own rows |

`preview-deployments` plans a kind of its own, `remove_application`, that also runs `compose … down --volumes`,
with a persisted `removing` state and a pass of its own where this line holds a claim in memory. The two removals stay
separate kinds; they share the `down` helper and `removedOnPurpose` and nothing else.
