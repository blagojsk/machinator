## Status

Backlog since 2026-09-13, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on a Hetzner Cloud project token and a DigitalOcean token, the owner's to provide.

## Why

**What.** Exchange real requests with a real Hetzner Cloud project and a real DigitalOcean account and settle
what `internal/hub/cloud` had to read from the providers' own public API references rather than from a live
response: the exact shape of a create, get, delete and options response for each, which status a failed or
cancelled create actually reports as opposed to the placeholder `serverIsRunning`/`serverFailed` guesses in
`internal/hub`, how long a real create takes to reach an address, and whether a delete answers synchronously or
leaves the ticker's own retry as the only path that ever completes it. Each answer either confirms a shape
already assumed or corrects the client under it.

**Why it waits.** There is nothing to verify against: no Hetzner Cloud project and no DigitalOcean account
exists to provision a real server on, and provisioning has a real-world consequence — a machine billed by the
hour — that a payments-style sandbox does not soften. The clients are written from each provider's own public
documentation, which is what a real account settles.

## What Changes

- Exchanges real requests with a real Hetzner Cloud project and a real DigitalOcean account to settle what
  `internal/hub/cloud` had to read from the providers' own public API references rather than from a live
  response.
- For each answer, confirms the shape already assumed or corrects the client under it.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None.

## Prerequisites

A Hetzner Cloud project token and a DigitalOcean token (Blagoj).

## Impact

Builds on `cloud-provisioning`.
