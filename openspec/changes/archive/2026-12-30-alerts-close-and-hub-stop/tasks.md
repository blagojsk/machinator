## 1. Stopping

- [x] 1.1 A parked poll, every feed and live stream, and an MCP client's standing request end when the hub stops, and a
      queued command is still handed out (F1, F2, F51, F52). Verified by `TestWaitCommandsWhenTheHubStops`,
      `TestStreamsEndWhenTheHubStops`, `TestStreamEndsWhenTheHubStops` and `TestStandingRequestEndsWhenTheHubStops`.
- [x] 1.2 The hub stops within a second with a poll parked and returns no error; a request that outlives the grace
      still returns one. Verified by `TestHubStopsWithAParkedPoll` and `TestStopServerGrace`.
- [x] 1.3 An agent whose poll is answered early by a stopping hub polls again. Verified by
      `TestPollSurvivesAStoppingHub`.

## 2. One-off containers

- [x] 2.1 The agent sends the restart policy of a running container, `no` for an empty name. Verified by
      `TestDockerStatsRestartPolicy`.
- [x] 2.2 A one-off that is gone writes `container_removed` and opens nothing; any other or unknown policy alerts, and
      so does a compose project machinator runs itself (F53, F54). Verified by `TestOneOffContainerGone` and
      `TestOneOffStackGone`.
- [x] 2.3 A one-off that exits and stays alerts, and resolves when it is removed. Verified by
      `TestOneOffContainerThatExitsAndStays`.
- [x] 2.4 A container recreated under its name resolves its `container_exited`. Verified by
      `TestRecreatedContainerResolves`.

## 3. Listing and closing

- [x] 3.1 The store lists open alerts with their ids, closes one, and reopens it only while its key is free. Verified
      by `TestCloseAlertRow`.
- [x] 3.2 Closing is refused while the cause stands or cannot be told, for every kind that opens an alert, and allowed
      once it is gone (F3, F55). Verified by `TestAlertCause`, `TestAlertOfAnUnknownKindIsNotClosed` and
      `TestCloseAlert`.
- [x] 3.3 A cause that arrives while the alert is being closed keeps it open, silently, and still resolves it later
      (F4). Verified by `TestCloseAlertRace`.
- [x] 3.4 A cause that returns after a close opens a new alert (F3). Verified by `TestClosedAlertOpensAgain` and
      `TestAFailingCheckWithoutAnAlertIsDownAgain`.
- [x] 3.5 A close notifies once, and a held one not at all. Verified by `TestCloseAlert` and
      `TestClosingAHeldAlertIsSilent`.

## 4. Doors

- [x] 4.1 Both routes, with their scope, 404, 409 and 403. Verified by `TestAlertRoutes`.
- [x] 4.2 Both tools. Verified by `TestAlertTools`.
- [x] 4.3 The alerts page and its button. Verified by `TestAlertsPage`.

## 5. Ritual

- [x] 5.1 The tool count is 155 in the README, `internal/hub/mcp` and `internal/e2e`. Verified by both recounts.
- [x] 5.2 End to end: a one-off that goes opens nothing, a gone container's alert is closed over the API and heard, and
      a standing one is refused, and the same on the alerts page (F5, F56, F112). Verified by `internal/e2e`.
- [x] 5.3 `make check` passes, and a real hub with a real agent is stopped by SIGTERM, with and without a dashboard tab
      open, and closes an alert in a browser. Verified by the gate's record and the exit codes.
