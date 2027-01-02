## MODIFIED Requirements

### Requirement: The Compose install connects the hub as an ordinary role that owns its database

`deploy/compose.yml`, and the copy of it `install.sh` writes, SHALL connect the hub as `machinator_hub`, never as
`POSTGRES_USER`, and SHALL NOT set `MACHINATOR_HUB_ALLOW_BYPASSRLS`. A one-shot `db-role` service, which the hub
SHALL wait for to complete successfully, SHALL on every `up` leave `machinator_hub` able to log in, neither a
superuser nor `BYPASSRLS`, the owner of the database, and the owner of every table, sequence, view, routine and type
of schema `public` that `POSTGRES_USER` owned; a run that finds all of it so SHALL change nothing. `POSTGRES_USER`
SHALL stay the image's superuser, the role the backup dumps as.

The role's password SHALL be `POSTGRES_HUB_PASSWORD`, required by the compose file and set only when it does not
already work. `db-role` SHALL fail, saying so, on one with a character outside letters, digits and `. _ ~ -`, which
the hub's connection URL would misread. No password SHALL be a command argument or appear in a log. `install.sh hub`
SHALL generate it where the `.env` lacks it and keep every value already there.

`install.sh hub` SHALL generate `MACHINATOR_SECRETS_KEY` only where there is no `.env`. Where an `.env` has an empty one
or none, it SHALL say so and leave the hub without.

#### Scenario: A second install of a hub whose secrets key was retired

- **WHEN** `install.sh hub` runs again over an `.env` whose `MACHINATOR_SECRETS_KEY` is empty or missing
- **THEN** it says that there is none, and the `.env` still holds no key

#### Scenario: An empty volume

- **WHEN** the stack is brought up on an empty volume
- **THEN** the hub starts and its database sessions are those of `machinator_hub`

#### Scenario: A volume whose tables the superuser owns

- **WHEN** the stack is brought up on a volume where `POSTGRES_USER` owns the hub's tables, from an earlier compose
  file or a restore
- **THEN** `machinator_hub` owns them, no row is lost and the hub starts

#### Scenario: A second up

- **WHEN** `docker compose up -d` runs again with nothing changed
- **THEN** no role, owner or running container changes

#### Scenario: An .env without the hub's password

- **WHEN** `POSTGRES_HUB_PASSWORD` is unset
- **THEN** `docker compose` refuses, naming it

#### Scenario: A hub password the URL would misread

- **WHEN** `POSTGRES_HUB_PASSWORD` holds an `@` or a `/`
- **THEN** `db-role` fails naming the variable and the characters allowed, and the hub does not start
