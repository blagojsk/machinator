## ADDED Requirements

### Requirement: A sealed value is AES-256-GCM under a key derived per organization

`MACHINATOR_SECRETS_KEY` SHALL be base64 of 32 bytes. From it, HKDF-SHA256 SHALL derive a key per organization —
salt `machinator/variables/v1`, info `organization <id>` — and the value SHALL be sealed with AES-256-GCM under
that key, with a fresh random 12-byte nonce per write stored in front of the ciphertext and the organization id
as the additional data. A ciphertext moved into another organization's row SHALL therefore fail to open twice
over: under the wrong key, and against the wrong additional data. A wrong key, a wrong organization and a
tampered ciphertext SHALL be one error — `store.ErrDecrypt` — because GCM cannot tell them apart and nothing
above it should.

#### Scenario: A ciphertext moved to another organization's row fails to decrypt
- **WHEN** a ciphertext is read under an organization id other than the one it was sealed with
- **THEN** decryption fails with `store.ErrDecrypt`

### Requirement: A hub refuses to start when the database holds variables and no key is configured

The system SHALL refuse to start when the database holds a value in any sealed column of the rotation inventory
(the key rotation requirement below), not variables alone, and no key is configured: neither
`MACHINATOR_SECRETS_KEY` nor `MACHINATOR_SECRETS_KEY_FILE`. The refusal SHALL name both settings and the count
of each kind it found. A hub with no sealed value and no key SHALL start normally — nothing has needed one yet.
A hub whose `secrets_keys` holds a row needs the key file whatever else it holds.

#### Scenario: A hub with stored variables and no configured key refuses to start
- **WHEN** the database holds one or more variable rows and neither `MACHINATOR_SECRETS_KEY` nor
  `MACHINATOR_SECRETS_KEY_FILE` is set
- **THEN** the hub refuses to start

#### Scenario: A hub with only a deploy hook secret and no key refuses to start
- **WHEN** the database holds no variable and one application with a `hook_secret`, and no key is configured
- **THEN** the hub refuses to start, and the message counts the hook secret

#### Scenario: A hub with no stored variables and no key starts normally
- **WHEN** the database holds no sealed value and no key is configured
- **THEN** the hub starts normally

### Requirement: Key rotation re-encrypts every ciphertext under the new key, one transaction per organization per table

A key rotation SHALL re-encrypt every value in every sealed column. The rotation inventory is these ten and
nothing else, and a `BYTEA` column that is neither in it nor `secrets_keys.wrapped` SHALL fail the schema test,
so a table added later cannot be left out:

| Table | Column | Key derived per | May be NULL |
|---|---|---|---|
| `variables` | `value_ciphertext` | organization | no |
| `cloud_credentials` | `token_ciphertext` | organization | no |
| `git_sources` | `config_ciphertext` | organization | no |
| `registries` | `secret_ciphertext` | organization | no |
| `tunnel_credentials` | `config_ciphertext` | organization | no |
| `databases` | `credentials_ciphertext` | organization | no |
| `storage_targets` | `secret_ciphertext` | organization | no |
| `engine_targets` | `url_ciphertext` | organization | yes |
| `applications` | `hook_secret` | organization | yes |
| `users` | `totp_secret_ciphertext` | user | yes |

All ten SHALL be ciphertext under keys derived from the same master, so a rotation that left one out would
leave its values permanently undecryptable once the old key is gone. The nine organization columns SHALL be
re-encrypted one transaction per organization per table, and not one for the hub, because a rotation is a long
write over rows a running hub is also reading, and this keeps each organization's rows consistent without
holding a lock over everyone else's for the length of the run. A NULL value SHALL be passed over. Each update
SHALL match the row only while it still holds the ciphertext the run read (`AND <column> = <what was read>`);
a row that no longer does was written meanwhile, SHALL be left as written and counted as skipped, and is found
by the next pass if it is still under the old key. A rotation SHALL therefore never put an older value back. An
organization that fails SHALL stop the run with its own rows of that table untouched and the ones before it
already under the new key, which the counts say.

