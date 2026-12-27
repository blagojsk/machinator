## MODIFIED Requirements

### Requirement: The dashboard is server-rendered and signed in behind a session

The dashboard SHALL be served at `/` behind a session sign-in, rendered as `html/template` pages with uPlot for
charts, both embedded in the binary. `/login` SHALL take an email and a password and set the session cookie — see
the organizations spec for session mechanics. When single sign-on is configured, `/login` SHALL also carry the
plain link `Sign in with single sign-on` to `/login/oidc`; the organizations spec says what that does.

#### Scenario: Signing in
- **WHEN** a user submits a valid email and password to `/login`
- **THEN** the session cookie is set

#### Scenario: The link shows only where single sign-on is configured
- **WHEN** `/login` is requested on a hub with no issuer
- **THEN** the page carries no single sign-on link
- **AND** `/login/oidc` answers 404
