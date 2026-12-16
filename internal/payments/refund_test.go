package payments

import (
	"errors"
	"testing"
	"time"
)

func TestFullRefund(t *testing.T) {
	got := FullRefund("pay_1")
	if got.PaymentRef != "pay_1" {
		t.Errorf("PaymentRef = %q, want %q", got.PaymentRef, "pay_1")
	}
	if got.Amount != nil {
		t.Errorf("Amount = %v, want nil", got.Amount)
	}
}

func TestPartialRefund(t *testing.T) {
	amount := MustMoney("5.00", "EUR")
	got := PartialRefund("pay_1", amount)
	if got.PaymentRef != "pay_1" {
		t.Errorf("PaymentRef = %q, want %q", got.PaymentRef, "pay_1")
	}
	if got.Amount == nil || *got.Amount != amount {
		t.Errorf("Amount = %v, want %v", got.Amount, amount)
	}
}

// TestRefundRequest_WithMerchantReference checks both what the method sets and, per CLAUDE.md's
// value semantics, that the receiver is left unmodified.
func TestRefundRequest_WithMerchantReference(t *testing.T) {
	base := FullRefund("pay_1")
	got := base.WithMerchantReference("mref-1")
	if got.MerchantReference != "mref-1" {
		t.Errorf("MerchantReference = %q, want %q", got.MerchantReference, "mref-1")
	}
	if base.MerchantReference != "" {
		t.Errorf("receiver mutated: MerchantReference = %q, want empty", base.MerchantReference)
	}
}

func TestRefundRequest_WithReason(t *testing.T) {
	base := FullRefund("pay_1")
	got := base.WithReason("customer changed their mind")
	if got.Reason != "customer changed their mind" {
		t.Errorf("Reason = %q, want %q", got.Reason, "customer changed their mind")
	}
	if base.Reason != "" {
		t.Errorf("receiver mutated: Reason = %q, want empty", base.Reason)
	}
}

func TestRefundRequest_IsFull(t *testing.T) {
	amount := MustMoney("5.00", "EUR")
	tests := []struct {
		name    string
		request RefundRequest
		want    bool
	}{
		{"full refund", FullRefund("pay_1"), true},
		{"partial refund", PartialRefund("pay_1", amount), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.request.IsFull(); got != tt.want {
				t.Errorf("IsFull() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRefundRequest_PartialAmount(t *testing.T) {
	amount := MustMoney("5.00", "EUR")
	tests := []struct {
		name    string
		request RefundRequest
		want    Money
		wantOK  bool
	}{
		{"full refund names nothing", FullRefund("pay_1"), Money{}, false},
		{"partial refund names its amount", PartialRefund("pay_1", amount), amount, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.request.PartialAmount()
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("PartialAmount() = (%v, %v), want (%v, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestRefundRequest_Validate(t *testing.T) {
	validAmount := MustMoney("5.00", "EUR")
	invalidAmount := &Money{Amount: "abc", Currency: "EUR"}

	tests := []struct {
		name        string
		request     RefundRequest
		wantErr     bool
		wantAlsoErr error
	}{
		{"full refund is valid", FullRefund("pay_1"), false, nil},
		{"partial refund with a valid amount", PartialRefund("pay_1", validAmount), false, nil},
		{"blank payment ref", FullRefund(""), true, nil},
		{"whitespace payment ref", FullRefund("   "), true, nil},
		{
			"invalid amount propagates",
			RefundRequest{PaymentRef: "pay_1", Amount: invalidAmount},
			true, ErrInvalidMoney,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.request.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidRefund) {
					t.Errorf("errors.Is(err, ErrInvalidRefund) = false, err = %v", err)
				}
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

func TestRefundReceipt_Validate(t *testing.T) {
	amount := MustMoney("5.00", "EUR")
	tests := []struct {
		name    string
		receipt RefundReceipt
		wantErr bool
	}{
		{
			"valid",
			RefundReceipt{RefundRef: "ref_1", PaymentRef: "pay_1", Amount: &amount, AcceptedAt: time.Now()},
			false,
		},
		{"blank refund ref", RefundReceipt{RefundRef: "", AcceptedAt: time.Now()}, true},
		{"zero accepted at", RefundReceipt{RefundRef: "ref_1"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.receipt.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidRefund) {
					t.Errorf("errors.Is(err, ErrInvalidRefund) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}
