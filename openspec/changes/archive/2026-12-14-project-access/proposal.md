## Status

Approved 2026-12-11 (owner: "Proposed order (Recommended)", issue #178); batch 3, `batch/people`; nothing is
built yet. It is the first line of the batch and holds migration `033_project_access.sql`; `design.md` carries
the batch's build order.

The owner asked for migration `033_project_access.sql` on 2026-12-14 ("Yes, all three", for 033, 034 and 035).

The owner approved the plan's five product decisions on 2026-12-14 ("Yes, approve all five"). Three are this
change's:

1. No token and no tool creates an invitation; only the members page and `machinator user invite` do.
2. An admin cannot invite an owner; an invitation lasts seven days; there is one live link per address per
   organization.
3. A token restricted to a project is refused grant management and project creation.

The review of PR #185 (finding F1) widened the third without contradicting it: the refusal is for every
principal that does not reach every project, which is the restricted token of decision 3 and the consented
token of `mcp-oauth`'s decision 4 when its member is below `admin`. `single-sign-on` left the batch on
2026-12-14 (owner: "no SSO now"), and `secrets-off-argv` joined it the same day, so the batch is four
lines.

A sixth decision followed the same day (owner: "Yes, owner or admin"):

6. Creating a project needs `owner` or `admin`; a member holding `operator` no longer creates one.

Two more followed the same day, the owner answering both questions of the plan's last pass with "Yes, both":

7. A token restricted to a project is refused every write outside its project, host writes included: units,
   containers, stacks, engines, agent update, cleanup, proxy, tunnels, cloud servers, alerting and runbooks.
   It keeps its organization-scoped reads. The owner's words covered "the reads it has"; the review that
   followed (F12, F17) found that container logs are a way into another project, so those now follow the
   container's project for every principal, this token included, under open decision 9.
8. A member holding `operator` no longer adds or deletes a git source, an image registry or a storage target;
   that needs `owner` or `admin`, as does writing an organization-scope variable.

The third confirm round of PR #185 added two things that are fixes and not product choices, built whatever
decision 9 becomes: no event, notification or runbook result carries what an application printed (a task's
output moves to the task). The second thing that round found, machinator's own secrets on command lines, is
the change `secrets-off-argv`.

One decision was open, put to the owner on 2026-12-14 and answered the same day (owner, in chat):

9. Reading inside a container follows the container's project. A member below `admin`, and a token they
   consented to, no longer opens a terminal on a host, and no longer opens a terminal in, reads the logs
   of, or sees incident-summary log lines of a container that machinator did not deploy or that belongs to a
   project they hold no grant on. In an organization that uses no grants that is every container, until an
   admin grants the projects. Starting, stopping and restarting a container, unit journals and the process
   list stay with the role. `design.md` ("A door that reads inside a container…") has the reasons, and
   `tasks.md` 0.1 held that part of the build until the answer was recorded here. Approved: "Yes, approve
   decision 9" (owner, 2026-12-14).

The review's other defaults stand, the owner having raised no objection: a return address of at most 2800
bytes on `/login`, and narrowed principals listing organization-scope variables they cannot write.

## Why

**What.** Access to one project inside an organization, granted directly to one member with one role, so a
member below admin reaches only the projects they hold a grant on; a token optionally restricted to one
project; and the page that accepts an invitation, the last thing the invitation table waits on.

**Why this shape.** A grant per member per project is one table, one query and one row-level security policy,
and an organization sized for the hosted plans' host counts — 2, 10 and 50, see the `hosted-mode` spec — has
no group of people large enough to need a grouping layer between its members and its projects. A named group
of members can be added later as a way to create many grants at once, and it would write these same rows, so
nothing here has to change for it.

**Why it waits.** Nothing waits. The `organizations` spec already carries the members, the four roles, the
invitation record and the row-level security this narrows, and the `projects` spec already carries the
project, environment and application hierarchy a grant names. Both are built.

## What Changes

- Adds a `project_members` table: one row grants one member of an organization one role on one project.
- Adds migration `033_project_access.sql`, which creates that table with its row-level security policy and
  adds `project_id` to `tokens`.
- Adds the rule that combines an organization role with a project grant into the one role a member acts under
  inside a project.
- Adds 404 for every read and every action on a project a member holds no grant on, the same answer another
  organization's resources already give.
- Adds three routes and three MCP tools to create, list and revoke a grant (`list_project_members`,
  `grant_project_access`, `revoke_project_access`; the catalogue goes from 143 to 146), and a members page on
  the dashboard, `/settings/members`, that does the same three things.
- Adds an `action` event naming the actor on every grant created and every grant revoked.
- Adds a project restriction to an API token, so a token can see and act on one project alone.
- Adds the page that accepts an invitation, which sets a password and creates the membership at the invited
  role.
- Adds the doors that create an invitation, which nothing has today: `Service.CreateInvitation`, a form on the
  members page and `machinator user invite`. No API route and no tool creates one.
- Adds `--project` to `machinator token create` and a `next` parameter to `/login`.

## Capabilities

### New Capabilities

- `project-access`: a grant of one role on one project to one member of the organization, the rule that
  combines it with the member's organization role, and the project restriction an API token may carry.

### Modified Capabilities

- `organizations`: gains the doors that create an invitation, the invitation-acceptance page and the `next`
  parameter of `/login`. Nothing already written there changes.
- `scheduled-tasks`: a task run's event no longer carries what the task printed; the output is kept on the
  task as `last_output` and read through its project (review finding F23 of PR #185).

The `mcp` spec's tool table gains three rows and its count moves by three, and the `api` spec's route table
gains three rows. Neither has a delta here: both tables are edited by hand at archive, as `compose-stacks` did
(`tasks.md`, section 12), because a MODIFIED block would have to restate a table other lines of the batch are
also adding to.

## Prerequisites

none (Blagoj); `organizations` and `projects` are both built.

## Impact

Builds on `organizations` and `projects`. Narrows what a member reaches in `projects`, `deploys`, `variables`,
`databases`, `runtime-settings`, `scheduled-tasks` and `proxy`, and adds a column to `tokens` in `store`.