`users.totp_secret_ciphertext` SHALL be re-encrypted, each under its per-user key derived from the new key, in
one transaction of its own after the last organization. A second factor left under the old key would never
verify again, and with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` on nobody could sign in. The transaction SHALL lock
the rows it reads (`SELECT ... FOR NO KEY UPDATE`), so an enrolment a running hub starts or confirms meanwhile is
never overwritten with the re-sealed older secret.

The run SHALL be resumable. For every row of every kind it SHALL first try to open the ciphertext under the new
key; a row that opens SHALL be left as it is and counted as skipped; a row that does not SHALL be opened under
the old key and re-sealed under the new; a row that opens under neither SHALL stop the run with
`store.ErrDecrypt`, naming the table and the organization or user id and never the value. A run repeated after
a failure SHALL therefore finish what the first left, and a run on a hub already rotated SHALL change nothing.
The counts SHALL give re-encrypted and skipped for each of the ten columns.

How a rotation is asked for depends on the hub's mode:

| Mode | `mach secrets rotate --new-key <base64>` | `mach secrets rotate` |
|---|---|---|
| direct | re-encrypts under the key given, with counts printed. The hub is stopped first: a hub left running holds only the old key and cannot open a row once it has moved. The operator then puts the new key where the hub reads its key before the hub starts again, or it will not open a single row | refused: `--new-key is required` |
| wrapped | refused: `this hub keeps its data keys in the database; run secrets rotate without --new-key, or replace the key file` | starts or advances the rotation the hub runs itself, with counts printed, and ends with `the previous key is retired 24 hours after the last row moved` |

In direct mode the users' transaction SHALL, when it re-sealed at least one secret, delete every row of
`recovery_codes` and print how many: a recovery code is a keyed hash, the hub does not hold the code, and so it
cannot be moved to the new key. A person then makes new codes at `/settings/security`; their authenticator still
works. A run that re-sealed no secret, the same key as the one in use or a repeat of a finished run, SHALL
delete no recovery code, so the codes people made under the new key survive it. In wrapped mode no recovery code
is deleted ("Recovery codes survive a data key rotation").

#### Scenario: Rotation re-encrypts all four secret kinds together
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a direct hub holding a value in each of the nine
  organization columns
- **THEN** every one of them, the five kinds the rotation already covered and the four it left out, opens under
  the new key and not under the old one
- **AND** the counts re-encrypted for each column are printed

#### Scenario: A managed database's password survives a rotation
- **WHEN** a rotation runs on a hub holding a managed database, a storage target, an engine target with a URL and
  an application with a deploy hook
- **THEN** the database's password, the storage target's secret, the engine target's URL and the hook secret
  are all read back unchanged under the new key

#### Scenario: A value written while its table is being re-encrypted
- **WHEN** an older release on the same database sets a variable after the run has read its row and before the run
  updates it
- **THEN** the run's update changes no row, the variable keeps the value that was set, and it is counted as
  skipped

#### Scenario: A column nobody classified
- **WHEN** a migration adds a `BYTEA` column that is not in the rotation inventory
- **THEN** the schema test fails, naming the table and the column

#### Scenario: Rotation re-encrypts the TOTP secrets
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a hub where two users have enrolled
- **THEN** both `totp_secret_ciphertext` values open under the new key and not under the old one
- **AND** the count printed for users is 2

#### Scenario: Rotation deletes the recovery codes
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a direct hub holding twenty recovery codes
- **THEN** `recovery_codes` is empty and the count printed for it is 20

#### Scenario: A run after a failure finishes the rotation
- **WHEN** a rotation fails in the TOTP transaction, leaving every organization under the new key, and the same
  command is run again
- **THEN** every organization's rows are skipped, the TOTP secrets are re-encrypted and the run succeeds

#### Scenario: A second run changes nothing
- **WHEN** `mach secrets rotate` is run twice with the same `--new-key`
- **THEN** the second run re-encrypts 0 rows and counts every row as skipped

#### Scenario: A run with the key already in use keeps the recovery codes
- **WHEN** the hub's environment already carries the new key and `mach secrets rotate` runs with that same key
- **THEN** no recovery code is deleted

#### Scenario: A failing organization stops the run with earlier organizations already rotated
- **WHEN** key rotation fails partway through one organization's rows
- **THEN** that organization's rows are left untouched
- **AND** organizations already processed before the failure remain re-encrypted under the new key

#### Scenario: The hub cannot open any row until the environment carries the new key
- **WHEN** a direct-mode rotation has completed and the hub is restarted without the new key configured in its
  environment or its key file
- **THEN** the hub cannot decrypt any sealed row

#### Scenario: `--new-key` on a wrapped hub
- **WHEN** `mach secrets rotate --new-key <base64>` runs against a database whose `secrets_keys` holds a row
- **THEN** it exits non-zero with the refusal above and no row changes

## MODIFIED Requirements

### Requirement: A hub is in direct mode until it has a row in `secrets_keys`, and in wrapped mode after

The mode SHALL be decided by the database and by nothing else:

| Mode | When | The key the operator configures is |
|---|---|---|
| direct | `secrets_keys` holds no row | the master key every value is sealed under, as this spec and the `store` spec derive from it; taken from `MACHINATOR_SECRETS_KEY` when it is set, otherwise from the key file |
| wrapped | `secrets_keys` holds a row | the key file's key, which only wraps the keys in `secrets_keys`; `MACHINATOR_SECRETS_KEY` is never read as a key |

In wrapped mode a hub or a command with no key file SHALL refuse with
`this hub keeps its data keys in the database; it needs --secrets-key-file (MACHINATOR_SECRETS_KEY_FILE)`, and
one whose key file unwraps no `active` row SHALL refuse with
`the key file does not open this hub's data keys`; the hub prefixes both with `hub: refusing to start: `. A
command that opens no ciphertext SHALL need no key in either mode, as the `cli` spec already says.

