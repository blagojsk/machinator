# Payments

## Purpose

Payments is the provider-neutral seam a self-hosted hub never builds and the hosted mode wires up:
`internal/payments` defines the interface, types and errors a gateway is described through, and
`internal/payments/agentaos` is the one adapter that implements it today. Nothing else in machinator reaches
either package directly.

## Requirements

### Requirement: Only the hosted mode's billing package reaches the payments SPI

`internal/hub/billing` SHALL select the provider and map its events onto an organization's subscription, and
nothing else in machinator SHALL reach `internal/payments` or `internal/payments/agentaos` directly. A
self-hosted hub SHALL build no provider at all.

#### Scenario: A self-hosted hub builds no provider
- **WHEN** a hub starts without hosted mode turned on
- **THEN** no `payments.Provider` is built

#### Scenario: Only `internal/hub/billing` reaches the payments packages
- **WHEN** any package in machinator other than `internal/hub/billing` needs to reach a payment gateway
- **THEN** it cannot: `internal/payments` and `internal/payments/agentaos` are reached only from
  `internal/hub/billing`

### Requirement: The Java adapter is the wire reference

`internal/payments` and `internal/payments/agentaos` SHALL mirror the Java payments adapter
(modules `payments-core` and `payments-agentaos`) call for call: the same names, the same fields, the same rules,
the same paths, headers, request and response shapes, signature scheme, event mapping and capabilities. Where Go
has no equivalent construct, the difference SHALL be named where it is made: a constructor that throws becomes a
`Validate` method, a sealed interface becomes an unexported marker method, an `Optional<T>` becomes `(T, bool)`,
and an exception becomes an error value.

#### Scenario: A Go construct stands in for a Java one by a named rule
- **WHEN** a Java construct in `payments-core` or `payments-agentaos` has no Go equivalent
- **THEN** the Go code names the substitution at the point it is made — a `Validate` method for a throwing
  constructor, an unexported marker method for a sealed interface, `(T, bool)` for an `Optional<T>`, or an error
  value for an exception

### Requirement: The provider-neutral SPI

`internal/payments` SHALL define `Provider` as the interface every gateway implements — `ID`, `Capabilities`,
`StartCheckout`, `HandleWebhook`, `Reconcile`, `CancelSubscription` and `Refund`, each taking a `context.Context`
— over the types `Money`, `Customer`, `PaymentIntent`, `Recurrence`, `Plan`, `RedirectTarget`, `InboundWebhook`,
`SubscriptionSnapshot`, `RefundRequest` and `RefundReceipt`; the `Capability`, `SubscriptionStatus` and
`EffectiveTiming` vocabularies; fifteen `Event` variants behind one `EventHeader`; and an error family —
`UnsupportedCapabilityError`, `DeclinedError`, `ProviderError` with `OutcomeUnknown`, `WebhookVerificationError`
with `Reason` — reachable with `errors.As` through one `Error` interface.

#### Scenario: Every gateway implements the same `Provider` interface
- **WHEN** a new payment gateway is added to machinator
- **THEN** it implements `ID`, `Capabilities`, `StartCheckout`, `HandleWebhook`, `Reconcile`,
  `CancelSubscription` and `Refund` on `internal/payments`'s `Provider` interface

#### Scenario: A provider error is reachable with `errors.As`
- **WHEN** a call to a `Provider` fails
- **THEN** the failure is one of `UnsupportedCapabilityError`, `DeclinedError`, `ProviderError` or
  `WebhookVerificationError`, reachable through the one `Error` interface with `errors.As`

### Requirement: `Money` does no arithmetic

`Money` SHALL be a validated plain decimal string and an ISO 4217 currency code, and SHALL do no arithmetic: Go's
standard library has no exact decimal type, a dependency for one is not on the table, and the string SHALL hold
every digit `BigDecimal.toPlainString` would. Undoing a provider's minor units SHALL be an adapter's job, done
once where the currency's exponent is known.

#### Scenario: `Money` carries a value with no rounding
- **WHEN** a `Money` value is constructed from a provider's own decimal representation
- **THEN** it is stored as a plain decimal string with every digit intact, with no arithmetic performed on it

#### Scenario: Minor units are undone only in the adapter
- **WHEN** a provider reports an amount in integer minor units
- **THEN** only the adapter that knows that currency's exponent converts it to a `Money` value

### Requirement: A provider is reached only from its own adapter package

