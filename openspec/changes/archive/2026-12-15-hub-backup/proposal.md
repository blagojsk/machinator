## Status

Answered 2026-12-15 by the owner in chat, "Approve all", to the batch's list of recommendations: decisions 1 to 6
take their recommendation, (b), kept, (a), yes, yes and (a). This change takes no migration, so nothing more holds
the build.

Planned 2026-12-14 as a line of batch 4 (`batch/platform`): `design.md` and `tasks.md` are written, the deltas
are rewritten to match them, and nothing is built. The plan is the shrunk shape of decision 1 below; the
proposal of 2026-09-13 asked for a ticker inside the hub, and the check against the code found three reasons
that shape cannot be built as written (`design.md`, "What the check against the code changed").

It waits on the owner for the six decisions under `## Decisions for the owner`. Until decision 1 is answered
nothing is built (`tasks.md` 0.1). Decisions 3 to 6 each gate the tasks that name them.

No migration, no change to `go.mod`, no route, no tool, no command kind, no host step.

## Why

**What nothing covers.** A hub somebody else installs (`deploy/install.sh hub`, or the systemd unit by hand)
has no backup at all. Its PostgreSQL volume holds every organization, host, token hash, variable and
deployment, and its secrets file holds `MACHINATOR_SECRETS_KEY`, of which "there is no other copy"
(`deploy/hub.env.example`). Losing the host loses the hub. The README says nothing about backing it up.

**What this change adds.** A backup of the hub's database, for any hub, without a shared key, bucket or
paths: three commands of the binary that is already on the hub's host, and the units that run two of them on a
timer.

- `machinator hub backup` has PostgreSQL's own `pg_dump` dump the hub's database, encrypts the dump, checks
  that it decrypts and lists, uploads it with `internal/backup`'s object store client and prunes old ones.
- `machinator hub restore` writes a decrypted dump to standard output, for `pg_restore`.
- `machinator hub restore-drill` restores the newest dump into a scratch database and drops it.

**What it does not add**, against the proposal of 2026-09-13: no ticker inside the hub, no use of the storage
targets, no page, no route, no tool. `design.md` gives the reasons; in short, the hub's image carries no
`pg_dump`, the hub's own database role is bound by row-level security and cannot dump every organization, a
storage target belongs to one organization while the dump holds all of them, and a process cannot report that
it did not run.

## What Changes

- Adds the management commands `machinator hub backup`, `machinator hub restore` and
  `machinator hub restore-drill`, run as root on the hub's host. None opens the store and none reads
  `MACHINATOR_DATABASE_URL`.
- Adds the package `internal/hubbackup` and a `List` method on `internal/backup.Client`.
- Adds sixteen `MACHINATOR_HUB_BACKUP_*` settings, read by those commands alone.
- Adds `deploy/hub-backup/`: two services and two timers, an example environment file, and a test `make ops`
  runs. `deploy/install.sh hub --with-backup` writes them and enables no timer.
- Adds a README section, "Backing up the hub", with the restore written out for both ways a hub is installed.
- Adds no migration, no table, no route, no MCP tool, no command kind and no dependency.

## Capabilities

### New Capabilities

- `hub-backup`: a hub's own database dumped on its host, encrypted, uploaded to S3-compatible storage and
  pruned, with a restore and a restore drill.

### Modified Capabilities

- `cli`: gains the three commands, as one added requirement.
- `configuration`: gains the settings table of the three commands, as one added requirement.

## Decisions for the owner

Each is the owner's call. The recommendation is what `design.md` and `tasks.md` are written for.

1. **Build, shrink or drop.** (a) Drop: close this change, and the README gains
   one paragraph telling a self-hosted operator to back up the database and the secrets file with their own
   tools. (b) Shrink: the three commands and the units, as planned here. (c) Full: a ticker inside the hub, as
   first proposed; it needs `pg_dump` in the hub's image or a dump format of machinator's own, and a way round
   row-level security for the hub's own role. **Recommended: (b).** A self-hosted hub is a product the
   installer offers and it has no backup; (b) closes that with no migration and no dependency. (a) is the
   honest fallback if batch 4 should be lighter. (c) is not recommended.
