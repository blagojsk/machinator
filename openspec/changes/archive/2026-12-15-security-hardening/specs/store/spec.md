## MODIFIED Requirements

### Requirement: A TOTP secret is sealed under a key derived per user

`users.totp_secret_ciphertext` SHALL hold the secret sealed with AES-256-GCM under a key derived from the
master key by HKDF-SHA256 with salt `machinator/two-factor/v1` and info `user <id>`, with a fresh random 12-byte
nonce stored in front of the ciphertext and the user id as the additional data. The master key SHALL be the
configured secrets key on a hub in direct mode and the `active` data key on a hub in wrapped mode, where an
open also tries the `previous` one (`security` spec). A ciphertext moved onto another user's row SHALL fail to
open with `store.ErrDecrypt`. The key is per user, not per organization, because a user belongs to several
organizations or to none. No read SHALL return the secret in clear except the one that checks a code and the
one that shows it at enrolment.

#### Scenario: A secret copied to another user does not open
- **WHEN** one user's `totp_secret_ciphertext` is read under another user's id
- **THEN** opening it fails with `store.ErrDecrypt`

#### Scenario: Sealing without a key
- **WHEN** a secret is sealed on a store with no secrets key
- **THEN** the store refuses, and nothing is written

#### Scenario: A secret sealed before a rotation is read during it
- **WHEN** a TOTP secret was sealed under the data key that is now `previous`
- **THEN** it opens, and a code checked against it is accepted

### Requirement: A recovery code is stored as a keyed hash

`recovery_codes.code_hash` SHALL be the hex HMAC-SHA256 of the normalised code under the recovery key. On a hub
in direct mode that key is derived from the configured secrets key by HKDF-SHA256 with salt
`machinator/two-factor/v1` and info `recovery codes`. On a hub in wrapped mode it is the `active` recovery key
of `secrets_keys`, used as it is: the move to wrapped mode stores that same derivation, not the key it was
derived from (`security` spec). It is the one exception to "a secret is stored as its hex SHA-256" in the direction of
more, not less: a
recovery code is typed by a person and so is shorter than a token, and the key keeps a stolen table from being
searched. A candidate SHALL be found by computing the same value and matching the row; the store SHALL refuse
to make or check a code with no secrets key.

#### Scenario: The same code under another key does not match
- **WHEN** a code stored under one secrets key is checked on a store using another
- **THEN** it is not found

#### Scenario: The stored value is not the plain SHA-256
- **WHEN** a recovery code is stored
- **THEN** `code_hash` differs from the hex SHA-256 of the code

#### Scenario: A code stored in direct mode is checked in wrapped mode
- **WHEN** a code is stored on a direct hub, the hub moves to wrapped mode, and the code is checked
- **THEN** it is found
