# The API

## Purpose

The API is machinator's HTTP surface: bearer-authenticated routes under `/api/*` and `/api/agent/*` that let an
API token read one organization's fleet and change what the hub keeps about it, and a host token report. Every
route is registered exactly once, in one table, and that same table renders the OpenAPI document that describes
the API to a client.

## Requirements

### Requirement: Bearer authentication and the two doors
The API SHALL use bearer authentication throughout. `/api/agent/*` MUST take a host token; every other route
under `/api/*` MUST take an API token whose scopes gate it.

#### Scenario: An agent route takes a host token
- **WHEN** a host calls a route under `/api/agent/*`
- **THEN** it authenticates with its host token, not an API token

#### Scenario: GET /version needs no bearer
- **WHEN** a client calls `GET /version`
- **THEN** the hub answers `{"version": "<version>"}` with no bearer token at all, which is how a deploy polls it

### Requirement: One credential per door, both ways, and every refusal is the same 401

The two lookups SHALL be separate functions and neither door SHALL ever call the other's: `/api/agent/*` resolves
its bearer token through `AuthenticateHost` alone, and everything else under `/api/*`, along with `/mcp`, resolves
it through `AuthenticateToken` alone. An API token presented as a host's, or a host token presented as a client's,
therefore SHALL NOT authenticate anything.

Every refusal SHALL be the same 401 with the same body, `{"error": "unauthorized"}` — a missing
`Authorization: Bearer` header, a malformed one, an unknown secret, and a secret meant for the other door are one
answer, because which half of it was wrong is not a caller's to learn. The one refusal that is not about the
credential at all is the lapsed subscription's 402, which authenticated perfectly well and is missing a payment.

`/mcp`'s 401 SHALL carry one header the others do not: a `WWW-Authenticate: Bearer` challenge naming where its
protected resource metadata lives — see the `mcp-oauth` spec — and it SHALL carry it only where
`MACHINATOR_HUB_PUBLIC_URL` is set. The body SHALL be the same `{"error": "unauthorized"}`, so the header adds
where to authenticate and says nothing about why this attempt failed. `/api/*` and `/api/agent/*` SHALL keep the
bare 401: neither is a protected resource a client negotiates for, and a challenge on the agent's door would
only invite a host to try something it cannot do.

#### Scenario: An API token is presented to an agent route
- **WHEN** a client presents a valid API token to a route under `/api/agent/*`
- **THEN** that route resolves it through the host lookup alone, finds no host
- **AND** the answer is 401 with the body `{"error": "unauthorized"}`

#### Scenario: A host token is presented to a client route or to /mcp
- **WHEN** a host presents its host token to a route under `/api/*` that is not `/api/agent/*`, or to `/mcp`
- **THEN** that door resolves it through the API-token lookup alone and answers 401

#### Scenario: A missing credential and a wrong one are indistinguishable
- **WHEN** a request carries no bearer header, a malformed one, or a secret nothing resolves
- **THEN** every one of them answers 401 with the body `{"error": "unauthorized"}`, saying no more than that

#### Scenario: Only /mcp's 401 carries a challenge
- **WHEN** an unauthenticated request reaches `/mcp` on a hub with `MACHINATOR_HUB_PUBLIC_URL` set, and
  another reaches a route under `/api/*`
- **THEN** the first answers 401 with a `WWW-Authenticate: Bearer` challenge and the same body
- **AND** the second answers 401 with no such header

### Requirement: Authentication yields an organization
The API SHALL resolve authentication to exactly one organization — the token's, or the host's — and every row a
request reads or writes MUST belong to that organization.

#### Scenario: A request is scoped to the caller's organization
- **WHEN** an API token or a host token authenticates a request
- **THEN** every row the request reads or writes belongs to that token's or host's organization

### Requirement: A resource in another organization answers 404
A `{host}`, `{unit}`, `{container}` or check that belongs to another organization SHALL answer 404, never 403, so
that its existence is not disclosed.

#### Scenario: A host in another organization is not found
- **WHEN** a request names a `{host}`, `{unit}`, `{container}` or check that belongs to another organization
- **THEN** the API answers 404, never 403

### Requirement: The JSON contract shape
The API SHALL exchange JSON in and JSON out. An empty list MUST be returned as `[]`. Errors MUST be
`{"error": "<message>"}` paired with the response status. `{host}` in a path MUST accept a host id or its name.