`internal/payments/agentaos` SHALL be the AgentaOS adapter and SHALL import the standard library and
`internal/payments` and nothing else, so no other package in machinator can reach AgentaOS, or tell which gateway
it is talking to, except through the `Provider` interface.

#### Scenario: The AgentaOS adapter imports nothing beyond the standard library and the SPI
- **WHEN** `internal/payments/agentaos`'s imports are inspected
- **THEN** they are limited to the standard library and `internal/payments`

### Requirement: The AgentaOS endpoint catalogue

The adapter SHALL call each of the following AgentaOS gateway endpoints for its corresponding operation, and no
other endpoint for it:

| Call | Endpoint |
| --- | --- |
| `CreateCheckout` | `POST /api/v1/gateway/sessions` |
| `RetrieveCheckout` | `GET /api/v1/gateway/sessions/{id}` |
| `CancelCheckout` | `POST /api/v1/gateway/sessions/{id}/cancel` |
| `CreatePaymentLink` | `POST /api/v1/gateway/payment-links` |
| `RetrievePaymentLink` | `GET /api/v1/gateway/payment-links/{id}` |
| `CancelPaymentLink` | **`DELETE`** `/api/v1/gateway/payment-links/{id}` |
| `ListSubscriptions` | `GET /api/v1/gateway/subscriptions?limit=&offset=` |
| `CancelSubscription` | `POST /api/v1/gateway/subscriptions/{id}/cancel` |
| `ListCustomers` | `GET /api/v1/gateway/customers?limit=&offset=` |

Base URL `https://api.agentaos.ai`, with the version segment in each path.

#### Scenario: Cancelling a payment link uses DELETE
- **WHEN** the adapter cancels a payment link
- **THEN** it issues `DELETE /api/v1/gateway/payment-links/{id}` against `https://api.agentaos.ai`

#### Scenario: Every call carries the version segment in its path
- **WHEN** the adapter makes any of its nine calls
- **THEN** the request path includes the `v1` version segment, against the base URL `https://api.agentaos.ai`

### Requirement: AgentaOS authentication and request conventions

A `sk_live_`/`sk_test_` key SHALL travel as `x-api-key` and a three-part dotted JWT SHALL travel as
`authorization: Bearer`, chosen from the key's own shape. Request bodies SHALL be camelCase and untransformed;
responses arrive snake_case. Every POST SHALL carry an `idempotency-key` and no GET or DELETE SHALL carry one. The
client SHALL never retry: every POST creates something, and a failure whose outcome is unknown SHALL say so with
`OutcomeUnknown` instead of sending a second one.

#### Scenario: A JWT key authenticates as a bearer token
- **WHEN** the configured key is a three-part dotted JWT
- **THEN** the adapter sends it as `authorization: Bearer <key>` rather than `x-api-key`

#### Scenario: An `sk_live_` or `sk_test_` key authenticates as an API key header
- **WHEN** the configured key begins `sk_live_` or `sk_test_`
- **THEN** the adapter sends it as `x-api-key`

#### Scenario: Every POST carries an idempotency key and no GET or DELETE does
- **WHEN** the adapter issues any request
- **THEN** a POST carries an `idempotency-key` header
- **AND** a GET or DELETE carries none

#### Scenario: A failed POST with an unknown outcome is never retried
- **WHEN** a POST fails in a way that leaves its outcome unknown
- **THEN** the adapter reports `OutcomeUnknown` and does not send a second request

### Requirement: AgentaOS amounts are undone per resource

Amounts SHALL be inconsistent by resource on the gateway's own side — decimal major units on checkouts and links,
integer minor units on subscriptions, a major-unit string on webhooks — and the adapter SHALL undo each where the
resource is known, refusing a currency whose exponent AgentaOS has never stated rather than scaling it by a guess.

#### Scenario: A checkout or payment link amount is decimal major units
- **WHEN** the adapter reads an amount from a checkout or a payment link response
- **THEN** it treats the value as decimal major units

#### Scenario: A subscription amount is integer minor units
- **WHEN** the adapter reads an amount from a subscription response
- **THEN** it treats the value as integer minor units

#### Scenario: An unstated currency exponent is refused, not guessed
- **WHEN** the adapter encounters a currency AgentaOS has never stated an exponent for
- **THEN** the amount is refused rather than scaled by a guess

### Requirement: Webhook signature verification

Webhooks SHALL be signed `x-agentaos-signature: t=<unix seconds>,v1=<hex>`, HMAC-SHA256 over
`<timestamp>.<raw body>`, with a tolerance of 300 seconds; a future timestamp SHALL be refused as well as a stale
one.

