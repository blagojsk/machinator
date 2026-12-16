## Status

Answered 2026-12-15 by the owner in chat, "Approve all", to the batch's list of recommendations: decisions 1 and 3
to 7 take their recommendation. Decision 2, migration `036`, was approved the same day in chat, "Yes, all four", to
migrations 036 to 039.

Planned 2026-12-14 as a line of batch 4, `batch/platform` (cut from master at f98798d); nothing is built. The
backlog entry of 2026-09-13 named five engines "by demand" and a hub-driven removal. The plan narrows it to
one engine, MariaDB, and one destroy that is an act of its own, and `design.md` and `tasks.md` carry it. The
repository records no demand for any engine (a search of the specs, the changes and the code on 2026-12-14
finds none of the five named outside this change), so the choice below is by cost and risk, and it is the
owner's to change.

Nothing is built until the owner has answered decisions 1, 2 and 5; section 6 of `tasks.md`, the destroy in the
hub, is not built until 7 is answered. A migration needs the owner's explicit yes (CLAUDE.md, "Never, unless
explicitly asked"); `go.mod` does not change.

Decisions for the owner, each with the plan's recommendation:

1. **Which engine first.** Recommended: MariaDB alone. Its clients read the password from `MYSQL_PWD`, so it
   takes the `--env-file` path batch 3 built (`secrets-off-argv`) with no new mechanism, and it is the one
   engine of the five whose dump, restore and readiness are a row beside MySQL's. MongoDB is the next most
   likely to be asked for, and it is left out because its tools read no password from the environment: it
   needs a mechanism of its own and should be planned as its own change. KeyDB, Dragonfly and ClickHouse stay
   out for the reasons in the delta's last requirement. The alternative is MariaDB and MongoDB together, which
   roughly doubles the line and adds a new way to hand over a secret.
2. **Migration `036_more_databases.sql`.** It widens the `databases.engine` check to four values and adds
   nothing else. Asked for here. The batch's order is fixed: this line merges first and takes `036`, then
   `provisioned-servers-in-projects` takes `037`, `preview-deployments` `038` and `security-hardening` `039`
   (`design.md`, "Batch").
3. **MariaDB's default image is `mariadb:11.8`**, pinned to a release series as `postgres:18-alpine`,
   `mysql:8` and `redis:7-alpine` are. Recommended, on the planner's recollection that 11.8 is MariaDB's
   current long-term series; task 0.2 checks that the tag exists and what it ships before anything is built.
   The alternative is `mariadb:lts`, which moves under a running fleet and is refused by the delta.
4. **A MariaDB database's `DATABASE_URL_<NAME>` begins `mysql://`.** Recommended: MariaDB answers the MySQL
   protocol, and an application moved from the `mysql` engine keeps the URL it had. Which drivers accept
   which scheme was not checked for this plan and is an assumption; a variable set by hand under the same
   name wins, which is the way out either way. The alternative is `mariadb://`.
5. **Removal stays as it is; destroying data is an act with its own name.** The backlog entry read as
   "removal brings the database down and removes its volume". The `databases` spec refuses that in two
   sentences: "deleting somebody's data because a row was removed is not a thing to do by inference", and
   "one command that did both under one name would be exactly the inference this refuses". Recommended:
   `POST …/databases/{db}/destroy`, the tool `destroy_database` and `mach db destroy` remove the container,
   the volume and the directory through a new command kind, `remove_database`, and then the record; `DELETE`,
   `delete_database` and `mach db remove` are untouched. It takes the same right as a removal and a restore
   (`act`, and operating in the project), a model may call it, and there is no dashboard button. It is one
   route and one tool more: 147 from this line. Three alternatives: (a) a `destroy` parameter on the existing
   `DELETE`, tool and command, which keeps the count at 146 but drops the spec's second sentence and needs
   one route entry to answer two statuses; (b) every removal destroys, the backlog's literal reading, which
   this plan advises against; (c) leave the destroy out of this change, which `tasks.md` allows: its
   sections 5 and 6 and the destroy's tasks of section 7 can be dropped without touching the engine's. Under
   (c) the two pieces `preview-deployments` reuses, the `compose … down` helper and `removedOnPurpose`, are
   no longer built here and move to that line, and the batch's tool counts become 146 here, 147 after
   `provisioned-servers-in-projects` and 152 after `preview-deployments`, in place of 147, 148 and 153.
6. **A destroy leaves the backups' objects in the bucket and takes no last backup on its own.** Recommended:
   the objects are the last copy, and the closing event names their prefix. The cost is that the hub's list
   of them goes with the record, as it does on a removal today. The alternatives are to delete the objects
   too, or to refuse a destroy unless a backup succeeded recently; neither is planned.
