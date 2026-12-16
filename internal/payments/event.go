package payments

import (
	"errors"
	"fmt"
	"maps"
	"time"
)

// ErrInvalidEvent is the class of every refusal [EventHeader.Validate] states.
var ErrInvalidEvent = errors.New("invalid event")

// EventHeader is what every [Event] carries regardless of what it says.
//
// Three of these five fields exist to make delivery survivable, because webhook delivery is neither
// exactly-once nor ordered:
//
//   - EventID — the provider's own identifier for this delivery, stable across redeliveries. Key your
//     idempotency on it. A provider that publishes no such id has one synthesised by its adapter from
//     fields that identify the same event (documented per adapter), because a consumer cannot dedupe
//     on a field that is sometimes absent.
//   - OccurredAt — when the fact happened, not when it was delivered. An event older than one you
//     already applied is a late redelivery; let the newest win rather than rejecting it, and remember
//     that a transaction legitimately moving from failed to successful is a documented Bankart
//     behaviour, not a replay.
//   - Acknowledgement — the exact body to answer the request with. Providers differ: Bankart requires
//     HTTP 200 with the literal body OK and retries on anything else for seven days; AgentaOS wants a
//     2xx and does not care about the body. It travels with the event so the handler writing the
//     response does not have to know which provider it is serving.
//
// RawPayload is the body exactly as received. It is on EVERY event, not only [UnknownEvent], because
// the first question about a mis-mapped event is always what the provider actually sent — and because
// an operator who has to reach for the provider's dashboard to answer it usually cannot, the payload
// having been discarded. It carries customer data: log it deliberately.
type EventHeader struct {
	// EventID is the provider's identifier for this delivery; never blank.
	EventID string
	// Provider is which adapter produced this, matching [Provider.ID].
	Provider string
	// OccurredAt is when the fact happened, as the provider reported or the adapter observed it.
	OccurredAt time.Time
	// Acknowledgement is the exact body to answer the webhook request with; possibly empty.
	Acknowledgement string
	// RawPayload is the webhook body exactly as received.
	RawPayload string
}

// Header answers the header itself, which is how every event in this package satisfies [Event]: each
// embeds an EventHeader and inherits this method along with the fields.
func (h EventHeader) Header() EventHeader { return h }

// Validate reports whether this header can be deduped and attributed.
func (h EventHeader) Validate() error {
	if isBlank(h.EventID) {
		return fmt.Errorf("%w: eventId must not be blank", ErrInvalidEvent)
	}
	if isBlank(h.Provider) {
		return fmt.Errorf("%w: provider must not be blank", ErrInvalidEvent)
	}
	if h.OccurredAt.IsZero() {
		return fmt.Errorf("%w: occurredAt must be set", ErrInvalidEvent)
	}
	return nil
}

// Event is something a provider told us happened, in one vocabulary regardless of who told us.
//
// Sealed by the unexported marker method: only this package can add a variant, which is what Java's
// sealed interface promises. What Go cannot promise is the other half of it — there is no exhaustive
// type switch, and a consumer's switch therefore needs a default branch that says "a variant this
// build does not know about" and alerts, rather than one that guesses. That default is the price of
// the port, and it is worth writing as if it will fire.
//
// # Handling these safely
//
// Delivery is at-least-once and unordered. Two properties follow, and neither is optional:
//
//  1. Idempotent on [EventHeader.EventID]. The same event arrives more than once — that is what a
//     retry schedule does when an acknowledgement is slow or lost.
//  2. Able to move backwards as well as forwards. An event with an [EventHeader.OccurredAt] older
//     than the state you hold is a late redelivery, not a contradiction; and a transaction going from
//     failed to successful for the same reference is a documented gateway behaviour. Let the newest
//     fact win.
//
// Where those two are not enough — a provider that documents few subscription events, or an endpoint
// that was down — [Provider.Reconcile] answers with the current truth rather than a history.
//
// # Why the list looks the way it does
//
// [PaymentFailed] and [DunningExhausted] are two events rather than one because a failed payment alone
// cannot express the difference between a first attempt and the end of all retries — and those two
// call for opposite actions. A first failed renewal is a PaymentFailed carrying [StatusPastDue]; the
// end of the road is a DunningExhausted, and it is terminal.
//
// [ChargebackOpened] and [ChargebackReversed] are audit facts. The state a consumer gates access on
// moves through a subscription status transition, not through these.
//
// [UnknownEvent] exists so that a provider adding an event type is a thing a running consumer
// survives. It carries the raw payload and nothing else, because pretending to have parsed something
// unrecognised is worse than saying so.
type Event interface {
	// Header is identity, provenance, timing, acknowledgement text and the raw payload.
	Header() EventHeader
	paymentEvent()
}

