# Tasks

Branch `feat/secrets-off-argv`, cut from `batch/people` and merged back with `--no-ff`; it is one of the
batch's four lines (`project-access/design.md`, "Batch"), waits on none of the others and may merge in any
position. Migration `035_stack_revision.sql`. No `/api/` route and no MCP tool: the count stays 146.

Rules the build must keep (CLAUDE.md and `.claude/rules/`): a secret is never printed, logged or returned,
and a sentinel in a test is a made-up value; `Service` is the only door to the store and handlers are parse,
call, encode; every action writes an `action` event naming the actor; a resource that is not the caller's is
a 404; a method that crosses organizations is on `Store.Across()` and named `…AcrossOrganizations`; a name
that becomes part of a path or an argv is checked against a pattern, never sanitised; no dependency is
added; tests are table-driven with `t.Run` and a database comes from `storetest.Open(t)`; lines are at most
120 characters and comments sparing. Never two `go test` runs in one tree. `design.md` holds the decisions
these tasks lean on.

## 0. Gate

- [x] 0.1 Migration `035_stack_revision.sql` awaits the owner's yes: CLAUDE.md lists adding a migration
      under "never, unless explicitly asked", and the plan review is not the owner. Until the yes is
      recorded in `proposal.md`'s Status with the owner's words and date, section 5, tasks 6.1, 6.3 and 7.1
      and the stack-revision half of 3.1 are not built; sections 1 to 4 and 8, which need no migration, are.
      If the answer is no, section 5 is redesigned without a column before it is started. Verified by the
      Status line.

## 1. The test first

- [x] 1.1 One test over every command builder, written before any builder is changed and failing for each row
      of `design.md`'s sweep table. It lists every function of `internal/backup`, `internal/deploy`,
      `internal/tunnel`, `internal/proxy`, `internal/collect` and `internal/hub/cloud` that assembles an argv
      or a shell line, and `databaseCompose` per engine; calls each through the recording runner with a spec
      whose every secret field is a distinct made-up sentinel; and fails, naming the builder and the
      argument's index and never the value, when any argument or any `command:` entry contains a sentinel. A
      compose file is checked after the test has interpolated it as compose does, `${NAME}` and `$NAME`
      replaced from the command's `Variables` and `$$` by `$`: the hub writes a reference and not the value,
      so the text as written holds no sentinel today either and the row could not fail. A source scan of those
      packages for calls of the runner and of `exec.Command` is compared with the table, so a builder the
      table does not list fails the test by name. Verified by the test failing on `batch/people` as it stands
      for exactly the eight Go rows of the sweep table (the ninth, the installer's downloads, is a shell
      script's and is 3.5's) and for nothing else, the failing names recorded in the pull request, and by its
      passing when section 4 is done; and by adding a throwaway builder locally and seeing it named, then
      removing it.

## 2. Databases

- [x] 2.1 The env-file helper in `internal/backup`: a 0600 file in a directory from `os.MkdirTemp` under the
      backup root, removed on return; a value holding a newline is refused. The agent clears leftovers of a
      killed run from that root when it starts. Verified by a table test of content, mode, removal after a
      failing command and the refusal, and by a leftover directory being gone after the backup engine is
      constructed.
