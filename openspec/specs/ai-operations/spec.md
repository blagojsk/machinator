# AI operations

## Purpose

Three fleet-wide reads and threshold alert rules let an AI operator answer a fleet-wide question and be told when a
metric crosses a line, over `Service`, the API and MCP alike, so a tool cannot see or do anything the API would not.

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

### Requirement: A threshold alert rule names a host metric, a comparison and a threshold

An `alert_rule` SHALL name a metric, a comparison (`gt` or `lt`), a threshold, how long the condition must hold
before it fires (`for_seconds`; 0 fires on the first breach), a severity, and either one host or none, meaning
every host in the organization.

The metric SHALL be one of the four host metrics: `cpu_percent`, `memory_percent`, `disk_max_percent` or `load1`. It
SHALL be checked in Go, by one function in `internal/model` every door and the store call, and any other SHALL be
refused as an unknown metric, one of an engine included. The check constraint on `alert_rules.metric` still lists the
ten engine metrics, so a rule an earlier release stored on one stays stored: it SHALL be listed and removable, and
SHALL neither fire nor keep another rule from being evaluated.

#### Scenario: for_seconds of 0
- **WHEN** an alert rule's `for_seconds` is 0
- **THEN** it fires on the first breach

#### Scenario: No host named
- **WHEN** an alert rule names no host
- **THEN** it covers every host in the organization

#### Scenario: A new rule names an engine metric
- **WHEN** an alert rule is created naming `postgresql.connections_used`
- **THEN** it is refused as an unknown metric, and nothing is stored
