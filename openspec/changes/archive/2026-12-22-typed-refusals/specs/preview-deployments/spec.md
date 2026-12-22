## ADDED Requirements

### Requirement: A poll error shows no cause
`poll_error` SHALL carry the text of a refusal or a provider outage, as the `api` spec defines them. For any other
failure it SHALL say in fixed words that the poll failed, and the hub MUST log the cause.

#### Scenario: GitHub cannot be reached
- **WHEN** a poll cannot connect to GitHub
- **THEN** `poll_error` says so without the address or the transport's error, and the hub logs both