#### Scenario: An empty listing is an empty array
- **WHEN** a listing endpoint has nothing to return
- **THEN** it answers `[]`, never `null`

#### Scenario: An error carries a message and a status
- **WHEN** a request fails
- **THEN** the body is `{"error": "<message>"}` and the response carries the matching status code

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
| `GET /api/hosts/{host}/containers/{container}/logs?lines=100&since=&match=` | read; the container's project must be reachable, and a container with no project needs every project | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/tail` | read; the same project reach as the logs | `{"stream_id": "..."}` (202); the same body |
| `POST /api/hosts/{host}/containers/{container}/restart` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/containers/{container}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |
| `GET /api/hosts/{host}/containers/{container}/metrics?since=1h&step=60` | read | `[ContainerSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |
| `GET /api/hosts/{host}/stacks` | read | `[Stack]`, `[]` when the host has none |
| `GET /api/hosts/{host}/stacks/{stack}` | read | `Stack`; 404 for a project name that is not on that host |
| `POST /api/hosts/{host}/stacks/{stack}/start` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/stacks/{stack}/stop` | act | `{"ok": true, "output": "...", "error": ""}` |
| `POST /api/hosts/{host}/stacks/{stack}/restart` | act | `{"ok": true, "output": "...", "error": ""}` |
| `GET /api/hosts/{host}/engines` | read | `[EngineTarget]` with each one's latest sample; never a URL |
| `POST /api/hosts/{host}/engines` | act | the `EngineTarget`, an upsert by name: 201 on create, 200 on replace; body `{kind, name, database, url}`, a `postgresql` target exactly one of `database` and `url`, an `nginx` target no `database` and an optional `url` |
| `DELETE /api/hosts/{host}/engines/{engine}` | act | 204 |
| `GET /api/hosts/{host}/engines/{engine}/metrics?since=1h&step=60` | read | `[EngineSample]`, averaged per `step` seconds, tier in `X-Machinator-Tier` |
| `GET /api/hosts/{host}/discovered` | read | `[DiscoveredApplication]` — see the `discovered-applications` spec |
| `GET /api/hosts/{host}/cleanup` | read | `[CleanupSchedule]` |
| `POST /api/hosts/{host}/cleanup` | act | the created `CleanupSchedule` (201) |
| `DELETE /api/hosts/{host}/cleanup/{id}` | act | 204 |
| `POST /api/hosts/{host}/cleanup/run` | act | `{"ok": true, "output": "...", "error": ""}` — runs now, over the body's `kinds` |
| `GET /api/streams/{id}` | read | `text/event-stream`: the stream's lines, then one `event: end` frame; a web terminal's stream answers 404, since that one is a person's, and so does a stream of a container in a project the token does not reach |
| `GET /api/events?host=&kind=&since=24h&limit=100` | read | `[Event]`, newest first |
| `GET /api/events/export?since=&format=jsonl\|csv` | read | the organization's event log, oldest first, streamed as it is read from the store |
| `GET /api/checks` | read | `[Check]` with each one's latest result |
| `POST /api/checks` | act | the created `Check` (201); body's optional `application`, an application id in the caller's organization, 404 for any other |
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
| `GET /api/project-members` | read | `[ProjectMember]`; the query `project` narrows it to one project |
| `POST /api/projects/{project}/members` | act | body `user` (an email or a user id) and `role`; the `ProjectMember`, 201 when created and 200 when the role was replaced; needs a reach of every project |
| `DELETE /api/projects/{project}/members/{user}` | act | 204; 404 when there is no such grant; needs a reach of every project |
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
| `DELETE /api/tunnel-credentials/{id}` | act | 204, by id or name; a host still reached through it is detached |
| `GET /api/hosts/{host}/tunnel` | read | `TunnelState` — `{host_id, attached, provider, credential_id, credential_name, relay_host_id, relay_host_name, relay_socket, hostname, hostnames}` |
| `POST /api/hosts/{host}/tunnel` | act | the `TunnelState` as it now reads; body `{credential}` or `{relay}`, exactly one of the two |
| `DELETE /api/hosts/{host}/tunnel` | act | 204; 400 on a host that is not reached through one |
| `POST /api/hooks/{application_id}` | none | `[Deployment]` (202); no bearer at all, verified by `X-Hub-Signature-256` |
| `GET …/environments/{env}/databases` | read | `[Database]`; no connection url on a listing, ever |
| `POST …/environments/{env}/databases` | act | the created `Database` (201) **and its `connection_url`**, the one time it is given without being asked for |
| `GET …/environments/{env}/databases/{db}` | read | `Database` with `connection_url` empty; `?reveal=true` fills it in and needs the `act` scope, answering 403 without it |
| `DELETE …/environments/{env}/databases/{db}` | act | 204; the hub's record only — the container and the volume stay |
| `POST …/environments/{env}/databases/{db}/destroy` | act | the `Database` (202); removes the container and the volume from the host, then the record; cannot be undone, and backup objects in the bucket stay |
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
| `GET /api/incidents/summary?host=&check=&since=1h` | read; containers the caller may not read are skipped | `IncidentSummary` — one of `host` or `check` is required |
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
| `POST /api/cloud/servers` | act | the created `CloudServer` (201), status `creating`; body `{credential, name, region, size, image}` and, optional, `{project, environment}` to place it |
| `GET /api/cloud/servers/{id}` | read | `CloudServer` |
| `DELETE /api/cloud/servers/{id}` | act | 204; deletes the server at its provider and removes the host it reported as |
| `POST /api/cloud/servers/{id}/reboot` | act | the `CloudServer` (202); asks the provider for a soft reboot |
| `GET /api/previews?project=&environment=&application=` | read | `[Preview]`; each filter needs the one before it |
| `GET …/applications/{app}/previews/settings` | read | `PreviewSettings`; the disabled defaults for an application that has none |
| `PUT …/applications/{app}/previews/settings` | act | `PreviewSettings`; an owner or an admin reaching every project |
| `POST …/applications/{app}/previews` | act | the `Preview` (202); a pull request, or a branch with a label; queues its deploy |
| `DELETE /api/previews/{id}` | act | the `Preview` (202), `removing` until the host has answered |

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

