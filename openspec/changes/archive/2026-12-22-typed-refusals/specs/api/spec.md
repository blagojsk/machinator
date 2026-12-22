## ADDED Requirements

### Requirement: Only a refusal of the request shows its own text; any other failure is a 500 that shows no cause
A route whose request can be refused SHALL answer a refusal of the caller's input with 400 and the refusal's own
sentence, unless the refusal has a status of its own. A refusal is an error typed as one: a sentinel, an error marked
as refused, or a cloud or tunnel provider's answer, which carries the provider's status and message and never the
request or its token. A refusal MUST NOT carry the cause of a failure. Any error that is neither a refusal nor mapped
to a status of its own MUST answer 500 with `{"error": "internal error"}` and MUST be logged with its cause.

#### Scenario: A refused value
- **WHEN** a database is created with a `public_port` of 70000
- **THEN** the hub answers 400 with `70000 is not a port`

#### Scenario: A name already taken
- **WHEN** a project is renamed to the name of another project
- **THEN** the hub answers 400 saying the project already exists, and nothing of the database's error

#### Scenario: A failure that is not the caller's
- **WHEN** the database fails while a project is being created
- **THEN** the hub answers 500 `internal error` and logs the cause
