package payments

import (
	"errors"
	"testing"
)

func TestRedirectTo(t *testing.T) {
	got := RedirectTo("https://pay.example/checkout/1", "chk_123")
	if got.RedirectURL != "https://pay.example/checkout/1" {
		t.Errorf("RedirectURL = %q, want %q", got.RedirectURL, "https://pay.example/checkout/1")
	}
	if got.CheckoutRef != "chk_123" {
		t.Errorf("CheckoutRef = %q, want %q", got.CheckoutRef, "chk_123")
	}
	if got.IFrame {
		t.Error("IFrame = true, want false")
	}
	if got.MachinePaymentURL != "" {
		t.Errorf("MachinePaymentURL = %q, want empty", got.MachinePaymentURL)
	}
}

func TestRedirectTarget_Validate(t *testing.T) {
	tests := []struct {
		name    string
		target  RedirectTarget
		wantErr bool
	}{
		{"valid", RedirectTarget{RedirectURL: "https://pay.example/checkout/1"}, false},
		{"blank redirect url", RedirectTarget{RedirectURL: ""}, true},
		{"whitespace redirect url", RedirectTarget{RedirectURL: "   "}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.target.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want error")
				}
				if !errors.Is(err, ErrInvalidRedirectTarget) {
					t.Errorf("errors.Is(err, ErrInvalidRedirectTarget) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestRedirectTarget_MachinePayment(t *testing.T) {
	tests := []struct {
		name    string
		target  RedirectTarget
		wantURL string
		wantOK  bool
	}{
		{"no machine payment rail", RedirectTarget{RedirectURL: "https://pay.example/checkout/1"}, "", false},
		{"machine payment rail present", RedirectTarget{MachinePaymentURL: "https://pay.example/x402/1"}, "https://pay.example/x402/1", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, ok := tt.target.MachinePayment()
			if url != tt.wantURL || ok != tt.wantOK {
				t.Errorf("MachinePayment() = (%q, %v), want (%q, %v)", url, ok, tt.wantURL, tt.wantOK)
			}
		})
	}
}
