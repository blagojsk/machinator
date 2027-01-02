# Cloud provisioning

## Purpose

Cloud provisioning creates a server at Hetzner Cloud or DigitalOcean with the agent installed by cloud-init, places it
in a project, reboots it and
deletes it again. It covers `Service.ProvisionServer`, `Service.RebootServer` and `Service.DeleteServer`, the ticker
that watches a
server through its provider-side lifecycle, and the provider clients themselves.

## Requirements

### Requirement: Provisioning creates the machinator host before the provider is asked

`Service.ProvisionServer` SHALL create the machinator host first — its token generated once here and shown to no
person, only ever written into the new server's cloud-init — then build the `#cloud-config` body
(`internal/hub/cloud.CloudInit`), made of a `write_files` entry and one `runcmd`. The entry writes
`MACHINATOR_AGENT_TOKEN=<token>`, and `MACHINATOR_GITHUB_TOKEN` from the hub's own when set, for a private deployment of
machinator's own repository, to a root-owned file of mode 0600 under `/run/machinator`. The `runcmd` fetches the
installer to a file and runs it as `agent --hub <public URL> --env-file <that file>`, then removes the installer and the
file, so neither token is on any command line. It SHALL ask the credential's own provider to create the server, store
the row as `creating`, and write an `action` event naming the caller. The host itself SHALL go online through the
ordinary agent path, the first time it reports — `ProvisionServer` SHALL NOT wait for that.

Where the request named a project, the project and the environment SHALL be resolved, and the caller's right
to place a server there decided, before anything is created: a project the caller may not place into is
refused before a host exists, not after. The server row SHALL then be stored carrying `project_id` and
`environment_id`. A project or an environment deleted between that check and the row being stored SHALL be
handled as every other failure to store the row is: the server just created is deleted at its provider, the
host is removed, and the call answers 404.

#### Scenario: The host's token is never shown to a person
- **WHEN** `Service.ProvisionServer` creates the machinator host for a new server
- **THEN** the token is generated once and written only into the server's cloud-init, in a `write_files` entry and
  in no `runcmd` argument
- **AND** no person is shown the token

#### Scenario: Provisioning does not wait for the agent to report
- **WHEN** `Service.ProvisionServer` has stored the server row as `creating` and asked the provider to create it
- **THEN** the call returns without waiting for the new host's agent to report in

#### Scenario: A bad project is refused before a machine is created
- **WHEN** a provision request names a project the organization does not hold
- **THEN** it answers 404 before any host row is written and before the provider is asked for anything

#### Scenario: A project deleted while the provider was creating the server
- **WHEN** the project a provision request named is deleted after the provider has created the server and
  before its row is stored
- **THEN** the server is deleted at its provider, the host is removed, and the call answers 404

### Requirement: A ticker polls in-flight servers and reacts to provider-reported state

A ticker every 30 seconds, started by `Service.Run` beside the other three, SHALL poll every server still
`creating` or `deleting`, across every organization, through
`Store.Across().CloudServersInFlightAcrossOrganizations`. A server that has come up with an address SHALL move to
`running` and raise `server_provisioned` (info); one the provider reports as failed SHALL move to `failed` and
raise `server_failed` (critical) — both state changes with no actor, exactly as a unit failing raises
`unit_failed`.

#### Scenario: A server that comes up moves to running
- **WHEN** the 30-second ticker polls a `creating` server and the provider reports it up with an address
- **THEN** the server row moves to `running`
- **AND** a `server_provisioned` event of severity info is raised with no actor

#### Scenario: A server the provider reports as failed raises a critical event
- **WHEN** the 30-second ticker polls a `creating` server and the provider reports it failed
- **THEN** the server row moves to `failed`
- **AND** a `server_failed` event of severity critical is raised with no actor

### Requirement: Deleting a server removes the machinator host and marks the row deleted

`Service.DeleteServer` SHALL mark a server `deleting`, ask the provider to delete it, remove the machinator host
it reported as, mark the row `deleted`, and write an `action` event and a `server_deleted` event. Removing the
host SHALL remove that host's own tags with it — see the `projects` spec, where that rule is stated for every
target of a tag.

