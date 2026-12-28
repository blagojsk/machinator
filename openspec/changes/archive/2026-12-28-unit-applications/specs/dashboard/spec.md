## RENAMED Requirements

- FROM: `### Requirement: The fleet overview page shows every host with its discovered application count`
- TO: `### Requirement: The fleet overview page shows every host with its application count`

## MODIFIED Requirements

### Requirement: The fleet overview page shows every host with its application count

The fleet overview (`/`) SHALL list every host as a row carrying the number of applications its host page lists: the
ones machinator deployed there that the viewer reaches, and the discovered ones. The number SHALL be read for every
host in a constant number of statements.

#### Scenario: A host with discovered applications
- **WHEN** the fleet overview renders a host that has discovered applications
- **THEN** its row counts them, together with the applications machinator deployed there

### Requirement: The host page shows one host's metrics, units, containers, mounts and network posture

One host (`/hosts/{host}`) SHALL show CPU, memory and disk charts over the last hour or day — re-fetched on
the stream's own sample notice for that host, not on a timer — plus its units, its raw containers, each with
its latest CPU, memory, restart count and health (empty where not known, `none` shown as `none`), and mounts,
the latter badged when at the disk threshold, its top processes and listening ports from the last report, its
cleanup schedules, its proxy — whether the hub drives one there, the address it gives a certificate authority,
and the routes it is serving — see the proxy spec — its wildcard domain — see the wildcard-domains spec — its
tunnel, when it has no public address of its own: whether one is attached, what it is reached through (the
Cloudflare credential, or the relay host and the socket its forward lands on) and the names it carries,
read-only, since attaching one is `mach host tunnel attach`, the API and MCP — see the tunnels spec — and one
table of the applications that run on it: the ones machinator deployed, with the project each belongs to and,
for the ones with an instant address on this host, a link to it, and the discovered ones — see the
discovered-applications spec — with how each was found and the containers or the unit it runs as, a unit
linked to its log.

The page SHALL also show the host's compose stacks, with their state and `health`, above its raw containers, with
no verb — see the `compose-stacks` spec; a `health` beside each application and discovered application, and in the
projects page beside each application's name — see the `application-health` spec; and an Engines section listing the
host's engine targets with a chart of each series, a `present` false stretch drawn as a labelled gap, and, for an
owner, admin or operator, a form to set a target and a button to remove one, the URL field a password input never
filled from a stored value, which a viewer sees neither of — see the `engine-metrics` spec.

#### Scenario: The host's charts refresh on its own sample notice
- **WHEN** the stream carries a sample notice for the host the page shows
- **THEN** its CPU, memory and disk charts re-fetch, rather than on a timer

#### Scenario: A mount at the disk threshold
- **WHEN** a mount on the host has crossed the disk threshold
- **THEN** it is badged on the host page
