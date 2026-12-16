## ADDED Requirements

### Requirement: Extra hosts are sold only where a plan prices them

A plan SHALL sell hosts above `included_hosts` only where `extra_host_price_minor` is greater than zero. A
price of zero SHALL mean **not sold**, never free: a plan nobody has priced yet behaves exactly as the plans
behave today, refusing the host that goes past what is included.

Where a plan does price them, the number allowed SHALL be `host_limit - included_hosts`, or any number where
`host_limit` is 0, which already means unlimited. `host_limit` below `included_hosts` SHALL be refused by
`mach plan set` as the contradiction it is.

`mach plan set` SHALL gain `--included-hosts <n>` and `--extra-host-price <minor units>` beside the flags it
already takes, and SHALL be the only way either column is written — see the `cli` spec for the command it
belongs to.

#### Scenario: A plan with no extra-host price refuses the host past what it includes
- **WHEN** an organization on a plan whose `extra_host_price_minor` is 0 adds a host past `included_hosts`
- **THEN** it is refused with `model.PlanLimitError` wrapping `model.ErrPlanLimit`, exactly as a host past
  `host_limit` is refused today

#### Scenario: A plan that prices extra hosts allows them up to its cap
- **WHEN** an organization on a plan with `included_hosts` 10, `host_limit` 50 and a non-zero
  `extra_host_price_minor` adds its eleventh host
- **THEN** the host is added, and the organization's billable count becomes 1

#### Scenario: A cap below what the plan includes is refused
- **WHEN** `mach plan set` is given a `host_limit` below the plan's `included_hosts`
- **THEN** it is refused with a message naming both numbers

### Requirement: The billable count is recorded where it is counted and reported where a provider may be called

The hub SHALL count hosts above `included_hosts` in the transaction that already counts them — the host-add
and host-remove transactions, which take the organization's row with `SELECT … FOR UPDATE OF o` before
counting — and SHALL write that number to `subscriptions.billable_hosts` in the same transaction. That is the
one place in this system where the number cannot race: two concurrent host adds that each read a stale count
are precisely what the row lock exists to prevent, and counting anywhere else would reintroduce the race the
lock was taken to close.

The hub SHALL NOT call the provider from that transaction. A host add must not fail because a payment gateway
was slow, and a network call inside a transaction holding a row lock would hold that lock for the length of
the call. The report SHALL instead be made by the hourly reconcile sweep and at each billing period boundary:
where `billable_hosts` differs from `reported_hosts`, the sweep SHALL call `Provider.SetQuantity` with the
subscription's own `provider_ref` and that count, and on success SHALL write `reported_hosts` and
`reported_at`. A refusal SHALL be logged and left for the next sweep; `reported_hosts` SHALL NOT move on a
call that failed.

`SetQuantity` on a provider that does not declare `CapabilityQuantity` SHALL answer an
`UnsupportedCapabilityError`, which the sweep SHALL log once per organization per sweep and treat as nothing
to do — not as a failure of the sweep, which has the rest of its work to finish.

#### Scenario: Adding a host records the billable count under the same lock
- **WHEN** a host is added to an organization on a plan that prices extra hosts
- **THEN** the count of hosts above `included_hosts` is written to `subscriptions.billable_hosts` in the same
  transaction, under the same `SELECT … FOR UPDATE OF o`

#### Scenario: No provider is called while the host-add transaction is open
- **WHEN** a host add changes the billable count
- **THEN** no call is made to the payment provider inside that transaction
- **AND** the host add succeeds or fails on its own terms

#### Scenario: The hourly sweep reports a changed count
- **WHEN** the hourly reconcile sweep finds `billable_hosts` different from `reported_hosts`
- **THEN** it calls `Provider.SetQuantity` with the subscription's `provider_ref` and that count
- **AND** it writes `reported_hosts` and `reported_at` only if the call succeeded

#### Scenario: A provider that cannot carry a quantity is not a failed sweep
- **WHEN** the sweep calls `SetQuantity` on a provider that does not declare `CapabilityQuantity`
- **THEN** the `UnsupportedCapabilityError` is logged and the sweep continues with its other work