The server row SHALL keep its `project_id` and `environment_id` after the delete, as it keeps everything else:
the row is history, and history that forgets where the machine was is worth less than history that remembers.
It keeps them for as long as the project and the environment themselves exist.

#### Scenario: Deleting a server removes its machinator host
- **WHEN** `Service.DeleteServer` is called for a `running` server
- **THEN** the provider is asked to delete the server
- **AND** the machinator host the server reported as is removed
- **AND** the server row is marked `deleted`

#### Scenario: A deleted server still says where it was
- **WHEN** a server provisioned into a project is deleted
- **THEN** its row, marked `deleted`, still carries that `project_id` and `environment_id`

#### Scenario: Deleting a server removes the tags on its host
- **WHEN** a server whose host a person had tagged is deleted
- **THEN** that host's tags are removed with the host, in the same transaction

### Requirement: An interrupted deletion is retried by the same ticker

A delete interrupted between asking the provider and finishing the row — a crash, a provider briefly unreachable
— SHALL leave the row `deleting`, which the same 30-second ticker SHALL retry on its next tick, treating a 404
from the provider as already gone.

#### Scenario: A crash mid-delete leaves the row for the ticker to finish
- **WHEN** the hub crashes after asking the provider to delete a server but before marking the row `deleted`
- **THEN** the row is left `deleting`
- **AND** the 30-second ticker retries the delete on its next tick

#### Scenario: A 404 from the provider on retry is treated as already gone
- **WHEN** the ticker retries a `deleting` server and the provider answers 404
- **THEN** the server is treated as already deleted

### Requirement: A provider is reached only from `internal/hub/cloud`

`internal/hub/cloud` SHALL be where a provider is reached, and nowhere else: `Provider` SHALL be the interface —
`CreateServer`, `GetServer`, `DeleteServer`, `RebootServer`, `Options` — every call bearer-authenticated with
the credential's own token over `net/http` with a base URL parameter, so a test drives each client through
`httptest` with no network at all. Every failure SHALL be one `cloud.Error`, the provider's own message and
never a request body — which could carry the cloud-init a create call sent — or the bearer token, neither of
which this package SHALL ever log.

#### Scenario: A provider failure never logs the request body or the bearer token
- **WHEN** a call to a provider fails
- **THEN** the resulting `cloud.Error` carries the provider's own message
- **AND** neither the request body nor the bearer token is logged

#### Scenario: A provider client is tested with no real network
- **WHEN** a test drives a `Provider` implementation in `internal/hub/cloud`
- **THEN** it does so through `httptest`, with no network call ever made

#### Scenario: Every client implements the reboot
- **WHEN** a new provider client is added to `internal/hub/cloud`
- **THEN** it implements `RebootServer` along with the other four methods, or it does not compile

### Requirement: The provider catalogue is Hetzner Cloud and DigitalOcean

Each provider client SHALL call only its own base URL and the calls listed for it:

| Provider | Base URL | Calls |
| --- | --- | --- |
| Hetzner Cloud | `https://api.hetzner.cloud/v1` | `POST /servers`, `GET /servers/{id}`, `DELETE /servers/{id}`, `POST /servers/{id}/actions/reboot`, `GET /locations`, `GET /server_types`, `GET /images?type=system` |
| DigitalOcean | `https://api.digitalocean.com/v2` | `POST /droplets`, `GET /droplets/{id}`, `DELETE /droplets/{id}`, `POST /droplets/{id}/actions`, `GET /regions`, `GET /sizes`, `GET /images?type=distribution` |

#### Scenario: Hetzner Cloud calls
- **WHEN** the Hetzner Cloud provider creates, reads, reboots or deletes a server, or lists its options
- **THEN** it calls `POST /servers`, `GET /servers/{id}`, `POST /servers/{id}/actions/reboot`,
  `DELETE /servers/{id}`, `GET /locations`, `GET /server_types` or `GET /images?type=system` against
  `https://api.hetzner.cloud/v1`

#### Scenario: DigitalOcean calls
- **WHEN** the DigitalOcean provider creates, reads, reboots or deletes a server, or lists its options
- **THEN** it calls `POST /droplets`, `GET /droplets/{id}`, `POST /droplets/{id}/actions`,
  `DELETE /droplets/{id}`, `GET /regions`, `GET /sizes` or `GET /images?type=distribution` against
  `https://api.digitalocean.com/v2`