### Requirement: Hosted mode adds two 402 responses without replacing any
Two responses SHALL exist only in the hosted mode, and neither replaces one that existed. Adding a host past the
plan's limit MUST answer 402 with `{"error": "plan limit reached", "plan": "free", "host_limit": 2}` — the plan
and the limit beside the message, so a client meeting it can say what to do about it without a second request. A
credential whose organization has been disabled by a lapsed subscription MUST answer 402 with
`{"error": "subscription lapsed"}`, at authentication, so that every endpoint under `/api/*` and `/api/agent/*`
answers it the same way with no second gate downstream to forget. A self-hosted hub SHALL answer neither: the
limit is compared against nothing and `disabled_at` is a column nothing sets.

#### Scenario: A host add past the plan's limit is refused
- **WHEN** a hosted organization adds a host past its plan's host limit
- **THEN** the hub answers 402 with `{"error": "plan limit reached", "plan": "free", "host_limit": 2}`

#### Scenario: A lapsed subscription is refused at authentication
- **WHEN** a credential belongs to an organization disabled by a lapsed subscription
- **THEN** every endpoint under `/api/*` and `/api/agent/*` answers 402 with `{"error": "subscription lapsed"}`

#### Scenario: A self-hosted hub never answers either 402
- **WHEN** the hub is running self-hosted, not hosted
- **THEN** it never compares against a host limit and never checks `disabled_at`, so neither 402 response occurs

### Requirement: The billing webhook authenticates by its own signature
`POST /api/billing/webhook/{provider}` SHALL be the hosted mode's own route with no bearer token, the same shape
as `POST /api/hooks/{application_id}`: the caller is the payment provider, which authenticates by signing its
body. It MUST sit outside the IP allowlist, exactly as `/api/agent/*` does, MUST append its row only when the hub
was started hosted, and `{provider}` MUST be the configured provider's own id — anything else answers 404.

#### Scenario: An unconfigured provider id is not found
- **WHEN** `{provider}` in `POST /api/billing/webhook/{provider}` is not the hub's configured provider id
- **THEN** the hub answers 404

### Requirement: A deploy answers 202 with queued rows, never an outcome
The deploy rows in a `[Deployment]` SHALL be `queued` and nothing more: a deploy is minutes of work on a host,
`POST …/applications/{app}/deploy` and `.../rollback` MUST answer 202 before any of that work runs, and
`GET /api/deployments/{id}` is where the outcome and the build log are read. A listing MUST carry `log` as `""` —
the key is there, the fleet's build output is not.