A hub in direct mode SHALL behave as it did before this change, so the release before it runs unchanged against
the same database.

#### Scenario: A hub with no key row runs as before

- **WHEN** a hub with no row in `secrets_keys` starts with `MACHINATOR_SECRETS_KEY` set and no key file
- **THEN** every value is sealed and opened under keys derived from that variable

#### Scenario: A wrapped hub is started with the environment variable alone

- **WHEN** a hub whose `secrets_keys` holds a row starts with `MACHINATOR_SECRETS_KEY` set and no key file
- **THEN** it exits with `hub: refusing to start: this hub keeps its data keys in the database; it needs
  --secrets-key-file (MACHINATOR_SECRETS_KEY_FILE)`

#### Scenario: The wrong key file

- **WHEN** a wrapped hub starts with a key file that is a valid key but not the one its rows are wrapped under
- **THEN** it exits with `hub: refusing to start: the key file does not open this hub's data keys`

### Requirement: `secrets_keys` holds the hub's keys, wrapped

`secrets_keys` SHALL sit above tenancy, with no `org_id` and no row-level security, because a key seals the rows
of every organization and of users, who belong to none:

| Column | Type | Meaning |
|---|---|---|
| `purpose` | `TEXT`, `data` or `recovery` | `data` keys are the master the per-organization and per-user keys are derived from; the `recovery` key is the HMAC key recovery codes are hashed under, used as it is and never a master |
| `generation` | `INTEGER`, from 1 | with `purpose`, the primary key |
| `state` | `TEXT`: `active`, `previous` or `retired` | at most one `active` and at most one `previous` per purpose, each by a unique partial index |
| `wrapped` | `BYTEA`, NULL exactly when `state` is `retired` | the 32-byte key, sealed |
| `created_at` | `TIMESTAMPTZ` | |
| `resealed_at` | `TIMESTAMPTZ`, NULL | on the `active` data key: when every sealed row was last found under it |
| `retired_at` | `TIMESTAMPTZ`, NULL | |
| `started_by` | `TEXT`, NULL: `schedule` or `cli` | on a data key a rotation made: who started that rotation; NULL on generation 1 and on the recovery key |
| `recorded_at` | `TIMESTAMPTZ`, NULL | on a data key a rotation made: when its `action` events were written in every organization |
| `last_error`, `last_error_at` | `TEXT`, `TIMESTAMPTZ`, NULL | on the `active` data key: why the last rotation pass or its recording stopped, never a value; set to NULL by the next step that succeeds |

`wrapped` SHALL be AES-256-GCM under a key derived from the key file's key by HKDF-SHA256 with salt
`machinator/key-wrap/v1` and info `<purpose> <generation>`, a fresh random 12-byte nonce in front, and `<purpose>
<generation>` as the additional data, so a wrapped key moved to another row does not open. The salt differs from the
two that this spec and the `store` spec use for sealed values, so the same 32 bytes may be both a key file's key and a
data key without one derivation meeting another.

#### Scenario: A wrapped key moved to another row

- **WHEN** the `wrapped` value of data generation 1 is copied onto data generation 2
- **THEN** it does not unwrap, and the hub refuses to start as for the wrong key file

#### Scenario: Two active keys

- **WHEN** a second row with `purpose` `data` and `state` `active` is inserted
- **THEN** the unique index refuses it

### Requirement: A hub given a key file moves to wrapped mode once, without re-encrypting a row

