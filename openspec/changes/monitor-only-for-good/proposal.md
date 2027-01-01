## Status

In progress since 2027-01-02. The owner decided that machinator becomes monitoring only, for everyone who runs it. This
is the first of several changes: it locks the product. The features it locks are removed afterwards, area by area.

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
  API gives it as 403. No route and no tool is removed, so a client reads why.
- **BREAKING** The hub's loops for deploys, runbooks, cleanup, backups, tasks, terminals, servers, previews and engine
  configuration no longer run. Schedules stay stored and never come due; stored backups are no longer pruned.
- `install.sh agent` installs a monitoring agent without being told to: the unit cannot write its own binary, and
  `--act-units` warns, is ignored, and the polkit rule of an earlier install is removed.

No command kind, tool, route, table or migration is added, and none is removed.

## Capabilities

### New Capabilities

- `monitor-only`

### Modified Capabilities

- `agent`, `configuration`, `product`

## Impact

- Whoever deploys, restarts, backs up databases or opens terminals through machinator loses that with this release, and
  stays on the release before it or moves that work elsewhere first. Managed database backups stop.
- An agent is updated with `install.sh`, since the new hub sends no `self_update`. Either side may be updated first: an
  older agent is sent nothing but log kinds by the new hub, and a new agent refuses an older hub in the sentence that
  hub already knows.
- Containers, proxies and tunnels that run on a host keep running; machinator no longer manages them. A relay tunnel the
  agent itself held ends when the agent restarts on this release.
- Rolling back needs nothing: no row is changed. Deploys still queued and runs still waiting for approval would start
  again on the older hub.
