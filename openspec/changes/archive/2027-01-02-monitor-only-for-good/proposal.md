## Status

Built 2027-01-02 and archived with its code. The owner decided that machinator becomes monitoring only, for everyone
who runs it. This is the first of several changes: it locks the product. The features it locks are removed afterwards,
area by area.

## Why

An agent can change its host unless `MACHINATOR_AGENT_MONITOR_ONLY=true` is set there (issue 30). One forgotten line in
one file is the difference between a monitor and a remote control with root. The agent already has the refusal, in one
function both of its paths pass through; what is missing is that nothing can switch it off, and that the hub stops
asking.

## What Changes

- **BREAKING** An agent runs the four log kinds and refuses every other command, whatever its settings say.
  `--monitor-only` and `--act-units`, and their variables, are still accepted, so no agent fails to start, and change
  nothing. An agent no longer reopens a relay tunnel when it starts.
- **BREAKING** The hub queues no other command. Every route, tool, CLI command and dashboard button that would change a
  host, or a server, tunnel or DNS record at a provider, answers one refusal: `refused: machinator only monitors`. The
  API gives it as 403. No route and no tool is removed, so a client reads why. The `monitor-only` spec lists them.
- **BREAKING** The hub's loops for deploys, runbooks, cleanup, backups, tasks, terminals, servers, previews and engine
  configuration are gone. Schedules stay stored and never come due; stored backups are no longer pruned. Deploys and
  runs that were under way are marked failed when the hub starts.
- **BREAKING** PostgreSQL and nginx are no longer sampled: an agent is told what to sample by a command, and the address
  it is given is a sealed credential. An alert rule on an engine metric no longer fires.
- **BREAKING** Removing a project, an environment or an application removes its rows and touches no host and no DNS
  record.
- `install.sh agent` installs a monitoring agent without being told to: the unit cannot write its own binary, and
  `--act-units` and `--relay` warn and are ignored. The polkit rule of an earlier install is removed.

No command kind, tool, route, table or migration is added, and none is removed.

## Capabilities

### New Capabilities

- `monitor-only`

### Modified Capabilities

- `agent`, `configuration`, `product`, `testing`

## Impact

- Whoever deploys, restarts, backs up databases or opens terminals through machinator loses that with this release, and
  stays on the release before it or moves that work elsewhere first. Managed database backups stop, and so do engine
  metrics and the alerts on them.
- **Agents first, then the hub.** With the older hub still there, `fleet update` brings every agent to this release, and
  the older hub knows a new agent's refusal. Once the hub is updated it sends no update, and each agent takes
  `install.sh`. An agent that was not updated is sent nothing but log kinds by the new hub, and would still obey
  another.
- Live previews are removed before the upgrade: afterwards nothing removes them, and their application cannot be removed
  while they are there.
- Containers, proxies and tunnels that run on a host keep running; machinator no longer manages them. A relay tunnel the
  agent itself held ends when the agent restarts on this release.
- Rolling back the hub needs nothing, and every schedule that came due meanwhile then runs at once. Rolling back an
  agent takes that release's `install.sh`, since this one leaves `MACHINATOR_AGENT_MONITOR_ONLY=true`, a binary the unit
  cannot write and no polkit rule.
