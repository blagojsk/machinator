package payments

import (
	"errors"
	"testing"
)

func TestNewMoney(t *testing.T) {
	tests := []struct {
		name     string
		amount   string
		currency string
		wantErr  bool
	}{
		{"decimal fraction", "9.99", "EUR", false},
		{"zero", "0", "USD", false},
		{"negative", "-5.00", "EUR", false},
		{"trailing zero preserved verbatim", "19.990", "EUR", false},
		{"empty amount", "", "EUR", true},
		{"exponent form rejected", "9.99E+2", "EUR", true},
		{"non numeric amount", "abc", "EUR", true},
		{"trailing point", "9.", "EUR", true},
		{"leading point", ".5", "EUR", true},
		{"two decimal points", "1.2.3", "EUR", true},
		{"explicit plus sign", "+1", "EUR", true},
		{"lower case currency", "9.99", "eur", true},
		{"four letter currency", "9.99", "EURO", true},
		{"digit in currency", "9.99", "E1R", true},
		{"empty currency", "9.99", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewMoney(tt.amount, tt.currency)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NewMoney(%q, %q) = %+v, want error", tt.amount, tt.currency, got)
				}
				if !errors.Is(err, ErrInvalidMoney) {
					t.Errorf("errors.Is(err, ErrInvalidMoney) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewMoney(%q, %q) unexpected error: %v", tt.amount, tt.currency, err)
			}
			// The amount is taken as written, never normalised — that is the whole point of
			// "19.990" as a case.
			if got.Amount != tt.amount {
				t.Errorf("Amount = %q, want %q", got.Amount, tt.amount)
			}
			if got.Currency != tt.currency {
				t.Errorf("Currency = %q, want %q", got.Currency, tt.currency)
			}
		})
	}
}

func TestMustMoney(t *testing.T) {
	tests := []struct {
		name      string
		amount    string
		currency  string
		wantPanic bool
	}{
		{"well formed", "9.99", "EUR", false},
		{"malformed amount panics", "abc", "EUR", true},
		{"malformed currency panics", "9.99", "eur", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				r := recover()
				if tt.wantPanic && r == nil {
					t.Errorf("MustMoney(%q, %q) did not panic, want panic", tt.amount, tt.currency)
				}
				if !tt.wantPanic && r != nil {
					t.Errorf("MustMoney(%q, %q) panicked: %v", tt.amount, tt.currency, r)
				}
			}()
			got := MustMoney(tt.amount, tt.currency)
			if !tt.wantPanic && (got.Amount != tt.amount || got.Currency != tt.currency) {
				t.Errorf("MustMoney(%q, %q) = %+v", tt.amount, tt.currency, got)
			}
		})
	}
}

func TestMoneyFromMinorUnits(t *testing.T) {
	tests := []struct {
		name       string
		minorUnits int64
		exponent   int
		currency   string
		want       string
		wantErr    bool
	}{
		{"two decimal places", 1999, 2, "EUR", "19.99", false},
		{"minor amount is zero padded", 5, 2, "EUR", "0.05", false},
		{"negative minor amount", -5, 2, "EUR", "-0.05", false},
		{"zero exponent currency", 1999, 0, "JPY", "1999", false},
		{"three decimal place currency", 1, 3, "BHD", "0.001", false},
		{"zero amount", 0, 2, "EUR", "0.00", false},
		{"negative exponent rejected", 1999, -1, "EUR", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := MoneyFromMinorUnits(tt.minorUnits, tt.exponent, tt.currency)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("MoneyFromMinorUnits(%d, %d, %q) = %+v, want error", tt.minorUnits, tt.exponent, tt.currency, got)
				}
				if !errors.Is(err, ErrInvalidMoney) {
					t.Errorf("errors.Is(err, ErrInvalidMoney) = false, err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("MoneyFromMinorUnits(%d, %d, %q) unexpected error: %v", tt.minorUnits, tt.exponent, tt.currency, err)
			}
			if got.Amount != tt.want {
				t.Errorf("Amount = %q, want %q", got.Amount, tt.want)
			}
			if got.Currency != tt.currency {
				t.Errorf("Currency = %q, want %q", got.Currency, tt.currency)
			}
		})
	}
}

func TestMoney_AmountAsString(t *testing.T) {
	tests := []struct {
		name  string
		money Money
		want  string
	}{
		{"fraction", MustMoney("19.99", "EUR"), "19.99"},
		{"zero", MustMoney("0", "USD"), "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.money.AmountAsString(); got != tt.want {
				t.Errorf("AmountAsString() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMoney_String(t *testing.T) {
	tests := []struct {
		name  string
		money Money
		want  string
	}{
		{"fraction", MustMoney("19.99", "EUR"), "19.99 EUR"},
		{"zero", MustMoney("0", "USD"), "0 USD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.money.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestMoney_EqualityIsScaleSensitive is the BigDecimal-equals property the doc comment on Money
// claims: two values compare equal only when their digits match, scale included, not merely when
// they name the same number.
func TestMoney_EqualityIsScaleSensitive(t *testing.T) {
	tests := []struct {
		name      string
		a, b      Money
		wantEqual bool
	}{
		{"different scale, same number, not equal", MustMoney("19.9", "EUR"), MustMoney("19.90", "EUR"), false},
		{"identical digits are equal", MustMoney("19.99", "EUR"), MustMoney("19.99", "EUR"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a == tt.b; got != tt.wantEqual {
				t.Errorf("(%v == %v) = %v, want %v", tt.a, tt.b, got, tt.wantEqual)
			}
		})
	}
}