- [x] 2.2 `internal/backup/engines.go`: every `docker exec` and the scratch container's `docker run` or
      `docker create` take `--env-file`; `redis-cli` loses `-a` and reads `REDISCLI_AUTH`; the scratch Redis
      container runs the start script of `design.md`. The log redaction in `backup.go` stays. A password
      holding `"`, a backslash or a newline is refused. Verified by 1.1 for these builders, by exact-argv rows
      per engine and command, by the refusal rows, and by the package's existing tests against the fixture's
      Docker: a backup, a verification and a restore per engine succeed, once with a generated password and
      once with one holding a space and a `#`. `saveCommand` for the new `save_database` kind
      (`model.SaveDatabase`, in `model.CommandKinds`; the agent's dispatch beside `backup_database`):
      `redis-cli --no-auth-warning SAVE` through the env-file, ok only when the reply is `OK`, refused for an
      engine that is not Redis, and listed with `backup_database` in the agent's `timeoutFor` so it gets the
      deploy timeout. Verified by 1.1, an exact-argv row, rows for a reply of `OK`, an error reply and a
      non-Redis engine, and against the fixture's Docker by the snapshot file's modification time moving.
- [x] 2.3 `databaseCompose` for Redis: `environment:` carries the password variable from `.env`, `command:` is
      the start script with `$$`, `stop_grace_period: 5m`, and nothing is mounted but the volume. One constant
      holds the script for this and for 2.2. Verified by 1.1; by the compose text; and by the test F33 asked
      for, against the fixture's Docker with the image the model names (`redis:7-alpine`): the stack comes up
      and the container is still running after five seconds; `PING` without a password is refused and with it
      answers; `docker top` shows no password in any process's arguments; and the user `redis-server` runs as
      is the user it runs as in a container of the same image started with no `command:` at all.

## 3. The tunnel, git, builds and cloud-init

- [x] 3.1 `internal/tunnel` `configureCloudflare`: `--env-file` with `TUNNEL_TOKEN`, no `--token`, the file
      removed on return. Verified by 1.1 and an exact-argv test, and by the existing redaction test still
      passing. That the pinned `cloudflared` image reads `TUNNEL_TOKEN` is shown against the fixture's
      Docker: the image run with a made-up, well-formed token in an env-file and run with none log different
      failures, the first about the token or the connection and the second about a missing token, and the
      test asserts they differ and that the first does not hold the second's text. A connected tunnel is
      `verify-cloudflare-tunnel`'s, which needs an account. The agent's result for `configure_tunnel`
      carries `stack_revision` 2 (`model.CommandResult`, `json:"stack_revision,omitempty"`), verified by a
      row of the tunnel package's result test.
- [x] 3.2 `internal/deploy` git: the token is taken out of `clone_url` before any `git` command; the URL given
      to `git` is `https://x-access-token@github.com/<owner>/<repo>.git`; `GIT_ASKPASS` names a fixed helper
      of mode 0700 in the agent's temporary directory and the token is in the child's environment;
      `GIT_TERMINAL_PROMPT=0`; `-c credential.helper=` on each; the same environment on the clone, every later
      fetch and the unshallow. The deferred reset of the remote stays. The wire format is unchanged. Verified
      by 1.1; by a clone, a fetch and a second deploy against an `httptest` server speaking git's smart HTTP
      that answers 401 without the token; by `.git/config` of the checkout holding no token when the test
      server's handler reads it during the second deploy's fetch (after a deploy the deferred reset has
      already cleaned it, today as well, so reading it then would pass without the fix); and by a wrong token
      failing at once with git's message and no prompt.
- [x] 3.3 `internal/deploy` builds. `pack build` takes `--env-file` and no `--env`. `docker build` takes
      `--build-arg NAME` and is started with the design's fixed base environment plus the build's variables,
      through a runner call that replaces the child's environment and does not append to `os.Environ()`. One
      function in `internal/model` says whether a name may be build-time, used by the agent before a build
      (with the proxy rule, which needs the agent's `DOCKER_HOST`) and by the hub (without it). In
      `internal/hub/variables.go`, `SetVariable` and `ImportVariables` stop calling the store's `SetVariable`
      themselves and call one private method that refuses the name and then stores; an import with one refused
      name stores nothing. In `internal/cli/variables.go`, `var set` and `var import` call the same
      `internal/model` function before the store's `SetVariable`, `var import` for every name before the first
      is stored. Verified by 1.1; by exact-argv rows for the three build kinds; by the child's environment
      being exactly the base and the variables when the test's own environment holds `MACHINATOR_AGENT_TOKEN`
      and an unrelated variable; by a table of names (`DOCKER_HOST`, `DOCKER_CONFIG`, `DOCKER_BUILDKIT`,
      `BUILDKIT_PROGRESS`, `PATH`, `HOME`, `LD_PRELOAD`, `GIT_SSH_COMMAND`, `SSL_CERT_FILE` refused;
      `NPM_TOKEN`, `DOCKERFILE_PATH`, `MY_PATH`, `GOOGLE_KEY`, `XDOCKER_HOST` allowed; each row stating which
      rule; the proxy names allowed with no `DOCKER_HOST` and with a `unix://` one, refused with a `tcp://`
      one); by a deploy whose build variable is `DOCKER_HOST` failing with the message and the recording
      runner having seen no `docker build`; by the hub refusing `DOCKER_HOST` with `build_time` set on each
      write path, as a table over set and import through the REST routes and the MCP tools, each a 400 or the
      tool's error with nothing stored, an import of three names with the refused one last included; by the
      hub accepting `HTTP_PROXY` as build-time on both; by CLI rows on `storetest.DSN(t)`:
      `var set DOCKER_HOST=x --build-time` and a `var import --build-time` whose last name is `DOCKER_HOST`
      each exit non-zero naming the variable, with no row stored, and the same two without `--build-time`
      succeed; by a source assertion over `internal` outside tests that the store's `SetVariable` is called
      from exactly three places, the `Service`'s private method and the two in `internal/cli`, each of the
      latter preceded in its function by the name check; and by a `Dockerfile` build against the fixture's
      Docker whose `ARG` reaches a `RUN`. That `pack` reads `--env-file` is from its documentation; where the
      fixture has `pack`, a buildpack build reads the variable, and where it has not, the pull request says
      the flag was not exercised.
- [x] 3.4 `internal/hub/cloud` `CloudInit`: `write_files` of mode 0600 with the two variables, a `runcmd`
      that fetches the installer to a file, runs it with `--env-file` and removes both. Verified by 1.1, and
      by parsing the output as YAML and asserting the entry's mode, owner and content and that no `runcmd`
      line holds either sentinel.
- [x] 3.5 `deploy/install.sh agent --env-file PATH`: reads `NAME=value` lines without sourcing the file, takes
      `MACHINATOR_AGENT_TOKEN` and `MACHINATOR_GITHUB_TOKEN`, refuses another name, a missing file and
      `--env-file` together with `--token`. `--token` and `--github-token` are unchanged. `fetch` and
      `fetch_asset` give `curl` the header through `-K -` and a here-document, give `wget` a 0600 `--config`
      file that the function itself removes after `wget` returns, whatever it returned, and refuse a token
      with a `wget` that has no `--config`; a token holding a quote, a backslash or whitespace is refused.
      Verified by a case that puts a recording `curl` first on `PATH`, and one whose `PATH` holds a recording
      `wget` and no `curl` at all (a directory of links to the other tools the script needs, so `have curl` is
      false and the `wget` branch is the one that runs) and asserts the recording `wget` was called with
      `--config`; each installs with a sentinel token, and asserts no recorded argv holds it, the header
      arrived, and no config file is left; by the same `curl`-less `PATH` with a recording `wget` that exits
      non-zero, for the version lookup (`resolve_version`, which has no trap) and for an asset download: the
      install fails and no config file is left in the temporary directory; by `make install-check`, and by new
      cases in `deploy/install_test.sh`, run by hand on the OrbStack machine it needs and its output reported
      in the pull request.
- [x] 3.6 Plan review findings carried into the build (round 8 on #185). F50: the two failing-`wget` cases of 3.5
      also assert that `wget` was called with `--config=FILE` and that FILE existed while it ran. F52: 3.5 gains a
      refusal row for each refusal it states: a token with a `wget` lacking `--config` (on the `curl`-less `PATH`,
      a recording `wget` that reports no `--config`: non-zero exit, no `wget` download call), a token holding a
      quote, backslash or whitespace, and `--env-file` with another name, a missing file or `--token`. F53: 3.3's
      CLI rows gain `var set HTTP_PROXY=x --build-time` accepted while `t.Setenv("DOCKER_HOST", "tcp://…")`.
      Verified by those rows failing on an installer or CLI without the rule they test.

## 4. Close the list

- [x] 4.1 Run 1.1 with every builder changed. Verified by it passing with no row skipped, and by reverting
      each of the eight Go fixes in turn, locally, and seeing its row fail, shown once each in the pull
      request.

## 5. Stacks that already exist

- [x] 5.1 Migration `035_stack_revision.sql`: `databases.stack_revision` and `hosts.tunnel_stack_revision`,
      each `INTEGER NOT NULL DEFAULT 1`, each guarded. `AddDatabase` writes 2. The tunnel's attach writes the
      revision the agent's result carries, 1 when it carries none, and 1 again on detach. Verified by the
      migration test (existing rows read 1, a second apply changes nothing, the previous release's queries
      still run) and by store and service tests of the writers: a database created is at 2; a tunnel
      attached through a fake agent that reports 2 is at 2; one attached through a fake agent that reports
      nothing is at 1 and listed by 5.2.
- [x] 5.2 Store, on `Across()`: `StacksToReapplyAcrossOrganizations`, the Redis databases and Cloudflare
      tunnels at revision 1 with organization, host, agent version and last report. Verified on
      `storetest.Open(t)` with two organizations: a Redis database and a tunnel at 1 in each are listed, a
      PostgreSQL database, a relay tunnel and a Redis database at 2 are not.
- [x] 5.3 `Service.StacksToReapply`, `ReapplyDatabaseStack` and `ReapplyTunnel`, each refusing anyone but
      the platform operator with `ErrForbidden`, each re-apply refusing a host that is offline or a stack
      with a re-apply in flight, and doing its work on a detached goroutine. A database: `save_database`
      first, nothing more when it did not answer ok, then the deploy command, then revision 2 when it came
      up. A tunnel: `runTunnelConfiguration` gains its return value and writes
      `hosts.tunnel_stack_revision` under the proxy lock; `configureTunnel` keeps its goroutine;
      `ReapplyTunnel` calls `runTunnelConfiguration` and reads the outcome. Each writes the `action` event
      of `design.md` in the stack's organization. Nothing calls either at
      start-up. Verified in `internal/hub` with a fake agent: success, failure (revision stays 1, event says
      failed, no secret and no agent output in the event), a database whose agent answers the save with
      `model.UnknownKindText` or an error (no deploy command is sent, revision stays 1, the event says
      why), a tunnel whose agent reports no revision (stays 1, the event says the agent is older), a
      second call while the first is in flight (one command sent), a tunnel attach through the unchanged
      `AttachTunnel` (revision written, callers untouched), offline host, an owner who is not the
      platform operator, a PostgreSQL database's id (404); and a test that starts the service with stacks at
      revision 1 and asserts no command was queued.
- [x] 5.4 The re-apply against real containers, in the package's Docker fixture: a Redis
      stack brought up from the old compose text with a key written; re-applied; the key is read back,
      `docker top` shows no password, the volume is the same. A second case sends the save, then
      `docker kill`s the old container before the deploy command, and still reads the key: the claim "kept"
      rests on the save and not on a clean shutdown. Verified by that test, by its failing when the new
      compose text is replaced by the old, and by the key being lost in the second case when the save step is
      taken out, shown once (the first case survives on Redis's own shutdown save, which is why the second
      exists).
- [x] 5.5 The page: `GET /admin/stacks`, `POST /admin/stacks/databases/{id}/reapply`,
      `POST /admin/stacks/tunnels/{host}/reapply`, mounted in `web.go`, linked from `/admin`, 404 to anyone
      but the platform operator, the forms protected as every dashboard form is, by the session cookie's
      `SameSite=Lax` (`internal/hub/web/auth.go`); the dashboard has no form token to carry. The count at the
      top, the downtime sentence of `design.md` beside the buttons, each host's agent version, the sentence
      that a tunnel's host needs its agent updated first, the button absent for an offline host and for a
      stack with a re-apply in flight, which shows `re-applying`. Verified by handler tests per viewer
      (platform operator, owner, signed out) and per row state.

## 6. Documents and the browser

- [x] 6.1 `README.md`'s install section gains the upgrade step: update the agents (`machinator fleet update`),
      open `/admin/stacks`, re-apply each row at a time that suits its owner; what each press interrupts
      and for how long, and that a database is best re-applied when it is quiet; that until then the secret is
      in the host's process list; and the build-time variable names that are now refused, with the message a
      deploy fails with. Verified by reading the rendered section and following it once on the dev fixture.
- [x] 6.2 Comments that state the old behaviour are corrected where the code changes (`databaseCompose`'s
      "Redis takes its password on the command line", `CloudInit`'s doc comment, `model.GitHubCloneURL`'s).
      Verified by `grep -rn "requirepass\|on the command line" internal` read line by line.
      Read line by line on 2026-12-14: the three named comments already state the new behaviour; the two in
      `internal/tunnel/tunnel.go` that said the connector token travels as an argument are corrected.
- [x] 6.3 Browser drive on the dev fixture, signed in as the platform operator: a Redis database created
      before the change is on `/admin/stacks`; its button re-applies it; the row leaves; the host's process
      page no longer shows the password; the organization's event log shows the action with the operator's
      name. Signed in as an owner who is not the platform operator: `/admin/stacks` is the 404 page.
      Verified by the screenshots attached to the pull request and the console free of errors.

## 7. Rollback

- [x] 7.1 The rollback note in the README's install section: the previous release runs on the migrated
      schema; stacks already re-applied keep running from their configuration file; a database created
      after the rollback has its password on its command line again and shows as revision 1 when the
      release returns. Verified by reading the rendered section, and by the migration test's
      previous-release queries of 5.1.

## 8. End to end

- [x] 8.1 `internal/e2e`: with the hub and an agent running, create a Redis database, back it up and fail a
      restore, then read every event and every backup log written and assert the database's password is in
      none. That is all this test can carry: every collector in `internal/e2e` is a fake, so there is no
      container to list and no argv recorded. The server's command line is asserted with `docker top` in
      the Docker-fixture tests of 2.3 and 5.4, and the backup's commands in 1.1 and 2.2's exact-argv rows.
      Verified by that test, and by its failing when the fake agent's backup log is made to hold the
      password.

## 9. Archive

- [x] 9.1 Hand edits to main specs that no delta carries, listed in the archive commit: `databases` ("Engines"
      table and the backup and verification requirements: `--env-file`, `REDISCLI_AUTH`, the configuration
      file; `redis-cli -a …` and "`PGPASSWORD` in the environment" as argv wording removed); `tunnels` (the
      connector runs with `TUNNEL_TOKEN` from an env-file); `git-sources` (the requirement that sends
      `clone_url`: the agent keeps the token out of every `git` argument and out of `.git/config`);
      `build-packs` (the build table's `--build-arg NAME=value` becomes `--build-arg NAME` with the value in a
      clean environment, `pack`'s `--env` becomes `--env-file`, the refused names, and the sentence that a
      build argument is in the image's history); `variables` (a build-time variable's name is refused when
      `docker` reads it); `cloud-provisioning` (the `runcmd` and the `write_files` entry); `agent` (the
      installer's `--env-file`, its downloads' `-K` and `--config`, the new command kind `save_database`);
      `dashboard` ("Account and platform pages exist alongside the tenant pages" gains `/admin/stacks`);
      `agent` ("Every command SHALL post exactly one `model.CommandResult`": the result of `configure_tunnel`
      carries `stack_revision`). Verified by
      `grep -rn "redis-cli -a\|--requirepass\|--token <token>\|x-access-token:" openspec/specs` returning
      nothing but the `git-sources` wire format, and by `openspec validate --all --strict --no-interactive`.
      Done in the archive commit: the hand edits are those named above, in `databases`, `tunnels`, `git-sources`,
      `build-packs`, `variables`, `cloud-provisioning`, `agent` and `dashboard`, and the archived capability's
      Purpose, which the delta left as the placeholder, is written. The grep returns only the `git-sources` wire
      format.

## 10. Ritual

- [x] 10.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool was added: the count
      stays 146 after `project-access` (143 before it), and
      `grep -c 'mcp.AddTool' internal/hub/mcp/mcpserver.go` agrees with whichever the branch holds. The line
      itself is merged on its quick part (`make quick`) and the tests of the packages it changed; the full
      gate runs once on `batch/people`.
      Done: `make check` exit 0 at 18c0f6b on 2026-12-14, recorded on PR #185.
