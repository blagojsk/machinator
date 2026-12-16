## Line and order

Line `feat/hub-backup`, branched from `batch/platform` (cut from master at f98798d), with a draft pull request
into it. It adds no migration, no change to `go.mod`, no route, no tool and no command kind, waits on no other
line and may merge in any position. It is merged into the batch branch on its quick part (`make quick`) and
the tests of the packages it changed; the full gate runs once on `batch/platform`.

What it shares with the batch's other four lines:

| File or area | This line | The other line | How it is kept apart |
|---|---|---|---|
| `internal/hub/store/migrations/` | nothing | `security-hardening`, `more-databases`, `provisioned-servers-in-projects`, `preview-deployments` each plan one | this line takes no number; the batch's fixed order gives `036_more_databases.sql`, `037_` to `provisioned-servers-in-projects`, `038_previews.sql` and `039_` to `security-hardening` |
| `internal/backup` | `s3.go`: one new method, `List`, and its test | `more-databases`: `engines.go` builders and `validate` in `backup.go` | different files; `Client`'s existing methods are not edited |
| the secrets key | never read by the hub; on a self-hosted hub this line's root-run command uploads the file that holds it, when listed in `MACHINATOR_HUB_BACKUP_FILES` | `security-hardening` moves the key to `/etc/machinator/secrets.key`, `root:root` 0600 (`LoadCredential=`), and adds the table `secrets_keys`, whose wrapped data keys are in the dump; this change's decision 4 is the self-hosted counterpart of its decision 9 | no code is shared; task 7.1 writes the README sentences whatever the merge order: on a self-hosted hub a key file belongs in `MACHINATOR_HUB_BACKUP_FILES`, and a backup is run after it is replaced |
| `internal/cli/cli.go` (dispatch, usage text) | three cases beside `hub update`, three usage lines | `security-hardening` (flags, `secrets`), `provisioned-servers-in-projects` and `more-databases` (their commands) | single insertions in different places; the commands live in a new file, `internal/cli/hubbackup.go` |
| `deploy/install.sh` | `hub --with-backup` and six heredocs | none: `security-hardening` leaves the installer as it is (its decision 8) | |
| `Makefile` | two lines in `ops` (`test-units`, `test-units-broken`), seven in `install-check` (six diffs and `install_backup_test.sh`) | `security-hardening` names the `Makefile` | different targets or adjacent lines, merged in order |
| `README.md` | a new section, "Backing up the hub", and rows in the configuration table | every line | each adds its own section |
| `cli` and `configuration` specs at archive | one ADDED requirement each | every line that adds a command or a setting | deltas apply by requirement name |
| tool count, `api` and `mcp` tables, `internal/e2e` | untouched; this line adds no tool and asserts no count | `more-databases` (147), `provisioned-servers-in-projects` (148), `preview-deployments` (153), in that merge order | |

Rules the build must keep (CLAUDE.md and `.claude/rules/`): never pass a caller-supplied string to a shell,
arguments go to the runner as separate values and a name is rejected, never sanitised; never add an endpoint
or a tool that runs an arbitrary command on a host; no secret on a command line, in a log or in an error, name
the file and never its value; `os.Stdin`, `os.Stdout`, `os.Stderr` and `os.Exit` appear in `main.go` and
`internal/cli` only, everything else takes its streams, its configuration and its clock as parameters and
logs through `log/slog`; `Service` stays the only door to the store, and this line opens no store at all;
`context.Context` first on I/O, errors wrapped with `%w`; every exported identifier has a doc comment that
starts with its name; one name per concept (host, unit, container, organization; never server, node or
tenant); tests are table-driven with `t.Run`, fixtures under `testdata/`, temporary state from `t.TempDir` and
`t.Setenv`, never a path under `~` or `/var`, never a real database; a test container is removed with
`docker rm -fv`; new behaviour comes with a test that fails without it; lines are at most 120 characters and
comments sparing; never hand-edit `version` in `internal/cli`. Never two `go test` runs in one tree outside
`make check`. Never modify `go.mod` or add a migration: this line needs neither, and a task that seems to
need one stops and asks. Never commit, push, tag or mark a pull request ready unasked; no AI attribution
anywhere. Never connect to a host: every test runs on this machine. `design.md` holds the decisions these tasks lean on.

## 0. Before building

