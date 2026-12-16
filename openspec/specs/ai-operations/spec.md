# AI operations

## Purpose

Three fleet-wide reads, threshold alert rules and runbooks let an AI operator answer a fleet-wide question and
carry out a written-down plan, over `Service`, the API and MCP alike, so a tool cannot see or do anything the API
would not. Approval of a runbook run stays a person's act.

## Requirements

### Requirement: Fleet-wide reads answer identically over Service, the API and MCP

`fleet_overview`, `incident_summary` and `anomalies` SHALL each answer a fleet-wide question in one call, over
`Service`, the API and MCP alike, so an MCP tool cannot see anything the corresponding API endpoint would not.

#### Scenario: The same read answers the same way through the API and through MCP
- **WHEN** `fleet_overview`, `incident_summary` or `anomalies` is called through its API endpoint or through its
  MCP tool
- **THEN** both answer with data assembled by the same `Service` method

### Requirement: fleet_overview is the whole fleet at a glance

`fleet_overview` SHALL answer with `generated_at`, one row per host — `id`, `name`, `status` (`"online"` or
`"offline"`), `cpu_percent`, `memory_percent`, `disk_max_percent` (the highest percentage any one mount, root
included, is full at), `load1`, `units_failed`, `containers_down` and `last_seen`, all zero for a host that has not
reported yet — the checks currently failing with `since` (an open alert's own `opened_at` when one is open, the
latest probe's own time otherwise), event counts by severity over the last hour, and totals: hosts, online,
offline. Empty lists SHALL be `[]`.

#### Scenario: A host that has not reported yet
- **WHEN** `fleet_overview` includes a host that has not reported yet
- **THEN** its `cpu_percent`, `memory_percent`, `disk_max_percent`, `load1`, `units_failed`, `containers_down` and
  `last_seen` are all zero

#### Scenario: No checks are failing
- **WHEN** no check is currently failing
- **THEN** `fleet_overview`'s list of failing checks is `[]`

### Requirement: incident_summary assembles everything known about one host or check

`incident_summary` SHALL take exactly one of a host or a check — by id or by name — and `since` in the same syntax
as `/api/events`, default `1h`, and SHALL assemble the subject (`kind`, `id`, `name`), the window (`from`, `to`),
every event naming it as host or as subject in the window, and, for a host only: its `cpu_percent`,
`memory_percent`, `disk_max_percent` and `load1` each as `{min, max, avg}` over the window from whichever tier it
selects (named in `tier`), its failed units, its down containers, and the trailing 50 lines of each failed unit's
and each down container's log, at most 5 subjects, through the same command path a `unit_logs`/`container_logs`
call uses, bounded by the logs command timeout; a container the caller's project reach does not include is skipped,
and a container with no project is read only by a caller who reaches every project.

For a host it SHALL also carry `applications`: one entry per application and discovered application on that host,
each as `{name, environment, health}` — its name, its environment's name or the empty string where it has
none, and its derived `health` — sorted by name; see the `application-health` spec. This is the one line of an
incident answer that says which deployed thing is affected rather than which container is, and it is assembled
from the snapshot the rest of the answer already reads, so it costs no further command to the host.
`applications` SHALL be `[]`, never `null`, for a host with none, and SHALL be absent for a check exactly as
every other host-only field is.

#### Scenario: The host is not polling
- **WHEN** the host `incident_summary` is asked about is not polling — checked before any command is attempted, and
  again if it stops answering mid-fetch
- **THEN** it answers `logs_available: false` and `logs: []`, never a 503

#### Scenario: The subject is a check
- **WHEN** `incident_summary` is asked about a check rather than a host
- **THEN** the answer carries no metrics key at all, and empty, non-nil lists for the host-only fields

#### Scenario: A host runs applications
- **WHEN** `incident_summary` is asked about a host that runs applications
- **THEN** the answer carries one `applications` entry per application and discovered application on it, each with
  its derived health

#### Scenario: A host runs nothing that groups into an application
- **WHEN** `incident_summary` is asked about a host with no applications and no discovered applications
- **THEN** `applications` is `[]`, never `null`

### Requirement: anomalies compares recent behavior against each metric's own baseline

`anomalies` SHALL take an optional host (all hosts when omitted) and `since` (default `1h`) and, for each host and
each of `cpu_percent`, `memory_percent`, `disk_max_percent` and `load1`, SHALL compare the mean over the window
against the mean and standard deviation of that metric's hourly rollups over the preceding 7 days — skipping a
metric with fewer than 24 hourly points, or with a standard deviation of zero, since neither gives a z-score
anything to mean. Every metric at least 3 standard deviations from its own baseline SHALL be reported as `{host,
metric, current, baseline_mean, baseline_stddev, z}`, sorted by `|z|` descending; `[]` when nothing crosses it.

`disk_max_percent` is the one metric with no column of its own — derived in one small store method,
`OrgStore.DiskMaxPercentSeries`, from the highest percentage any mount was full at, at every instant the tier
holds — the other three read the same rollup `Samples` a metrics endpoint already uses; everything past that is
arithmetic in Go.

#### Scenario: A metric has fewer than 24 hourly baseline points
- **WHEN** a metric has fewer than 24 hourly rollup points over the preceding 7 days
- **THEN** it is skipped rather than reported

#### Scenario: A metric's baseline standard deviation is zero
- **WHEN** a metric's baseline standard deviation over the preceding 7 days is zero
- **THEN** it is skipped rather than reported

#### Scenario: Nothing crosses the threshold
- **WHEN** no metric is at least 3 standard deviations from its own baseline
- **THEN** `anomalies` answers `[]`

### Requirement: A threshold alert rule names a metric, a comparison and a threshold

An `alert_rule` SHALL name a metric, a comparison (`gt` or `lt`), a threshold, how long the condition must hold
before it fires (`for_seconds`; 0 fires on the first breach), a severity, and either one host or none, meaning
every host in the organization.

The metric SHALL be one of the four host metrics — `cpu_percent`, `memory_percent`, `disk_max_percent` or
`load1` — or one of the engine metrics, each spelled as its engine and its field joined by a dot:
`postgresql.connections_used`, `postgresql.connections_used_percent`, `postgresql.database_bytes`,
`postgresql.cache_hit_ratio`, `postgresql.replication_lag_seconds`, `postgresql.longest_query_seconds`,
`nginx.active_connections`, `nginx.reading`, `nginx.writing` and `nginx.waiting` — see the `engine-metrics`
spec for what each one is. `postgresql.connections_used_percent` is the one that is not a stored column:
it is `connections_used` over `connections_max`, computed on read, because a threshold on a connection pool is
a fraction of it and nobody wants to restate the maximum in every rule.

A rule's metric SHALL be checked in Go, by one function in `internal/model` every door and the store call.
`alert_rules.metric` also carries a check constraint written when there were four metrics
(`016_alert_rules.sql`); migration `032_engine_metrics.sql` SHALL replace it with one listing the fourteen
names above, since a rule naming an engine metric cannot otherwise be stored.

A cumulative counter SHALL NOT be nameable by a rule. `postgresql.xact_commit`, `postgresql.xact_rollback`,
`nginx.accepted`, `nginx.handled` and `nginx.requests` count since the engine started, so a threshold on one
fires once and never clears; a rule wanting a rate is asking for something this capability does not have yet.

An engine metric SHALL be compared against the latest sample of every engine target of that kind on every
host the rule covers, and a host with no such target SHALL be skipped rather than treated as breaching. A host
with several targets of one kind SHALL be compared on the one that breaches furthest, and the `rule_fired`
event's message SHALL name that target — `alert_rule_state` stays one row per rule and host, so which target
it was belongs in the message and not in a second row. A sample whose `present` is false SHALL be skipped
exactly as a missing one is: an engine that is not answering is not an engine below a threshold. So SHALL a latest
sample older than the host's own latest sample by more than the silence that makes a host offline (the hub's
offline threshold, 60 seconds unless configured; both are stamped by the agent's clock, so its skew from the hub's
does not matter), and any engine sample of a host with no host sample: a target that stopped being sampled is judged
on nothing, so it neither fires nor clears. A
`postgresql.cache_hit_ratio` sample with no ratio is not evaluated either.

