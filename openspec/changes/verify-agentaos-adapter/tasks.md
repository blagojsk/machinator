## 1. Webhook signature and delivery

- [ ] 1.1 Confirm whether a redelivered webhook re-sends the timestamp it was first signed with, since the
  synthesised event id's stability rests on it — verified by replaying a redelivered webhook from the real
  AgentaOS test organization and comparing the signed timestamps.
- [ ] 1.2 Confirm the signature header name is really `x-agentaos-signature` — verified by inspecting the
  headers of a real webhook request sent by the test organization.
- [ ] 1.3 Determine which of the five `subscription.*` webhooks the README omits are actually sent — verified
  by triggering each subscription lifecycle event on the test organization and recording which webhooks arrive.

## 2. API shapes and defaults

- [ ] 2.1 Determine a list endpoint's own default page size — verified by calling a list endpoint on the test
  organization with no page-size parameter and reading the returned count.
- [ ] 2.2 Determine whether metadata sent on a session comes back on its `checkout.session.completed` event,
  since that is how a merchant reference travels — verified by creating a checkout session with metadata on
  the test organization and inspecting the completed event's payload.
- [ ] 2.3 Determine whether `GET /api/v1/gateway/subscriptions/{id}` exists, since it would replace the paging
  `Reconcile` does — verified by calling it against the test organization and recording the response.
- [ ] 2.4 Determine which statuses mean dunning has stopped — verified by driving a failing-payment
  subscription on the test organization through its dunning states and recording the status values.
- [ ] 2.5 Determine the minor-unit exponent for any currency but EUR and USD — verified by creating charges in
  other currencies on the test organization and comparing the minor-unit amounts returned.
- [ ] 2.6 Determine whether `x402Url` is returned at all — verified by inspecting a real response from the
  test organization for the `x402Url` field.

## 3. Update the adapter

- [ ] 3.1 For each answer above, remove the `Provisional:` paragraph it settles or correct the code under it,
  and update the inventory test's count to match — verified by `go test -race -count=1 ./internal/payments/...`.