- [x] 0.1 The owner answers decision 1 of `proposal.md` (drop, shrink or full). Nothing below is built until
      then. With (a), sections 1 to 8 are replaced by one README paragraph and this change is closed; with
      (c), this plan is withdrawn and redesigned. Decisions 2 to 6 are answered with it or before the task
      that names each: 3 before 2.1, 4 before 2.2 (which builds
      `MACHINATOR_HUB_BACKUP_FILES`, as 3.3, 4.1, 4.2 and 6.2 then use it), 5 before section 6, 6 before
      7.1. Verified by each
      decision's line in `proposal.md` carrying the owner's words and date, and, where an answer differs from
      the recommendation, by `design.md`, the deltas and these tasks being revised before the task it gates.
- [x] 0.2 Settle which role the Compose install's database gives the hub, on this machine only: `make
      compose-local`, then read whether the `hub` container is running or exited with `refusing to start`,
      and `docker compose -f deploy/compose.yml exec -T db psql -U machinator -At -c "SELECT rolsuper FROM
      pg_roles WHERE rolname = 'machinator'"`; then `docker compose -f deploy/compose.yml down -v`. Verified
      by a sentence added here saying what was seen. If the hub does not start under Compose, that is
      reported to the orchestrator as a defect of its own and is not fixed on this line; the default of
      `--database-user` stays `machinator` either way. Read from the files alone (`design.md`), the
      expected answer is a superuser and a hub that refuses to start.
      Seen 2026-12-15 (project `deploy`, taken down with `down -v`): `db` healthy, `hub` restarting with `refusing to
      start: database role is outside row-level security: superuser (set MACHINATOR_HUB_ALLOW_BYPASSRLS=1 for
      development)`, and `rolsuper` is `t` for `machinator`. The hub does not start under Compose, as issue #201
      records; it is a defect of its own and is not fixed on this line. The default of `--database-user` stays
      `machinator`: the superuser is the role a dump needs. For 8.1 the units and the two files are placed by hand
      and only `db` is started.

## 1. The object store client

- [x] 1.1 `internal/backup/s3.go`: `Client.List(ctx, t, prefix) ([]Object, error)`, where `Object` is a key and a
      size; ListObjectsV2 (`list-type=2`, `prefix`, `continuation-token`), path-style and virtual-host, the query
      string built already canonical because `sign` uses `RawQuery` as it stands: names sorted, values escaped by a
      query escaper of its own that encodes every byte outside `A-Za-z0-9-._~`, `/` included as `%2F` (`escapePath`
      leaves `/` raw, which is right for a path and a 403 for a query); the answer decoded with `encoding/xml`; an
      empty prefix refused. Verified in `internal/backup/s3_test.go` against `httptest`: a table of one page, three
      pages joined by continuation tokens, and no object, which answers a non-nil empty slice; the prefix
      `machinator-hub/` reaching the server as `prefix=machinator-hub%2F`, and one holding a space and a `$` as
      `%20` and `%24`, and a second page whose `continuation-token` holds `/`, `+` and `=`; the fake store checks
      the signature the way a real one does, not over the raw query it received: it parses the parameters, rebuilds
      the canonical query itself (names sorted, each value escaped by the rule above) and refuses a request whose
      signature was computed over anything else, so a client that sends its parameters unsorted or escapes one
      differently fails the test on page two as it would in production; the `Authorization` header for a fixed clock
      and fixed credentials pinned as a literal; a 403 answered as an error carrying the server's text. The existing
      `TestSignMatchesTheKnownVector` and `TestSignMatchesThePutVector` pass unchanged.

## 2. The cipher and the configuration

- [x] 2.1 `internal/hubbackup/cipher.go`: `Encrypter` (an `io.WriteCloser` over a writer) and `Decrypter` (an
      `io.Reader` over a reader) in the format of the `hub-backup` delta, salt from an injected random
      source, standard library only. Verified by table tests: `testdata/openssl.enc`, written once by real
      `openssl enc -aes-256-cbc -pbkdf2 -iter 200000 -salt` with the passphrase in `testdata/passphrase`
      (a test value), decrypts to `testdata/plain`; a fixed salt gives a byte-for-byte equal file; lengths 0,
      1, 15, 16, 17 and 1 MiB round-trip; a wrong passphrase, a missing `Salted__`, a truncated last block
      and bad padding each return an error; a passphrase file with a trailing line break and one with two
      lines both use the first line.
- [x] 2.2 `internal/hubbackup/config.go`: `Config` with the sixteen settings, `Validate`, the passphrase read from
      the key file with the mode check, and `Argv` builders for the two sources. Verified by a table over every
      refusal of the `configuration` delta (unset required setting, unknown source, relative compose file, database
      and user against the pattern with `machinator; DROP DATABASE x`, `a-b`, a 64-byte name and `machinator_drill`,
      prefix empty, without its `/`, `/abs/` or `a/../b/`, keep `23h`, path-style `yes`, a relative file, two files
      with one base name, a base name with `..` and one ending in `.`, key file missing, empty, `0640` and `0604`),
      each error naming the variable or the path; by a test that no error text contains the access key, the secret
      key or the passphrase; and by `TestArgvPerSource`, which pins every command of `design.md` for both sources as
      a literal slice; and by a test that every key `Validate` lets through, built from the accepted prefixes and
      base names of the table, is accepted by `internal/backup`'s `objectURL` (reached through a `Put` against the
      fake store), so no refusal is left for after `pg_dump` has run.

