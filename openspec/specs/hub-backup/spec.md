# hub-backup Specification

## Purpose
Hub backup is a hub's own database backed up from its host: PostgreSQL's own `pg_dump` run by a command of the
machinator binary, the dump encrypted, checked, uploaded to S3-compatible storage and pruned, a second command
that hands a dump back for `pg_restore`, and a third that proves the newest dump restores. It is for a hub
somebody installs themselves.

## Requirements

### Requirement: A hub's database is dumped on its host by PostgreSQL's own tools, never by the hub

`machinator hub backup` SHALL dump the hub's database by running `pg_dump -Fc` where the database is, chosen
by `MACHINATOR_HUB_BACKUP_SOURCE`, and SHALL build exactly these commands, every argument a value of its own
and none passed to a shell:

| Source | Dump | Check |
| --- | --- | --- |
| `compose` | `docker compose -f <compose file> exec -T db pg_dump -Fc -U <database user> <database>` | `docker compose -f <compose file> exec -T db pg_restore --list` |
| `local` | `runuser -u postgres -- pg_dump -Fc <database>` | `pg_restore --list` |

The database and the database user SHALL each match `^[a-z_][a-z0-9_]{0,62}$` and SHALL be refused otherwise,
never altered. The compose file SHALL be an absolute path. No command SHALL carry a password, the passphrase or
a storage credential as an argument (`secrets-off-argv` spec).

The command SHALL NOT open the store and SHALL NOT read `MACHINATOR_DATABASE_URL`. The role that URL names is
bound by row-level security (`organizations` spec) and cannot read every organization's rows, so a dump taken
as that role is refused by `pg_dump` itself; the commands above run as a role row-level security does not bind.
The hub's process SHALL run no backup of its own database: it has no ticker, route, tool or page for one.

#### Scenario: A Compose hub is dumped inside its database container

- **WHEN** `machinator hub backup` runs with `MACHINATOR_HUB_BACKUP_SOURCE=compose` and the defaults
- **THEN** it runs `docker compose -f /opt/machinator/compose.yml exec -T db pg_dump -Fc -U machinator machinator`
- **AND** no argument of that command is a password

#### Scenario: A database name that is not a plain identifier is refused

- **WHEN** `MACHINATOR_HUB_BACKUP_DATABASE` is `machinator; DROP DATABASE x`
- **THEN** the command exits non-zero naming `MACHINATOR_HUB_BACKUP_DATABASE`
- **AND** it runs no program

#### Scenario: A dump taken as a role row-level security binds fails

- **WHEN** the dump runs as a role that owns the tables, is not a superuser and has no `BYPASSRLS`
- **THEN** `pg_dump` exits non-zero, the command exits non-zero and nothing is uploaded

#### Scenario: A dump holds every organization's rows

- **WHEN** a database with two organizations' rows in a table under forced row-level security is backed up
  and the dump is restored into an empty database
- **THEN** that table holds both organizations' rows

### Requirement: A dump is encrypted as it is written, in the format openssl reads

The dump SHALL be encrypted as it streams from `pg_dump` and SHALL never be written to disk in clear. The
format SHALL be the one `openssl enc -aes-256-cbc -pbkdf2 -iter 200000 -salt` writes: the eight bytes
`Salted__`, an eight-byte random salt, then AES-256 in CBC mode with PKCS#7 padding, the 32-byte key and the
16-byte initialisation vector being the first 48 bytes of PBKDF2 with HMAC-SHA-256 over the passphrase and the
salt at 200000 iterations. The passphrase SHALL be the first line of the file `MACHINATOR_HUB_BACKUP_KEY_FILE`
names, without its line break, which is what `-pass file:` reads.

A key file that is missing, empty, or readable or writable by its group or by others SHALL fail the run with a
message naming the file and never its content. The passphrase SHALL NOT be `MACHINATOR_SECRETS_KEY` or derived
from it.

#### Scenario: openssl alone decrypts a dump