When the hub starts in direct mode with a key file, it SHALL write the first rows of `secrets_keys` in one
transaction, holding the rotation lock (below), and only if the table is still empty. At start the hub SHALL
wait for that lock (`pg_advisory_lock`) for at most 30 seconds and never skip the step because another process
holds it; only the rotation procedure uses the lock without waiting. When it does not get the lock at once it
SHALL log at `info` `waiting for the secrets rotation lock`, and a hub that has not got it after the 30 seconds
SHALL refuse to start with `hub: refusing to start: the secrets rotation lock is held`, so a pass another
process runs for longer shows as a named refusal the unit's restart retries, never as a silent wait.

| The hub has | Sealed rows exist | Data generation 1 is |
|---|---|---|
| a key file and `MACHINATOR_SECRETS_KEY` | yes or no | the environment variable's key, wrapped under the key file's |
| a key file only | no | a fresh random key |
| a key file only | yes, and they open under the key file's key | the key file's key |
| a key file only | yes, and one does not open under it | none: the hub refuses to start with `the database holds values in <table> sealed under a key this hub was not given; start it once with MACHINATOR_SECRETS_KEY set as well` |

Before it trusts a key the hub SHALL open one value of every column of the rotation inventory that holds one,
so a database a rotation once left under two keys is found here and not later. In the first row, when a value
does not open under the environment variable's key, the hub SHALL refuse to start with
`MACHINATOR_SECRETS_KEY does not open this database's values in <table>` and write nothing. No sealed row SHALL
be rewritten by this step. The recovery key SHALL be the 32 bytes the `store` spec derives for recovery codes
from the key that becomes data generation 1 (HKDF-SHA256, salt `machinator/two-factor/v1`, info
`recovery codes`), or 32 fresh random bytes where data generation 1 is random; it SHALL NOT be that key itself,
so once data generation 1 is retired the hub holds nothing the old key can be recovered from. Where a key was
in use it becomes data generation 1, so
every existing ciphertext, TOTP secret and recovery code stays valid, and the release before this change still
opens them with the same environment variable. Only the hub SHALL take this step; a management command in
direct mode uses its key directly.

#### Scenario: A hub moves to a key file

- **WHEN** a hub holding variables under `MACHINATOR_SECRETS_KEY` starts with that variable and a key file holding
  a different key
- **THEN** `secrets_keys` holds data generation 1 and the recovery key, both `active`; generation 1 unwraps to
  the variable's key under the key file's, and the recovery key to the derivation of it, not to the key
- **AND** no sealed row has changed, and every sealed value and recovery code is still valid

#### Scenario: A new hub with a key file

- **WHEN** a hub with no sealed row starts with a key file and no `MACHINATOR_SECRETS_KEY`
- **THEN** it writes a random data key and a random recovery key, and the first second-factor secret is sealed
  under that data key

#### Scenario: Two hubs start at once

- **WHEN** two hubs in direct mode start against one database with the same key file
- **THEN** one writes the first rows, the other waits for the lock, finds them and loads them, and there is one
  data generation 1

#### Scenario: The lock is held for longer than the hub waits

- **WHEN** a hub in direct mode starts with a key file while another process holds the rotation lock for a
  minute
- **THEN** it logs `waiting for the secrets rotation lock` and, 30 seconds later, exits with
  `hub: refusing to start: the secrets rotation lock is held`, with `secrets_keys` unchanged

#### Scenario: A hub starts while a rotation pass holds the lock

- **WHEN** a hub in direct mode starts with a key file while another process holds the rotation lock for a few
  seconds
- **THEN** it waits, then writes the first rows; it does not start in direct mode with the step skipped

#### Scenario: A database left under two keys

- **WHEN** the variables open under `MACHINATOR_SECRETS_KEY` and the managed databases' passwords do not
- **THEN** the hub refuses to start naming `databases`, and `secrets_keys` stays empty

#### Scenario: A key file that opens nothing

- **WHEN** a hub holding variables starts with a key file that does not open them and no `MACHINATOR_SECRETS_KEY`
- **THEN** it refuses to start with the message above and `secrets_keys` stays empty

### Requirement: A value is sealed under the active data key and opened under the active or the previous one

