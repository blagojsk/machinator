package payments

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
)

// PeriodUnit is the unit of a [Recurrence]'s billing period.
type PeriodUnit string

// The four units. The string value of each is the Java enum constant's own name.
const (
	PeriodDay   PeriodUnit = "DAY"
	PeriodWeek  PeriodUnit = "WEEK"
	PeriodMonth PeriodUnit = "MONTH"
	PeriodYear  PeriodUnit = "YEAR"
)

// ErrInvalidIntent is the class of every refusal [PaymentIntent.Validate] states.
var ErrInvalidIntent = errors.New("invalid payment intent")

// ErrInvalidRecurrence is the class of every refusal [Recurrence.Validate] states.
var ErrInvalidRecurrence = errors.New("invalid recurrence")

// ErrInvalidPlan is the class of every refusal [Plan.Validate] states.
var ErrInvalidPlan = errors.New("invalid plan")

// Recurrence is how often a recurring checkout should bill, for a provider that has no plan catalogue
// to name.
//
// The two providers modelled here take opposite routes to the same subscription, which is why
// [PaymentIntent] carries both this and a PlanRef:
//
//   - Bankart has no plans. A subscription is a schedule attached to a registered instrument, and the
//     cadence travels on the request as periodLength + periodUnit. It needs THIS.
//   - AgentaOS has no cadence on a checkout. A subscription is created by a buyer paying a payment
//     link that already carries billingInterval, so the cadence is a property of the plan. It needs a
//     PlanRef, and reads a Recurrence only far enough to check it agrees with the link.
//
// An adapter given neither, for a checkout it can only serve as recurring, refuses by name rather
// than quietly selling a one-off.
type Recurrence struct {
	// PeriodLength is how many Units one billing period lasts; must be positive.
	PeriodLength int
	// Unit is the period's unit.
	Unit PeriodUnit
	// StartAt is when the first period begins, or the zero time for "as soon as the instrument is
	// registered".
	StartAt time.Time
	// TrialDays is a free-trial length in days, or zero for no trial.
	TrialDays int
}

// Monthly bills once a month, starting as soon as the provider can.
func Monthly() Recurrence { return Recurrence{PeriodLength: 1, Unit: PeriodMonth} }

// Yearly bills once a year, starting as soon as the provider can.
func Yearly() Recurrence { return Recurrence{PeriodLength: 1, Unit: PeriodYear} }

// Every bills once per periodLength units.
func Every(periodLength int, unit PeriodUnit) Recurrence {
	return Recurrence{PeriodLength: periodLength, Unit: unit}
}

// StartingAt is this cadence with its first period beginning at startAt.
func (r Recurrence) StartingAt(startAt time.Time) Recurrence {
	r.StartAt = startAt
	return r
}

// WithTrialDays is this cadence with a free trial of trialDays before the first charge.
func (r Recurrence) WithTrialDays(trialDays int) Recurrence {
	r.TrialDays = trialDays
	return r
}

// Validate reports whether this cadence could be sent to a provider.
func (r Recurrence) Validate() error {
	if r.Unit == "" {
		return fmt.Errorf("%w: unit must be set", ErrInvalidRecurrence)
	}
	if r.PeriodLength <= 0 {
		return fmt.Errorf("%w: periodLength must be positive, got %d", ErrInvalidRecurrence, r.PeriodLength)
	}
	if r.TrialDays < 0 {
		return fmt.Errorf("%w: trialDays must be positive when set, got %d", ErrInvalidRecurrence, r.TrialDays)
	}
	return nil
}

// Plan is the thing a subscription is a subscription TO, named by the provider's own identifier.
//
// Ref is what [PaymentIntent.PlanRef] would carry to start a checkout for this plan again — an
// AgentaOS payment-link id, for instance. Name is display text and may be empty: a provider that only
// ever knew the id is not going to invent a label, and a consumer that needs one has its own
// catalogue.
//
// There is deliberately no price here. A plan's price at the moment a subscription was created and its
// price today are different facts, and only the events that carry [Money] state which one they mean.
// See [SubscriptionPlanChanged], which carries two plans and no money at all.
type Plan struct {
	// Ref is the provider's identifier for the plan, never blank.
	Ref string
	// Name is display text for the plan, or empty when the provider supplied none.
	Name string
}

// PlanOf is a plan known only by its identifier.
func PlanOf(ref string) Plan { return Plan{Ref: ref} }

// DisplayName is Name when the provider supplied one, otherwise Ref. Never empty for a valid plan.
func (p Plan) DisplayName() string {
	if p.Name == "" {
		return p.Ref
	}
	return p.Name
}

// Validate reports whether this plan names something.
func (p Plan) Validate() error {
	if isBlank(p.Ref) {
		return fmt.Errorf("%w: plan ref must not be blank", ErrInvalidPlan)
	}
	return nil
}

