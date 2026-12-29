## 1. Stopping

- [ ] 1.1 A parked poll and an idle feed end when the hub stops, and a queued command is still handed out. Verified by
      `TestWaitCommandsWhenTheHubStops` and `TestStreamEndsWhenTheHubStops`.
- [ ] 1.2 The hub stops within a second with a poll parked and returns no error; a request that outlives the grace
      still returns one. Verified by `TestHubStopsWithAParkedPoll` and `TestStopServerGrace`.
- [ ] 1.3 The agent polls again after an empty answer from a stopping hub. Verified by `TestPollSurvivesAStoppingHub`.

## 2. One-off containers

- [ ] 2.1 The agent sends the restart policy of a running container, `no` for an empty name. Verified by
      `TestDockerStats` and `TestCollect`.
- [ ] 2.2 A one-off that is gone writes `container_removed` and opens nothing; any other or unknown policy alerts.
      Verified by `TestOneOffContainerGone` and `TestOneOffStackGone`.
- [ ] 2.3 A one-off that exits and stays alerts, and resolves when it is removed. Verified by
      `TestOneOffContainerThatExitsAndStays`.
- [ ] 2.4 A container recreated under its name resolves its `container_exited`. Verified by
      `TestRecreatedContainerResolves`.

## 3. Listing and closing

- [ ] 3.1 The store lists open alerts with their ids, closes one, and reopens it only while its key is free. Verified by
      `TestCloseAlertRow`.
- [ ] 3.2 Closing is refused while the cause stands, for each kind, and allowed once it is gone. Verified by
      `TestCloseAlert` and `TestAlertCauseStands`.
- [ ] 3.3 A cause that arrives while the alert is being closed keeps it open. Verified by `TestCloseAlertRace`.
- [ ] 3.4 A cause that returns after a close opens a new alert, for each kind kept in memory. Verified by
      `TestClosedAlertOpensAgain`.
- [ ] 3.5 A close notifies once, and a held one not at all. Verified by `TestCloseNotifies`.

## 4. Doors

- [ ] 4.1 Both routes, with their scope, 404, 409 and 403. Verified by `TestAlertRoutes`.
- [ ] 4.2 Both tools. Verified by `TestAlertTools`.
- [ ] 4.3 The alerts page and its button. Verified by `TestAlertsPage`.

## 5. Ritual

- [ ] 5.1 The tool count is 155 in the README, `internal/hub/mcp` and `internal/e2e`. Verified by both recounts.
- [ ] 5.2 `make check` passes, and a real hub with a real agent is stopped by SIGTERM, with and without a dashboard tab
      open, and closes an alert in a browser. Verified by the gate's record and the exit codes.
