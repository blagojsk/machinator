## ADDED Requirements

### Requirement: A signed-in person changes their own password

`POST /settings/security/password` SHALL change the signed-in person's password. Its fields are `password` (the
current password), `new_password`, `new_password_again` and `code`. It SHALL serve any role, a `viewer` and the
platform operator included, SHALL go through `Service.ChangePassword`, and SHALL answer with
`Cache-Control: no-store`.

It SHALL first count one attempt under `security:<user id>` (the attempt-limit requirement of this spec), and
SHALL then be answered by the first row that applies, every refusal changing nothing:

| Case | Status | Answer |
|---|---|---|
| over the attempt limit | 429 | `too many attempts; wait a while and try again` |
| `new_password` and `new_password_again` differ | 400 | `the two new passwords do not match` |
| `new_password` is under 12 characters | 400 | `the password needs at least 12 characters` |
| `password` is not the current password | 401 | `that password is not right` |
| `new_password` equals the current password | 400 | `the new password is the same as the current one` |
| `totp_enabled` is true and `code` is neither a current TOTP code nor an unused recovery code | 401 | `that code is not valid` |
| otherwise | 303 | to `/settings/security?notice=password-changed` |

The minimum length SHALL be the one an invitation holds a new person to. The current password SHALL be checked
by the comparison sign-in uses, in constant time. `code` SHALL be checked last, so a refused request uses up
neither a TOTP step nor a recovery code; an accepted code SHALL be used up as at sign-in. A person whose
`totp_enabled` is false SHALL NOT be asked for a code, and one with an unconfirmed enrolment is such a person.

The change SHALL, in one transaction, store the new password hashed as every password is and end every session
the person holds except the one that made the request, which SHALL keep working with the cookie it has. API
tokens and OAuth grants SHALL NOT be touched.

The change SHALL record one `action` event with subject the person's email, message
`password changed for <email>` and actor the person's email, in every organization the person is a member of,
and, for a person who is a member of none, in the organization `default` (id `00000000`). Neither password, nor
a hash of one, SHALL appear in an event, a log line, a response or a URL. A wrong current password or code SHALL
be logged at warn with the person's email and never the value.

`GET /settings/security?notice=password-changed` SHALL show the sentence `Password changed. Your other sessions
were ended; API tokens and connected clients are not affected.`, with a link to `/settings/tokens` only on a hub
that serves that page (the one the navigation links it on). A value of `notice` that is not a known key SHALL
show nothing.

#### Scenario: A person changes their password
- **WHEN** a person with no second factor posts their current password and a new one of 12 characters twice
- **THEN** the answer is 303 to `/settings/security?notice=password-changed`
- **AND** signing in with the new password succeeds and with the old one fails

#### Scenario: The other sessions end and this one stays
- **WHEN** a person signed in from two browsers changes their password in the first
- **THEN** the first browser's next request is served
- **AND** the second browser's next request is sent to `/login`

#### Scenario: A wrong current password changes nothing
- **WHEN** a person posts a wrong `password` and a valid new one
- **THEN** the answer is 401 with `that password is not right`
- **AND** the stored hash is unchanged and no session is ended

#### Scenario: A short new password is refused before the current one is checked
- **WHEN** a person posts a wrong `password` and a new one of 11 characters
- **THEN** the answer is 400 with `the password needs at least 12 characters`

#### Scenario: The two new fields differ
- **WHEN** `new_password` and `new_password_again` are not the same
- **THEN** the answer is 400 with `the two new passwords do not match` and nothing changes

#### Scenario: The new password is the current one
- **WHEN** a person posts their current password as `password` and as both new fields
- **THEN** the answer is 400 with `the new password is the same as the current one`
- **AND** no session is ended and no event is recorded

#### Scenario: A second factor is asked for
- **WHEN** a person whose `totp_enabled` is true posts the right password, a valid new one and no `code`
- **THEN** the answer is 401 with `that code is not valid` and nothing changes

#### Scenario: A recovery code is accepted and used up
- **WHEN** a person whose `totp_enabled` is true posts the right password, a valid new one and an unused
  recovery code
- **THEN** the password is changed and that recovery code is marked used

