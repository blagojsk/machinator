## ADDED Requirements

### Requirement: Snooze routes

The API SHALL serve:

| Route | Scope | Returns |
| --- | --- | --- |
| `GET /api/snoozes` | read | `[Snooze]`, active ones first, then those that ended in the last seven days, `[]` when none |
| `POST /api/snoozes` | act | the created `Snooze` (201) |
| `DELETE /api/snoozes/{id}` | act | 204; the alerts it held are decided again |

The body of `POST /api/snoozes` SHALL carry `level` (`org`, `host` or `subject`), `host` (an id or a name; for
`host`, and for `subject` except a check), `subject` (for `subject`), `mode` (`snooze` or `unsnooze`, default
`snooze`), `until` (RFC 3339) or `for` (a Go duration), `reason` and `min_severity` (`warning` or
`critical`; `info` is refused, since it would hold nothing); exactly one of `until` and `for` is required.

A `Snooze` SHALL carry `id`, `level`, `host_id`, `subject`, `mode`, `until`, `reason`, `min_severity`, `created_by`,
`created_at`, `active` and `held`: the open alerts it currently holds, each with `kind`, `host_id`, `subject`,
`severity` and `opened_at`, and `[]` when it holds none. A snooze of another organization SHALL answer 404.

#### Scenario: Without act
- **WHEN** a read-only token posts to `/api/snoozes`
- **THEN** it answers 403 and nothing is stored

#### Scenario: A snooze lists what it holds
- **WHEN** `GET /api/snoozes` is read while a host snooze holds an open `unit_failed` alert
- **THEN** that snooze's `held` carries the alert's `kind`, `host_id`, `subject`, `severity` and `opened_at`
