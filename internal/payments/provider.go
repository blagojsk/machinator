package payments

import (
	"context"
	"slices"
)

// Capability is one thing a [Provider] can or cannot do, so a consumer asks rather than guesses.
//
// Every optional operation on [Provider] has a capability here, and calling one a provider does not
// declare is an [UnsupportedCapabilityError] naming the capability rather than a mysterious refusal
// from three layers down.
//
// The set is per PROVIDER, not per merchant account. A capability declared here says the adapter
// implements the operation; whether a particular account is entitled to it is between the account and
// the provider, and shows up as a refusal at call time. Bankart, for instance, declares
// [CapabilitySubscriptions] because the schedule API exists, while a connector without recurring
// enabled will still refuse the call.
type Capability string

// The whole catalogue. The names are ProviderCapability's, spelled as Go constants; the string value
// of each is the Java constant's own name, so a capability crossing a log line or a JSON boundary
// reads the same on both runtimes.
const (
	// CapabilityHostedCheckout is a checkout the buyer completes on the provider's own page. Every
	// adapter here has this.
	CapabilityHostedCheckout Capability = "HOSTED_CHECKOUT"
	// CapabilityRecurringCheckout is a checkout that establishes a subscription rather than a single
	// charge.
	CapabilityRecurringCheckout Capability = "RECURRING_CHECKOUT"
	// CapabilityMachinePaymentURL says a checkout also offers a non-browser payment entry point —
	// [RedirectTarget.MachinePayment].
	CapabilityMachinePaymentURL Capability = "MACHINE_PAYMENT_URL"
	// CapabilityWebhookSignature says webhooks are signed and the adapter verifies them. Its absence
	// is a reason not to adopt.
	CapabilityWebhookSignature Capability = "WEBHOOK_SIGNATURE"
	// CapabilityRefund says Provider.Refund is implemented.
	CapabilityRefund Capability = "REFUND"
	// CapabilitySubscriptions says subscription events are emitted and subscription operations are
	// implemented.
	CapabilitySubscriptions Capability = "SUBSCRIPTIONS"
	// CapabilityCancelAtPeriodEnd says a cancellation can be deferred to the end of the paid period
	// rather than taking effect at once.
	CapabilityCancelAtPeriodEnd Capability = "CANCEL_AT_PERIOD_END"
	// CapabilityPlanChange says a subscription can move between plans without being cancelled and
	// recreated.
	CapabilityPlanChange Capability = "PLAN_CHANGE"
	// CapabilityReconcile says Provider.Reconcile is implemented — state can be polled, not only
	// received.
	CapabilityReconcile Capability = "RECONCILE"
	// CapabilityTokenization says an instrument can be stored and charged again without the buyer
	// present.
	CapabilityTokenization Capability = "TOKENIZATION"
)

