## MODIFIED Requirements

### Requirement: The security page's writes are on a person's sign-in, and the reset has no other door but the CLI

`/settings/security` SHALL show the signed-in person whether their second factor is enabled, how many recovery
codes are unused, and whether this hub requires a second factor. Its writes SHALL be these and no others, each
through `Service`: changing their password, starting and confirming an enrolment, disabling, replacing, making
new recovery codes, and, for a member holding `owner`, resetting another member's second factor. None of them is
a write on tenant data and none sits behind `requireOperator`: the first six act on the person's own sign-in
whatever their role, a `viewer` included, and the reset is gated on `owner`.

The page SHALL carry a form that posts to `/settings/security/password` with the fields `password`
(`autocomplete="current-password"`), `new_password` and `new_password_again` (`autocomplete="new-password"`,
`minlength="12"`) and, only when the person's second factor is enabled, `code`. It SHALL say that the change
signs the person out everywhere else. The form SHALL be shown to every signed-in person, the platform operator
included.

The platform operator SHALL see the page for their own password and second factor and no member list.

The owner's reset SHALL have no API route and no MCP tool, because `Service` refuses it to a token; the page and
`machinator user reset-two-factor` SHALL be its only doors. Changing a password SHALL have none either: this
page is its only door, and `Service` takes it from a signed-in person and from no token. No page SHALL let one
person set or reset another's password.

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

#### Scenario: A viewer changes their own password
- **WHEN** a member holding `viewer` opens `/settings/security`
- **THEN** the page carries the password form, and posting it changes their password

#### Scenario: The code field follows the second factor
- **WHEN** a person with no second factor opens `/settings/security`
- **THEN** the password form has no `code` field
- **AND** for a person whose second factor is enabled it has one

#### Scenario: An owner finds no way to set a member's password
- **WHEN** a member holding `owner` opens `/settings/security`
- **THEN** the member list offers the second-factor reset and nothing about a member's password

### Requirement: Runbook approval, a terminal and a second-factor reset have no equivalent anywhere else

Five writes SHALL have no equivalent over the API or MCP, because `Service` itself refuses a token all of them.
Approving a runbook run is one: this page and `mach runbook approve` SHALL be its only doors — and the nav SHALL
carry a badge with how many runs are waiting, since a plan nobody looks at is a plan that never runs — see the
ai-operations spec. Opening a terminal is the second, and it SHALL have no second door at all — see the
web-terminal spec. Resetting a member's second factor is the third: `/settings/security` and
`machinator user reset-two-factor` SHALL be its only doors — see the organizations spec. Creating an invitation
is the fourth: `/settings/members` and `machinator user invite` SHALL be its only doors, since an invitation makes
a person a member and a member may do all three of the others — see the organizations spec. Changing a password
is the fifth: `/settings/security` SHALL be its only door for the person whose password it is, and
`machinator user reset-password` the platform operator's only door for someone else's — see the organizations
and cli specs.

#### Scenario: The nav shows how many runs are waiting
- **WHEN** one or more runbook runs are `pending_approval`
- **THEN** the nav carries a badge with how many are waiting

#### Scenario: A token cannot reset a second factor
- **WHEN** a token principal, whatever its scopes, asks `Service` to reset a member's second factor
- **THEN** `Service` refuses

#### Scenario: A token has no way to change a password
- **WHEN** the API's routes and the MCP catalogue are searched for a way to change or reset a password
- **THEN** there is none
