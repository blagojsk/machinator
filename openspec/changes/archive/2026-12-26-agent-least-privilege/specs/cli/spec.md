## ADDED Requirements

### Requirement: host add --check says whether a host can be added, and adds nothing

`machinator host add NAME --org ORG --check` SHALL open the database as `host add` does and SHALL create nothing
and print no token. It SHALL exit 0 printing `host NAME can be added to ORG` when the name is free in that
organization and, where plan limits are enforced, the organization's plan allows one more host. It SHALL exit 1 with
`host "NAME" already exists` when the name is taken, and with the same plan-limit error `host add` gives when the
limit is reached. `--check` with `--ssh` SHALL be a usage error.

#### Scenario: The plan is full
- **WHEN** `host add web-3 --org acme --check` runs on a hosted hub where `acme` is on a plan of 2 hosts and has 2
- **THEN** it exits 1 with the plan-limit error, and `host list` is unchanged

#### Scenario: The name is free
- **WHEN** `host add web-3 --org acme --check` runs and nothing refuses it
- **THEN** it prints `host web-3 can be added to acme`, exits 0, and no host row exists for `web-3`

### Requirement: host rotate gives an agent host a new token and ends the old one

`machinator host rotate HOST --org ORG` SHALL replace the stored SHA-256 of an agent host's token with that of a new
16-byte random token, in one statement, and SHALL print `host NAME rotated in ORG (id ID)` and then `token: <secret>`,
once, as `host add` does. It SHALL write an `action` event in that organization, on that host, whose message is `rotated
the token of host NAME` and whose actor is the one `org plan` names, the program and the account it ran under; the token
and the event SHALL be stored together or not at all, and the event SHALL NOT carry the token or its hash. The old token
SHALL be refused from that moment, and the host's id, history and alerts SHALL be kept. A host in another organization
or one that does not exist SHALL exit 1 with `host "HOST" not found`, and an SSH host SHALL exit 1 with `host "HOST" is
reached over SSH and has no token`.

#### Scenario: A leaked token is replaced
- **WHEN** `host rotate web-1 --org acme` runs
- **THEN** a report carrying the old token is answered 401 and one carrying the printed token is accepted
- **AND** `web-1` keeps its id and its events, and gains one `action` event naming who ran the command

#### Scenario: An SSH host
- **WHEN** `host rotate web-2 --org acme` runs for a host added with `--ssh`
- **THEN** it exits 1 with `host "web-2" is reached over SSH and has no token` and changes nothing

### Requirement: docker-proxy is a subcommand that serves only under systemd

`machinator docker-proxy [--upstream PATH]` SHALL run the read-only Docker proxy of the `agent` spec ("machinator
docker-proxy serves a fixed read-only part of the Docker API"). It SHALL take no other flag and no argument, a usage
error otherwise; it SHALL open no database and read no hub address or token. The usage text SHALL name it in one line,
`docker-proxy the read-only Docker proxy a watched host's agent reads through`. Run without the socket systemd passes,
it SHALL exit 2 with `docker-proxy needs one unix socket from systemd`.

#### Scenario: Run from a shell
- **WHEN** `machinator docker-proxy` is run by hand
- **THEN** it exits 2 with `docker-proxy needs one unix socket from systemd`

#### Scenario: An argument it does not take
- **WHEN** `machinator docker-proxy --listen 127.0.0.1:2375` is run
- **THEN** it exits with a usage error and listens on nothing