// Provider is one payment provider, spoken through this SPI's vocabulary rather than its own.
//
// An implementation is an ADAPTER over a provider's client, not a replacement for it. The client stays
// public and reachable, and a caller who has deliberately chosen one gateway reaches for it directly.
// What this interface buys is the code that must not know which gateway it is: a checkout handler, a
// webhook endpoint, a nightly reconcile.
//
// # Not every provider does everything
//
// [Provider.Capabilities] is the whole answer to that, and it is a question to ASK rather than to
// discover. Calling an operation whose [Capability] is not declared answers an
// [UnsupportedCapabilityError] naming the capability — never a nil, never a no-op, and never a
// plausible-looking result that quietly did nothing.
//
// # What every implementation promises
//
//   - Nothing provider-shaped escapes. Every native failure is translated at this boundary into this
//     package's error family, so a caller can test one interface with errors.As and be done. A caller
//     reaching below the SPI accepts the gateway's own errors along with its own richer types; that
//     trade is the point of the layering.
//   - Verification is not optional. HandleWebhook verifies before it parses, and an unverifiable
//     request is a [WebhookVerificationError] — never a parsed event with a warning attached.
//   - Safe for concurrent use. Build one and share it. Implementations hold an HTTP client and
//     configuration, both expensive to create and safe to reuse.
//
// The five operations take a context.Context, which is Go's answer to the deadline and cancellation
// the Java module expresses as a per-request timeout on its HTTP client. ID and Capabilities do not:
// they read a field, reach nothing, and a context on them would be an invitation to think otherwise.
type Provider interface {
	// ID is a stable, lower-case identifier for this provider — "bankart", "agentaos".
	//
	// It is what a registry keys on, what every event's [EventHeader.Provider] carries, and what
	// appears on every error this adapter raises, so a log line says who refused without the reader
	// guessing.
	ID() string

	// Capabilities is what this provider can do. Constant for the life of the instance, never nil,
	// and a copy — a caller sorting or appending to the answer cannot reach the adapter's own set.
	//
	// Constant because the catalogue is a property of the ADAPTER — which operations it implements —
	// rather than of the merchant account behind it. An account not entitled to refunds still gets
	// [CapabilityRefund] here and a refusal from the provider at call time, because the alternative
	// is a probe request on startup against a live payments API.
	Capabilities() []Capability

	// StartCheckout starts a hosted checkout and returns somewhere to send the buyer.
	//
	// Persist [RedirectTarget.CheckoutRef] against your order before redirecting. The webhook that
	// decides whether the payment happened travels independently of the buyer's browser and may well
	// arrive first.
	//
	// An intent that [PaymentIntent.IsRecurring] needs [CapabilityRecurringCheckout]; the adapter
	// refuses by name rather than quietly selling a one-off charge instead of a subscription.
	//
	// It answers a [DeclinedError] when the provider refused the payment itself, a [ProviderError]
	// when the request was rejected or the call failed — check [ProviderError.OutcomeUnknown] before
	// retrying anything — and an [UnsupportedCapabilityError] when this provider cannot serve this
	// kind of intent.
	StartCheckout(ctx context.Context, intent PaymentIntent) (RedirectTarget, error)

	// HandleWebhook verifies an inbound webhook and turns it into one [Event].
	//
	// Verification happens FIRST and unconditionally. A request that does not authenticate is a
	// [WebhookVerificationError] whose Reason names the component that failed, and nothing in the
	// payload has been read, let alone acted on.
	//
	// A webhook this SPI has no event for is an [UnknownEvent] carrying the raw payload — a verified
	// fact we cannot interpret is still a fact, and dropping it would lose an audit trail. Answer the
	// request with the event's Acknowledgement, and only after the event is durably recorded:
	// acknowledging first turns a crash into a payment you never hear about again.
	HandleWebhook(ctx context.Context, webhook InboundWebhook) (Event, error)

	// Reconcile is the provider's current view of one subscription, asked rather than waited for.
	//
	// Needs [CapabilityReconcile]. This is the answer to webhooks not being a complete history — a
	// provider that documents three events and fires eight, an endpoint that was down for an
	// afternoon, an event that arrived out of order. A licence gate that polls this stays correct
	// without trusting delivery.
	Reconcile(ctx context.Context, subscriptionRef string) (SubscriptionSnapshot, error)

	// CancelSubscription cancels a subscription and returns its state afterwards.
	//
	// atPeriodEnd needs [CapabilityCancelAtPeriodEnd]; a provider that can only cancel immediately
	// refuses it rather than cancelling immediately and calling it done, which would take away access
	// somebody has paid for.
	//
	// The returned snapshot carries [SubscriptionSnapshot.EffectiveCancelDate] — the date access is
	// owed until. Read it; do not assume "now".
	CancelSubscription(ctx context.Context, subscriptionRef string, atPeriodEnd bool) (SubscriptionSnapshot, error)

	// Refund refunds a payment, in whole or in part.
	//
	// Needs [CapabilityRefund]. A refund is a new movement of money rather than an undo: it has its
	// own reference, its own timing, and — for a card scheme — its own settlement, which is why it
	// answers with a [RefundReceipt] rather than nothing at all.
	Refund(ctx context.Context, request RefundRequest) (RefundReceipt, error)
}

// Supports reports whether provider declares capability.
//
// A function rather than a method, because Go interfaces carry no default implementations and putting
// it on [Provider] would make every adapter write the same three lines.
func Supports(provider Provider, capability Capability) bool {
	return slices.Contains(provider.Capabilities(), capability)
}
