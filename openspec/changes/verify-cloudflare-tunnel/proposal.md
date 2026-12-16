## Status

Backlog since 2026-09-13, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on a Cloudflare account with a zone and an API token that may edit tunnels and DNS, the owner's to provide.

## Why

**What.** Exchange real requests with a real Cloudflare account and zone and settle what
`internal/hub/tunnel` had to read from Cloudflare's own public API reference rather than from a live response:
whether `POST /accounts/{account}/cfd_tunnel` returns the connector token inline or only from `…/{id}/token`,
which is why the client asks for it separately when it is missing; that a `config_src` of `cloudflare` really
does make `PUT …/{id}/configurations` the whole of the ingress, so the host holds no configuration file;
whether a proxied CNAME onto `<tunnel id>.cfargotunnel.com` is enough for a name to reach the connector, or an
account-level hostname route is needed as well; what a delete answers for a tunnel that still has a connector
attached; and which of the account's own error codes mean "try again" as opposed to "this will never work".
Each answer either confirms a shape already assumed or corrects the client under it. The relay half needs none
of this: it was driven against a real `sshd` and a real Caddy container — see the `tunnels` spec.

**Why it waits.** There is nothing to verify against: no Cloudflare account with a zone exists to create a
tunnel in, and a tunnel has a real-world consequence — a public name answering — that a sandbox does not
soften.

## What Changes

- Exchanges real requests with a real Cloudflare account and zone to settle what `internal/hub/tunnel` had to
  read from Cloudflare's own public API reference rather than from a live response.
- For each answer, confirms the shape already assumed or corrects the client under it.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None.

## Prerequisites

A Cloudflare account with a zone and an API token that may edit tunnels and DNS (Blagoj).

## Impact

Builds on `tunnels`.
