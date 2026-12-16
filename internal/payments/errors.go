package payments

import "fmt"

// Error is the interface every failure this SPI raises satisfies, whichever provider raised it.
//
// It is the Go rendering of PaymentException, and it exists for the same reason: a caller holding a
// [Provider] can test one type and be sure nothing provider-shaped escaped. Where Java writes
// catch (PaymentException e), Go writes
//
//	var failure payments.Error
//	if errors.As(err, &failure) { … }
//
// What the concrete types carry is the distinction a caller can actually act on: tell the buyer
// ([DeclinedError]), fix the call or ask what happened ([ProviderError]), refuse to trust the request
// ([WebhookVerificationError]), or check [Provider.Capabilities] first ([UnsupportedCapabilityError]).
//
// The unexported method is what closes the family. An adapter cannot add a fifth kind of refusal
// without adding it here, which is the same promise Java's sealed hierarchy makes.
type Error interface {
	error
	// ProviderID names the adapter that raised this, matching [Provider.ID].
	ProviderID() string
	paymentError()
}

// UnsupportedCapabilityError says an operation was called on a provider that does not declare the
// capability it needs.
//
// Part of this package's error family rather than a bare sentinel on purpose: a caller that funnels
// its payment work through errors.As on [Error] — which is the arrangement this family exists to make
// possible — would otherwise have exactly one refusal escape it, and would meet it in production
// rather than in a test.
//
// Reaching this is a programming error and not a runtime condition to handle: call [Supports] first.
type UnsupportedCapabilityError struct {
	// Provider is the adapter that refused, matching [Provider.ID].
	Provider string
	// Capability is the one that was needed and not declared.
	Capability Capability
}

func (e *UnsupportedCapabilityError) Error() string {
	return fmt.Sprintf("provider %q does not support %s", e.Provider, e.Capability)
}

// ProviderID names the adapter that raised this.
func (e *UnsupportedCapabilityError) ProviderID() string { return e.Provider }

func (e *UnsupportedCapabilityError) paymentError() {}

// DeclinedError says the instrument said no. A business outcome, not an integration fault.
//
// Distinct from [ProviderError] because the audience differs: a decline is something to tell the
// BUYER ("your card was declined, try another"), while a provider failure is something to tell an
// operator. Retrying a decline unchanged achieves nothing and, on a card scheme, retrying it
// repeatedly is how an account attracts attention.
type DeclinedError struct {
	// Message is the provider's own words, for a human.
	Message string
	// Provider is the adapter that raised this, matching [Provider.ID].
	Provider string
	// DeclineCode is the provider's own code where it published one, and it is what logic should
	// branch on. Decline MESSAGES are free text that providers reserve the right to reword.
	DeclineCode string
}

func (e *DeclinedError) Error() string { return e.Message }

// ProviderID names the adapter that raised this.
func (e *DeclinedError) ProviderID() string { return e.Provider }

func (e *DeclinedError) paymentError() {}

// ProviderError says the provider or the transport failed: the request was refused, malformed,
// unauthorised, rate-limited, or never answered at all.
//
// [ProviderError.OutcomeUnknown] is the field that matters. A timeout is not a failure — it is an
// absence of news, and the payment may well have gone through. Retrying a payment whose outcome is
// unknown is how a buyer is charged twice; the recovery is a status lookup or a [Provider.Reconcile],
// keyed on the caller's own merchant reference. A refusal the provider actually stated
// (OutcomeUnknown false) did not move money and is safe to correct and retry.
//
// Code is the provider's own error code where it published one, and is what logic should branch on —
// Bankart's docs are explicit that errorMessage may be reworded at any time, and AgentaOS's error
// body carries free text too.
type ProviderError struct {
	// Message is what happened, in the provider's words where it gave any.
	Message string
	// Provider is the adapter that raised this, matching [Provider.ID].
	Provider string
	// Code is the provider's own error code, or empty when it published none.
	Code string
	// Unknown is true when the request may have been processed despite the failure.
	Unknown bool
	// Cause is the underlying failure, for errors.Is and errors.As.
	Cause error
}

func (e *ProviderError) Error() string { return e.Message }

// ProviderID names the adapter that raised this.
func (e *ProviderError) ProviderID() string { return e.Provider }

// Unwrap exposes the transport failure underneath, so a caller can test for context.DeadlineExceeded
// without this type having to enumerate what it might be wrapping.
func (e *ProviderError) Unwrap() error { return e.Cause }

// OutcomeUnknown reports whether the request may have been processed despite the failure — a timeout,
// a dropped connection, a cancelled context. Recover by asking, never by repeating.
func (e *ProviderError) OutcomeUnknown() bool { return e.Unknown }

func (e *ProviderError) paymentError() {}

// WebhookVerificationError says an inbound webhook did not authenticate: no signature, a signature
// that did not match, or a timestamp outside the accepted window.
//
// Treat as hostile input, not as a transient fault. Nothing in the payload may be read, let alone
// acted on — an unverifiable webhook is indistinguishable from an attacker asserting that a payment
// succeeded. Answer the request with a non-2xx and change no state.
type WebhookVerificationError struct {
	// Message is the refusal in full, for a log line.
	Message string
	// Provider is the adapter that raised this, matching [Provider.ID].
	Provider string
	// ReasonCode is the machine-readable half of [WebhookVerificationError.Reason].
	ReasonCode string
}

func (e *WebhookVerificationError) Error() string { return e.Message }

// ProviderID names the adapter that raised this.
func (e *WebhookVerificationError) ProviderID() string { return e.Provider }

// Reason says WHICH component failed, and exists for one reason: at least one gateway has shipped a
// release that mis-formatted its own callbacks for some connector configurations. An operator staring
// at "signature did not match" cannot tell that from an attack; one reading "the Date header is 4 000s
// from now" or "no X-Signature header was present" can. It never softens the refusal — an unverified
// payload is refused with a precise reason, not accepted with a warning.
func (e *WebhookVerificationError) Reason() string { return e.ReasonCode }

func (e *WebhookVerificationError) paymentError() {}
