## Status

Shipped on 2027-01-02. The plan was reviewed before any code.

## Why

Nine of the ten kinds of value sealed under the secrets key belong to features that machinator no longer has. Nothing
opens them, and yet a hub that holds one refuses to start without its key, and its operator guards, backs up and rotates
a key for nothing. The tenth, a user's second factor, is in use, but not on every hub.

## What Changes

- `machinator secrets retire` prints what the key still seals, and changes nothing. `machinator secrets retire
  --discard` empties it and removes the hub's data keys. Without the settings it names, the hub then starts without a
  key.
- It refuses while a user has a second factor on, which needs the key, and names those users.
- A sealed column may hold an empty value, which means that it was discarded. It is no sealed value for the start, for a
  rotation or for the move to a key file.
- A hub that still runs confirms no second factor once its data keys are gone.
- `install.sh hub` makes a key only where there is no `.env` yet. An existing one without a key stays without.

The key stays supported: a hub that wants second factors keeps one, or sets a new one later.

## Impact

- `internal/hub/store`, `internal/hub`, `internal/cli`, `deploy/install.sh`, the README. No migration, no dependency.
- **One-way.** The values cannot come back except from a backup with the key it was made under. A release before this
  one counts an emptied value as sealed: it starts only with some `MACHINATOR_SECRETS_KEY` in the environment, refuses
  every key file, and cannot rotate.
- Risk: high. It deletes secrets for good, and a wrong count would leave a hub that does not start.
