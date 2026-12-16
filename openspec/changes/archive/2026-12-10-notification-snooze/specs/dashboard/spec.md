## MODIFIED Requirements

### Requirement: The event log and checks pages are read-only listings

The event log (`/events`) SHALL list events. The checks page (`/checks`) SHALL also list every threshold alert
rule, read-only — see the ai-operations spec; there is no editor for alert rules in the dashboard.
The event log page SHALL also list the organization's active
snoozes above the events, read-only, each with its level, host, subject, mode, `until`, `reason`, `min_severity` and
who set it, and under each the alerts it currently holds; adding and removing a snooze is the CLI's, the API's and
MCP's, as with channels.

#### Scenario: The event log page shows a snooze and what it holds
- **WHEN** an active host snooze holds an open `unit_failed` alert and the event log page renders
- **THEN** it lists that snooze with the held alert under it and has no add or remove control

#### Scenario: The checks page lists alert rules read-only
- **WHEN** the checks page renders
- **THEN** it lists every threshold alert rule with no edit control
