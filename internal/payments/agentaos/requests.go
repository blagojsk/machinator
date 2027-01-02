package agentaos

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// ErrInvalidRequest is the class of every refusal a request's Validate states before a byte is sent.
var ErrInvalidRequest = errors.New("invalid agentaos request")

const (
	// MinExpiresInSeconds is the narrowest window AgentaOS accepts for
	// [CreateCheckoutRequest.ExpiresIn].
	MinExpiresInSeconds = 300
	// MaxExpiresInSeconds is the widest window AgentaOS accepts for
	// [CreateCheckoutRequest.ExpiresIn].
	MaxExpiresInSeconds = 86_400
	// MinTrialDays is the shortest trial AgentaOS accepts.
	MinTrialDays = 1
	// MaxTrialDays is the longest trial AgentaOS accepts.
	MaxTrialDays = 730
)

// CheckoutField is one extra question the hosted checkout page asks the buyer.
//
// The answers come back in the checkout's metadata, keyed by Key.
type CheckoutField struct {
	// Key is the metadata key the answer is stored under; never blank.
	Key string
	// Label is what the buyer sees above the input.
	Label string
	// Type is which control to render.
	Type CheckoutFieldType
	// Required is whether the buyer may leave it empty.
	Required bool
	// Placeholder is greyed-out hint text, or empty.
	Placeholder string
	// Options are the choices for a [CheckoutFieldSelect]; empty otherwise.
	Options []string
}

// TextCheckoutField is a required free-text question.
func TextCheckoutField(key, label string) CheckoutField {
	return CheckoutField{Key: key, Label: label, Type: CheckoutFieldText, Required: true}
}

// checkoutFieldFrom is one field as the gateway returned it.
func checkoutFieldFrom(body map[string]any) CheckoutField {
	options := jsonArray(body, "options")
	values := make([]string, 0, len(options))
	for _, option := range options {
		values = append(values, fmt.Sprint(option))
	}
	return CheckoutField{
		Key:         jsonString(body, "key"),
		Label:       jsonString(body, "label"),
		Type:        CheckoutFieldTypeFromWire(jsonString(body, "type")),
		Required:    jsonBool(body, "required"),
		Placeholder: jsonString(body, "placeholder"),
		Options:     values,
	}
}

// Validate reports whether this field names a metadata key.
func (f CheckoutField) Validate() error {
	if strings.TrimSpace(f.Key) == "" {
		return fmt.Errorf("%w: a checkout field's key must not be blank", ErrInvalidRequest)
	}
	return nil
}

// toWire is this field as a request body fragment — camelCase, like every request this adapter sends.
func (f CheckoutField) toWire() wireObject {
	return wireObject{
		{"key", nilIfEmpty(f.Key)},
		{"label", nilIfEmpty(f.Label)},
		{"type", nilIfEmpty(string(f.Type))},
		{"required", f.Required},
		{"placeholder", nilIfEmpty(f.Placeholder)},
		{"options", nilIfNoStrings(f.Options)},
	}
}

// CreateCheckoutRequest is what to POST to /api/v1/gateway/sessions to open a checkout.
//
// Either LinkID or Amount carries the price: a session opened against a payment link inherits
// everything the link states, a link-less one states its own amount and currency.
//
// sellerMode is never sent. It is derived by the server — inherited from the link, or resolved from
// the merchant's account — and the SDK's own tests assert it is absent from the body. Sending it is
// how a client meets a 400 that says nothing useful.
type CreateCheckoutRequest struct {
	// LinkID is the payment link to open a session against, or empty.
	LinkID string
	// Amount is the price for a link-less session, or nil when the link carries it.
	Amount *payments.Money
	// Description is what the buyer is paying for.
	Description string
	// TaxRateID is the organization's tax rate to apply.
	TaxRateID string
	// BuyerEmail is the buyer's email, prefilled on the hosted page.
	BuyerEmail string
	// BuyerName is the buyer's name.
	BuyerName string
	// BuyerCompany is the buyer's company, for a business sale.
	BuyerCompany string
	// BuyerCountry is ISO 3166-1 alpha-2, which is what decides the tax treatment.
	BuyerCountry string
	// BuyerAddress is the buyer's address as one string.
	BuyerAddress string
	// BuyerVAT is the buyer's VAT identification number.
	BuyerVAT string
	// AmountOverride is a price for this session that differs from its link's, in major units, or
	// empty. A decimal string for the same reason [payments.Money] holds one.
	AmountOverride string
	// Metadata is key/value pairs echoed back on the session and its webhook.
	Metadata map[string]string
	// WebhookURL is where AgentaOS POSTs the event for THIS session.
	WebhookURL string
	// SuccessURL is where the buyer lands after paying.
	SuccessURL string
	// CancelURL is where the buyer lands after abandoning.
	CancelURL string
	// ExpiresIn is how long the session stays open, in seconds, 300–86400; zero takes the default.
	ExpiresIn int
	// SupportedNetworks are CAIP-2 chain identifiers to accept, e.g. eip155:8453; empty takes the
	// default.
	SupportedNetworks []string
	// DueDate is the invoice due date; only its date part is sent, as a bare YYYY-MM-DD.
	DueDate time.Time
}

