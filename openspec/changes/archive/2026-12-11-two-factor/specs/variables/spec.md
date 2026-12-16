## MODIFIED Requirements

### Requirement: Key rotation re-encrypts every ciphertext under the new key, one transaction per organization per table

`mach secrets rotate --new-key <base64>` SHALL re-encrypt every variable, every cloud credential's token, every
git source's configuration and every registry's password, one transaction per organization per table, with
counts printed. All four SHALL be ciphertext under the same derived-per-organization key, so a rotation that
touched only variables would leave a stored provider token, a git source's deploy key or a registry password
permanently undecryptable the moment the store starts using the new one — there is no other copy of the old key
once the run returns. A transaction per organization, and not one for the hub, SHALL be used because a rotation
is a long write over rows a running hub is also reading, and this keeps each organization's rows consistent
without holding a lock over everyone else's for the length of the run. An organization that fails SHALL stop the
run with its own rows untouched and the ones before it already under the new key, which the printed counts say.
The environment SHALL carry the new key before the hub starts again, or it will not open a single row.

The same run SHALL re-encrypt every `users.totp_secret_ciphertext`, each under its per-user key derived from the new
key, in one transaction of its own after the last organization, with its count printed. A second factor left under the
old key would never verify again, and with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` on nobody could sign in. The
transaction SHALL lock the rows it reads (`SELECT ... FOR NO KEY UPDATE`), so an enrolment a running hub starts or
confirms meanwhile is never overwritten with the re-sealed older secret. When it re-sealed at least one secret it
SHALL, in that same transaction, delete every row of `recovery_codes` and print how many: a recovery code is a keyed
hash, the hub does not hold the code, and so it cannot be moved to the new key. A person then makes new codes at
`/settings/security`; their authenticator still works. A run that re-sealed no secret, the same key as the one in use
or a repeat of a finished run, SHALL delete no recovery code, so the codes people made under the new key survive it.

The run SHALL be resumable. For every row of every kind it SHALL first try to open the ciphertext under the new
key; a row that opens SHALL be left as it is and counted as skipped; a row that does not SHALL be opened under
the old key and re-sealed under the new; a row that opens under neither SHALL stop the run with
`store.ErrDecrypt`. A run repeated with the same `--new-key` after a failure SHALL therefore finish what the
first left, and a run on a hub already rotated SHALL change nothing. The printed counts SHALL give re-encrypted
and skipped for each table.

#### Scenario: Rotation re-encrypts all four secret kinds together
- **WHEN** `mach secrets rotate --new-key <base64>` runs
- **THEN** every variable, every cloud credential's token, every git source's configuration and every registry's
  password are re-encrypted under the new key
- **AND** the counts re-encrypted in each table are printed

#### Scenario: Rotation re-encrypts the TOTP secrets
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a hub where two users have enrolled
- **THEN** both `totp_secret_ciphertext` values open under the new key and not under the old one
- **AND** the count printed for users is 2

#### Scenario: Rotation deletes the recovery codes
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a hub holding twenty recovery codes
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
- **WHEN** key rotation has completed and the hub is restarted without the new key configured in its environment
- **THEN** the hub cannot decrypt any sealed row
