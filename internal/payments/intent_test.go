package payments

import (
	"errors"
	"testing"
	"time"
)

func TestRecurrenceConstructors(t *testing.T) {
	tests := []struct {
		name             string
		got              Recurrence
		wantPeriodLength int
		wantUnit         PeriodUnit
	}{
		{"monthly", Monthly(), 1, PeriodMonth},
		{"yearly", Yearly(), 1, PeriodYear},
		{"every three weeks", Every(3, PeriodWeek), 3, PeriodWeek},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got.PeriodLength != tt.wantPeriodLength {
				t.Errorf("PeriodLength = %d, want %d", tt.got.PeriodLength, tt.wantPeriodLength)
			}
			if tt.got.Unit != tt.wantUnit {
				t.Errorf("Unit = %q, want %q", tt.got.Unit, tt.wantUnit)
			}
			if !tt.got.StartAt.IsZero() {
				t.Errorf("StartAt = %v, want zero", tt.got.StartAt)
			}
			if tt.got.TrialDays != 0 {
				t.Errorf("TrialDays = %d, want 0", tt.got.TrialDays)
			}
		})
	}
}

// TestRecurrence_StartingAt checks both what the method sets and, per CLAUDE.md's value
// semantics, that the receiver stored in the test table is untouched by the call.
func TestRecurrence_StartingAt(t *testing.T) {
	tests := []struct {
		name    string
		base    Recurrence
		startAt time.Time
	}{
		{"monthly starting in the future", Monthly(), time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)},
		{"yearly starting now", Yearly(), time.Date(2026, time.September, 6, 12, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.base.StartingAt(tt.startAt)
			if !got.StartAt.Equal(tt.startAt) {
				t.Errorf("StartAt = %v, want %v", got.StartAt, tt.startAt)
			}
			if !tt.base.StartAt.IsZero() {
				t.Errorf("receiver mutated: StartAt = %v, want zero", tt.base.StartAt)
			}
		})
	}
}

func TestRecurrence_WithTrialDays(t *testing.T) {
	tests := []struct {
		name      string
		base      Recurrence
		trialDays int
	}{
		{"monthly with a two week trial", Monthly(), 14},
		{"yearly with no trial", Yearly(), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.base.WithTrialDays(tt.trialDays)
			if got.TrialDays != tt.trialDays {
				t.Errorf("TrialDays = %d, want %d", got.TrialDays, tt.trialDays)
			}
			if tt.base.TrialDays != 0 {
				t.Errorf("receiver mutated: TrialDays = %d, want 0", tt.base.TrialDays)
			}
		})
	}
}

