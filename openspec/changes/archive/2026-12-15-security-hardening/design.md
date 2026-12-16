## Context

The proposal was drafted on 2026-09-13 as two sentences. This file records what was checked against master at
f98798d, the decisions the tasks lean on, how a rotation survives a crash, what the release before this change
does at each stage, and how to go back.

What the code has today, and what each decision starts from:

- The key is `--secrets-key` / `MACHINATOR_SECRETS_KEY`, base64 of 32 bytes, read in `internal/cli/hub.go` and by
  `secretsKeyFlag` in `internal/cli/variables.go`, which 22 call sites in `internal/cli` share. It is installed
  once with `Store.UseSecretsKey` and held as `Store.secretsKey` (`internal/hub/store/store.go`).
- Sealing is AES-256-GCM under a key HKDF derives per organization (`secrets.go`, salt
  `machinator/variables/v1`) or per user (`twofactor.go`, salt `machinator/two-factor/v1`). A ciphertext is a
  nonce and the sealed bytes; it carries no key identifier.
- Ten `BYTEA` columns are sealed, and they are every `BYTEA` column in the schema. `Store.RotateSecretsKey`
  (`rotate.go`) re-encrypts six: `variables`, `cloud_credentials`, `git_sources`, `registries`,
  `tunnel_credentials` and `users.totp_secret_ciphertext`. It does not touch `databases.credentials_ciphertext`,
  `storage_targets.secret_ciphertext`, `engine_targets.url_ciphertext` or `applications.hook_secret`, and
  `useSecretsKey`'s start-up refusal counts the same five organization tables. A rotation today strands those
  four kinds for good.
- `RotateSecretsKey` swaps `Store.secretsKey` only when it returns, and only in the process that ran it. A hub
  running meanwhile fails every read of a row already re-encrypted until it is restarted with the new key, and
  a value it writes to a table the run has passed is sealed under the old key and lost at that restart.
- Each rotation that re-seals a TOTP secret deletes every recovery code, because the hash is keyed from the same
  master (`recoveryCodeHash`).
- On a systemd install the key is a line of `/etc/machinator/hub.env`; the unit's environment is in
  `systemctl show` and in `/proc/<pid>/environ`.
- The hub applies its migrations at start. A rollback to the previous binary is safe only when the failed one
  applied no migration; this release applies one, so putting the previous binary back is a person's step.
- `rotateSealed` reads an organization's rows without a lock and updates them by id. A value a running hub
  writes between the two is overwritten with the re-sealed older one. The TOTP transaction locks its rows for
  exactly this reason.
- `hub_settings` is one row of what the hub is; it has no room for keys. `Service.Run` runs every tick but the
  cloud poll inline, "because none of them can block on anything but the database".

## What the check against the code changed

| Was | Is | Why |
|---|---|---|
| "the key stored somewhere better than an environment variable" | a file named by `MACHINATOR_SECRETS_KEY_FILE`; on a systemd install a root-only file behind `LoadCredential=` | the hub needs one mechanism that systemd, a container secret and a root shell can all feed |
| "the hub SHALL NOT read the key from an environment variable" | the variable keeps working in direct mode, with a warning; a wrapped hub never reads it | refusing it outright stops Compose installs and 22 command call sites at the upgrade, and leaves the previous binary nothing to start with (decision 2) |
| "the hub performs the rotation itself" | the hub rotates a data key it generated and keeps wrapped in the database | the hub cannot write a root-only file and no agent may place a key, so the key the owner places cannot be the one the hub rotates |
| one capability, `security`, and "Modified: none" | `security` added; `variables`, `store` and `cli` changed | nine specs name `MACHINATOR_SECRETS_KEY` verbatim (`variables`, `store`, `cli`, `configuration`, `organizations`, `git-sources`, `tunnels`, `deploys`, `cloud-provisioning`); a new capability beside them would contradict them |
| nothing about what `secrets rotate` covers | all ten columns, and a schema test | the defect above |
| nothing about recovery codes | they survive a hub-run rotation | a schedule would otherwise empty them every period |

## Decisions

### The owner's key wraps; the hub's keys seal

The key file's key is a key-encryption key. The keys values are sealed under, the data keys, are 32 random bytes
the hub makes, stored in `secrets_keys` wrapped under the key file's key. Rotating a data key is then a database
write the hub can do alone; replacing the key file re-wraps a handful of rows in one transaction.