#### Scenario: for_seconds of 0
- **WHEN** an alert rule's `for_seconds` is 0
- **THEN** it fires on the first breach

#### Scenario: No host named
- **WHEN** an alert rule names no host
- **THEN** it covers every host in the organization

#### Scenario: A rule names an engine metric on a host without that engine
- **WHEN** a rule naming a `postgresql.` metric covers a host with no `postgresql` target
- **THEN** that host is skipped rather than counted as breaching

#### Scenario: A host has two targets of one engine
- **WHEN** a rule naming an engine metric covers a host with two targets of that engine and one breaches
- **THEN** the rule fires once for that host, and the `rule_fired` message names the target that breached

#### Scenario: A rule names a cumulative counter
- **WHEN** an alert rule is created naming `postgresql.xact_commit` or `nginx.requests`
- **THEN** it is refused, since a counter that only rises would fire once and never clear

### Requirement: Threshold alert rules are evaluated on a 30-second ticker, exactly once per transition

A ticker in the hub, every 30 seconds, SHALL reload every enabled rule across organizations — the same shape the
uptime checker's own reload takes — and, per organization through its own scoped handle, SHALL compare each rule
against the latest sample of every host it covers. Once the comparison has held for `for_seconds`, it SHALL emit
`rule_fired` (the rule's own severity, subject the rule's name, host the one that breached) exactly once; once the
condition stops holding it SHALL emit `rule_cleared` (`info`) exactly once.