#### Scenario: A deploy request answers before the work starts
- **WHEN** a client calls `POST …/applications/{app}/deploy`
- **THEN** the hub answers 202 with `[Deployment]` rows still `queued`, and the outcome is read later from
  `GET /api/deployments/{id}`

#### Scenario: A deployment listing carries no build log
- **WHEN** a client calls `GET …/applications/{app}/deployments`
- **THEN** every row's `log` key is `""`

### Requirement: The application hook is uniform and outside the allowlist
`POST /api/hooks/{id}` SHALL answer 404 to an unknown application, an application with no hook, a missing
signature and a wrong one alike, and it MUST be mounted outside `MACHINATOR_HUB_API_ALLOW` exactly as
`/api/agent/*` is.

#### Scenario: An unrecognized or badly signed hook call is not found
- **WHEN** a hook call names an unknown application, an application with no hook, or carries a missing or wrong
  `X-Hub-Signature-256`
- **THEN** the hub answers 404 in every one of those cases

### Requirement: A domain's host and redirect_to resolve through Service, and tls defaults to true
A domain's `host` SHALL be a host id or name and its `redirect_to` MUST be another of the application's domain
ids or the domain itself, both resolved by `Service`, so that a client sends whichever it is holding. `tls` left
out MUST mean **true** — it is the one field whose default is not its zero value — and setting a domain that
host already serves MUST replace it and keep its id, so `POST` answers 201 either way: there is one row
afterwards whichever it was. `Domain` itself SHALL carry `instant`, true for the address a deploy gave an
application on a wildcard host rather than one a caller chose — no endpoint here ever sets it.

#### Scenario: Omitting tls means true
- **WHEN** a client calls `POST …/applications/{app}/domains` without a `tls` field
- **THEN** the stored `Domain` has `tls` true

#### Scenario: Setting an existing domain replaces it in place
- **WHEN** a client sets a domain that the named host already serves
- **THEN** the hub replaces the row, keeps its id, and answers 201 either way

#### Scenario: instant is set only by a wildcard deploy
- **WHEN** a domain's `instant` field is inspected
- **THEN** it is true only for an address a deploy gave an application on a wildcard host, never for one a
  caller chose through an endpoint

### Requirement: Domain and proxy endpoints answer immediately, and the outcome is an event
Neither the domain endpoints nor `POST …/proxy` SHALL wait for the host: they answer with the row or the state,
and how the configuration went arrives as a `proxy_configured` or `proxy_failed` event.

#### Scenario: A proxy change answers before the host confirms
- **WHEN** a client calls `POST /api/hosts/{host}/proxy`
- **THEN** the hub answers immediately with the `ProxyState` as it now reads, and a later `proxy_configured` or
  `proxy_failed` event says how the host took it

### Requirement: The wildcard endpoint reads and writes the host's own setting
`GET`/`POST /api/hosts/{host}/wildcard` SHALL read and write the host's own setting in the same shape both ways;
neither waits for the host either, since setting one is a plain write and the effect is on the next deploy, not
on any command sent now.

#### Scenario: Clearing the wildcard domain
- **WHEN** a client calls `POST /api/hosts/{host}/wildcard` with an empty `domain`
- **THEN** the host's wildcard domain is cleared and the response repeats `{"domain": ""}`

### Requirement: The tunnel endpoint answers a bad account synchronously
`POST /api/hosts/{host}/tunnel` SHALL be the proxy's shape with one difference: what the provider was asked for
has already happened when it answers, so a wrong account id MUST be a 4xx here rather than an event later.

#### Scenario: A wrong account id is refused at the endpoint, not by an event
- **WHEN** a client calls `POST /api/hosts/{host}/tunnel` with a credential naming a wrong account
- **THEN** the endpoint itself answers a 4xx, rather than answering successfully and reporting the failure
  through a later event

### Requirement: A database's connection_url is given once, at creation
`POST …/environments/{env}/databases` SHALL return the created `Database` **and its `connection_url`**, the one
time it is given without being asked for. `GET …/environments/{env}/databases/{db}` MUST return `connection_url`
empty by default; `?reveal=true` MUST fill it in and requires the `act` scope, answering 403 without it. A
listing MUST never include a connection url.

