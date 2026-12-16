# Scheduled tasks

## Purpose

A scheduled task is a command an operator wrote down as part of an application, run inside that application's own
container on a schedule the hub sweeps for. This capability covers why that is a different shape of authority
from the arbitrary-command endpoint CUT elsewhere in the record, how a due task is claimed and run exactly once,
and what each run produces.

## Requirements

### Requirement: A task is a stored command, and the command it runs names only the task's id

A **task** SHALL be a command an operator wrote down as part of an application, run inside that application's own
container. `application_tasks` SHALL hold one row per task — id, organization, application, name, service,
`argv TEXT[]`, schedule, enabled, `last_run_at`, `last_status` — and one command kind, `run_application_task`,
SHALL run one. **The command's target SHALL be the task's id**: the argv reaches an agent because the hub read it
out of the row that id names, never because a request carried one.

#### Scenario: A task is run
- **WHEN** `run_application_task` is dispatched for a task
- **THEN** the command carries only the task's id, and the agent's argv comes from the row the hub read for that
  id, not from anything the request carried

### Requirement: A task is not the arbitrary-command endpoint the closed vocabulary refuses

The closed command vocabulary — see the `architecture` spec, where refusing `run_command` is a decision on record
— rules out a tool or endpoint that takes a command and runs it, because it would turn any leaked token into a
shell on every host. A task SHALL be the opposite shape at every point: what may run SHALL be
decided when the task is written down, not when it is called; `run_application_task` SHALL take a task and have
nowhere to put a command; what runs SHALL be inside the application's container and never on the host; and
`list_application_tasks` SHALL show every task's argv, so what may be run is a list anyone with the read scope can
read. The boundary SHALL still be the `act` scope — which already lets a token replace an application's `source`
and deploy it — so this SHALL add a named, listed, audited capability rather than a new class of authority. There
SHALL deliberately be no tool that defines a task: writing down what may run inside an application is authoring
part of that application, which a person does through the API, the CLI or the dashboard, and an AI operator runs
what is already written down.

#### Scenario: An AI operator wants to run an arbitrary command
- **WHEN** an AI operator holds a token with the `act` scope and wants to run a command that is not a task
- **THEN** no tool or endpoint accepts an arbitrary command; it can only run a task that was already written down
  through the API, the CLI or the dashboard

#### Scenario: Any reader can see what a task would run
- **WHEN** a caller with the read scope calls `list_application_tasks`
- **THEN** it shows every task's argv, so what may be run is always a list that reader can see

### Requirement: A task's argv is an array, bounded and refused rather than split

`argv` SHALL be `TEXT[]` and never one string, because a string would have to be split by something, and whatever
split it would be a shell nobody meant to run. A first element that would read as a flag, an empty element, and
an element carrying a newline or a NUL SHALL be refused, and an argv of more than 64 elements SHALL be refused.

#### Scenario: A task's first argument looks like a flag
- **WHEN** a task's argv's first element would read as a flag
- **THEN** it is refused

#### Scenario: A task's argv exceeds the element limit
- **WHEN** a task's argv carries more than 64 elements
- **THEN** it is refused

### Requirement: A schedule is `every <n>m`, `every <n>h` or `daily at HH:MM` in UTC, due one interval later

A schedule SHALL be `every <n>m`, `every <n>h` or `daily at HH:MM` in **UTC**, read by `model.ParseSchedule` and
nothing else. The shortest interval SHALL be a minute, which is how often the sweep runs. A task SHALL become due
one whole interval after its last run — or after it was created, so writing down a nightly migration does not run
one on the spot.

#### Scenario: A task is created with a nightly schedule
- **WHEN** a task with schedule `daily at 02:00` is created
- **THEN** it does not run immediately; it becomes due one whole interval after creation

#### Scenario: A schedule shorter than a minute
- **WHEN** a schedule names an interval shorter than one minute
- **THEN** it is refused, because the shortest interval is a minute, matching the sweep's own frequency

### Requirement: A due task is claimed by a compare-and-swap on `last_run_at`, never started twice

The claim SHALL be a compare-and-swap on `last_run_at`: the update matches the value the sweep read. A task
taking longer than its own interval SHALL therefore never be started twice, by the next sweep or by a second hub,
and each due task SHALL run on a goroutine of its own so the sweep is never the thing waiting for one.

#### Scenario: A task runs longer than its own interval
- **WHEN** a task is still running when its next interval elapses
- **THEN** the next sweep's compare-and-swap on `last_run_at` does not match, and the task is not started a
  second time

#### Scenario: Two hubs sweep at once
- **WHEN** two hub processes sweep for due tasks at the same time
- **THEN** the compare-and-swap on `last_run_at` lets only one of them claim and start a given due task

### Requirement: A task runs on exactly one host, the first the application names that is reporting

A task SHALL run on one host — the first the application names that is reporting — because doing an application's
own job once per host is doing it twice, and the event names which host ran it. An application on no hosts SHALL
answer 400, one whose hosts are all silent SHALL answer 503, and the task SHALL stay due rather than being marked
as having run.

#### Scenario: An application has no hosts
- **WHEN** a task's application names no hosts
- **THEN** the run answers 400

#### Scenario: Every host of the application is silent
- **WHEN** a task's application names hosts that are all silent
- **THEN** the run answers 503, and the task stays due rather than being marked as having run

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

### Requirement: A task runs inside the application's container via `docker compose exec`

The agent SHALL run
`docker compose -p <project> -f <compose file> [-f the settings override] exec -T <service> <argv…>` in the
checkout the deploy left, from `internal/deploy`. An application never deployed on that host SHALL have no
compose project to reach into, and the result SHALL say so. `-T` SHALL be used because there is no terminal on
either end of it. A service left empty SHALL mean the application's own name, which is the one service an `image`
application has.

#### Scenario: A task's application was never deployed on the chosen host
- **WHEN** a task's host has never had the application deployed on it
- **THEN** the run's result says there is no compose project to reach into

#### Scenario: A task names no service
- **WHEN** a task's `service` is left empty
- **THEN** it is run against the service named after the application itself

### Requirement: A task run is bounded by a fixed timeout on both the hub and the agent

The hub SHALL allow a task five minutes and the agent four, so the hub is still waiting when the agent gives up
and says why — a deploy's two bounds arranged at a smaller scale.

#### Scenario: A task's container does not respond in time
- **WHEN** a task run exceeds four minutes on the agent
- **THEN** the agent gives up and reports why, and the hub — waiting up to five minutes — is still waiting when
  it does
