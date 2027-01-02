package agentaos

import (
	"strings"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// SubscriptionStatusToSPI is AgentaOS's subscription status, in this SPI's vocabulary.
//
// AgentaOS mirrors Stripe's status verbatim — types.ts says so — so this table is really a reading of
// Stripe's subscription lifecycle:
//
//	incomplete          INCOMPLETE  created, first charge not landed
//	incomplete_expired  EXPIRED     the first charge never landed and the window closed
//	trialing            TRIALING    access owed, nothing charged
//	active              ACTIVE      paid and current
//	past_due            PAST_DUE    a renewal failed, retries continue
//	canceled            CANCELLED   ended by a decision — note the single-l American wire spelling
//	unpaid              EXPIRED     the END of dunning: retries are done and the invoice was never
//	                                paid. Not CANCELLED, because nobody decided anything — the term
//	                                simply ran out unpaid, which is exactly what EXPIRED means here
//	paused              PAUSED      stopped and resumable
//	anything else       UNKNOWN     a status added since this was written; act on nothing, alert
//
// An empty or unrecognised status is [payments.StatusUnknown] rather than a guess.
func SubscriptionStatusToSPI(rawStatus string) payments.SubscriptionStatus {
	switch strings.ToLower(strings.TrimSpace(rawStatus)) {
	case "incomplete":
		return payments.StatusIncomplete
	case "incomplete_expired":
		return payments.StatusExpired
	case "trialing":
		return payments.StatusTrialing
	case "active":
		return payments.StatusActive
	case "past_due":
		return payments.StatusPastDue
	case "canceled":
		return payments.StatusCancelled
	case "unpaid":
		return payments.StatusExpired
	case "paused":
		return payments.StatusPaused
	default:
		return payments.StatusUnknown
	}
}

// DunningIsOver reports whether a subscription.payment_failed carrying this status means the retries
// are over.
//
// This decides between two SPI events that call for opposite actions. A failure that leaves the
// subscription past_due is one attempt of several and must not revoke anybody's access; one that
// leaves it unpaid or canceled is the end of the road, and a consumer that waits for a further event
// will wait forever, because there is no further event.
//
// The payload's own status is the only signal available — AgentaOS sends no attempt counter and no
// "final attempt" flag — and it is a good one, since Stripe moves a subscription out of past_due
// precisely when its dunning settings say to give up.
//
// It is defined over the SPI value rather than the wire one, so it is true for anything mapping to
// EXPIRED or CANCELLED: unpaid, canceled and incomplete_expired.
//
// Provisional: types.ts calls the field "Stripe subscription status, mirrored verbatim" but states
// nothing about which statuses mean retries have stopped; unpaid and canceled are read as terminal
// from Stripe's own dunning model, not from anything in packages/pay/src.
func DunningIsOver(rawStatus string) bool {
	status := SubscriptionStatusToSPI(rawStatus)
	return status == payments.StatusExpired || status == payments.StatusCancelled
}
