package agentaos

import (
	"fmt"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// The one place AgentaOS's two amount conventions are undone.
//
// The gateway uses both, resource by resource. Checkouts, payment links, transactions and invoices
// carry a DECIMAL in major units — 29.99. Subscriptions and plan changes carry an INTEGER in minor
// units — 1999 for €19.99. Webhook checkout and send payloads carry the major-unit figure as a
// STRING. Getting one of those wrong is a hundredfold error in a price, in either direction, so the
// conversion happens here, once per resource, where the convention is known — and never at a call site
// holding a bare number with no idea which kind it is.

// minorUnitExponent is the exponent for the two currencies AgentaOS names, and the reason an unnamed
// one is refused rather than scaled.
const minorUnitExponent = 2

// knownExponentCurrencies are the only two currencies the SDK names.
var knownExponentCurrencies = []string{"EUR", "USD"}

// moneyFromMajorUnits is a major-unit decimal and its currency, or nil when either is absent or
// unusable. The decimal arrives as text — from a JSON number's own digits or from the string form the
// webhook payloads use — so its scale survives: 29.90 stays 29.90.
func moneyFromMajorUnits(amount, currency string) *payments.Money {
	code, ok := normaliseCurrency(currency)
	if !ok {
		return nil
	}
	plain, ok := plainDecimal(strings.TrimSpace(amount))
	if !ok {
		return nil
	}
	money, err := payments.NewMoney(plain, code)
	if err != nil {
		return nil
	}
	return &money
}

// moneyFromMinorUnits is an integer minor-unit amount, refusing a currency whose exponent AgentaOS has
// not stated.
//
// Two is right for EUR and USD, which are the only currencies the SDK names. It is wrong for JPY,
// where there are no minor units at all, and wrong for the three-decimal currencies — and AgentaOS's
// subscriptions are Stripe-backed (stripeSubscriptionId is on the record), where exactly those
// exponents are in use. Scaling one of them by 100 would misstate a price by a factor of ten or a
// hundred and no test downstream would catch it, so this refuses instead.
//
// Provisional: types.ts documents unitAmountMinor as "Per-cycle amount in integer minor units
// (e.g. 1999 = EUR 19.99)" and names only EUR and USD as currencies; the exponent for any other
// currency is stated nowhere in packages/pay/src.
func moneyFromMinorUnits(minorUnits int64, present bool, currency string) (*payments.Money, error) {
	code, ok := normaliseCurrency(currency)
	if !present || !ok {
		return nil, nil
	}
	if !containsCurrency(code) {
		return nil, &payments.ProviderError{
			Message: fmt.Sprintf(
				"AgentaOS reported %d minor units in %s, whose minor-unit exponent it has never stated;"+
					" only EUR and USD are named, and scaling anything else by 100 would misstate the price.",
				minorUnits, code),
			Provider: ProviderID,
			Code:     "unsupported_currency",
		}
	}
	money, err := payments.MoneyFromMinorUnits(minorUnits, minorUnitExponent, code)
	if err != nil {
		return nil, nil
	}
	return &money, nil
}

// moneyFromMinorUnitsOrNil is the same, answering nil instead of a refusal where the currency's
// exponent is unknown.
//
// For the WEBHOOK path only. A webhook that has already authenticated states a fact — a subscription
// was created, renewed, cancelled — and every SPI subscription event treats its amount as optional.
// Refusing the whole event over a price this adapter cannot scale would drop the fact and leave
// AgentaOS redelivering it for days; the amount is omitted, the raw payload travels on the event, and
// nothing has been guessed.
func moneyFromMinorUnitsOrNil(minorUnits int64, present bool, currency string) *payments.Money {
	code, ok := normaliseCurrency(currency)
	if !present || !ok || !containsCurrency(code) {
		return nil
	}
	money, err := payments.MoneyFromMinorUnits(minorUnits, minorUnitExponent, code)
	if err != nil {
		return nil
	}
	return &money
}

func containsCurrency(code string) bool {
	for _, known := range knownExponentCurrencies {
		if known == code {
			return true
		}
	}
	return false
}

// normaliseCurrency upper-cases and checks a three-letter alphabetic code.
func normaliseCurrency(currency string) (string, bool) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	if len(code) != 3 {
		return "", false
	}
	for i := 0; i < 3; i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return "", false
		}
	}
	return code, true
}

// plainDecimal renders a JSON number's own text in plain notation, which is the only form
// [payments.Money] holds — 1.5e3 becomes 1500, and 29.90 stays 29.90 rather than becoming 29.9.
//
// The digits are shifted rather than run through a float: a float64 turns 19.99 into
// 19.989999999999998 on the way past, and a price that is wrong in the sixteenth decimal place is a
// price that will be wrong in the second one after somebody rounds it.
func plainDecimal(text string) (string, bool) {
	if text == "" {
		return "", false
	}
	sign := ""
	body := text
	if strings.HasPrefix(body, "-") {
		sign, body = "-", body[1:]
	} else if strings.HasPrefix(body, "+") {
		// A leading + is not valid JSON, and it is not valid here either; refusing it keeps this
		// function's answer the same shape as the parser's.
		return "", false
	}
	mantissa, exponentText, hasExponent := strings.Cut(strings.ToLower(body), "e")
	integer, fraction, _ := strings.Cut(mantissa, ".")
	if !allDigits(integer) || (fraction != "" && !allDigits(fraction)) {
		return "", false
	}
	if strings.Contains(mantissa, ".") && fraction == "" {
		return "", false
	}
	exponent := 0
	if hasExponent {
		parsed, ok := parseExponent(exponentText)
		if !ok {
			return "", false
		}
		exponent = parsed
	}
	digits := integer + fraction
	point := len(integer) + exponent
	for point < 1 {
		digits = "0" + digits
		point++
	}
	for point > len(digits) {
		digits += "0"
	}
	if point == len(digits) {
		return sign + digits, true
	}
	return sign + digits[:point] + "." + digits[point:], true
}

func parseExponent(text string) (int, bool) {
	negative := false
	switch {
	case strings.HasPrefix(text, "-"):
		negative, text = true, text[1:]
	case strings.HasPrefix(text, "+"):
		text = text[1:]
	}
	if !allDigits(text) || len(text) > 6 {
		return 0, false
	}
	value := 0
	for i := 0; i < len(text); i++ {
		value = value*10 + int(text[i]-'0')
	}
	if negative {
		return -value, true
	}
	return value, true
}

func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}
