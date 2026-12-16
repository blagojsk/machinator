## ADDED Requirements

### Requirement: A subscription item's quantity is a capability and a method, added in Java first

The SPI SHALL gain one capability and one method, and both SHALL be made in the Java library
**the Java payments adapter** before either is written here — an endpoint, a header, a field, a signature, an
event mapping or an interface is a wire change, and a Go port that leads the Java one is two adapters claiming
to be one.

| Go | Java |
|---|---|
| `payments.CapabilityQuantity`, string value `"QUANTITY"` | `ProviderCapability.QUANTITY` |
| `Provider.SetQuantity(ctx context.Context, subscriptionRef, item string, quantity int) (SubscriptionSnapshot, error)` | `PaymentProvider.setQuantity(String subscriptionRef, String item, int quantity)` |

`SetQuantity` SHALL set a subscription item's quantity to an absolute number, not add to it: a caller that has
counted seven hosts says seven, and a retry after an answer it never saw says seven again and is harmless. It
SHALL need `CapabilityQuantity`, and a provider that does not declare it SHALL answer an
`UnsupportedCapabilityError` naming the capability, as every other undeclared operation does. It SHALL answer
the subscription's state afterwards, the same `SubscriptionSnapshot` `Reconcile` and `CancelSubscription`
answer, so a caller learns what the provider now believes rather than assuming.

`item` names which line of the subscription the quantity belongs to, because a subscription may carry more
than one and a provider that carries only one still has to be told which. What a given provider accepts there
is the provider's own vocabulary, and the adapter is where it is known.

The name SHALL be `QUANTITY` and not `USAGE`, everywhere and in both runtimes. What machinator has is the
number of hosts an organization holds at a moment, which is a subscription item's quantity; usage is a metered
quantity accumulated over a period and invoiced against a rate, which is a different model with a different
failure mode — a missed usage record is revenue lost for good, while a missed quantity update is corrected by
the next one, because the next one states the absolute number. Choosing `USAGE` would name a model this
system does not have.

`Money` SHALL do no arithmetic here either. `SetQuantity` takes an integer and returns a snapshot; the
provider prices the quantity, and no caller multiplies anything by a per-unit price to predict what it will be
charged.

#### Scenario: A quantity is set to an absolute number
- **WHEN** `SetQuantity` is called with a quantity of seven
- **THEN** the subscription item's quantity becomes seven, whatever it was before

#### Scenario: A repeated call is harmless
- **WHEN** `SetQuantity` is called twice with the same quantity for the same subscription and item
- **THEN** the second call leaves the quantity exactly as the first did

#### Scenario: A provider without the capability refuses by name
- **WHEN** `SetQuantity` is called on a provider that does not declare `CapabilityQuantity`
- **THEN** it answers an `UnsupportedCapabilityError` naming the capability

#### Scenario: No price crosses this boundary
- **WHEN** a quantity is set
- **THEN** an integer and a subscription reference are sent, and no `Money` value is

### Requirement: AgentaOS declares no quantity capability until a real account has answered

The AgentaOS adapter SHALL NOT declare `CapabilityQuantity`, and `SetQuantity` SHALL answer an
`UnsupportedCapabilityError`, until a real AgentaOS account has answered whether a subscription there can
carry a quantity-based or usage-based item at all, how such an item is updated, and how it is invoiced. That
question is an entry on `verify-agentaos-adapter`.

This refusal SHALL NOT be counted as provisional. A `Provisional:` paragraph names something the adapter
**does** on indirect evidence; refusing an operation nobody has evidence for is the opposite of a guess, and
the inventory test's count SHALL stay at thirteen until that entry is settled. An implementation written from
a client's behaviour would be a fourteenth provisional element and SHALL be agreed to as one when it is
written.

#### Scenario: AgentaOS refuses to set a quantity
- **WHEN** `SetQuantity` is called on the AgentaOS provider
- **THEN** it answers an `UnsupportedCapabilityError`, because `QUANTITY` is not among its declared
  capabilities

#### Scenario: The provisional inventory does not move
- **WHEN** the inventory test parses the AgentaOS adapter package after this change
- **THEN** it still finds exactly thirteen elements carrying a `Provisional:` paragraph

## MODIFIED Requirements

### Requirement: The provider-neutral SPI

`internal/payments` SHALL define `Provider` as the interface every gateway implements — `ID`, `Capabilities`,
`StartCheckout`, `HandleWebhook`, `Reconcile`, `CancelSubscription`, `SetQuantity` and `Refund`, each taking a
`context.Context` — over the types `Money`, `Customer`, `PaymentIntent`, `Recurrence`, `Plan`,
`RedirectTarget`, `InboundWebhook`, `SubscriptionSnapshot`, `RefundRequest` and `RefundReceipt`; the
`Capability`, `SubscriptionStatus` and `EffectiveTiming` vocabularies; fifteen `Event` variants behind one
`EventHeader`; and an error family — `UnsupportedCapabilityError`, `DeclinedError`, `ProviderError` with
`OutcomeUnknown`, `WebhookVerificationError` with `Reason` — reachable with `errors.As` through one `Error`
interface.

#### Scenario: Every gateway implements the same `Provider` interface
- **WHEN** a new payment gateway is added to machinator
- **THEN** it implements `ID`, `Capabilities`, `StartCheckout`, `HandleWebhook`, `Reconcile`,
  `CancelSubscription`, `SetQuantity` and `Refund` on `internal/payments`'s `Provider` interface

#### Scenario: A provider error is reachable with `errors.As`
- **WHEN** a call to a `Provider` fails
- **THEN** the failure is one of `UnsupportedCapabilityError`, `DeclinedError`, `ProviderError` or
  `WebhookVerificationError`, reachable through the one `Error` interface with `errors.As`

### Requirement: Declared and undeclared capabilities

The AgentaOS provider SHALL declare `HOSTED_CHECKOUT`, `RECURRING_CHECKOUT`, `MACHINE_PAYMENT_URL`,
`WEBHOOK_SIGNATURE`, `SUBSCRIPTIONS`, `CANCEL_AT_PERIOD_END`, `RECONCILE` and `PLAN_CHANGE`. It SHALL NOT declare
`REFUND`: there is no refund anywhere in AgentaOS's SDK, so `Refund` SHALL answer an `UnsupportedCapabilityError`
rather than inventing an endpoint. It SHALL NOT declare `TOKENIZATION`: no instrument is stored or charged again.
It SHALL NOT declare `QUANTITY`: nothing in AgentaOS's SDK, its README or the Java adapter written from them
shows a subscription item's quantity being set, so `SetQuantity` SHALL answer an `UnsupportedCapabilityError`
rather than inventing an endpoint for it either.

#### Scenario: Refund is unsupported
- **WHEN** `Refund` is called on the AgentaOS provider
- **THEN** it answers an `UnsupportedCapabilityError`, because `REFUND` is not among its declared capabilities

#### Scenario: Tokenization is never declared
- **WHEN** the AgentaOS provider's `Capabilities` are inspected
- **THEN** `TOKENIZATION` is absent, because no instrument is stored or charged again

#### Scenario: Quantity is not declared either
- **WHEN** the AgentaOS provider's `Capabilities` are inspected
- **THEN** `QUANTITY` is absent, and `SetQuantity` answers an `UnsupportedCapabilityError`
