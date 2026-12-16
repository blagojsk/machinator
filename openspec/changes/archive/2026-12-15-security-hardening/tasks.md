## Line and order

Line `feat/security-hardening`, branched from `batch/platform` (cut from master at f98798d), with a draft pull
request into it. It merges last in the batch's fixed order (`more-databases` `036`, `provisioned-servers-in-projects`
`037`, `preview-deployments` `038`, then this line), so that 1.2's schema test sees and classifies every `BYTEA`
column the others add; `hub-backup` takes no migration and may merge in any position. One migration,
`039_secrets_keys.sql`, creating `secrets_keys`; no change to
`go.mod`; no route, no tool, no command kind. `design.md` holds the decisions these tasks lean on.

What it shares with the batch's other lines, and where it can conflict:

| Line | Shared | How the conflict is avoided |
|---|---|---|
| all four | the migration number | fixed by the batch's order: `more-databases` `036`, `provisioned-servers-in-projects` `037`, `preview-deployments` `038`, this line `039`; `hub-backup` takes none |
| `hub-backup` | `Makefile`, `README.md`'s settings table, the `configuration` table; it adds no code to `internal/hub` and no flag to `machinator hub` (a host-run command, not a ticker in the hub) | each adds lines and changes none of the other's; the table rows are written by hand at archive (12.1) |
| `hub-backup` | nothing: it covers self-hosted hubs only; its decision 4 lets a self-hosted operator list their own key file in `MACHINATOR_HUB_BACKUP_FILES` | no file is shared. Its restore text for a self-hosted hub must name the key file, and a dump carries `secrets_keys` (`design.md`, "Failure modes") |
| `preview-deployments` (`038`) | `Service.Run` in `internal/hub/hub.go`: it adds a one-minute ticker and a `case`, this line an hourly ticker, a one-minute ring reload and their `case`s (6.1) | each adds its own lines to the ticker block and to the `select`, and changes none of the other's; this line merges after it and keeps its ticker as merged |
| `hub-backup`, `more-databases`, `provisioned-servers-in-projects` | `internal/cli/cli.go`: dispatch and usage text; `hub-backup` adds three cases and three usage lines, the others their commands, this line `secrets status` and the new flags' usage (3.2, 7.1, 7.2) | single insertions in different places; this line merges last and inserts beside what is there |
| `more-databases` (`036`) | `internal/hub/store/databases.go` and `rotate.go`'s neighbours | `sealValue(o.st.secretsKey, …)` call sites keep their text (2.3); the line adds no sealed column and no `BYTEA` column, only a widened check |
| `provisioned-servers-in-projects` (`037`) | `internal/hub/store/cloud.go` | the same; its two new columns are nullable `TEXT` foreign keys, nothing for 1.2 to classify |
| `preview-deployments` (`038`) | `internal/hub/store/deployments.go` (`hook_secret`), new tables | the same; `preview_settings` and `previews` hold no `BYTEA` column, nothing for 1.2 to classify |
| all three | 1.2's schema test | this line merges after them, so on `batch/platform` the inventory is still the ten columns of 1.1 and the test passes with no addition; a later change that adds a `BYTEA` column fails it until classified |

Rules the build must keep (CLAUDE.md and `.claude/rules/`): never store a token or a host secret in clear, and
never print a secret: no key, wrapped key or part of one in a log, an event, an error or a test's output;
`Service` is the only door to the store for the hub, and handlers are parse, call, encode; an action writes an
`action` event that names the actor; SQL is hand-written, parameterised and lives in `internal/hub/store`; a
migration guards itself and is never edited once shipped; `go.mod` is not changed; no agent sets a key on a
host, and no task here connects to one; every exported identifier has a doc comment that starts with its name;
everything takes its streams, its config and its clock as parameters and logs through `log/slog`; secrets are
compared in constant time; tests are table-driven with `t.Run`, temporary state comes from `t.TempDir` and
`t.Setenv`, and a database comes from `storetest.Open(t)`; new behaviour comes with a test that fails without
it; never two `go test` runs in one tree; lines are at most 120 characters and comments sparing; never commit,
push or tag unless asked.

## 0. Before building