`alert_rule_state` (`org_id`, `rule_id`, `host_id`, `breached_since`, `fired`) is what makes both "exactly once"
true across a hub restart: a row exists only while a breach is open, and is deleted the moment it clears rather
than updated in place, so the next breach starts fresh. `rule_fired` and `rule_cleared` are the newest pair in
alerting's own `(kind, host, subject)` bookkeeping — see the hub spec — and nothing else about alerting changes for
them: the first `rule_fired` opens an alert and notifies, repeats are silent, the matching `rule_cleared` resolves
it.

#### Scenario: A breach holds for less than for_seconds
- **WHEN** a rule's condition stops holding before `for_seconds` has elapsed
- **THEN** no `rule_fired` event is emitted

#### Scenario: Deleting a rule while it is firing
- **WHEN** an alert rule is deleted while it is firing
- **THEN** `rule_cleared` is emitted for every host it fired on before the rule row, and its `alert_rule_state`
  rows cascading with it, are removed
- **AND** this is deliberate: the delete would otherwise be the one way a `rule_fired` never resolves

### Requirement: Threshold alert rules are managed through the API, MCP and the CLI

Alert rules SHALL be managed through `GET/POST /api/alert-rules`, `GET/DELETE /api/alert-rules/{id}`,
`list_alert_rules` (read), `create_alert_rule` and `delete_alert_rule` (act, both writing an `action` event naming
the actor) over MCP, and `machinator rule add|list|remove` — see the cli spec. The checks page lists every rule
read-only; there SHALL be no editor in the dashboard, and its empty state says so, naming the API, MCP and
`mach rule add` as the ways to add one.

#### Scenario: An act token creates or deletes an alert rule
- **WHEN** a token with the `act` scope calls `create_alert_rule` or `delete_alert_rule`
- **THEN** the hub carries out the request
- **AND** it writes an `action` event naming the actor

### Requirement: A runbook is a plan with a closed step vocabulary

A runbook SHALL be a plan written down once and carried out step by step: an ordered list of the act operations the
hub already offers, each naming what it acts on. The `runbooks` table SHALL hold the plan — a name, a description
and `steps` as JSONB — and `runbook_runs` SHALL hold one execution of it: who asked, who allowed it, how far it
got, and what each executed step printed.

The step vocabulary SHALL be closed, exactly as `model.CommandKind` is: `restart_unit`, `start_unit`, `stop_unit`,
`enable_unit`, `disable_unit`, `restart_container`, `start_container`, `stop_container`, `run_cleanup`,
`deploy_application`, `rollback_application`, `run_application_task` and `update_agent`, each
carrying the targets that operation needs — a host and a unit, a host and a container, the cleanup kinds, an
application by id, one of its tasks by id or name, a version. A host SHALL be named as every other path names one,
by id or by the name it was added with; an application SHALL be named by id alone, since an application's name is
unique only inside its own environment and a plan that named one would mean two things. `model.RunbookStep.Validate`
SHALL refuse any other kind and any missing target, in the store before a plan is written and again in
`StartRunbook` before a step reaches a host, so a row edited by hand is refused rather than sanitised. A runbook
SHALL hold at most 32 steps.

The six lifecycle steps take the same targets their restart neighbours do — a host and a unit, a host and a
container — and mean exactly what the `unit-and-container-lifecycle` spec says they mean, `stop_unit` leaving an
enabled unit to come back at the next boot and `disable_unit` leaving a running one running. A plan that wants a
unit down and kept down therefore SHALL carry both steps, in that order.

A runbook is not a new capability: every step SHALL be carried out through exactly the `Service` method the API and
the tool for that operation call, so a run does what its caller could have done one call at a time — in order, and
with a record of each step.

#### Scenario: A step names a kind outside the vocabulary
- **WHEN** a runbook step names a kind that is not one of `restart_unit`, `start_unit`, `stop_unit`,
  `enable_unit`, `disable_unit`, `restart_container`, `start_container`, `stop_container`, `run_cleanup`,
  `deploy_application`, `rollback_application`, `run_application_task` or `update_agent`