In wrapped mode the store SHALL hold the `active` and, when there is one, the `previous` data key, and the
`active` recovery key. Every seal SHALL use the `active` data key, derived per organization or per user exactly
as in direct mode. Every open SHALL try the `active` key and then the `previous` one; the ciphertext carries no
key identifier and its format does not change. When neither opens it, the store SHALL load `secrets_keys`
again, at most once in five seconds, and try once more before answering `store.ErrDecrypt`. The hub SHALL also
load `secrets_keys` again every minute, so a hub that only writes learns of a key another process made active.

#### Scenario: A read during a rotation

- **WHEN** a rotation has made a new data key active and has not yet re-encrypted a person's second factor
- **THEN** a running hub still checks that person's code

#### Scenario: A value written during a rotation

- **WHEN** a person enrols a second factor on the hub while a rotation runs
- **THEN** the secret is the one the hub stored, and it opens
- **AND** if that hub had not yet learned of the new key and sealed it under `previous`, it is under `active`
  after the next pass or the sweep

#### Scenario: A key made active by another process

- **WHEN** `machinator secrets rotate` makes a new data key active while a hub is running, and that hub then reads
  a row already under the new key
- **THEN** the hub loads `secrets_keys` again and the read succeeds

#### Scenario: A row under no key the hub holds

- **WHEN** a row opens under neither the `active` nor the `previous` key after the reload
- **THEN** the read fails with `store.ErrDecrypt`

### Requirement: The hub rotates the data key itself

In wrapped mode the hub SHALL rotate the data key with no operator step and no file written on its host. A
rotation SHALL be advanced by one procedure, which `machinator secrets rotate` without `--new-key` runs too:

1. Take the rotation lock, a PostgreSQL session advisory lock of its own, with `pg_try_advisory_lock`. A caller
   that does not get it SHALL do nothing: the hub waits for its next tick, and the command exits non-zero with
   `a rotation is already running`.
2. Load `secrets_keys`.
3. When a rotation is to start and there is no `previous` data key: in one transaction, insert a fresh random
   key as the next generation, `active`, with `started_by` saying who asked (`schedule` for the hub's own
   clock, `cli` for the command), and set the one that was `active` to `previous`.
4. When there is a `previous` data key and `resealed_at` is NULL: re-encrypt every sealed row (the inventory of the
   key rotation requirement below), one transaction per organization per table and one for users, skipping a row that
   already opens under the `active` key and never overwriting a value written since it was read (that requirement's
   conditional update); then set `resealed_at`.
5. When `resealed_at` is set and `recorded_at` is NULL: write the rotation's events and set `recorded_at` (a
   later requirement).
6. When there is a `previous` data key, `recorded_at` is set and `resealed_at` is 24 hours old or more: retire
   it (a later requirement).

A rotation SHALL start when `machinator secrets rotate` asks for one, or when
`--secrets-rotate-every` (`MACHINATOR_HUB_SECRETS_ROTATE_EVERY`, unset by default) is set and the `active` data
key's `created_at` is that old. Unset, the hub SHALL start no rotation of its own and SHALL still finish one
that was started. The hub SHALL run the procedure at start and every hour, on a goroutine of its own, never two
at once, so the ticks of `Service.Run` are not held for the length of a re-encryption.

A value of `--secrets-rotate-every` that is not a positive Go duration SHALL refuse to start the hub, naming it.
With it set, a hub in direct mode SHALL refuse to start with
`hub: refusing to start: --secrets-rotate-every needs a key file (MACHINATOR_SECRETS_KEY_FILE)`, and a hub with
`MACHINATOR_SECRETS_KEY` still set SHALL refuse with
`hub: refusing to start: --secrets-rotate-every is set while MACHINATOR_SECRETS_KEY is still in the environment`.
`machinator secrets rotate` SHALL refuse with `remove MACHINATOR_SECRETS_KEY from the environment before
rotating` when the variable is set in the command's own environment: a release from before this change, started
with that variable after a rotation, would seal new rows under a key nothing holds. The command cannot see the
hub's environment; the operator takes the variable out of the unit's environment and env file before the first
rotation.

#### Scenario: A rotation is due

- **WHEN** the hub runs with `--secrets-rotate-every 2160h` and its `active` data key was created 2161 hours ago
- **THEN** within the hour `secrets_keys` holds a new `active` data key and the old one as `previous`
- **AND** every sealed row opens under the new key, with no operator command and no file written on the host

#### Scenario: No schedule is set

- **WHEN** the hub runs with `--secrets-rotate-every` unset for a year
- **THEN** it starts no rotation

#### Scenario: The command and the hub at once

