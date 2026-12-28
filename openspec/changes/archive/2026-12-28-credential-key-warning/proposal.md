## Status

Built 2026-12-28.

## Why

The recommended way to give the hub its key file is a systemd credential, and the hub then warned at every start and
every command that the file "is readable by others". It is not: systemd gives a credential the mode 0440 and lets the
service's user in through an access list, and the hub took the group bits for a group's. A warning that is always there
and always wrong teaches people to ignore the real one.

## What Changes

- For a file directly in systemd's credentials directory only the bits for others count.

## Capabilities

### Modified Capabilities

- `security`: when a key file is warned about.

## Impact

No other file is judged differently, and a credential that everybody can read is still warned about.
