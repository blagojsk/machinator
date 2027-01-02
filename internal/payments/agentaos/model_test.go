package agentaos

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// modeltestWantMoney asserts an optional amount is exactly this one, digits and scale included.
// Named apart from webhook_test.go's wantMoney, whose signature this file does not share.
func modeltestWantMoney(t *testing.T, got *payments.Money, wantAmount, wantCurrency string) {
	t.Helper()
	if got == nil {
		t.Fatalf("want %s %s, got no amount", wantAmount, wantCurrency)
	}
	if got.Amount != wantAmount || got.Currency != wantCurrency {
		t.Errorf("amount = %s %s, want %s %s", got.Amount, got.Currency, wantAmount, wantCurrency)
	}
}

func modeltestWantNoMoney(t *testing.T, got *payments.Money) {
	t.Helper()
	if got != nil {
		t.Errorf("amount = %v, want it omitted", got)
	}
}

func TestSubscriptionStatusToSPI(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want payments.SubscriptionStatus
	}{
		{"incomplete", "incomplete", payments.StatusIncomplete},
		{"incomplete_expired", "incomplete_expired", payments.StatusExpired},
		{"trialing", "trialing", payments.StatusTrialing},
		{"active", "active", payments.StatusActive},
		{"past_due", "past_due", payments.StatusPastDue},
		{"canceled", "canceled", payments.StatusCancelled},
		{"unpaid", "unpaid", payments.StatusExpired},
		{"paused", "paused", payments.StatusPaused},
		{"something_new", "something_new", payments.StatusUnknown},
		{"an absent status is unknown rather than a guess", "", payments.StatusUnknown},
		{"trimmed and lower-cased before matching", "  ACTIVE ", payments.StatusActive},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := SubscriptionStatusToSPI(test.raw); got != test.want {
				t.Errorf("SubscriptionStatusToSPI(%q) = %q, want %q", test.raw, got, test.want)
			}
		})
	}
}

func TestDunningIsOver(t *testing.T) {
	tests := []struct {
		raw  string
		over bool
	}{
		{"past_due", false},
		{"active", false},
		{"trialing", false},
		{"incomplete", false},
		{"paused", false},
		{"unpaid", true},
		{"canceled", true},
		{"incomplete_expired", true},
		{"something_new", false},
	}
	for _, test := range tests {
		t.Run(test.raw, func(t *testing.T) {
			if got := DunningIsOver(test.raw); got != test.over {
				t.Errorf("DunningIsOver(%q) = %v, want %v", test.raw, got, test.over)
			}
		})
	}
}

