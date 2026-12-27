## Status

Built 2026-12-27.

## Why

PostgreSQL 19 is released, and the hub's databases on its operator's own hosts already run on it. The Compose file, the
managed databases' default image and the tests still named 18. The image of a new major version refuses to start on an
older one's data, so changing the image alone would stop every existing Compose install at its next `install.sh hub`.

## What Changes

- `deploy/compose.yml`, and the copy `install.sh` writes, run `postgres:19-alpine`.
- `install.sh hub` moves an install's data to the PostgreSQL its compose file names before it starts the hub, and puts
  the install back as it was when a step fails. The older data stays in the volume.
- A new managed `postgresql` database runs `postgres:19-alpine` unless `--version` names another. An existing one keeps
  the version stored with it.
- The tests run on PostgreSQL 19.

## Capabilities

### Modified Capabilities

- `architecture`, `store`, `testing`: the PostgreSQL version.
- `configuration`: the hub's data is PostgreSQL 19.
- `databases`: the default image of `postgresql`.
- `release`: `install.sh hub` moves an older database.

## Impact

The hub is down while its database is copied. An operator who copies `compose.yml` by hand runs the installer with
`--dir`, or keeps the 18 image lines. No migration, route, tool or flag changes.