- **THEN** it is refused when the plan is written and again when the run is started

#### Scenario: A row edited by hand carries a missing target
- **WHEN** a runbook row edited directly in the store is missing a target its step kind requires
- **THEN** `StartRunbook` refuses it before the step reaches a host

#### Scenario: A plan exceeds the step limit
- **WHEN** a runbook plan is written with more than 32 steps
- **THEN** it is refused

#### Scenario: A plan takes a unit down and keeps it down
- **WHEN** a runbook plan means a unit to stay down across a reboot
- **THEN** it carries a `stop_unit` step and a `disable_unit` step, since neither does the other's work

### Requirement: A plan is frozen while a run of it is outstanding

A run names its runbook rather than carrying a copy of its steps, so `PUT` and `DELETE` on a runbook — and `mach
runbook remove` — SHALL be refused with a 400 while any run of it is `pending_approval` or `running`; once the run
is decided, the plan SHALL be editable again. The guard SHALL be the store's own, inside the same transaction as
the write, so every door — the API, MCP and the command line, which writes to the database directly — inherits it.

Without this guard an act token could have a run approved and then change the steps before the hub carried them
out, and a delete could take a waiting run, and the alert saying somebody has to decide on it, away with the row:
what a person approved is what runs.

#### Scenario: Editing a runbook with an outstanding run
- **WHEN** a `PUT` or `DELETE` is sent for a runbook with a run that is `pending_approval` or `running`
- **THEN** it is refused with 400

#### Scenario: The outstanding run is decided
- **WHEN** every outstanding run of a runbook has been approved, rejected, succeeded or failed
- **THEN** `PUT` and `DELETE` on the runbook are accepted again

### Requirement: Approval of a runbook run is a person's act

`Service.ApproveRun` and `RejectRun` SHALL refuse an API token outright, whatever scopes it carries — there is no
scope that would grant it — and SHALL require a signed-in user whose role is operator, admin or owner. The gate
exists so that an AI operator cannot approve its own plan; a person can, through the dashboard or `mach runbook
approve`. `POST /api/runbook-runs/{id}/approve` exists so that a token asking is told 403 rather than left
guessing — it sits behind the read door like any other authenticated route, and the refusal comes from `Service`,
not from a scope it could be granted — and there is deliberately no approve tool over MCP.

#### Scenario: An API token calls approve or reject
- **WHEN** an API token, whatever its scopes, calls `ApproveRun` or `RejectRun`
- **THEN** it is refused

#### Scenario: A signed-in viewer calls approve or reject
- **WHEN** a signed-in user whose role is viewer calls `ApproveRun` or `RejectRun`
- **THEN** it is refused, since only operator, admin or owner may approve or reject

### Requirement: A step's need for approval defaults to true

`needs_approval` belongs to the step, and it SHALL be true unless that step says otherwise: a plan that never
mentioned approval SHALL ask for it, which is why `model.RunbookStep` decodes the missing key as true rather than
Go's zero value. The key SHALL always be written back, so what is stored says which it is; it is not `omitempty`,
because a step that opted out would otherwise lose that on the way to the database and be gated again on the way
back. Over MCP it SHALL be a required property of every step — the SDK derives that from the same tag — so a plan a
model writes states, step by step, whether a person has to see it. A plan where no step needs approval SHALL be
approved by the call that asked for it and start at once: what it does, its caller could have done one act call at
a time under the same scope.

#### Scenario: A step omits needs_approval
- **WHEN** a runbook step's JSON omits `needs_approval`
- **THEN** it decodes as `true`

#### Scenario: Every step opts out of approval
- **WHEN** a runbook's every step sets `needs_approval` to `false`
- **THEN** the run is approved by the call that started it and begins at once

### Requirement: A run needing approval is pending_approval and raises one alert per runbook

A run of a plan where any step needs approval SHALL be `pending_approval` and SHALL leave a `runbook_pending` event
— warning; the runbook's name as the subject, the requester and the steps in the message — through the same sink
alerting reads.

`runbook_pending` and `runbook_decided` are a pair in alerting's own `(kind, host, subject)` bookkeeping, the way
`rule_fired` and `rule_cleared` are: the first opens an alert and notifies whoever a route matches, repeats are
silent, and the `runbook_decided` an approval or a rejection writes resolves it. The alert is per runbook and not
per run, since the subject is the plan's name — two runs of one plan waiting at once are one alert, and the first
decision clears it. A decision therefore leaves two events: the `action` that records who made it, and this one,
which stops the channels being told that somebody still has to decide.

