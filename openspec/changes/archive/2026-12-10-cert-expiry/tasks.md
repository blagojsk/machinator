## 1. Agent

- [x] 1.1 `model.Certificate` (`name`, `not_after`, `error`) and `model.Report.Certificates` (`certificates`, `[]`
      when none). Verified by a JSON round-trip test in `internal/model`.
- [x] 1.2 `collect.Certificates` with a root pool and a dial function (nil: system roots, `net.Dialer`): parse
      `--certs` (duplicates refused), dial with SNI, verify in `VerifyConnection`, read `NotAfter`, look up in its
      own goroutine with a 1h / 5m cache and two-failure rule, 10s timeout. Verified by `httptest.NewUnstartedServer`
      TLS servers with generated certificates and a generated root: valid, expiring, expired, wrong name, untrusted,
      refused once then fine, refused twice, and the intervals on an injected clock; a report with a hanging origin
      returns at once.
- [x] 1.3 `--certs` / `MACHINATOR_AGENT_CERTS` in `internal/cli/agent.go`; a bad entry is a usage error naming it.
      Verified by `Run` table rows, and by a report from an agent with no `--certs` carrying `[]`, which shows the
      collector is wired.
- [x] 1.4 `Watch` re-looks a due entry up and returns when its context is cancelled; an IP literal is refused as a
      name. Verified by `TestCertificatesWatch` (the tick is a field) and `TestParseCerts` rows.
- [x] 1.5 `install.sh agent --certs LIST`, refused characters as for `--units`, written to `agent.env` as
      `MACHINATOR_AGENT_CERTS`, so a re-run keeps the list. Covered by a row in `deploy/install_test.sh` (written;
      running it needs an OrbStack machine) and `make install-check`.

## 2. Hub

- [x] 2.1 Event kinds `cert_expiring`, `cert_renewed`, `cert_invalid`, `cert_valid`; the two pairs in
      `internal/hub/alert/alert.go`. Verified by `TestKindPairs`.
- [x] 2.2 Ingest's certificate diff with in-memory state seeded from open alerts; `--cert-warn` /
      `MACHINATOR_HUB_CERT_WARN`. Verified by table tests on `storetest.Open` covering every row of the
      transition table, the threshold edge, a `not_after` in the past with no `error`, a name dropped from the list, a
      report without `certificates`, a non-default warning window (`TestIngestCertificates` rows, and
      `TestHubCertWarn`, which carries `--cert-warn` and the variable through the CLI to the alert), the message texts
      (`TestCertificateMessages`), a failed event write (`TestCertificatesStoreFailureDoesNotAdvanceState`: state not
      advanced), a failed alert handler (`TestCertificatesRaisedAgainAfterAFailedHandler`) and a hub restart with an
      open `cert_invalid` or `cert_expiring` alert.

## 3. Ritual

- [x] 3.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through `make check`.