// CheckoutCompleted says the buyer finished a hosted checkout and the provider considers it paid.
//
// This, not the buyer's arrival at your success URL, is the outcome. A buyer who lands on the success
// page has not necessarily paid — Bankart's documentation says so outright — and a buyer who never
// lands there may well have. Fulfil on this event.
//
// MerchantReference is your own identifier, echoed back from [PaymentIntent.MerchantReference]. It may
// be empty where a provider has no field to echo it in and the adapter could not recover it;
// CheckoutRef always identifies the checkout you started.
type CheckoutCompleted struct {
	EventHeader
	// CheckoutRef is the provider's handle for the checkout — [RedirectTarget.CheckoutRef].
	CheckoutRef string
	// MerchantReference is your own order identifier, or empty when the provider echoed none.
	MerchantReference string
	// Amount is what was actually paid, which is not always what was asked for.
	Amount *Money
	// PaymentRef is the provider's handle for the payment, for a later refund; may be empty.
	PaymentRef string
	// Metadata is the metadata sent with the intent, as the provider returned it.
	Metadata map[string]string
}

// MetadataCopy is the event's metadata, copied, and never nil.
func (e CheckoutCompleted) MetadataCopy() map[string]string {
	out := make(map[string]string, len(e.Metadata))
	maps.Copy(out, e.Metadata)
	return out
}

// PaymentSucceeded says money moved: a charge the provider has settled or accepted as settled.
//
// Overlaps [CheckoutCompleted] on purpose and is not a substitute for it: a checkout is a thing the
// buyer did once, while a payment is a thing that also happens on every renewal, with no checkout
// anywhere near it. A consumer fulfilling orders keys on CheckoutCompleted; one keeping a ledger keys
// on this.
//
// SubscriptionRef is present when this payment was a subscription cycle and empty when it was a
// one-off. It is the field that tells a renewal from a purchase.
type PaymentSucceeded struct {
	EventHeader
	// PaymentRef is the provider's handle for the payment; never blank.
	PaymentRef string
	// MerchantReference is your own identifier, or empty when the provider echoed none.
	MerchantReference string
	// Amount is what was charged.
	Amount *Money
	// SubscriptionRef is the subscription this cycle belongs to, or empty for a one-off charge.
	SubscriptionRef string
}

// Subscription is the subscription this payment belonged to, and whether there was one.
func (e PaymentSucceeded) Subscription() (string, bool) {
	return e.SubscriptionRef, e.SubscriptionRef != ""
}

// PaymentFailed says a charge did not go through. ONE attempt, not the end of the road.
//
// The distinction is why [DunningExhausted] exists as its own event. A first failed renewal arrives
// here carrying [StatusPastDue], and the provider will try again; cutting a subscriber off on it would
// revoke access from somebody whose card is about to be retried successfully. When the retries are
// finally done, DunningExhausted says so, and that one is terminal.
//
// SubscriptionStatus is the subscription's state AFTER this failure, and is empty when the payment was
// a one-off with no subscription behind it.
type PaymentFailed struct {
	EventHeader
	// PaymentRef is the provider's handle for the attempt; may be empty when it never got one.
	PaymentRef string
	// MerchantReference is your own identifier, or empty when the provider echoed none.
	MerchantReference string
	// Amount is what was attempted.
	Amount *Money
	// SubscriptionRef is the subscription this cycle belongs to, or empty for a one-off charge.
	SubscriptionRef string
	// SubscriptionStatus is the subscription's state after this failure, or empty for a one-off.
	SubscriptionStatus SubscriptionStatus
	// DeclineCode is the provider's own code; branch on this, never on Reason.
	DeclineCode string
	// Reason is free text from the provider, for a human reading a log.
	Reason string
}

// Subscription is the subscription this failure belonged to, and whether there was one.
func (e PaymentFailed) Subscription() (string, bool) {
	return e.SubscriptionRef, e.SubscriptionRef != ""
}

