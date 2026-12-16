## ADDED Requirements

### Requirement: No tool and no API route registers an agent host by name

No tool and no `/api/*` route SHALL register an agent host by name and mint its token, and this MUST NOT be an
oversight. It moves the tool count and the parity test, and is a change of its own. Until then `POST /hosts` on the
dashboard and `machinator host add` are its only doors. Cloud
provisioning (`POST /api/cloud/servers`) adds a host together with the server it creates and is not this write.
The tool count SHALL stay as the catalogue requirement states it.

#### Scenario: No tool registers an agent host
- **WHEN** the tool catalogue and the API's route table are searched for a way to register an agent host by name
- **THEN** there is none, other than cloud provisioning, which registers a host under the name of the server it
  creates
