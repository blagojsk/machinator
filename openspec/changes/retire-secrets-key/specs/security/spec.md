## ADDED Requirements

### Requirement: An operator retires the secrets key

`machinator secrets retire --discard` SHALL, in one transaction that reaches every organization:

1. refuse with `a user has a second factor on, which needs the secrets key; switch it off first` while a user's second
   factor is on, and name how many;
2. make the value of every organization column of the rotation inventory zero bytes long, and keep every row;
3. clear the second factors that were never confirmed, and delete every recovery code;
4. delete every row of `secrets_keys`, the retired ones too;
5. write one `action` event for each organization with subject `secrets key`, the operator as its actor and the number
   of values of each kind, where it had any.

It SHALL take the lock of a rotation without waiting, and refuse while another holds it. The rows changed in each column
SHALL equal the rows counted before, and a count before the commit SHALL be zero; otherwise nothing is changed and it
fails. It SHALL reach the rows of every organization under a role that row-level security binds. No output, event or log
line SHALL carry a value or a key. A run that finds nothing SHALL change nothing, write no event and succeed.

Without `--discard` it SHALL print the same counts, the unconfirmed second factors and the users with one on, and SHALL
change nothing.

#### Scenario: A hub that an earlier release left with secrets
- **WHEN** a database holds a value in each of the nine columns, in two organizations, and `secrets retire --discard`
  runs
- **THEN** each of them is zero bytes long, every table but `secrets_keys` and `recovery_codes` has the rows it had, and
  each organization has one event
- **AND** the hub starts with no key configured

#### Scenario: A second factor is on
- **WHEN** one user has a second factor on and `secrets retire --discard` runs
- **THEN** it exits non-zero, says so, and changes nothing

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

### Requirement: A running hub notices that its data keys are gone

A hub in wrapped mode that rereads `secrets_keys` and finds no row SHALL drop the keys it holds, log it once at `warn`,
and answer as a hub without a key until it is started again.

#### Scenario: The key is retired under a running hub
- **WHEN** `secrets_keys` is emptied while a hub in wrapped mode runs, and it rereads the table
- **THEN** starting a second factor is refused as on a hub without a key
