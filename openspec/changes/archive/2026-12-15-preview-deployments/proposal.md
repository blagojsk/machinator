## Status

Answered 2026-12-15 by the owner in chat, "Approve all", to the batch's list of recommendations: decisions 2 to 8
take their recommendation. Decision 1, migration `038`, was approved the same day in chat, "Yes, all four", to
migrations 036 to 039.

Planned 2026-12-14 for batch 4 (`batch/platform`, cut from master at f98798d), line `feat/preview-deployments`;
nothing is built. `design.md` holds the decisions and `tasks.md` the build. The plan was checked against the
code at f98798d, and that check changed the backlog proposal of 2026-09-13 in four ways (`design.md`, "What the
check against the code changed"): no route is added for the webhook, nothing today removes a stack from a host,
a preview needs a poll because the hub may not be reachable from GitHub, and a migration is needed.

It waits on the owner for the decisions below. `tasks.md` 0.1 holds the build until they are answered here,
each with the owner's words and date. Each carries the plan's recommendation.

1. **A migration.** `038_previews.sql` adds two tables, `preview_settings` and `previews`, and changes no
   existing column. The number is fixed by the batch's order (`more-databases` `036`,
   `provisioned-servers-in-projects` `037`, this line `038`, `security-hardening` `039`). Recommended: yes. There
   is no change to `go.mod`.
2. **A new command kind, `remove_application`.** The agent brings one compose project down with its volumes
   and deletes that application's checkout. Nothing removes a stack from a host today, so a closed pull
   request would otherwise leave its containers running. The hub sends it for a preview alone; deleting an
   ordinary application stays as it is. Recommended: yes.
3. **No preview for a pull request from a fork.** A preview builds and runs the pull request's code on a host;
   a fork's author is anybody. Recommended: never in this change, with no setting to allow it.
4. **A preview receives the variables of the `preview` environment and of itself, and none set at the
   organization or the project scope.** Whoever may push a branch decides what the preview runs, so a secret
   it is handed is a secret that person can read. The cost is that a shared value is set once more, on the
   `preview` environment. Recommended: yes. The alternative is the ordinary resolution over all four scopes.
5. **Who may do what.** Turning previews on, choosing the host and the limits: `owner` or `admin`, with a reach
   of every project (the rule git sources and registries follow since batch 3), because it lets people who
   are not members of the organization run code on a host. Creating and removing one preview: whoever may
   operate in the project. Seeing one: whoever reaches the project. Recommended: yes.
6. **How a pull request reaches the hub.** The hub asks GitHub once a minute, outbound, with the GitHub App
   installation it already holds; where GitHub can also reach the hub, the existing webhook address takes the
   `pull_request` event and the preview appears sooner. Both need the owner to change the GitHub App on
   GitHub: the permission "Pull requests: Read-only", and, for the webhook, the "Pull request" event. No agent
   does that. An application on a deploy-key source gets branch previews made by hand and nothing automatic.
   Recommended: build both the poll and the webhook.
7. **The limits and their defaults.** At most 3 previews per application (settable 1 to 20); a preview not
   deployed for 14 days is removed (1 to 90); each service the hub knows of is capped at 1 CPU and 512 MiB (a
   compose service its runtime settings do not name is not); one named preview host per application.
   Recommended: these defaults, and a preview host that runs nothing in production, since a compose file from a
   branch can do on that host whatever Docker allows.
8. **The address.** A preview is served only under the preview host's wildcard domain, as
   `<application>-pr-<number>-preview.<wildcard domain>`, with one ordinary certificate per preview. The `*.`
   DNS record is the owner's, made by the owner, and previews cannot be turned on for a host that has no
   wildcard domain. One existing feature writes DNS: a host attached to a Cloudflare tunnel gets a record
   for every domain it serves. So previews are refused on a host behind a tunnel or a relay, and a tunnel is
   refused on a preview host; with that, nothing in this change creates, changes or reads a DNS record.
   Recommended: yes.

## Why

**What.** A deployment per pull request, or per branch on request, on its own address, removed from the host
when the pull request merges or closes, when it has sat unused, or when somebody removes it.

