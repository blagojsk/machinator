## ADDED Requirements

### Requirement: Contabo authenticates with a token it has to ask for first

Contabo is the first provider here whose credential is not a bearer token. The client SHALL exchange four
values for an access token at `https://auth.contabo.com/auth/realms/contabo/protocol/openid-connect/token`,
form-encoded, before any call to the API:

| Field | Value |
|---|---|
| `client_id` | the credential's client id |
| `client_secret` | the credential's client secret |
| `username` | the credential's API user |
| `password` | the credential's API password |
| `grant_type` | `password` |

The response's `access_token` SHALL be sent as `Authorization: Bearer` on every API call, and its `expires_in`
SHALL be honoured: the token SHALL be cached on the client and re-exchanged 60 seconds before it expires, so a
poll every 30 seconds does not fetch a token every 30 seconds. A token exchange that fails SHALL be one
`cloud.Error` like every other failure, carrying the endpoint's own message and never the four values that
were sent.

This is a password grant, not the client-credentials grant its four fields resemble, and it is written from
Contabo's published documentation rather than from an exchange with a real account — see the requirement on
what has and has not been verified.

#### Scenario: A cached token is reused across calls
- **WHEN** the Contabo client makes a second call while its access token has more than 60 seconds left
- **THEN** it reuses the cached token rather than exchanging the credential again

#### Scenario: A failed token exchange never logs the credential
- **WHEN** the token exchange is refused
- **THEN** the resulting `cloud.Error` carries the endpoint's own message
- **AND** neither the client secret nor the API password appears in it or in any log line

### Requirement: A Contabo credential is four secrets held in the column that already exists

`cloud_credentials` SHALL gain no column. For `contabo` the encrypted secret SHALL be a JSON object —
`{"client_id", "client_secret", "api_user", "api_password"}` — sealed under exactly the key and additional data
a single token is sealed under today, and for `hetzner` and `digitalocean` it SHALL stay the bare token it
already is, so no row already written is re-encrypted or migrated. Which shape a credential holds SHALL be
decided by its own `provider` and nowhere else.

Creating one SHALL carry those four keys instead of `token`: `POST /api/cloud/credentials` with `{"provider":
"contabo", "name", "client_id", "client_secret", "api_user", "api_password"}`, and `token` SHALL stay the key
the other two providers use. A key is added, never renamed. A `contabo` credential created with `token`, or a
`hetzner` one created with the four keys, SHALL be refused with a message naming what that provider wants.

A read SHALL show what it shows today and no more: name and provider, never a secret, whichever shape it is.

#### Scenario: A Contabo credential is created with four secrets
- **WHEN** a credential is created with `provider` `contabo` and the four keys
- **THEN** they are sealed as one JSON object into the existing encrypted column

#### Scenario: A Contabo credential created with a bare token is refused
- **WHEN** a credential is created with `provider` `contabo` and a `token` key
- **THEN** it is refused with a message naming the four values Contabo needs

#### Scenario: A Contabo credential read back shows no secret
- **WHEN** a `contabo` credential is read by the CLI, the API or the dashboard
- **THEN** only its name and provider are shown, exactly as for the other two providers

### Requirement: Every Contabo request carries an `x-request-id`

Every call the Contabo client makes — the token exchange included — SHALL carry an `x-request-id` header whose
value is a version 4 UUID, a fresh one per request. It SHALL be generated from `crypto/rand` and formatted in
this package: sixteen random bytes, the version and variant bits set, printed as
`8-4-4-4-12` lowercase hexadecimal. No dependency SHALL be added for it; go.mod's three are the whole list.

The value SHALL be recorded on a failure's `cloud.Error` so a support conversation with Contabo can name the
request, and it SHALL be the one thing about a request that is logged: not the body, which carries the
cloud-init that embeds a host token, and not the bearer token.

#### Scenario: Two requests carry two different request ids
- **WHEN** the Contabo client makes two calls
- **THEN** each carries its own freshly generated `x-request-id`

#### Scenario: A failure names the request id and nothing else about the request
- **WHEN** a Contabo call fails
- **THEN** the `cloud.Error` carries Contabo's own message and the `x-request-id` that was sent
- **AND** it carries neither the request body nor the bearer token

### Requirement: A Contabo delete is a cancellation at the end of a period

`DELETE /compute/instances/{instanceId}` SHALL be understood as Contabo means it: the instance is **cancelled**,
and it keeps running and keeps being billed until the end of the period already paid for. It is not the
immediate destruction `DELETE /servers/{id}` and `DELETE /droplets/{id}` are, and the difference SHALL be
stated everywhere a person can ask for it rather than discovered on an invoice.

`Service.DeleteServer` SHALL behave the same way it does for the other two providers — mark the row `deleting`,
ask the provider, remove the machinator host the server reported as, mark the row `deleted`, write the `action`
event and the `server_deleted` event — because the operator asked for the server to be gone and the host they
were monitoring is gone. The `server_deleted` event for a `contabo` server SHALL say in its message that the
instance was cancelled and runs until its period ends, and the CLI, the API's response and the dashboard SHALL
say the same when a `contabo` server is removed.

One consequence SHALL be stated rather than left to be found: the machine keeps running with an agent on it
whose host no longer exists, so that agent's reports are answered 401 until the machine is stopped. That is the
same answer any removed host's agent gets.

The ticker SHALL treat a Contabo instance whose status reports it cancelled as gone, exactly as it treats a 404
from the other two, so an interrupted delete that is retried finishes rather than looping.