// SubscriptionCreated says a subscription now exists. The first one of these is what turns a checkout
// into a recurring relationship.
//
// It does NOT mean money has moved. A subscription created into a trial arrives with [StatusTrialing]
// and nothing charged; one whose first payment has not landed yet arrives [StatusIncomplete]. Read
// Status rather than assuming the existence of the subscription implies a paid one —
// [PaymentSucceeded] says that.
//
// CurrentPeriodEnd is the date a licence gate writes down. It is the zero time only when the provider
// has not booked a first period yet, which goes with an INCOMPLETE status.
type SubscriptionCreated struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is its state as of this event.
	Status SubscriptionStatus
	// Plan is the plan it is on, or nil when the provider named none.
	Plan *Plan
	// Amount is the per-cycle price, or nil when the provider reported none.
	Amount *Money
	// CurrentPeriodEnd is when the current paid period ends, or the zero time before the first books.
	CurrentPeriodEnd time.Time
	// TrialEndsAt is when a trial ends, or the zero time when there is none.
	TrialEndsAt time.Time
	// CustomerRef is the provider's identifier for the subscriber, or empty.
	CustomerRef string
	// MerchantReference is your own identifier from the intent, or empty when none was echoed.
	MerchantReference string
}

// SubscriptionRenewed says a subscription rolled into a new paid period.
//
// The field that matters is CurrentPeriodEnd: it is the new expiry, and writing it down is the entire
// response to this event. A consumer that computes the next period itself — "add a month to the old
// one" — drifts from the provider on every proration, retry, dunning recovery and month of unequal
// length, and the drift shows up as a licence that expires a day early.
//
// Pairs with a [PaymentSucceeded] carrying the same SubscriptionRef: this is the subscription fact,
// that is the money fact, and a provider may send either, both, or them in either order.
type SubscriptionRenewed struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is its state as of this event, normally [StatusActive].
	Status SubscriptionStatus
	// CurrentPeriodEnd is when the newly-paid period ends — the new expiry; never the zero time.
	CurrentPeriodEnd time.Time
	// Plan is the plan it renewed on, or nil when the provider named none.
	Plan *Plan
	// Amount is what was charged for this cycle, or nil when the provider reported none.
	Amount *Money
	// PaymentRef is the provider's handle for the renewal payment, or empty.
	PaymentRef string
}

// SubscriptionPlanChanged says a subscription moved from one plan to another.
//
// Deliberately carries no money. An upgrade's financial consequence is a proration credit, a charge,
// an adjusted next invoice, or nothing at all, decided by the provider under rules this SPI does not
// model — and a number on this event would be read as "what the customer was charged" whichever of
// those it actually was. The money arrives as its own [PaymentSucceeded]. What this event states is
// the entitlement change, which is the part a consumer must act on.
//
// Timing says whether the new plan is in force now or at the end of the paid period, and EffectiveAt
// gives the date. A downgrade is normally [TimingAtPeriodEnd] — applying it immediately would take
// away capability the subscriber has already paid for.
type SubscriptionPlanChanged struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is its state as of this event.
	Status SubscriptionStatus
	// PreviousPlan is the plan it was on.
	PreviousPlan Plan
	// NewPlan is the plan it is moving to.
	NewPlan Plan
	// Timing is whether the change is in force now or at the end of the paid period.
	Timing EffectiveTiming
	// EffectiveAt is when the new plan takes hold; never the zero time.
	EffectiveAt time.Time
}

// SubscriptionCancelled says a subscription was cancelled — by the subscriber, the merchant, or the
// provider.
//
// Do not revoke access on this event without reading Timing. That is the one mistake this event's
// shape exists to prevent. A cancellation [TimingAtPeriodEnd] leaves a subscriber owed everything they
// paid for up to EffectiveAt, and cutting them off on the day they clicked cancel takes back time they
// bought. A cancellation [TimingImmediate] owes nothing from now — which is what a provider sends when
// it ends a subscription for fraud, and treating THAT one as "at period end" keeps serving somebody
// who was cut off on purpose.
//
// Status is normally [StatusCancelled], but a provider that keeps a deferred cancellation ACTIVE until
// the date arrives reports it that way, and the adapter does not overwrite it. The status is what the
// provider says; the timing is what to act on.
type SubscriptionCancelled struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is its state as of this event, as the provider reported it.
	Status SubscriptionStatus
	// Timing is whether it ends now or when the paid period runs out.
	Timing EffectiveTiming
	// EffectiveAt is when access actually ends — the date to write down; never the zero time.
	EffectiveAt time.Time
	// Reason is the provider's or subscriber's stated reason, or empty.
	Reason string
}