#### Scenario: A reboot sends the soft reboot and nothing else
- **WHEN** either client's `RebootServer` is called
- **THEN** Hetzner Cloud is sent `POST /servers/{id}/actions/reboot` and DigitalOcean
  `POST /droplets/{id}/actions` with the body `{"type": "reboot"}`
- **AND** neither is sent a power-off, a power-cycle or a reset

### Requirement: A credential is encrypted at rest and never returned by a read

A credential (`cloud_credentials`) SHALL be one provider account's token, encrypted at rest the same way a
variable's value is (`internal/hub/store/secrets.go`) — under a key derived per organization from
the hub's secrets key (`security` spec), the organization id as the AEAD's additional data — and SHALL NOT be returned
by any
read: the CLI, the API and the dashboard SHALL all show a credential by its name and provider only.

#### Scenario: A credential's token is never shown after it is set
- **WHEN** a credential is read back by the CLI, the API or the dashboard
- **THEN** only its name and provider are shown
- **AND** its token is not returned

### Requirement: A deleted server's row is retained as history

A server (`cloud_servers`) SHALL keep its row after it is deleted, `deleted_at` set, the same choice a revoked
token's row makes, so `list_cloud_servers` and `cloud server list` SHALL be the history as well as the current
fleet.

#### Scenario: A deleted server still appears in the listing
- **WHEN** `cloud server list` is run after a server has been deleted
- **THEN** the deleted server's row still appears, with `deleted_at` set

### Requirement: Neither cloud provider adapter has been verified against a real account

Neither client SHALL be treated as verified against a real Hetzner Cloud or DigitalOcean account: nothing in this
capability has exchanged a request with one yet. Both clients SHALL instead be written from the providers' own
public API references, with the request and response shapes taken from `internal/hub/cloud/testdata`'s fixtures.
Verifying it against real accounts is planned future work, the same shape as verifying the payments adapter — see
the `payments` spec.

#### Scenario: The provider clients are built from public references, not a live account
- **WHEN** a test exercises a Hetzner Cloud or DigitalOcean client
- **THEN** it does so against fixtures taken from the providers' own published API references
- **AND** no request has been exchanged with a real account

### Requirement: Configuration for the public URL, the installer URL and a private repository token

`MACHINATOR_HUB_PUBLIC_URL`/`--public-url` SHALL be the URL a provisioned server's agent reaches this hub at;
empty SHALL refuse `ProvisionServer` with a clear message, since there is no point creating a server whose agent
has nowhere to report to. `MACHINATOR_HUB_INSTALLER_URL`/`--installer-url` SHALL be where cloud-init fetches
`deploy/install.sh` from, default
`https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh`.
`MACHINATOR_GITHUB_TOKEN`/`--github-token` SHALL be sent to the installer for a private deployment of
machinator's own repository — see the `configuration` spec.

#### Scenario: Provisioning is refused with no public URL configured
- **WHEN** `Service.ProvisionServer` is called with `MACHINATOR_HUB_PUBLIC_URL` empty and no `--public-url` given
- **THEN** provisioning is refused with a message naming the missing public URL

#### Scenario: The installer URL defaults to the published install script
- **WHEN** `MACHINATOR_HUB_INSTALLER_URL`/`--installer-url` is not given
- **THEN** cloud-init fetches the installer from
  `https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh`

### Requirement: A provisioned server names a project and an environment

`cloud_servers` SHALL carry `project_id` and `environment_id`, both nullable, `project_id` referencing
`projects(id)` and `environment_id` referencing `environments(id)`, each `ON DELETE SET NULL`. They SHALL be
added by the next unused migration, every statement guarded, and nothing else in the schema SHALL change. The
table SHALL carry no check tying the two columns together: deleting a project sets `project_id` null and,
through the cascade that deletes its environments, `environment_id` null, in an order the database does not
promise, and a check would refuse one of the two orders. The rule that an environment is not named without
its project SHALL be kept where the row is written instead: `OrgStore.AddCloudServer` SHALL store a project
only when the organization holds it and an environment only when it belongs to that project, and SHALL answer
`store.ErrNotFound` and write no row otherwise.