- **WHEN** an uploaded dump is fetched and piped through
  `openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass file:<key file>`
- **THEN** what comes out is the custom-format dump `pg_dump` wrote, byte for byte

#### Scenario: A key file others can read is refused

- **WHEN** the key file's mode is `0644`
- **THEN** the command exits non-zero with `hub backup: <path> must not be readable by group or others`
- **AND** it runs no program and uploads nothing

### Requirement: A dump is checked before it is uploaded, and a failed run leaves nothing behind

The encrypted dump SHALL be spooled under `MACHINATOR_HUB_BACKUP_DIR` as a `.part` file of mode `0600`, sized
and hashed with SHA-256 as it is written. Before any upload the command SHALL decrypt the spooled file into the
check command of the source's row and SHALL require both `pg_dump` and that check to exit zero. A run that
fails at any step SHALL exit non-zero, SHALL upload nothing it has not already uploaded, and SHALL remove its
`.part` file. A run that succeeds SHALL remove the spooled file too: no copy is kept on the host.

#### Scenario: A truncated dump is not uploaded

- **WHEN** `pg_dump` exits non-zero part of the way through
- **THEN** the command exits non-zero, the object store receives no request, and the spool directory is empty

#### Scenario: A dump that does not list is not uploaded

- **WHEN** `pg_dump` exits zero and writes bytes `pg_restore --list` refuses
- **THEN** the command exits non-zero and the object store receives no PUT

### Requirement: Objects are written under one prefix with a fixed key shape

The dump SHALL be PUT with `internal/backup.Client`, under

`<prefix>hub-<UTC yyyymmddTHHMMSSZ>-<version>.dump.enc`

where the prefix is `MACHINATOR_HUB_BACKUP_PREFIX` and the version is that of the binary taking the dump, the
`v1.9.0` of `machinator version`'s `machinator v1.9.0`, with every byte outside `[A-Za-z0-9._-]` written as
`_`. The stamp is the time the run started. Under Compose the binary on the host may be older than the hub's
image; the release that wrote the schema is then the `MACHINATOR_VERSION` of the `.env` uploaded beside the
dump, and the README says so. The storage is
described by the `MACHINATOR_HUB_BACKUP_S3_*` settings and is no organization's storage target: the dump holds
every organization's rows, and a storage target belongs to one.

On success the command SHALL print one line on standard output,
`hub backup: <key> (<size> bytes) uploaded`, and SHALL print neither a credential nor the passphrase anywhere.

#### Scenario: A backup completes

- **WHEN** a run started at 2026-12-14 03:30:07 UTC by version `v1.9.0` with the default prefix succeeds
- **THEN** the object `machinator-hub/hub-20261214T033007Z-v1.9.0.dump.enc` exists
- **AND** standard output is `hub backup: machinator-hub/hub-20261214T033007Z-v1.9.0.dump.enc (<size> bytes)
  uploaded`

#### Scenario: A failed upload fails the run

- **WHEN** the object store answers 403 to the PUT
- **THEN** the command exits non-zero with what the object store said
- **AND** the secret access key appears in neither stream

### Requirement: Named files are uploaded beside each dump

Each file named in `MACHINATOR_HUB_BACKUP_FILES`, a comma-separated list of absolute paths, SHALL be encrypted
the same way and PUT under `<prefix>hub-<stamp>-<version>.file-<base name>.enc`, with the dump's own stamp and
version. A base name SHALL match `^[A-Za-z0-9._-]+$`, SHALL NOT contain `..` and SHALL NOT end in `.`, either of
which puts `..` in the key, which the object store client refuses, and SHALL be unique in the list; the run is refused
otherwise, before any program runs. A file SHALL be at most 1 MiB. Every file SHALL be read, encrypted to the
spool, decrypted and compared with what was read, byte for byte, before the dump starts, so a file that is
missing, too large or does not compare fails the run with nothing uploaded. The files SHALL be PUT after the
dump. A file's PUT that fails SHALL fail the run; the dump of that stamp is then in the bucket without its
files, which the drill refuses (below).