- [x] 0.1 The owner answers decisions 1 to 9 of `proposal.md`. Decision 1 is the migration: until it is a yes,
      sections 2 to 8 are not started; section 1 does not wait on it. If it is a no, `design.md`'s "Rejected:
      two key files and no table" becomes the plan and this file is rewritten before any code. Verified by each
      decision's line in `proposal.md` carrying the owner's words and date.
      Done 2026-12-14: the owner answered "Approve all" for every batch 4 recommendation, decisions 1 to 9 included.
- [x] 0.2 If decision 6 is "ship it alone", section 1 is built on a fresh branch from master, not on this line,
      and passes its own milestone (`.claude/rules/gates.md`); this line then starts from section 2 with
      master merged into `batch/platform`. Verified by the branch the commits of section 1 are on.
      Done 2026-12-14: decision 6 was answered by the owner's "Approve all" and was not "ship it alone"; section 1
      was built on this line, not on a fresh branch from master.
- [ ] 0.3 The owner answers question 10 of `proposal.md`: whether `secrets rotate` was ever run on an existing hub.
      Verified by the answer's line in `proposal.md`; a yes adds an owner step to re-enter the values 4.1 will
      name.

## 1. The rotation covers every sealed column

- [x] 1.1 `internal/hub/store/rotate.go`: one exported-to-the-package list of the ten sealed columns with how
      each is keyed and whether it may be NULL (`variables` delta); `RotateSecretsKey` walks it, passing over
      NULL, and `RotationCount` gains `Databases`, `StorageTargets`, `EngineTargets`, `HookSecrets` and their
      `Skipped` twins. `internal/cli/variables.go`: the table and the two totals lines of `secrets rotate`
      print the four new kinds. Verified by `TestRotationCoversEverySealedColumn` in
      `internal/hub/store/rotate_test.go` on `storetest.Open(t)`: one organization with a variable, a cloud
      credential, a git source, a registry, a tunnel credential, a managed database, a storage target, an
      engine target with a URL and one without, and an application with a hook and one without; after
      `RotateSecretsKey` a second store opened with the new key reads all nine values back unchanged through
      the store's own readers, and one opened with the old key gets `ErrDecrypt` for each. It fails on master
      for the four kinds. And by a row in `TestSecretsRotate` (`internal/cli/projects_test.go`) asserting the
      printed counts for the new columns.
- [x] 1.2 `internal/hub/store/schema_test.go`: `TestEveryByteaColumnIsInTheRotationInventory` walks
      `information_schema.columns` for `bytea` in schema `public` and fails, naming table and column, on one
      that is neither in 1.1's list nor in a named map of exceptions with its reason (after 2.1,
      `secrets_keys.wrapped`). Verified by the test passing, and shown failing once by hand with a scratch
      `ALTER TABLE hosts ADD COLUMN x BYTEA`, the output pasted in the pull request.
- [x] 1.3 `internal/cli/hub.go`: `useSecretsKey` counts every organization column of the inventory through one
      `AcrossStore` method in `internal/hub/store/rotate.go`, replacing the five separate counts in the
      message with the count per kind. Verified by a table test in `internal/cli` (`Run`, `storetest.Open(t)`):
      a database holding only a hook secret, only a managed database, only a storage target, only an engine
      target URL, each with no key, refuses to start and names its kind; one holding none starts. The first
      four rows fail on master.
- [x] 1.4 `internal/hub/store/rotate.go`: `rotateSealed`'s update matches the row only while it still holds the
      ciphertext that was read, and a miss is counted as skipped. Verified in `rotate_test.go`: a test hook
      between the read and the updates sets one variable through a second `Store`; after the run the variable
      holds the value that was set, the run counted it as skipped, and a second run moves it if it is still
      under the old key. It fails on master, where the run puts the older value back.

## 2. The key ring and the migration

- [x] 2.1 `internal/hub/store/migrations/039_secrets_keys.sql`: `secrets_keys` with the
      columns (`started_by` and `recorded_at` among them), checks and two unique partial indexes of the
      `security` delta, every statement guarded;
      `schema_test.go` gains `secrets_keys` in `aboveTenancy` with its reason. Verified on `storetest.Open(t)`:
      a second `active` row and a second `previous` row of one purpose are refused; a `retired` row with a
      non-NULL `wrapped` and a live row with a NULL one are refused by the check; applying the file's text
      twice changes nothing; the schema test passes; `make check`'s previous-release-on-new-schema gate.
