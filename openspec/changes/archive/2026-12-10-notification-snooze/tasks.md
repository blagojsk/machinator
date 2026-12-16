## 1. Store

- [x] 1.1 Migration `029_snoozes.sql`: `snoozes` (id, org_id, level, host_id, subject, mode, until, reason,
      min_severity, created_by, created_at) with row-level security, and `alerts.severity`, `alerts.message`,
      `alerts.held_by`; `OpenAlert` stores severity, message and `held_by`. Verified by store tests on
      `storetest.Open`, including another organization's snooze answering not found.
- [x] 1.2 `AddSnooze`, `RemoveSnooze`, `ListSnoozes`, `ActiveSnoozes(ctx, now)` and `HeldAlerts(ctx)` on
      `Store.Org(id)`, and the one cross-organization method
      `HeldAlertsAcrossOrganizations(ctx)`. Verified by table tests, including a sweep over two
      organizations.

- [x] 1.3 Retention deletes snoozes that ended more than seven days ago (`PruneAcrossOrganizations`); the model
      refuses `info` as a `min_severity` floor. Verified by a store test with an old, a recent and a running snooze,
      and by the model's validation table.

## 2. Hub

- [x] 2.1 The notifier resolves precedence on an opening and holds or notifies, setting `held_by`; a resolution is
      silent if and only if `held_by` is set; `runbook_pending` and `subscription_lapsed` are exempt. Verified by
      table tests: each level alone, subject `unsnooze` under a host snooze, two snoozes at one level, the severity
      floor, an expired snooze, a check under an org snooze, a notified alert resolving during a snooze, an exempt
      kind under an org snooze.
- [x] 2.2 Deciding held alerts again on add, on removal and on expiry (the ticker), the release payload built from the
      alert with `released` `true`. Verified on an injected clock, including a release after the events are pruned
      and an `unsnooze` added for a held alert.
- [x] 2.2a The one-minute sweep decides every open held alert again, so a local `unsnooze` takes effect within a
      minute; a snooze that is stored or removed is answered even if reading the alerts it holds fails afterwards.
      Verified by a sweep test with a running holder and by a test with the `held_by` column made unreadable.
- [x] 2.3 `Service` methods with the `act` check and the `action` event. Verified through the API tests.

## 3. Surfaces

- [x] 3.1 API routes in the route table, `held` on every `Snooze`. Verified with `httptest`, including 403 without
      `act`, 404 across organizations and `held` `[]` when none.
- [x] 3.2 MCP tools; the tool count recounted from 69 to 72. Verified with the SDK's in-memory transport.
- [x] 3.3 CLI `snooze list|add|remove`, local and `remote`. Verified with `Run`.
- [x] 3.4 Dashboard: active snoozes and the alerts each holds on the event log page (`/events`), read-only. Driven in
      a browser on a scratch database.

## 4. Ritual

- [x] 4.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through `make check`; the tool-count recount.
