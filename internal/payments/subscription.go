package payments

import (
	"errors"
	"fmt"
	"time"
)

// SubscriptionStatus is a subscription's state, in one vocabulary regardless of which provider
// reported it.
//
// This is the value a consumer gates access on, so each adapter documents its own mapping from the
// provider's spelling — see the payments spec — and none of them invents a value.
//
// [StatusUnknown] is the one addition to the seven states a consumer asked for, and it exists so an
// unrecognised provider status has somewhere to land that is not a wrong answer. A provider adding a
// status is a thing that happens; mapping it to the nearest neighbour would silently grant or revoke
// access on a guess, and refusing to parse would drop a webhook that has already been acknowledged. A
// consumer meeting StatusUnknown should leave its own state alone and alert.
type SubscriptionStatus string

// The eight states. The string value of each is the Java enum constant's own name.
const (
	// StatusActive is paid and current.
	StatusActive SubscriptionStatus = "ACTIVE"
	// StatusTrialing is inside a free trial; no money has changed hands yet, but access is owed.
	StatusTrialing SubscriptionStatus = "TRIALING"
	// StatusPastDue means a renewal payment failed and the provider is still retrying. Access is a
	// product decision.
	StatusPastDue SubscriptionStatus = "PAST_DUE"
	// StatusCancelled is ended by somebody's decision — the subscriber's, the merchant's, or the
	// provider's.
	StatusCancelled SubscriptionStatus = "CANCELLED"
	// StatusExpired is ended by reaching its term without renewing, or by exhausted retries.
	StatusExpired SubscriptionStatus = "EXPIRED"
	// StatusPaused is suspended and resumable; billing is stopped, the subscription is not over.
	StatusPaused SubscriptionStatus = "PAUSED"
	// StatusIncomplete is created but never successfully paid for the first time.
	StatusIncomplete SubscriptionStatus = "INCOMPLETE"
	// StatusUnknown means the provider reported a status this SPI does not model. Act on nothing;
	// alert somebody.
	StatusUnknown SubscriptionStatus = "UNKNOWN"
)

// EffectiveTiming is when a cancellation or a plan change actually takes hold.
//
// The distinction is the whole reason a cancellation event carries a date at all. A subscriber who
// cancels [TimingAtPeriodEnd] has paid for time they have not used yet and is owed access until the
// date on the event; one cancelled [TimingImmediate] is owed nothing from now. A consumer that treated
// both as "revoke now" would take away access somebody paid for, and one that treated both as "revoke
// later" would keep serving somebody who was cut off for fraud.
type EffectiveTiming string

const (
	// TimingImmediate is in force now. The date on the event is the moment it happened.
	TimingImmediate EffectiveTiming = "IMMEDIATE"
	// TimingAtPeriodEnd is in force when the current paid period ends. The date on the event is that
	// period's end.
	TimingAtPeriodEnd EffectiveTiming = "AT_PERIOD_END"
)

// ErrInvalidSnapshot is the class of every refusal [SubscriptionSnapshot.Validate] states.
var ErrInvalidSnapshot = errors.New("invalid subscription snapshot")

// SubscriptionSnapshot is a subscription as the provider sees it right now, from [Provider.Reconcile].
//
// This exists because webhooks are not a complete history. A provider that documents three events and
// fires eight, or a merchant whose endpoint was down for an afternoon, leaves a consumer's own record
// wrong in a way no amount of careful event handling fixes. Polling this on a schedule — and after any
// event that arrives out of order — is how a licence gate stays correct without trusting delivery.
//
// ObservedAt is what makes two snapshots comparable and is set by the ADAPTER at the moment the
// provider answered, not by the caller. A consumer holding a newer snapshot should ignore an older
// one, which is also the answer to a reconcile racing a webhook.
type SubscriptionSnapshot struct {
	// SubscriptionRef is the provider's identifier for the subscription; never blank.
	SubscriptionRef string
	// Status is its state now.
	Status SubscriptionStatus
	// Plan is the plan it is on, or nil when the provider did not name one.
	Plan *Plan
	// Amount is the per-cycle price, or nil when the provider did not report one.
	Amount *Money
	// CurrentPeriodEnd is when the paid period ends — what a licence gate writes down — or the zero
	// time before the first cycle has booked.
	CurrentPeriodEnd time.Time
	// CancelAtPeriodEnd is true when a cancellation is scheduled but has not taken hold.
	CancelAtPeriodEnd bool
	// EffectiveCancelDate is when a scheduled or completed cancellation takes or took effect, else
	// the zero time.
	EffectiveCancelDate time.Time
	// TrialEndsAt is when a trial ends, or the zero time when there is none.
	TrialEndsAt time.Time
	// CustomerRef is the provider's identifier for the subscriber, or empty.
	CustomerRef string
	// ObservedAt is when the provider answered; never the zero time.
	ObservedAt time.Time
}

// ActiveUntil is what a licence gate would write down, and whether the provider has told us.
func (s SubscriptionSnapshot) ActiveUntil() (time.Time, bool) {
	return s.CurrentPeriodEnd, !s.CurrentPeriodEnd.IsZero()
}

// Validate reports whether this snapshot names a subscription and says when it was observed.
func (s SubscriptionSnapshot) Validate() error {
	if isBlank(s.SubscriptionRef) {
		return fmt.Errorf("%w: subscriptionRef must not be blank", ErrInvalidSnapshot)
	}
	if s.Status == "" {
		return fmt.Errorf("%w: status must be set", ErrInvalidSnapshot)
	}
	if s.ObservedAt.IsZero() {
		return fmt.Errorf("%w: observedAt must be set", ErrInvalidSnapshot)
	}
	return nil
}