This leans on `.claude/rules/core.md`, "No agent sets a key, secret or password on a host", and on the unit's
own statement that "the hub keeps no files": a rotation that needs a new value on the host needs the owner
every time.

What it buys, stated plainly. The key file is the root of trust: someone who holds it and a database dump opens
everything, exactly as someone who holds `MACHINATOR_SECRETS_KEY` does today. Rotating the data key does not
help after the key file leaks; replacing the key file does. What rotating the data key gives is a bounded life
for the key that actually touches data, a rotation that is exercised on a schedule instead of never, and the
retirement of the value that has sat in `hub.env`.

Rejected: two key files and no table. The owner places a second key, the hub re-encrypts online from one to the
other, the owner promotes. It needs no migration and fixes the running-hub window, but every rotation still
starts with the owner on the host, so it is not a rotation the hub runs. It is the fallback if decision 1 is no.
Rejected: a KMS or a vault. The provider has none, a client is a dependency or a hand-written signing scheme
(`go.mod` is closed, CLAUDE.md), start-up would depend on a network call, and the credential for it would sit on
the same host as the key does now. Rejected: storing the wrapped keys in `hub_settings`. It is one row with a
boolean key; a key ring is several rows with states and two unique indexes.

### One file setting, fed by `LoadCredential=` on a systemd install

The hub learns one thing: `--secrets-key-file`. On a systemd install a drop-in hands the unit
`/etc/machinator/secrets.key` (`root:root`, 0600) as a credential and points the setting at `%d/secrets-key`. The
hub does not read `CREDENTIALS_DIRECTORY` or know what systemd is; a container secret or a root shell feeds the
same flag.

What this removes: the key from `hub.env`; from the unit's
environment in `systemctl show`; and from the environment the hub's process carries. What it does not remove:
root reads the file, and so does code running as the hub inside its unit.

The drop-in, not `deploy/machinator-hub.service`, carries the two lines: a hub with no sealed value needs no
key, and a credential whose file is missing would stop such a unit starting. The unit file gains a comment that
points at the drop-in.

Rejected: `LoadCredentialEncrypted=`. The key that decrypts it is a file on the same disk, so it guards a
copied `/etc` and nothing else; the hub would not change if the owner later wants it, only the drop-in.
Rejected: the hub checking the file's mode and refusing. A credential and a Compose secret arrive with modes the
hub does not choose; it warns.

### Direct mode is generation zero, and moving to wrapped mode rewrites no row

The mode is whether `secrets_keys` has a row. With none, the hub is what it is today, key from the environment
or from a file. A hub started with a key file writes the first rows once (`security` delta, the table of four
cases): where a key was already in use, that key becomes data generation 1, and the recovery key is the HMAC
key that key already derives for recovery codes. No ciphertext changes, so the step is one small transaction, there is
nothing to resume, and the release before this change
still opens every row with the same environment variable.

The same 32 bytes may be the key file's key and data generation 1 (an operator who moves the value they already
had). HKDF with the wrap's own salt, `machinator/key-wrap/v1`, keeps the two uses apart, which is what the salts
of `secrets.go` and `twofactor.go` already do for each other.

Rejected: a separate `secrets adopt` command. It is one more owner step on the host and one more way to be half
moved. Rejected: generating a fresh data key at the move and re-encrypting at once. It makes the move the point
of no return for the previous release, on the same restart as the deploy.

### The store holds two data keys: seal with the active one, open with either

`Store.secretsKey` becomes a key ring: the `active` data key, the `previous` one if a rotation is under way, and
the recovery key. `sealValue`, `openValue` and their per-user twins keep their derivations and take the ring.
An open tries `active`, then `previous`; one failed GCM open costs microseconds. `UseSecretsKey` stays and
builds a ring of one key, so direct mode and the thirty-odd tests that call it do not change.

This is what removes today's window: during a rotation a running hub reads rows on both sides of it.

Rejected: a key identifier in front of the ciphertext. It would make the choice exact, and it changes the
format every earlier release reads. Trial decryption over at most two keys is what `rotateSealed` already does
to decide whether a row has moved.

### A rotation is three durable steps under one lock

`Store.AdvanceRotation` is the whole of it, run by the hub's hourly tick and by `machinator secrets rotate`:

1. `pg_try_advisory_lock` on a constant of its own, on one connection held for the run, as `store.go` does for
   migrations. Whoever does not get it does nothing.
2. Start: one transaction inserts the next generation as `active`, with `started_by`, and sets the old one to
   `previous`. The new key is committed, wrapped, before any row is sealed under it. It is wrapped under the
   next key file's key when one is configured, so promoting it can never leave a data key only the old file opens.
3. Re-encrypt: `rotateSealed` over the inventory, per organization per table, then users; set `resealed_at`.
   Each update matches the row only while it still holds the ciphertext that was read, so a value the hub
   wrote meanwhile is kept and counted as skipped. Rejected: `FOR NO KEY UPDATE` on every organization's rows,
   as the TOTP transaction does. It holds every writer of that table for the length of the transaction; the
   users' table keeps it because an enrolment there is two statements that must not interleave.
4. Record: with `resealed_at` set and `recorded_at` NULL, write the `action` event in every organization, the
   actor read from `started_by`, then set `recorded_at`.
5. Retire, once `recorded_at` is set and 24 hours after `resealed_at`: sweep once more; if nothing moved, set
   `previous` to `retired` and its
   `wrapped` to NULL in one transaction; if something moved, set `resealed_at` to now and wait again.

Every step reads where it is from `secrets_keys`, so a crash between any two statements resumes at the right
one (next section). Rejected: one transaction for the whole hub, which the `variables` spec already rules out:
a long write lock over every organization's rows. Rejected: retiring as soon as the pass ends. A process that
loaded its ring before step 2 seals under the old key until it loads again; the hub reloads every minute and
on any failed open, and a command lives seconds, so 24 hours and a clean sweep leave no room for a stranded
row.

The lock is tried, not waited for, by the procedure: a tick that loses it has nothing to do. The two steps a
hub takes at start, the move to wrapped mode and the re-wrap for a next key file, wait for it instead, for at most 30
seconds, logging that they wait. `runHub`'s context has no deadline of its
own, and the deploy waits 60 seconds for `/version`, so a longer silent wait would look like a hung release;
past the 30 seconds the hub refuses by name and the unit's restart tries again. Skipping either because a pass
happened to hold the lock would start a hub in the
wrong mode, or leave the re-wrap undone when the owner promotes.

The hub runs the procedure on its own goroutine, one at a time, started from a ticker in `Service.Run`, like
the cloud poll: re-encrypting a large hub must not hold the offline check and the deploy dispatch.

### The schedule is off by default, and a rotation is refused while the old variable is set

