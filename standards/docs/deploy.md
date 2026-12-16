# Deploys, services and migrations

Every app on a host follows this one pattern, adapted to its stack. No app keeps a lasting
exception (`.claude/rules/core.md`, "One approach, no departures"): what an app does not meet yet is a dated open
change in its `openspec/` that brings it in line, or a dated list in its `CLAUDE.md` where it keeps no `openspec/`.

**A product with no TEST runs PROD alone** (owner, 2026-12-14: "no need for new test environments where there are
none"): one environment, one port, no TEST deploy user or workflow. Its `CLAUDE.md` says it has no TEST; a release goes
to PROD with no TEST deploy before it, and the approver's yes for each PROD deploy stands. A TEST is added only on the
owner's yes.

## Releases

- **Build once, on GitHub, from the tagged commit's clean checkout**: the release workflow tags a merge into master,
  builds it and publishes it in the same run, and runs no tests (`.claude/rules/gates.md`). The artifact is a GitHub
  release: the binary, jar or web bundle, plus `SHA256SUMS`. A container stack's artifact is a ghcr.io image tagged
  with the version, and its release carries an `IMAGE_DIGEST` asset (one line, `sha256:<hex>`) that the release
  workflow checks against what ghcr.io serves for the tag. The host pulls the tag, refuses it unless it still names that
  digest, and pins `<image>:<version>@<digest>`.
- **A release is immutable.** A version is never rebuilt or re-uploaded. A fix is a new version.
- **The host builds nothing.**

## Deploy access

- **Never deploy as root.** Each environment has its own deploy user (`<app>-deploy`, `<app>-test-deploy`; a PROD-only
  product has the first alone): a system user, password locked, shell `/bin/sh`, home and `~/.ssh` `root:root 0755`,
  `authorized_keys` `root:root 0644`. **Nothing else lives in a deploy user's home**, and no script changes its mode:
  sshd reads `authorized_keys` as that user, so a home turned 0700 locks the deploy key out. Downloads stage in their
  own root 0700 directory (for example `/var/lib/<app>-deploy-stage`, or under `/run`), never in a deploy user's home.
  The deploy's test harness checks that every deploy user's home and `~/.ssh` are unchanged after a deploy.
- **Its only key is forced**: `restrict,command="/usr/local/sbin/<app>-deploy-ssh"`. The forced command accepts two
  request forms, each `deploy <version>` (or the stack's equivalent): a release version, and, from the TEST deploy user
  only, a branch build's `<version>-<sha>` with the build on stdin; it logs and refuses anything else, and runs one root
  script through one sudoers line. The calling user picks the environment, never the request.
- **Prod installs published releases only.** The host fetches the release itself, by version, with the run's read-only
  token on stdin (never on a command line, never on disk), and checks each asset against `SHA256SUMS` (a container
  stack: its image against `IMAGE_DIGEST`). No workflow uploads prod code. TEST may also take a branch build of a pushed
  commit, built locally from a clean clone or by the TEST deploy workflow, streamed on stdin, size-capped and checked
  (`.claude/rules/gates.md`).
- **Keys are the owner's**: the owner issues and installs them by hand. The key is the deploy user's only key.

## The deploy, on the host

1. **Run detached from the SSH session**: as a transient systemd unit (`systemd-run`), so a dropped connection or a
   cancelled job cannot stop it halfway. One deploy per environment at a time (a `flock`, or the unit refusing a
   second start).
2. **Stage** the release under `releases/<version>/`, root-owned. A version already there with other checksums is
   refused. A container stack's staged release is its pinned `<image>:<version>@<digest>`.
3. **Prod: dump the database** (`pg_dump -Fc`) before any migration, **encrypted** with the backups' key
   (`openssl enc -aes-256-cbc -pbkdf2 -iter 200000`, a root-only key file) straight into a root 0600 `.dump.enc` in
   `/opt/backups/<app>/pre-migrate/`, so no plain file is ever written. It counts only once it decrypts and
   `pg_restore --list` reads it. Keep the newest 5 and none older than 31 days. A missing key, or a failed or
   unreadable dump, stops the deploy.
4. **Migrate**, the stack's way (below). A failed migration stops the deploy before anything is swapped.
5. **Swap and restart**: point the `current` symlink (or the compose image tag) at the new release and restart only
   this environment's unit. A deploy never enables an environment that is switched off.
6. **Check**: it succeeds only when the app answers healthy **and reports the deployed version**, on loopback, within
   a fixed window.
7. **On failure, roll back automatically only if the migration ledger's count is unchanged**: swap back and restart.
   If the count grew or cannot be read, leave the new version running and say so: the database must be restored (from
   the step 3 dump on prod) before the previous version is deployed.
8. Keep the newest five releases plus the one running before.

## Migrations

- **Expand, then contract.** A release only adds (tables, nullable columns, indexes). A drop or rename comes in a
  later release, once no deployed version uses the old shape. That keeps the previous version runnable on the new
  schema.
- **A one-way migration is recorded as one** in `openspec/`, and its deploy is preceded by a dump.
- **Each migration is its own transaction**, so a failure leaves the earlier ones applied and the failed one undone.
  A statement that cannot run in a transaction (`CREATE INDEX CONCURRENTLY`) is its own migration.
- A migration that ran is committed whether or not the service then starts. Nothing holds it open until health.

| Stack | Where migrations run | Ledger |
|---|---|---|
| Java (Spring Boot + Liquibase) | Embedded: Liquibase runs at startup, before the app serves | `databasechangelog` |
| Go | A `migrate` subcommand of the same binary, run by the deploy before the swap, as the service user | the app's own, `schema_migrations` unless the project names another |
| Payload (Next.js) | At container start | `payload_migrations` |

Stack details are in `.claude/rules/java.md`, `.claude/rules/go.md` and `.claude/rules/payload.md`, where the
repository carries them.

## Services

- **Never as root.** A systemd service runs as its own user per environment (`<app>`, `<app>-test`, never shared
  between environments) with `NoNewPrivileges`, `PrivateTmp`, `ProtectSystem=strict`, `ProtectHome` and
  `ReadWritePaths` limited to what it writes. A container runs as a non-root `USER`.
- Code and web roots are owned by root and not writable by the service. Env files are `0640 root:<user>`.
- Each environment cannot read the other environment's `/etc` and `/opt` directories. A systemd service names them in
  `InaccessiblePaths=`, each path `-`-prefixed so an absent environment does not stop the unit; a container mounts
  only its own environment's directories.

## Host files

The files a host runs live in the repository and are installed from it on the owner's yes: `deploy/` holds the
service units, the installer and their tests (`deploy/hub-backup/` the backup, restore-drill and failure units).
No directory is named after a host, so a move to another host renames nothing.

## Workflows

- **Named the same everywhere**: `release.yml` for the tag's release; `deploy-test.yml` and `deploy-prod.yml` for the
  dispatches, or `deploy-<part>-test.yml` and `deploy-<part>-prod.yml` where a repository deploys several parts.
- **Every action is pinned to a full commit SHA**, never a moving tag.
- **No third-party SSH or SCP actions.** The key lives only in the deploy step's env.
- **The host key is pinned in the workflow**, never `ssh-keyscan`, and ssh runs with
  `StrictHostKeyChecking=yes`.
- **Every deploy, prod and test, is an explicit decision**: a deploy workflow is `workflow_dispatch` only, started for a
  version or, on TEST, a branch build. Its version input is optional: a release tag, or blank for the newest published
  release (drafts and prereleases excluded), the same in every repository (owner, 2026-11-17: "Blank means newest"). A
  TEST deploy workflow also takes `branch_build` (a boolean, default false) and `commit` (a full SHA): with
  `branch_build` true it builds the dispatch's branch, refuses unless that branch's head is `commit` and the version is
  blank, and publishes nothing; a `commit` without `branch_build` is refused, and so is a dispatch without
  `branch_build` whose ref is not the default branch or a release tag. A PROD workflow has neither input. An agent
  asking for a prod deploy names the tag a blank would resolve to. Nothing deploys on a push, merge, tag, release,
  schedule or another workflow's completion (`push`, `release`, `schedule` and `workflow_run` never trigger a deploy).
  The release workflow's run on a merge publishes a release and deploys nothing.
- **A prod deploy is an approver's** (`.claude/rules/core.md`): an approver starting the dispatch, or an approver's yes
  for that version, in chat or by an approving email, is the go-ahead.
- **A test deploy is an agent's own decision** (owner, 2026-11-08): an agent deploys a release or a branch build whose
  gates passed, without asking, and checks the deployed version answers. It never touches prod, the hosts beyond the
  deploy, or another product.
- **Exception: static sites** with no server code and no database (on Cloudflare Pages, say) may publish automatically
  on a push to their production branch. The merge needs an approver's green light (`.claude/rules/gates.md`), so the
  merge is the decision.
- One deploy per environment at a time (`concurrency:` without cancel-in-progress).