// EndsAtPeriodEnd reports whether the subscriber is still owed access until EffectiveAt.
func (e SubscriptionCancelled) EndsAtPeriodEnd() bool { return e.Timing == TimingAtPeriodEnd }

// SubscriptionExpired says a subscription reached the end of its term and did not renew.
//
// Separate from [SubscriptionCancelled] because nobody decided it. A cancellation is somebody's
// choice, arrives ahead of the date, and may still be reversible; an expiry is the date arriving. The
// two also differ in what a consumer should offer next — win-back for the one, a renewal prompt for
// the other.
//
// Terminal for the entitlement: unlike [PaymentFailed], no retry is coming.
type SubscriptionExpired struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is its state as of this event, normally [StatusExpired].
	Status SubscriptionStatus
	// ExpiredAt is when the term ran out; never the zero time.
	ExpiredAt time.Time
}

// DunningExhausted says the provider has finished retrying a failed renewal and is not going to try
// again. Terminal.
//
// This is the event that separates "act" from "wait", and it is why [PaymentFailed] does not try to
// carry both. A subscriber whose card failed once will very often be charged successfully on the next
// attempt three days later; revoking their access in the meantime is a support ticket the provider was
// about to make unnecessary. When the retries are actually done, THIS arrives, and now revoking is
// correct.
//
// Status is what the provider left the subscription in — usually [StatusExpired] or [StatusCancelled],
// and providers differ on which. Both mean the same thing here: the money is not coming.
type DunningExhausted struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is the state the provider left it in.
	Status SubscriptionStatus
	// Amount is what was never collected, or nil when the provider reported none.
	Amount *Money
	// Attempts is how many attempts were made, or nil when the provider did not say.
	Attempts *int
	// LastPaymentRef is the provider's handle for the final failed attempt, or empty.
	LastPaymentRef string
	// Reason is free text from the provider, for a human reading a log.
	Reason string
}

// TrialStarted says a free trial began. Access is owed; no money has moved.
//
// Optional in practice — a provider that reports a trial only through [SubscriptionCreated] carrying
// [StatusTrialing] never emits this, and a consumer that handles the status correctly needs nothing
// more. It is modelled because a provider that DOES send a distinct trial event would otherwise be
// forced into [UnknownEvent], which is a worse answer than a small struct.
type TrialStarted struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// TrialEndsAt is when the trial ends and billing begins; never the zero time.
	TrialEndsAt time.Time
	// Plan is the plan being trialled, or nil when the provider named none.
	Plan *Plan
}

// TrialEnding says a trial is about to end and the first real charge is coming.
//
// A warning, not a state change: nothing about the subscription has moved, and a consumer that acts on
// it at all acts by telling the subscriber. Several jurisdictions require exactly that notice before a
// trial converts, which is the reason this is modelled rather than dropped as noise.
//
// TrialEndsAt is the date to put in the message. Amount is what will be charged, where the provider
// said so.
type TrialEnding struct {
	EventHeader
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// TrialEndsAt is when the trial ends and billing begins; never the zero time.
	TrialEndsAt time.Time
	// Amount is what will be charged then, or nil when the provider did not say.
	Amount *Money
}

// Refunded says money went back to the buyer, and this time it has actually landed.
//
// Distinct from [RefundReceipt], which is what the refund CALL returned: a receipt says the provider
// accepted the instruction, this says the movement completed. For a card scheme those can be days
// apart, and a refund can still fail in between. A ledger keys on this.
//
// It also arrives for refunds this library never asked for — one issued from the provider's own
// dashboard, or automatically inside a dispute window — which is why RefundRef is the identity and not
// something a consumer is assumed to already hold.
type Refunded struct {
	EventHeader
	// RefundRef is the provider's handle for the refund; never blank.
	RefundRef string
	// PaymentRef is the payment it reverses, or empty when the provider did not name one.
	PaymentRef string
	// Amount is what went back, which for a partial refund is not the payment's amount.
	Amount *Money
	// MerchantReference is your own identifier for the original payment, or empty.
	MerchantReference string
	// Reason is the stated reason, or empty.
	Reason string
}