#### Scenario: Deleting a Contabo server says what deletion means there
- **WHEN** `Service.DeleteServer` deletes a `contabo` server
- **THEN** the instance is cancelled at Contabo, the machinator host is removed and the row is marked `deleted`
- **AND** the `server_deleted` event says the instance runs until the end of its period

#### Scenario: A cancelled instance is treated as gone by the ticker
- **WHEN** the 30-second ticker retries a `deleting` Contabo server and Contabo reports the instance cancelled
- **THEN** the server is treated as already deleted, as a 404 is for the other two providers

### Requirement: Contabo's options come from one call and one compiled-in table

Contabo publishes images as an endpoint and publishes regions and products as documentation, so `Options` SHALL
answer from both: images from `GET /compute/images`, and regions and products from a table in
`internal/hub/cloud/contabo.go` transcribed from Contabo's own published documentation, each entry carrying the
date it was transcribed. The regions transcribed SHALL be `EU`, `UK`, `US-central`, `US-east`, `US-west`,
`SIN`, `AUS`, `IND` and `JPN`.

Product identifiers SHALL NOT be frozen in this spec. They are a price list, they change without an API to ask,
and a list copied into a requirement would be wrong before anybody noticed. `CreateRequest.Size` SHALL be
passed to `productId` untouched, so a product the table has never heard of still provisions and the table is
only ever a convenience for whoever is choosing.

#### Scenario: Options answers with images from the API and regions from the table
- **WHEN** `Options` is called on the Contabo client
- **THEN** the images come from `GET /compute/images` and the regions and products from the compiled-in table

#### Scenario: A product id the table does not list still provisions
- **WHEN** a create names a `productId` that is not in the compiled-in table
- **THEN** it is sent to Contabo unchanged rather than refused locally

## MODIFIED Requirements

### Requirement: The provider catalogue is Hetzner Cloud and DigitalOcean

There SHALL be three providers, and each provider client SHALL call only its own base URL and the calls listed
for it:

| Provider | Base URL | Calls |
| --- | --- | --- |
| Hetzner Cloud | `https://api.hetzner.cloud/v1` | `POST /servers`, `GET /servers/{id}`, `DELETE /servers/{id}`, `POST /servers/{id}/actions/reboot`, `GET /locations`, `GET /server_types`, `GET /images?type=system` |
| DigitalOcean | `https://api.digitalocean.com/v2` | `POST /droplets`, `GET /droplets/{id}`, `DELETE /droplets/{id}`, `POST /droplets/{id}/actions`, `GET /regions`, `GET /sizes`, `GET /images?type=distribution` |
| Contabo | `https://api.contabo.com/v1` | `POST /compute/instances`, `GET /compute/instances/{id}`, `DELETE /compute/instances/{id}`, `GET /compute/images`; regions and products come from a compiled-in table, and the access token from `https://auth.contabo.com/auth/realms/contabo/protocol/openid-connect/token` |

Whether the Contabo client implements `RebootServer`, and with which call, is not settled here: the owner decides
it before the build (`proposal.md`, decision 1), and until then this table lists no reboot call for Contabo.

Contabo's create SHALL send `imageId` for the image, `productId` for the size, `region` for the region,
`sshKeys` for the keys and `userData` for the `#cloud-config` body `internal/hub/cloud.CloudInit` builds — the
same body the other two receive, under each of their own names for the field. Its read SHALL take the status
and the IPv4 address out of the instance Contabo answers with, mapping its own status words onto
`cloud.Server.Status` the way the other two clients map theirs.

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
- **WHEN** either the Hetzner Cloud or the DigitalOcean client's `RebootServer` is called
- **THEN** Hetzner Cloud is sent `POST /servers/{id}/actions/reboot` and DigitalOcean
  `POST /droplets/{id}/actions` with the body `{"type": "reboot"}`
- **AND** neither is sent a power-off, a power-cycle or a reset

#### Scenario: Contabo calls
- **WHEN** the Contabo provider creates, reads or deletes a server, or lists its images
- **THEN** it calls `POST /compute/instances`, `GET /compute/instances/{id}`, `DELETE /compute/instances/{id}`
  or `GET /compute/images` against `https://api.contabo.com/v1`
- **AND** it reaches no host but `api.contabo.com` and `auth.contabo.com`

#### Scenario: The same cloud-init reaches Contabo as reaches the other two
- **WHEN** a Contabo server is created
- **THEN** the `#cloud-config` body is sent as `userData`, unchanged from what the other two providers are sent

### Requirement: Neither cloud provider adapter has been verified against a real account

No client SHALL be treated as verified against a real Hetzner Cloud, DigitalOcean or Contabo account: nothing in
this capability has exchanged a request with one yet. Every client SHALL instead be written from the providers'
own public API references, with the request and response shapes taken from `internal/hub/cloud/testdata`'s
fixtures. Verifying them against real accounts is planned future work, the same shape as verifying the payments
adapter — see the `payments` spec.

Contabo SHALL carry the same caveat and three of its own, because more of it rests on documentation than on an
endpoint: that the token endpoint accepts the password grant this client sends and returns `expires_in`; that a
cancelled instance reports a status this client recognises as gone, and how long it keeps reporting anything at
all; and that the transcribed region identifiers and the product identifiers an operator will type are real.

#### Scenario: The provider clients are built from public references, not a live account
- **WHEN** a test exercises a Hetzner Cloud, DigitalOcean or Contabo client
- **THEN** it does so against fixtures taken from the providers' own published API references
- **AND** no request has been exchanged with a real account

#### Scenario: Contabo's own unverified answers are named
- **WHEN** somebody asks what the Contabo client assumes
- **THEN** the token grant and its expiry, the status a cancelled instance reports, and the region and product
  identifiers are named as the answers a real account has not yet given
