## ADDED Requirements

### Requirement: Tests hash passwords at a lowered cost set once by storetest.Main

`storetest.Main` SHALL call `store.UseTestPasswordCost` before any test runs, which SHALL lower the PBKDF2 count
new password hashes are made with from 600 000 to 1 000 for the rest of the test binary.
`store.UseTestPasswordCost` SHALL panic when `testing.Testing()` reports the process is not a test binary, so a
hub always hashes at 600 000. The decoy hash a sign-in for an unknown email is checked against SHALL carry the
current count, so it costs what a real sign-in costs at either. A hash SHALL verify whatever count it was made
with, because the count is stored with it.

A production-cost hash under `-race` takes seconds on a CI runner, and every account a test creates or signs in
with pays it; at that cost the hash, not the behaviour under test, decided how long the suite took.

#### Scenario: A test binary hashes cheaply
- **WHEN** a store-backed test creates a user
- **THEN** the stored hash starts `pbkdf2-sha256$1000$`

#### Scenario: A hub cannot be built to hash cheaply
- **WHEN** `store.UseTestPasswordCost` is called outside a test binary
- **THEN** it panics, and new hashes stay at 600 000 iterations

#### Scenario: A production-cost hash verifies in a test binary
- **WHEN** a hash made at 600 000 iterations is checked while the test binary hashes at 1 000
- **THEN** the right password verifies and a wrong one does not