Every surface that provisions SHALL accept the placement and every surface that reads a server SHALL return
it:

| Surface | Addition |
|---|---|
| `POST /api/cloud/servers` | body gains optional `project` and `environment`, each an id or a name |
| `GET /api/cloud/servers`, `GET /api/cloud/servers/{id}` | each `CloudServer` gains `project_id` and `environment_id`, `""` when it has none |
| `provision_server` | input gains optional `project` and `environment`, each an id or a name |
| `list_cloud_servers`, `get_cloud_server` | each `CloudServer` gains `project_id` and `environment_id` |
| `machinator cloud server add` | gains optional `--project <p>` and `--env <e>`; `server list` gains a `PLACEMENT` column |
| `POST /cloud` | the form gains one optional select named `placement` |

Keys are added and nothing is renamed or removed. A `project` SHALL be resolved through
`Service.ResolveProject` and an `environment` through `Service.ResolveEnvironment` inside that project, like
every other `{project}` and `{env}` in this system. An `environment` named without a `project` SHALL be
refused with 400 `an environment needs its project`. A project or an environment the calling organization
does not hold SHALL answer 404, exactly as any other resource in another organization does, and an
environment belonging to a different project SHALL answer 404 too.

The placement SHALL be fixed when the server is created. Nothing in this capability moves a server to another
project, and nothing writes a tag for it: the record of where a server belongs is these two columns and
nothing else.

#### Scenario: A server is provisioned into a project and an environment
- **WHEN** `POST /api/cloud/servers` is called with `project` and `environment` the organization holds
- **THEN** the `cloud_servers` row carries that project id and environment id
- **AND** the answer carries them as `project_id` and `environment_id`

#### Scenario: A server provisioned without a project keeps none
- **WHEN** a server is provisioned with neither `project` nor `environment`
- **THEN** its `project_id` and `environment_id` are `""` in every read, and the row's columns are NULL
- **AND** no tag is written on the host it becomes

#### Scenario: An environment without a project is refused
- **WHEN** a provision request names an `environment` and no `project`
- **THEN** it answers 400 `an environment needs its project`, and no host is created

#### Scenario: Another organization's project answers 404
- **WHEN** a provision request names a project id another organization holds
- **THEN** the request answers 404, disclosing nothing about whether it exists

#### Scenario: An environment of another project answers 404
- **WHEN** a provision request names a project and the id of an environment that belongs to a different
  project of the same organization
- **THEN** the request answers 404 and no host is created

#### Scenario: Deleting the project leaves the server unplaced
- **WHEN** a project that a server was provisioned into is deleted
- **THEN** the delete succeeds, and the server's `project_id` and `environment_id` are both NULL
- **AND** the server row, its host and its status are otherwise unchanged

#### Scenario: Deleting the environment leaves the project
- **WHEN** the environment a server was provisioned into is deleted and its project is not
- **THEN** the server's `environment_id` is NULL and its `project_id` is unchanged

### Requirement: A placement is written and read through project reach

Provisioning, deleting and rebooting a server SHALL stay organization-scoped writes under the organization
role, as the `project-access` spec states for cloud servers, and a token restricted to one project SHALL be
refused all three with 403 `forbidden: token is restricted to a project` before anything the request named is
looked up, a server placed in its own project included.

Naming a project when provisioning SHALL additionally need the effective role of `operator` in that project,
as the `project-access` spec defines it. A project the caller does not reach SHALL answer 404 and a project
it reaches as `viewer` SHALL answer 403, and both SHALL be answered before a host is created and before the
provider is asked for anything. A principal that reaches every project SHALL place a server under its scopes
alone.

A read of a server SHALL carry `project_id` and `environment_id` only to a caller that reaches that project.
To any other caller both SHALL be `""`, exactly as for a server that was never placed, on the API, the tools,
the `/cloud` page and the work notice alike, and the server itself SHALL stay in the listing: a cloud server
is organization-scoped and only its placement is the project's. The `action` event of a provisioning SHALL
NOT name the project or the environment, since the event log is read by every member.