// CheckoutForAmount is a one-off charge with no payment link behind it.
func CheckoutForAmount(amount payments.Money) CreateCheckoutRequest {
	return CreateCheckoutRequest{Amount: &amount}
}

// CheckoutForLink is a session against an existing payment link, which carries the price and the
// cadence.
func CheckoutForLink(linkID string) CreateCheckoutRequest {
	return CreateCheckoutRequest{LinkID: linkID}
}

// Validate reports whether this request could be sent.
func (r CreateCheckoutRequest) Validate() error {
	if strings.TrimSpace(r.LinkID) == "" && r.Amount == nil {
		return fmt.Errorf("%w: a checkout needs either a linkId or an amount", ErrInvalidRequest)
	}
	if r.Amount != nil {
		if err := r.Amount.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
	}
	if r.ExpiresIn != 0 && (r.ExpiresIn < MinExpiresInSeconds || r.ExpiresIn > MaxExpiresInSeconds) {
		return fmt.Errorf("%w: expiresIn must be between %d and %d seconds, got %d",
			ErrInvalidRequest, MinExpiresInSeconds, MaxExpiresInSeconds, r.ExpiresIn)
	}
	if r.AmountOverride != "" {
		if _, ok := plainDecimal(r.AmountOverride); !ok {
			return fmt.Errorf("%w: amountOverride must be a plain decimal, got %q",
				ErrInvalidRequest, r.AmountOverride)
		}
	}
	return nil
}

// toWire is the request body's fields, camelCase and in a fixed order.
//
// Request bodies are NOT transformed — the server's own DTOs are camelCase, which is the exact
// opposite of its snake_case responses. That asymmetry is real and is the easiest thing here to get
// wrong in either direction.
func (r CreateCheckoutRequest) toWire() wireObject {
	var amount, currency any
	if r.Amount != nil {
		amount, currency = rawNumber(r.Amount.Amount), r.Amount.Currency
	}
	var dueDate any
	if !r.DueDate.IsZero() {
		dueDate = r.DueDate.UTC().Format("2006-01-02")
	}
	var expiresIn any
	if r.ExpiresIn != 0 {
		expiresIn = r.ExpiresIn
	}
	var override any
	// Written in plain notation whatever the caller wrote, which is what Java's BigDecimal.toPlainString
	// does here: "9.5e2" is a legitimate way to hold 950, and its exponent must not reach a wire.
	if plain, ok := plainDecimal(r.AmountOverride); ok {
		override = rawNumber(plain)
	}
	return wireObject{
		{"linkId", nilIfEmpty(r.LinkID)},
		{"amount", amount},
		{"currency", currency},
		{"description", nilIfEmpty(r.Description)},
		{"taxRateId", nilIfEmpty(r.TaxRateID)},
		{"buyerEmail", nilIfEmpty(r.BuyerEmail)},
		{"buyerName", nilIfEmpty(r.BuyerName)},
		{"buyerCompany", nilIfEmpty(r.BuyerCompany)},
		{"buyerCountry", nilIfEmpty(r.BuyerCountry)},
		{"buyerAddress", nilIfEmpty(r.BuyerAddress)},
		{"buyerVat", nilIfEmpty(r.BuyerVAT)},
		{"amountOverride", override},
		{"metadata", nilIfNoEntries(r.Metadata)},
		{"webhookUrl", nilIfEmpty(r.WebhookURL)},
		{"successUrl", nilIfEmpty(r.SuccessURL)},
		{"cancelUrl", nilIfEmpty(r.CancelURL)},
		{"expiresIn", expiresIn},
		{"supportedNetworks", nilIfNoStrings(r.SupportedNetworks)},
		{"dueDate", dueDate},
	}
}

// CreatePaymentLinkRequest is what to POST to /api/v1/gateway/payment-links to create one.
//
// A [LinkTypeSubscription] link needs a BillingInterval — refused here rather than by the server,
// because the refusal can say which field is missing.
type CreatePaymentLinkRequest struct {
	// Amount is the price; required.
	Amount *payments.Money
	// Description is what the buyer is paying for.
	Description string
	// Name is the link's display name, which becomes the subscription's plan name.
	Name string
	// ImageURL is an image for the hosted page.
	ImageURL string
	// WebhookURL is where AgentaOS POSTs events for sessions opened against this link.
	WebhookURL string
	// SuccessURL is where the buyer lands after paying.
	SuccessURL string
	// CancelURL is where the buyer lands after abandoning.
	CancelURL string
	// Metadata is key/value pairs echoed back.
	Metadata map[string]string
	// ExpiresAt is when the link stops accepting buyers.
	ExpiresAt time.Time
	// TaxRateID is the organization's tax rate to apply.
	TaxRateID string
	// CheckoutFields are extra questions for the hosted page.
	CheckoutFields []CheckoutField
	// Type is one charge or a subscription; empty takes the server's default.
	Type LinkType
	// BillingInterval is the cadence; required when Type is [LinkTypeSubscription].
	BillingInterval BillingInterval
	// TrialPeriodDays is a free trial's length in days, 1–730, for a subscription link. Zero is no
	// trial and is not sent — Java distinguishes a null Integer from a zero one and refuses the zero;
	// a Go int cannot, and "no trial" is the only reading of zero that is not a request AgentaOS would
	// refuse anyway.
	TrialPeriodDays int
}

