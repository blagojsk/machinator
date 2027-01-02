package agentaos

import (
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// Page is one page of a list endpoint: the rows, the total behind them, and whether more remain.
//
// Every list on this gateway answers in this envelope, which is why it is one type rather than three.
// On the wire the flag is has_more; it is read here rather than anywhere else.
type Page[T any] struct {
	// Items are this page's rows, never nil.
	Items []T
	// Total is how many rows match in total, across every page.
	Total int
	// HasMore is whether asking for the next offset would return anything.
	HasMore bool
}

// EmptyPage is an empty page, for a list that matched nothing.
func EmptyPage[T any]() Page[T] { return Page[T]{Items: []T{}} }

// pageFrom is one page read from a gateway response, each row mapped by mapper.
//
// The mapper answers an error because reading a subscription can fail on a currency whose minor-unit
// exponent AgentaOS has never stated, and a page that silently dropped such a row would under-report
// what the merchant has.
func pageFrom[T any](body map[string]any, mapper func(map[string]any) (T, error)) (Page[T], error) {
	rows := jsonObjects(body, "items")
	items := make([]T, 0, len(rows))
	for _, row := range rows {
		item, err := mapper(row)
		if err != nil {
			return Page[T]{}, err
		}
		items = append(items, item)
	}
	total, _ := jsonInteger(body, "total")
	return Page[T]{Items: items, Total: int(total), HasMore: jsonBool(body, "has_more")}, nil
}

// Checkout is one checkout session, as /api/v1/gateway/sessions returns it.
//
// Two identifiers, and they are not interchangeable. ID is the row's primary key; SessionID is what
// every later call keys on — retrieve, cancel, and the checkout.session.completed webhook — and is
// therefore what this adapter persists as the checkout reference.
//
// The response is read as it arrives: snake_case. The SDK camel-cases responses in its HTTP layer, so
// its TypeScript field names describe what a JavaScript caller sees, not what the server sent.
type Checkout struct {
	// ID is the session row's own identifier.
	ID string
	// PaymentLinkID is the link this session was opened against, or empty for a link-less session.
	PaymentLinkID string
	// OrgID is the AgentaOS organization.
	OrgID string
	// SessionID is the handle every later call and the webhook use; never blank.
	SessionID string
	// CheckoutURL is where to send the buyer's browser.
	CheckoutURL string
	// X402URL is the same purchase offered over HTTP 402, for a payer that is not a browser.
	//
	// Provisional: types.ts declares x402Url on Checkout, but a source comment in
	// packages/wallet/src/mcp/tools/pay-create-checkout.ts says it "exists at runtime but may not be
	// in the published types yet" and casts around it — the two disagree about which deployments
	// actually return it.
	X402URL string
	// Status is where the session got to.
	Status CheckoutStatus
	// SellerMode is how it settles — derived by the server, never sent.
	SellerMode SellerMode
	// AmountOverride is what this session charges when it overrides its link's price, else nil.
	AmountOverride *payments.Money
	// Currency is the ISO 4217 code the session is denominated in.
	Currency string
	// Metadata is the merchant's own key/value pairs, echoed back.
	Metadata map[string]string
	// SuccessURL is where the buyer lands after paying.
	SuccessURL string
	// CancelURL is where the buyer lands after abandoning.
	CancelURL string
	// InvoiceID is the invoice raised for this session, once there is one.
	InvoiceID string
	// InvoiceNumber is that invoice's human-readable number.
	InvoiceNumber string
	// ExpiresAt is when an unpaid session stops accepting the buyer.
	ExpiresAt time.Time
	// CreatedAt is when it was opened.
	CreatedAt time.Time
	// UpdatedAt is when it last changed.
	UpdatedAt time.Time
}

// checkoutFrom is one session read from a gateway response.
func checkoutFrom(body map[string]any) Checkout {
	currency := jsonString(body, "currency")
	override, _ := jsonDecimal(body, "amount_override")
	return Checkout{
		ID:             jsonString(body, "id"),
		PaymentLinkID:  jsonString(body, "payment_link_id"),
		OrgID:          jsonString(body, "org_id"),
		SessionID:      jsonString(body, "session_id"),
		CheckoutURL:    jsonString(body, "checkout_url"),
		X402URL:        jsonString(body, "x402_url"),
		Status:         CheckoutStatusFromWire(jsonString(body, "status")),
		SellerMode:     SellerModeFromWire(jsonString(body, "seller_mode")),
		AmountOverride: moneyFromMajorUnits(override, currency),
		Currency:       currency,
		Metadata:       jsonStringMap(body, "metadata"),
		SuccessURL:     jsonString(body, "success_url"),
		CancelURL:      jsonString(body, "cancel_url"),
		InvoiceID:      jsonString(body, "invoice_id"),
		InvoiceNumber:  jsonString(body, "invoice_number"),
		ExpiresAt:      jsonTime(body, "expires_at"),
		CreatedAt:      jsonTime(body, "created_at"),
		UpdatedAt:      jsonTime(body, "updated_at"),
	}
}

// MachinePayment is the HTTP 402 entry point and whether this session has one.
//
// The two-value form rather than the bare field because it is the one part of this struct a caller
// might publish as a link, and a session without one would otherwise publish an empty href.
func (c Checkout) MachinePayment() (string, bool) {
	return c.X402URL, c.X402URL != ""
}

// PaymentLink is one payment link, as /api/v1/gateway/payment-links returns it.
//
// A link of [LinkTypeSubscription] is what this SPI calls a plan: it carries the price and the
// cadence, and a buyer paying it is the only way a subscription comes into existence here. Its ID is
// what a [payments.PaymentIntent] PlanRef names.
type PaymentLink struct {
	// ID is the link's identifier — the plan reference; never blank.
	ID string
	// OrgID is the AgentaOS organization.
	OrgID string
	// Amount is the price, in major units, with its currency.
	Amount *payments.Money
	// Description is what the buyer is paying for.
	Description string
	// Name is the link's display name, which becomes the subscription's plan name.
	Name string
	// ImageURL is an image for the hosted page.
	ImageURL string
	// Status is whether it still accepts buyers.
	Status PaymentLinkStatus
	// SellerMode is how it settles — derived by the server, never sent.
	SellerMode SellerMode
	// Type is one charge or a subscription.
	Type LinkType
	// BillingInterval is the cadence, for a subscription link.
	BillingInterval BillingInterval
	// TrialPeriodDays is a free trial's length in days, or nil when the link states none.
	TrialPeriodDays *int
	// CheckoutURL is the link a buyer opens.
	CheckoutURL string
	// Metadata is the merchant's own key/value pairs.
	Metadata map[string]string
	// CheckoutFields are extra questions the hosted page asks.
	CheckoutFields []CheckoutField
	// WebhookURL is where AgentaOS POSTs events for sessions opened against this link.
	WebhookURL string
	// SuccessURL is where the buyer lands after paying.
	SuccessURL string
	// CancelURL is where the buyer lands after abandoning.
	CancelURL string
	// TaxRateID is the tax rate applied.
	TaxRateID string
	// PaymentCount is how many payments this link has taken, or nil when the server did not say.
	PaymentCount *int
	// ExpiresAt is when the link stops accepting buyers.
	ExpiresAt time.Time
	// CreatedAt is when it was created.
	CreatedAt time.Time
	// UpdatedAt is when it last changed.
	UpdatedAt time.Time
}

// paymentLinkFrom is one link read from a gateway response.
func paymentLinkFrom(body map[string]any) PaymentLink {
	amount, _ := jsonDecimal(body, "amount")
	rows := jsonObjects(body, "checkout_fields")
	fields := make([]CheckoutField, 0, len(rows))
	for _, row := range rows {
		fields = append(fields, checkoutFieldFrom(row))
	}
	return PaymentLink{
		ID:              jsonString(body, "id"),
		OrgID:           jsonString(body, "org_id"),
		Amount:          moneyFromMajorUnits(amount, jsonString(body, "currency")),
		Description:     jsonString(body, "description"),
		Name:            jsonString(body, "name"),
		ImageURL:        jsonString(body, "image_url"),
		Status:          PaymentLinkStatusFromWire(jsonString(body, "status")),
		SellerMode:      SellerModeFromWire(jsonString(body, "seller_mode")),
		Type:            LinkTypeFromWire(jsonString(body, "type")),
		BillingInterval: BillingIntervalFromWire(jsonString(body, "billing_interval")),
		TrialPeriodDays: optionalInt(body, "trial_period_days"),
		CheckoutURL:     jsonString(body, "checkout_url"),
		Metadata:        jsonStringMap(body, "metadata"),
		CheckoutFields:  fields,
		WebhookURL:      jsonString(body, "webhook_url"),
		SuccessURL:      jsonString(body, "success_url"),
		CancelURL:       jsonString(body, "cancel_url"),
		TaxRateID:       jsonString(body, "tax_rate_id"),
		PaymentCount:    optionalInt(body, "payment_count"),
		ExpiresAt:       jsonTime(body, "expires_at"),
		CreatedAt:       jsonTime(body, "created_at"),
		UpdatedAt:       jsonTime(body, "updated_at"),
	}
}

// AsPlan is this link as the SPI's plan: its id, and its display name where it has one.
func (l PaymentLink) AsPlan() payments.Plan {
	return payments.Plan{Ref: l.ID, Name: l.Name}
}

// Subscription is one subscription, as /api/v1/gateway/subscriptions lists it.
//
// There is no endpoint that creates one of these and none that retrieves one by id — a subscription
// begins when a buyer pays a [LinkTypeSubscription] link, and reading one back means paging the list.
//
// RawStatus is AgentaOS's own word, kept verbatim, and [Subscription.Status] is what this SPI makes of
// it. Both, because a status this adapter maps to [payments.StatusUnknown] is only actionable by an
// operator who can see what the gateway actually said.
//
// Its price arrives in integer MINOR units, unlike a checkout's or a payment link's — the conversion
// happens here rather than at a call site that cannot know which convention it is holding.
type Subscription struct {
	// ID is AgentaOS's identifier for the subscription; what reconcile and cancel key on.
	ID string
	// CustomerEmail is the subscriber's email, the only subscriber identifier on this record.
	CustomerEmail string
	// CustomerName is the subscriber's name.
	CustomerName string
	// PlanName is the plan's display name.
	PlanName string
	// LinkID is the payment link the subscription is on; the plan's reference.
	LinkID string
	// BillingInterval is the cadence.
	BillingInterval BillingInterval
	// RawStatus is AgentaOS's status string, mirrored from Stripe.
	RawStatus string
	// Amount is the per-cycle price, converted from integer minor units.
	Amount *payments.Money
	// CurrentPeriodEnd is when the paid period ends — the date a licence gate writes down.
	CurrentPeriodEnd time.Time
	// StripeSubscriptionID is the underlying Stripe subscription, for a support conversation.
	StripeSubscriptionID string
	// CancelAtPeriodEnd is whether a cancellation is booked but has not taken hold.
	CancelAtPeriodEnd bool
	// CanceledAt is when a cancellation was requested.
	CanceledAt time.Time
	// EffectiveCancelDate is when it takes or took effect.
	EffectiveCancelDate time.Time
	// PendingPlanChange is a booked plan change, or nil.
	PendingPlanChange *PendingPlanChange
}

// subscriptionFrom is one subscription read from a gateway response.
func subscriptionFrom(body map[string]any) (Subscription, error) {
	currency := jsonString(body, "currency")
	minor, present := jsonInteger(body, "unit_amount_minor")
	amount, err := moneyFromMinorUnits(minor, present, currency)
	if err != nil {
		return Subscription{}, err
	}
	pending, err := pendingPlanChangeFrom(jsonObject(body, "pending_plan_change"), currency)
	if err != nil {
		return Subscription{}, err
	}
	return Subscription{
		ID:                   jsonString(body, "id"),
		CustomerEmail:        jsonString(body, "customer_email"),
		CustomerName:         jsonString(body, "customer_name"),
		PlanName:             jsonString(body, "plan_name"),
		LinkID:               jsonString(body, "link_id"),
		BillingInterval:      BillingIntervalFromWire(jsonString(body, "billing_interval")),
		RawStatus:            jsonString(body, "status"),
		Amount:               amount,
		CurrentPeriodEnd:     jsonTime(body, "current_period_end"),
		StripeSubscriptionID: jsonString(body, "stripe_subscription_id"),
		CancelAtPeriodEnd:    jsonBool(body, "cancel_at_period_end"),
		CanceledAt:           jsonTime(body, "canceled_at"),
		EffectiveCancelDate:  jsonTime(body, "effective_cancel_date"),
		PendingPlanChange:    pending,
	}, nil
}

// Status is this subscription's state in the SPI's vocabulary. Never empty.
func (s Subscription) Status() payments.SubscriptionStatus {
	return SubscriptionStatusToSPI(s.RawStatus)
}

// Plan is the plan it is on, or nil when AgentaOS named no link.
func (s Subscription) Plan() *payments.Plan {
	return planFor(s.LinkID, s.PlanName)
}

// ToSnapshot is this subscription as the SPI's snapshot.
//
// observedAt is the moment the gateway answered, not the moment a caller asks for it, and it is what
// makes two snapshots comparable when a reconcile races a webhook.
//
// The subscriber is identified by email: it is the only handle on this record, since AgentaOS's
// customer id lives on the customers list and nothing joins the two.
func (s Subscription) ToSnapshot(observedAt time.Time) payments.SubscriptionSnapshot {
	return payments.SubscriptionSnapshot{
		SubscriptionRef:     s.ID,
		Status:              s.Status(),
		Plan:                s.Plan(),
		Amount:              s.Amount,
		CurrentPeriodEnd:    s.CurrentPeriodEnd,
		CancelAtPeriodEnd:   s.CancelAtPeriodEnd,
		EffectiveCancelDate: s.EffectiveCancelDate,
		CustomerRef:         s.CustomerEmail,
		ObservedAt:          observedAt,
	}
}

// PendingPlanChange is a plan change that has been agreed but has not taken hold yet.
//
// Its presence on a subscription is the whole difference between a subscription.updated this adapter
// can name and one it cannot: a downgrade is booked now and applied at EffectiveAt, and until then the
// subscriber keeps what they paid for.
type PendingPlanChange struct {
	// LinkID is the payment link the subscription is moving to; the new plan's reference.
	LinkID string
	// PlanName is that link's display name, or empty.
	PlanName string
	// Amount is the new per-cycle price, converted from integer minor units.
	Amount *payments.Money
	// EffectiveAt is when the new plan takes over.
	EffectiveAt time.Time
}

// pendingPlanChangeFrom is one pending change read from a subscription's pending_plan_change.
func pendingPlanChangeFrom(body map[string]any, currency string) (*PendingPlanChange, error) {
	if body == nil {
		return nil, nil
	}
	minor, present := jsonInteger(body, "unit_amount_minor")
	amount, err := moneyFromMinorUnits(minor, present, currency)
	if err != nil {
		return nil, err
	}
	return &PendingPlanChange{
		LinkID:      jsonString(body, "link_id"),
		PlanName:    jsonString(body, "plan_name"),
		Amount:      amount,
		EffectiveAt: jsonTime(body, "effective_at"),
	}, nil
}

// AsPlan is the plan being moved to, or nil when the payload named no link.
func (c PendingPlanChange) AsPlan() *payments.Plan {
	return planFor(c.LinkID, c.PlanName)
}

// CancelSubscriptionResult is what POST /api/v1/gateway/subscriptions/{id}/cancel answers with.
//
// Four fields, and none of them is the plan or the price — a cancellation tells you when access ends,
// not what was being sold. EffectiveCancelDate is the date to write down.
type CancelSubscriptionResult struct {
	// RawStatus is AgentaOS's status string after the cancellation.
	RawStatus string
	// CurrentPeriodEnd is when the paid period ends.
	CurrentPeriodEnd time.Time
	// CancelAtPeriodEnd is whether the cancellation was deferred to that date.
	CancelAtPeriodEnd bool
	// EffectiveCancelDate is when access actually ends.
	EffectiveCancelDate time.Time
}

// cancelSubscriptionResultFrom is one result read from a gateway response.
func cancelSubscriptionResultFrom(body map[string]any) CancelSubscriptionResult {
	return CancelSubscriptionResult{
		RawStatus:           jsonString(body, "status"),
		CurrentPeriodEnd:    jsonTime(body, "current_period_end"),
		CancelAtPeriodEnd:   jsonBool(body, "cancel_at_period_end"),
		EffectiveCancelDate: jsonTime(body, "effective_cancel_date"),
	}
}

// Status is the state AgentaOS left the subscription in, in the SPI's vocabulary. Never empty.
func (r CancelSubscriptionResult) Status() payments.SubscriptionStatus {
	return SubscriptionStatusToSPI(r.RawStatus)
}

// ToSnapshot is this result as the SPI's snapshot of the subscription it names.
func (r CancelSubscriptionResult) ToSnapshot(
	subscriptionRef string, observedAt time.Time) payments.SubscriptionSnapshot {
	return payments.SubscriptionSnapshot{
		SubscriptionRef:     subscriptionRef,
		Status:              r.Status(),
		CurrentPeriodEnd:    r.CurrentPeriodEnd,
		CancelAtPeriodEnd:   r.CancelAtPeriodEnd,
		EffectiveCancelDate: r.EffectiveCancelDate,
		ObservedAt:          observedAt,
	}
}

// Customer is one buyer who has paid this organization, as /api/v1/gateway/customers lists it.
//
// Read-only and list-only: AgentaOS creates these itself from completed checkouts, and there is no
// endpoint that makes, changes or retrieves one.
type Customer struct {
	// ID is the customer's identifier.
	ID string
	// Email is their email address, which is what a subscription record names them by.
	Email string
	// Name is their name.
	Name string
	// Country is ISO 3166-1 alpha-2.
	Country string
	// VATNumber is their VAT identification number, for a business buyer.
	VATNumber string
	// StripeCustomerID is the underlying Stripe customer, for a support conversation.
	StripeCustomerID string
	// CreatedAt is when they first paid.
	CreatedAt time.Time
}

// customerFrom is one customer read from a gateway response.
func customerFrom(body map[string]any) (Customer, error) {
	return Customer{
		ID:               jsonString(body, "id"),
		Email:            jsonString(body, "email"),
		Name:             jsonString(body, "name"),
		Country:          jsonString(body, "country"),
		VATNumber:        jsonString(body, "vat_number"),
		StripeCustomerID: jsonString(body, "stripe_customer_id"),
		CreatedAt:        jsonTime(body, "created_at"),
	}, nil
}

// ToSPI is this buyer in the SPI's vocabulary, for an intent that reuses what AgentaOS already knows.
func (c Customer) ToSPI() payments.Customer {
	return payments.Customer{
		Reference:   c.ID,
		Email:       c.Email,
		Name:        c.Name,
		CountryCode: c.Country,
		VATNumber:   c.VATNumber,
	}
}

// planFor is a plan from a link id and a display name, or nil when there is no link to name.
func planFor(linkID, planName string) *payments.Plan {
	if strings.TrimSpace(linkID) == "" {
		return nil
	}
	return &payments.Plan{Ref: linkID, Name: planName}
}

// optionalInt is one integer field as a pointer, nil when the field is absent or unreadable — the
// difference between "no trial" and "a trial of zero days", which the wire draws and an int does not.
func optionalInt(body map[string]any, key string) *int {
	value, present := jsonInteger(body, key)
	if !present {
		return nil
	}
	narrowed := int(value)
	return &narrowed
}
