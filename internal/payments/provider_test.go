package payments

import (
	"context"
	"testing"
)

// stubProvider is a minimal Provider whose five operations return zero values, so a test can
// declare an arbitrary capability set without any of the operations having to do real work.
type stubProvider struct {
	id           string
	capabilities []Capability
}

var _ Provider = stubProvider{}

func (p stubProvider) ID() string                 { return p.id }
func (p stubProvider) Capabilities() []Capability { return p.capabilities }
func (p stubProvider) StartCheckout(context.Context, PaymentIntent) (RedirectTarget, error) {
	return RedirectTarget{}, nil
}
func (p stubProvider) HandleWebhook(context.Context, InboundWebhook) (Event, error) {
	return nil, nil
}
func (p stubProvider) Reconcile(context.Context, string) (SubscriptionSnapshot, error) {
	return SubscriptionSnapshot{}, nil
}
func (p stubProvider) CancelSubscription(context.Context, string, bool) (SubscriptionSnapshot, error) {
	return SubscriptionSnapshot{}, nil
}
func (p stubProvider) Refund(context.Context, RefundRequest) (RefundReceipt, error) {
	return RefundReceipt{}, nil
}

func TestSupports(t *testing.T) {
	tests := []struct {
		name         string
		capabilities []Capability
		check        Capability
		want         bool
	}{
		{"declared capability is found", []Capability{CapabilityRefund, CapabilityReconcile}, CapabilityRefund, true},
		{"undeclared capability is not found", []Capability{CapabilityRefund}, CapabilityReconcile, false},
		{"provider declaring none", nil, CapabilityRefund, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := stubProvider{id: "stub", capabilities: tt.capabilities}
			if got := Supports(p, tt.check); got != tt.want {
				t.Errorf("Supports() = %v, want %v", got, tt.want)
			}
		})
	}
}