## 3. Backup

- [x] 3.1 `internal/hubbackup/backup.go`: `Backup(ctx)` runs the dump through the `backup.Runner`, encrypts
      into the `.part` spool (exclusive create, `0600`, directory `0700`), sizes and hashes it, runs the
      check, uploads, and removes the spool on every path. Verified with a recording runner and an
      `httptest` object store: the key and the printed line for a fixed clock and version `v1.9.0`; a
      version `1.9.0+dirty` written as `1.9.0_dirty`; the PUT's body decrypting to what the runner wrote
      and its `x-amz-content-sha256` matching; a runner that fails after writing half leaves no PUT and an
      empty spool directory; a check that fails does the same; a 403 on the PUT fails the run with the
      store's text and without the secret key in either stream; a second run in the same second fails on
      the spool's name.
- [x] 3.2 Prune, in the same file: after the upload, `List` under the prefix, select by the key pattern and
      the stamp, delete. Verified by a table of listings against a fixed clock: 40 days and 2 days old with
      keep `744h`; `notes.txt` and a key of another prefix untouched; the object this run wrote never
      deleted even with a clock set a year ahead; a failed listing failing the run after the PUT happened;
      a 403 on a DELETE printing `hub backup: could not prune <key>` on standard error and exiting zero.
- [x] 3.3 The named files (decision 4): each read once, encrypted to the spool, decrypted and compared
      before the dump starts; PUT after the dump under `.file-<base name>.enc`; pruned by the same pattern.
      Verified by: `/x/.env` arriving as `...file-.env.enc` with the dump's stamp and decrypting to the
      file; a missing file and a file of 1 MiB and one byte each failing the run with the recording runner
      never called and the store seeing no request; a compare that fails (the decrypter handed a
      different passphrase through the test's seam) doing the same; a 403 on a file's PUT failing the run
      with the dump's PUT already made; an empty list sending one PUT.

## 4. Restore and the drill

- [x] 4.1 `internal/hubbackup/restore.go`: `Restore(ctx, key, file, out)`. Verified against the `httptest`
      store: `--key` writes that dump's plain bytes to `out` and nothing else; without a key the newest of
      three stamps is taken and named on the error stream; `--file .env` writes the file of the same stamp;
      a key outside the prefix sends no request; a key that names no object and an empty prefix each fail
      by name; a dump under a wrong passphrase fails with nothing written to `out`, because the first
      five decrypted bytes are not `PGDMP`; a dump cut short in the bucket fails with a non-zero exit;
      `--file` under a wrong passphrase writes nothing and fails (the fixture is chosen so the padding
      check refuses it).
- [x] 4.2 `internal/hubbackup/drill.go`: `Drill(ctx)`. Verified with the recording runner: the order of
      commands for each source; a newest dump 50 hours old against a fixed clock failing with its age and
      running nothing; a newest dump whose stamp has no object for a file named in the list failing by
      that object's name and running nothing; `dropdb` run last when `createdb`, `pg_restore` or the
      count fails, and when the context is cancelled; a count of `0` failing; a failing final `dropdb` failing a drill
      that otherwise passed; the printed line; no file created under the spool directory.
- [x] 4.3 `internal/hubbackup/docker_test.go`, through `collect.ExecRunner`, in the manner of
      `internal/backup/docker_test.go`: a `postgres:18` container named from random hex and removed with
      `docker rm -fv`, a database with one table under forced row-level security holding two organizations'
      rows and owned by a role that is neither superuser nor `BYPASSRLS`; the test's own source prefix is
      `docker exec -i <container>`, set through an unexported field, and the two shipped prefixes stay
      pinned by 2.2. Verified by: `Backup` as the container's superuser, then the uploaded bytes piped
      through `openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 -pass file:` inside the container into
      `pg_restore --list`, exit zero; `Restore` piped into `pg_restore` on an empty database, both
      organizations' rows counted; `Drill` printing its line and `pg_database` holding no
      `machinator_drill`; `Backup` as the bound owner role failing with nothing uploaded. It needs
      `docker`, as the existing test does, and runs in the heavy part of the gate.

## 5. The commands

- [x] 5.1 `internal/cli/hubbackup.go` and three cases in `internal/cli/cli.go` beside `hub update`:
      `runHubBackup`, `runHubRestore`, `runHubRestoreDrill`, each parsing its flags over the environment,
      building `backup.NewClient`, `collect.ExecRunner{}`, the clock and `version`, and calling
      `internal/hubbackup`; three lines in `printUsage`. No store is opened. Verified in
      `internal/cli/hubbackup_test.go` through `Run` with `t.Setenv` and an `httptest` store: a flag wins
      over its variable for one setting of each type; `hub backup` with the secret key unset exits
      non-zero with `hub backup: MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY is not set` and the fake
      store saw no request; `--s3-secret-access-key x` is an unknown flag; `hub restore` puts the dump on
      standard output and the key on standard error; `help` names the three commands; `hub` with every
      backup variable set and no database URL fails exactly as it does without them; and each command
      runs with `MACHINATOR_DATABASE_URL` unset.

## 6. Units and the installer (decision 5)

- [x] 6.1 `deploy/hub-backup/machinator-hub-backup.service` and `.timer`, `machinator-hub-restore-drill.service` and
      `.timer`, `hub-backup.env.example` (every setting, the two credentials and the bucket as empty placeholders,
      each with a one-line comment), as the `hub-backup` delta's last requirement says.
      `deploy/hub-backup/test-units` and `deploy/hub-backup/test-units-broken`, both added to `make ops` and covered by
      the `shellcheck` of `ops`. Verified by `make ops` passing, which runs `test-units-broken`: it makes a
      copy of the directory with `TimeoutStartSec=` moved to `[Unit]`, one with `OnFailure=` moved to `[Service]`,
      one with a timer deleted, one whose `ExecStart=` names another path, and one each with a timer's
      `OnCalendar=`, `Persistent=` and `RandomizedDelaySec=` moved to `[Unit]`, and one with `Persistent=false` in
      its place, and fails unless `test-units` rejects every one. `test-units` checks each timer's three keys under
      `[Timer]` against the values of the `hub-backup` delta.
- [x] 6.2 `deploy/install.sh`: `hub --with-backup`, a function `install_hub_backup` that writes the five units and
      the environment file's template from six heredocs (the sixth is `deploy/hub-backup/hub-backup.env.example`), the
      environment file with `SOURCE=compose`, `COMPOSE_FILE=<dir>/compose.yml` and `FILES=<dir>/.env` put in place
      of the template's own three lines, never appended, so an operator who edits a line edits the only one;
      with `--with-backup`, before anything is installed, passes `--dir` through the installer's existing
      `require_abs_dir` and then refuses a comma with `--dir must not hold a comma`; the key file from
      `gen_hex32`, keeps both files
      when they exist, runs `systemctl daemon-reload`, enables nothing and prints the next steps; the usage text
      names the flag. `make install-check` diffs each of the six heredocs against its file, the alert unit against
      `deploy/hub-backup/machinator-alert@.service` and the template against `hub-backup.env.example`. Verified by `make
      install-check`; by `deploy/install_backup_test.sh`, run from `install-check` in the manner of
      `install_binary_test.sh` with `systemctl` stubbed and the target directories under a temporary root: first run
      writes seven files with the modes named, the output names the key file and does not contain its content, no
      `enable` reached the stub; second run leaves the key file's and the environment file's checksums unchanged; a
      run with `--dir /srv/m` leaving exactly the lines `MACHINATOR_HUB_BACKUP_SOURCE=compose`,
      `MACHINATOR_HUB_BACKUP_COMPOSE_FILE=/srv/m/compose.yml` and `MACHINATOR_HUB_BACKUP_FILES=/srv/m/.env` in
      the environment file; each of
      the sixteen variable names starting exactly one line of the written file (`grep -c '^NAME='` is 1 for
      each); a table of refused directories, each exiting non-zero with its message and no file written: `m`
      (`--dir must be an absolute path`), `/srv/a,b` (`--dir must not hold a comma`), `/srv/a&b` and
      `/srv/a|b` (`--dir must not hold | or &`), `/srv/a\b`, `/srv/a b` and the relative `a b` (`--dir must not hold
      whitespace, a quote, a backslash or $`, the last showing the order of the checks); a run
      without `--with-backup` writes none of them. `deploy/install_test.sh` has no hub case and gains none here; the
      installer on a real machine is task 8.1.

## 7. Documentation

- [x] 7.1 `README.md`: a section "Backing up the hub" after "Updating": what is backed up and what is not
      (the passphrase, which the operator copies off the host); enabling the timers; adding
      `machinator-hub-backup.timer=26h` to the agent's `--timers` so a missed run alerts, and, only where
      the agent's `--units` is already set, adding `machinator-hub-*` to it so a failed run does: an
      empty `--units` reports every unit already, and setting it to this one glob would drop all the
      others (decision 6); what the version in a key means under Compose, and
      that a backup is run after the secrets key or its file is replaced; a credential that
      cannot delete, and that a bucket with object lock is not supported yet; the restore for `compose`
      and for `local` as commands, the secrets file on a new host, the owning role in `local`, the
      older-release rule and the `openssl` command. The
      configuration table gains the sixteen rows. Whatever the merge order, one sentence says that a self-hosted hub
      whose secrets key is in a file of its own (the key file of
      `security-hardening`) lists that file in `MACHINATOR_HUB_BACKUP_FILES`; it names no flag that is
      not yet on the branch. Verified by `grep -c 'MACHINATOR_HUB_BACKUP_FILES' README.md` answering at
      least two, by `grep -c` for each of the sixteen variable names and the three commands, none at zero, and by
      running the README's `compose` restore commands once against the container of 4.3's shape by hand,
      saying what was seen.
      Seen 2026-12-15: a scratch compose file with the `db` service alone (project `hb`, a stand-in for
      `/opt/machinator/compose.yml`), a loopback stub object store, the built binary: `hub backup` uploaded the dump
      and `.env`, `hub restore | exec -T db pg_restore -U machinator --no-owner --no-privileges -d restored`
      restored both rows of the test table, `hub restore --file .env` printed the file, `hub restore-drill` reported
      its line and left no `machinator_drill`. The `dropdb` and `createdb` lines were not repeated by hand; the
      database they act on was a new one, and `Drill` runs the same two programs under a test.

## 8. Whole-path check on this machine

- [ ] 8.1 On a Linux machine of the developer's own (the OrbStack machine `ubuntu`, where
      `deploy/install_test.sh` already runs), never a production host: `deploy/install.sh hub --with-backup`
      from the branch's build (if 0.2 found that the hub does not start under Compose, the units and the
      two files are placed by hand from `deploy/hub-backup/` and only the `db` service is started: a
      backup needs PostgreSQL, not the hub), an S3-compatible container on loopback as the bucket, the environment file
      filled in, then `systemctl start machinator-hub-backup.service`,
      `systemctl start machinator-hub-restore-drill.service`, and the README's `compose` restore into a
      new empty database, with a count of `organizations` in both. Verified by the two units' journal
      lines (`hub backup: ... uploaded`, `hub restore-drill: ... restored with <n> tables`), the two
      counts, and a deliberately wrong bucket name leaving `journalctl -t machinator-alert -p crit` with
      an entry, all pasted into the pull request. This is the rehearsal a new backup needs. If the machine does not
      exist the task is reported by name as not run, and 4.3 is then the only evidence of the whole path.
      Not run on this line (2026-12-15): it installs units on a machine, and this build installed nothing anywhere
      and connected to no host. 4.3, the by-hand restore of 7.1 and `deploy/install_backup_test.sh` are the evidence
      of the path; the installer on a real machine stays to do.
      There is no browser drive: no screen changes.
      Deferred to #209.