This is how the hub's secrets file, which holds `MACHINATOR_SECRETS_KEY`, travels with the database it opens.
An empty list uploads the dump alone.

#### Scenario: The secrets file travels with the dump

- **WHEN** `MACHINATOR_HUB_BACKUP_FILES=/opt/machinator/.env` and a run succeeds
- **THEN** the object `<prefix>hub-<stamp>-<version>.file-.env.enc` exists with the dump's stamp
- **AND** decrypting it gives the file's bytes

#### Scenario: A missing file uploads nothing

- **WHEN** a path in the list does not exist
- **THEN** the command exits non-zero naming the path, `pg_dump` is not run and the object store receives no
  request

#### Scenario: Two files with one base name are refused

- **WHEN** the list is `/etc/machinator/hub.env,/opt/machinator/hub.env`
- **THEN** the command exits non-zero naming `MACHINATOR_HUB_BACKUP_FILES` and runs no program

### Requirement: Old objects are pruned by the stamp in their key, inside the prefix alone

After a successful upload the command SHALL list the objects under the prefix and SHALL delete each whose key
matches `^<prefix>hub-[0-9]{8}T[0-9]{6}Z-[A-Za-z0-9._-]+\.enc$` and whose stamp is older than
`MACHINATOR_HUB_BACKUP_KEEP`. It SHALL NOT delete a key that does not match, a key outside the prefix, or an
object the run itself wrote. A listing that fails SHALL fail the run; a delete that fails SHALL be reported on
standard error as `hub backup: could not prune <key>` and SHALL NOT fail the run. `MACHINATOR_HUB_BACKUP_KEEP`
below `24h` SHALL be refused.

#### Scenario: Only this capability's own old objects are deleted

- **WHEN** the prefix holds a dump 40 days old, a dump 2 days old, and an object named `notes.txt` 40 days old,
  and the keep window is `744h`
- **THEN** the 40-day-old dump is deleted
- **AND** the 2-day-old dump and `notes.txt` are not

#### Scenario: A delete the bucket refuses does not fail the run

- **WHEN** the object store answers 403 to a DELETE
- **THEN** standard error carries `hub backup: could not prune <key>` and the command exits zero

### Requirement: A dump is handed back on standard output, and the restore is the operator's own command

`machinator hub restore` SHALL fetch one dump, decrypt it and write it to standard output, and SHALL do nothing
else: it runs no program and touches no database. `--key <object key>` names the dump; without it the newest
by stamp under the prefix is taken, and its key is written to standard error. `--file <base name>` SHALL write
the named file of the same stamp instead of the dump. A key outside the prefix, a key that names no object and
a dump that does not decrypt SHALL each exit non-zero. Before it writes the first byte of a dump the command
SHALL check that the decrypted stream begins with `PGDMP`, the custom format's own first five bytes, so a
wrong passphrase writes nothing to standard output. A file has no such mark: `--file` SHALL write nothing
until the whole object has decrypted and its padding has checked, and SHALL exit non-zero when it has not.

The README SHALL carry the restore for both sources as commands an operator types: stopping the hub, piping
`machinator hub restore` into `pg_restore`, restoring the secrets file on a new host, and starting the hub;
that a dump whose key names a version older than the previous release is restored by starting that older
release on it first; the `openssl` command that decrypts a dump without machinator; and that a database
restored without its secrets file leaves a hub that refuses to start while the database holds variables and
no `MACHINATOR_SECRETS_KEY` is set, as the `variables` spec already has it.

#### Scenario: The newest dump is restored into an empty database

- **WHEN** an operator pipes `machinator hub restore` into `pg_restore -d <empty database>`
- **THEN** the database holds the tables and rows of the newest dump
- **AND** standard error named the key that was taken

#### Scenario: A wrong passphrase writes nothing

- **WHEN** `machinator hub restore` runs with a key file that is not the one the dump was encrypted with
- **THEN** the command exits non-zero and standard output is empty

