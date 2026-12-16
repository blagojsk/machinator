## ADDED Requirements

### Requirement: A user's second factor is six columns and a table of hashed recovery codes

One migration, the next unused number when the change is built, SHALL add these columns to `users` and create
`recovery_codes`:

| Table | Column | Type | Holds |
|---|---|---|---|
| `users` | `totp_secret_ciphertext` | `BYTEA`, NULL when there is none | the sealed TOTP secret |
| `users` | `totp_enabled` | `BOOLEAN NOT NULL DEFAULT FALSE` | whether a code is asked for at sign-in |
| `users` | `totp_started_at` | `TIMESTAMPTZ`, NULL when there is none | when an unconfirmed secret was made; it expires ten minutes later |
| `users` | `totp_last_step` | `BIGINT NOT NULL DEFAULT 0` | the 30-second step number of the last code accepted |
| `users` | `totp_failures` | `INTEGER NOT NULL DEFAULT 0` | consecutive wrong values at the second step |
| `users` | `totp_locked_until` | `TIMESTAMPTZ`, NULL when not locked | until when the second step refuses every value |
| `recovery_codes` | `user_id` | `TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE` | whose code it is |
| `recovery_codes` | `code_hash` | `TEXT NOT NULL` | hex HMAC-SHA256 of the normalised code |
| `recovery_codes` | `used_at` | `TIMESTAMPTZ`, NULL while unused | when it was used |

`recovery_codes` SHALL have the primary key `(user_id, code_hash)`. A check constraint on `users` SHALL refuse a
row whose `totp_enabled` is true and whose `totp_secret_ciphertext` is NULL. Every addition is nullable or has a
default, so the previous release SHALL still serve on the migrated schema.

Accepting a TOTP code SHALL be `UPDATE users SET totp_last_step = $2 WHERE id = $1 AND totp_last_step < $2`, and using
a recovery code SHALL be an `UPDATE` of `used_at` that matches only `used_at IS NULL`; each SHALL be accepted only
when it changes exactly one row. Reserving an attempt at the second step SHALL be one `UPDATE`, made before the value
is checked, that matches only a user whose `totp_locked_until` is NULL or past, adds one to `totp_failures` and sets
`totp_locked_until` by the schedule in the organizations spec. Confirming an enrolment SHALL end the user's sessions
in the same transaction that sets `totp_enabled`.

#### Scenario: An enabled second factor with no secret is refused
- **WHEN** a statement sets `totp_enabled` to true on a user whose `totp_secret_ciphertext` is NULL
- **THEN** the database refuses it

#### Scenario: Deleting a user deletes their recovery codes
- **WHEN** a `users` row is deleted
- **THEN** its `recovery_codes` rows are gone

#### Scenario: A step is recorded once
- **WHEN** the same step is recorded twice for one user
- **THEN** the first statement changes one row and the second changes none

### Requirement: A TOTP secret is sealed under a key derived per user

`users.totp_secret_ciphertext` SHALL hold the secret sealed with AES-256-GCM under a key derived from
`MACHINATOR_SECRETS_KEY` by HKDF-SHA256 with salt `machinator/two-factor/v1` and info `user <id>`, with a fresh
random 12-byte nonce stored in front of the ciphertext and the user id as the additional data. A ciphertext
moved onto another user's row SHALL fail to open with `store.ErrDecrypt`. The key is per user, not per
organization, because a user belongs to several organizations or to none. No read SHALL return the secret in
clear except the one that checks a code and the one that shows it at enrolment.

#### Scenario: A secret copied to another user does not open
- **WHEN** one user's `totp_secret_ciphertext` is read under another user's id
- **THEN** opening it fails with `store.ErrDecrypt`

#### Scenario: Sealing without a key
- **WHEN** a secret is sealed on a store with no secrets key
- **THEN** the store refuses, and nothing is written

### Requirement: A recovery code is stored as a keyed hash

`recovery_codes.code_hash` SHALL be the hex HMAC-SHA256 of the normalised code under a key derived from
`MACHINATOR_SECRETS_KEY` by HKDF-SHA256 with salt `machinator/two-factor/v1` and info `recovery codes`. It is
the one exception to "a secret is stored as its hex SHA-256" in the direction of more, not less: a recovery
code is typed by a person and so is shorter than a token, and the key keeps a stolen table from being searched.
A candidate SHALL be found by computing the same value and matching the row; the store SHALL refuse to make or
check a code with no secrets key.

#### Scenario: The same code under another key does not match
- **WHEN** a code stored under one secrets key is checked on a store using another
- **THEN** it is not found

#### Scenario: The stored value is not the plain SHA-256
- **WHEN** a recovery code is stored
- **THEN** `code_hash` differs from the hex SHA-256 of the code
