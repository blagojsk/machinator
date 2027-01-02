## ADDED Requirements

### Requirement: An operator retires the secrets key

`machinator secrets retire --discard` SHALL, in one transaction that reaches every organization:

1. refuse while a user's second factor is on, with
   `a second factor needs the secrets key; switch it off or run "machinator user reset-two-factor" for: <emails>`;
2. make the value of every organization column of the rotation inventory zero bytes long, and keep every row;
3. clear the second factors that were never confirmed, and delete every recovery code;
4. delete every row of `secrets_keys`, the retired ones too;
5. where any of this changed a row, write an `action` event in every organization, with subject `secrets key`, the
   operator as its actor and the message `secrets key retired; discarded <n> values, removed <k> data keys`, where `<n>`
   counts that organization's values.

It SHALL take the lock of a rotation without waiting, and fail with `a rotation is already running` while another holds
it. The rows changed in each column SHALL equal the rows counted before, and a count before the commit SHALL be zero;
otherwise nothing is changed and it fails. It SHALL reach the rows of every organization under a role that row-level
security binds. No output, event or log line SHALL carry a value or a key. A run that finds no value, no unconfirmed
second factor, no recovery code and no data key SHALL write no event and succeed.

Without `--discard` it SHALL print a count for each of the nine columns, for unconfirmed second factors, for recovery
codes and for data keys, and the emails of the users with a second factor on, and SHALL change nothing.

#### Scenario: A hub that an earlier release left with secrets
- **WHEN** a database holds a value in each of the nine columns, in two organizations, and `secrets retire --discard`
  runs
- **THEN** each of them is zero bytes long, every table but `secrets_keys`, `recovery_codes` and `events` has the rows
  it had, and each organization has one event more
- **AND** the hub starts once the settings that the command names are gone

#### Scenario: A hub that holds data keys and nothing else
- **WHEN** a hub adopted a key file and holds no sealed value, and `secrets retire --discard` runs
- **THEN** `secrets_keys` is empty, and every organization has the event

#### Scenario: A second factor is on
- **WHEN** one user has a second factor on and `secrets retire --discard` runs
- **THEN** it exits non-zero, names that user, and changes nothing

#### Scenario: The count alone
- **WHEN** `secrets retire` runs
- **THEN** it prints the counts, and no row of any table differs afterwards

#### Scenario: A rotation is under way
- **WHEN** another process holds the rotation's lock
- **THEN** the command exits non-zero and changes nothing

#### Scenario: A failure before the commit
- **WHEN** the count before the commit finds a value left
- **THEN** every value and every data key is as it was

### Requirement: An emptied value is no sealed value

A value of zero bytes in a column of the rotation inventory SHALL mean that it was discarded. The refusal to start
without a key, the probe of a move to a key file and both kinds of rotation SHALL pass over it as they do a NULL.

#### Scenario: A key again, later
- **WHEN** a hub whose key was retired starts with a new key file
- **THEN** it adopts the file as a hub with no sealed value does, and a second factor can be enrolled

### Requirement: No second factor is sealed under a data key that is gone

In wrapped mode, a second factor SHALL be begun and confirmed only while `secrets_keys` holds an active data key, read
under the lock on the user's row that a retirement takes too, and SHALL otherwise be refused as on a hub without a key.

#### Scenario: The key is retired under a running hub
- **WHEN** the data keys are removed while a hub in wrapped mode runs, and a user then begins a second factor, or
  confirms one
- **THEN** it is refused, no secret is stored, and no user has a second factor on

## MODIFIED Requirements

### Requirement: A hub refuses to start when the database holds variables and no key is configured

The system SHALL refuse to start when the database holds a value in any sealed column of the rotation inventory (the
key rotation requirement below), not variables alone, and no key is configured: neither `MACHINATOR_SECRETS_KEY` nor
`MACHINATOR_SECRETS_KEY_FILE`. The refusal SHALL name both settings and the count of each kind it found. An emptied
value, zero bytes long, is none. A hub with no sealed value and no key SHALL start normally — nothing has needed one
yet. A hub whose `secrets_keys` holds a row needs the key file whatever else it holds.

#### Scenario: A hub with stored variables and no configured key refuses to start
- **WHEN** the database holds one or more variables with a sealed value and neither `MACHINATOR_SECRETS_KEY` nor
  `MACHINATOR_SECRETS_KEY_FILE` is set
- **THEN** the hub refuses to start

#### Scenario: A hub with only a deploy hook secret and no key refuses to start
- **WHEN** the database holds no variable and one application with a `hook_secret`, and no key is configured
- **THEN** the hub refuses to start, and the message counts the hook secret

#### Scenario: A hub with no stored variables and no key starts normally
- **WHEN** the database holds no sealed value, or emptied ones alone, and no key is configured
- **THEN** the hub starts normally
