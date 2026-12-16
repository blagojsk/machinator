## Line and order

Line `feat/more-databases`, branched from `batch/platform` (cut from master at f98798d), with a draft pull
request into it. It merges first in the batch's fixed order (this line, then `provisioned-servers-in-projects`,
`preview-deployments`, `security-hardening`; `hub-backup` takes any position) and waits on no other line.
Migration `036_more_databases.sql`; no change to `go.mod`; one new route and one new tool
(`destroy_database`), so the count on `batch/platform` is 147 at this line's merge. This line also builds two
things the next lines reuse: the `compose … down` helper in `internal/deploy` and `removedOnPurpose` in
`internal/hub/ingest.go`.

What it may share or conflict with, by line (`design.md`, "Batch", has the table):

- `hub-backup`: `internal/backup` (it adds `List` in `s3.go`; this line adds builders in `engines.go`). It
  touches nothing in `internal/hub` and needs no number here.
- `security-hardening`: `internal/hub/store/databases.go` and `credentials_ciphertext`. This line reads the
  password as today and adds no sealed column.
- `provisioned-servers-in-projects`: the migration directory (it takes `037`), `internal/hub/api/table.go`, the
  OpenAPI document, `internal/hub/mcp/testdata/tool_inputs.json` and the tool count, which that line raises by
  one after this one (148). Generated files are committed once on the batch branch.
- `preview-deployments`: `model.CommandKind` and `AllCommandKinds`, the agent's dispatch and `timeoutFor`, a
  `compose … down` in `internal/deploy`, and the running-container-is-gone branch of `internal/hub/ingest.go`.
  This line builds the `down` helper (5.1) and `removedOnPurpose` (6.3); `preview-deployments`, merging after,
  calls the one and adds its case to the other and builds neither. This line adds no button to
  `templates/projects.html`.
- `security-hardening` (`039`, last): its schema test fails on a `BYTEA` column nobody classified; this line
  adds none.

Rules the build must keep (CLAUDE.md and `.claude/rules/`, and for image pins the `databases` spec and
`standards/docs/deploy.md`, since neither rule file states one):

- The constants in `model.CommandKind` are the whole vocabulary: `remove_database` is a new constant, a new
  agent handler and this change, archived in the commit that ships it. No endpoint and no tool runs an
  arbitrary command on a host or takes a container or volume name to remove.
- No caller-supplied string reaches a shell. Arguments go to the `Runner` as separate values; a name is
  rejected by its pattern before use, never sanitised. The removal builds every name from an eight-hex id.
- No secret is an argument (`secrets-off-argv`): MariaDB's password travels in an `--env-file` of mode 0600
  that is removed when the command returns, and the argv audit covers every new builder.
- Images are pinned: an engine's default is a tag naming a release series in `engineDefaults`, never `latest`
  or `lts`, and a caller's tag passes `ValidDatabaseVersion`. The existing engines pin a series tag and not a
  digest, and MariaDB follows them.
- An action needs the `act` scope and writes an `action` event naming the actor. Another organization's
  database is a 404.
- `Service` is the only door to the store; handlers and tools are parse, call, encode. SQL lives in
  `internal/hub/store`. The Docker socket is reached from `internal/collect` only; the removal uses the
  `docker` CLI through the deploy `Runner`, as a deploy does.
- A migration and a `go.mod` change need the owner's explicit yes. Every migration guards itself and only
  expands.
- Tests are table-driven with `t.Run`; a database comes from `storetest.Open(t)`; a test container is removed
  with `docker rm -fv`. Never two `go test` runs in one tree. Lines are at most 120 characters, comments
  sparing, every exported identifier documented.
- Nothing is committed, pushed or deployed unless asked; no host is connected to.

