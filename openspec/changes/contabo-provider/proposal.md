## Status

Backlog since 2026-09-20, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on a Contabo account with API credentials, the owner's to open.

## Why

**What.** Contabo as a third provider in cloud provisioning: a `contabo` client in `internal/hub/cloud`
implementing the same five-method `Provider` (`CreateServer`, `GetServer`, `DeleteServer`, `RebootServer`,
`Options`), the constant and the database check that admit it, and the two
things it does differently from the other two — it authenticates with four values rather than one, and its
delete is a cancellation that takes effect at the end of a billing period rather than a deletion that takes
effect now.

**Why this shape.** `internal/model/cloud.go` already says what a third provider costs: "a third is a new
constant here, a new client in internal/hub/cloud, and a CHECK in the next migration". The `cloud-provisioning`
spec already has the `Provider` interface every client implements, the cloud-init installer path each one
passes as user data, the encryption a credential is held under, and the requirement that says none of this has
been verified against a real account. Contabo joins all four unchanged. Nothing above `internal/hub/cloud`
learns a third name.

**Why it waits.** Nothing waits on a person for the code. It waits, as the other two do, on an account: this
client is written from Contabo's own public API documentation and is unverified in exactly the sense the
existing requirement means. `verify-cloud-providers` is the change that settles it, and its scope grows by one
sentence: **it also exchanges real requests with a real Contabo account, and settles in particular whether the
token endpoint takes the password grant this client sends, what status a cancelled instance reports and for
how long, and which region and product identifiers are real.**

## What Changes

- Adds `model.Contabo` (`"contabo"`) to `model.CloudProvider` and to `model.CloudProviders`.
- Adds `internal/hub/cloud/contabo.go`, a third implementation of the same `CreateServer`, `GetServer`,
  `DeleteServer` and `Options` interface, reached from nowhere else.
- Adds an OAuth2 token exchange against `https://auth.contabo.com/auth/realms/contabo/protocol/openid-connect/
  token`, cached until it expires, because Contabo is the first provider here that is not a bearer token on
  its own.
- Adds a four-secret credential for `contabo` alone: client id, client secret, API user and API password,
  sealed into the one encrypted column `cloud_credentials` already has, as JSON, with no schema change and no
  re-encryption of the rows already there.
- Adds the `x-request-id` UUID every Contabo request carries, generated from `crypto/rand` and formatted by
  hand — a UUID library would be a fourth dependency, and go.mod's three are the whole list.
- Adds the rule that a Contabo delete is a **cancellation**: the machine keeps running and keeps being billed
  until the period ends, and the proposal, the event and the operator's own screen say so.
- Adds the next unused migration: the `provider` CHECK on `cloud_credentials` and on `cloud_servers` gains
  `contabo`. Nothing else in the schema changes.
- Adds `contabo` to `machinator cloud credential add --provider`, with the four flags that go with it.
- Adds no route, no MCP tool, no command kind and no table.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `cloud-provisioning`: gains the Contabo client, its authentication, its request conventions, its static
  options and its cancellation semantics; the catalogue, the credential and the unverified requirements each
  grow from two providers to three.
- `cli`: `machinator cloud credential add` accepts `--provider contabo` and its four secrets.

## Prerequisites

A Contabo account with API credentials enabled — the client id and secret from the customer control panel and
the API user and password set there (Blagoj). Nothing is verified without it; see `verify-cloud-providers`,
whose scope this change extends by the sentence in its Why.

## Impact

Builds on `cloud-provisioning`. Touches the `cloud-provisioning` and `cli` specs. One migration, the next
unused number: `provider` CHECK widened on `cloud_credentials` and `cloud_servers`. No new `model.CommandKind`,
no new route, no new MCP tool, no new table, no new column. `internal/model/cloud.go`, `internal/hub/cloud/`
and the credential handling in `internal/hub` change; nothing above `internal/hub/cloud` does.

Two records are edited by hand where a delta would be worse than the edit. The `api` spec's route table states
`POST /api/cloud/credentials`'s body as `{provider, name, token}`; the Contabo keys are added to that one row,
and this change carries no `api` delta because the table is one requirement of some 150 rows and transcribing
it while other changes are editing the same file risks corrupting a contract to add a key to it. The Contabo
body is spelled verbatim in this change's `cloud-provisioning` delta instead. The `cloud-provisioning`
requirements titled "The provider catalogue is Hetzner Cloud and DigitalOcean" and "Neither cloud provider
adapter has been verified against a real account" keep those titles in the delta so the modification matches
the requirement it modifies; both titles are corrected to name three providers when the change is archived,
which is the hand pass `openspec/config.yaml`'s archive guidance already asks for.

## Decisions for the owner

1. Does the Contabo client implement `RebootServer`, and with which call? `provisioned-servers-in-projects` added the
   method to the `Provider` interface and gave Hetzner Cloud and DigitalOcean a soft reboot; Contabo's API has a
   restart action on an instance that this change has not read against its documentation or an account. The answer
   is settled before the build: until it is, the `cloud-provisioning` delta lists no reboot call for Contabo and
   `reboot_server` on a `contabo` server has no defined answer.
