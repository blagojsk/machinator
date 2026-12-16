## ADDED Requirements

### Requirement: Certificate events are raised on a change of state

On each report that carries `certificates`, the hub SHALL classify every entry as `invalid` when its `error` is set or
its `not_after` is in the past, `expiring` when its `not_after` is less than `MACHINATOR_HUB_CERT_WARN` (default
`336h`) away, and `ok` otherwise, and SHALL emit events only when the state of an (organization, host, name) changes,
as this table says (`E` an open `cert_expiring` alert, `I` an open `cert_invalid` alert):

| From | To | Events |
|---|---|---|
| `ok` | `expiring` | `cert_expiring` (warning) |
| `ok` | `invalid` | `cert_invalid` (critical) |
| `expiring` | `ok` | `cert_renewed` (info) |
| `expiring` | `invalid` | `cert_invalid`; E stays open |
| `invalid` | `ok` | `cert_valid` (info), then `cert_renewed` if E is open |
| `invalid` | `expiring` | `cert_valid`, then `cert_expiring` if E is not open |

The message of `cert_expiring` SHALL give the time left in whole days, or in whole hours once under a day.
`cert_renewed` SHALL resolve `cert_expiring`, and `cert_valid` SHALL resolve `cert_invalid`. The state SHALL be held
in memory and SHALL advance only after every event of the change was stored; on a host's first report after the hub
starts it SHALL be seeded from the organization's open `cert_expiring` and `cert_invalid` alerts for that host. A
name with state that a report carrying `certificates` no longer lists SHALL have each of its open alerts resolved by
its resolving event and be forgotten. A report without `certificates` SHALL leave every state and alert as it is.

#### Scenario: A certificate nears expiry
- **WHEN** a host reports `shop.example.com` with 13 days left and the warn window is `336h`
- **THEN** the hub emits one `cert_expiring` for that host and name, and the next reports emit nothing

#### Scenario: Renewal
- **WHEN** the next lookup reports the same name with 89 days left
- **THEN** the hub emits `cert_renewed` and the `cert_expiring` alert resolves

#### Scenario: Expiry escalates
- **WHEN** a certificate with an open `cert_expiring` alert is reported with an `error`
- **THEN** the hub emits `cert_invalid`, which notifies, and the `cert_expiring` alert stays open

#### Scenario: Renewed after it expired
- **WHEN** that certificate is then reported valid for 89 days
- **THEN** the hub emits `cert_valid` and `cert_renewed`, and both alerts resolve

#### Scenario: Expired between two lookups
- **WHEN** a cached verified result's `not_after` passes before the next lookup
- **THEN** the hub classifies it `invalid` and emits `cert_invalid`

#### Scenario: An entry is removed from the list
- **WHEN** a host with an open `cert_invalid` for `old.example.net` reports `certificates` without that name
- **THEN** the hub emits `cert_valid` for it, whose message says the name is no longer watched and not that it is valid
  again, and the alert resolves

#### Scenario: A hub restart
- **WHEN** the hub restarts while a `cert_invalid` alert is open and the next report shows the certificate valid
- **THEN** the hub emits `cert_valid` and the alert resolves

#### Scenario: A hub restart with an expiring certificate
- **WHEN** the hub restarts while a `cert_expiring` alert is open and the next report shows the certificate still
  inside the window
- **THEN** the hub emits nothing, and a later report showing it renewed emits `cert_renewed`

#### Scenario: An event cannot be stored
- **WHEN** the store refuses a certificate event
- **THEN** the state does not advance and the next report tries the same change again
