## Context

The proposal and its three requirements were drafted on 2026-09-13. This file records what was checked against
`batch/platform` at f98798d on 2026-12-14, what the plan now says differently, and the decisions the tasks lean
on. Six of them are the owner's (`proposal.md`, "Decisions for the owner"); each is written here as recommended
and marked, and the tasks that depend on one say so.

What exists today, and what each decision starts from:

- **A self-hosted hub has no backup.** `deploy/install.sh hub` writes `/opt/machinator/compose.yml` and `.env` and
  starts two containers; the README's by-hand path runs the systemd unit against a PostgreSQL the operator
  provides. Neither path mentions a backup.
- **The machinator binary is on the hub's host either way.** `cmd_hub` of `install.sh` calls `install_binary`
  into `/usr/local/bin` before it starts the Compose stack, and the systemd unit runs that binary.
- **The hub's image has no PostgreSQL client.** `Dockerfile` is `gcr.io/distroless/static-debian12:nonroot`
  with the one binary.
- **The hub's database role cannot read every row for a dump.** Tables are under forced row-level security,
  the hub refuses to start as a superuser or with `BYPASSRLS` (`Store.CheckRoleSecurity`, `organizations`
  spec), and it reads across organizations only inside transactions that set `app.across`. `pg_dump` runs
  with `row_security = off` and fails on a table whose policy would filter it, rather than dumping a part.
- **Storage targets belong to an organization.** `storage_targets` carries `org_id` and 021's policy; a
  target's secret is sealed under a key derived per organization.
- **`internal/backup.Client`** puts, gets and deletes with a Signature Version 4 of its own. `Put` needs the
  size and the SHA-256 before the upload starts, so a dump is spooled first. It has no listing, sends no
  `Content-MD5`, and refuses a key that contains `..`.
- **`collect.ExecRunner.RunStream`** runs a program with its streams apart; `internal/backup` already dumps a
  managed database through it (`backup.Runner`).
- **`machinator hub update`** is the precedent for a `hub` subcommand that is not the server: dispatched in
  `internal/cli/cli.go` before `runHub`, no store, no scope, no `action` event, and it "SHALL NOT touch systemd
  itself" (`cli` spec).

## What the check against the code changed

| Was (2026-09-13) | Is | Why |
|---|---|---|
| "the hub's own database dumped ... on a schedule", by the hub | a command run on the hub's host by a systemd timer | the image has no `pg_dump`; the hub's role is bound by row-level security; a process cannot report that it is down |
| "reusing ... the storage targets" | settings of its own, `MACHINATOR_HUB_BACKUP_S3_*` | a storage target is one organization's and is sealed under that organization's key; the dump is every organization's |
| "a path that does not require a container to exec into" | `pg_dump` runs where PostgreSQL is: inside the `db` container of the hub's own compose file, or on the host | the premise held only for the systemd install; under Compose the hub's database is a container, and its own `pg_dump` is the one whose version always matches the server |
| "a documented, tested restore" | a `restore` command, a `restore-drill` command and its monthly timer, and the README's steps | a restore nobody runs is not tested; the drill is what proves a backup restores |
| the timer "is either retired in its favour or kept" | an operator's own timer is left alone; these units replace nothing | the key and bucket of such a setup are not an application's to hold |
| a new capability and "Modified Capabilities: None" | `cli` and `configuration` each gain one requirement | commands and settings are contracts those specs own (`openspec/config.yaml`, rules for specs) |

## Decisions

### The backup is a command on the host, not a ticker in the hub (owner's decision 1, recommended)

`machinator hub backup` is run by `machinator-hub-backup.timer`. The hub's process gains nothing.

Reasons. The dump has to be taken by a role outside row-level security, and the hub must never hold one
(`organizations` spec, "refuse to start"). `pg_dump` has to exist where the dump runs, and the image is
distroless on purpose. A storage credential and an encryption passphrase inside the hub would sit in the
process every organization's requests reach. And the failure that matters, the backup that stopped, is
visible to systemd and to an agent watching units, and invisible to a ticker that died with its hub.

