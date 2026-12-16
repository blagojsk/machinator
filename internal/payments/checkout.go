package payments

import (
	"errors"
	"fmt"
)

// ErrInvalidRedirectTarget is the class of every refusal [RedirectTarget.Validate] states.
var ErrInvalidRedirectTarget = errors.New("invalid redirect target")

// RedirectTarget is where to send the buyer for a hosted checkout, and the handle to persist before
// you do.
//
// Persist CheckoutRef against your order BEFORE redirecting. The webhook that decides whether the
// payment happened arrives independently of the buyer's browser and may arrive first; it identifies
// the payment by this reference.
//
// MachinePaymentURL is the same purchase offered to something that is not a browser — an agent paying
// over HTTP 402, which is AgentaOS's x402Url. It is empty for a provider that has no such rail, which
// is why [RedirectTarget.MachinePayment] exists rather than a caller publishing the field as a link
// without checking.
type RedirectTarget struct {
	// RedirectURL is where to send the buyer; never blank.
	RedirectURL string
	// IFrame is true when the page is meant to be embedded rather than navigated to.
	IFrame bool
	// MachinePaymentURL is a non-browser payment entry point, or empty when the provider has none.
	MachinePaymentURL string
	// CheckoutRef is the provider's handle for this checkout — what a retrieve, cancel or later
	// refund keys on, and what the webhook will name.
	CheckoutRef string
}

// RedirectTo is a plain browser redirect from a provider with no machine-payment rail.
func RedirectTo(redirectURL, checkoutRef string) RedirectTarget {
	return RedirectTarget{RedirectURL: redirectURL, CheckoutRef: checkoutRef}
}

// MachinePayment is the machine-payment entry point and whether there is one.
//
// Go's two-value idiom rather than Java's Optional, and for the same purpose: a caller that ignores
// the second value has written down that it does not care, where reading a bare field would look
// identical whether the provider offered a rail or not.
func (t RedirectTarget) MachinePayment() (string, bool) {
	return t.MachinePaymentURL, t.MachinePaymentURL != ""
}

// Validate reports whether this target has somewhere to send the buyer.
func (t RedirectTarget) Validate() error {
	if isBlank(t.RedirectURL) {
		return fmt.Errorf("%w: redirectUrl must not be blank", ErrInvalidRedirectTarget)
	}
	return nil
}
