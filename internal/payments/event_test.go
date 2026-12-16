package payments

import (
	"errors"
	"testing"
	"time"
)

func TestEventHeader_Validate(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name    string
		header  EventHeader
		wantErr bool
	}{
		{"valid", EventHeader{EventID: "evt_1", Provider: "agentaos", OccurredAt: now}, false},
		{"blank event id", EventHeader{Provider: "agentaos", OccurredAt: now}, true},
		{"blank provider", EventHeader{EventID: "evt_1", OccurredAt: now}, true},
		{"zero occurred at", EventHeader{EventID: "evt_1", Provider: "agentaos"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.header.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidEvent) {
					t.Errorf("errors.Is(err, ErrInvalidEvent) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestEventHeader_Header(t *testing.T) {
	h := EventHeader{EventID: "evt_1", Provider: "agentaos", OccurredAt: time.Now()}
	if got := h.Header(); got != h {
		t.Errorf("Header() = %+v, want %+v", got, h)
	}
}

// TestEventHeaderIsNotAnEvent is the "each variant claims membership explicitly" promise in the
// doc comment on Event: the embedded header type itself, which every adapter builds and passes
// around bare, must not satisfy the sealed interface.
func TestEventHeaderIsNotAnEvent(t *testing.T) {
	if _, ok := any(EventHeader{}).(Event); ok {
		t.Error("EventHeader satisfies Event, want it not to")
	}
}

// wantEventVariantCount is the size of the Event family this test asserts against. Add a row to
// TestEventVariants and bump this count in the same change whenever a new variant lands — that
// pairing is what makes an omitted variant a test failure rather than a silent gap.
const wantEventVariantCount = 15

// TestEventVariants exercises every concrete type this package seals into Event: each is
// assignable to the interface (a variant missing its paymentEvent marker fails to compile here)
// and each returns, from Header, exactly the header it was built with.
func TestEventVariants(t *testing.T) {
	now := time.Now()
	newHeader := func(id string) EventHeader {
		return EventHeader{EventID: id, Provider: "agentaos", OccurredAt: now, Acknowledgement: "OK", RawPayload: "{}"}
	}

	tests := []struct {
		name   string
		header EventHeader
		event  Event
	}{
		{"checkout completed", newHeader("checkout-completed"), CheckoutCompleted{EventHeader: newHeader("checkout-completed")}},
		{"payment succeeded", newHeader("payment-succeeded"), PaymentSucceeded{EventHeader: newHeader("payment-succeeded")}},
		{"payment failed", newHeader("payment-failed"), PaymentFailed{EventHeader: newHeader("payment-failed")}},
		{"subscription created", newHeader("subscription-created"), SubscriptionCreated{EventHeader: newHeader("subscription-created")}},
		{"subscription renewed", newHeader("subscription-renewed"), SubscriptionRenewed{EventHeader: newHeader("subscription-renewed")}},
		{"subscription plan changed", newHeader("subscription-plan-changed"), SubscriptionPlanChanged{EventHeader: newHeader("subscription-plan-changed")}},
		{"subscription cancelled", newHeader("subscription-cancelled"), SubscriptionCancelled{EventHeader: newHeader("subscription-cancelled")}},
		{"subscription expired", newHeader("subscription-expired"), SubscriptionExpired{EventHeader: newHeader("subscription-expired")}},
		{"dunning exhausted", newHeader("dunning-exhausted"), DunningExhausted{EventHeader: newHeader("dunning-exhausted")}},
		{"trial started", newHeader("trial-started"), TrialStarted{EventHeader: newHeader("trial-started")}},
		{"trial ending", newHeader("trial-ending"), TrialEnding{EventHeader: newHeader("trial-ending")}},
		{"refunded", newHeader("refunded"), Refunded{EventHeader: newHeader("refunded")}},
		{"chargeback opened", newHeader("chargeback-opened"), ChargebackOpened{EventHeader: newHeader("chargeback-opened")}},
		{"chargeback reversed", newHeader("chargeback-reversed"), ChargebackReversed{EventHeader: newHeader("chargeback-reversed")}},
		{"unknown event", newHeader("unknown-event"), UnknownEvent{EventHeader: newHeader("unknown-event")}},
	}

	if len(tests) != wantEventVariantCount {
		t.Fatalf("table has %d variants, want %d — a variant was added or removed without updating this test", len(tests), wantEventVariantCount)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.event.Header(); got != tt.header {
				t.Errorf("Header() = %+v, want %+v", got, tt.header)
			}
		})
	}
}

func TestCheckoutCompleted_MetadataCopy(t *testing.T) {
	tests := []struct {
		name     string
		metadata map[string]string
	}{
		{"nil metadata", nil},
		{"populated metadata", map[string]string{"orderId": "42"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := CheckoutCompleted{Metadata: tt.metadata}
			got := event.MetadataCopy()
			if got == nil {
				t.Fatal("MetadataCopy() = nil, want a non-nil map")
			}
			if len(got) != len(tt.metadata) {
				t.Errorf("len(MetadataCopy()) = %d, want %d", len(got), len(tt.metadata))
			}
			for k, v := range tt.metadata {
				if got[k] != v {
					t.Errorf("MetadataCopy()[%q] = %q, want %q", k, got[k], v)
				}
			}
			got["mutated-after-copy"] = "yes"
			if _, present := event.Metadata["mutated-after-copy"]; present {
				t.Error("mutating the copy reached the original")
			}
		})
	}
}

func TestPaymentSucceeded_Subscription(t *testing.T) {
	tests := []struct {
		name            string
		subscriptionRef string
		want            string
		wantOK          bool
	}{
		{"renewal cycle", "sub_1", "sub_1", true},
		{"one-off charge", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := PaymentSucceeded{SubscriptionRef: tt.subscriptionRef}
			got, ok := e.Subscription()
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Subscription() = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestPaymentFailed_Subscription(t *testing.T) {
	tests := []struct {
		name            string
		subscriptionRef string
		want            string
		wantOK          bool
	}{
		{"failed renewal", "sub_1", "sub_1", true},
		{"failed one-off charge", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := PaymentFailed{SubscriptionRef: tt.subscriptionRef}
			got, ok := e.Subscription()
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Subscription() = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestSubscriptionCancelled_EndsAtPeriodEnd(t *testing.T) {
	tests := []struct {
		name   string
		timing EffectiveTiming
		want   bool
	}{
		{"at period end", TimingAtPeriodEnd, true},
		{"immediate", TimingImmediate, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := SubscriptionCancelled{Timing: tt.timing}
			if got := e.EndsAtPeriodEnd(); got != tt.want {
				t.Errorf("EndsAtPeriodEnd() = %v, want %v", got, tt.want)
			}
		})
	}
}