Rejected: **a ticker that runs `pg_dump`** (the 2026-09-13 shape). It needs a PostgreSQL 18 client in the
image, which ends the single static binary on a distroless base, and a second database role or
`--enable-row-security` with `app.across` set through `PGOPTIONS`, where one policy written without the
`app.across` clause would drop that table's rows from every dump without an error. Rejected: **a dump format
of machinator's own**, `COPY ... TO STDOUT` per table over `pgx` with the schema rebuilt from the embedded
migrations. It needs no client, but the restore has to load rows into tables whose policies refuse `COPY FROM`
(`store` spec, "row-level security refuses `COPY FROM`"), order them by foreign key, reset sequences and stay
correct for every future migration; a backup format only this binary can read, proven only by this
repository's tests, is the wrong place to be original. Rejected: **a shell script**,
generalised. It would restate the signer `internal/backup` already has pinned to published vectors, would
speak only virtual-host addressing (`curl --aws-sigv4`), and would be tested in a container harness instead
of `go test`. Rejected: **dropping the change**; it is option (a) of decision 1 and stays open to the owner.

### The units are for self-hosted hubs (owner's decision 2, recommended)

Nothing here replaces a timer an operator already runs on its own host. A self-hosted operator has none of the shared
key, locked bucket, fixed time slots or paths such a setup reserves, and should not be given another operator's.

The formats are the same on purpose (next decision), so a host that runs its own timer could move to these commands
later without re-encrypting anything. That move is not proposed here.

### `pg_dump` runs where PostgreSQL is, with argv fixed per source

Two sources, chosen by `MACHINATOR_HUB_BACKUP_SOURCE`, each a fixed prefix in front of PostgreSQL's own tools:

| Source | Prefix | Runs as |
|---|---|---|
| `compose` | `docker compose -f <compose file> exec -T db` | the role `--database-user` names, over the container's local socket, no password |
| `local` | `runuser -u postgres --` (none for `pg_restore --list`, which reads standard input and no database) | `postgres`, over the host's local socket, no password |

Every argument is a value of its own, through `collect.ExecRunner.RunStream`; nothing is passed to a shell
(CLAUDE.md, "Never pass a caller-supplied string to a shell"). The database and the user are the only
operator-supplied values that become arguments, and each is refused unless it matches
`^[a-z_][a-z0-9_]{0,62}$`: refused, never altered. No command carries a secret (`secrets-off-argv` spec):
both sources authenticate by the local socket.

Docker is reached through `docker compose` run by `collect.ExecRunner`, the way `internal/backup` and
`internal/deploy` reach it. CLAUDE.md's "the Docker socket [is] reached from `internal/collect` and nowhere
else" is under "The agent" and is kept in the same sense those packages keep it: the process is started by
`internal/collect`'s runner and no new code opens the socket.

Rejected: connecting with `MACHINATOR_DATABASE_URL`. It names the role row-level security binds, and its
password would have to reach `pg_dump` through an environment this command would then have to build.
Rejected: `sh -c` inside the container to read `$POSTGRES_USER`; a fixed string is allowed by the rule, but
two validated settings with defaults say the same without a shell. Rejected: finding the container by name
(`machinator-db-1`); the name depends on the directory the compose file sits in.

