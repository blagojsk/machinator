## MODIFIED Requirements

### Requirement: No second factor is sealed under a data key that is gone

In wrapped mode, a second factor SHALL be begun and confirmed only while `secrets_keys` holds an active data key, read
under the lock on the user's row that a retirement takes too and under a lock on the key's own row that its removal
waits for, and SHALL otherwise be refused as on a hub without a key.

#### Scenario: The key is retired under a running hub
- **WHEN** the data keys are removed while a hub in wrapped mode runs, and a user then begins a second factor, or
  confirms one
- **THEN** it is refused, no secret is stored, and no user has a second factor on

#### Scenario: A user who is created while the key is retired
- **WHEN** a user is created after a retirement has locked the users, and begins a second factor before it commits
- **THEN** the second factor waits for the retirement and is refused
