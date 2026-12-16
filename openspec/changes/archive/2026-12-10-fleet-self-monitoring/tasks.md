## 1. Agent collection

- [x] 1.1 `MACHINATOR_AGENT_UNITS` / `--units` filters the reported service units by `path.Match` glob; the log kinds
      refuse a unit outside it. Verified by table tests in `internal/collect` and `internal/agent`, and by
      `internal/cli` tests for a bad glob.
- [x] 1.2 `NRestarts` and `RestartCount` become `restarts_since`, with a baseline that moves only on an accepted
      report, resets on a decrease and starts at first sight. Verified by `internal/agent` tests driving the
      reporter against an `httptest` hub that fails one post.
- [x] 1.3 `MACHINATOR_AGENT_TIMERS` / `--timers` reports each timer as a unit row by the table in the `agent` delta
      spec, plus its service, and reports no timer row when `show` fails. Verified by `internal/collect` table tests
      over recorded `systemctl show --timestamp=unix` output, one per row of the table, with an injected clock.
- [x] 1.4 `MACHINATOR_AGENT_MONITOR_ONLY` / `--monitor-only` refuses every kind but the four log kinds on the
      queued path and the streaming path. Verified by an `internal/agent` test that walks every `model.CommandKind`
      constant through both paths and asserts one result each.

## 2. Hub

- [x] 2.1 `unit_restarted` / `unit_steady` and `container_restarted` / `container_steady`: the four event kinds,
      two `eventPairs` entries, ingest raising them, `MACHINATOR_HUB_RESTART_QUIET` / `--restart-quiet`, and the
      seed from open alerts on a host's first report. Verified by `internal/hub` tests on `storetest.Open` covering
      a crash loop, a settle, and a hub restarted mid-window (a fresh `Service` on the same store).
- [x] 2.2 An `smtp://` URL with a user requires STARTTLS and AUTH. Verified by `internal/hub/alert` tests against a
      fake SMTP server on a loopback listener that offers neither, STARTTLS without AUTH, and both.

## 3. Install and the owner's script

- [x] 3.1 `install.sh agent` gains `--bin-dir`, `--config-dir`, `--units`, `--timers`, `--monitor-only` and
      `--token -`. Verified by `shellcheck` in `make ops` and new cases in `deploy/install_test.sh`, run by hand on
      an OrbStack machine (5.2).
## 4. Record

- [x] 4.1 `configuration` spec's tables and `deploy/agent.env.example` carry the new variables. Verified by
      `openspec validate --all --strict --no-interactive`.

## 5. Ritual and real systemd

- [x] 5.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through `make check`.
- [x] 5.2 On a fresh OrbStack machine made for this branch, not a shared one: `NRestarts` rises on a crash under
      `Restart=` and not on `systemctl restart`; a timer's `show --timestamp=unix` output matches the recorded
      fixtures; `deploy/install_test.sh` passes with the new cases. The machine is deleted afterwards.
      Done 2026-12-10 on
      systemd 259: a crash under `Restart=` raised `NRestarts` to 2, `systemctl restart` reset it to 0 (a decrease,
      so a new baseline and no event); the captured timer output is `TestSystemdTimerStatesRealOutput`'s fixture;
      `install_test.sh fsm-verify` passed 20 of 20; `fsm-verify` deleted.
