## ADDED Requirements

### Requirement: No tool and no API route changes or resets a person's password

No tool and no `/api/*` route SHALL change, set or reset a person's password, or read anything about one, and
this MUST NOT be an oversight. A password is how a person proves who they are to the dashboard; a token belongs
to an organization, has no password and is not a person. Changing one is done by the person it belongs to, on
`/settings/security`, with their current password and, where enrolled, their second factor; resetting one is
the platform operator's, with `machinator user reset-password` on the hub's own host. A route that took a
password from a token would be a second place to guess one, outside the session and its attempt limit.
`Service.ChangePassword` SHALL take a signed-in viewer, so no token principal can reach it. The tool count SHALL
stay as the catalogue requirement states it.

#### Scenario: No tool changes a password
- **WHEN** the tool catalogue is searched for a way to change, set or reset a person's password
- **THEN** no such tool exists

#### Scenario: No API route changes a password
- **WHEN** the API's route table is searched for a path or a body field that takes a person's password
- **THEN** there is none