2. **These units never replace a timer an operator already runs.** The proposal of 2026-09-13 said this change would
   say whether such a timer is retired. **Recommended: kept, unchanged.** Retiring it would be a departure from the
   operator's own backup arrangements.
3. **What encrypts a dump.** (a) A passphrase file of its own, `/etc/machinator/hub-backup.key`, in the
   format `openssl enc -aes-256-cbc -pbkdf2 -iter 200000` reads, so a restore needs no machinator binary.
   (b) A key derived from `MACHINATOR_SECRETS_KEY`. (c) No encryption, as a managed database's dump has none
   today. **Recommended: (a).** (b) ties every old dump to a key `security-hardening` is about to move and
   rotate; (c) puts every organization's rows in a bucket in clear.
4. **Whether the hub's secrets file is uploaded beside each dump.** It holds `MACHINATOR_SECRETS_KEY`; without
   it a restored database's variables, webhook secrets and second factors cannot be opened.
   An env file is normally backed up with its database. **Recommended: yes**, encrypted under
   the same passphrase, decrypted and compared before it is uploaded, listed in
   `MACHINATOR_HUB_BACKUP_FILES`. The cost: the secrets key then exists off the host, as safe as the
   passphrase. **This is the self-hosted counterpart of `security-hardening`'s decision 9**, which asks whether
   the key file it moves the key to is in the host's backup. On a self-hosted hub that keeps
   its key in a file, this change's commands run as root and can read it, so the operator lists it in
   `MACHINATOR_HUB_BACKUP_FILES`. Neither is decided here.
5. **Whether `deploy/install.sh hub` gains `--with-backup`**, which writes the units, an environment file to
   fill in and a generated passphrase file, and enables nothing. **Recommended: yes.** Without it a hub
   installed by the one-line installer has no way to get the units short of cloning the repository. The
   passphrase is never printed; the installer says where it is and that it must be copied off the host.
6. **Where a failed or missed backup shows.** (a) On the host: the unit fails, `OnFailure=` writes a critical
   journal entry, and a machinator agent on that host reports the failed unit and, with `--timers`, the timer
   that did not run, like any other. (b) Also in the
   hub: an event and a page for the platform operator. **Recommended: (a) alone.** (b) needs a place to keep
   the last run, which is a table and a migration, and it is down when its hub is.

Two things found on the way that are not this change's to decide, reported to the orchestrator:
`deploy/compose.yml` connects the hub as `POSTGRES_USER`, which the PostgreSQL image creates as a superuser,
while the hub refuses to start as one (`organizations` spec), and no file sets the override or creates another
role. Read from the files, a hub installed by `deploy/install.sh hub` does not start; nothing was run to
confirm it (`tasks.md` 0.2 does, because it decides which role the Compose dump names). And
`internal/backup.Client.Put` sends no `Content-MD5`, so a bucket with object lock refuses its uploads, for a
managed database's backup as much as for this one.

## Relationship to other changes

- `security-hardening`, in this batch, moves `MACHINATOR_SECRETS_KEY` out of the environment and rotates it.
  Decision 4 backs up whatever files `MACHINATOR_HUB_BACKUP_FILES` names, so on a self-hosted hub a key that
  moves to a file of its own is one more name in that list (`tasks.md`, "Line and order", and 7.1). Decision 4
  here is the self-hosted counterpart of decision 9 there.
- `more-databases`, `provisioned-servers-in-projects`, `preview-deployments` and `security-hardening`, in this
  batch, take `036` to `039` in that order; this change takes no migration and may merge in any position. None
  of them adds a table this change dumps differently: `pg_dump` takes whatever the schema holds.

## Prerequisites

The owner's answers above (Blagoj). The `databases` spec, whose object store client this reuses, is built.

## Impact

`internal/hubbackup` (new), `internal/backup/s3.go` (one method), `internal/cli` (three commands, usage text),
`deploy/hub-backup/` (new), `deploy/install.sh`, the `ops` and `install-check` targets of the `Makefile`,
`README.md`, and the `cli`, `configuration` and `hub-backup` specs. Nothing in `internal/hub`, the store, the
agent, the API or the MCP server. The tool count stays where it is.
