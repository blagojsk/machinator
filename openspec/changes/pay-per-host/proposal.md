## Status

Backlog since 2026-09-20, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on the wire change in the Java payments adapter, made there first, and on what `verify-agentaos-adapter` settles about
quantity-based items.

## Why

**What.** A subscription model where a plan **includes** a number of hosts and hosts above that number are
billed per host per month: two columns on `plans`, a count the hub already performs kept where it is
performed, a report of that count to the payment provider, and a billing page that shows the four numbers a
customer needs to check an invoice against.

**Why this shape.** The pieces are nearly all there. The `hosted-mode` spec already seeds three plans, already
enforces `host_limit` inside the host-add transaction that takes the organization's row with `SELECT … FOR
UPDATE OF o` before it counts, already defers a plan change to the end of a period, already reconciles every
hour and already disables an organization whose subscription lapses. The count this change bills on is the
count that transaction already computes; what it adds is a column to remember it in and a sweep to report it.
And the `payments` spec already has the rule that keeps this honest: `Money` does no arithmetic, so the hub
sends a **quantity** and the provider prices it. The hub multiplies nothing, and what it shows a customer is
what the provider invoiced.

**Why it waits, and on whom.** It waits on two things, in order. First a **wire change**, which is made in
**the Java payments adapter** and never here: the Java SPI gains `ProviderCapability.QUANTITY` and
`PaymentProvider.setQuantity`, the AgentaOS adapter gains whatever implements them, and only then is either
mirrored into `internal/payments`. A Go port that leads the Java one is two adapters claiming to be one.
Second, and larger: **nobody knows whether AgentaOS supports a quantity-based or usage-based subscription item
at all.** It publishes no API reference, its Java adapter declares no such capability, and the word "quantity"
appears in that repository once, in a comment about what a subscription update might have been. That question
is the fourteenth entry on `verify-agentaos-adapter`.

So this change ships the counting, the columns, the surfaces and the refusal, and bills nobody: the AgentaOS
adapter SHALL NOT declare `QUANTITY` until a real account has answered, `SetQuantity` answers an
`UnsupportedCapabilityError` until then, and the seeded plans sell no extra hosts. That is deliberate. It is
the same shape as every plan's `provider_plan_ref` being `PLACEHOLDER`: the mechanism exists and is tested,
and the money waits for somebody to confirm the wire.

## What Changes

- Adds `included_hosts` and `extra_host_price_minor` to `plans`. `host_limit` keeps its exact meaning — a hard
  cap, 0 unlimited — and becomes the ceiling on **extra** hosts rather than on all of them.
- Adds the rule that extra hosts are sold only where `extra_host_price_minor` is above zero, so a plan nobody
  has priced sells none and a seeded hub bills nothing it was not told to.
- Adds `billable_hosts`, `reported_hosts` and `reported_at` to `subscriptions`: what the last host-add or
  host-remove counted, what the provider was last told, and when.
- Adds the count to the host-add and host-remove transactions, which is where the locked count already
  happens, and adds the **report** to the hourly reconcile sweep and to each period boundary, which is where a
  provider may be called at all.
- Adds `payments.CapabilityQuantity` (`"QUANTITY"`) and `Provider.SetQuantity(ctx, subscriptionRef, item,
  quantity)` to the SPI, mirroring the Java change that precedes them.
- Adds `--included-hosts` and `--extra-host-price` to `mach plan set`.
- Adds the included count, the current count, the extra count and the per-host price to the billing page.
- Adds the next unused migration: two columns on `plans`, three on `subscriptions`.
- Adds nothing to a self-hosted hub. It counts nothing, reports no quantity to any provider and shows no
  per-host price; the two plan columns and the three subscription columns exist in its schema and are never
  read, exactly as `plans` and `subscriptions` already are.
- Adds no route, no MCP tool, no command kind and no table.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `hosted-mode`: plans gain an included count and an extra-host price, the host-add transaction records what
  it counted, the hourly sweep reports it, and the billing page shows it. Lapse, cancel-at-period-end, the
  deferred plan change and the upgrade-only rule are unchanged.
- `payments`: the SPI gains one capability and one method; AgentaOS declares neither yet, and the provisional
  inventory stays at thirteen because a refusal is not a guess.

## Prerequisites

The wire change in **the Java payments adapter** first (Blagoj): `ProviderCapability.QUANTITY` and
`PaymentProvider.setQuantity` in `payments-core`, and whatever implements or refuses them in
`payments-agentaos`. Nothing here is written before that, and nothing there is written from here.

Then `verify-agentaos-adapter`, whose fourteenth entry this change adds: whether an AgentaOS subscription can
carry a quantity-based or usage-based item at all, and how such an item is updated and invoiced. Until that is
answered the AgentaOS adapter declares no `QUANTITY` capability and the seeded plans sell no extra host.

The plan numbers themselves are the owner's (Blagoj): how many hosts each plan includes, how many extra hosts
each allows, and what one costs. Every one of them is seeded as a `PLACEHOLDER` in the sense the `hosted-mode`
spec already uses — see the delta for exactly what that means for an integer column.

## Impact

Builds on `hosted-mode` and `payments`. Touches the `hosted-mode` and `payments` specs. One migration, the
next unused number: `included_hosts` and `extra_host_price_minor` on `plans`, `billable_hosts`,
`reported_hosts` and `reported_at` on `subscriptions`. No new `model.CommandKind`, no new route, no new MCP
tool, no new table. `internal/payments` gains one capability constant and one interface method — which is a
wire change, made in the Java payments adapter first. `internal/hub/billing`, the host-add and host-remove
paths in `internal/hub/store`, `mach plan set` and the billing page template change.

`verify-agentaos-adapter`'s proposal gains a fourteenth thing to settle, and its count of thirteen becomes
fourteen. That edit is made by this change; its `tasks.md` still lists nine tasks and gains the matching one
when somebody works it.
