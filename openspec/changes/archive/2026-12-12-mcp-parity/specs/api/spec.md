## MODIFIED Requirements

### Requirement: The route table is the API's contract
Every route the API serves, its door (`agent`, `read`, `act` or `none`), and what it returns SHALL be exactly as
follows:

| Method and path | Scope | Returns |
|---|---|---|
| `GET /version` | none | `{"version": "<version>"}` — no bearer at all; a deploy polls it |
| `POST /api/agent/report` | host | `{"commands": [Command]}` — queued commands, drained |
| `GET /api/agent/commands?wait=<s>` | host | `{"commands": [Command]}` after a command arrives or the wait (max 30) elapses |
| `POST /api/agent/results` | host | 204 |
| `POST /api/agent/streams/{id}` | host | 204 — a chunked request body the host writes a stream's lines into |
| `GET /api/agent/terminals/{id}/input` | host | a response body the hub writes a web terminal's keystrokes into as they are typed |
| `GET /api/agent/release/{version}/{arch}` | host | the agent binary, streamed, with its SHA-256 in `X-Machinator-Sha256` |
| `GET /api/status` | read | `Status` |
| `GET /api/organization` | read | `OrganizationView` — `{id, name, plan_id, host_limit, hosts_used, subscription_status, disabled}`; present in both modes, and a self-hosted hub answers plan `free`, `host_limit` 0 and `subscription_status` `"none"` |
| `GET /api/releases` | read | `[Release]`, newest first, with the running one marked `current` |
| `GET /api/hosts` | read | `[Host]` with latest sample; each carries `mode` and, for an SSH host, its `ssh_*` fields |
| `GET /api/hosts/{host}` | read | `Host` |
| `GET /api/hosts/{host}/metrics?since=1h&step=60` | read | `[Sample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |
| `GET /api/hosts/{host}/mounts` | read | `[Mount]`, latest usage per mount |
| `GET /api/hosts/{host}/mounts/metrics?path=/&since=1h&step=60` | read | `[MountSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier`; `path` is a query parameter, not a URL segment (see below) |
| `POST /api/hosts/{host}/update` | act | `{"ok": true, "output": "...", "error": ""}` — asks the agent to `self_update` |
| `GET /api/hosts/{host}/processes` | read | `[Process]`, top 20 by CPU and top 20 by RSS from the last report |
| `GET /api/hosts/{host}/listeners` | read | `[Listener]` from the last report |
| `GET /api/hosts/{host}/units?state=failed` | read | `[Unit]` |
| `GET /api/hosts/{host}/units/{unit}/logs?lines=100&since=&match=` | read | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/tail` | read | `{"stream_id": "..."}` (202); body optional `{"since","match","lines"}` |
| `POST /api/hosts/{host}/units/{unit}/restart` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/enable` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/units/{unit}/disable` | act | `{"ok": true, "output": "...", "error": ""}` |
| `GET /api/hosts/{host}/containers?state=exited` | read | `[Container]`, each with its latest resource sample |
| `GET /api/hosts/{host}/containers/{container}/logs?lines=100&since=&match=` | read | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/tail` | read | `{"stream_id": "..."}` (202); the same body |
| `POST /api/hosts/{host}/containers/{container}/restart` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |
| `GET /api/hosts/{host}/containers/{container}/metrics?since=1h&step=60` | read | `[ContainerSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |
| `GET /api/hosts/{host}/discovered` | read | `[DiscoveredApplication]` — see the `discovered-applications` spec |
| `GET /api/hosts/{host}/cleanup` | read | `[CleanupSchedule]` |
| `POST /api/hosts/{host}/cleanup` | act | the created `CleanupSchedule` (201) |
| `DELETE /api/hosts/{host}/cleanup/{id}` | act | 204 |
| `POST /api/hosts/{host}/cleanup/run` | act | `{"ok": true, "output": "...", "error": ""}` — runs now, over the body's `kinds` |
| `GET /api/streams/{id}` | read | `text/event-stream`: the stream's lines, then one `event: end` frame; a web terminal's stream answers 404, since that one is a person's |
| `GET /api/events?host=&kind=&since=24h&limit=100` | read | `[Event]`, newest first |
| `GET /api/events/export?since=&format=jsonl\|csv` | read | the organization's event log, oldest first, streamed as it is read from the store |
| `GET /api/checks` | read | `[Check]` with each one's latest result |
| `POST /api/checks` | act | the created `Check` (201) |
| `DELETE /api/checks/{id}` | act | 204 |
| `GET /api/checks/{id}/results?since=24h` | read | `[CheckResult]` |
| `GET /api/channels` | read | `[Channel]`, secrets redacted |
| `POST /api/channels` | act | the created `Channel`, redacted (201) |
| `DELETE /api/channels/{id}` | act | 204, and every route on it |
| `POST /api/channels/{id}/test` | act | `{"ok": true}` or `{"ok": false, "error": "..."}` |
| `GET /api/routes` | read | `[Route]` |
| `POST /api/routes` | act | the created `Route` (201) |
| `DELETE /api/routes/{id}` | act | 204 |
| `GET /api/status-pages` | read | `[StatusPage]`, enabled and disabled alike |
| `POST /api/status-pages` | act | the created `StatusPage` (201); body `{slug, title, description, checks: [id]}` |
| `PUT /api/status-pages/{id}` | act | the replaced `StatusPage`; same body as POST, wholesale, no partial update |
| `DELETE /api/status-pages/{id}` | act | 204 |
| `GET /api/projects` | read | `[Project]` |
| `POST /api/projects` | act | the created `Project` (201), with `production` and `staging` |
| `GET /api/projects/{project}` | read | `Project` |
| `PUT /api/projects/{project}` | act | the updated `Project` |
| `DELETE /api/projects/{project}` | act | 204; its environments, applications, tags and variables go with it |
| `GET /api/projects/{project}/environments` | read | `[Environment]` |
| `POST /api/projects/{project}/environments` | act | the created `Environment` (201) |
| `GET/PUT/DELETE /api/projects/{project}/environments/{env}` | read / act / act | `Environment`, `Environment`, 204 |
| `GET /api/projects/{project}/environments/{env}/applications` | read | `[Application]` |
| `POST /api/projects/{project}/environments/{env}/applications` | act | the created `Application` (201) |
| `GET/PUT/DELETE /api/projects/{project}/environments/{env}/applications/{app}` | read / act / act | `Application`, `Application`, 204 |
| `GET /api/projects/{project}/environments/{env}/applications/{app}/variables/resolved` | act | `[ResolvedVariable]`, secrets redacted |
| `GET …/applications/{app}/settings` | read | `RuntimeSettings` |
| `PUT …/applications/{app}/settings` | act | the stored `RuntimeSettings`, wholesale; 400 for one that could not be rendered |
| `GET …/applications/{app}/tasks` | read | `[ApplicationTask]` |
| `POST …/applications/{app}/tasks` | act | the created `ApplicationTask` (201); body `{name, service, argv, schedule, enabled}` |
| `DELETE …/applications/{app}/tasks/{id}` | act | 204 |
| `POST …/applications/{app}/tasks/{id}/run` | act | `{"ok": true, "output": "...", "error": ""}` — runs the stored task now |
| `POST …/applications/{app}/deploy` | act | `[Deployment]` (202), one per host, still `queued`; body optional `{"ref": "<branch, tag or commit>"}` |
| `POST …/applications/{app}/rollback` | act | `[Deployment]` (202); body optional `{"to": "<deployment id>"}`, default the previous succeeded |
| `GET …/applications/{app}/deployments?limit=100` | read | `[Deployment]`, newest first, no build log |
| `POST …/applications/{app}/hook` | act | `{application_id, path, secret}` (201) — the secret once, and again means rotate |
| `GET /api/deployments/{id}` | read | `Deployment`, the build log included |
| `GET …/applications/{app}/domains` | read | `[Domain]`, sorted by domain |
| `POST …/applications/{app}/domains` | act | the stored `Domain` (201); body `{domain, host, service, port, primary, redirect_to, tls}` |
| `DELETE …/applications/{app}/domains/{id}` | act | 204; `{id}` is a domain id or the domain itself |
| `GET /api/hosts/{host}/proxy` | read | `ProxyState` — `{host_id, enabled, email, routes}` |
| `POST /api/hosts/{host}/proxy` | act | the `ProxyState` as it now reads; body `{enabled, email}` |
| `GET /api/hosts/{host}/wildcard` | read | `{"domain": "..."}` — empty for a host with none |
| `POST /api/hosts/{host}/wildcard` | act | `{"domain": "..."}` as it now reads; body `{domain}`, empty clears it |
| `GET /api/tunnel-credentials` | read | `[TunnelCredential]`, sorted by name; never a token or a private key |
| `POST /api/tunnel-credentials` | act | the created `TunnelCredential` (201); body `{provider, name, account_id, zone_id, token}` |
| `DELETE /api/tunnel-credentials/{id}` | act | 204, by id or name; 400 while a host is still reached through it |
| `GET /api/hosts/{host}/tunnel` | read | `TunnelState` — `{host_id, attached, provider, credential_id, credential_name, relay_host_id, relay_host_name, relay_socket, hostname, hostnames}` |
| `POST /api/hosts/{host}/tunnel` | act | the `TunnelState` as it now reads; body `{credential}` or `{relay}`, exactly one of the two |
| `DELETE /api/hosts/{host}/tunnel` | act | 204; 400 on a host that is not reached through one |
| `POST /api/hooks/{application_id}` | none | `[Deployment]` (202); no bearer at all, verified by `X-Hub-Signature-256` |
| `GET …/environments/{env}/databases` | read | `[Database]`; no connection url on a listing, ever |
| `POST …/environments/{env}/databases` | act | the created `Database` (201) **and its `connection_url`**, the one time it is given without being asked for |
| `GET …/environments/{env}/databases/{db}` | read | `Database` with `connection_url` empty; `?reveal=true` fills it in and needs the `act` scope, answering 403 without it |
| `DELETE …/environments/{env}/databases/{db}` | act | 204; the hub's record only — the container and the volume stay |
| `POST …/databases/{db}/backup` | act | the `Backup` (202), still `running`; body optional `{"target": "<id or name>"}` |
| `GET …/databases/{db}/backups?limit=100` | read | `[Backup]`, newest first |
| `GET/POST/DELETE …/databases/{db}/schedule` | read / act / act | `BackupSchedule`, the stored one (201), 204; a database has one, so POST replaces |
| `POST /api/backups/{id}/verify` | act | the `Backup` (202); the row becomes `verified` if the scratch copy answered |
| `POST /api/backups/{id}/restore` | act | the `Backup` (202); verified into a scratch container first, then put back |
| `GET /api/storage-targets` | read | `[StorageTarget]`, no secret access key in any of them |
| `POST /api/storage-targets` | act | the created `StorageTarget` (201), its secret written and never read back |
| `DELETE /api/storage-targets/{id}` | act | 204; 400 while a backup or a schedule still names it |
| `GET /api/git-sources` | read | `[GitSource]`, the public key and never the private material |
| `POST /api/git-sources` | act | the created `GitSource` (201); body `{name, kind, app_id, installation_id, private_key, webhook_secret}` |
| `GET /api/git-sources/{id}` | read | `GitSource`, by id or name |
| `DELETE /api/git-sources/{id}` | act | 204; 400 while an application still clones with it |
| `GET /api/registries` | read | `[Registry]`, the server and the username and never the password |
| `POST /api/registries` | act | the created `Registry` (201); body `{name, server, username, password}` |
| `DELETE /api/registries/{id}` | act | 204; 400 while an application still reaches an image with it |
| `POST /api/hooks/github/{source}` | none | `[Deployment]` (202); no bearer at all, verified by `X-Hub-Signature-256` under the source's secret |
| `GET /api/applications?project=&environment=&host=` | read | `[Application]`, the flat view |
| `GET /api/tags?tag=&kind=&target=` | read | `[Tag]` |
| `PUT /api/tags/{kind}/{id}/{tag}` | act | 204, whether or not it was already there |
| `DELETE /api/tags/{kind}/{id}/{tag}` | act | 204; a tag that was not there is 404 |
| `GET /api/variables?scope=&id=` | read | `[Variable]`, every secret's value `<secret>` |
| `PUT /api/variables` | act | the stored `Variable`, a secret's value redacted |
| `DELETE /api/variables/{id}` | act | 204 |
| `POST /api/variables/import?scope=&id=&secret=&build_time=` | act | `[Variable]`; the body is the `.env` file itself |
| `GET /api/overview` | read | `FleetOverview` — see the `ai-operations` spec |
| `GET /api/incidents/summary?host=&check=&since=1h` | read | `IncidentSummary` — one of `host` or `check` is required |
| `GET /api/anomalies?host=&since=1h` | read | `[Anomaly]` |
| `GET /api/alert-rules` | read | `[AlertRule]` |
| `POST /api/alert-rules` | act | the created `AlertRule` (201); body `{name, host, metric, op, threshold, for_seconds, severity}` |
| `GET /api/alert-rules/{id}` | read | `AlertRule` |
| `DELETE /api/alert-rules/{id}` | act | 204 |
| `GET /api/runbooks` | read | `[Runbook]` |
| `POST /api/runbooks` | act | the created `Runbook` (201); body `{name, description, steps}` |
| `GET /api/runbooks/{id}` | read | `Runbook`; `{id}` accepts an id or the name it was created with |
| `PUT /api/runbooks/{id}` | act | the updated `Runbook`, wholesale, no partial update; 400 while a run of it is outstanding |
| `DELETE /api/runbooks/{id}` | act | 204; its runs go with it, and 400 while one of them is outstanding |
| `POST /api/runbooks/{id}/run` | act | the `RunbookRun` (202), usually `pending_approval` |
| `GET /api/runbook-runs?runbook=&limit=100` | read | `[RunbookRun]`, newest first |
| `GET /api/runbook-runs/{id}` | read | `RunbookRun`, every executed step's result included |
| `POST /api/runbook-runs/{id}/approve` | read | **403 for every API token** — approving is a person's act; see the `ai-operations` spec |
| `POST /api/runbook-runs/{id}/reject` | read | **403 for every API token**, for the same reason |
| `POST /api/billing/webhook/{provider}` | none | 204; hosted mode only, verified by the provider's signature |
| `GET /api/cloud/credentials` | read | `[CloudCredential]`, never a token |
| `POST /api/cloud/credentials` | act | the created `CloudCredential` (201); body `{provider, name, token}` |
| `DELETE /api/cloud/credentials/{id}` | act | 204 |
| `GET /api/cloud/credentials/{id}/options` | read | `{regions, sizes, images}`, each `[{id, name}]`, from the credential's own provider |
| `GET /api/cloud/servers` | read | `[CloudServer]`, deleted ones included |
| `POST /api/cloud/servers` | act | the created `CloudServer` (201), status `creating`; body `{credential, name, region, size, image}` |
| `GET /api/cloud/servers/{id}` | read | `CloudServer` |
| `DELETE /api/cloud/servers/{id}` | act | 204; deletes the server at its provider and removes the host it reported as |

#### Scenario: A tail answers before the log follows
- **WHEN** a client calls `POST /api/hosts/{host}/units/{unit}/tail` or the container equivalent
- **THEN** the hub answers 202 with `{"stream_id": "..."}` before any log line has arrived

#### Scenario: Approving a runbook run is refused to every API token
- **WHEN** an API token calls `POST /api/runbook-runs/{id}/approve` or `.../reject`
- **THEN** the hub answers 403, because approving or rejecting a run is a person's act

#### Scenario: The organization endpoint answers in both modes
- **WHEN** `GET /api/organization` is called against a self-hosted hub
- **THEN** it answers plan `free`, `host_limit` 0 and `subscription_status` `"none"`, the same body the
  `get_organization` tool answers, so no tool reads what the API does not