### Requirement: The hub reports a count and never a price

The hub SHALL send the provider an integer count of extra hosts and nothing else. It SHALL NOT multiply
`extra_host_price_minor` by anything, SHALL NOT total an invoice, and SHALL NOT show a customer a figure it
computed: `Money` does no arithmetic — see the `payments` spec — and prorating a mid-period host add is a
product decision with a rounding rule and a moment, which belongs to whoever issues the invoice.

The billing page SHALL therefore show the per-host price as the plan states it and the counts as the hub knows
them, and SHALL show what was actually charged only as the provider reported it.

#### Scenario: The hub sends a count, not an amount
- **WHEN** the hub reports extra hosts to the provider
- **THEN** it sends the integer count and the subscription reference
- **AND** it sends no price, no total and no `Money` value

#### Scenario: No page shows a total the hub worked out
- **WHEN** the billing page shows what extra hosts cost
- **THEN** it shows the per-host price and the counts
- **AND** any amount charged is one the provider reported, never one the hub multiplied

## MODIFIED Requirements

### Requirement: Seeded plans and their limits

Three plans SHALL be seeded, all with the provider reference `PLACEHOLDER` until an account exists to create the
payment links: `free` (2 hosts, 0), `starter` (10 hosts, 900 EUR-cents) and `fleet` (50 hosts, 2900 EUR-cents).
`host_limit` 0 SHALL mean unlimited. Prices SHALL be integer minor units in the store and SHALL become a
`payments.Money` value only at the provider boundary, where the currency's exponent is known —
`internal/hub/billing.PlanMoney` SHALL refuse a currency the adapter states no exponent for rather than scaling it
by a guess, the same refusal the adapter's own `amounts.go` makes — see the `payments` spec.

Each plan SHALL additionally carry `included_hosts`, how many hosts its price covers, and
`extra_host_price_minor`, what one host above that costs per month in the same minor units and currency. The
seed SHALL set `included_hosts` to each plan's existing host count — `free` 2, `starter` 10, `fleet` 50 — and
`extra_host_price_minor` to 0 on all three, which means extra hosts are not sold and leaves every seeded hub
behaving exactly as it does today.

Those zeros are `PLACEHOLDER` in the sense this spec already uses for `provider_plan_ref`, expressed as the
one value an integer column has for "nobody has decided": how many hosts each plan should include, how many
extra hosts each should allow, and what one should cost are the owner's numbers, and seeding a price nobody
agreed to would sell a host at a guess. `mach plan set` is how they are corrected, as it is for a plan's
price and its provider reference.

#### Scenario: The seeded plans and their limits
- **WHEN** a hosted hub is seeded for the first time
- **THEN** it holds `free` with a 2-host limit, `starter` with a 10-host limit and a price of 900 EUR-cents, and
  `fleet` with a 50-host limit and a price of 2900 EUR-cents
- **AND** each plan's provider reference is `PLACEHOLDER` until an account exists to create real payment links

#### Scenario: A host limit of zero means unlimited
- **WHEN** a plan's `host_limit` is 0
- **THEN** an organization on that plan may add any number of hosts

#### Scenario: A seeded hub sells no extra hosts
- **WHEN** a hosted hub is seeded for the first time
- **THEN** every plan's `included_hosts` equals its `host_limit` and its `extra_host_price_minor` is 0
- **AND** no host above what a plan includes can be bought until somebody sets those numbers

### Requirement: Plan limits are enforced when adding a host

Adding a host past the plan's `host_limit` — an agent host through `AddHost`, an SSH host through `AddSSHHost` —
SHALL be refused inside that call's own transaction, which takes the organization's row with `SELECT … FOR UPDATE
OF o` before it counts every host the organization holds, regardless of how it is reached: read committed would
let two `host add`s arriving together each read the same count, each find room and each insert, so the lock is
what makes the second one wait, count again and be refused. The refusal SHALL be a `model.PlanLimitError`
wrapping `model.ErrPlanLimit`, and it SHALL surface as the API's 402 and as a message from `mach host add`. The
enforcement SHALL be one field, `Store.EnforcePlanLimits` — a self-hosted hub compares nothing against anything,
so an organization sitting on `free` adds its hundredth host without being asked to pay for it.