// ChargebackOpened says a buyer disputed a payment with their bank, and the money has been taken back
// pending the outcome.
//
// An AUDIT fact. It says nothing about the subscription's status and must not be turned into one: a
// chargeback can be reversed ([ChargebackReversed]), and a consumer that cancelled a subscription on
// this event has no clean way back. If the provider decides the subscription should end, it says so
// with a [SubscriptionCancelled]; act on that.
//
// It is also the one event nobody triggered from the merchant's side — it arrives days or months after
// the payment, initiated by the scheme, and the payment it names may be long since fulfilled.
type ChargebackOpened struct {
	EventHeader
	// PaymentRef is the payment being disputed; never blank.
	PaymentRef string
	// ChargebackRef is the provider's handle for the dispute itself, or empty.
	ChargebackRef string
	// Amount is what was taken back, which need not be the payment's full amount.
	Amount *Money
	// ReasonCode is the scheme's reason code; branch on this, never on Reason.
	ReasonCode string
	// Reason is free text, for a human reading a log.
	Reason string
	// MerchantReference is your own identifier for the payment, or empty.
	MerchantReference string
}

// ChargebackReversed says a dispute was decided in the merchant's favour and the money came back.
//
// The other half of [ChargebackOpened], and the reason that one must not be acted on as a state
// change. Both are audit facts; between them the money left and returned, and a consumer's ledger is
// the only place that difference belongs.
//
// It may arrive without this library ever having seen the corresponding ChargebackOpened — a dispute
// opened before an integration went live, or an event lost while an endpoint was down. Handle it on
// its own terms rather than assuming a prior record exists.
type ChargebackReversed struct {
	EventHeader
	// PaymentRef is the payment the dispute was about; never blank.
	PaymentRef string
	// ChargebackRef is the provider's handle for the dispute being reversed, or empty.
	ChargebackRef string
	// Amount is what came back.
	Amount *Money
	// Reason is free text, for a human reading a log.
	Reason string
	// MerchantReference is your own identifier for the payment, or empty.
	MerchantReference string
}

// UnknownEvent is a webhook that authenticated but says something this SPI has no event for.
//
// The alternative designs are both worse. Refusing would reject a request the provider will then retry
// for days, on a signature that was perfectly valid. Mapping it to the nearest-looking event would put
// a guess into a consumer's ledger. This says exactly what is true: the provider is telling us
// something, it is genuinely from them, and we do not know what it means.
//
// ProviderEventType is the provider's own type string where the payload carried one, which is what
// makes a monitoring alert actionable — "agentaos sent invoice.payment_failed 40 times today" is a
// work item, "40 unknown events" is not. The payload itself is on [EventHeader.RawPayload], as it is
// for every event.
//
// Still acknowledge it. [EventHeader.Acknowledgement] carries the body the provider expects, and
// refusing to acknowledge an event we merely do not model would stall the provider's whole queue for
// this endpoint.
type UnknownEvent struct {
	EventHeader
	// ProviderEventType is the provider's own type string, or empty when the payload carried none.
	ProviderEventType string
}

// The seal. Each variant claims membership explicitly rather than inheriting it from the embedded
// header, so [EventHeader] itself — which every adapter builds and passes around bare — is not
// silently an [Event].
func (CheckoutCompleted) paymentEvent()       {}
func (PaymentSucceeded) paymentEvent()        {}
func (PaymentFailed) paymentEvent()           {}
func (SubscriptionCreated) paymentEvent()     {}
func (SubscriptionRenewed) paymentEvent()     {}
func (SubscriptionPlanChanged) paymentEvent() {}
func (SubscriptionCancelled) paymentEvent()   {}
func (SubscriptionExpired) paymentEvent()     {}
func (DunningExhausted) paymentEvent()        {}
func (TrialStarted) paymentEvent()            {}
func (TrialEnding) paymentEvent()             {}
func (Refunded) paymentEvent()                {}
func (ChargebackOpened) paymentEvent()        {}
func (ChargebackReversed) paymentEvent()      {}
func (UnknownEvent) paymentEvent()            {}