#### Scenario: A wrong password does not use up a code
- **WHEN** a person whose `totp_enabled` is true posts a wrong `password` and a current TOTP code
- **THEN** the answer is 401 with `that password is not right`
- **AND** the same code is accepted by a second post with the right password

#### Scenario: Wrong passwords are counted
- **WHEN** ten wrong current passwords are posted with one session inside 15 minutes
- **THEN** the eleventh post answers 429 and checks nothing, even with the right password

#### Scenario: The event names the person and no password
- **WHEN** a member of two organizations changes their password
- **THEN** each of the two organizations gets one `action` event, `password changed for <email>`, whose actor
  is that email
- **AND** no event and no log line holds the old password, the new one or a hash of either

#### Scenario: A hub with no tokens page shows no link
- **WHEN** a person changes their password on a hub that has no public URL, so no `/settings/tokens`
- **THEN** the confirmation shows the sentence and no link

#### Scenario: Tokens are left alone
- **WHEN** a person who consented to an OAuth grant changes their password
- **THEN** the grant's token still authenticates

### Requirement: A pending sign-in ends with the password that opened it

A pending sign-in SHALL be bound to the password its user had when it was opened. Every step that reads it
(`GET` and `POST /login/two-factor`, and the pending enrolment's page, start and confirm) SHALL treat it as gone
when the user's stored password has changed since, whether a person changed it or the platform operator reset
it, and SHALL answer as for an expired pending sign-in. The hub SHALL keep for this a SHA-256 of the stored hash
string, in memory, and never the hash.

#### Scenario: A second step waiting on the old password is refused
- **WHEN** a person's password is changed while a pending sign-in opened with the old one waits for its code
- **THEN** a right code posted to `/login/two-factor` with that pending sign-in opens no session

#### Scenario: A pending enrolment waiting on the old password is refused
- **WHEN** a hub requires a second factor, a pending sign-in waits at `/login/two-factor/enrol`, and the user's
  password is reset
- **THEN** confirming the enrolment with that pending sign-in opens no session and enables no second factor

#### Scenario: A pending sign-in opened with the current password is not disturbed
- **WHEN** a person signs in with the password they have and posts a right code
- **THEN** a session is opened

## MODIFIED Requirements

### Requirement: Every check under `/settings/security` shares one attempt limit per user

Each `POST` to `/settings/security/two-factor/enrol`, `/settings/security/two-factor/confirm`,
`/settings/security/two-factor/disable`, `/settings/security/two-factor/replace`,
`/settings/security/recovery-codes` and `/settings/security/password` SHALL first count one attempt against the
key `security:<user id>`, in the hub's memory: at most 10 attempts per 15 minutes for one user across all six
routes together, counted whether or not the attempt was right. Over the limit the hub SHALL answer 429 with
`too many attempts; wait a while and try again` and SHALL check nothing. A wrong password or code on any of
them SHALL be logged at warn with the user's email and never the value.

Every one of the six SHALL need the current password except confirm, which needs the code of the enrolment the
password started: a session alone SHALL change nothing about a second factor or a password.

An attempt on these routes SHALL NOT be counted under the `email:` key `/login` uses, so a session cannot be
used to lock its owner out of signing in.

#### Scenario: A stolen session cannot guess a code without limit
- **WHEN** ten wrong codes are posted to `/settings/security/two-factor/disable` with one session inside 15
  minutes
- **THEN** the eleventh post, to any of the six routes, answers 429 and checks nothing

#### Scenario: The limit is per user, not per form
- **WHEN** one user makes four attempts on confirm, three on disable and three on recovery-codes inside 15
  minutes
- **THEN** their next attempt on replace answers 429
- **AND** another user's attempt is answered normally

#### Scenario: A password cannot be guessed through the security page
- **WHEN** ten wrong passwords are posted to `/settings/security/two-factor/enrol` inside 15 minutes
- **THEN** the eleventh answers 429

#### Scenario: The password form shares the budget
- **WHEN** one user makes ten attempts on the second-factor routes inside 15 minutes
- **THEN** their next post to `/settings/security/password` answers 429

#### Scenario: Wrong passwords here do not close `/login`
- **WHEN** ten wrong passwords are posted to `/settings/security/password` with one session
- **THEN** a sign-in at `/login` with that person's email and right password is not refused by the rate limit
