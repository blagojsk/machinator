## ADDED Requirements

### Requirement: The platform operator resets a password from the hub's own host

`machinator user reset-password --email <e>` SHALL set that user's password to a generated one, made as
`machinator user add` makes its own, end every session the user holds, and print two lines:
`password reset for <email>` and `password: <generated>`. The password SHALL be printed once and stored only
hashed. No flag and no environment variable SHALL carry a password in. It SHALL open the database directly
through `MACHINATOR_DATABASE_URL` / `--database-url`, like `machinator user add`, go through
`Service.ResetPasswordByEmail`, and SHALL have no `remote` form, no API route and no MCP tool: it runs where the
database is reachable, which is the hub's host.

It SHALL leave the user's second factor, recovery codes, memberships, tokens and OAuth grants as they are; a
person locked out of both is let back in with this command and `machinator user reset-two-factor`. A pending
sign-in opened with the old password SHALL be refused afterwards, as the organizations spec says.

It SHALL record an `action` event with subject the user's email, message `password reset for <email>` and as
actor the program and the account it ran under: one event in every organization the user is a member of, and,
for a user who is a member of none (the platform operator), one in the organization `default` (id `00000000`).
The password SHALL NOT appear in an event or a log line.

`--email` SHALL be required. An email the hub does not know SHALL be an error, `no user with email <e>`, with a
non-zero exit, and SHALL write nothing. `machinator user` with no subcommand SHALL list `reset-password` in its
usage text.

#### Scenario: A person who lost their password is reset
- **WHEN** `machinator user reset-password --email ana@example.com` runs for a known user
- **THEN** it prints `password reset for ana@example.com` and a generated password, once
- **AND** signing in with the printed password succeeds and with the old one fails

#### Scenario: Every session ends
- **WHEN** the command runs for a user who holds two sessions
- **THEN** both are gone

#### Scenario: The second factor still stands
- **WHEN** the command runs for a user whose `totp_enabled` is true
- **THEN** signing in with the printed password is held at `/login/two-factor`, and the user's recovery codes
  are unchanged

#### Scenario: The platform operator is reset
- **WHEN** the command runs for a user with `is_admin` set who is a member of no organization
- **THEN** an `action` event in the organization `default` names the program and the account as actor

#### Scenario: A member of two organizations
- **WHEN** the command runs for a user who is a member of two organizations
- **THEN** each of the two organizations gets one `action` event, and none of them holds the password

#### Scenario: An unknown email
- **WHEN** the command runs with an email the hub does not know
- **THEN** it exits non-zero with `no user with email <e>` and writes nothing

#### Scenario: A password is never an argument
- **WHEN** the command is given `--password`
- **THEN** it fails as an unknown flag and changes nothing
