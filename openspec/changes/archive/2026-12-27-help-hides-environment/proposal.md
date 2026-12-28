## Status

Built 2026-12-27.

## Why

Every flag that can come from the environment uses the variable as its default, and Go's flag package prints defaults
in the usage text. So `machinator host add -h`, run where the hub's variables are set, printed the database address with
its password. The same held for the SMTP address, the API and host tokens, the storage secret and the secrets key, and
for the usage that follows a mistyped flag. Such text ends up in terminals, logs and support requests.

## What Changes

- A usage text no longer shows a text value that came from the environment. It still names the variable.

## Capabilities

### Modified Capabilities

- `cli`: what a usage text may show.

## Impact

Help no longer tells which value a variable such as `MACHINATOR_HUB_LISTEN` has. All text values are hidden rather than
a list of secret ones, so a new secret cannot be forgotten. Numbers and durations are shown as before.