A placement SHALL confer nothing. A grant on the project SHALL give no access to the host the server became,
to its terminal, its units or its containers beyond what the `project-access` spec already gives; a member
holding `operator` in the organization SHALL delete or reboot a server placed in a project they hold no grant
on; and nothing SHALL decide what may be deployed to a host from where its server was placed.

`machinator cloud server add` and `server list` run on the hub's own host against the database, with no
principal, as every management command does, and SHALL read and write the placement unnarrowed.

#### Scenario: A member places a server into a project they operate in
- **WHEN** a member holding `operator` in the organization and an `operator` grant on project `shop`
  provisions a server naming `shop`
- **THEN** the server is created and its row carries `shop`'s id

#### Scenario: A project the member does not reach answers 404
- **WHEN** a member holding `operator` in the organization and no grant on project `shop` provisions a server
  naming `shop`, by its id or by its name
- **THEN** the request answers 404, no host is created and the provider is not asked

#### Scenario: A viewer grant cannot place a server
- **WHEN** a member holding `operator` in the organization and a `viewer` grant on project `shop` provisions
  a server naming `shop`
- **THEN** the request answers 403, no host is created and the provider is not asked
- **AND** the same member provisions a server that names no project

#### Scenario: A restricted token places nothing, its own project included
- **WHEN** a token restricted to project `shop`, holding the `act` scope, calls `provision_server` naming
  `shop`
- **THEN** it is answered 403 `forbidden: token is restricted to a project` and nothing is created

#### Scenario: A caller who does not reach the project reads the server as unplaced
- **WHEN** a member with no grant on project `shop`, or a token restricted to another project, lists cloud
  servers and one of them was provisioned into `shop`
- **THEN** that server is in the listing with `project_id` and `environment_id` both `""`
- **AND** an owner reading the same listing sees both ids

#### Scenario: A placement gives no access to the host
- **WHEN** a member holding `operator` in the organization, whose only grant is on project `shop`, opens a
  terminal on the host of a server provisioned into `shop`
- **THEN** the hub answers 403, as the `project-access` spec states for a terminal on a host

### Requirement: A server can be rebooted at its provider

`Service.RebootServer` SHALL ask a server's own provider to reboot it, and SHALL be the one thing in
machinator that restarts a whole machine. It SHALL require the `act` scope, SHALL write an `action` event
naming the actor before the provider is asked — `cloud server <name> reboot requested by <actor>` — so a
reboot the provider accepted can never be without one, and SHALL raise a `server_rebooted` event (info,
carrying the host the server reports as) once the provider has accepted the call:
`cloud server <name> reboot accepted by <provider>`. A provider that refuses or cannot be reached SHALL leave
the `action` event, raise no `server_rebooted` event and answer the provider's own failure, a 429 or 5xx of
the provider's as 502 like every other provider call.

It SHALL be refused, before the provider is asked and before any event is written:

| Case | Answer |
|---|---|
| a server id or name the organization does not hold | 404 |
| a server whose status is not `running` | 409 `cloud server <name> is <status>, not running` |
| a token restricted to a project | 403 `forbidden: token is restricted to a project` |

A `running` server may have lost its credential, which can be removed while a server names it (`monitor-only`). No
refusal is specified for a missing one, since no reboot reaches the provider any more.

It exists because every other verb machinator has needs the agent on the host to carry it out, and a host that
has stopped answering is precisely the host whose agent cannot. `restart_unit` cannot reach a kernel that has
stopped scheduling; the provider can. `running` is the server's own status, which records that the provider
finished creating it, and SHALL NOT depend on whether the host is online: an offline host is the case this
verb is for.

A reboot SHALL NOT change the server's status or its row. The host goes offline and comes back through the
ordinary agent path, and whatever alert rule watches a host going offline fires as it would for any other
outage; this capability suppresses nothing.

`cloud.Provider` SHALL gain a fifth method, `RebootServer(ctx, id) error`, implemented by every client:

| Provider | Call |
|---|---|
| Hetzner Cloud | `POST /servers/{id}/actions/reboot`, no body |
| DigitalOcean | `POST /droplets/{id}/actions`, body `{"type": "reboot"}` |