- [x] 2.2 `internal/hub/store/keyring.go`: the ring (active data key, previous data key, recovery key), wrap
      and unwrap as the delta gives them (salt `machinator/key-wrap/v1`, info and additional data
      `<purpose> <generation>`), and `Store.loadKeys(ctx, fileKeys ...)` reading `secrets_keys`. Verified by
      table tests in `internal/hub/store/keyring_test.go`: a wrapped key round-trips; a `wrapped` value copied
      to another generation or purpose does not unwrap; a different file key does not unwrap; the same 32
      bytes as file key and data key give a wrapping key different from both derived organization keys; with
      a next file given, a key wrapped by this store unwraps under next and not under current.
- [x] 2.3 `internal/hub/store/secrets.go`, `twofactor.go`, `store.go`: `Store.secretsKey` becomes the ring, safe
      for concurrent use; `sealValue`, `openValue`, `sealUserSecret`, `openUserSecret` and `recoveryCodeHash`
      take it, so the call sites in `cloud.go`, `databases.go`, `deployments.go`, `engines.go`,
      `gitsources.go`, `registries.go`, `tunnels.go` and `variables.go` keep their text. Seal uses `active`;
      open tries `active`, then `previous`, then reloads at most once in five seconds and tries once more.
      `UseSecretsKey` builds a ring of one key and `HasSecretsKey` reports a ring with an active key. Verified
      by `internal/hub/store/keyring_test.go`: a value sealed under what is now `previous` opens; a value
      sealed under a key made active by a second `Store` on the same database opens after the reload; a value
      under neither is `ErrDecrypt`; two reads failing inside five seconds cause one reload, counted by a
      package-internal hook on the ring's loader, with the store's `Clock` injected. And by every existing
      test of the packages that call `UseSecretsKey` passing unchanged, under `-race`.

## 3. Reading the key from a file

- [x] 3.1 `internal/cli/variables.go`: `secretsKeyFlag` registers `--secrets-key` and `--secrets-key-file`
      (`MACHINATOR_SECRETS_KEY_FILE`) and returns one value both `withSecrets` and the hub resolve through a
      single function: read the file once, trim white space, decode, and fail with
      `secrets key file <path>: <reason>`. Its callers in `cloud.go`, `deploys.go`, `gitsources.go`,
      `registries.go`, `tunnels.go` and `variables.go` change only as far as the new return type needs.
      Verified by a table in `internal/cli` driven through `Run` with `t.TempDir` and `t.Setenv`: a good file
      with a trailing newline sets and lists a variable with `MACHINATOR_SECRETS_KEY` unset; a missing file, a
      file that is not base64 and a 16-byte key each fail with the path in the message and no byte of the
      content (the test greps stderr for the content); a mode-0644 file works and logs the warning; in direct
      mode with both the variable and the file, the variable's key is the one used.
- [x] 3.2 `internal/cli/hub.go`: the hub takes `--secrets-key-file`, `--secrets-key-next-file` and
      `--secrets-rotate-every`, prefixes file errors with `hub: refusing to start: `, logs the warning when
      `MACHINATOR_SECRETS_KEY` is set, and refuses the combinations of the delta (`--secrets-rotate-every` not a
      positive duration, without a key file, or with the variable still set; `--secrets-key-next-file` in
      direct mode). `internal/cli/cli.go`: the usage text names the new flags. Verified by a table in
      `internal/cli/hub_test.go` on `storetest.Open(t)`: each refusal's exact text, the warning captured from
      the `slog` handler, and a hub that starts with a file alone and seals a variable.

## 4. Moving to wrapped mode

- [x] 4.1 `internal/hub/store/keyring.go`: `Store.AdoptKeyFile(ctx, fileKey, envKey)` writes the first rows in
      one transaction under the rotation lock, only when the table is empty, by the four cases of the delta,
      opening one value of every inventory column that holds one before it trusts a key;
      `internal/cli/hub.go` calls it at start when a key file is given and loads the ring. Verified in
      `internal/hub/store/keyring_test.go` by a table
      of the four cases, the wrong environment key, and a database whose variables open and whose managed
      database passwords do not: the rows written, each refusal's text naming the table with `secrets_keys`
      left empty, and that no sealed row's bytes changed (compared before and after). Two goroutines calling
      it at once leave one data generation 1. A hub started through `Run` with the variable and a different
      file key reads every variable, checks a TOTP code and accepts a recovery code made before the move.
      The recovery row unwraps to the `store` spec's derivation of the environment key and not to that key.
      The lock is waited for: with the rotation lock held by the test for a moment, `AdoptKeyFile` returns
      only after it is released and has written the rows; with the context ended first it returns an error
      and the hub's message is `hub: refusing to start: the secrets rotation lock is held`. The wait is 30
      seconds, a parameter the test shortens, and `waiting for the secrets rotation lock` is logged at `info`
      when the lock is not free at once.