**Open, checked by task 0.2.** `deploy/compose.yml` gives the hub `POSTGRES_USER`, which the PostgreSQL image
creates as a superuser; no file under `deploy/` sets `MACHINATOR_HUB_ALLOW_BYPASSRLS`, and nothing in
`internal/hub/store` or `internal/cli` creates or switches to another role. Read from the files alone, the
hub under Compose refuses to start. Nothing was run to confirm it, and `deploy/install_test.sh` has no hub
case that would have caught it. The default of `--database-user` (`machinator`)
is right in both cases as long as that role stays the container's superuser; if the install is ever changed
to give the hub an ordinary role, the dump keeps naming the superuser and the setting exists for that. A
dump as a bound role fails loudly (`hub-backup` spec, "A dump taken as a role row-level security binds
fails"), which the real-container test pins.

### A dump is encrypted in the format `openssl enc` reads (owner's decision 3, recommended)

`Salted__`, an eight-byte salt, AES-256-CBC with PKCS#7 padding, key and vector from PBKDF2-HMAC-SHA-256 at
200000 iterations over the first line of the passphrase file. It is written with the standard library alone
(`crypto/aes`, `crypto/cipher`, `crypto/pbkdf2`, `crypto/rand`), so `go.mod` does not change.

Reasons. A restore must not need the thing being restored: with this format `openssl` and `pg_restore` are
enough, and the README says so. It is the format any `openssl` and `pg_restore` drill reads, so an operator's own
drill script reads these dumps too. The passphrase is a file of its own because `MACHINATOR_SECRETS_KEY` is about
to move and rotate (`security-hardening`), and a dump encrypted under a key that has since rotated is lost.

CBC carries no authentication. The dump's integrity is checked three ways instead: the SHA-256 the upload is
signed over, `pg_restore --list` on the decrypted spool before the upload, and the drill. A flipped byte in
the bucket is caught by the drill and by any restore, as garbage `pg_restore` refuses, not silently.

Rejected: AES-GCM in chunks with a header of machinator's own; authenticated, and unreadable without this
binary. Rejected: deriving the key from `MACHINATOR_SECRETS_KEY`; one secret fewer to keep, and every dump
dies with a rotation. Rejected: no encryption, as managed databases' dumps have none; this dump holds every
organization's users, token hashes and sealed secrets.

The key file is refused when group or others can read or write it, the way `ssh` refuses a key file, and is
never printed: errors name the path.

### Encrypt while streaming, spool, check, then upload; keep nothing on the host

```
pg_dump ──▶ encrypt ──▶ <dir>/hub-<stamp>-<version>.dump.enc.part   (0600; size and SHA-256 taken here)
<part> ──▶ decrypt ──▶ pg_restore --list                             (must exit 0)
<part> ──▶ Client.Put                                                (then the named files, then the prune)
```

`pg_dump`'s own exit code is read by the process that started it, which is why the command runs the dump
itself instead of reading one from a pipe: a pipe's reader sees a truncated dump as an ordinary end of file.
The `.part` file is removed on every path out, success included.

No local copy is kept: a local copy would double the disk a small VPS needs and would need a second retention
rule. An operator
who wants one runs `machinator hub restore > file` from a second timer.

### Named files travel with each dump (owner's decision 4, recommended)

`MACHINATOR_HUB_BACKUP_FILES` is a list, not one path, so it holds the secrets file today
(`/opt/machinator/.env` or `/etc/machinator/hub.env`) and whatever file `security-hardening` moves the key
into (`MACHINATOR_SECRETS_KEY_FILE` in that change's proposal). On a self-hosted hub that keeps its key in
such a file, this change's command runs as root and can read it, where the hub cannot, so the operator lists
it. Decision 4
here is the self-hosted counterpart of `security-hardening`'s decision 9; neither plan decides either. Each file is
encrypted like the dump, decrypted and compared, and stored under the dump's own stamp.

The pairing is close, not atomic: the files are read before the dump starts and the dump's snapshot is taken
a moment later. That is enough for what changes in each. `security-hardening` keeps the data keys that seal
values in the database, in `secrets_keys`, wrapped under the key file's key; a hub-run rotation is a database
write and is inside the dump's snapshot whole or not at all. Only the key file itself is outside, and it
changes when the owner replaces it by hand. An operator who replaces the key file runs a backup afterwards;
the README says so. In direct mode (the variable in the env file) the same holds for `secrets rotate
--new-key`.

Order: every file is read, encrypted, decrypted and compared before `pg_dump` starts, so a missing file
uploads nothing; the dump is PUT first and the files after it; a file's PUT that fails fails the run and
leaves a dump without its files, which the drill refuses by name.

The key shape is `...-<version>.file-<base name>.enc`. A `.` separator would put `..` in the key for `.env`,
and `objectURL` refuses a key containing `..`.

Rejected: uploading the files first. A run whose dump then fails would leave files of a stamp with no dump.

### Objects are found and pruned by listing one prefix

`internal/backup.Client` gains `List(ctx, target, prefix)`, ListObjectsV2 with its continuation token, decoded with
`encoding/xml`. `sign` takes `req.URL.RawQuery` as the canonical query string as it stands, so `List` builds it
already canonical: parameters sorted by name, values escaped for a query, where `/` is `%2F`. `escapePath` leaves
`/` raw and is not used for it: with it the default prefix `machinator-hub/` would sign a string no real object
store computes, and every listing would be a 403 that an `httptest` store which does not check signatures never
shows. The test's store therefore checks the signature as a real store does: it rebuilds the canonical query from
the parsed parameters, sorted and escaped by its own copy of the rule, and never from the raw query it was sent,
which would accept any order and any escaping the client happened to use.

Nothing is recorded in the hub's database: the listing is the record. A table of hub backups would be
restored along with the database it describes and be wrong from that moment, and it would be this change's
only reason for a migration.

Prune deletes only keys of this capability's own shape whose stamp is past the keep window, never the
objects the run just wrote, and refuses a window under `24h`, so a wrong clock or a typo cannot empty the
prefix. A failed listing fails the run; a failed delete is reported and does not, which is also what makes a
write-only credential or a locked bucket usable: the dumps arrive and the bucket's own lifecycle rule expires
them.

Rejected: no prune, the bucket's lifecycle rule alone. Many self-hosted object stores have none, and a
bucket that grows unnoticed is a known failure of such setups.

### `restore` writes to standard output; the destructive step stays the operator's

`machinator hub restore` fetches, decrypts and writes, after checking that the stream opens with `PGDMP`, so
a wrong passphrase gives an error and an empty pipe instead of garbage. It runs no `pg_restore`, drops nothing and never
learns the hub's database URL. The README gives the commands for each source, and the operator types the one
that overwrites a database.

Reasons. The command is two pipes away from destroying a production database; keeping it unable to do so
costs one line of documentation. It also keeps the restore usable where machinator is not installed yet: a
new host needs the binary, the passphrase and the settings, not a running hub.

The version in the key serves a rule of thumb, "a backup from before the previous release is
restored by starting the previous release on it first". It is the version of the binary that took the dump.
Under the systemd install that is the hub's own. Under Compose the binary on the host is replaced only when
the installer is re-run, while `docker compose pull` moves the image, so the key's version can be older than
the hub that wrote the schema; there the truth is `MACHINATOR_VERSION` in the `.env` uploaded with the dump,
one more reason for decision 4. The README names both.

Rejected: `hub restore --into-place`, which stops the hub, drops and restores. It would have to touch
systemd or Compose, which `hub update` deliberately does not.

### The drill is a command, and it is the tested restore

`machinator hub restore-drill` does this: newest dump, refused when older than 48 hours,
restored into `machinator_drill` on the same server with `--no-owner --no-privileges`, the table count read,
the scratch database dropped before and after. It is refused when the hub's database is itself named
`machinator_drill`. The decrypted dump goes from the fetch through the decrypter into `pg_restore`'s standard
input and is never on disk.

Its commands, after the source's prefix (`compose` adds `-U <database user>` to each):
`dropdb --if-exists machinator_drill`, `createdb machinator_drill`,
`pg_restore --no-owner --no-privileges -d machinator_drill`, and
`psql -X -q -At -v ON_ERROR_STOP=1 -d machinator_drill -c <the fixed count query>`.

### Units ship in `deploy/hub-backup/`, and the installer enables nothing (owner's decision 5, recommended)

A directory of its own. Its own
`deploy/hub-backup/test-units` checks `Type=oneshot`, `TimeoutStartSec=`, the `OnFailure=` alert, the
`EnvironmentFile=`, the `ExecStart=`, that each service has its timer, and under `[Timer]` of each timer its
exact `OnCalendar=`, `Persistent=true` and `RandomizedDelaySec=5m`. The alert unit is
`deploy/hub-backup/machinator-alert@.service`.

`install.sh hub --with-backup` embeds the five unit files and `hub-backup.env.example` as six heredocs, and `make
install-check` diffs each against its file, as it does the agent unit and the compose file, so the installer's copy
of none of them drifts. It writes the environment file from that template with the source, the compose file and the
files list of this install put in place of the template's own lines, each setting once: an appended second line
would win under systemd while the operator edits the first. With the flag, `--dir` passes the installer's own
`require_abs_dir` (absolute, and none of the characters the substitution or systemd's env file treats specially) and
may hold no comma, which would split the files list. It generates the passphrase with the installer's own
`gen_hex32`. It enables no timer, because a timer enabled before the bucket is filled in fails every night; it
prints the two commands.

The passphrase is generated by the installer on the operator's host, as `MACHINATOR_SECRETS_KEY` is. That is
not an agent setting a key on a host (`.claude/rules/core.md`, "Secrets"): nobody but the operator runs it.

### A failure shows on the host (owner's decision 6, recommended)

The unit fails, `OnFailure=` writes a critical journal entry, and a machinator agent on that host reports
`unit_failed` through the alerting the hub already has. An agent with no `--units` reports every unit; one with
`--units` set needs `machinator-hub-*` added to its list, never put in place of it. A timer that never fired is the
agent's too: `--timers machinator-hub-backup.timer=26h` reports a listed timer against its maximum age
(`configuration` spec, `MACHINATOR_AGENT_TIMERS`). The README says both, and that `--units` is touched only where it
is already set. Without an agent on the hub's host, the monthly drill's age check is what notices.

Rejected for now: an event and a platform-operator page in the hub. An event is possible: `hub_updated` is
already written into every organization by `watchHubUpdateHealth`. It is rejected for other reasons. The
command opens no store, so the hub would have to learn of a run from the bucket or from a table; "last
backup" as a page needs that table; every organization's members would be told about a backup only the
platform operator can act on; and the hub cannot report the run that did not happen while it is down.

### No scope and no `action` event

CLAUDE.md: "Never perform an action -- anything that changes a host or the hub's configuration -- without the
`act` scope", and never without an `action` event. These commands have no token and no principal: they are
the operator, as root, on the hub's own host, changing nothing the hub manages and writing nothing to the
store. `hub update` is the same kind. The rule is kept by giving the capability no door a token could
use: no route, no tool, no command kind, which the `cli` delta states as a requirement.

## Data model

None. No migration, no table, no column; `035_stack_revision.sql` stays the newest on this line, and 036 to 039
are the batch's other lines' (`more-databases`, `provisioned-servers-in-projects`, `preview-deployments`,
`security-hardening`, in that order). `model.BackupStorage` is reused as it is to describe the bucket to
`backup.Client`.

## Surface

| Door | What |
|---|---|
| CLI | `machinator hub backup`, `machinator hub restore [--key K] [--file NAME]`, `machinator hub restore-drill` |
| Settings | the sixteen `MACHINATOR_HUB_BACKUP_*` variables of the `configuration` delta |
| Host | four units in `deploy/hub-backup/`, `/etc/machinator/hub-backup.env`, `/etc/machinator/hub-backup.key` |
| API, MCP, dashboard | nothing; the tool count does not move |

Package layout: `internal/hubbackup` holds the configuration type and its validation, the cipher, the three
operations and the argv per source; it takes a `backup.Runner`, a `*backup.Client`, a clock, the version
string and its streams as parameters. `internal/cli/hubbackup.go` parses flags and the environment, opens the
key file, builds the pieces and calls it. `internal/backup` gains `List` and nothing else; its package comment
says it is the agent's side of a managed database's backups, which is why the hub's own does not go there.

## Failure modes

- **`pg_dump` fails or is cut short.** Non-zero exit, nothing uploaded, the `.part` file removed.
- **The dump role is bound by row-level security.** `pg_dump` refuses; same outcome. Never a partial dump.
- **The passphrase file is missing, empty or too open.** Refused by name before any program runs.
- **The passphrase is lost.** Every dump is unreadable. The installer and the README say to copy it off the
  host; nothing here can help afterwards.
- **The spool directory's disk is full.** The write fails, the run fails, the `.part` file is removed.
- **The object store refuses the PUT.** The run fails with the store's own XML. A bucket with object lock
  refuses because `Client.Put` sends no `Content-MD5`; that is not fixed here and the README says a locked
  bucket is not supported yet.
- **The listing fails after the upload.** The run fails; the dump is in the bucket; the next run prunes.
- **A delete fails.** Reported as `could not prune`, run succeeds.
- **The host's clock is wrong.** Stamps are wrong by as much. The keep floor of `24h` and "never what this
  run wrote" bound the damage to objects more than a day older than the wrong clock says.
- **Two runs at once** (the timer and a person). Stamps are to the second and the `.part` name carries the
  stamp; two runs in one second collide on the name and the second fails on an exclusive create.
- **The drill is interrupted.** `machinator_drill` may be left; the next drill drops it first.
- **A file's PUT fails after the dump's.** The run fails and alerts; that stamp's dump has no files; the
  drill refuses it; the next run writes a whole set.
- **`--file` under a wrong passphrase.** A file has no first bytes to check. The padding check refuses it
  255 times in 256; the dump of the same stamp under the same passphrase is refused every time.
- **The binary on the host is older than the hub's image** (Compose). The key's version is the binary's;
  the `.env` beside the dump carries the image's.
- **The host is lost and the secrets file was not in `MACHINATOR_HUB_BACKUP_FILES`.** The database restores
  and every sealed value in it is unreadable (`variables` spec). This is why the installer fills the list in.
- **A restore onto a newer release.** The hub migrates forward when it starts. Across more than one release
  the key's version says which release to start first.
- **A restore in the `local` source.** The dump names the role that owns the tables; it has to exist on the
  new server before `pg_restore`, and the README says so.
- **The host is compromised as root.** The attacker has the bucket credential and can delete dumps. The
  README recommends a credential that cannot delete, with the bucket's lifecycle rule doing the expiry.
- **`compose.yml` is edited so the service is not `db`.** The dump fails naming what Compose said.

## Rollback

Disable the two timers before installing an older release: its binary has no `hub backup`, so the units
would fail every night and alert. Nothing else rolls back: there is no schema, the hub's process is
unchanged, and the objects in the bucket stay readable with `openssl`. Removing the feature from a host is
`systemctl disable --now` on the two timers and deleting the four units, the environment file and the key
file, the last one only once no dump encrypted with it is wanted.

## Migration

None for the database. For an existing self-hosted hub, upgrading changes nothing until the operator re-runs
`install.sh hub --with-backup` or copies the units by hand, fills the environment file in and enables the
timers.

## Testing

- `internal/hubbackup`, table-driven, with a recording `backup.Runner` and an `httptest` object store: the
  argv per source, every refusal of the configuration, the cipher against a fixture written by real
  `openssl` (`testdata/`), the key shape with an injected clock, a failed dump, a failed check, a failed PUT,
  the files' compare, the prune's selection, `restore` by key and newest, the drill's order and its cleanup
  on each failure, and that no credential or passphrase is in any output or recorded argument.
- `internal/hubbackup`, against real containers through `collect.ExecRunner`, in the manner of
  `internal/backup/docker_test.go`: a `postgres:18` container with two organizations' rows under forced
  row-level security; backup, `openssl enc -d` inside the container against the uploaded bytes, restore into
  an empty database with both organizations' rows present, the drill leaving no scratch database, and the
  dump as a bound role failing.
- `internal/backup`: `List` with pagination, an empty listing as a non-nil empty slice, the pinned signature.
- `internal/cli` through `Run`: the three commands' flags and environment, flag over variable, the usage
  text, the unknown credential flag, exit codes, standard output against standard error for `restore`.
- `deploy/hub-backup/test-units` in `make ops`, shown failing on a unit without its timeout; `make
  install-check` for the embedded units; a shell test of the installer's backup function in the manner of
  `deploy/install_binary_test.sh`.
- No browser drive: no screen changes. No end-to-end suite change: no route, no tool.

## Batch

`batch/platform` is cut from master at f98798d. This line, `feat/hub-backup`, adds no migration, no tool and
no route, waits on no other line and may merge in any position. `tasks.md`, "Line and order", lists what it
shares with the other four.