#### Scenario: A key outside the prefix is refused

- **WHEN** `machinator hub restore --key other/hub-20261214T033007Z-v1.9.0.dump.enc` runs with the default
  prefix
- **THEN** the command exits non-zero and the object store receives no request

### Requirement: A restore drill proves the newest dump restores, and leaves nothing behind

`machinator hub restore-drill` SHALL take the newest dump under the prefix, SHALL fail when its stamp is older
than `MACHINATOR_HUB_BACKUP_MAX_AGE`, SHALL fail when a file named in `MACHINATOR_HUB_BACKUP_FILES` has no
object of that dump's stamp, and SHALL restore it into the scratch database `machinator_drill` on the
same PostgreSQL server with `pg_restore --no-owner --no-privileges`, through the source's own prefix
(`docker compose -f <compose file> exec -T db`, or `runuser -u postgres --`). It SHALL drop `machinator_drill`
before the restore and afterwards whatever happened, SHALL fail when the restored database has no table
outside `pg_catalog` and `information_schema`, and SHALL fail when the drop fails. It SHALL refuse to run when
`MACHINATOR_HUB_BACKUP_DATABASE` is `machinator_drill`, and SHALL never write to the hub's database. The
decrypted dump SHALL NOT be written to disk.

On success it SHALL print `hub restore-drill: <key> restored with <n> tables`.

#### Scenario: The drill restores and cleans up

- **WHEN** the newest dump is 6 hours old and restores
- **THEN** the command prints `hub restore-drill: <key> restored with <n> tables` and exits zero
- **AND** no database named `machinator_drill` exists afterwards

#### Scenario: A stale newest dump fails the drill

- **WHEN** the newest dump is 50 hours old and the maximum age is `48h`
- **THEN** the command exits non-zero saying how old the dump is and that the backup is not running
- **AND** nothing is restored

#### Scenario: A dump without its secrets file fails the drill

- **WHEN** `MACHINATOR_HUB_BACKUP_FILES=/opt/machinator/.env` and the newest dump's stamp has no
  `.file-.env.enc` object
- **THEN** the command exits non-zero naming the missing object and nothing is restored

#### Scenario: A failed restore still drops the scratch database

- **WHEN** the dump does not decrypt
- **THEN** the command exits non-zero and no database named `machinator_drill` exists afterwards

### Requirement: The units that run the backup and the drill time out, alert and are never enabled for the operator

