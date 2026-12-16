## Status

Backlog since 2026-09-13, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on an AgentaOS account with a test key and a webhook endpoint the account can reach, the owner's to provide.

## Why

**What.** Exchange real requests with a real AgentaOS organization on a `sk_test_` key and settle the fourteen
things `internal/payments/agentaos` had to read from a client rather than from a specification: whether a
redelivered webhook re-sends the timestamp it was first signed with, which is what the synthesised event id's
stability rests on; that the signature header really is `x-agentaos-signature`, a name that appears in an
example app and a README and nowhere in the SDK; what a list endpoint's own default page size is, which three
of AgentaOS's own sources disagree about; whether metadata sent on a session comes back on its
`checkout.session.completed`, which is how a merchant reference travels; whether `GET
/api/v1/gateway/subscriptions/{id}` exists, which would replace the paging `Reconcile` does; which statuses
mean dunning has stopped; the minor-unit exponent for any currency but EUR and USD; whether `x402Url` is
returned at all; whether the five `subscription.*` webhooks the README omits are actually sent; and whether a
subscription can carry a quantity-based or usage-based item at all, how such an item is updated and how it is
invoiced, which is what `pay-per-host` waits on. Each answer either removes a `Provisional:` paragraph or
corrects the code under it, and the inventory test's count moves with it.

**Why it waits.** There is nothing to verify against. AgentaOS publishes no API reference, no sandbox host and
no Go SDK, and a payments API has no consequence-free test path — the adapter is written from the Java one,
which is written from AgentaOS's open-source TypeScript SDK, and reading a client tells you what that client
sends rather than what the server accepts. Nothing downstream can trust the adapter until a live account has
answered. **The hosted mode now depends on this in production**: it ships with every plan's provider reference
set to `PLACEHOLDER`, and no hub can take a payment until this entry is done.

## What Changes

- Exchanges real requests with a real AgentaOS organization on a `sk_test_` key to settle the fourteen things
  `internal/payments/agentaos` had to read from a client rather than from a specification.
- For each answer, either removes the `Provisional:` paragraph it settles or corrects the code under it, and
  updates the inventory test's count.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None.

## Prerequisites

An AgentaOS account with a test key and a webhook endpoint the account can reach (Blagoj).

## Impact

Builds on `payments` and `hosted-mode`.
