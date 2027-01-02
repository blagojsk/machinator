## 1. Before anything goes

- [x] 1.1 Tests on rows seeded with SQL: a restricted token and a narrowed member read and follow the logs of their own
      project's containers, and not of another's. Verified by seeing the first fail with `containerProjects` emptied and
      the second with it naming the wrong project.
- [x] 1.2 A test on seeded rows: an old deploy and an old managed database are not listed as discovered, and their
      stacks name them. Verified by seeing it fail with the exclusion emptied.
- [x] 1.3 The routes, tools, commands and pages that stay are pinned by name. Verified by removing one.
- [x] 1.4 A coverage profile of every package at the branch's start is kept, for 6.3. Verified by its totals per file.

## 2. The agent

- [x] 2.1 Every kind of 1.0.0 and an unknown one get `refused: this agent is monitor-only` on both paths, with the
      executors gone from `internal/agent`. Verified by a walk in `internal/agent`.
- [x] 2.2 `internal/deploy`, `internal/proxy` and `internal/tunnel` are gone, and the acting half of `internal/collect`.
      `internal/backup` keeps what `internal/hubbackup` uses. Verified by staticcheck on both systems and the tests of
      `internal/collect` and `internal/hubbackup`.
- [x] 2.3 Every old flag and variable is accepted and named once. Verified in `internal/cli`.
- [x] 2.4 SSH mode collects and reads logs as before. Verified in `internal/hub/sshmode`.

## 3. The doors of the hub

- [x] 3.1 The API's removed routes answer 404, and the OpenAPI document lists none. Verified with `httptest` over the
      list of 1.0.0's routes.
- [x] 3.2 The removed tools are not listed, and the recount is the same everywhere it is stated. Verified through the
      SDK's in-memory transport and by the parity test.
- [x] 3.3 The removed commands are unknown and exit 2. Verified through `Run`.
- [x] 3.4 The dashboard has none of the removed pages, forms or links. Verified by web tests, and in a browser as an
      owner and as a narrowed viewer.

## 4. The hub under them

- [x] 4.1 The acting `Service` methods, `internal/hub/cloud` and `internal/hub/tunnel` are gone. Verified by 1.1, 1.2
      and staticcheck.
- [x] 4.2 The pass at start fails what was under way, a waiting run included, once. Verified with seeded rows and two
      starts.
- [x] 4.3 A project, an environment and an application with rows of every removed feature under them can be removed.
      So can a preview's base, the
      application that holds a preview, and its environment. Verified with seeded rows in every table that points at
      one.
- [x] 4.4 The store keeps `sealedColumns` whole, and rotation re-encrypts seeded rows of each. Verified in
      `internal/hub/store`.
- [x] 4.5 A stored rule on an engine metric fires nothing and stops nothing. Verified by an evaluation beside a
      rule that fires.
- [x] 4.6 Retention deletes engine samples as before. Verified with seeded rows.
- [x] 4.7 `internal/model` holds nothing unused, and decodes a report and a command of 1.0.0. Verified with both
      encoded by 1.0.0's own types, and by 6.1.

## 5. The record

- [x] 5.1 The delta of every other modified capability, written with the code it describes. Verified by
      `openspec validate --all --strict --no-interactive` and by reading each merged spec once.
- [x] 5.2 README, `SECURITY.md`, the examples in `deploy/`, the context in `openspec/config.yaml`, and the upgrade
      notes, which ask for credentials to be removed first. Verified by `make check`.
- [x] 5.3 The dependency table says that `golang.org/x/oauth2` is imported by tests alone (#33, F56). Verified by
      `go mod tidy -diff` and by reading it.
- [x] 5.4 The changes in progress that touched a removed requirement are corrected: `change-password`,
      `dashboard-redesign`, `macos-agent`, `sha256sums-asset`. Those that plan acts are deleted, as the proposal names
      them. Verified by `openspec validate --all --strict`.
- [x] 5.5 The emptied specs are deleted when this change is archived. Verified by `openspec list --specs`.

- [x] 5.6 The lines of `CLAUDE.md` that this change makes untrue are put to the owner. Verified by their answer.

## 6. The whole

- [x] 6.0 `internal/e2e` drives what stays, and a removed route, tool and page. Verified by running it.

- [x] 6.1 An agent of 1.0.0 with this hub, this agent with a hub of 1.0.0, and the hub put back to 1.0.0 on the same
      database. Verified by hand, with 1.0.0 built from its tag: both agents reported and answered a
      log read on both hubs, with an earlier release's rows in the database, there and back.
- [x] 6.2 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`, `openspec validate --all
      --strict --no-interactive`: `make check`.
      Verified by the whole gate recorded on pull request 34, without which it does not merge.
- [x] 6.3 Coverage of every file that stays is not lower than in 1.4, or the reason is written here. In all it rose from
      75.2 to 82.2 %. Where a file's share fell, covered lines went and no more are uncovered than before, but for one
      or two lines in `backup/s3.go`, `hub/health.go`, `hub/api/openapi.go` and `hub/sshmode/poll.go`.
