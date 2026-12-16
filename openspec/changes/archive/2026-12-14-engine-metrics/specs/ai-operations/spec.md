## MODIFIED Requirements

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
