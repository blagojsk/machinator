## MODIFIED Requirements

### Requirement: incident_summary assembles everything known about one host or check

`incident_summary` SHALL take exactly one of a host or a check — by id or by name — and `since` in the same syntax
as `/api/events`, default `1h`, and SHALL assemble the subject (`kind`, `id`, `name`), the window (`from`, `to`),
every event naming it as host or as subject in the window, and, for a host only: its `cpu_percent`,
`memory_percent`, `disk_max_percent` and `load1` each as `{min, max, avg}` over the window from whichever tier it
selects (named in `tier`), its failed units, its down containers, and the trailing 50 lines of each failed unit's
and each down container's log, at most 5 subjects, through the same command path a `unit_logs`/`container_logs`
call uses, bounded by the logs command timeout.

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