#### Scenario: A webhook older than the tolerance is refused
- **WHEN** a webhook's `x-agentaos-signature` timestamp is more than 300 seconds in the past
- **THEN** verification refuses it

#### Scenario: A webhook with a future timestamp is refused
- **WHEN** a webhook's `x-agentaos-signature` timestamp is more than 300 seconds in the future
- **THEN** verification refuses it

### Requirement: The adapter's configuration and test seams

`Config` SHALL carry the base URL, the API key, an optional `whsec_…` webhook secret, a per-request timeout, the
webhook tolerance and a page size, built by `NewConfig`/`NewConfigAt` with `With…` for each override.
`NewClientWith` SHALL take an `*http.Client` and `NewProviderWith` SHALL take a clock, so a test drives the whole
adapter over `httptest` with no network and no wall clock.

#### Scenario: The adapter is tested with no network and no wall clock
- **WHEN** a test drives the AgentaOS adapter through `NewClientWith` and `NewProviderWith`
- **THEN** it substitutes an `*http.Client` over `httptest` and a fake clock, with no real network call and no
  dependency on the real time

### Requirement: Declared and undeclared capabilities

The AgentaOS provider SHALL declare `HOSTED_CHECKOUT`, `RECURRING_CHECKOUT`, `MACHINE_PAYMENT_URL`,
`WEBHOOK_SIGNATURE`, `SUBSCRIPTIONS`, `CANCEL_AT_PERIOD_END`, `RECONCILE` and `PLAN_CHANGE`. It SHALL NOT declare
`REFUND`: there is no refund anywhere in AgentaOS's SDK, so `Refund` SHALL answer an `UnsupportedCapabilityError`
rather than inventing an endpoint. It SHALL NOT declare `TOKENIZATION`: no instrument is stored or charged again.

#### Scenario: Refund is unsupported
- **WHEN** `Refund` is called on the AgentaOS provider
- **THEN** it answers an `UnsupportedCapabilityError`, because `REFUND` is not among its declared capabilities

#### Scenario: Tokenization is never declared
- **WHEN** the AgentaOS provider's `Capabilities` are inspected
- **THEN** `TOKENIZATION` is absent, because no instrument is stored or charged again

### Requirement: A subscription requires a payment-link recurrence

A subscription SHALL exist only because a buyer paid a payment link of type `subscription`, so a recurring intent
MUST name that link as its `PlanRef`, and a bare `Recurrence` SHALL be refused by name. `Reconcile` SHALL page the
subscription list because no single-subscription read is declared, and SHALL give up at 100 pages rather than
following `has_more` forever.

#### Scenario: A recurring intent with no payment-link `PlanRef` is refused
- **WHEN** a recurring `PaymentIntent` is started with no payment link named as its `PlanRef`
- **THEN** `StartCheckout` refuses it by name

#### Scenario: Reconcile stops paging at 100 pages
- **WHEN** `Reconcile` pages `ListSubscriptions` and `has_more` keeps being true
- **THEN** it stops after 100 pages rather than paging forever

### Requirement: Provider keys and webhook secrets are never logged

An API key, a webhook secret, and any request body carrying either SHALL never be logged.

#### Scenario: A request body carrying a key or secret is not logged
- **WHEN** the adapter logs anything about a request
- **THEN** neither the API key, the webhook secret, nor a request body that carries either appears in the log

### Requirement: The adapter rests on indirect evidence, counted

AgentaOS publishes no API reference and no Go SDK, so the Java adapter — itself written from AgentaOS's
TypeScript SDK — is the whole specification. Thirteen elements rest on indirect evidence, and each SHALL carry a
`Provisional:` paragraph naming what it rests on; a test parses the package and fails when that inventory changes
size, so a guess cannot be added without somebody agreeing to it. Nothing here has been verified against a real
AgentaOS account; verifying it is planned future work.

#### Scenario: Every provisional element names what it rests on
- **WHEN** an element of the AgentaOS adapter rests on indirect evidence rather than a published reference
- **THEN** it carries a `Provisional:` paragraph naming what it rests on

#### Scenario: The provisional inventory is exactly thirteen
- **WHEN** the inventory test parses the AgentaOS adapter package
- **THEN** it finds exactly thirteen elements carrying a `Provisional:` paragraph
- **AND** it fails if that count changes without the change being agreed to
