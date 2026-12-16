## Why

**What.** Every account a test creates, and every sign-in it makes, pays a 600 000-iteration PBKDF2: under
`-race` that is close to a second locally and more on a CI runner, and it is most of what the suite spends.
`internal/hub/web` alone took over twelve minutes of one CI shard, so one shard ran three to six times longer than
the other three and every pull request paid for it in Actions minutes.

**What it builds on.** The `store` spec's password hash already writes its iteration count into every hash, so a
hash made at one count verifies under another, and every store-backed test package already starts through
`storetest.Main` (the `testing` spec's `A fresh database per store-backed test`). Lowering the count there, once,
reaches the whole suite. Nothing waits on anyone.

## What Changes

- `store.UseTestPasswordCost` lowers the count new hashes are made with to 1 000; it panics outside a test binary,
  so no hub can be built that hashes cheaply. `storetest.Main` calls it before any test runs.
- The decoy hash a sign-in for an unknown email is checked against carries the current count instead of a literal
  `600000`, so it keeps costing what a real sign-in costs, in tests as in production.
- Production is unchanged: 600 000 iterations, the same decoy cost, the same stored format.
- No command kind, tool, route, table or migration is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `testing`: tests hash passwords at a lowered count set once by `storetest.Main`.

## Prerequisites

None.

## Impact

`internal/hub/store` (`password.go`, `users.go`), `internal/hub/store/storetest`. `internal/hub/web` alone, under
`-race` on a laptop: 472.6 s before, 39.7 s after.
