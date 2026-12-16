## ADDED Requirements

### Requirement: The security page's writes are on a person's sign-in, and the reset has no other door but the CLI

`/settings/security` SHALL show the signed-in person whether their second factor is enabled, how many recovery
codes are unused, and whether this hub requires a second factor. Its writes SHALL be these and no others, each
through `Service`: starting and confirming an enrolment, disabling, replacing, making new recovery codes, and,
for a member holding `owner`, resetting another member's second factor. None of them is a write on tenant data
and none sits behind `requireOperator`: the first five act on the person's own sign-in whatever their role, a
`viewer` included, and the reset is gated on `owner`.

The platform operator SHALL see the page for their own second factor and no member list.

The owner's reset SHALL have no API route and no MCP tool, because `Service` refuses it to a token; the page and
`machinator user reset-two-factor` SHALL be its only doors.

A response that shows a secret or recovery codes SHALL carry `Cache-Control: no-store`, and the page SHALL
never show either again. Every write on the page but the reset SHALL need the current password or, for confirm,
the code of the enrolment the password started, and SHALL count against the per-user attempt limit of the
organizations spec.

#### Scenario: A viewer manages their own second factor
- **WHEN** a member holding `viewer` opens `/settings/security`
- **THEN** they can enrol, and they see no member list

#### Scenario: Only an owner sees the member list
- **WHEN** a member holding `admin` opens `/settings/security`
- **THEN** the page carries no member list and no reset button

#### Scenario: The page never shows a secret again
- **WHEN** a person who has enrolled opens `/settings/security`
- **THEN** it shows that a second factor is enabled and how many recovery codes remain, and no secret and no
  code

## MODIFIED Requirements

### Requirement: Account and platform pages exist alongside the tenant pages

`/settings/sessions` SHALL show the signed-in user's own sessions — see the organizations spec.
`/settings/security` SHALL show the signed-in user's own second factor and, to an owner, the reset of a
member's — see the organizations spec. `/admin` SHALL serve the platform operator. In the hosted mode only,
`/signup` and `/settings/billing` SHALL also serve — see the hosted-mode spec. The nav SHALL link to
`/settings/security` beside `/settings/sessions`.

#### Scenario: A signed-in user views their own sessions
- **WHEN** a signed-in user visits `/settings/sessions`
- **THEN** they see their own sessions

#### Scenario: A signed-in user views their own second factor
- **WHEN** a signed-in user visits `/settings/security`
- **THEN** they see whether their second factor is enabled

### Requirement: The dashboard's tenant writes arrived in a fixed order and every other page is read-only

The status pages editor is the dashboard's first write on tenant data beyond `/settings/sessions`'s one write on
the visitor's own; the deploy and database buttons are the second, the domain form is the third, the settings form
and the task's Run button are the fourth, the cloud page is the fifth, the billing page is the sixth, the runbooks
page is the seventh, and the terminal is the eighth — see the web-terminal spec. `/settings/security` writes no
tenant data: like `/settings/sessions`, its writes are on a person's own sign-in, and its one write on another
person, the owner's reset of a member's second factor, is on a row above tenancy and is recorded as an `action`
event in the owner's organization — see the organizations spec. Every other page SHALL be read-only, which is
exactly why channels and routes have no page either: configuring them is a write, and the CLI and the API
already do it; a page for them would only earn its place as the dashboard's write surface grows further.

#### Scenario: Channels and routes have no dashboard page
- **WHEN** an operator wants to configure a channel or a route
- **THEN** they use the CLI or the API, since the dashboard offers no page for either

#### Scenario: The security page is not a tenant write
- **WHEN** a member holding `viewer` enrols a second factor at `/settings/security`
- **THEN** the write is accepted, because it is on their own sign-in and not behind `requireOperator`

### Requirement: Approving a runbook run and opening a terminal have no equivalent anywhere else

Three writes SHALL have no equivalent over the API or MCP, because `Service` itself refuses a token all of them.
Approving a runbook run is one: this page and `mach runbook approve` SHALL be its only doors — and the nav SHALL
carry a badge with how many runs are waiting, since a plan nobody looks at is a plan that never runs — see the
ai-operations spec. Opening a terminal is the second, and it SHALL have no second door at all — see the
web-terminal spec. Resetting a member's second factor is the third: `/settings/security` and
`machinator user reset-two-factor` SHALL be its only doors — see the organizations spec.

#### Scenario: The nav shows how many runs are waiting
- **WHEN** one or more runbook runs are `pending_approval`
- **THEN** the nav carries a badge with how many are waiting

#### Scenario: A token cannot reset a second factor
- **WHEN** a token principal, whatever its scopes, asks `Service` to reset a member's second factor
- **THEN** `Service` refuses
