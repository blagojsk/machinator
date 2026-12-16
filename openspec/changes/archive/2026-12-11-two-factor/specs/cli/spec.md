## ADDED Requirements

### Requirement: The platform operator resets a second factor from the hub's own host

`machinator user reset-two-factor --email <e>` SHALL clear that user's second factor as the organizations spec
defines clearing (the secret, the flag, the counters, the lock and every recovery code), end every session the
user holds, and print
`second factor reset for <email>`. It SHALL open the database directly through `MACHINATOR_DATABASE_URL` /
`--database-url`, like `machinator user add`, and SHALL have no `remote` form, no API route and no MCP tool: it
runs where the database is reachable, which is the hub's host.

It SHALL record an `action` event with subject the user's email, message `second factor reset for <email>` and
as actor the program and the account it ran under: one event in every organization the user is a member of,
and, for a user who is a member of none (the platform operator), one in the organization `default` (id
`00000000`).

`--email` SHALL be required. An email the hub does not know SHALL be an error, `no user with email <e>`, with a
non-zero exit. A user whose `totp_enabled` is false and who has no stored secret SHALL print
`<email> has no second factor`, exit zero and write nothing.

#### Scenario: A locked-out platform operator is reset
- **WHEN** `machinator user reset-two-factor --email admin@example.com` runs for a user with `is_admin` set
- **THEN** their second factor, recovery codes and sessions are gone
- **AND** an `action` event in the organization `default` names the program and the account as actor

#### Scenario: A locked second step is unlocked
- **WHEN** the command runs for a user whose `totp_locked_until` is in the future
- **THEN** `totp_failures` is 0 and `totp_locked_until` is NULL

#### Scenario: A member of two organizations
- **WHEN** the command runs for a user who is a member of two organizations
- **THEN** each of the two organizations gets one `action` event

#### Scenario: An unknown email
- **WHEN** the command runs with an email the hub does not know
- **THEN** it exits non-zero with `no user with email <e>` and writes nothing

#### Scenario: A user with no second factor
- **WHEN** the command runs for a user who never enrolled
- **THEN** it prints `<email> has no second factor`, exits zero and records no event