#### Scenario: Creating a database returns its connection_url once
- **WHEN** a client calls `POST …/environments/{env}/databases`
- **THEN** the response includes `connection_url`, the only unrequested time it is ever returned

#### Scenario: Revealing a connection_url later needs the act scope
- **WHEN** a client calls `GET …/environments/{env}/databases/{db}?reveal=true` without the `act` scope
- **THEN** the hub answers 403

### Requirement: A database, backup, verification and restore all answer before the work is done
A database, a backup, a verification and a restore SHALL all answer before the work is done, exactly as a deploy
does: `GET …/databases/{db}/backups` and the event log are where the outcome is read. `{db}` MUST accept a
database id or its name, like every other resource in a path, and a database of another environment or another
organization MUST answer 404.

#### Scenario: A backup request answers while the backup is still running
- **WHEN** a client calls `POST …/databases/{db}/backup`
- **THEN** the hub answers 202 with the `Backup` still `running`, and its outcome is read later from
  `GET …/databases/{db}/backups`

### Requirement: An application's body carries source_id, base_dir, watch_paths, registry_id and build_host_id
An application's create and update bodies SHALL gain `source_id`, `base_dir` and `watch_paths` — spelled
`source_id` and not `source` because `source` is already the source object, and a git source is the credential
the repository is reached with rather than where the application comes from — and `registry_id` and
`build_host_id`, for the same reason and by the same rule. A body naming a build host and no registry MUST
answer 400, and so MUST one whose build host is also one of its hosts. The four build fields — `dockerfile`,
`context`, `build_dir` and `builder` — are keys of the `source` object and need no column of their own.

#### Scenario: A build host without a registry is refused
- **WHEN** an application body names `build_host_id` and no `registry_id`
- **THEN** the hub answers 400

#### Scenario: A build host that is also one of the application's own hosts is refused
- **WHEN** an application body's `build_host_id` is also one of its `hosts`
- **THEN** the hub answers 400

### Requirement: The GitHub hook mirrors the application hook's contract
`POST /api/hooks/github/{source}` SHALL answer 404 to an unknown source, a missing signature and a wrong one
alike, MUST be mounted outside `MACHINATOR_HUB_API_ALLOW` exactly as `/api/agent/*` and the application hook are,
and MUST answer 202 with `[]` for a push that matches no application.

#### Scenario: A push matching no application still answers 202
- **WHEN** a GitHub push webhook matches no configured application
- **THEN** the hub answers 202 with `[]`, not an error

### Requirement: The streaming pair are both reads, and the connection is the watch
The two tail endpoints and `GET /api/streams/{id}` SHALL be the streaming pair, and both MUST be reads: following
a log needs no more authority than fetching one. A tail MUST answer 202 with the stream to watch and never wait
for the host — 503 when it is not reporting, 400 for a `since` that will not parse, 404 for a host in another
organization, exactly as the log endpoints answer. `GET /api/streams/{id}` SHALL be the one endpoint whose
response is not JSON: each frame's `data` is a JSON string of the text the host produced, and the last frame is
`event: end` whose data says what ended the stream. A stream in another organization, in a project the token does not
reach, or one that has already ended, MUST answer
404, and a web terminal's stream MUST answer 404 too, since that one is a person's. **The
connection is the watch**: closing it ends the stream when nothing else is watching, which is what stops the
follow on the host. An idle stream MUST send an `event: ping` frame every 25 s so a proxy does not decide it is
dead.

#### Scenario: A tail on an offline host answers 503
- **WHEN** a client calls a tail endpoint for a host that is not reporting
- **THEN** the hub answers 503 without waiting for the host

#### Scenario: An ended or foreign stream is not found
- **WHEN** a client calls `GET /api/streams/{id}` for a stream that has already ended or belongs to another
  organization
- **THEN** the hub answers 404

#### Scenario: Closing the connection stops the follow
- **WHEN** the last client watching a stream closes its connection
- **THEN** the stream ends, which is what stops the follow on the host

