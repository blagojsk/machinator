## MODIFIED Requirements

### Requirement: Cloud credential and server provisioning commands

`machinator cloud credential add --provider hetzner|digitalocean --name <n> --token <t>`, and for Contabo
`machinator cloud credential add --provider contabo --name <n> --client-id <i> --client-secret <s> --api-user
<u> --api-password <p>`, together with `credential list` and `credential remove <credential>` SHALL manage
provider accounts, never showing a secret after it is set; `credential`, `server add`, `server remove` and
`options` SHALL need a secrets key, `--secrets-key` or `--secrets-key-file` (`security` spec), the same key
variables use, since each reads a credential's secret. `--token` with `--provider contabo`, or any of the four
Contabo flags with either other provider, SHALL be refused with a message naming what that provider wants.
`machinator cloud server add --credential <c> --name <n> --region <r> --size <s> --image <i> --public-url <url>
[--installer-url <url>] [--github-token <t>] [--project <p>] [--env <e>]` SHALL provision a server the same way
`Service.ProvisionServer` does — the placement resolved first, the host created, the provider asked, the row
stored — directly against the database, so it works whether or not the hub is running; `server list` and
`server remove <server>` SHALL manage those, `remove` deleting the server at its provider too, and for a `contabo`
server SHALL print that the instance was cancelled and runs until the end of its period. `machinator cloud
options --credential <c>` SHALL list the regions, sizes and images that credential's own provider accepts. See
the `cloud-provisioning` spec.

`--project` and `--env` SHALL each take an id or a name. `--env` without `--project` SHALL be refused as a usage
error saying `--env needs --project`, and a project the organization does not hold, or an environment that is
not in that project, SHALL be refused naming it, before a host is created. `server list` SHALL print a
`PLACEMENT` column as its last column, after `ID`, so no column a script already reads moves:
`<project name>/<environment name>`, the project's name alone where there is no environment, and `-` where the
server has none. There SHALL be no `server reboot` command — see the `cloud-provisioning` spec.

#### Scenario: `cloud server add` works with no hub running
- **WHEN** `machinator cloud server add --credential <c> --name <n> --region <r> --size <s> --image <i>
  --public-url <url>` is run against a database with no hub process attached
- **THEN** the host is created, the provider is asked to create the server, and the row is stored

#### Scenario: `cloud server remove` deletes the server at its provider
- **WHEN** `machinator cloud server remove <server>` is run
- **THEN** the server is deleted at its provider and the machinator host it reported as is removed
- **AND** the server row is kept, marked `deleted`, as the `cloud-provisioning` spec states for every
  deleted server

#### Scenario: `cloud server add` places a server
- **WHEN** `machinator cloud server add` is run with `--project shop --env production` and the rest of its
  required flags
- **THEN** the stored row carries the ids of `shop` and of its `production` environment
- **AND** `machinator cloud server list` prints `shop/production` in that server's `PLACEMENT` column

#### Scenario: `--env` without `--project` is a usage error
- **WHEN** `machinator cloud server add` is run with `--env production` and no `--project`
- **THEN** it exits with a usage error saying `--env needs --project`, and no host is created

#### Scenario: A Contabo credential is added with its four secrets
- **WHEN** `machinator cloud credential add --provider contabo --name <n> --client-id <i> --client-secret <s>
  --api-user <u> --api-password <p>` is run with a secrets key
- **THEN** the credential is stored with the four values sealed, and none is printed back

#### Scenario: Mixing a provider's flags is refused
- **WHEN** `machinator cloud credential add --provider contabo --token <t>` is run
- **THEN** it is refused with a message naming the four values Contabo needs

#### Scenario: Removing a Contabo server says the instance was cancelled
- **WHEN** `machinator cloud server remove <server>` is run for a `contabo` server
- **THEN** it prints that the instance was cancelled and runs until the end of its period