7. **A destroy may notify once before it resolves, and a database's container that vanishes after a removal the
   hub finished raises no alert.** A destroy removes a running container, which today opens a
   `container_exited` and a `stack_degraded` alert that nothing ever resolves. Recommended, because it is the
   simple rule: ingest knows nothing of a destroy in flight and writes its events as usual; a destroy that
   ends ok deletes the row and resolves both alerts if they are open; after that, and for ten minutes, ingest
   raises neither for a `machinator-db-<id>` that leaves a report when no `databases` row has that id and the hub
   finished destroying that database on that host. The record is the one a preview's finished removal already
   keeps, in memory. A destroy that fails
   changes no alert. Two costs. A deliberate destroy sends one exited notification, and one for the stack,
   then resolves them, when a report lands in the seconds between the host's removal and the row's deletion;
   usually none lands. And a hub that restarts between a destroy's ok end and the report that
   drops the container forgets the record, so that report opens `container_exited` and `stack_degraded` that
   nothing resolves; a preview's record has the same gap and it is accepted. The rule does not reach further than
   a destroy: a database removed record-only, or a row deleted any other way, whose container then vanishes
   does alert, because the hub finished nothing. The alternative is to suppress the events while a destroy is in
   flight and
   hand them back when it fails: no notification on a deliberate destroy, at the price of state shared in
   memory between ingest and the destroy's end, in which four review rounds each found a new race. It is not
   planned; choosing it means planning section 6 of `tasks.md` again. Either answer leaves `removedOnPurpose`
   built here (task 6.3), so nothing moves to `preview-deployments` and no count changes.

## Why

**What.** MariaDB beside PostgreSQL, MySQL and Redis; and a managed database's container, volume and directory
removed by the hub when a caller asks for that by name, which today is the `docker rm -f` and
`docker volume rm` that `mach db remove` prints for an operator to run by hand.

**What it builds on.** The `databases` spec is built: an engine is a row of `engineDefaults` in
`internal/model`, a case of `databaseCompose` in `internal/hub`, a case of each builder in `internal/backup`
and a value of the `databases.engine` check. `secrets-off-argv` (archived 2026-12-14) moved every database
password off command lines and added the stack revision; a new engine follows both from its first commit.
`compose-stacks` gave the hub stack verbs, none of which removes anything.

**Why now, and why only this.** It waits on no one but the owner's answers above. MongoDB, KeyDB, Dragonfly
and ClickHouse remain by demand, each as its own change.

## What Changes

- Adds the engine `mariadb` (`mariadb:11.8`): its constant, its row of defaults, its compose file, its dump,
  restore, readiness and check argv, and its connection URL.
- Adds migration `036_more_databases.sql`: the `databases.engine` check accepts `mariadb`.
- Adds the command kind `remove_database`, its constant, its agent handler in `internal/deploy`, and its
  place in the agent's dispatch and timeouts.
- Adds `Service.DestroyDatabase`, the route `POST …/environments/{env}/databases/{db}/destroy`, the tool
  `destroy_database` and the command `mach db destroy`. The tool count goes from 146 to 147 on this line, the first of
  the batch.
- Changes ingest: a database's container that leaves a report after a destroy the hub finished, with no record
  naming it, raises no `container_exited` and no `stack_degraded`, and a destroy that ends ok resolves any that
  were open. It
  builds `removedOnPurpose` in `internal/hub/ingest.go` and the `compose … down` helper in `internal/deploy`,
  which `preview-deployments` (merging after this line) reuses and does not build again.
- Makes every per-engine switch name its engines and refuse the rest, where today an engine it does not name
  is treated as Redis or as MySQL.
- No change to `go.mod`, no new table, no new column, no new event kind, no dashboard page.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `databases`: the vocabulary becomes four engines; the compose and executor contracts gain MariaDB; a
  destroy and the command kind behind it are added beside removal, which keeps its meaning; ingest gains the
  removed-on-purpose rule; the four engines left out are named with the reason for each.

The `secrets-off-argv`, `engine-metrics`, `store`, `api`, `mcp`, `cli`, `agent` and `compose-stacks` specs
name engines, command kinds, the migration list, the route table, the tool table or the stack that is gone
from a report, in places other lines of the batch also edit. They are edited by hand at archive (`tasks.md`
9.1), as `project-access` 12.1 did.

## Prerequisites

The owner's answers to decisions 1, 2 and 5, and to 7 before section 6 of `tasks.md` (Blagoj). Nothing else: the
`databases`, `secrets-off-argv` and `compose-stacks` specs are built.

## Impact

- Code: `internal/model` (engines, command kinds), `internal/hub` (create, destroy, ingest),
  `internal/hub/store` (one migration), `internal/backup` (per-engine builders), `internal/deploy` (the
  removal), `internal/agent` (dispatch), `internal/hub/api`, `internal/hub/mcp`, `internal/cli`, `README.md`.
- Hosts: an agent older than this release refuses a MariaDB backup and a `remove_database`; both fail loudly
  and change nothing. Agents are updated before the first MariaDB database is created.
- Gate: the real-container backup test pulls `mariadb:11.8` once and runs two more subtests in parallel.
- Rollback: the previous release serves on the widened check. It does not know `mariadb`; `design.md` says
  what that means for a MariaDB database created in between.
