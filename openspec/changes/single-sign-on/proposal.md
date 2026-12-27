## Status

Deferred 2026-12-14 (owner: "no SSO now"); taken out of batch 3. The design and tasks below were written for
batch 3 and are kept for when it is picked up; review findings F2 and F8 of PR #185 are open against them and
are folded in then. Its open question (second factor) is still with the owner. Where `design.md` and
`tasks.md` name migration `035_single_sign_on.sql` or a place in the batch's order, neither holds any more:
the migration number is taken at build time, and the line is cut from whatever master is then.

Earlier: approved 2026-12-11 (owner: "Proposed order (Recommended)", issue #178) as the last line of batch 3.
Split out of `two-factor-and-single-sign-on` on 2026-12-10 (owner's decision): the second factor is now the
change `two-factor`, which shipped on 2026-12-11, and this change keeps only single sign-on.

Since 2026-12-27 the change `hub-single-sign-on` gives the whole hub one provider, named by its operator, for people
who already have accounts. What it built is here for this design to revisit: `internal/oidc` exists, with RS256 and
`client_secret_basic` only; a hub-wide provider holds `GET /login/oidc` and the shared callback, so which of it and
an organization's provider takes precedence has to be decided here; and the second-factor question is answered for
the hub-wide case only, where the provider's sign-in stands in for the hub's factor.

## Why

**What.** OpenID Connect single sign-on configured per organization, which an organization may require of
every member but its owners.

**Why it is its own change.** It touches sign-in and nothing else: it decides how a person proves who they are
at `/login`, not what they reach once they are in. It depends on nothing in the change `project-access` and
that change depends on nothing here.

**Why it waits.** On the owner's answer to one question, and on nobody outside this repository. `two-factor` is
built. The `organizations` spec already
carries the password sign-in, the session cookie and the rate limit this extends, and the `architecture` and
`variables` specs already carry the encryption a stored client secret needs. What is not settled is how a
single sign-on meets a hub that requires a second factor.

## What Changes

- Adds the OpenID Connect issuer, client id, encrypted client secret, default role and the
  require-single-sign-on flag as columns on `organizations`.
- Adds a migration, its number taken at build time, which makes those five columns and two on `sessions`:
  `sso_org_id`, the organization a single sign-on session is bound to, and `sso_second_factor`, whether the
  issuer's sign-in stood in for this hub's second factor.
- Adds the two routes a single sign-on takes, the one that starts it (`GET /login/oidc/{organization}`) and
  the one the issuer calls back (`GET /login/oidc/callback`).
- Adds the door that sets those columns, which the first draft did not name: the page `/settings/sso` for an
  owner, and `machinator org sso set`, `show` and `clear` for the platform operator. No API route and no tool.
- Binds a single sign-on session to the organization whose issuer vouched for it, and refuses the platform
  operator: an issuer is configured by an organization's owner, and must not be able to sign a person in to
  anything else.
- Adds `internal/oidc`, which reads a discovery document and a key set and verifies an ID token on the
  standard library. No dependency is added.
- `mach secrets rotate` re-encrypts the client secrets too.
- No command kind, tool or table is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `organizations`: gains OpenID Connect single sign-on per organization. Nothing already written there
  changes; the password sign-in and the session cookie are what it builds on.

## Open questions

- **`--require-two-factor`.** The change `two-factor` lets a hub require a second factor of every person
  (`MACHINATOR_HUB_REQUIRE_TWO_FACTOR`), and asks a person who has enrolled for their code whatever the flag
  says. Whether a single sign-on satisfies either, or the hub asks for its own code as well, is the owner's
  call. `design.md` describes three options and recommends one; the delta spec says nothing either way until
  the answer is in, and the one task that implements it (`tasks.md` 4.3) is written against the answer.

## Prerequisites

`two-factor` and `organizations` are built. The owner's answer to the open question, before task 4.3.

## Impact

Builds on `organizations`, and on the encryption of `architecture` and `variables`. Adds five columns to
`organizations` and two to `sessions` in `store`; adds two sign-in routes and one settings page to the
dashboard; adds the package `internal/oidc`.
