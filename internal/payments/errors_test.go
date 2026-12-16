package payments

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// Compile-time checks that each concrete refusal satisfies the Error interface, alongside the
// runtime errors.As checks each test below also performs.
var (
	_ Error = (*UnsupportedCapabilityError)(nil)
	_ Error = (*DeclinedError)(nil)
	_ Error = (*ProviderError)(nil)
	_ Error = (*WebhookVerificationError)(nil)
)

func TestUnsupportedCapabilityError(t *testing.T) {
	tests := []struct {
		name           string
		err            *UnsupportedCapabilityError
		wantMessage    string
		wantProviderID string
	}{
		{
			"refund not declared",
			&UnsupportedCapabilityError{Provider: "agentaos", Capability: CapabilityRefund},
			`provider "agentaos" does not support REFUND`,
			"agentaos",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.wantMessage {
				t.Errorf("Error() = %q, want %q", got, tt.wantMessage)
			}
			if got := tt.err.ProviderID(); got != tt.wantProviderID {
				t.Errorf("ProviderID() = %q, want %q", got, tt.wantProviderID)
			}

			wrapped := fmt.Errorf("wrapped: %w", tt.err)
			var got *UnsupportedCapabilityError
			if !errors.As(wrapped, &got) {
				t.Fatalf("errors.As(wrapped, &got) = false, want true")
			}
			if got != tt.err {
				t.Errorf("errors.As recovered %v, want %v", got, tt.err)
			}

			var spiErr Error
			if !errors.As(tt.err, &spiErr) {
				t.Errorf("errors.As(err, &Error) = false, want true")
			}
		})
	}
}

func TestDeclinedError(t *testing.T) {
	tests := []struct {
		name           string
		err            *DeclinedError
		wantMessage    string
		wantProviderID string
	}{
		{
			"card declined",
			&DeclinedError{Message: "the card was declined", Provider: "bankart", DeclineCode: "insufficient_funds"},
			"the card was declined",
			"bankart",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.wantMessage {
				t.Errorf("Error() = %q, want %q", got, tt.wantMessage)
			}
			if got := tt.err.ProviderID(); got != tt.wantProviderID {
				t.Errorf("ProviderID() = %q, want %q", got, tt.wantProviderID)
			}

			wrapped := fmt.Errorf("wrapped: %w", tt.err)
			var got *DeclinedError
			if !errors.As(wrapped, &got) {
				t.Fatalf("errors.As(wrapped, &got) = false, want true")
			}
			if got != tt.err {
				t.Errorf("errors.As recovered %v, want %v", got, tt.err)
			}

			var spiErr Error
			if !errors.As(tt.err, &spiErr) {
				t.Errorf("errors.As(err, &Error) = false, want true")
			}
		})
	}
}

func TestProviderError(t *testing.T) {
	tests := []struct {
		name               string
		err                *ProviderError
		wantMessage        string
		wantProviderID     string
		wantOutcomeUnknown bool
	}{
		{
			"stated refusal, outcome known",
			&ProviderError{Message: "bad request", Provider: "agentaos", Code: "400", Unknown: false},
			"bad request", "agentaos", false,
		},
		{
			"timeout, outcome unknown",
			&ProviderError{Message: "timed out waiting for a response", Provider: "bankart", Unknown: true, Cause: context.DeadlineExceeded},
			"timed out waiting for a response", "bankart", true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.wantMessage {
				t.Errorf("Error() = %q, want %q", got, tt.wantMessage)
			}
			if got := tt.err.ProviderID(); got != tt.wantProviderID {
				t.Errorf("ProviderID() = %q, want %q", got, tt.wantProviderID)
			}
			if got := tt.err.OutcomeUnknown(); got != tt.wantOutcomeUnknown {
				t.Errorf("OutcomeUnknown() = %v, want %v", got, tt.wantOutcomeUnknown)
			}
			if got := tt.err.Unwrap(); got != tt.err.Cause {
				t.Errorf("Unwrap() = %v, want %v", got, tt.err.Cause)
			}

			wrapped := fmt.Errorf("wrapped: %w", tt.err)
			var got *ProviderError
			if !errors.As(wrapped, &got) {
				t.Fatalf("errors.As(wrapped, &got) = false, want true")
			}
			if got != tt.err {
				t.Errorf("errors.As recovered %v, want %v", got, tt.err)
			}

			var spiErr Error
			if !errors.As(tt.err, &spiErr) {
				t.Errorf("errors.As(err, &Error) = false, want true")
			}
		})
	}
}

// TestProviderError_Unwrap is the reason Unwrap exists at all: a caller must be able to test for
// the transport failure underneath without ProviderError enumerating what it might be wrapping.
func TestProviderError_Unwrap(t *testing.T) {
	err := &ProviderError{Message: "timed out waiting for a response", Provider: "agentaos", Unknown: true, Cause: context.DeadlineExceeded}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("errors.Is(err, context.DeadlineExceeded) = false, want true")
	}
}

func TestWebhookVerificationError(t *testing.T) {
	tests := []struct {
		name           string
		err            *WebhookVerificationError
		wantMessage    string
		wantProviderID string
		wantReason     string
	}{
		{
			"missing signature header",
			&WebhookVerificationError{Message: "no signature header was present", Provider: "bankart", ReasonCode: "missing_signature"},
			"no signature header was present", "bankart", "missing_signature",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.wantMessage {
				t.Errorf("Error() = %q, want %q", got, tt.wantMessage)
			}
			if got := tt.err.ProviderID(); got != tt.wantProviderID {
				t.Errorf("ProviderID() = %q, want %q", got, tt.wantProviderID)
			}
			if got := tt.err.Reason(); got != tt.wantReason {
				t.Errorf("Reason() = %q, want %q", got, tt.wantReason)
			}

			wrapped := fmt.Errorf("wrapped: %w", tt.err)
			var got *WebhookVerificationError
			if !errors.As(wrapped, &got) {
				t.Fatalf("errors.As(wrapped, &got) = false, want true")
			}
			if got != tt.err {
				t.Errorf("errors.As recovered %v, want %v", got, tt.err)
			}

			var spiErr Error
			if !errors.As(tt.err, &spiErr) {
				t.Errorf("errors.As(err, &Error) = false, want true")
			}
		})
	}
}
