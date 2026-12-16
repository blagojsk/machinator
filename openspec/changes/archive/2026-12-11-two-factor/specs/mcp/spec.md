## ADDED Requirements

### Requirement: No tool and no API route manages a person's second factor

No tool and no `/api/*` route SHALL enrol, disable, replace or reset a person's second factor, read whether a
person has one, or make recovery codes, and this MUST NOT be an oversight. A second factor is how a person
proves who they are to the dashboard; a token is not a person and is not asked for one. Resetting one is a
person's judgement that another person is who they say they are, and a token that could do it would put every
`act` token one password away from that person's account. The dashboard's `/settings/security` and
`machinator user reset-two-factor` are the only doors. The tool count SHALL stay as the catalogue requirement
states it.

#### Scenario: No tool resets a second factor
- **WHEN** the tool catalogue is searched for a way to reset, disable or read a person's second factor
- **THEN** no such tool exists

#### Scenario: A token is refused by the service
- **WHEN** a principal that is a token, whatever its scopes, reaches the service's reset
- **THEN** the service refuses it
