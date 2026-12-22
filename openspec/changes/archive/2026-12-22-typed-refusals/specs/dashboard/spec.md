## ADDED Requirements

### Requirement: A form shows a refusal and never the cause of a failure
The cloud provision form and the status page forms SHALL redraw with the text of a refusal, answering 400, or 502 for
a provider outage, as the `api` spec defines them. Any other failure SHALL answer 500 `internal error` and MUST be
logged with its cause.

#### Scenario: A refused submission
- **WHEN** a status page is saved without a title
- **THEN** the editor is drawn again with a text that says the title is missing

#### Scenario: A failing store
- **WHEN** the database fails while a status page is being saved
- **THEN** the dashboard answers 500 `internal error` and logs the cause
