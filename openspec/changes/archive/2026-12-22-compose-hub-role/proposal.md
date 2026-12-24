## Status

Built and archived with its code. Fixes blagojsk/machinator#3.

## Why

The Compose file connected the hub as `POSTGRES_USER`, which the postgres image creates as a superuser, and the hub
refuses to start as one. A Compose install, by hand or through `install.sh hub`, never came up.

**What already exists that it builds on.** The hub's startup role check (`organizations` spec), `FORCE ROW LEVEL
SECURITY` on every tenant table, so an owner is bound by it too, and the backup's dump as
`MACHINATOR_HUB_BACKUP_DATABASE_USER`, a role row-level security does not bind.

## What Changes

- A one-shot, idempotent `db-role` service creates `machinator_hub`, makes it the database's owner and hands it what
  the superuser owns in schema `public`; the hub connects as it. It is right on an empty volume, on a volume the old
  file initialised (whose tables the superuser owns) and after a restore.
- A new required `.env` value, `POSTGRES_HUB_PASSWORD`, generated and kept by `install.sh`.
- `POSTGRES_USER` stays the superuser, so the backup and the restore drill are unchanged. The documented Compose
  restore ends with `up -d`, which hands the restored tables back.
- `db-role` shares the db container's network namespace and connects over its loopback, which the image trusts, so it
  needs no superuser password.