A reboot SHALL be a soft one — the reboot every provider means by that word, an ACPI signal the machine may
honour or ignore — and SHALL NOT be a power cycle. A force-off is a separate verb with a separate risk to
data, and adding it is a separate change with its own argument. Neither call has been exchanged with a real
account, as the requirement on verification states for the rest of the client.

The surfaces SHALL be exactly three, each scoped to the caller's organization:

| Surface | Door | Answers |
|---|---|---|
| `POST /api/cloud/servers/{id}/reboot` | act | 202 with the `CloudServer`; `{id}` is an id or a name; no body |
| `reboot_server` | act | input `server` (an id or a name); the `CloudServer` |
| `POST /cloud/{id}/reboot` | `requireOperator` | a redirect to `/cloud` |

No command kind is added, since nothing is asked of any agent, and no CLI command is added: a management
command runs on the hub's own host, and the reboot is for whoever is not there.

#### Scenario: Rebooting a running server asks its own provider
- **WHEN** `POST /api/cloud/servers/{id}/reboot` is called by a token with `act` for a `running` server
- **THEN** that server's provider is asked to reboot it and the answer is 202 with the `CloudServer`
- **AND** an `action` event naming the caller and a `server_rebooted` event are written
- **AND** the server's status is still `running`

#### Scenario: A read-only token cannot reboot
- **WHEN** `reboot_server` is called by a token without `act`
- **THEN** the tool answers an error saying the `act` scope is required
- **AND** nothing is asked of the provider and no event is written

#### Scenario: A server that is not running is refused
- **WHEN** a reboot is requested for a server whose status is `creating`, `deleting`, `deleted` or `failed`
- **THEN** it answers 409 naming the status, the provider is not asked and no event is written

#### Scenario: A server in another organization answers 404
- **WHEN** a reboot names a server id another organization holds
- **THEN** it answers 404

#### Scenario: A provider that refuses leaves the request on record
- **WHEN** a reboot is requested for a `running` server and the provider answers 503
- **THEN** the request answers 502 with the provider's own message
- **AND** the `action` event naming the caller is in the event log and no `server_rebooted` event is

#### Scenario: A restricted token cannot reboot
- **WHEN** a token restricted to a project, holding the `act` scope, calls `reboot_server`
- **THEN** it is answered 403 `forbidden: token is restricted to a project` and the provider is not asked

### Requirement: The cloud page places a server, shows its placement and reboots it

The cloud page (`/cloud`) SHALL carry, in its provision form, one select named `placement`: an empty first
option for no project, then for every project the viewer may operate in an option for the project alone,
whose value is the project's id, and one for each of its environments, whose value is
`<project id>/<environment id>`. `POST /cloud` SHALL split that value and provision as the API does, and a
value naming a project the viewer does not reach SHALL redraw the page with the form's error and create
nothing.

The servers table SHALL gain a `Project` column showing `<project name> / <environment name>`, the project's
name alone where there is no environment, and `-` where the server has no placement or the viewer does not
reach its project.

Every row whose status is `running` SHALL carry a Reboot button beside Delete, a form posting to
`POST /cloud/{id}/reboot` behind a confirmation, shown to a role that may write and to no other. A refusal
SHALL redraw the page with the refusal's sentence. A viewer SHALL see the table and neither the form nor
either button, as today.

#### Scenario: An operator provisions into an environment from the page
- **WHEN** an owner chooses `shop / production` in the provision form and submits it
- **THEN** the server is created and its row shows `shop / production` in the `Project` column

#### Scenario: A member sees only the projects they operate in
- **WHEN** a member holding `operator` in the organization, with an `operator` grant on project `shop` and
  none on project `billing`, opens `/cloud`
- **THEN** the `placement` select offers `shop` and its environments and does not offer `billing`
- **AND** a server provisioned into `billing` shows `-` in the `Project` column

#### Scenario: A viewer sees no Reboot button
- **WHEN** a member holding `viewer` in the organization opens `/cloud`
- **THEN** the servers are listed, and the page carries no provision form, no Delete button and no Reboot
  button
- **AND** `POST /cloud/{id}/reboot` from that session answers 403 and the provider is not asked

#### Scenario: A reboot from the page
- **WHEN** an owner presses Reboot on a `running` server and confirms
- **THEN** the provider is asked to reboot it and the page is shown again with the server still `running`
