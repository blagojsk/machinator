## MODIFIED Requirements

### Requirement: Four engines are the whole vocabulary

Four engines SHALL be the whole vocabulary, checked in the database as well as in Go:

| Engine | Default image | Port | Superuser | Scheme of the connection URL |
|---|---|---|---|---|
| `postgresql` | `postgres:19-alpine` | 5432 | the database's name | `postgresql` |
| `mysql` | `mysql:8` | 3306 | `root` | `mysql` |
| `mariadb` | `mariadb:11.8` | 3306 | `root` | `mysql` |
| `redis` | `redis:7-alpine` | 6379 | none | `redis` |

A default image SHALL be a tag that names a release series, never `latest` and never `lts`; a caller's
`version` replaces the tag and SHALL match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`.

A MariaDB database's connection URL SHALL be `mysql://root:<password>@<host>:<port>/<name>`: MariaDB answers
the MySQL protocol, and `mysql` is the scheme the drivers an application is likely to carry accept. The scheme
SHALL be the engine's row above and SHALL NOT be derived from the engine's name.

A fifth engine SHALL require a new constant, the next migration's check, the argv that dumps and restores it,
the way its password reaches its tools under the `secrets-off-argv` spec, and a change that proposed it,
archived in the commit that ships it. Every place that differs per engine SHALL name each engine it handles
and SHALL refuse the rest; none SHALL treat an engine it does not name as another one.

#### Scenario: A database is created with an unsupported engine
- **WHEN** `CreateDatabase` is asked to create a database with an engine other than `postgresql`, `mysql`,
  `mariadb` or `redis`
- **THEN** it SHALL be refused, and the error SHALL list the four

#### Scenario: A MariaDB database is created
- **WHEN** a `mariadb` database is created with no `version`
- **THEN** its row SHALL carry the version `11.8`, its container SHALL run `mariadb:11.8`, and the connection
  URL shown once SHALL begin `mysql://root:`

#### Scenario: The store refuses an engine outside the vocabulary
- **WHEN** a `databases` row is written with an engine that is not one of the four
- **THEN** the table's check SHALL refuse it

#### Scenario: A builder meets an engine it does not name
- **WHEN** a per-engine command builder of `internal/backup` is given an engine outside the four
- **THEN** it SHALL build no command, and the backup, restore or verification SHALL be refused before anything
  runs

### Requirement: The generated compose file's naming and layout are contracts

The generated compose file SHALL be one service, `db`, with the engine's image, a named volume, the password as an
environment variable and, when one was asked for, a published port.

`container_name` SHALL be `machinator-db-<id>`, which is what a backup execs into, and the volume SHALL be
`machinator-db-<id>-data`, which is what survives the stack coming down.

The password SHALL NOT be in the compose file — it SHALL be `${MACHINATOR_DATABASE_PASSWORD}`, and the deploy's
variables SHALL put it in the `.env` beside it at mode 0600, exactly where an application's secrets land. PostgreSQL,
MySQL and MariaDB read it from their own environment variables: `POSTGRES_PASSWORD` beside `POSTGRES_USER` and
`POSTGRES_DB`, `MYSQL_ROOT_PASSWORD` beside `MYSQL_DATABASE`, and `MARIADB_ROOT_PASSWORD` beside
`MARIADB_DATABASE`. Redis reads none, so its `command:` SHALL be a fixed start
script that writes a configuration file holding `requirepass` inside the container from a variable of the
container's environment and hands over to the image's entrypoint; the password SHALL be in no `command:` and in no
argument of `redis-server`, which is what `ps` and `/proc` show. A MariaDB database's compose file SHALL hold no
`command:` at all.

The compose project name SHALL be `<project>-<environment>-db-<id>`, the same four-part rule an application's is:
`model.ComposeProject`, which the hub SHALL apply before the row exists, so names too long together are refused rather
than failing on the host. The generated file SHALL also get a directory of its own under the deploy root, keyed by
that project name — a database id is eight hex characters from a different table than an application id, and two of
them could otherwise name the same directory.

The volume SHALL go where the image wants it, which for PostgreSQL from 18 on is `/var/lib/postgresql` and not
`…/data`: the official image puts the cluster in a version-named subdirectory so `pg_upgrade --link` can see both
across one mount, and refuses to start on a volume mounted at the old path. MySQL's and MariaDB's SHALL be
`/var/lib/mysql` and Redis's `/data`.

A database created under this requirement SHALL be recorded at stack revision 2, whatever its engine, and SHALL
never be listed among the stacks to re-apply.

#### Scenario: A database name and project name together would be too long
- **WHEN** `model.ComposeProject` is applied to a project, environment and database id combination that is too long
- **THEN** the request SHALL be refused before the row exists, rather than failing on the host

#### Scenario: A PostgreSQL 19 database is created
- **WHEN** a `postgresql` database using `postgres:19-alpine` is created
- **THEN** its volume SHALL be mounted at `/var/lib/postgresql`, not at a `…/data` path

#### Scenario: A PostgreSQL 18 database is created
- **WHEN** a `postgresql` database using `postgres:18-alpine` is created
- **THEN** its volume SHALL be mounted at `/var/lib/postgresql`, not at a `…/data` path

#### Scenario: A MariaDB database's compose file holds no password
- **WHEN** the hub writes the compose file of a `mariadb` database
- **THEN** it SHALL hold `MARIADB_DATABASE`, `MARIADB_ROOT_PASSWORD: "${MACHINATOR_DATABASE_PASSWORD}"`, the volume at
  `/var/lib/mysql`, no `command:` and no password
- **AND** the row SHALL be at stack revision 2 and absent from the platform operator's list of stacks to re-apply