func TestFromWireEnumsFallBackWhereTheServerAddsOne(t *testing.T) {
	t.Run("CheckoutStatus", func(t *testing.T) {
		tests := []struct {
			raw  string
			want CheckoutStatus
		}{
			{"COMPLETED", CheckoutStatusCompleted},
			{"something", CheckoutStatusUnknown},
			{"", CheckoutStatusUnknown},
		}
		for _, test := range tests {
			if got := CheckoutStatusFromWire(test.raw); got != test.want {
				t.Errorf("CheckoutStatusFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
	})

	t.Run("PaymentLinkStatus", func(t *testing.T) {
		tests := []struct {
			raw  string
			want PaymentLinkStatus
		}{
			{"active", PaymentLinkStatusActive},
			{"retired", PaymentLinkStatusUnknown},
			{"", PaymentLinkStatusUnknown},
		}
		for _, test := range tests {
			if got := PaymentLinkStatusFromWire(test.raw); got != test.want {
				t.Errorf("PaymentLinkStatusFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
	})

	t.Run("SellerMode", func(t *testing.T) {
		tests := []struct {
			raw  string
			want SellerMode
		}{
			{"crypto", SellerModeCrypto},
			{"escrow", SellerModeUnknown},
			{"", SellerModeUnknown},
		}
		for _, test := range tests {
			if got := SellerModeFromWire(test.raw); got != test.want {
				t.Errorf("SellerModeFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
	})

	t.Run("LinkType", func(t *testing.T) {
		tests := []struct {
			raw  string
			want LinkType
		}{
			{"one_time", LinkTypeOneTime},
			{"subscription", LinkTypeSubscription},
			{"lease", LinkTypeNone},
			{"", LinkTypeNone},
		}
		for _, test := range tests {
			if got := LinkTypeFromWire(test.raw); got != test.want {
				t.Errorf("LinkTypeFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
	})

	t.Run("BillingInterval", func(t *testing.T) {
		tests := []struct {
			raw  string
			want BillingInterval
		}{
			{"YEAR", BillingYear},
			{"week", BillingNone},
			{"", BillingNone},
		}
		for _, test := range tests {
			if got := BillingIntervalFromWire(test.raw); got != test.want {
				t.Errorf("BillingIntervalFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
	})

	t.Run("CheckoutFieldType", func(t *testing.T) {
		tests := []struct {
			raw  string
			want CheckoutFieldType
		}{
			{"tel", CheckoutFieldTel},
			{"colour", CheckoutFieldNone},
			{"", CheckoutFieldNone},
		}
		for _, test := range tests {
			if got := CheckoutFieldTypeFromWire(test.raw); got != test.want {
				t.Errorf("CheckoutFieldTypeFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
	})

	t.Run("EventType", func(t *testing.T) {
		tests := []struct {
			raw  string
			want EventType
		}{
			{"send.failed", EventSendFailed},
			{"invoice.paid", EventUnknown},
			{"", EventUnknown},
		}
		for _, test := range tests {
			if got := EventTypeFromWire(test.raw); got != test.want {
				t.Errorf("EventTypeFromWire(%q) = %q, want %q", test.raw, got, test.want)
			}
		}
		// The wire spells this one with a single l, the American form Stripe (and so AgentaOS) uses;
		// this SPI spells the same concept CANCELLED elsewhere, and neither is a typo to tidy up.
		if EventSubscriptionCanceled != "subscription.canceled" {
			t.Errorf("EventSubscriptionCanceled = %q, want %q", EventSubscriptionCanceled, "subscription.canceled")
		}
	})
}

func TestBillingIntervalForTranslatesOnlyTheCadencesAgentaOsCanBill(t *testing.T) {
	monthly := payments.Monthly()
	yearly := payments.Yearly()
	everyTwoMonths := payments.Every(2, payments.PeriodMonth)
	everyWeek := payments.Every(1, payments.PeriodWeek)
	everyDay := payments.Every(1, payments.PeriodDay)

	tests := []struct {
		name       string
		recurrence *payments.Recurrence
		want       BillingInterval
	}{
		{"exactly one month", &monthly, BillingMonth},
		{"exactly one year", &yearly, BillingYear},
		{"every two months", &everyTwoMonths, BillingNone},
		{"every week", &everyWeek, BillingNone},
		{"every day", &everyDay, BillingNone},
		{"no recurrence at all", nil, BillingNone},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := BillingIntervalFor(test.recurrence); got != test.want {
				t.Errorf("BillingIntervalFor(%+v) = %q, want %q", test.recurrence, got, test.want)
			}
		})
	}
}

func TestMoneyFromMajorUnitsUndoesTheMajorUnitConvention(t *testing.T) {
	tests := []struct {
		name         string
		amount       string
		currency     string
		wantAmount   string
		wantCurrency string
	}{
		{"a plain decimal and a lower-case currency", "29.99", "eur", "29.99", "EUR"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			modeltestWantMoney(t, moneyFromMajorUnits(test.amount, test.currency), test.wantAmount, test.wantCurrency)
		})
	}

	refusals := []struct {
		name     string
		amount   string
		currency string
	}{
		{"a blank amount", " ", "EUR"},
		{"an empty amount", "", "EUR"},
		{"an absent currency", "1", ""},
		{"a currency that is not three letters", "1", "EURO"},
		{"a currency with a digit in it", "1", "E1R"},
		{"text that is not a number", "not a number", "EUR"},
	}
	for _, test := range refusals {
		t.Run(test.name, func(t *testing.T) {
			if got := moneyFromMajorUnits(test.amount, test.currency); got != nil {
				t.Errorf("moneyFromMajorUnits(%q, %q) = %v, want nil", test.amount, test.currency, got)
			}
		})
	}
}

func TestMoneyFromMinorUnitsUndoesTheMinorUnitConventionForTheCurrenciesAgentaOsNames(t *testing.T) {
	tests := []struct {
		name         string
		minorUnits   int64
		present      bool
		currency     string
		wantAmount   string
		wantCurrency string
	}{
		{"EUR, upper-cased already", 1999, true, "EUR", "19.99", "EUR"},
		{"usd, lower-cased on the wire", 1999, true, "usd", "19.99", "USD"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := moneyFromMinorUnits(test.minorUnits, test.present, test.currency)
			if err != nil {
				t.Fatalf("moneyFromMinorUnits: %v", err)
			}
			modeltestWantMoney(t, got, test.wantAmount, test.wantCurrency)
		})
	}

	absent := []struct {
		name       string
		minorUnits int64
		present    bool
		currency   string
	}{
		{"not present at all", 1999, false, "EUR"},
		{"present but no currency", 1999, true, ""},
	}
	for _, test := range absent {
		t.Run(test.name, func(t *testing.T) {
			got, err := moneyFromMinorUnits(test.minorUnits, test.present, test.currency)
			if err != nil {
				t.Fatalf("moneyFromMinorUnits: %v", err)
			}
			modeltestWantNoMoney(t, got)
		})
	}
}

func TestMoneyFromMinorUnitsRefusesToScaleACurrencyWhoseExponentAgentaOsNeverStated(t *testing.T) {
	// Two decimals is right for EUR and USD and wrong for a zero- or three-decimal currency, and
	// AgentaOS's subscriptions are Stripe-backed, where exactly those are in use.
	for _, currency := range []string{"JPY", "BHD", "MKD"} {
		t.Run(currency, func(t *testing.T) {
			got, err := moneyFromMinorUnits(1999, true, currency)
			if got != nil {
				t.Errorf("moneyFromMinorUnits(%s) = %v, want nil", currency, got)
			}
			var refusal *payments.ProviderError
			if !errors.As(err, &refusal) {
				t.Fatalf("want a *payments.ProviderError, got %T: %v", err, err)
			}
			if refusal.Code != "unsupported_currency" {
				t.Errorf("code = %q, want %q", refusal.Code, "unsupported_currency")
			}
			if !strings.Contains(refusal.Message, currency) {
				t.Errorf("message %q does not name %q", refusal.Message, currency)
			}
		})
	}
}

func TestMoneyFromMinorUnitsOrNilOmitsAPriceRatherThanRefusingTheWholeEvent(t *testing.T) {
	// This is the webhook path: dropping the whole verified event over a price this adapter cannot
	// scale would be worse than sending it on with the amount left out.
	tests := []struct {
		name       string
		minorUnits int64
		present    bool
		currency   string
	}{
		{"not present", 1999, false, "EUR"},
		{"no currency", 1999, true, ""},
		{"JPY", 1999, true, "JPY"},
		{"BHD", 1999, true, "BHD"},
		{"MKD", 1999, true, "MKD"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			modeltestWantNoMoney(t, moneyFromMinorUnitsOrNil(test.minorUnits, test.present, test.currency))
		})
	}

	t.Run("EUR still gets its money", func(t *testing.T) {
		modeltestWantMoney(t, moneyFromMinorUnitsOrNil(1999, true, "EUR"), "19.99", "EUR")
	})
}

func TestCheckoutFieldRoundTripsItsWireShape(t *testing.T) {
	field := CheckoutField{
		Key:         "size",
		Label:       "Team size",
		Type:        CheckoutFieldSelect,
		Required:    true,
		Placeholder: "pick one",
		Options:     []string{"1-10", "11-50"},
	}

	wire := field.toWire().String()
	want := `{"key":"size","label":"Team size","type":"select","required":true,` +
		`"placeholder":"pick one","options":["1-10","11-50"]}`
	if wire != want {
		t.Fatalf("toWire() = %s, want %s", wire, want)
	}

	body, err := parseObject(wire)
	if err != nil {
		t.Fatalf("parseObject: %v", err)
	}
	got := checkoutFieldFrom(body)
	if got.Key != field.Key || got.Label != field.Label || got.Type != field.Type ||
		got.Required != field.Required || got.Placeholder != field.Placeholder {
		t.Errorf("checkoutFieldFrom round trip = %+v, want %+v", got, field)
	}
	if !slices.Equal(got.Options, field.Options) {
		t.Errorf("options = %v, want %v", got.Options, field.Options)
	}
}

func TestCheckoutFieldValidateRefusesABlankKey(t *testing.T) {
	field := CheckoutField{Key: " ", Label: "l", Type: CheckoutFieldText, Required: true}

	err := field.Validate()
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error %v is not an ErrInvalidRequest", err)
	}
	if !strings.Contains(err.Error(), "key must not be blank") {
		t.Errorf("message %q does not contain %q", err.Error(), "key must not be blank")
	}
}

func TestCheckoutFieldWithNoTypeWritesNone(t *testing.T) {
	field := CheckoutField{Key: "k", Label: "l"}

	wire := field.toWire().String()
	want := `{"key":"k","label":"l","required":false}`
	if wire != want {
		t.Errorf("toWire() = %s, want %s", wire, want)
	}
}
