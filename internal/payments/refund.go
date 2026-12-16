package payments

import (
	"errors"
	"fmt"
	"time"
)

// ErrInvalidRefund is the class of every refusal [RefundRequest.Validate] and [RefundReceipt.Validate]
// state.
var ErrInvalidRefund = errors.New("invalid refund")

// RefundRequest asks to give money back, in whole or in part.
//
// Amount is nil for a full refund and set for a partial one. Nil rather than "the whole amount"
// spelled out, because a caller that has to state the total is a caller that can state the wrong
// total — the provider knows what was charged, including the reconciliation restatements that make
// its figure differ from the one on the order.
//
// MerchantReference is the caller's own identifier for THIS refund, not for the original payment.
// Where a provider accepts one it becomes the idempotency handle: the same reference sent twice is one
// refund, which is what stands between a retried request and a buyer paid back twice.
type RefundRequest struct {
	// PaymentRef is the provider's handle for the payment being refunded; never blank.
	PaymentRef string
	// Amount is how much to give back, or nil to refund everything.
	Amount *Money
	// MerchantReference is the caller's own identifier for this refund, or empty.
	MerchantReference string
	// Reason is free text for the provider's records and the buyer's statement, or empty.
	Reason string
}

// FullRefund gives all of it back.
func FullRefund(paymentRef string) RefundRequest {
	return RefundRequest{PaymentRef: paymentRef}
}

// PartialRefund gives part of it back.
func PartialRefund(paymentRef string, amount Money) RefundRequest {
	return RefundRequest{PaymentRef: paymentRef, Amount: &amount}
}

// WithMerchantReference is this request under the caller's own idempotency handle.
func (r RefundRequest) WithMerchantReference(merchantReference string) RefundRequest {
	r.MerchantReference = merchantReference
	return r
}

// WithReason is this request with a stated reason.
func (r RefundRequest) WithReason(reason string) RefundRequest {
	r.Reason = reason
	return r
}

// IsFull reports whether no amount was named, meaning the whole payment.
func (r RefundRequest) IsFull() bool { return r.Amount == nil }

// PartialAmount is the partial amount and whether one was named.
func (r RefundRequest) PartialAmount() (Money, bool) {
	if r.Amount == nil {
		return Money{}, false
	}
	return *r.Amount, true
}

// Validate reports whether this request names a payment.
func (r RefundRequest) Validate() error {
	if isBlank(r.PaymentRef) {
		return fmt.Errorf("%w: paymentRef must not be blank", ErrInvalidRefund)
	}
	if r.Amount != nil {
		if err := r.Amount.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRefund, err)
		}
	}
	return nil
}

// RefundReceipt is what came back from [Provider.Refund].
//
// Accepted is not settled. Pending is true when the provider has taken the refund but not yet moved
// the money, which for a card scheme is the normal case and can take days. A consumer that marks an
// order refunded on this alone is right eventually and wrong in the meantime; the [Refunded] event is
// what says it landed.
type RefundReceipt struct {
	// RefundRef is the provider's handle for the refund itself, distinct from the payment's; never
	// blank.
	RefundRef string
	// PaymentRef is the payment that was refunded.
	PaymentRef string
	// Amount is what was actually refunded, which for a full refund may differ from the order total.
	Amount *Money
	// Pending is true when the provider accepted the refund but has not settled it.
	Pending bool
	// AcceptedAt is when the provider accepted it.
	AcceptedAt time.Time
}

// Validate reports whether this receipt names a refund and when it was accepted.
func (r RefundReceipt) Validate() error {
	if isBlank(r.RefundRef) {
		return fmt.Errorf("%w: refundRef must not be blank", ErrInvalidRefund)
	}
	if r.AcceptedAt.IsZero() {
		return fmt.Errorf("%w: acceptedAt must be set", ErrInvalidRefund)
	}
	return nil
}
