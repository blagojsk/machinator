## MODIFIED Requirements

### Requirement: Objects are written under one prefix with a fixed key shape

The dump SHALL be PUT with `internal/backup.Client`, under

`<prefix>hub-<UTC yyyymmddTHHMMSSZ>-<version>.dump.enc`

where the prefix is `MACHINATOR_HUB_BACKUP_PREFIX` and the version is that of the binary taking the dump, the
`1.9.0` of `machinator version`'s `machinator 1.9.0`, with every byte outside `[A-Za-z0-9._-]` written as
`_`. The stamp is the time the run started. Under Compose the binary on the host may be older than the hub's
image; the release that wrote the schema is then the `MACHINATOR_VERSION` of the `.env` uploaded beside the
dump, and the README says so. The storage is
described by the `MACHINATOR_HUB_BACKUP_S3_*` settings and belongs to no organization: the dump holds
every organization's rows.

On success the command SHALL print one line on standard output,
`hub backup: <key> (<size> bytes) uploaded`, and SHALL print neither a credential nor the passphrase anywhere.

#### Scenario: A backup completes

- **WHEN** a run started at 2026-12-14 03:30:07 UTC by version `1.9.0` with the default prefix succeeds
- **THEN** the object `machinator-hub/hub-20261214T033007Z-1.9.0.dump.enc` exists
- **AND** standard output is `hub backup: machinator-hub/hub-20261214T033007Z-1.9.0.dump.enc (<size> bytes)
  uploaded`

#### Scenario: A failed upload fails the run

- **WHEN** the object store answers 403 to the PUT
- **THEN** the command exits non-zero with what the object store said
- **AND** the secret access key appears in neither stream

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
no `MACHINATOR_SECRETS_KEY` is set, as the `security` spec has it.

#### Scenario: The newest dump is restored into an empty database

- **WHEN** an operator pipes `machinator hub restore` into `pg_restore -d <empty database>`
- **THEN** the database holds the tables and rows of the newest dump
- **AND** standard error named the key that was taken

#### Scenario: A wrong passphrase writes nothing

- **WHEN** `machinator hub restore` runs with a key file that is not the one the dump was encrypted with
- **THEN** the command exits non-zero and standard output is empty

#### Scenario: A key outside the prefix is refused

- **WHEN** `machinator hub restore --key other/hub-20261214T033007Z-1.9.0.dump.enc` runs with the default
  prefix
- **THEN** the command exits non-zero and the object store receives no request

### Requirement: A dump can be written to a bucket with object lock

Every object the hub's backup uploads SHALL carry `Content-MD5`, the base64 of the body's MD5, so a bucket with
object lock accepts it. Pruning SHALL stay a DELETE that names no version: on such a bucket, which is versioned,
it hides the object and removes no locked version, and the README SHALL say that expiring old versions is the
bucket's own lifecycle rule.

#### Scenario: A backup to a locked bucket

- **WHEN** `machinator hub backup` runs against a store that refuses a PUT without a digest
- **THEN** every object is uploaded and the command exits zero
