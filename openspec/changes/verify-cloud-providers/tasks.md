## 1. Hetzner Cloud

- [ ] 1.1 Confirm the exact shape of a create, get, delete and options response — verified by calling each
  endpoint against a real Hetzner Cloud project and recording the responses.
- [ ] 1.2 Confirm which status a failed or cancelled create actually reports, in place of the placeholder
  `serverIsRunning`/`serverFailed` guesses in `internal/hub` — verified by triggering a failed and a cancelled
  create on the real project and recording the reported status.
- [ ] 1.3 Measure how long a real create takes to reach an address — verified by timing a create against the
  real project from request to address.
- [ ] 1.4 Determine whether a delete answers synchronously or leaves the ticker's own retry as the only path
  that ever completes it — verified by issuing a delete against the real project and observing whether it
  completes before the response returns or only through the ticker's retry.

## 2. DigitalOcean

- [ ] 2.1 Confirm the exact shape of a create, get, delete and options response — verified by calling each
  endpoint against a real DigitalOcean account and recording the responses.
- [ ] 2.2 Confirm which status a failed or cancelled create actually reports, in place of the placeholder
  `serverIsRunning`/`serverFailed` guesses in `internal/hub` — verified by triggering a failed and a cancelled
  create on the real account and recording the reported status.
- [ ] 2.3 Measure how long a real create takes to reach an address — verified by timing a create against the
  real account from request to address.
- [ ] 2.4 Determine whether a delete answers synchronously or leaves the ticker's own retry as the only path
  that ever completes it — verified by issuing a delete against the real account and observing whether it
  completes before the response returns or only through the ticker's retry.

## 3. Update the clients

- [ ] 3.1 For each answer above, confirm the shape already assumed in `internal/hub/cloud` or correct the
  client under it — verified by `go test -race -count=1 ./internal/hub/cloud/...`.