### Requirement: since and match parse consistently, and mount metrics take path as a query parameter
`since` SHALL accept a Go duration (`30m`, `24h`), a day count (`7d`) or an RFC 3339 time; one a logs endpoint
cannot parse MUST answer 400. `match` SHALL be a case-insensitive substring; on a logs endpoint it narrows
`output` to the lines containing it, keeping the last `lines` that match. Mount metrics MUST take their mount's
path as the query parameter `path`, never a URL segment: `"/"`, the mount worth asking about most often, is
exactly the one value `net/http`'s `ServeMux` can never route as a `{path}` segment, since a decoded segment of
`"/"` collides with the wildcard's own trailing-slash bookkeeping — every other path works as a segment too, but
the query parameter is the one shape that always does.

#### Scenario: An unparsable since is refused
- **WHEN** a logs endpoint receives a `since` value that is neither a Go duration, a day count, nor an RFC 3339
  time
- **THEN** the hub answers 400

#### Scenario: Mount metrics for the root mount use a query parameter
- **WHEN** a client requests mount metrics for the root mount
- **THEN** it passes `path=/` as a query parameter, never as a URL segment

### Requirement: A command endpoint reports the tool's own failure at 200, offline at 503, and a missed deadline at 504
A restart, an update, a task run or a logs request SHALL answer 200 with `ok` false and `error` set when the tool
itself failed on the host; it MUST answer 503 when the host is offline and 504 when the host did not deliver a
result inside the command timeout. A host that is not polling is the usual reason for either. `POST
…/tasks/{id}/run` SHALL answer like a restart: 200 with the task's own output whether it worked or not, 400 for
an application that runs on no hosts, 503 when none of its hosts is reporting, and 504 when the host took the
command and never answered. It is the longest wait any request in the hub makes — five minutes, a task's own
bound — so a reverse proxy in front of the hub MUST allow one, or a long task's run reads as a gateway timeout
there while it goes on running on the host and still leaves its event.

#### Scenario: A failed tool still answers 200
- **WHEN** a restart, update or logs command fails on the host itself
- **THEN** the endpoint answers 200 with `{"ok": false, "error": "..."}`, not an error status

#### Scenario: An offline host answers 503 without waiting
- **WHEN** a command endpoint is called for a host that is not reporting
- **THEN** the hub answers 503 inside the command timeout, never waiting past it

#### Scenario: A task run that never gets an answer times out at 504
- **WHEN** a host takes a task's run command and never answers within the command timeout
- **THEN** the endpoint answers 504

### Requirement: The release and version endpoints answer 400, 404 or 503
`GET /api/agent/release/{version}/{arch}` and `GET /api/releases` SHALL answer 400 for a version
`model.ValidVersion` refuses, 404 for one GitHub has no such release or asset for, and 503 when the hub was not
given `MACHINATOR_GITHUB_TOKEN` or `MACHINATOR_RELEASES_REPO` at all.

#### Scenario: A misconfigured hub cannot serve releases
- **WHEN** the hub was started without `MACHINATOR_GITHUB_TOKEN` or `MACHINATOR_RELEASES_REPO`
- **THEN** `GET /api/releases` and `GET /api/agent/release/{version}/{arch}` answer 503

### Requirement: Every metrics endpoint answers an array with its tier in a header
Every metrics endpoint SHALL answer with the same array it always has — `[]` rather than `null` when empty,
never an object wrapping it — and MUST set `X-Machinator-Tier` to `"raw"`, `"5m"` or `"1h"`, naming which table
the series came from, chosen by how far back `since` reaches. A window inside the raw retention window MUST read
raw samples; beyond it, the 5-minute rollup; beyond that, the hourly one, coarser than `step` ever forces it
finer than the rollup's own bucket width.

#### Scenario: A far-back window reads the hourly rollup
- **WHEN** a metrics request's `since` reaches beyond both the raw retention window and the 5-minute rollup
- **THEN** the response is read from the hourly rollup and `X-Machinator-Tier` answers `"1h"`

### Requirement: The events export streams from the store, and since defaults to no lower bound
`since` on `GET /api/events/export` SHALL be the one exception to its own default elsewhere: empty means no
lower bound rather than the 24 hours `/api/events` falls back to, because an export that named no window is
asking for everything the retention window has not pruned yet. `format` MUST be `jsonl` (the default, one JSON
`Event` per line) or `csv` (a header row, then one row per event); an unrecognised value MUST answer 400. Rows
MUST be written to the response as they are read from the store rather than collected first, so an export is not
a memory allocation proportional to how much history it names.

