## ADDED Requirements

### Requirement: A refusal shows only its own text, and no answer shows the cause of a failure
A route whose request can be refused SHALL answer a refusal of the caller's input with 400, unless the refusal has a
status of its own. A provider's rate limit or server failure, which is a 429 or a 5xx from a cloud provider, a tunnel
provider or GitHub, SHALL answer 502 naming the provider's status, and so SHALL a tunnel provider's answer that cannot
be read. Any other error that has no status of its own MUST answer 500 with `{"error": "internal error"}` and MUST be
logged with its cause. A refusal says what is wrong with the request or what a provider answered: it MUST NOT carry the
cause of a failure or a token. The contract is the status and these rules. The wording of a refusal is not part of it
and MAY change.

#### Scenario: A refused value
- **WHEN** a database is created with a `public_port` that is not a port
- **THEN** the hub answers 400 with a text that names the value

#### Scenario: A name already taken
- **WHEN** a project is renamed to the name of another project
- **THEN** the hub answers 400 with a text that names the taken name, and nothing of the database's error

#### Scenario: A provider outage
- **WHEN** a tunnel is attached and the tunnel provider answers 503
- **THEN** the hub answers 502 with a text that names the provider and its status

#### Scenario: A failure that is not the caller's
- **WHEN** the database fails while a channel is being created
- **THEN** the hub answers 500 `internal error` and logs the cause
