## Status

Started 2027-01-02 on `batch/monitoring-only`. The owner decided on that day that machinator is a monitoring product,
for everyone who runs it. 1.0.0 locked it (`monitor-only-for-good`); this change follows, and #5 lists the rest.

## Why

Since 1.0.0 every act is refused, and the code behind the refusals is still there: about a quarter of the program, with
its routes, tools, pages and tests. Nobody can use it, everybody who changes the program has to read around it, and a
program that watches every host should not carry the code to change one.

## What Changes

- **BREAKING** The features that act are gone from the dashboard, the API, MCP, the CLI, the agent and the code: unit,
  container and stack lifecycle, cleanup, agent update from the hub, deploys, rollbacks, build packs, runtime settings,
  variables, git sources, registries, both deploy webhooks, previews, domains, the proxy, wildcard domains, tunnels,
  managed databases, their backups and storage targets, tasks, runbooks, cloud servers and the web terminal. Their
  routes answer 404, or 405 where another method of the path stays, their tools are not listed,
  and their commands are unknown.
- **BREAKING** Engine targets, engine samples and alert rules on an engine metric are gone too. None has been sampled
  since 1.0.0. A stored rule on such a metric stays stored, is listed and can be removed, and never fires.
- **BREAKING** No project, environment or application can be created or changed. Those a hub has are still listed, still
  decide what a member or a restricted token reaches, and can still be removed.
- **Tables stay, and no migration is added.** An older release runs on the same database, and what it stored is there.
- What is sealed under the secrets key stays sealed, and a hub that holds any of it needs its key as before. Discarding
  it is the work of the change that retires the key.
- Everything that monitors works as in 1.0.0: reports, logs and tails, events, alerts, checks, status pages,
  certificates, timers, update states, discovered applications, health, stacks, SSH mode, the read-only Docker proxy,
  organizations, sign-in, hosted mode and the hub's own backup.

No route, tool, command kind, table or migration is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `monitor-only`, `agent`, `ai-operations`, `api`, `application-health`, `architecture`, `cli`, `compose-stacks`,
  `configuration`, `dashboard`, `discovered-applications`, `hosted-mode`, `hub`, `hub-backup`, `mcp`, `mcp-oauth`,
  `organizations`, `product`, `project-access`, `projects`, `secrets-off-argv`, `security`, `store`, `testing`

### Removed Capabilities

- `build-packs`, `cloud-provisioning`, `databases`, `deploys`, `engine-metrics`, `git-sources`, `preview-deployments`,
  `proxy`, `runtime-settings`, `scheduled-tasks`, `tunnels`, `unit-and-container-lifecycle`, `variables`,
  `web-terminal`, `wildcard-domains`

## Impact

- The version is 2.0.0. Whoever only monitors has nothing to do but the upgrade, in either order: a 1.0.0 agent works
  with this hub and the other way round.
- A client that calls a removed route or tool gets 404 or 405, or an unknown tool, where 1.0.0 answered a refusal.
- Going back to 1.0.0 needs nothing, on the hub or an agent.
- **Remove cloud credentials, tunnel credentials, git sources, registries, storage targets and variables on 1.0.0 before
  the upgrade**, or revoke them at the provider. 1.0.0 promised that the first two could be removed at any time; this
  release has no command for it until the change that retires the secrets key (#5).
- A hub older than 1.0.0 may take this release directly, once what 1.0.0's upgrade notes ask for first is done.
- The proposals that plan acts are dropped with this change: `contabo-provider`, `import-from-an-incumbent`,
  `service-catalog`, `verify-cloud-providers`, `verify-cloudflare-tunnel`.