`--secrets-rotate-every` unset means the hub finishes rotations and starts none (decision 5). With the variable
`MACHINATOR_SECRETS_KEY` still in the hub's environment the hub refuses the schedule at start: the first
rotation is where the previous release stops being able to read, and that variable being gone is what makes the
previous release refuse to start instead of running blind (below). The command can only see its own
environment and refuses on that. For a rotation the command starts, what keeps the variable out of the hub's
env file is the order of the operator's steps: the variable is taken out of the env file before the first `secrets
rotate`.
Rejected: the hub recording in the database whether it started with the variable, for the command to read. It
is a column and a write at every start to guard one ordering the operator already controls.

### Recovery codes get a key of their own

`secrets_keys` has a `purpose`: `data` or `recovery`. The recovery key is written when the hub moves (the key in
use's own derivation for recovery codes, stored as the HMAC key itself, so every existing code still matches)
and no data rotation touches it. Rejected: storing the old master as the recovery key and deriving from it at
each check. The same 32 bytes would then outlive the retirement of data generation 1 in another row, and the
key file with the database would still open a dump from before the rotation. Rejected: checking a code under each
data key in the ring; after the previous key retires the code is dead anyway. Rejected: keeping the deletion;
on a schedule nobody would have recovery codes for long. Rotating the recovery key itself is not built: it
cannot be done without deleting the codes, nothing needs it, and replacing the key file re-wraps it.

### Replacing the key file is a re-wrap

With `--secrets-key-next-file` set, the hub at start re-wraps every row that is not retired under the next key
in one transaction, from then on unwraps with either and wraps anything new under the next. The owner promotes
the file. One transaction over a few rows cannot be half done. Only the hub takes a next file. A management
command is given the first file until the hub has been restarted with the next file, and the next file from
that restart until the next file is moved over the first: placing it restarts nothing, so before the restart nothing is
re-wrapped. Given the
wrong one of the two it is refused, which is safe. Rejected: the flag on every command. A command re-wraps nothing, so
a second file
would only be a second thing to try, on 22 call sites, for a window the operator opens and closes.

### The rotation inventory is a table in the code, and the schema test owns its completeness

`rotate.go` gains one list of the ten columns with how each is keyed and whether it may be NULL; the rotation,
the start-up count and the status command read it. A test walks `information_schema.columns` and fails on a
`BYTEA` column that is neither in the list nor `secrets_keys.wrapped`. A line that adds a sealed column fails
there, not in production. Of the batch's other lines none adds one: `more-databases` widens a check,
`provisioned-servers-in-projects` adds two nullable `TEXT` foreign keys and `preview-deployments` adds two tables
of names, numbers and times, so the inventory stays at ten columns when this line merges last.

### The audit trail is one `action` event per organization, actor `schedule` or `cli`

CLAUDE.md: no action "without writing an `action` event that names the actor". A rotation crosses organizations
and events belong to one, so each organization gets its own. `schedule` is the actor `model.Backup` already uses
for the hub acting on its own clock. The hub writes them through `Service.Emit`; the command through
`OrgStore.AddEvent`, as `internal/cli` does elsewhere. Who started a rotation and who finishes it need not be
the same process, so the actor is `started_by` on the key's row, and `recorded_at` is the mark that the events
exist: a crash after the last row, or an event that fails, leaves it NULL and the next tick writes them. The
key is not retired without them. Events are per organization and the mark is one row, so they are not one
transaction; a retry may repeat an event and never drops one. Rejected: one transaction over every
organization's events under `app.across`. Events go through `Emit` so subscribers and alerting see them, and
that path is per organization. No route and no tool: a rotation is the platform
operator's, hub-wide, and the door for that is the management command with the database in hand, as it is for
`secrets rotate` today. The parity test and the tool count are untouched.

## A crash at each point

| The hub stops | The database holds | Reads | At the next start |
|---|---|---|---|
| before step 2 commits | one `active` key | as before | nothing happened; the tick starts it again when due |
| after step 2, before any row | new `active`, old `previous`, `resealed_at` NULL | every row opens under `previous` | step 3 runs from the first organization |
| inside one organization's table | that transaction rolled back | rows before it under `active`, the rest under `previous` | step 3 skips what opens under `active` and continues |
| after the last row, before `resealed_at` | every row under `active`, `resealed_at` NULL | all open | step 3 runs again, skips every row, sets `resealed_at` |
| after `resealed_at`, before or among the events | `resealed_at` set, `recorded_at` NULL | all open | step 4 writes every organization's event, one perhaps a second time, and sets `recorded_at` |
| during the drain | `resealed_at` and `recorded_at` set, `previous` present | all open | step 5 waits out the 24 hours |
| inside the retire transaction | rolled back: `previous` still present | all open | step 5 sweeps and retires again |
| while re-wrapping for a next key file | rolled back: every row under the first file | all open | the re-wrap runs again |
| while writing the first rows | rolled back: the table is empty | direct mode | the move runs again |

A row that opens under neither key stops step 3 with `store.ErrDecrypt`. `last_error` names the table and the
organization or user id, the hub logs it at `error` every hour, and `previous` is never retired, so nothing
else is lost. The operator sets that value again or removes the row and the next tick goes on.

## What the release before this change does

The previous release knows nothing of `secrets_keys` and reads `MACHINATOR_SECRETS_KEY` as the master key.

| The hub's state | The previous release, started against it |
|---|---|
| direct mode, or moved with no rotation yet, and the variable still set | opens and seals everything, as before: generation 1 is the variable's key |
| moved, the variable removed, no rotation yet | refuses to start when the database holds any of the five kinds that release counts (variables, cloud credentials, git sources, registries, tunnel credentials); holding only the other four it starts and answers 500 for them. `revert` puts the variable back and it runs |
| a rotation has started | refuses to start if the variable is gone: the hub ensures that for a rotation its schedule starts, and the order of the owner's steps for one the command starts. Given the old value it opens only rows not yet moved, and what it seals is under a key that is about to be retired |
| the previous key is retired | cannot open any sealed row with any value. Going back means restoring a dump from before the rotation, with the key that opened it |
| moved with a fresh random data key (a hub that never had a key) | cannot open anything; there is no value to give it |

So the previous-release gate of `make check` (the previous release served on the candidate's schema) holds: the
new table is additive and the previous release's sealed rows are untouched until a rotation is asked for. The
first rotation is the point of no return, which is why it is not on by default.

## Failure modes

- **A hub where the defective `secrets rotate` already ran** holds rows under two keys. The move opens a value
  of every column before it writes anything and refuses by table; the operator re-enters those values under
  the current key (the old one is gone) and starts again.
- **The key file is not in the host's backup.** An env file is backed up; the key has left it (decision 9).
  Until the host's backup takes the key file, the owner's copy off the host is the only other.
- **The key file is lost.** Nothing opens, as with the variable today. The owner keeps a copy off the host
  and keeps the old one after a replacement for as long as a dump wrapped under it is retained.
- **A dump is restored.** It carries `secrets_keys`, so it needs the key file of its day and nothing else; a
  dump from before the move needs the old variable's value. For a self-hosted hub `hub-backup`'s restore steps must
  say so (decision 9).
- **A wrong next key file is placed.** Placing a next file never replaces one and nothing discards one. Before the hub
  has
  been restarted with it nothing is wrapped under it, so the owner removes `secrets.key.next` and the next
  pair from the drop-in by hand, runs `systemctl daemon-reload`, and starts again with a next file. After that
  restart the data keys are wrapped under it and it cannot be discarded: the only way forward is moving it over
  the first file, then a further replacement. A next file whose key was never copied off the host is, after that
  restart, the
  one copy of the key that opens the hub.
- **The owner promotes a next key file before the hub re-wrapped.** The hub refuses to start with `the key file
  does not open this hub's data keys`; the owner kept the replaced file, and moving it back restores it.