`design.md` holds the decisions these tasks lean on. Sections 5 and 6, tasks 7.2 to 7.4 and the last step
of 7.5 are the destroy. If the owner answers decision 5 with "leave it out", they are dropped, the delta
loses its modified removal and API requirements and its three added requirements on the destroy, the command
kind and the alert, the count stays 146, and the engine's tasks stand as they are. The `down` helper and
`removedOnPurpose` then move to `preview-deployments`, which builds both, and the batch's counts are 146
here, 147 after `provisioned-servers-in-projects` and 152 after `preview-deployments` (`design.md`, "What
moves if the owner narrows this line"). Decision 7 moves nothing to another line; its alternative is a
replan of section 6.

## 0. Before building

- [x] 0.1 The owner answers decisions 1, 2 and 5 of `proposal.md` (MariaDB alone; migration 036; a destroy
      of its own) before anything is built, 7 (the alert rule) before section 6, and 3, 4 and 6 or leaves
      their recommendations standing.
      Verified by the `## Status` of `proposal.md` carrying the owner's words and date for each, and, where
      an answer differs from the recommendation, by the delta, `design.md` and these tasks being revised
      before 1.1 is started.
- [x] 0.2 Probe `mariadb:11.8` on the gate's own Docker, by hand, in a container named
      `machinator-probe-<random>` removed with `docker rm -fv`: show that the tag `mariadb:11.8` pulls and
      which MariaDB release it is; start it from an env-file holding
      `MARIADB_ROOT_PASSWORD` and `MARIADB_DATABASE`; show that `mariadb-dump`, `mariadb` and `mariadb-admin`
      exist and `mysqldump`, `mysql` and `mysqladmin` do not; that `docker exec --env-file` with `MYSQL_PWD`
      lets `mariadb --user root --execute "SELECT 1"` answer and that the same command with a wrong
      `MYSQL_PWD` fails; that `mariadb --protocol tcp --host 127.0.0.1 --execute "SELECT 1"` exits non-zero before
      the server accepts connections;
      that a `mariadb-dump --single-transaction --user root --databases <n>` piped back into
      `mariadb --user root` restores a table. Verified by the commands and their output recorded on the pull
      request. If any of these differs, `design.md` ("The facts about the image are probed…") and the
      delta's tables are corrected before 1.1; if `MYSQL_PWD` is not read, the build stops and the owner is
      asked.
- [x] 0.3 Record the assignment: this line is first in the batch and takes `036_more_databases.sql`.
      Verified by `ls internal/hub/store/migrations/` on `batch/platform` showing no other `036_`.

## 1. Model

- [x] 1.1 `internal/model/databases.go`: `EngineMariaDB DatabaseEngine = "mariadb"`; `DatabaseEngines` in the
      order `postgresql`, `mysql`, `mariadb`, `redis`; `engineDefaults` gains a `scheme` field for all four
      and the row `mariadb` (`mariadb`, `11.8`, 3306, `root`, `/var/lib/mysql`, scheme `mysql`);
      `DatabaseURL` takes the scheme from the table and gives MariaDB the path `/<name>`; the type's comment
      says four. Verified in `internal/model/databases_test.go`: `TestDatabaseEngine` gains the MariaDB row
      (valid, image `mariadb:11.8`, a caller's tag replacing it, port, data directory) and `mongodb`,
      `keydb`, `dragonfly` and `clickhouse` as invalid; `TestDatabaseURL` gains
      `mysql://root:<password>@db1:3306/orders` for MariaDB with and without a public port, and the three
      existing URLs are byte-identical to before; both fail without the row.
- [x] 1.2 `internal/model/databases.go`: `DatabaseService = "db"`, moved from `internal/hub`'s
      `databaseService`, and `DatabaseIDFromContainer(name string) (string, bool)`, the inverse of
      `DatabaseContainer`, accepting `machinator-db-` followed by exactly eight lower-case hex characters.
      Verified by a table test: a round trip for a generated id, and refusals for `nginx`, `machinator-db-`,
      `machinator-db-0a1b2c3d-data`, `machinator-db-0A1B2C3D`, `machinator-db-../../etc`,
      `machinator-verify-0a1b2c3d` and a nine-character id.
- [x] 1.3 `internal/model/model.go`: `RemoveDatabase CommandKind = "remove_database"` with its comment, added
      to `AllCommandKinds`. Verified by `TestBackupCommandKinds` (or the test beside it that walks
      `AllCommandKinds`) naming the new kind, and by every test that asserts the length of that list.

## 2. Store

- [x] 2.1 `internal/hub/store/migrations/036_more_databases.sql`: a header comment of what it does and why it
      may run twice; `ALTER TABLE databases DROP CONSTRAINT IF EXISTS databases_engine_check`; `ALTER TABLE
      databases ADD CONSTRAINT databases_engine_check CHECK (engine IN ('postgresql', 'mysql', 'mariadb',
      'redis'))`. Verified in `internal/hub/store/databases_test.go` on `storetest.Open(t)`: `AddDatabase`
      with `mariadb` succeeds and the row reads back at stack revision 2; a raw insert with `mongodb` fails
      on `databases_engine_check` (the constraint's name asserted, which also proves 021's inline check was
      the one replaced); running the file's body a second time with the store's `Exec`, as
      `engines_test.go` does for 032, and not through `applyMigration`, which would insert the ledger row
      twice and fail for that reason, changes nothing and leaves exactly one check on `engine` (counted in
      `pg_constraint`). The schema test passes untold, and
      `make check`'s previous-release-on-new-schema gate serves. Not started without the owner's yes (0.1).

## 3. The engine in the hub

- [x] 3.1 `internal/hub/databases.go`: `databaseCompose` returns `(string, error)`, gains the MariaDB case
      (`MARIADB_DATABASE`, `MARIADB_ROOT_PASSWORD: "${MACHINATOR_DATABASE_PASSWORD}"`, no `command:`) and a
      default that returns an error naming the engine; `databaseDeployCommand` and `CreateDatabase` carry
      the error, `CreateDatabase` before the row is written; `databaseService` becomes
      `model.DatabaseService`. Verified in `internal/hub/databases_test.go`: `TestCreateDatabaseComposePayload`
      gains MariaDB (image, container name, volume at `/var/lib/mysql`, the two variables, no `command:`
      line, no password in the text, the password in the deploy's variables) and the three existing engines'
      compose text is byte-identical to a golden copy taken before the change; `TestCreateDatabaseRefusals`
      gains `mongodb` and asserts the error lists four engines and no row was written; a direct call of
      `databaseCompose` with an engine constant outside the table returns an error.
- [x] 3.2 Stack revision. No code is expected. Verified by a new case in
      `internal/hub/stackreapply_test.go`: a MariaDB database created through `CreateDatabase` is at
      revision 2, `StacksToReapply` does not list it, and `ReapplyDatabaseStack` on it answers not found.
- [x] 3.3 Engine metrics. No code is expected. Verified by a new case in `internal/hub/engines_test.go`:
      `SetEngine` naming a MariaDB database answers the refusal a MySQL one does.
- [x] 3.4 `internal/hub/databases_test.go`, `TestResolvedVariablesIncludesDatabaseURL`: an application in an
      environment with a MariaDB database resolves `DATABASE_URL_<NAME>` beginning `mysql://root:`, marked
      secret, and a variable set by hand under that name wins. Fails without 1.1.

## 4. The engine on the agent

- [x] 4.1 `internal/backup/engines.go`: `clientEnv`, `readyEnv`, `scratchEnv`, `dumpCommand`,
      `restoreCommand`, `readyCommand`, `checkCommand` and `createCommand` each name the four engines;
      MariaDB's cases are the delta's row (`mariadb-dump`, `mariadb`, `MYSQL_PWD`,
      `MARIADB_ROOT_PASSWORD`, `MARIADB_DATABASE`, `docker run --detach` for the scratch container); Redis
      is `case model.EngineRedis` and what is left of each `default:` returns no program and no environment;
      `saveOffCommand` and `saveCommand` stay Redis's. `internal/backup/backup.go`: a builder that returned
      no program makes the step fail with `backup: no command for engine <e>` before the `Runner` is called;
      `Save` still refuses anything but Redis. Verified in `internal/backup`: `TestCommandsPerEngine` and
      `TestDumpCommandPerEngine` walk `model.DatabaseEngines`, assert the program named per engine per
      builder (MariaDB's never `mysqldump`, `mysql` or `mysqladmin`; MySQL's never `mariadb*`), and assert
      that an engine constant outside the table yields no program from any builder;
      `TestEveryCommandGetsAnEnvFileThatIsGoneAfterwards` and `TestBackupLogHoldsNoPassword` gain MariaDB;
      `TestSave` gains the MariaDB refusal. The PostgreSQL argv is byte-identical to before; the MySQL readiness argv
      changed, from `mysqladmin ping` to the TCP `SELECT 1`.
- [x] 4.2 Real containers: `TestBackupVerifyAndRestoreAgainstRealContainers` in
      `internal/backup/docker_test.go` walks `model.DatabaseEngines`, so it runs MariaDB against
      `mariadb:11.8` with a generated password and with one holding a space and a hash. It fails for MariaDB
      until 4.1 is done. Extend it for `mysql` and `mariadb` to do what the delta's scenario says: create a
      table with one row before the backup, change the row after the verification, restore, and read the
      original row back with the engine's own client through `docker exec --env-file`. Verified by the run,
      with `-count=1`, and by `docker ps -a` showing no `machinator-db-` or `machinator-verify-` container
      of the test's ids afterwards.
- [x] 4.3 `internal/hub/argvaudit_test.go`: `backupBuilder` recognises MariaDB's programs
      (`mariadb-dump`, `mariadb --user root` with `-i`), and the runtime rows that drive
      `runBackups` walk `model.DatabaseEngines`. Verified by `TestEveryCommandBuilderKeepsSecretsOffTheCommandLine`
      passing with a sentinel password for MariaDB, and failing when `clientEnv`'s MariaDB case is changed by
      hand to put the password in an argument (shown once, then reverted).

## 5. The removal on the agent

- [x] 5.1 `internal/deploy/deploy.go` (or a new `internal/deploy/remove.go`): `Deployer.RemoveDatabase(ctx,
      databaseID string) (Result, error)`. It refuses an id that is not eight hex characters; finds the
      directories under the root whose name ends `-db-<id>` and passes `model.ValidComposeName`; with
      exactly one that holds a `model.DefaultComposePath` declaring `container_name: "machinator-db-<id>"`,
      runs `compose -p <name> -f <file> down --volumes --remove-orphans` through a new helper, `down`
      (project, and a compose file that may be empty, in which case `-f` is left out), which
      `preview-deployments` reuses for an application's stack and does not rewrite, and leaves alone a directory whose
      compose file does not declare it; then `docker rm --force --volumes machinator-db-<id>` and `docker
      volume rm --force machinator-db-<id>-data`; then the two listings of the delta (`docker ps --all
      --filter name=^machinator-db-<id>$ --format {{.Names}}`, `docker volume ls --filter
      name=machinator-db-<id>-data --format {{.Name}}`), each line compared with the exact name; then, only
      when both listings exited zero and neither held the name, removes that directory and answers ok. A
      listing that fails answers an error naming it and leaves the directory; a name still listed answers an
      error naming what is left and leaves the directory. With two matching directories it skips the compose
      step, runs the by-name steps and the listings, removes neither and answers an error naming both. The
      log is the build log every deploy returns. Verified in `internal/deploy` with a recording `Runner`
      whose answers are scripted and `t.TempDir()` as the root: the argv, each argument a value of its own,
      in order, the directory removed after the listings and not before; no call names anything but the two
      derived names and the one project; the no-directory case runs the by-name steps and answers ok when
      both listings are empty; a container listing that exits non-zero, and a volume listing that does (an
      error each, the directory still there, never ok); a volume listing that holds
      `machinator-db-<id>-data-old` and not the exact name (ok); a listing that still holds the name (an
      error, the directory still there); the two-directory case; a directory ending `-db-<id>` whose compose
      file names another container (no `compose` call, the directory still there); a `down` that fails still
      runs the by-name steps and the listings.
- [x] 5.2 Real containers: a test in `internal/deploy` (beside the package's other Docker tests, or new as
      `remove_docker_test.go`) that deploys a generated Redis database stack with
      `New(collect.ExecRunner{}, t.TempDir())` and a compose text like `databaseCompose` writes, plus a
      second one as a neighbour, then calls `RemoveDatabase` for the first. Asserted with `docker`: the
      first's container, volume and `<project>_default` network are gone and its directory is gone; the
      neighbour's container, volume and directory are untouched; a second call answers ok; a call after the
      directory was deleted by hand (third stack) still removes the container and the volume. Cleanup
      removes everything with `docker rm -fv` and `docker volume rm`. Fails without 5.1.
- [x] 5.3 `internal/agent/agent.go`: `DeployExecutor` gains `RemoveDatabase`; `Execute` gains `case
      model.RemoveDatabase`, which takes the id with `model.DatabaseIDFromContainer(cmd.Target)`, refuses
      with `not a managed database's container` when it does not parse, and answers the executor's log as
      Output; `timeoutFor` lists the kind with the deploy kinds; the monitor-only refusal covers it with no
      edit, since it refuses everything but the log kinds. `internal/cli/agent.go` needs no flag. Verified in
      `internal/agent/agent_test.go`: a table of Targets (the refusals of 1.2) reaching no executor; a good
      one reaching it with the id; `c.Deploy == nil` answering `deploys not available`; `timeoutFor`; a
      monitor-only agent refusing it; and the fake executors of the package's other tests gaining the method.
- [x] 5.4 `internal/hub/argvaudit_test.go`: the source scan finds `deploy.Deployer.RemoveDatabase`. It is
      added to `noSecret` with the reason "builds names from a database id; no secret reaches it", and a
      runtime row drives it through the recorder with every sentinel in play and asserts none appears.
      Verified by the test failing before the entry is added, naming the function.

## 6. The destroy in the hub

- [x] 6.1 `internal/hub/databases.go`: `ErrDatabaseRemoving` (`the database is already being removed`) and
      `ErrDatabaseCreating` (`the database is still being created`); `beginRemoval` and `endRemoval` on a set
      of ids beside the restore one, which holds nothing but the ids;
      `Service.DestroyDatabase(ctx, p, db) error` in the order of the delta:
      `mayOperate`; not `creating` unless the row is older than `s.deployTimeout+deployGrace` by the
      service's clock; host read and online (`ErrHostUnreachable`, which an offline host answers even while
      a restore is in flight); then one critical section that refuses a restore in flight
      (`ErrRestoreInFlight`), a re-apply in flight (`ErrStackReapplying`) and a removal in flight
      (`ErrDatabaseRemoving`), in that order, and takes the claim; the first `action` event; then on
      a detached goroutine bounded like a deploy, `runCommand` with a `remove_database` command whose Target
      is `model.DatabaseContainer(db.ID)` and which carries no `Deploy`, `Backup` or other payload. On ok:
      under `removalEndMu`, `DeleteDatabase` in the store and the recoveries for any alert left open
      (`OpenAlerts`, filtered as the delta says); then the closing event (info),
      `publishWork(…, WorkDatabase, db.ID, "removed", true)` and `endRemoval`. On anything else: the reason
      to `s.log`, the closing event as a warning ending in one of the delta's three sentences, chosen by
      transport error, `model.IsUnknownKindRefusal` and the rest, then `endRemoval`; no alert is read or
      changed. `removalEndMu` is a mutex of the service held with no other lock (design, "One ordering
      rule"); 6.3 takes it in ingest.
      `internal/hub/stackreapply.go`: `ReapplyDatabaseStack` refuses with `ErrDatabaseRemoving`
      while the removal claim is held. The locking is the design's: the removal set is written only with
      `restoreMu` and `reapplyMu` both held, in that order, and read under either; `DestroyDatabase` checks
      restore, re-apply and removal in flight and takes its claim in one critical section holding both, after
      the host read; `beginRestore` and `claimReapply` each check the removal set inside the section that
      takes their own claim. A test starts a destroy and a re-apply of one database from two goroutines
      behind a barrier, many times under `-race`, and asserts that exactly one is accepted each time; the
      same for a destroy and a restore. The four event texts are the delta's, word for word.
      `queueRestore` refuses with `ErrDatabaseRemoving` while the claim is held. `DeleteDatabase` is
      unchanged. Verified in `internal/hub/databases_test.go` against the package's fake broker, one `t.Run`
      each: the happy path (one command of the kind and Target, no payload; two events naming the actor, the
      second naming `machinator/<org>/<database>/`; the row, its schedule and its backup rows gone; the notice; no
      recovery event when no alert was open); a host that answers not ok (row, schedule and backups
      unchanged; the warning ends `the host could not remove it`; no tool output in the event); the
      unknown-kind refusal; a transport error; each of the five refusals queuing nothing and writing no
      event, the offline host and the re-apply in flight among them; a re-apply refused while a destroy is
      in flight; a destroy that times out after a report dropped the container (row kept, both events
      written by ingest and both alerts open, no recovery emitted, and a second destroy resolving them); an
      offline host with a restore in flight answering `ErrHostUnreachable`; a `creating` row one minute old refused
      and one older than the deploy budget accepted, with the clock injected; a second destroy accepted
      after a failed one; a restore refused while a destroy is in flight; a principal that may not operate
      in the project refused; another organization's database not found; `DeleteDatabase` still sending no
      command; with a `container_exited` alert open for the container and a `stack_degraded` alert open for
      a subject ending `-db-<id>`, a destroy that ends ok emitting both recoveries and leaving neither open,
      while an alert for another database's container on the same host stays open; and two cases named for
      the interleaving each pins, with the destroy's ok end and ingest of a report without the container
      each held at a hook before it takes `removalEndMu`: `ingest then end` (both events written, then both
      recoveries, no alert open) and `end then ingest` (no event at all, no alert open), and the two again
      unordered, many times under `-race`, asserting no alert open each time. The unordered case fails when
      either side does its two steps outside the mutex.
- [x] 6.2 `internal/hub/api/respond.go`, `internal/hub/mcp/tools.go`: `ErrDatabaseRemoving` and
      `ErrDatabaseCreating` answer 409 with their text and a tool error, where `ErrRestoreInFlight` is
      mapped, and so does `ErrStackReapplying` on the destroy route and tool. `internal/hub/web/databases.go`:
      the restore form answers 409 for `ErrDatabaseRemoving` as it does for a restore in flight;
      `internal/hub/web/stacks.go` answers a re-apply refused with `ErrDatabaseRemoving` as it answers
      `ErrStackReapplying`. Verified by the 409 cases 7.2 and 7.3 name for all three errors, a case in
      `internal/hub/web/databases_test.go` for the restore form, and a new case in
      `internal/hub/web/stacks_test.go`: the platform operator's re-apply of a database whose destroy is in
      flight answers 409 and not 500, and queues nothing.
- [x] 6.3 `internal/hub/ingest.go`: `removedOnPurpose(ctx, host, container) bool`, where `container` is
      the previous snapshot's record, its name and its compose project label, and the body is a short list
      of rules any of which may answer yes. It is the one function `preview-deployments` adds a rule to, by
      project, without touching the loop. It is called in the loop over previous containers before
      `container_exited` is emitted for one that was running, and again where `stack_degraded` is emitted
      for a stack that is gone, once per previous container of the stack; that event is not written when
      every one is answered yes there, and the earlier answers are not reused. This task builds the
      function and its one rule, `databaseRemoved`: the name parses with `model.DatabaseIDFromContainer`, the
      organization's store has no database of that id, and the hub finished destroying it on that host within
      `finishedRemovalWindow`, in the record `deleteDestroyed` writes (`finishedremovals.go`, shared with the
      preview rule and keyed by a kind). The store is not read for a name that does not parse, and the rule
      reads no removal claim. For a name that parses, ingest holds `removalEndMu` from the question to the
      event's write, at both places (design, "One ordering rule"). Verified in `internal/hub` ingest tests
      (`TestRemovedOnPurposeInIngest`), one `t.Run` each: a destroy ended ok and the container leaves (no
      event, no open alert); a row deleted with no destroy, a record past the window, a record for another host
      and a preview's record with the same id (each raises both events); a database's record that does not
      silence a preview's container; the row is gone and the container is reported `exited`
      (`container_exited`, as before); the row exists and the container leaves, with and without a destroy
      in flight (both events both times); the container had exited and an alert was open, then it is
      removed (`container_recovered`, the alert resolved); a container named `machinator-db-x` that is not
      a database's (both events); a stack of two containers of which one is answered yes and one no
      (`stack_degraded` raised once); and a rule added in the test that matches on the compose project
      label alone, for which neither event is written for a container whose name matches nothing, which is
      the case `preview-deployments` will add. `internal/hub/sqlcount_test.go` passes with its counts
      unchanged, and gains a case showing that a report in which nothing left costs no extra query.
- [x] 6.4 Real containers, hub to host: a test in `internal/hub` beside `stackreapply_docker_test.go` that
      brings a Redis database stack up from `databaseCompose` with `docker compose` in a directory named as
      `prepareGenerated` names it, then runs `deploy.Deployer.RemoveDatabase` on that root and feeds the hub
      two reports, one with the container running and one without it, with the row deleted in between as
      `DestroyDatabase` does. Asserted: the container and the volume are gone from Docker, and the hub's
      event log holds no `container_exited` and no `stack_degraded` for them. Fails without 5.1 and 6.3.

## 7. The doors

- [x] 7.1 The engine on the three doors. `internal/hub/api/table.go`: the create route's request
      documentation names four engines. `internal/hub/mcp/databases.go`: `create_database`'s `engine` schema
      text reads `postgresql, mysql, mariadb or redis`. `internal/cli/databases.go`: usage and `--engine`
      help name `postgresql|mysql|mariadb|redis`. Verified: `TestCreateDatabase` in
      `internal/hub/api/databases_test.go` gains `mariadb` (201, the URL beginning `mysql://root:`) and
      `mongodb` (400, the text listing four); `TestCreateDatabaseTool` over the in-memory transport gains
      `mariadb`, its result holding no connection URL; `TestDBAdd` through `Run` gains `--engine mariadb`.
- [x] 7.2 `internal/hub/api/databases.go`, `internal/hub/api/table.go`: `destroyDatabase` handles `POST
      /api/projects/{project}/environments/{env}/databases/{db}/destroy`: resolve, call `DestroyDatabase`,
      answer 202 with the `databaseResponse` and no `connection_url`. The route's entry is `doorAct`, with
      the three path parameters, `Status: http.StatusAccepted` and a summary that says the container and the
      volume are removed from the host, that it cannot be undone and that the bucket's objects stay. The
      `DELETE` entry is untouched. The completeness table of `reach_test.go` gains the route, as a write
      that needs the database's project. Verified in `internal/hub/api/databases_test.go` with `httptest`: a
      new `TestDestroyDatabase` with 202 and the row in the body and one command queued; a read token (403);
      a principal with no grant on the project (as the reach table says); another organization's database
      and another environment's (404); the three 409s with their text (`ErrDatabaseCreating`,
      `ErrDatabaseRemoving`, and `ErrStackReapplying` for a Redis database whose stack is being re-applied),
      and `ErrRestoreInFlight`'s; an offline host; and `TestDeleteDatabase`
      asserting that a `DELETE`, with or without a stray `?destroy=true`, queues no command and answers 204.
      The OpenAPI test passes with the new entry.
- [x] 7.3 `internal/hub/mcp/databases.go`, `internal/hub/mcp/mcpserver.go`: the tool `destroy_database`,
      input `databaseIn`, calling `requireAct`, `resolveDatabase` and `DestroyDatabase` and answering
      nothing; `descDestroyDatabase` says the container and its volume are removed from the host, that this
      cannot be undone, that the objects in the bucket stay, and that `list_databases` and the events are
      where the outcome is read; `descDeleteDatabase` names `destroy_database` as what removes them.
      `parity_test.go` maps the new route to the tool; `internal/hub/mcp/testdata/tool_inputs.json` is
      regenerated on the batch branch. Verified over the in-memory transport in
      `internal/hub/mcp/databases_test.go`: the tool queues one command and answers no error and no
      connection URL; a read-scope caller is refused (`TestDatabaseActToolsForbidden` gains it);
      `ErrDatabaseCreating`, `ErrDatabaseRemoving`, `ErrStackReapplying` and `ErrRestoreInFlight` are each a
      tool error carrying the error's text; `delete_database` still queues nothing. `TestListTools` and every other
      place that asserts the count read 147, and the parity test passes with no route unaccounted for.
- [x] 7.4 `internal/cli/databases.go`: `db destroy NAME --project P --env E`, sharing `remote`'s client as
      the other `db` commands do, posting to the destroy route and printing that the removal of the
      container and the volume was queued on the host, that `mach db list` and the event log say how it
      went, and the bucket prefix `machinator/<org>/<database>/`; it prints no `docker` command. `db remove`'s
      text gains one line naming `mach db destroy`; the usage lists the new command. Verified through `Run`
      in `internal/cli/databases_test.go`: a new `TestDBDestroy` against an `httptest` hub (method and path
      asserted, the output asserted, no `docker rm` in it), a 409 printed as the hub's text with a non-zero
      exit, the usage errors of a missing name, project or environment; `TestDBRemove` asserting the new
      line and that its request is still a `DELETE` with no query.
- [x] 7.5 `internal/e2e/e2e_test.go`, in the managed-databases section: a second database with the engine
      `mariadb` is created through the API (the deploy the agent saw carries `mariadb:11.8`,
      `MARIADB_ROOT_PASSWORD: "${MACHINATOR_DATABASE_PASSWORD}"` and no password), backed up (the command's
      `backup.engine` is `mariadb`), then destroyed through the new route: 202, the agent saw one
      `remove_database` with the Target `machinator-db-<id>`, and the listing no longer holds it. The
      section's existing assertions are unchanged, and the tool count assertion reads 147.

## 8. Documentation and the drive

- [x] 8.1 `README.md`: the databases section names MariaDB, its default image and that its URL begins
      `mysql://`; says that agents are updated before the first MariaDB database is created and what an
      older agent answers; documents `mach db destroy`, that it cannot be undone, that the bucket's objects
      stay, and how it differs from `mach db remove`; the install section's rollback notes gain the
      paragraph of `design.md`, "Rollback"; the tool count reads 147. Verified by reading the rendered
      sections against `design.md`, and by `grep -c mariadb README.md` being above zero.
- [x] 8.2 Browser drive, on a scratch database with a local hub and a local agent on the developer's own
      Docker (CLAUDE.md, "Drive a hub and an agent against a scratch database"), a storage target pointing
      at a local S3-compatible container. Signed in as an owner: create a project, an environment and, with
      `mach db add --engine mariadb`, a database; the projects page shows the row `mariadb 11.8` with the
      badge `running` and the three buttons; Back up shows a last backup; Verify turns its badge to
      `verified`; Restore answers and the events page shows the restore's two `action` events;
      `/admin/stacks` as the platform operator does not list the database; the host page shows the container
      `machinator-db-<id>` and its stack owned by a database. Then `mach db destroy`: the row leaves the
      projects page, the host page shows neither the container nor the stack after the next report, the
      alerts page shows no open alert for either, the events page shows the two `action` events naming the
      actor, and `docker ps -a` and `docker volume ls` on the machine show neither. The refusal: a
      `mach db destroy` of a database while a restore of it runs prints the 409's text and removes nothing.
      The role that must not: a member holding `viewer` sees the row and none of the three buttons, and a
      `read` token's `mach db destroy` is refused. No page gains a destroy button, which is also looked for.
      Verified by what was seen, written on the pull request.
      Done 2026-12-15 by the orchestrator's drive on #200 (comment of 2026-12-15): creating a MariaDB database
      showed `mariadb 11.8` with the badge `RUNNING`; a destroy by a read token was refused; a destroy by an act
      token removed the container and the volume and left no alert; the record-only removal raised its alert. The
      backup-to-S3 and restore half was not driven. Deferred to #209.

## 9. Archive

- [x] 9.1 At archive, by hand, in the commit that ships the change, against the main specs as the archive
      left them: the `agent` spec's command-kind table gains `remove_database` with what it does and through
      which executor; the `store` spec's migration list gains `036_more_databases.sql` and its `databases`
      row names the four engines where it names any; the `api` spec's route table gains the destroy route;
      the `mcp` spec's tool table gains `destroy_database`, its `create_database` row names `mariadb`, and
      its heading reads the count the batch ends at; the `cli` spec gains `db destroy` and the four engines
      where it lists them; the `secrets-off-argv` spec's table gains a row for `docker exec` of
      `mariadb-dump` and `mariadb` (`--env-file`, as `MYSQL_PWD`), its MySQL row drops `mysqladmin`, and its
      backup scenario names MariaDB; the `engine-metrics` spec's "MySQL, Redis and log parsing are deliberately
      not here" no longer calls `more-databases` the change on record for widening the vocabulary and says a further
      engine is a change that proposes it; the `compose-stacks` spec's requirement on a stack that is no
      longer in the report points at the `databases` requirement for the one exception. Verified by
      `grep -c` in each main spec for each new name, with the backticks, none at zero, and by `openspec
      validate --all --strict --no-interactive`.
      Done 2026-12-15: `agent`, `store`, `api`, `mcp` (heading 153, `destroy_database`, `mariadb`), `cli`,
      `secrets-off-argv` (MariaDB row added, MySQL row without `mysqladmin`, backup scenario names MariaDB),
      `engine-metrics` and `compose-stacks` edited by hand; `grep -c` of each new name in its spec is above zero and
      `openspec validate --all --strict --no-interactive` passes for every spec and every change but
      `contabo-provider`.
- [x] 9.2 After archiving, read the merged `databases` spec once against `git diff` on
      `openspec/specs/databases/spec.md`: the engines requirement carries its new name; the removal
      requirement lost no sentence and no scenario the main spec had; the other three modified ones lost
      only what `design.md` lists (the three-engine sentence and its mention of this change); and the
      requirements "The MCP tool catalogue exposes databases and backups…" and "The CLI manages databases
      and storage targets…" are corrected by hand to name `destroy_database`, `mariadb` and `db destroy`
      where they list tools, engines and verbs. Verified by the diff.
      Done 2026-12-15: `git diff` on `openspec/specs/databases/spec.md` read; the engines requirement is `Four engines
      are the whole vocabulary`, no sentence of the removal requirement was lost, the other modified requirements lost
      only what `design.md` lists, and the MCP and CLI requirements now name `destroy_database`, `mariadb` and `db
      destroy`.

## 10. Ritual

- [x] 10.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`, `openspec
      validate --all --strict --no-interactive`, through `mkdir -p logs && make check > logs/check.log
      2>&1`, its exit code read. The tool-count recount: one tool was added, so the count is 147 on this
      line, the first to merge (148 once `provisioned-servers-in-projects` is in, 153 once `preview-deployments`
      is), in `TestListTools`,
      `http_test.go`, `internal/e2e`, `README.md` and the `mcp` spec's heading, `grep -c 'mcp.AddTool'
      internal/hub/mcp/mcpserver.go` agrees, and the parity test passes with no route unaccounted for. The
      line itself is merged on its quick part (`make quick`) and the tests of the packages it changed, the
      real-container tests of 4.2, 5.2 and 6.4 among them; the full gate runs once on `batch/platform`.
      Done by the full gate recorded on #200 at the batch tip, and the Fable review rounds recorded there.
