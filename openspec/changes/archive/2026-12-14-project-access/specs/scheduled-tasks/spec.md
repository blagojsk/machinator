## MODIFIED Requirements

### Requirement: Every task run is an event bounded at 2000 characters, not an alert

Every run SHALL be an event: `task_succeeded` (info) or `task_failed` (warning), the task's name as the subject
and, in the message, the task, its application, the host and whether it succeeded — never what the task
printed, because the event log and the notifications sent from it are read by the whole organization and a
task's output belongs to its project (the `project-access` spec). What the run printed SHALL be kept on the
task itself as `last_output`, bounded at 2000 characters and replaced by the next run, and SHALL be read where
the task is read, through its project. Neither event SHALL be in the alerting vocabulary, because a task is an
act that ended and not a state that resolves itself — the same reason a deploy's two events are not. A run a
request asked for SHALL name its actor; the scheduler's own run SHALL name none, exactly as a scheduled
cleanup does.

#### Scenario: A task's output exceeds 2000 characters
- **WHEN** a task's run prints more than 2000 characters
- **THEN** the task's `last_output` is bounded at 2000 characters

#### Scenario: A task's output is on the task and not in the event
- **WHEN** a task's run prints a line and ends
- **THEN** the event's message names the task, the application, the host and the outcome, and no part of the
  line
- **AND** the task's `last_output` carries the line

#### Scenario: The scheduler itself runs a due task
- **WHEN** the scheduler's own sweep runs a due task, with no request behind it
- **THEN** the resulting event names no actor

#### Scenario: A request asks for a task run
- **WHEN** a request with an authenticated principal asks for a task to run
- **THEN** the resulting event names that principal as the actor
