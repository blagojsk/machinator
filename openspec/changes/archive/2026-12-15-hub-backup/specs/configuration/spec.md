## ADDED Requirements

### Requirement: The hub backup commands read this set of variables, flags and defaults

`machinator hub backup`, `machinator hub restore` and `machinator hub restore-drill` SHALL read exactly these
environment variables and flags, with these defaults and semantics, and SHALL read neither
`MACHINATOR_DATABASE_URL` nor `MACHINATOR_SECRETS_KEY`. `machinator hub` itself SHALL read none of them.

| Variable | Flag | Default | Notes |
| --- | --- | --- | --- |
| `MACHINATOR_HUB_BACKUP_SOURCE` | `--source` | required | `compose` (the database is the `db` service of the hub's compose file) or `local` (PostgreSQL runs on this host); any other value is refused |
| `MACHINATOR_HUB_BACKUP_COMPOSE_FILE` | `--compose-file` | `/opt/machinator/compose.yml` | `compose` only; an absolute path |
| `MACHINATOR_HUB_BACKUP_DATABASE` | `--database` | `machinator` | the hub's database; `^[a-z_][a-z0-9_]{0,62}$`, and never `machinator_drill` |
| `MACHINATOR_HUB_BACKUP_DATABASE_USER` | `--database-user` | `machinator` | `compose` only: the role `pg_dump` connects as inside the `db` container, which must be one row-level security does not bind; same pattern |
| `MACHINATOR_HUB_BACKUP_S3_ENDPOINT` | `--s3-endpoint` | required | the object store's URL, `http` or `https` |
| `MACHINATOR_HUB_BACKUP_S3_REGION` | `--s3-region` | `us-east-1` | the region requests are signed for |
| `MACHINATOR_HUB_BACKUP_S3_BUCKET` | `--s3-bucket` | required | |
| `MACHINATOR_HUB_BACKUP_S3_PATH_STYLE` | `--s3-path-style` | off | `1` addresses the bucket in the path; empty and `0` leave it off; any other value is refused |
| `MACHINATOR_HUB_BACKUP_S3_ACCESS_KEY_ID` | none | required | environment only, so it is on no command line |
| `MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY` | none | required | environment only; never logged or printed |
| `MACHINATOR_HUB_BACKUP_PREFIX` | `--prefix` | `machinator-hub/` | non-empty, ending in `/`, not starting with `/` and holding no `..`, which the object store client refuses in a key; the only prefix the commands list, read, write or delete under |
| `MACHINATOR_HUB_BACKUP_KEY_FILE` | `--key-file` | `/etc/machinator/hub-backup.key` | the passphrase file; refused when missing, empty, or readable or writable by group or others |
| `MACHINATOR_HUB_BACKUP_FILES` | `--files` | empty | comma-separated absolute paths uploaded beside each dump, the hub's secrets file first among them |
| `MACHINATOR_HUB_BACKUP_KEEP` | `--keep` | `744h` (31 d) | objects whose stamp is older are pruned; a Go duration, refused below `24h` |
| `MACHINATOR_HUB_BACKUP_DIR` | `--dir` | `/var/lib/machinator/hub-backup` | where the encrypted dump is spooled; created `0700` |
| `MACHINATOR_HUB_BACKUP_MAX_AGE` | `--max-age` | `48h` | `restore-drill` only: the newest dump may be this old |

A flag SHALL win over its variable. A required setting that is unset, and a value that is refused, SHALL exit
non-zero before any program runs or any request is sent, with a message that names the variable and never a
credential's value.

#### Scenario: A missing credential is named, not printed

- **WHEN** `machinator hub backup` runs with `MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY` unset
- **THEN** it exits non-zero with `hub backup: MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY is not set`
- **AND** it runs no program and sends no request

#### Scenario: The credentials have no flag

- **WHEN** `machinator hub backup --s3-secret-access-key x` runs
- **THEN** it exits non-zero as for any unknown flag

#### Scenario: The hub does not read the backup settings

- **WHEN** `machinator hub` starts with every `MACHINATOR_HUB_BACKUP_*` variable set
- **THEN** it starts as it would without them and runs no backup