// PaymentIntent is what a caller needs to start a hosted checkout, independent of which [Provider]
// serves it.
//
// MerchantReference is the caller's own order or subscription identifier, and it is the one field that
// matters most: it is what comes back on [CheckoutCompleted.MerchantReference], so reconciling an
// event against an order never needs a provider-specific id, and a webhook that arrives before the
// customer's browser does — which happens, and is not an edge case — is still matchable.
//
// # One-off or recurring
//
// A one-off checkout carries an Amount. A recurring one additionally carries a PlanRef, a Recurrence,
// or both, and which of those an adapter requires is a property of the provider rather than of this
// struct — see [Recurrence] for why the two providers modelled here disagree. Every adapter refuses BY
// NAME (a [ProviderError]) when it is handed a recurring intent it cannot express, rather than
// silently selling a one-off charge.
//
// At least one of Amount and PlanRef must be present: with neither, there is nothing to charge and
// nothing that knows what to charge. That is [PaymentIntent.Validate], which every adapter calls
// before it builds a request — the Go stand-in for the Java record's compact constructor, since a Go
// struct is always constructible.
type PaymentIntent struct {
	// MerchantReference is the caller's own identifier for this purchase; never blank.
	MerchantReference string
	// Amount is what to charge, or nil when PlanRef carries the price.
	Amount *Money
	// PlanRef is the provider's plan/product/link identifier, or empty for a plain amount.
	PlanRef string
	// Recurrence is the billing cadence, or nil for a one-off charge.
	Recurrence *Recurrence
	// Description is what the buyer is paying for, shown on the hosted page where supported.
	Description string
	// SuccessURL is where the buyer's browser lands after paying.
	SuccessURL string
	// CancelURL is where it lands if the buyer abandons the payment.
	CancelURL string
	// ErrorURL is where it lands after a failure; providers without a third URL reuse CancelURL.
	ErrorURL string
	// CallbackURL is where the provider POSTs its webhook for THIS checkout, where supported.
	CallbackURL string
	// Customer is what is known about the buyer, or nil.
	Customer *Customer
	// Metadata is free key/value pairs echoed back on events; may be nil, which means empty.
	Metadata map[string]string
}

// IsRecurring reports whether this intent asks for a subscription rather than a single charge.
func (i PaymentIntent) IsRecurring() bool {
	return i.Recurrence != nil || i.PlanRef != ""
}

// Validate reports whether this intent is one an adapter could act on.
func (i PaymentIntent) Validate() error {
	if isBlank(i.MerchantReference) {
		return fmt.Errorf("%w: merchantReference must not be blank", ErrInvalidIntent)
	}
	if i.Amount == nil && isBlank(i.PlanRef) {
		return fmt.Errorf("%w: a payment intent needs either an amount or a planRef", ErrInvalidIntent)
	}
	if i.Amount != nil {
		if err := i.Amount.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidIntent, err)
		}
	}
	if i.Recurrence != nil {
		if err := i.Recurrence.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidIntent, err)
		}
	}
	return nil
}

// MetadataCopy is the intent's metadata, copied, and never nil.
//
// The copy is what the Java record's Map.copyOf does in its constructor: an adapter that adds its own
// key — AgentaOS carries the merchant reference in metadata — must not be writing into the caller's
// map while it does so.
func (i PaymentIntent) MetadataCopy() map[string]string {
	out := make(map[string]string, len(i.Metadata))
	maps.Copy(out, i.Metadata)
	return out
}

// Customer is the buyer, in the few fields every provider modelled here understands.
//
// Deliberately thin. Bankart's own customer object carries twenty-nine fields, most of them feeding
// the 3-D Secure frictionless flow; AgentaOS carries six. Widening this to the union would put fields
// on the SPI that most adapters must silently drop, which reads at the call site exactly like a field
// that works. A caller who needs Bankart's shipping address builds a Bankart request directly — the
// adapter's own types stay reachable below the SPI, and that is the point of the layering.
//
// Every field is optional to every provider modelled here; an empty one is a fact, not an omission to
// apologise for.
type Customer struct {
	// Reference is the caller's own identifier for this buyer, echoed back where a provider supports
	// it.
	Reference string
	// Email is the buyer's email address.
	Email string
	// Name is the buyer's full name as one string, because the providers disagree on splitting it.
	Name string
	// CountryCode is ISO 3166-1 alpha-2, upper case.
	CountryCode string
	// VATNumber is the buyer's VAT identification number, for a business buyer.
	VATNumber string
}

// CustomerWithEmail is the common case: a buyer known by an email address alone.
func CustomerWithEmail(email string) Customer { return Customer{Email: email} }

// isBlank reports whether text is empty or nothing but whitespace, which is Java's String.isBlank and
// the check every "must not be blank" invariant in this package makes.
func isBlank(text string) bool {
	return strings.TrimSpace(text) == ""
}