- [x] 4.2 Wrapped mode's refusals in `internal/cli/hub.go` and `withSecrets`: no key file, and a key file that
      unwraps no `active` row. Verified by rows in the tables of 3.1 and 3.2 with the exact text, and by
      `machinator source list` succeeding against a wrapped hub with no key at all.
- [x] 4.3 The previous release still reads a moved hub. Verified by a test in `internal/hub/store` that moves a
      store (environment key and a different file key), then opens a second `Store` on the same database the
      way the previous release does, `UseSecretsKey` with the environment key and no ring load, and reads
      every sealed kind and checks a recovery code. This is the property `design.md`'s rollback rests on.

## 5. The rotation procedure

- [x] 5.1 `internal/hub/store/rotate.go`: `Store.AdvanceRotation(ctx, startBy, record)` as `design.md` orders
      it, `startBy` being empty, `schedule` or `cli` and `record` the caller's function that writes one
      organization's event: the advisory lock on a connection of its own, the start transaction with
      `started_by`, the pass (1.1's walk with `previous` as old and `active` as new, deleting no recovery
      code), `resealed_at`, the record step (5.5), `last_error`, and `ErrRotationRunning` for a caller that
      does not get the lock. Verified in
      `internal/hub/store/rotate_test.go` on `storetest.Open(t)` with the store's `Clock` injected: a started
      rotation leaves every one of the ten columns opening under the new active key; recovery codes made
      before it still check; a second caller holding the lock makes the first return `ErrRotationRunning`
      with `secrets_keys` unchanged; `start` with a `previous` present starts nothing new.
- [x] 5.2 Resuming. Verified by a table in `rotate_test.go`, one row per line of `design.md`'s "A crash at each
      point" that concerns a rotation. The stop is produced without killing a process: by corrupting one row
      so the pass fails there (as `TestRotationCanBeRunAgainAfterAFailure` does), or by building the state the
      crash would leave directly (`previous` present, `resealed_at` NULL, some rows moved). Each row asserts
      that a second `Store` reads every value at that point, that the next `AdvanceRotation` finishes, that
      the counts are re-encrypted for what was left and skipped for what was done, and that `last_error` names
      the table and the organization and holds no value. One more row drives 1.4's hook through
      `AdvanceRotation` twice: set by a second `Store` whose ring was loaded after the start, the value is
      kept and opens under `active`; set by one whose ring was loaded before it, the value is kept, opens
      (under `previous`), and is under `active` only after the sweep, which the test reaches by advancing
      the injected clock 24 hours and calling `AdvanceRotation` again; before that no pass runs.
- [x] 5.3 Retirement. `AdvanceRotation` retires `previous` 24 hours after `resealed_at` and only after a sweep
      that moved nothing. Verified with the injected clock: at 23 hours nothing is retired; at 24 hours with a
      row sealed under `previous` meanwhile (by a second `Store` whose ring was loaded before the start), the
      row is re-encrypted, `resealed_at` moves and nothing is retired; 24 hours later the key is `retired`,
      its `wrapped` is NULL and every value opens under `active`; a store given the retired key's bytes opens
      nothing.
- [x] 5.4 The TOTP transaction keeps its `FOR NO KEY UPDATE` lock in the new path. Verified by the two existing
      tests `TestRotationDoesNotOverwriteAnEnrolmentMadeDuringTheRun` and
      `TestRotationLetsARecoveryCodeInsertThrough` given a second row each that drives `AdvanceRotation`.
- [x] 5.5 The record step: with `resealed_at` set and `recorded_at` NULL, `AdvanceRotation` calls `record` for
      every organization with the generation and the row's `started_by`, sets `recorded_at` only when every
      call returned nil, and retires nothing while it is NULL. Verified in `rotate_test.go`: started with
      `cli` and advanced by a second call passing `schedule`, every call to `record` carries `cli`; with
      `record` failing for the second of three organizations `recorded_at` stays NULL, every value opens, and
      `last_error` reads `recording the rotation in organization <id>`, and the next call records all three,
      sets it and clears `last_error`; with `resealed_at` 25 hours old and `recorded_at` NULL the
      call records and retires nothing, and a state built as a crash would leave it
      (`resealed_at` set, `recorded_at` NULL, no event) ends with one event per organization.

