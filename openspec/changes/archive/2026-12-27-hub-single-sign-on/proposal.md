## Status

Built on `feat/hub-single-sign-on`. The decisions below are made for a self-hosted hub:

- No migration. The operator pins who may sign in through the provider, by subject; email is never matched.
- A hub started with `--hosted` refuses a provider.
- A sign-in through the provider lasts 30 days, as every session does.
- Password sign-in stays open to everybody: it is the way in when the provider is down.
- Any successful sign-in at the provider stands in for this hub's second factor; `amr` and `acr` are not read.
- The link's text is fixed. ID tokens are RS256 and the client authenticates with `client_secret_basic`.
- The deferred change `single-sign-on` gets a paragraph under its `## Status` (task 8.10).

## Why

A hub that requires a second factor asks every person to enrol one here, even when they already sign in at an
OpenID Connect provider of the operator's that asks for one of its own. The operator of a self-hosted hub can
name that provider once, for the whole hub, and say which people may use it.

It builds on the password sign-in, the session cookie and the second-factor requirement of the `organizations`
spec. It waits on nobody outside this repository. It is not the deferred change `single-sign-on`, which gives each
organization its own provider and stays deferred.

## What Changes

- The hub reads one provider from its environment: `MACHINATOR_HUB_OIDC_ISSUER`,
  `MACHINATOR_HUB_OIDC_CLIENT_ID`, `MACHINATOR_HUB_OIDC_CLIENT_SECRET_FILE` or
  `MACHINATOR_HUB_OIDC_CLIENT_SECRET`, and `MACHINATOR_HUB_OIDC_SUBJECTS`, the `email=subject` pairs of who may
  sign in through it.
- Adds two routes, `GET /login/oidc` and `GET /login/oidc/callback`, and a link to the first on `/login`.
- A session opened that way is marked and is not asked for this hub's second factor. It ends once its pin is gone
  or changed, its issuer changed or the provider turned off.
- No account and no membership is created from the provider.
- Adds `internal/oidc`, on the standard library. No dependency is added and `go.mod` does not change.
- No table, migration, API route, MCP tool or command kind is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `organizations`: single sign-on through one hub-wide provider; the session, rate-limit and second-factor
  requirements say what changes for it.
- `configuration`: the five variables and what makes the hub refuse to start.
- `dashboard`: the link on `/login`.

## Impact

`internal/oidc` (new), `internal/hub`, `internal/hub/store` (the session's secret, no schema),
`internal/hub/web`, `internal/cli`, the deploy files and the README. The hub's host must reach the issuer over
HTTPS. Nothing is opened inward: the callback is the person's own browser.