func TestRecurrence_Validate(t *testing.T) {
	tests := []struct {
		name    string
		r       Recurrence
		wantErr bool
	}{
		{"valid monthly", Monthly(), false},
		{"valid with trial", Monthly().WithTrialDays(30), false},
		{"zero unit", Recurrence{PeriodLength: 1}, true},
		{"zero period length", Recurrence{PeriodLength: 0, Unit: PeriodMonth}, true},
		{"negative period length", Recurrence{PeriodLength: -1, Unit: PeriodMonth}, true},
		{"negative trial days", Recurrence{PeriodLength: 1, Unit: PeriodMonth, TrialDays: -1}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.r.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidRecurrence) {
					t.Errorf("errors.Is(err, ErrInvalidRecurrence) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestPlanOf(t *testing.T) {
	got := PlanOf("plan-123")
	if got.Ref != "plan-123" {
		t.Errorf("Ref = %q, want %q", got.Ref, "plan-123")
	}
	if got.Name != "" {
		t.Errorf("Name = %q, want empty", got.Name)
	}
}

func TestPlan_DisplayName(t *testing.T) {
	tests := []struct {
		name string
		plan Plan
		want string
	}{
		{"name supplied", Plan{Ref: "ref-1", Name: "Pro Plan"}, "Pro Plan"},
		{"name falls back to ref", Plan{Ref: "ref-1"}, "ref-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.plan.DisplayName(); got != tt.want {
				t.Errorf("DisplayName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPlan_Validate(t *testing.T) {
	tests := []struct {
		name    string
		plan    Plan
		wantErr bool
	}{
		{"valid", Plan{Ref: "ref-1"}, false},
		{"blank ref", Plan{Ref: ""}, true},
		{"whitespace ref", Plan{Ref: "   "}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.plan.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidPlan) {
					t.Errorf("errors.Is(err, ErrInvalidPlan) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestPaymentIntent_Validate(t *testing.T) {
	validAmount := MustMoney("9.99", "EUR")
	invalidAmount := &Money{Amount: "abc", Currency: "EUR"}
	validRecurrence := Monthly()
	invalidRecurrence := &Recurrence{PeriodLength: 0, Unit: PeriodMonth}

	tests := []struct {
		name        string
		intent      PaymentIntent
		wantErr     bool
		wantAlsoErr error // an additional sentinel the wrapped error must also satisfy, or nil
	}{
		{"amount only", PaymentIntent{MerchantReference: "ref-1", Amount: &validAmount}, false, nil},
		{"planRef only", PaymentIntent{MerchantReference: "ref-1", PlanRef: "plan-1"}, false, nil},
		{"amount and planRef", PaymentIntent{MerchantReference: "ref-1", Amount: &validAmount, PlanRef: "plan-1"}, false, nil},
		{"planRef with a valid recurrence", PaymentIntent{MerchantReference: "ref-1", PlanRef: "plan-1", Recurrence: &validRecurrence}, false, nil},
		{"blank merchant reference", PaymentIntent{MerchantReference: "", Amount: &validAmount}, true, nil},
		{"whitespace merchant reference", PaymentIntent{MerchantReference: "   ", Amount: &validAmount}, true, nil},
		{"neither amount nor planRef", PaymentIntent{MerchantReference: "ref-1"}, true, nil},
		{
			"invalid amount propagates",
			PaymentIntent{MerchantReference: "ref-1", Amount: invalidAmount},
			true, ErrInvalidMoney,
		},
		{
			"invalid recurrence propagates",
			PaymentIntent{MerchantReference: "ref-1", PlanRef: "plan-1", Recurrence: invalidRecurrence},
			true, ErrInvalidRecurrence,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.intent.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidIntent) {
					t.Errorf("errors.Is(err, ErrInvalidIntent) = false, err = %v", err)
				}
				// The code wraps with %w: %w, so both the intent's own sentinel and the
				// wrapped validator's sentinel must be reachable through the same error.
				if tt.wantAlsoErr != nil && !errors.Is(err, tt.wantAlsoErr) {
					t.Errorf("errors.Is(err, %v) = false, err = %v", tt.wantAlsoErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestPaymentIntent_IsRecurring(t *testing.T) {
	rec := Monthly()
	tests := []struct {
		name   string
		intent PaymentIntent
		want   bool
	}{
		{"planRef alone", PaymentIntent{PlanRef: "plan-1"}, true},
		{"recurrence alone", PaymentIntent{Recurrence: &rec}, true},
		{"bare amount", PaymentIntent{Amount: &Money{Amount: "9.99", Currency: "EUR"}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.intent.IsRecurring(); got != tt.want {
				t.Errorf("IsRecurring() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPaymentIntent_MetadataCopy(t *testing.T) {
	tests := []struct {
		name     string
		metadata map[string]string
	}{
		{"nil metadata", nil},
		{"populated metadata", map[string]string{"orderId": "1234"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			intent := PaymentIntent{MerchantReference: "ref-1", PlanRef: "plan-1", Metadata: tt.metadata}
			got := intent.MetadataCopy()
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
			if _, present := intent.Metadata["mutated-after-copy"]; present {
				t.Error("mutating the copy reached the original")
			}
		})
	}
}

func TestCustomerWithEmail(t *testing.T) {
	got := CustomerWithEmail("buyer@example.com")
	if got.Email != "buyer@example.com" {
		t.Errorf("Email = %q, want %q", got.Email, "buyer@example.com")
	}
	if got.Reference != "" || got.Name != "" || got.CountryCode != "" || got.VATNumber != "" {
		t.Errorf("CustomerWithEmail() = %+v, want every other field empty", got)
	}
}
