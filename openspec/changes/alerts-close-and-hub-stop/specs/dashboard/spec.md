## ADDED Requirements

### Requirement: The alerts page lists the open alerts and closes one

`GET /alerts` SHALL list the organization's open alerts, oldest first, each with its kind, its host by name, its
subject, severity, message and the time it opened, and whether a snooze holds it, and SHALL say so when none is open.
The fleet overview's count of open alerts SHALL link to it. Each row SHALL offer a Close button to a member who may
operate, except an alert that waits on a decision. `POST /alerts/{id}/close` SHALL sit behind the operator gate every
tenant write sits behind and SHALL close the alert through `Service`, then return to the page. A refusal SHALL render
the page with the refusal's own text and 409, and an alert of another organization SHALL be the 404 page.

#### Scenario: An operator closes an alert
- **WHEN** an operator presses Close on the alert of a container that is gone
- **THEN** the page returns without that alert, and the event log names the operator

#### Scenario: The problem is still there
- **WHEN** an operator presses Close on the alert of a unit that is still failed
- **THEN** the page says `the problem is still there` and still lists the alert

#### Scenario: A viewer reads the page
- **WHEN** a member holding `viewer` opens `/alerts`
- **THEN** the alerts are listed with no Close button, and a close posted anyway is refused with 403

## MODIFIED Requirements

### Requirement: The dashboard's tenant writes arrived in a fixed order and every other page is read-only

The status pages editor is the dashboard's first write on tenant data beyond `/settings/sessions`'s one write on the
visitor's own; the deploy and database buttons are the second, the domain form is the third, the settings form and the
task's Run button are the fourth, the cloud page is the fifth, the billing page is the sixth, the runbooks page is the
seventh, the terminal is the eighth — see the web-terminal spec — the members page is the ninth, revoking a token on
`/settings/tokens` is the tenth, and closing an alert on `/alerts` is the eleventh. `/settings/security` writes no
tenant data: like `/settings/sessions`, its writes are on a person's own sign-in, and its one write on another person,
the owner's reset of a member's second factor, is on a row above tenancy and is recorded as an `action` event in the
owner's organization — see the organizations spec. Every other page SHALL be read-only, which is exactly why channels
and routes have no page either: configuring them is a write, and the CLI and the API already do it; a page for them
would only earn its place as the dashboard's write surface grows further.

#### Scenario: Channels and routes have no dashboard page
- **WHEN** an operator wants to configure a channel or a route
- **THEN** they use the CLI or the API, since the dashboard offers no page for either

#### Scenario: The security page is not a tenant write
- **WHEN** a member holding `viewer` enrols a second factor at `/settings/security`
- **THEN** the write is accepted, because it is on their own sign-in and not behind `requireOperator`