// OneTimeLink is a link that takes one payment.
func OneTimeLink(amount payments.Money) CreatePaymentLinkRequest {
	return CreatePaymentLinkRequest{Amount: &amount, Type: LinkTypeOneTime}
}

// SubscriptionLink is a link that starts a subscription when a buyer pays it.
func SubscriptionLink(amount payments.Money, interval BillingInterval) CreatePaymentLinkRequest {
	return CreatePaymentLinkRequest{Amount: &amount, Type: LinkTypeSubscription, BillingInterval: interval}
}

// Validate reports whether this request could be sent.
func (r CreatePaymentLinkRequest) Validate() error {
	if r.Amount == nil {
		return fmt.Errorf("%w: amount must not be nil", ErrInvalidRequest)
	}
	if err := r.Amount.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	if r.Type == LinkTypeSubscription && r.BillingInterval == BillingNone {
		return fmt.Errorf("%w: a subscription payment link needs a billingInterval", ErrInvalidRequest)
	}
	if r.TrialPeriodDays != 0 && (r.TrialPeriodDays < MinTrialDays || r.TrialPeriodDays > MaxTrialDays) {
		return fmt.Errorf("%w: trialPeriodDays must be between %d and %d, got %d",
			ErrInvalidRequest, MinTrialDays, MaxTrialDays, r.TrialPeriodDays)
	}
	for _, field := range r.CheckoutFields {
		if err := field.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// toWire is the request body's fields, camelCase and in a fixed order.
func (r CreatePaymentLinkRequest) toWire() wireObject {
	var amount, currency any
	if r.Amount != nil {
		amount, currency = rawNumber(r.Amount.Amount), r.Amount.Currency
	}
	var expiresAt any
	if !r.ExpiresAt.IsZero() {
		expiresAt = formatInstant(r.ExpiresAt)
	}
	var fields any
	if len(r.CheckoutFields) > 0 {
		wire := make([]wireObject, 0, len(r.CheckoutFields))
		for _, field := range r.CheckoutFields {
			wire = append(wire, field.toWire())
		}
		fields = wire
	}
	var trial any
	if r.TrialPeriodDays != 0 {
		trial = r.TrialPeriodDays
	}
	return wireObject{
		{"amount", amount},
		{"currency", currency},
		{"description", nilIfEmpty(r.Description)},
		{"name", nilIfEmpty(r.Name)},
		{"imageUrl", nilIfEmpty(r.ImageURL)},
		{"webhookUrl", nilIfEmpty(r.WebhookURL)},
		{"successUrl", nilIfEmpty(r.SuccessURL)},
		{"cancelUrl", nilIfEmpty(r.CancelURL)},
		{"metadata", nilIfNoEntries(r.Metadata)},
		{"expiresAt", expiresAt},
		{"taxRateId", nilIfEmpty(r.TaxRateID)},
		{"checkoutFields", fields},
		{"type", nilIfEmpty(string(r.Type))},
		{"billingInterval", nilIfEmpty(string(r.BillingInterval))},
		{"trialPeriodDays", trial},
	}
}

// formatInstant renders a timestamp the way Java's Instant.toString does, so AgentaOS is handed
// exactly what the Java module hands it: UTC, always to whole seconds, and a fraction only when there
// is one — padded to three, six or nine digits, which is what ISO_INSTANT emits and what a plain
// %09d-then-trim would not.
func formatInstant(at time.Time) string {
	utc := at.UTC()
	if utc.Nanosecond() == 0 {
		return utc.Format("2006-01-02T15:04:05Z")
	}
	fraction := fmt.Sprintf("%09d", utc.Nanosecond())
	switch {
	case strings.HasSuffix(fraction, "000000"):
		fraction = fraction[:3]
	case strings.HasSuffix(fraction, "000"):
		fraction = fraction[:6]
	}
	return utc.Format("2006-01-02T15:04:05") + "." + fraction + "Z"
}

func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nilIfNoStrings(values []string) any {
	if len(values) == 0 {
		return nil
	}
	return values
}

func nilIfNoEntries(values map[string]string) any {
	if len(values) == 0 {
		return nil
	}
	return values
}