#### Scenario: An export with no since exports everything retained
- **WHEN** a client calls `GET /api/events/export` without a `since` parameter
- **THEN** the export has no lower bound, covering everything the retention window has not pruned

#### Scenario: An unrecognised format is refused
- **WHEN** `GET /api/events/export` is called with a `format` other than `jsonl` or `csv`
- **THEN** the hub answers 400

### Requirement: Route registration lives in one table, tested against the mux
Registration SHALL live in one table, `internal/hub/api/table.go`: each entry carries its method, its pattern,
its handler, a one-line summary, the door it needs — `agent`, `read`, `act` or `none` — its path, query and
header parameters, and the Go type of its JSON response and, where it takes one, its request body. `New` MUST
build the mux from the table and nowhere else, so every route is spelled exactly once. A test MUST assert the
table and the mux agree with each other — every entry answers something other than 404 to a method it does not
serve, and a path the table does not name is a plain 404.

#### Scenario: An unnamed path is a plain 404
- **WHEN** a request names a path the route table does not list
- **THEN** the mux answers a plain 404

#### Scenario: A wrong method on a known path is not a 404
- **WHEN** a request uses a method a table entry does not serve, on that entry's own path
- **THEN** the mux answers something other than 404 for it

### Requirement: GET /api/openapi.json renders the OpenAPI 3.1 document from the same table
`GET /api/openapi.json` SHALL be the OpenAPI 3.1 document rendered from the same table, behind the read door like
every other non-agent `/api/*` route — "one credential per door, both ways" makes no exception for a client that
does not hold one yet — rather than unauthenticated. `info` MUST carry the hub's own build version, `servers`
the single relative `"/"`, `paths` one operation per entry with its parameters and a `security` requirement
built from its door, and `components.schemas` the model types the table references, produced by a small
hand-written reflector — no library — that reads json tags, turns a slice into an array and a struct into a
named schema referenced by `$ref`, `time.Time` into a `date-time` string, and a pointer into an optional field.
A request struct's own `required` list MUST come only from an explicit `api:"required"` tag on the fields its
handler truly rejects a request for missing — never from a bare field lacking `omitempty`, since a field a
handler defaults, `POST /api/checks`'s own `interval_seconds` among them, is not one a caller had to send — while
every other struct, a response or an internal contract such as `Report` or `CommandResult`, still falls back to
`omitempty` and a pointer. A response streamed as one JSON document per line rather than one, the events
export's own `application/x-ndjson`, MUST say so in its schema's own `description`, since OpenAPI 3.1 has no
schema for a repeating byte stream, beside `text/csv`, the export's other media type, described the same way. A
response whose body is not JSON at all, the agent's own release download, MUST be described with OpenAPI's own
binary idiom — `"type": "string", "format": "binary"` — its `X-Machinator-Sha256` response header named beside
it. A test MUST decode the document and check every table entry has an operation, every `$ref` it carries
resolves to a schema that exists, and two requests for it produce identical bytes. Generated clients are what the
document is for; none ships here.

#### Scenario: The OpenAPI document needs the read scope
- **WHEN** a client without any API token calls `GET /api/openapi.json`
- **THEN** the hub refuses it the same way it refuses any other non-agent `/api/*` route without a token

#### Scenario: A defaulted field is never required
- **WHEN** a request field is defaulted by its handler rather than rejected when missing, such as `POST
  /api/checks`'s `interval_seconds`
- **THEN** the generated schema's `required` list does not name it

#### Scenario: The document is stable across requests
- **WHEN** the same client requests `GET /api/openapi.json` twice
- **THEN** the two responses are identical byte for byte

### Requirement: A host carries its last reported OS update state

`Host`, as `GET /api/hosts`, `GET /api/hosts/{host}` and the `get_host` and `list_hosts` tools return it, SHALL carry
`os_updates`: the last `os_updates` the host reported since the hub started (`pending`, `security`,
`security_since`, `reboot_required_since`, `reboot_packages`, `checked_at`), or `null` when none, as for a host in
SSH mode. `pending`, `security`, `security_since` and `checked_at` are `null` while the agent does not know them. The
key is added; no key is renamed or removed.

#### Scenario: A host that reported
- **WHEN** a host's last report carried `os_updates` with `security` 2
- **THEN** `GET /api/hosts/{host}` returns `os_updates.security` 2

