## Status

Proposed 2026-12-10 on `feat/cert-expiry` (owner, in chat: a certificate-expiry warning, "New branch, agent-side").
Built after `fleet-self-monitoring` (PR #154) merges, since it reuses that change's monitor-only agent and its
hub-restart-safe alert tracking.

## Why

Every proxied site on the watched hosts serves a Let's Encrypt certificate that certbot renews (certbot, webroot,
`certbot.timer`), and the domain moves to Cloudflare Full (strict). An expired or invalid origin certificate
already fails an uptime check, as Cloudflare's 526 through the public URL, but only once the site is down. Watching
`certbot.service` catches a renewal that fails, not one that succeeds while the proxy keeps serving the
old certificate, nor a name that certbot does not cover.

A check from the hub sees Cloudflare's edge certificate, not the origin's, and reaching an origin's port 443 from
the hub depends on each origin's firewall. The agent already runs on every host and only ever connects out; a TLS
handshake to its own `127.0.0.1:443` with a site's name sees exactly what the origin serves.

## What Changes

- **Certificate list.** `--certs` / `MACHINATOR_AGENT_CERTS`, comma-separated `name[@host:port]` entries (address
  default `127.0.0.1:443`). The agent completes a TLS handshake to the address with the name as SNI, verifies the
  served chain against the system roots and the name, and reports `name`, `not_after` and `error` per entry as
  `model.Report.Certificates`. Each entry is looked up at most once an hour; the reports in between repeat the last
  result.
- **Alerts.** The hub raises `cert_expiring` (warning) when a verified certificate has less than
  `--cert-warn` / `MACHINATOR_HUB_CERT_WARN` (default `336h`, 14 days) left, resolved by `cert_renewed`; and
  `cert_invalid` (critical) when the handshake or the verification fails, resolved by `cert_valid`. Four new event
  kinds, two new alert pairs. Events are raised on a change of state only.
- No command kind, route, tool, table, column or migration is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agent`: certificate collection.
- `hub`: certificate events and their alert pairs.
- `configuration`: `MACHINATOR_AGENT_CERTS` and `MACHINATOR_HUB_CERT_WARN`.
