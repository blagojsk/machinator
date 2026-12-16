package payments

import (
	"errors"
	"fmt"
	"strings"
)

// Money is an amount and the currency it is denominated in.
//
// Amount is an exact decimal STRING and Currency an ISO 4217 alphabetic code, at every point of this
// SPI, because the providers behind it disagree with each other and with themselves. Bankart takes
// decimal strings; AgentaOS mixes decimal numbers (checkouts, payment links) with integer minor units
// (subscriptions, invoices) across its own resources. Converting is an adapter's job, done once where
// the resource is known, rather than a caller's job done differently at every call site — the
// arithmetic that turns 1999 into 19.99 has to know the currency's exponent, and a consumer holding a
// bare int64 does not.
//
// # Why a string, where Java holds a BigDecimal
//
// The Java module's Money carries a java.math.BigDecimal, and what it actually uses of it is exactness
// and scale: 9.50 must reach the wire as 9.50 and not as 9.5, and 19.99 must never become
// 19.989999999999998. Go's standard library has no arbitrary-precision decimal — math/big.Float and
// big.Rat are the wrong shape (a Rat cannot express trailing zeros, a Float is binary) — and adding a
// dependency for one is exactly what this module refuses to do. A plain decimal string holds every
// digit the provider sent or the caller wrote, which is precisely what BigDecimal.toPlainString gives
// back, and since no arithmetic is allowed here it is the whole of what the BigDecimal was for.
// Two Money values compare equal only when their digits match, scale included, which is BigDecimal's
// own equals rather than its compareTo.
//
// No arithmetic lives here. Adding two amounts, prorating one, or converting between currencies are
// all decisions with a product's consequences (which rate, rounded which way, at which moment), and a
// library that offered a convenient Plus would be making them silently.
type Money struct {
	// Amount is the amount in plain decimal notation, never in exponent form: "9.99", never "9.99E+0".
	// It may be zero or negative — a refund and a credit are both real.
	Amount string
	// Currency is an ISO 4217 alphabetic code in upper case, e.g. EUR, MKD.
	Currency string
}

// ErrInvalidMoney is the class of every refusal [NewMoney] and [Money.Validate] state.
var ErrInvalidMoney = errors.New("invalid money")

// NewMoney is an amount and a currency, validated.
//
// The amount is taken as written, so a caller passing "19.990" gets three decimal places on the wire.
// That is deliberate: a provider that states a price to three places is stating a fact about the
// price, and normalising it here would be this library editing a number it was handed.
func NewMoney(amount, currency string) (Money, error) {
	money := Money{Amount: amount, Currency: currency}
	if err := money.Validate(); err != nil {
		return Money{}, err
	}
	return money, nil
}

// MustMoney is [NewMoney] for a literal the caller knows is well-formed, and panics when it is not.
//
// For a constant in a test or a wiring line, never for anything read from a request or a response —
// a panic on data from outside is a denial of service with extra steps.
func MustMoney(amount, currency string) Money {
	money, err := NewMoney(amount, currency)
	if err != nil {
		panic(err)
	}
	return money
}

// MoneyFromMinorUnits is an amount expressed in minor units, e.g. 1999 with exponent 2 becomes 19.99.
//
// The exponent is a parameter rather than looked up from the currency because a provider states which
// exponent ITS integers use, and that is what has to be undone. Guessing from a currency table would
// be right until the first three-decimal currency or the first provider that scales EUR by 10 000 for
// micro-payments.
//
// The scaling is done on the digits themselves rather than through a float, which would misstate one
// price in a hundred and be found by nobody.
func MoneyFromMinorUnits(minorUnits int64, exponent int, currency string) (Money, error) {
	if exponent < 0 {
		return Money{}, fmt.Errorf("%w: exponent must not be negative, got %d", ErrInvalidMoney, exponent)
	}
	return NewMoney(scaleMinorUnits(minorUnits, exponent), currency)
}

// AmountAsString is the amount as a plain decimal string, which is what every provider modelled here
// transmits. It is the Amount field, and exists so a call site reads the same as the Java one.
func (m Money) AmountAsString() string {
	return m.Amount
}

// String is "19.99 EUR", for a log line rather than for a wire.
func (m Money) String() string {
	return m.Amount + " " + m.Currency
}

// Validate reports whether this is an amount a provider could be handed: a plain decimal, and a
// three-letter upper-case ISO 4217 code.
func (m Money) Validate() error {
	if !isPlainDecimal(m.Amount) {
		return fmt.Errorf("%w: amount must be a plain decimal, got %q", ErrInvalidMoney, m.Amount)
	}
	if !isISO4217Alphabetic(m.Currency) {
		return fmt.Errorf(
			"%w: currency must be a three-letter ISO 4217 code in upper case, got %q",
			ErrInvalidMoney, m.Currency)
	}
	return nil
}

// scaleMinorUnits renders minorUnits with exponent decimal places, e.g. (1999, 2) -> "19.99" and
// (-5, 2) -> "-0.05". The sign is taken off first so the padding below cannot put a zero in front of
// the minus.
func scaleMinorUnits(minorUnits int64, exponent int) string {
	digits := fmt.Sprintf("%d", minorUnits)
	sign := ""
	if strings.HasPrefix(digits, "-") {
		sign, digits = "-", digits[1:]
	}
	if exponent == 0 {
		return sign + digits
	}
	for len(digits) <= exponent {
		digits = "0" + digits
	}
	return sign + digits[:len(digits)-exponent] + "." + digits[len(digits)-exponent:]
}

// isPlainDecimal accepts what BigDecimal.toPlainString produces and nothing else: an optional minus,
// at least one digit, and at most one decimal point with at least one digit after it. An exponent is
// refused rather than expanded — "9.99E+2" reaching a wire as itself is the failure the plain form
// exists to prevent, and silently expanding it here would hide a caller's mistake.
func isPlainDecimal(text string) bool {
	if text == "" {
		return false
	}
	body := strings.TrimPrefix(text, "-")
	integer, fraction, hasPoint := strings.Cut(body, ".")
	if !allDigits(integer) {
		return false
	}
	if hasPoint && !allDigits(fraction) {
		return false
	}
	return true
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

func isISO4217Alphabetic(currency string) bool {
	if len(currency) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if currency[i] < 'A' || currency[i] > 'Z' {
			return false
		}
	}
	return true
}