### Requirement: Snooze routes

The API SHALL serve:

| Route | Scope | Returns |
| --- | --- | --- |
| `GET /api/snoozes` | read | `[Snooze]`, active ones first, then those that ended in the last seven days, `[]` when none |
| `POST /api/snoozes` | act | the created `Snooze` (201) |
| `DELETE /api/snoozes/{id}` | act | 204; the alerts it held are decided again |

The body of `POST /api/snoozes` SHALL carry `level` (`org`, `host` or `subject`), `host` (an id or a name; for
`host`, and for `subject` except a check), `subject` (for `subject`), `mode` (`snooze` or `unsnooze`, default
`snooze`), `until` (RFC 3339) or `for` (a Go duration), `reason` and `min_severity` (`warning` or
`critical`; `info` is refused, since it would hold nothing); exactly one of `until` and `for` is required.

A `Snooze` SHALL carry `id`, `level`, `host_id`, `subject`, `mode`, `until`, `reason`, `min_severity`, `created_by`,
`created_at`, `active` and `held`: the open alerts it currently holds, each with `kind`, `host_id`, `subject`,
`severity` and `opened_at`, and `[]` when it holds none. A snooze of another organization SHALL answer 404.

#### Scenario: Without act
- **WHEN** a read-only token posts to `/api/snoozes`
- **THEN** it answers 403 and nothing is stored

#### Scenario: A snooze lists what it holds
- **WHEN** `GET /api/snoozes` is read while a host snooze holds an open `unit_failed` alert
- **THEN** that snooze's `held` carries the alert's `kind`, `host_id`, `subject`, `severity` and `opened_at`

### Requirement: A refusal shows only its own text, and no answer shows the cause of a failure
A route whose request can be refused SHALL answer a refusal of the caller's input with 400, unless the refusal has a
status of its own. A provider's rate limit or server failure, which is a 429 or a 5xx from a cloud provider, a tunnel
provider or GitHub, SHALL answer 502 naming the provider's status, and so SHALL a tunnel provider's answer that cannot
be read. Any other error that has no status of its own MUST answer 500 with `{"error": "internal error"}` and MUST be
logged with its cause. A refusal says what is wrong with the request or what a provider answered: it MUST NOT carry the
cause of a failure or a token. The contract is the status and these rules. The wording of a refusal is not part of it
and MAY change.

#### Scenario: A refused value
- **WHEN** a database is created with a `public_port` that is not a port
- **THEN** the hub answers 400 with a text that names the value

#### Scenario: A name already taken
- **WHEN** a project is renamed to the name of another project
- **THEN** the hub answers 400 with a text that names the taken name, and nothing of the database's error

#### Scenario: A provider outage
- **WHEN** a tunnel is attached and the tunnel provider answers 503
- **THEN** the hub answers 502 with a text that names the provider and its status

#### Scenario: A failure that is not the caller's
- **WHEN** the database fails while a channel is being created
- **THEN** the hub answers 500 `internal error` and logs the cause

### Requirement: Alert routes

The API SHALL serve:

| Route | Scope | Returns |
| --- | --- | --- |
| `GET /api/alerts` | read | `[Alert]`, the open ones, oldest first, `[]` when none |
| `POST /api/alerts/{id}/close` | act | the closed `Alert` (200) |

An `Alert` SHALL carry `id`, `kind`, `host_id` (empty for an alert that belongs to no host), `subject`, `severity`,
`message`, `opened_at`, `resolved_at` (`null` while it is open) and `held_by` (the id of the snooze that held its
opening notification, empty when none did). A close SHALL take no body. It SHALL answer 409 with the refusal's text
while the alert's problem is still there, the hub cannot tell yet, or the alert waits on a decision, 404 for an id that
is not the organization's, and the alert as it is for one already resolved. See the `hub` requirement "An open alert is
closed by hand only once its problem is gone".

#### Scenario: Without act
- **WHEN** a read-only token posts to `/api/alerts/7/close`
- **THEN** it answers 403 and the alert stays open

#### Scenario: The problem is still there
- **WHEN** the alert is a `check_down` whose check still fails
- **THEN** the close answers 409 with an `error` that starts with `the problem is still there`

#### Scenario: Another organization's alert
- **WHEN** a token closes an alert of another organization
- **THEN** it answers 404 and that alert stays open