**Why this shape.** Deploys, the proxy, wildcard domains and git sources are built — see the `deploys`,
`proxy`, `wildcard-domains` and `git-sources` specs — and every one of them is keyed by an application's id:
the checkout, the compose project, the build log, the instant address, and since batch 3 who may read a
container. So a preview is an application of its own in a `preview` environment, and inherits all of that
with nothing rebuilt. What is new is the part that has no home today: knowing a pull request exists, bounding
how many run, and taking one off the host again.

**Why it waited.** It waited on nothing but being picked up. It follows batch 3 deliberately: project-scoped
access decides who sees a preview, and `secrets-off-argv` decides how a clone credential reaches `git`, and a
preview uses both unchanged.

## What Changes

- Adds two tables, `preview_settings` and `previews`, in migration `038_previews.sql`, both under forced
  row-level security.
- Adds the command kind `remove_application` and its agent handler in `internal/deploy`.
- Adds a poll of GitHub's open pull requests, once a minute, and a sweep that removes previews, on the hub's
  ticker.
- Changes `POST /api/hooks/github/{source}` to read `X-GitHub-Event`: `push` as today, `pull_request` for
  previews, anything else answered and ignored. No route is added for it; a push no longer deploys a preview.
- Adds five routes: `GET /api/previews`, `GET` and `PUT
  /api/projects/{project}/environments/{env}/applications/{app}/previews/settings`, `POST
  /api/projects/{project}/environments/{env}/applications/{app}/previews` and `DELETE /api/previews/{id}`.
- Adds five MCP tools: `list_previews`, `get_preview_settings`, `set_preview_settings`, `create_preview` and
  `remove_preview`; the catalogue becomes the count on `batch/platform` at this line's merge plus five. That is
  153 if `more-databases` and `provisioned-servers-in-projects`, which merge first, each added their one tool
  (146 today, then 147 and 148), and 152 if `destroy_database` was left out (`tasks.md` 0.3).
- Adds three event kinds: `preview_removed`, `preview_removal_failed` and `preview_skipped`.
- Adds `preview_of` to an application wherever one is encoded. No key is renamed or removed.
- Adds `machinator app preview list`, `settings`, `add` and `remove`, and a previews block on the projects page.
- Adds two refusals that keep DNS untouched: no previews on a host behind a tunnel or a relay, and no tunnel
  or relay on a host that enabled preview settings name or that still holds a live preview.
- Adds the refusals that keep a preview what it was created as: its runtime settings are not set by any caller
  of the store, the management CLI included, and a project or its `preview` environment is not renamed while a
  preview is live.
- Adds the refusals that keep a preview's stack from being orphaned: an application, environment or project
  with a running preview is not deleted, and a preview's application is changed only through its preview.
- Narrows the variables a preview is given to the `preview` environment's and its own (decision 4).

## Capabilities

### New Capabilities

- `preview-deployments`: the settings, the preview record, the reconciliation, the poll, the limits, removal
  from the host, and the doors.

### Modified Capabilities

- `git-sources`: the GitHub webhook dispatches on `X-GitHub-Event` and a push skips previews.
- `wildcard-domains`: what a preview's instant address proxies to is taken from its base application, and it
  never takes a name another application holds.
- `variables`: resolving for a preview leaves out the organization and the project scope (decision 4).

The `api` route table, the `mcp` tool table and its count, the `store` migration list, the `agent` spec's
command-kind table and the `cli` and `dashboard` specs each gain rows. None has a delta here: they are edited
by hand at archive (`tasks.md`, section 12), as `project-access` did, because a MODIFIED block would restate a
table the batch's other lines are also adding to. The `projects`, `deploys`, `compose-stacks` and `tunnels`
specs each gain one sentence that points at this capability, also by hand: what they say today stays true for
every application that is not a preview, and the rule for a preview is stated once, here.

## Prerequisites

The owner's answers above. On GitHub, by the owner, before a pull request preview can appear: the GitHub App's
"Pull requests: Read-only" permission, accepted on the installation. On the preview host, already possible
today: a wildcard domain (`machinator host wildcard`), whose DNS record the owner made.

## Impact

Builds on `deploys`, `proxy`, `wildcard-domains`, `git-sources`, `projects`, `project-access` and
`secrets-off-argv`. Touches `internal/model`, `internal/hub` and its store, API, MCP and web packages,
`internal/deploy`, `internal/agent` and `internal/cli`. Agents must be updated before a preview can be removed
from their host; until then a removal is retried and reported.