`deploy/hub-backup/` SHALL hold `machinator-hub-backup.service` and `.timer`,
`machinator-hub-restore-drill.service` and `.timer`, and `hub-backup.env.example`. Each service SHALL be
`Type=oneshot`, SHALL read `EnvironmentFile=/etc/machinator/hub-backup.env`, SHALL set `TimeoutStartSec=1h`,
and SHALL name `OnFailure=machinator-alert@%N.service`, `deploy/hub-backup/machinator-alert@.service`. The backup's
`ExecStart` SHALL be `/usr/local/bin/machinator hub backup` and the drill's `/usr/local/bin/machinator hub
restore-drill`. The backup's timer SHALL be `OnCalendar=*-*-* 03:30:00`, the drill's `OnCalendar=*-*-01 05:00:00`, both
in the host's own time zone with `RandomizedDelaySec=5m` and `Persistent=true`.

`deploy/install.sh hub --with-backup` SHALL write those four units and the alert unit to `/etc/systemd/system`,
SHALL write `/etc/machinator/hub-backup.env` (mode `0600`) from the example with
`MACHINATOR_HUB_BACKUP_SOURCE=compose`, `MACHINATOR_HUB_BACKUP_COMPOSE_FILE` naming the install's own `compose.yml`
and `MACHINATOR_HUB_BACKUP_FILES` naming its own `.env`, both under the directory `--dir` gives. Those three values
SHALL be put in place of the example's own lines for those settings, so every setting appears in the file exactly
once. With `--with-backup`, `--dir` SHALL pass the installer's own `require_abs_dir`, the check `--bin-dir` and
`--config-dir` already pass, before anything is installed: a value that is not an absolute path is refused with
`--dir must be an absolute path`, one holding whitespace, a quote, a backslash or `$` with `--dir must not hold
whitespace, a quote, a backslash or $`, and one holding `|` or `&` with `--dir must not hold | or &`. The checks
apply in the order `require_abs_dir` makes them, the unsafe characters first, then the absolute path, then `|` and
`&`, and the comma after all three, so a relative value that also holds a space, such as `a b`, is refused with
`--dir must not hold whitespace, a quote, a backslash or $` and not with the absolute-path message. A value holding
a comma SHALL be refused with `--dir must not hold a comma`, because `MACHINATOR_HUB_BACKUP_FILES` is split on
commas. The backup commands refuse a relative compose file and a relative file, and the other characters would
change what the substitution writes or what systemd reads back. It SHALL generate `/etc/machinator/hub-backup.key`
(mode `0600`). It SHALL keep an environment file and a key file that already exist, SHALL never print the
passphrase, SHALL say that the key file must be copied off the host, and SHALL enable neither timer: it prints the
two `systemctl enable --now` commands for the operator. Without `--with-backup` the installer SHALL write none of
this.

#### Scenario: A unit without its timeout fails the gate

- **WHEN** `TimeoutStartSec=` is removed from `machinator-hub-backup.service`
- **THEN** `deploy/hub-backup/test-units` exits non-zero naming the unit

#### Scenario: A timer that would not catch up fails the gate

- **WHEN** `Persistent=true` is removed from `machinator-hub-backup.timer`, or sits outside `[Timer]`
- **THEN** `deploy/hub-backup/test-units` exits non-zero naming the timer

#### Scenario: The installer enables nothing

- **WHEN** `deploy/install.sh hub --with-backup` finishes on a new host
- **THEN** both timers are installed and neither is enabled
- **AND** the output names `/etc/machinator/hub-backup.key` and does not contain its content

#### Scenario: An install in another directory backs up that directory's stack

- **WHEN** `deploy/install.sh hub --dir /srv/m --with-backup` finishes
- **THEN** `/etc/machinator/hub-backup.env` holds `MACHINATOR_HUB_BACKUP_COMPOSE_FILE=/srv/m/compose.yml` and
  `MACHINATOR_HUB_BACKUP_FILES=/srv/m/.env`

#### Scenario: Every setting is in the environment file once

- **WHEN** `deploy/install.sh hub --with-backup` has written `/etc/machinator/hub-backup.env`
- **THEN** no variable name starts more than one line of it

#### Scenario: A relative directory is refused with the backup

- **WHEN** `deploy/install.sh hub --dir m --with-backup` runs
- **THEN** it exits non-zero with `--dir must be an absolute path` and writes no unit, environment file or key
  file

#### Scenario: A directory holding a comma is refused with the backup

- **WHEN** `deploy/install.sh hub --dir /srv/a,b --with-backup` runs
- **THEN** it exits non-zero with `--dir must not hold a comma` and writes no unit, environment file or key
  file

#### Scenario: A second run keeps the passphrase

- **WHEN** `deploy/install.sh hub --with-backup` runs on a host that already has
  `/etc/machinator/hub-backup.key`
- **THEN** the file is unchanged

### Requirement: A dump can be written to a bucket with object lock

Every object the hub's backup uploads SHALL carry `Content-MD5` (`databases` spec), so a bucket with object lock
accepts it. Pruning SHALL stay a DELETE that names no version: on such a bucket, which is versioned, it hides the
object and removes no locked version, and the README SHALL say that expiring old versions is the bucket's own
lifecycle rule.

#### Scenario: A backup to a locked bucket

- **WHEN** `machinator hub backup` runs against a store that refuses a PUT without a digest
- **THEN** every object is uploaded and the command exits zero
