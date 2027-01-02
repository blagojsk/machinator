## ADDED Requirements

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

## REMOVED Requirements

### Requirement: A threshold alert rule names a metric, a comparison and a threshold

**Reason**: engines are gone, and with them the rules on their metrics.

**Migration**: "A threshold alert rule names a host metric, a comparison and a threshold" takes its place.

### Requirement: A runbook is a plan with a closed step vocabulary

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A plan is frozen while a run of it is outstanding

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Approval of a runbook run is a person's act

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A step's need for approval defaults to true

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A run needing approval is pending_approval and raises one alert per runbook

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. At its start the hub marks every run that was under way or waited `failed` and
resolves its alert; see the `monitor-only` spec.

### Requirement: An approved run is claimed once and its steps stop at the first failure

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A hub restart fails every run that was in flight

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. At its start the hub marks every run that was under way or waited `failed` and
resolves its alert; see the `monitor-only` spec.

### Requirement: Runbooks are managed through the API, MCP, the CLI and the dashboard

**Reason**: machinator only monitors; runbooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.