- **A rotation that fails every hour.** It is logged at `error` and shown by `secrets status`; no alert is
  raised. An alert on a stuck rotation is not built here and is named in the report as a risk.
- **A release from before this change runs a management command after a rotation**, with the old value. The row
  it writes opens under no key; the hub answers 500 for that one value, and the next rotation stops on it by
  name. Removing the variable from every shell and file is the owner's step.
- **Two hubs on one database.** The advisory lock gives one of them the rotation; the other reloads its ring on
  the minute tick or at its first failed open.
- **The clock moves.** `created_at` and `resealed_at` are compared with the injected clock; a clock set back
  delays a rotation or a retirement and loses nothing.

## Migration

One file, `039_secrets_keys.sql` (last in the batch's fixed order, so the schema test of the inventory sees every
`BYTEA` column the other lines add), guarded with `IF NOT EXISTS`, creating `secrets_keys`
and its two unique partial indexes and nothing else. It rewrites no row and adds no column to an existing table,
so the previous release runs on the migrated schema. `secrets_keys` joins `aboveTenancy` in `schema_test.go`.
It needs the owner's explicit yes (decision 1). No data migration: a hub moves when it is started with a key
file, not when the schema changes.

## Rollback

- **Before any hub is started with a key file:** the change is inert. The previous binary runs; the empty table
  stays.
- **After the move, before a rotation:** the `MACHINATOR_SECRETS_KEY` line goes back into the env file and the
  drop-in is removed, then the previous binary. Its rows in `secrets_keys` stay and are ignored. Forward again is
  the drop-in back, then this release, then the line out of the env file; the hub picks its rows up.
- **After a rotation:** forward only. A defect is fixed in a new release; the alternative is restoring the dump
  taken before the rotation, which loses what was written since.
- **A rotation gone wrong midway** is not rolled back: `previous` stays readable for as long as it takes, and
  the pass is retried.

## Texts that stay

`this hub has no MACHINATOR_SECRETS_KEY; a second factor cannot be enrolled` and the two start-up refusals of
`--require-two-factor` (`configuration` spec) keep their words. They fire when the hub has no key from either
source, the variable's name is the one an operator searches for, and the `organizations` and `configuration`
specs quote them verbatim.

## Not in this change

A Compose secret in `deploy/compose.yml` and `deploy/install.sh` (decision 8); an alert on a stuck rotation;
rotating the recovery key; a dashboard page for the key's state; a key identifier in the ciphertext.
