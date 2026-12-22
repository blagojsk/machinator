## ADDED Requirements

### Requirement: A tool shows a refusal and never the cause of a failure
A refusal or a provider outage, as the `api` spec defines them, and any other error meant for the caller SHALL be a
tool error carrying its text. Any other failure SHALL be a protocol error that says `internal error`, or which of the
two secrets-key failures it was, and MUST be logged with its cause.

#### Scenario: A refused value
- **WHEN** `create_channel` names a kind that does not exist
- **THEN** the tool answers a tool error that names the kind

#### Scenario: A failing store
- **WHEN** the database fails while a tool is writing
- **THEN** the call fails with `internal error` and the hub logs the cause