## 9. Archive

- [x] 9.1 Archive in the commit that ships the change. After it, read the merged `cli`, `configuration` and
      `hub-backup` specs once. Verified by `openspec validate --all --strict --no-interactive` and by
      `grep -c 'MACHINATOR_HUB_BACKUP_' openspec/specs/configuration/spec.md` answering at least sixteen.
      Done 2026-12-15: archived with `openspec archive hub-backup --yes`; `openspec validate --all --strict
      --no-interactive` passes for every spec, and `grep -c 'MACHINATOR_HUB_BACKUP_'
      openspec/specs/configuration/spec.md` answers 19.

## 10. Ritual

- [x] 10.1 On the line: `make quick` and `go test -race -count=1 ./internal/hubbackup/ ./internal/backup/
      ./internal/cli/`, one run at a time. On `batch/platform` after the last line merges: `gofmt -l .`,
      `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`, `openspec validate --all
      --strict --no-interactive`, through `mkdir -p logs && make check > logs/check.log 2>&1`, its exit
      code read. No tool was added: the count asserted in `TestListTools`, `http_test.go`, `internal/e2e`,
      `README.md` and the `mcp` spec's heading is whatever the other lines made it, and `git diff
      batch/platform...feat/hub-backup -- internal/hub go.mod go.sum` prints nothing.
      Done by the full gate recorded on #200 at the batch tip, and the Fable review rounds recorded there.
