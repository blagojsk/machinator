## Context

The owner chose an agent-side check (2026-12-10). The agent runs on each watched host, reaches the hub outbound only
(CLAUDE.md: "Never open an inbound port on an agent"), and after `fleet-self-monitoring` may run monitor-only.

## Decisions

- **The agent dials its own origin.** A handshake to `127.0.0.1:443` with the site's name as SNI sees the certificate
  the local proxy serves. Rejected: a hub-side check option that connects to an origin IP with a forced SNI. It needs
  each origin to accept 443 from the hub's address, where an origin locked to Cloudflare's ranges refuses it.
- **Verified, not just read, in one handshake.** The agent sets `InsecureSkipVerify` and verifies in
  `VerifyConnection` itself: the leaf's `Verify` with the root pool, `DNSName: name` and the intermediates the server
  sent. That reads the leaf's `NotAfter` even when verification fails, and an expired, untrusted or wrong-name
  certificate is still an `error`, never accepted. `not_after` is absent (`null`) when no leaf was received.
  Rejected: reading `/etc/letsencrypt/live/*/cert.pem`, which misses a proxy that never reloaded; and a second,
  unverified handshake, which doubles the time a failing origin costs.
- **Looked up beside the report, never in it.** A goroutine owns the lookups and a mutex-guarded cache; `BuildReport`
  only reads the cache, so a slow or dead origin never delays a report past `OfflineAfter` or a self-update's grace.
  A verified entry is looked up again an hour after its last lookup, a failed one after five minutes; a handshake is
  bounded by 10s. The intervals are fixed, not settings.
- **Two failures before `error`.** A failed lookup reports `error` only when the one before it failed too, so a proxy
  restart does not raise a critical alert; until then the entry repeats its last result.
- **Roots and dialer are parameters.** `collect.Certificates` takes a root pool and a dial function, nil meaning the
  system roots and `net.Dialer`, so tests use generated certificates and `httptest` TLS servers.
- **Entries are validated at start.** `name` must be a DNS name (`[a-z0-9.-]`, a dot, no leading or trailing dot or
  hyphen per label, and not an IP address, which sends no SNI and is matched against IP SANs); `host:port` must
  parse with `net.SplitHostPort` and a numeric port; a name listed twice is refused, since the hub keys state on
  (host, name). A bad entry is a usage error naming it. No caller-supplied string reaches a shell (CLAUDE.md); the
  names come from the agent's own configuration, never from the hub.
- **The hub decides when to warn.** The agent reports raw dates; the threshold lives in one place, `--cert-warn` on
  the hub. A `not_after` already past is `invalid` whatever `error` says, so a certificate that expires between two
  lookups is not merely `expiring`. Rejected: a threshold per agent.
- **State changes only, without a table.** The hub keeps each (organization, host, name)'s last state in memory and
  emits only on a change, advancing the state only once every event of the change was stored (`Emit` returned nil),
  as the restart tracking of `fleet-self-monitoring` does; on a host's first report after a hub start it seeds the
  state from the organization's open `cert_expiring` and `cert_invalid` alerts. No migration (CLAUDE.md: never add one
  unasked). Rejected: a certificates snapshot table.
- **Two pairs, because an alert never escalates.** One open alert per (kind, host, subject) notifies once. A
  certificate that goes from `expiring` to `invalid` (it expired) must notify again, so `invalid` is its own kind.
  The transitions, with `E` an open `cert_expiring` and `I` an open `cert_invalid`:

  | From | To | Events |
  |---|---|---|
  | `ok` | `expiring` | `cert_expiring` |
  | `ok` | `invalid` | `cert_invalid` |
  | `expiring` | `ok` | `cert_renewed` |
  | `expiring` | `invalid` | `cert_invalid` (E stays open) |
  | `invalid` | `ok` | `cert_valid`, then `cert_renewed` if E is open |
  | `invalid` | `expiring` | `cert_valid` (E opens with `cert_expiring` if not open) |

- **A name dropped from the list is resolved; a missing list is not.** When a report carries `certificates` and a
  name with state is not in it, the hub emits the resolving event of each open alert for it and forgets it. A report
  without `certificates` (an older agent, an SSH host) leaves every state and alert alone. Rejected: no resolution at
  all, which would leave an alert for a removed entry open for good.

## Risks

- A site served only through a Cloudflare Tunnel or bound to another address needs `@host:port` per entry.
- The system root store on a host must trust Let's Encrypt; Ubuntu's `ca-certificates` does.