- **WHEN** `machinator secrets rotate` runs while the hub's own pass holds the rotation lock
- **THEN** the command exits non-zero with `a rotation is already running` and changes nothing

#### Scenario: A schedule on a hub that has not moved

- **WHEN** the hub starts with `--secrets-rotate-every 2160h` and no key file
- **THEN** it exits with `hub: refusing to start: --secrets-rotate-every needs a key file
  (MACHINATOR_SECRETS_KEY_FILE)`

#### Scenario: A schedule that is not a duration

- **WHEN** the hub starts with `--secrets-rotate-every soon`
- **THEN** it refuses to start, and the message names `--secrets-rotate-every` and `soon`

#### Scenario: The environment variable is still set when a rotation is asked for

- **WHEN** `machinator secrets rotate` runs on a wrapped hub with `MACHINATOR_SECRETS_KEY` set
- **THEN** it exits non-zero with `remove MACHINATOR_SECRETS_KEY from the environment before rotating` and
  `secrets_keys` is unchanged

### Requirement: Recovery codes survive a data key rotation

In wrapped mode `recovery_codes.code_hash` SHALL be the HMAC-SHA256 under the `active` recovery key itself,
which is the value direct mode derives, so a code made before the move still matches. A data key rotation SHALL NOT
change the recovery key and SHALL NOT delete a recovery code; it
re-seals the TOTP secrets under the row lock the key rotation requirement describes. This change provides no rotation of
the recovery key; replacing the key file re-wraps it like any other.

#### Scenario: A code made before a rotation

- **WHEN** a person makes recovery codes, the hub rotates its data key and retires the previous one, and the
  person signs in with one of those codes
- **THEN** the code is accepted

### Requirement: The key file is replaced by re-wrapping, in one transaction

`--secrets-key-next-file` (`MACHINATOR_SECRETS_KEY_NEXT_FILE`) SHALL name a second key file, read like the first.
A wrapped hub that starts with both SHALL, waiting for the rotation lock as the move to wrapped mode does and
in one transaction, lock every row of
`secrets_keys` that is not `retired`, unwrap each under whichever of the two keys opens it, and store it wrapped
under the next file's key; it then logs at `info` `every data key is wrapped under the next key file`. While
both are configured it SHALL unwrap with either, and every key it wraps, a data key a rotation makes
included, SHALL be wrapped under the next file's key, so nothing is left that only the first file opens. A
management command takes no next file. As its `--secrets-key-file` it is given
the first file until the hub has been restarted with the next file, and the next file from that restart until
the operator moves the next file over the first; adding the next file restarts nothing, so before that restart
the first file is still the one that opens the data keys. One given the first file after the re-wrap, or the
next file before it, is refused with `the key file does not open this hub's data keys`. No sealed row is touched. A
hub in
direct mode with a next file
SHALL refuse to start with `hub: refusing to start: --secrets-key-next-file needs a hub in wrapped mode`.

#### Scenario: The operator replaces the key file

- **WHEN** a wrapped hub starts with its key file and a next key file
- **THEN** every row of `secrets_keys` that is not `retired` unwraps under the next file's key
- **AND** the hub then starts with the next file as its only key file

#### Scenario: A rotation starts while a next key file is configured

- **WHEN** a hub running with its key file and a next key file starts a data key rotation
- **THEN** the new `active` data key unwraps under the next file's key
- **AND** after the operator promotes the next file the hub starts and opens every sealed row

#### Scenario: A command is given the first file after the re-wrap

- **WHEN** `machinator secrets rotate --secrets-key-file <the first file>` runs after the hub re-wrapped under the
  next
- **THEN** it exits non-zero with `the key file does not open this hub's data keys`
- **AND** the same command given the next file succeeds

#### Scenario: A command is given the next file before the hub restarted

- **WHEN** a next key file has been written, the hub has not been restarted, and
  `machinator secrets rotate --secrets-key-file <the next file>` runs
- **THEN** it exits non-zero with `the key file does not open this hub's data keys`
- **AND** the same command given the first file succeeds

#### Scenario: A next key file on a hub that has not moved

- **WHEN** a hub with no row in `secrets_keys` starts with `--secrets-key-next-file`
- **THEN** it exits with `hub: refusing to start: --secrets-key-next-file needs a hub in wrapped mode`

#### Scenario: The hub stops during the re-wrap

- **WHEN** the hub stops before the re-wrapping transaction commits
- **THEN** every row still unwraps under the first key file, and the next start does the re-wrap