## 6. The hub runs it

- [x] 6.1 `internal/hub/secretsrotation.go`: `Service.AdvanceSecretsRotation(ctx, actor)` calls the store,
      decides `start` from `--secrets-rotate-every` and the active key's `created_at` with the service's clock,
      passes a `record` that writes the `action` event through `Service.Emit` with the actor it is handed,
      and logs start, counts, retirement and failure with the generation. `internal/hub/hub.go`: `Service.Run`
      gains an hourly ticker and a one-minute ring reload; the rotation runs once at start and on the tick, on
      its own goroutine, never two at once, as `startCloudPoll` does. `internal/cli/hub.go` passes the setting.
      Verified in `internal/hub/secretsrotation_test.go` on `storetest.Open(t)` with an injected clock: with
      `2160h` and a key 2161 hours old one call rotates, each of two organizations holds one `action` event
      with actor `schedule`, subject `secrets key` and the generation in its message; with the setting unset
      nothing starts but a rotation already begun is finished, and one the command began is recorded with
      actor `cli` though the hub finished it; a pass that fails logs at `error` and writes no event; an `Emit`
      that fails once leaves `recorded_at` NULL and the next tick writes the events; no captured log line or event
      holds the base64 of any key in the test. And by a test that a slow
      pass (the store blocked on a row lock held by the test) does not delay `checkOffline`'s tick.
- [x] 6.2 The whole path. Verified in `internal/e2e`: a hub started through `Run` with a key file and
      `--secrets-rotate-every` set, a database seeded so the rotation is due, a variable, a deploy hook and an
      enrolled second factor in place; the test waits on `secrets_keys` for the new generation and
      `resealed_at`, then reads the variable over the API, fires the hook with its secret and signs in with a
      recovery code. A second run of the same hub binary on the same database starts no second rotation.

## 7. The commands

- [x] 7.1 `internal/cli/variables.go`: `secrets rotate` without `--new-key` on a wrapped hub runs
      `AdvanceRotation` with `cli` and a `record` that writes through `OrgStore.AddEvent`, prints the
      counts for the ten columns and the closing line of the `variables` delta; each form refuses in the
      other mode with the delta's text; it refuses with `remove MACHINATOR_SECRETS_KEY from the environment
      before rotating` when the variable is set, and exits non-zero with `a rotation is already running` on
      `ErrRotationRunning`. `internal/cli/cli.go`: usage. Verified by rows in `TestSecretsRotate`
      (`internal/cli/projects_test.go`) driven through `Run`: the four mode-and-form pairs, the two refusals,
      the counts, the events, and stdout and stderr holding no key.
- [x] 7.2 `internal/cli/variables.go`: `secrets status`, with a store read in `internal/hub/store/keyring.go`
      that returns the rows without `wrapped`. Verified through `Run`: `mode: direct` on a fresh database with
      no key given; on a wrapped hub mid-rotation both data keys and the recovery key with their states and
      times, `started_by`, `recorded_at`, `last_error` when set, exit 0; after a `record` that failed, the
      active key's line with no `recorded_at` and the organization in `last_error`; and no base64 of any key or
      wrapped key in the output.

## 8. Replacing the key file

- [x] 8.1 `internal/hub/store/keyring.go`: `Store.RewrapKeys(ctx, current, next)` in one transaction under the
      rotation lock, waited for as in 4.1, locking the live rows; a store holding a next key wraps every key
      it makes under it; `internal/cli/hub.go` runs it at start when a next file is given
      and loads the ring with both. Verified in `keyring_test.go`: after it every live row unwraps under next
      and none under current alone is left; a second run changes nothing; with the transaction made to fail
      (a row lock held by the test and a short context) every row still unwraps under current; a hub then
      started with next as its only key file reads every sealed kind; a hub started with a third key refuses
      with `the key file does not open this hub's data keys`. A rotation started by a store holding both
      files makes an `active` data key that unwraps under next, and a hub then started with next alone opens
      every row, which fails if the new key is wrapped under current. With the rotation lock held by the test
      for a moment the re-wrap waits and then runs. Through `Run`: `var list` given the first file after the
      re-wrap is refused with that same text, and given the next file succeeds; before the re-wrap it is the
      other way round.

