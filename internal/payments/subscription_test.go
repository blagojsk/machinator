package payments

import (
	"errors"
	"testing"
	"time"
)

func TestSubscriptionSnapshot_Validate(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name     string
		snapshot SubscriptionSnapshot
		wantErr  bool
	}{
		{
			"valid, fully populated",
			SubscriptionSnapshot{
				SubscriptionRef:  "sub_1",
				Status:           StatusActive,
				Plan:             &Plan{Ref: "plan_1"},
				Amount:           &Money{Amount: "9.99", Currency: "EUR"},
				CurrentPeriodEnd: now.AddDate(0, 1, 0),
				CustomerRef:      "cust_1",
				ObservedAt:       now,
			},
			false,
		},
		{"blank subscription ref", SubscriptionSnapshot{Status: StatusActive, ObservedAt: now}, true},
		{"empty status", SubscriptionSnapshot{SubscriptionRef: "sub_1", ObservedAt: now}, true},
		{"zero observed at", SubscriptionSnapshot{SubscriptionRef: "sub_1", Status: StatusActive}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.snapshot.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidSnapshot) {
					t.Errorf("errors.Is(err, ErrInvalidSnapshot) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestSubscriptionSnapshot_ActiveUntil(t *testing.T) {
	periodEnd := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		snapshot SubscriptionSnapshot
		want     time.Time
		wantOK   bool
	}{
		{"no period booked yet", SubscriptionSnapshot{}, time.Time{}, false},
		{"period end known", SubscriptionSnapshot{CurrentPeriodEnd: periodEnd}, periodEnd, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.snapshot.ActiveUntil()
			if !got.Equal(tt.want) || ok != tt.wantOK {
				t.Errorf("ActiveUntil() = (%v, %v), want (%v, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}