The same transaction SHALL write the billable count — hosts above `included_hosts`, never below zero — to
`subscriptions.billable_hosts`, and a host removal SHALL write it too, so the number falls as well as rises.
Where `extra_host_price_minor` is 0 the refusal SHALL fall at `included_hosts` rather than at `host_limit`,
since a plan that prices no extra host sells none.

A self-hosted hub SHALL do none of this. With `Store.EnforcePlanLimits` unset it counts nothing, writes no
billable count, reports no quantity to any provider and shows no per-host price anywhere; `included_hosts` and
`extra_host_price_minor` are columns in its schema that nothing ever reads, exactly as the rest of `plans` and
`subscriptions` already are.

#### Scenario: Two concurrent host adds cannot both bypass the limit
- **WHEN** two `host add` calls for an organization at one host below its limit arrive together
- **THEN** the row lock from `SELECT … FOR UPDATE OF o` makes the second call re-count after the first commits
- **AND** the second call is refused with `model.PlanLimitError` wrapping `model.ErrPlanLimit`

#### Scenario: A refused host add surfaces as 402
- **WHEN** an agent or SSH host add is refused for exceeding the plan's `host_limit`
- **THEN** the API answers 402
- **AND** `mach host add` reports the same refusal as a message

#### Scenario: A self-hosted hub enforces no plan limit
- **WHEN** `Store.EnforcePlanLimits` is not set, as on a self-hosted hub
- **THEN** an organization on `free` may add a hundredth host with no refusal

#### Scenario: A self-hosted hub counts nothing and reports nothing
- **WHEN** a host is added or removed on a self-hosted hub
- **THEN** no billable count is written, no quantity is reported to any provider, and no per-host price is
  shown on any page

#### Scenario: Removing a host lowers the billable count
- **WHEN** a host is removed from an organization that was over `included_hosts`
- **THEN** the same locked transaction writes the lower count to `subscriptions.billable_hosts`

### Requirement: The billing page and its guards

`GET /settings/billing` SHALL be reachable by owners and admins; anyone else SHALL get a 403 page in the
dashboard's own HTML rather than a 404, because the page exists and they know it does. It SHALL show the current
plan, hosts used against the limit, the subscription's status and period end, and one button per plan that ranks
above the one the organization is on. With no provider configured, or one without a webhook secret, the page
SHALL render with the plans and say so — two different notices, so an operator who set a key and forgot the
secret is told which is missing — and the cancel button SHALL carry the same guard as the checkout buttons: with
checkout not ready, neither SHALL render, since posting either could only answer 502.

It SHALL additionally show four numbers where the plan prices extra hosts: how many hosts the plan includes,
how many the organization has now, how many of those are extra, and what one extra host costs per month. Where
`extra_host_price_minor` is 0 it SHALL show none of the four beyond what it already shows, because a plan that
sells no extra host has nothing to explain. No total SHALL be computed on this page — see "The hub reports a
count and never a price".

#### Scenario: A non-owner, non-admin viewer gets 403, not 404
- **WHEN** a viewer or operator role requests `GET /settings/billing`
- **THEN** the dashboard answers 403 in its own HTML

#### Scenario: A misconfigured provider is reported by name
- **WHEN** the payments provider has an API key but no webhook secret configured
- **THEN** the billing page renders with the plans and a notice naming the missing webhook secret, distinct from
  the notice shown when no provider key is configured at all
- **AND** neither the checkout buttons nor the cancel button render

#### Scenario: The billing page shows the four host numbers
- **WHEN** an owner views the billing page on a plan whose `extra_host_price_minor` is above zero
- **THEN** the page shows the included hosts, the current host count, the extra host count and the per-host
  price
- **AND** it shows no amount the hub computed from them
