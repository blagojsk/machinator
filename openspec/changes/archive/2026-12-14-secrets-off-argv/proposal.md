## Status

Found by the batch 3 plan review (PR #185, findings F26, F28, F29 and F33), 2026-12-14. Built as the fourth
line of batch 3, `feat/secrets-off-argv`, on `batch/people`; nothing is built yet. It is a security fix and
needs no product decision. The owner asked for migration `035_stack_revision.sql` on
2026-12-14 ("Yes, all three", for 033, 034 and 035), which releases `tasks.md` 0.1. One step
of it is run by the owner after the release is installed: re-applying the stacks that already exist
(`design.md`, "Stacks that already exist").

## Why

**What.** Every secret machinator itself puts on a command line it builds moves off it: into the environment
of the process, an env-file, or a configuration file.

**For whom.** Everybody whose host runs a managed database, a Cloudflare tunnel, a deploy from a GitHub App
source, a build with build-time variables, or was provisioned at a cloud provider.

**Why it matters.** A command line is not private. Every process on a host can read every other's
(`/proc/<pid>/cmdline`), and machinator publishes it: `GET /api/hosts/{host}/processes` returns the top
processes with their joined command lines to every member of the organization with the `read` scope. Today a
managed Redis database's password is in that list for as long as the database runs, a Cloudflare tunnel's
connector token for as long as the tunnel runs, and a PostgreSQL or MySQL password for the length of every
backup. `project-access` (batch 3, line 1) is the first change to say that a member cannot learn another
project's secrets, and its review is what found that machinator's own command lines break that.

**Why it waits.** Nothing waits. It is independent of the batch's other three lines and may merge in any
position.

## What Changes

- The backup engines stop passing a database's password as an argument: `docker exec` and `docker run` take it
  from an env-file, `redis-cli` from `REDISCLI_AUTH`.
- `redis-server`, in a managed Redis database and in the scratch container a verification restores into,
  reads `requirepass` from a configuration file a fixed start script writes inside the container, and no
  longer takes `--requirepass`.
- `cloudflared` reads its connector token from `TUNNEL_TOKEN` in an env-file and no longer takes `--token`.
- A deploy from a GitHub App source gives `git` its installation token through `GIT_ASKPASS` and the
  environment. The token is no longer part of the URL on `git`'s command line, and no longer written to the
  checkout's `.git/config`.
- A buildpack build takes its build-time variables from an env-file. A `docker build` names them
  (`--build-arg NAME`) and reads their values from an environment that holds a short fixed list of the
  agent's variables and nothing else; a build-time variable named as something `docker` itself reads
  (`DOCKER_HOST`, `PATH` and the like) is refused. An application with such a variable stops deploying
  until it is renamed.
- `deploy/install.sh`'s own downloads give `curl` and `wget` the GitHub token through a configuration read
  from standard input or a 0600 file, not a `-H` argument.
- Cloud-init for a provisioned server writes the host token and the GitHub token to a 0600 file and hands the
  installer the file. `deploy/install.sh` gains `--env-file`.
- One test enumerates every command builder and fails for any argv element that contains a sentinel secret.
- A page for the platform operator lists the Redis databases and Cloudflare tunnels still running with a
  secret on their command line and re-applies each on a button. A database is told to save first, and is not
  restarted unless it did. Migration `035_stack_revision.sql` records which have been done.

## Capabilities

### New Capabilities

- `secrets-off-argv`: the rule that no command machinator builds carries a secret as an argument, where each
  secret travels instead, and how a stack started under the old rule is brought under the new one.

### Modified Capabilities

None by delta. Five main specs describe the old command lines in their own words (`databases`, `tunnels`,
`git-sources`, `build-packs`, `cloud-provisioning`); each is edited by hand at archive, as `tasks.md` section
9 lists, because each sentence sits inside a table or a requirement this change does not otherwise restate.

## Prerequisites

None. An agent older than this release keeps building the old command lines until it is updated, and a
tunnel it runs stays recorded as not yet done (`design.md`, "An older agent").

## Impact

Code: `internal/backup`, `internal/tunnel`, `internal/deploy`, `internal/hub/databases.go`,
`internal/hub/cloud`, `internal/model` (one field on a command's result, one command kind, the build-time name
rule), `internal/hub/web` (one page), `deploy/install.sh`. One migration. No `/api/` route and no MCP tool:
the count stays 146. No change to `go.mod`.