## 9. The unit and the example

- [x] 9.1 `deploy/hub.env.example` and `deploy/machinator-hub.service`: the example says the key belongs in a
      file and names the three settings; the unit's opening comment names the drop-in and adds no directive, so a
      hub with no key still starts from it. Verified by reading; the unit file holds no `LoadCredential=` line.

## 10. The README

- [x] 10.1 `README.md`: the secrets section and the settings table name the key file, the two modes, `secrets
      status`, the two forms of `secrets rotate` and that the hub is stopped for `--new-key`, the schedule,
      replacing the key file, and that meanwhile a command is given the first file until the hub has
      restarted with the next file and the next file from then until it is promoted, the way out of a wrong next
      key file (before the hub restarts with it, remove `secrets.key.next` and the next pair from the drop-in
      by hand and run `systemctl daemon-reload`; after that restart the only way forward is `promote`),
      keeping a copy of the key file's key off the host, and that a Compose install stays in direct mode until its
      operator mounts a key file
      (decision 8). The sentences on backing a self-hosted hub's key file up (that it is listed in
      `MACHINATOR_HUB_BACKUP_FILES`, and that a backup is run after the key file is replaced) are `hub-backup`
      7.1's, written there whichever line merges first; this task writes neither, calls the file "the key
      file" as that section does, and says nothing of anyone else's backup. Verified by `make quick`
      (columns) and by every command in the section being one a test of sections 3 to 8 runs.

## 12. Specs and the ritual

- [x] 12.1 At archive, edit by hand what a MODIFIED block would have to restate whole: the `configuration`
      table gains rows for `MACHINATOR_SECRETS_KEY_FILE` / `--secrets-key-file`,
      `MACHINATOR_SECRETS_KEY_NEXT_FILE` / `--secrets-key-next-file` and `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` /
      `--secrets-rotate-every`, its `MACHINATOR_SECRETS_KEY` row says "direct mode only; see the `security`
      spec", and its start-up scenario names both settings; the `organizations` requirement on recovery codes
      reads "the key the `store` spec derives for recovery codes" without naming the variable; the `store`
      spec's migration list gains the file; the `testing` spec's "The encryption key is rotated" scenario
      names both modes. The other specs that name the variable are edited the same way, each to "a secrets
      key (`security` spec)" in place of the variable alone: `git-sources` ("need `MACHINATOR_SECRETS_KEY`"),
      `deploys` ("A hub with hooks SHALL need"), `cloud-provisioning` (the token's derivation), `tunnels`
      (`add` needing `--secrets-key` or the variable), and the `cli` requirements on registries, tunnels and
      cloud credentials, which gain `--secrets-key-file`. Then read the merged `variables`, `store`, `cli`,
      and `security` specs
      once for detail a MODIFIED block lost. Verified by `openspec validate --all --strict --no-interactive`
      and by `grep -rn MACHINATOR_SECRETS_KEY openspec/specs` showing no line that contradicts the two modes.
      Done 2026-12-15: the `configuration` table gains the three settings and says `MACHINATOR_SECRETS_KEY` is direct
      mode only, its start-up scenario names both settings; `organizations`, `store`, `testing`, `git-sources`,
      `deploys`, `cloud-provisioning`, `tunnels` and the `cli` requirements were edited as listed; the merged
      `variables`, `store`, `cli` and `security` specs were read; `openspec validate` passes for every
      spec but `contabo-provider`'s change (see the commit message), and no `MACHINATOR_SECRETS_KEY` line contradicts
      the two modes.
- [x] 12.2 The plan's one review (`.claude/rules/gates.md`, step 6): its open findings become tasks here.
      Verified by the findings recorded on the pull request with their dispositions.
      No separate plan review ran; the milestone review covered the change.
- [x] 12.3 The ritual: `gofmt -l .` prints nothing, `go vet ./...`, `go test -race -count=1 ./...` through
      `make check` and never beside another run, `make install-check`,
      `openspec validate --all --strict --no-interactive`. No tool was added, so the tool count is not
      recounted. Verified by `mkdir -p logs && make check > logs/check.log 2>&1` and its exit code.
      Done by the full gate at the batch tip and the review rounds.