#### Scenario: Two runs of the same runbook are both waiting
- **WHEN** two runs of the same runbook are both `pending_approval` at once
- **THEN** they raise one alert, not two
- **AND** the first decision on either run clears it

#### Scenario: A run is approved or rejected
- **WHEN** a pending run is approved or rejected
- **THEN** two events are written: an `action` event naming who decided, and a `runbook_decided` event

### Requirement: An approved run is claimed once and its steps stop at the first failure

`pending_approval` is the queue as well as the state. Approving SHALL record `approved_by` and nothing else; the
hub SHALL claim the row into `running` — a compare-and-swap on the status, so one approval is one run and two hubs
never carry out the same one — and SHALL work through the steps on a goroutine of its own, appending each step's
result and stopping at the first failure. `runbook_succeeded` (info) or `runbook_failed` (warning, naming the step
it stopped at) SHALL end it; neither is in the alerting vocabulary, for the reason a deploy's and a task's are
not — see the deploys and scheduled-tasks specs. The dispatch ticker that
picks up a deploy the management CLI queued SHALL pick up a run the CLI approved the same way, within five seconds.
A `deploy_application` step SHALL be the one that waits on a row rather than on a command: a deploy answers before
the work starts, and the step after it must not run against an application still being replaced.

A step of the three application kinds — `run_application_task`, `deploy_application` and `rollback_application` —
SHALL record its outcome and no output: `task <name> of <application> succeeded` or `failed`, and `deployment <n>
on <host> failed`, with no line of the task's output or the deployment's log, since a run is read by every member
and what an application printed belongs to its project. The output of a task is kept on the task as `last_output`
(see the `scheduled-tasks` spec) and a deployment's log on the deployment. A step of any other kind is host-level
and SHALL keep the output of Docker or systemd that it records.

#### Scenario: A task step records no output
- **WHEN** a `run_application_task` step of a run succeeds and the task printed text
- **THEN** the step's result says `task <name> of <application> succeeded` and its output is empty

#### Scenario: A step fails
- **WHEN** a step in a running runbook fails
- **THEN** the run stops at that step
- **AND** `runbook_failed` is written naming the step it stopped at

#### Scenario: Every step succeeds
- **WHEN** every step in a running runbook succeeds
- **THEN** `runbook_succeeded` is written

#### Scenario: Two hubs race to claim an approved run
- **WHEN** two hubs both attempt to claim the same `pending_approval` run
- **THEN** the compare-and-swap on its status lets exactly one of them carry it out

### Requirement: A hub restart fails every run that was in flight

A run is carried out by one hub's goroutine, so a row still `running` when a hub starts SHALL be treated as one a
stopped hub left behind that nothing is coming to finish: a startup sweep SHALL end each with `runbook_failed`
naming the step it had reached. The store SHALL answer in bounded batches and the sweep SHALL ask again until one
comes back empty, so a hub that stopped carrying out hundreds of runs leaves none behind; a run whose plan cannot
be read SHALL be ended anyway rather than skipped, since skipping is the one thing that could make that loop ask
for the same row for ever.

This is the one place runbooks assume a single hub per database, and it is deliberate — a deployment's reaper waits
out the deploy timeout before claiming a row is abandoned, and a run, whose length is the sum of its steps, has no
such bound to wait out.

#### Scenario: A hub restarts with runs still marked running
- **WHEN** a hub starts and finds a run still marked `running`
- **THEN** its startup sweep ends it with `runbook_failed`, naming the step it had reached

#### Scenario: A run's plan cannot be read
- **WHEN** the startup sweep finds a `running` row whose plan cannot be read
- **THEN** the run is ended anyway rather than skipped

### Requirement: Runbooks are managed through the API, MCP, the CLI and the dashboard

Runbooks SHALL be managed through `GET/POST /api/runbooks`, `GET/PUT/DELETE /api/runbooks/{id}`, `POST
/api/runbooks/{id}/run`, `GET /api/runbook-runs` and `GET /api/runbook-runs/{id}`; `list_runbooks` and
`get_runbook_run` (read), `create_runbook` and `start_runbook` (act) over MCP; `machinator
runbook add|list|show|remove|run|runs` and `machinator runbook approve|reject` — see the cli spec — and the
`/runbooks` page, which is where a person reads a plan and allows it — see the dashboard spec.

#### Scenario: A person reads and allows a plan from the dashboard
- **WHEN** a runbook run is waiting for a decision
- **THEN** a person reads the plan and allows or refuses it from the `/runbooks` page or `machinator runbook
  approve|reject`, never over the API or MCP
