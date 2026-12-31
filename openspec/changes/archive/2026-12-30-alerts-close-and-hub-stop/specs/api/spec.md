## ADDED Requirements

### Requirement: Alert routes

The API SHALL serve:

| Route | Scope | Returns |
| --- | --- | --- |
| `GET /api/alerts` | read | `[Alert]`, the open ones, oldest first, `[]` when none |
| `POST /api/alerts/{id}/close` | act | the closed `Alert` (200) |

An `Alert` SHALL carry `id`, `kind`, `host_id` (empty for an alert that belongs to no host), `subject`, `severity`,
`message`, `opened_at`, `resolved_at` (`null` while it is open) and `held_by` (the id of the snooze that held its
opening notification, empty when none did). A close SHALL take no body. It SHALL answer 409 with the refusal's text
while the alert's problem is still there, the hub cannot tell yet, or the alert waits on a decision, 404 for an id that
is not the organization's, and the alert as it is for one already resolved. See the `hub` requirement "An open alert is
closed by hand only once its problem is gone".

#### Scenario: Without act
- **WHEN** a read-only token posts to `/api/alerts/7/close`
- **THEN** it answers 403 and the alert stays open

#### Scenario: The problem is still there
- **WHEN** the alert is a `check_down` whose check still fails
- **THEN** the close answers 409 with an `error` that starts with `the problem is still there`

#### Scenario: Another organization's alert
- **WHEN** a token closes an alert of another organization
- **THEN** it answers 404 and that alert stays open
