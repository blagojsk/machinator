## Status

Planned, not built. The owner asked for the deploy rules to be met in full; this is the part that belongs to the
binary. How an operator's own deploy script uses it is outside this repository.

## Why

`internal/hub/store/store.go` applies the embedded migrations in `Open`, and the binary has no `migrate` subcommand. A
failed migration therefore shows up as a hub that restarts in a loop with the new binary already in place, instead of a
deploy that stops before anything is swapped.

## What Changes

- The binary gains `machinator hub migrate`, which applies the embedded migrations under the existing advisory lock,
  each in its own transaction, and exits non-zero on failure, so a deploy can run it with the new binary before the
  old one is replaced and the unit restarts. `Open` keeps applying migrations at start for installs that do not
  deploy that way, where it finds nothing to do.
- No route, tool, table or migration is added, and `go.mod` does not change.

## Capabilities

### Modified Capabilities

- `release`: a new requirement, the binary's `hub migrate`.
