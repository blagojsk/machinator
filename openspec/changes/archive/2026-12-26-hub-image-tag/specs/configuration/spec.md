## MODIFIED Requirements

### Requirement: MACHINATOR_VERSION selects the Compose image tag, and is read by docker compose, not the binary

`MACHINATOR_VERSION` SHALL NOT be a hub or agent setting: `docker compose`, not the binary, SHALL read it to
pick the image tag in `deploy/compose.yml`. Its default SHALL be `latest`. An image is tagged with the version without
its `v`: what `install.sh hub` writes into `.env`, and what `hub update --version` prints inside a container, SHALL be
that tag, whichever way the version was given. `make compose-local` SHALL set it to `local`, and SHALL set
`POSTGRES_PASSWORD=local` and `POSTGRES_HUB_PASSWORD=local` for its own database, since the example env file carries no
password on purpose.

#### Scenario: An unset MACHINATOR_VERSION selects latest
- **WHEN** `MACHINATOR_VERSION` is unset
- **THEN** `docker compose` selects the `latest` image tag

#### Scenario: The installer names the release's image
- **WHEN** `install.sh hub` installs the release `v1.2.3`, given with `--version` or read as the latest release
- **THEN** the `.env` holds `MACHINATOR_VERSION=1.2.3`

#### Scenario: compose-local pins a local version and password
- **WHEN** `make compose-local` runs
- **THEN** `MACHINATOR_VERSION` is set to `local`
- **AND** `POSTGRES_PASSWORD` and `POSTGRES_HUB_PASSWORD` are set to `local` for its own database
