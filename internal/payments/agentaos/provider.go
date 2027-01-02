package agentaos

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// ProviderID is the id every event, error and log line from this adapter carries.
const ProviderID = "agentaos"

// MerchantReferenceKey is the metadata key a caller's own order reference travels in.
//
// AgentaOS has no merchant-reference field. Metadata is the only channel from a checkout back to the
// webhook that reports it paid, so the reference rides in there and is read out again on
// [payments.CheckoutCompleted] MerchantReference. It stays in that event's Metadata as well, because
// that map is what the provider returned and editing it would misreport what was sent.
//
// Provisional: CreateCheckoutParams and CheckoutCompletedData each declare a metadata map in
// packages/pay/src/types.ts, but nothing in packages/pay/src shows the one arriving in the other; a
// merchant reference riding in metadata rests on that assumed round trip.
const MerchantReferenceKey = "merchantReference"

// acknowledgement is what a handler answers an AgentaOS webhook with: it wants a 2xx and does not read
// the response body.
const acknowledgement = ""

// maxReconcilePages bounds [Provider.Reconcile], because has_more that never turns false would
// otherwise page forever against a live payments API.
const maxReconcilePages = 100

// capabilities is what this adapter implements, and it never changes for the life of a provider.
var capabilities = []payments.Capability{
	payments.CapabilityHostedCheckout,
	payments.CapabilityRecurringCheckout,
	payments.CapabilityMachinePaymentURL,
	payments.CapabilityWebhookSignature,
	payments.CapabilitySubscriptions,
	payments.CapabilityCancelAtPeriodEnd,
	payments.CapabilityReconcile,
	payments.CapabilityPlanChange,
}

// Provider is AgentaOS, spoken through this SPI.
//
// # What it can and cannot do
//
// It has no refund. Not "an undocumented one", not "one behind a flag" — there is no refund, reverse
// or payment-reversal call anywhere in the SDK, and the changelog describes cancellation as explicitly
// not refunding. [Provider.Refund] therefore refuses by name rather than inventing an endpoint to
// call, and [payments.CapabilityRefund] is absent from [Provider.Capabilities].
//
// It also stores no instrument a caller can charge later ([payments.CapabilityTokenization] is
// absent): recurring charges happen because a subscription exists, not because a token does.
//
// # Subscriptions arrive sideways
//
// There is no call that creates a subscription. One begins when a buyer pays a payment link of type
// subscription, so a recurring [payments.PaymentIntent] must name that link as its PlanRef; a bare
// [payments.Recurrence] cannot be served and is refused by name. See [Provider.StartCheckout].
//
// # Event identity
//
// AgentaOS's payloads carry no event id, so every event's EventID is synthesised — [EventID] states
// the rule exactly. Its OccurredAt is the timestamp inside the signature header, which is the only
// time AgentaOS states about a delivery. The acknowledgement is the empty string.
type Provider struct {
	client   *Client
	verifier *WebhookVerifier
	now      func() time.Time
}

// Provider implements the SPI; a method that drifts out of shape fails to compile rather than at the
// one call site that happened to use the interface.
var _ payments.Provider = (*Provider)(nil)

// NewProvider is the usual construction: a client and a verifier built from one configuration.
//
// A configuration with no webhook secret yields no verifier, and [Provider.HandleWebhook] then refuses
// every request rather than reading one it cannot authenticate. An integration that only opens
// checkouts and polls needs no secret, and failing at startup for the want of one it will never use
// would be a puzzle with no cause.
func NewProvider(config Config) (*Provider, error) {
	client, err := NewClient(config)
	if err != nil {
		return nil, err
	}
	var verifier *WebhookVerifier
	if config.VerifiesWebhooks() {
		verifier, err = NewWebhookVerifierWithClock(config.WebhookSecret, config.WebhookTolerance, nil)
		if err != nil {
			return nil, err
		}
	}
	return NewProviderWith(client, verifier, nil)
}

// NewProviderWith is a provider over a client, a verifier and a clock a test can pin.
//
// A nil verifier is an adapter that refuses every webhook; a nil now is [time.Now]. The Java
// constructor refuses a null clock outright — here an absent clock means the system one, which is what
// every other optional dependency in this package does and what a Go caller expects.
func NewProviderWith(client *Client, verifier *WebhookVerifier, now func() time.Time) (*Provider, error) {
	if client == nil {
		return nil, fmt.Errorf("%w: client must not be nil", ErrInvalidConfig)
	}
	if now == nil {
		now = time.Now
	}
	return &Provider{client: client, verifier: verifier, now: now}, nil
}

// ID is this adapter's stable identifier.
func (p *Provider) ID() string { return ProviderID }

// Capabilities is what this provider can do, as a copy a caller may sort or append to.
func (p *Provider) Capabilities() []payments.Capability { return slices.Clone(capabilities) }

// Client is the underlying client, for the calls this SPI has no vocabulary for.
func (p *Provider) Client() *Client { return p.client }

// ---------------------------------------------------------------- checkout

// StartCheckout opens a hosted checkout.
//
// A one-off intent becomes a link-less session carrying its own amount and currency. A RECURRING
// intent becomes a session against the payment link its PlanRef names — and needs one, because
// AgentaOS creates a subscription only when a buyer pays a subscription link. An intent that carries a
// [payments.Recurrence] and no PlanRef is refused with a message saying to create the link first;
// anything else would sell a single charge where a subscription was asked for.
//
// A Recurrence that IS supplied alongside a link is checked against what AgentaOS can express —
// monthly or yearly, nothing else — without a round trip. Whether it matches that particular link's
// own interval is the server's to enforce; asking would put a second request on the buyer's critical
// path to duplicate a check that happens anyway.
//
// The intent's ErrorURL is dropped: AgentaOS has two return URLs, not three.
//
// The intent is validated here because a Go struct is always constructible, where the Java record
// refuses to exist in an invalid state. An adapter that skipped the check would send a body with no
// price in it.
func (p *Provider) StartCheckout(
	ctx context.Context, intent payments.PaymentIntent) (payments.RedirectTarget, error) {
	if err := intent.Validate(); err != nil {
		return payments.RedirectTarget{}, err
	}
	request, err := checkoutRequestFor(intent)
	if err != nil {
		return payments.RedirectTarget{}, err
	}

	metadata := intent.MetadataCopy()
	metadata[MerchantReferenceKey] = intent.MerchantReference
	request.Description = intent.Description
	request.Metadata = metadata
	request.WebhookURL = intent.CallbackURL
	request.SuccessURL = intent.SuccessURL
	request.CancelURL = intent.CancelURL
	if intent.Customer != nil {
		request.BuyerEmail = intent.Customer.Email
		request.BuyerName = intent.Customer.Name
		request.BuyerCountry = intent.Customer.CountryCode
		request.BuyerVAT = intent.Customer.VATNumber
	}

	checkout, err := p.client.CreateCheckoutWithKey(ctx, request, intent.MerchantReference)
	if err != nil {
		return payments.RedirectTarget{}, err
	}
	if strings.TrimSpace(checkout.CheckoutURL) == "" {
		return payments.RedirectTarget{}, &payments.ProviderError{
			Message: "AgentaOS opened session " + checkout.SessionID + " but returned no checkout_url," +
				" so there is nowhere to send the buyer.",
			Provider: ProviderID,
			Code:     "malformed_response",
		}
	}
	return payments.RedirectTarget{
		RedirectURL:       checkout.CheckoutURL,
		MachinePaymentURL: checkout.X402URL,
		CheckoutRef:       checkout.SessionID,
	}, nil
}

// checkoutRequestFor is the session an intent asks for, or the reason AgentaOS cannot open one.
func checkoutRequestFor(intent payments.PaymentIntent) (CreateCheckoutRequest, error) {
	if !intent.IsRecurring() {
		return CheckoutForAmount(*intent.Amount), nil
	}
	if strings.TrimSpace(intent.PlanRef) == "" {
		return CreateCheckoutRequest{}, &payments.ProviderError{
			Message: "AgentaOS creates a subscription only when a buyer pays a payment link of type" +
				" \"subscription\"; there is no API that creates one. Create that link, then pass its id" +
				" as the intent's planRef — a Recurrence on its own cannot be served.",
			Provider: ProviderID,
			Code:     "recurrence_without_plan",
		}
	}
	if intent.Recurrence != nil && BillingIntervalFor(intent.Recurrence) == BillingNone {
		return CreateCheckoutRequest{}, &payments.ProviderError{
			Message: fmt.Sprintf(
				"AgentaOS bills monthly or yearly and nothing else, so a period of %d %s cannot be"+
					" expressed. Rounding it would bill the subscriber on a schedule they did not agree to.",
				intent.Recurrence.PeriodLength, intent.Recurrence.Unit),
			Provider: ProviderID,
			Code:     "unsupported_recurrence",
		}
	}
	return CheckoutForLink(intent.PlanRef), nil
}

// ---------------------------------------------------------------- webhooks

// HandleWebhook verifies an inbound webhook and turns it into one event.
//
// The mapping, and why each one:
//
//   - checkout.session.completed becomes [payments.CheckoutCompleted].
//   - subscription.created becomes [payments.SubscriptionCreated]; subscription.renewed becomes
//     [payments.SubscriptionRenewed].
//   - subscription.payment_failed becomes [payments.PaymentFailed] carrying [payments.StatusPastDue]
//     while retries continue, but [payments.DunningExhausted] once the payload's own status has gone
//     terminal (unpaid or canceled). The payload carries no attempt counter, so its status is the only
//     signal that says the retries have stopped — and acting on the wrong one either revokes access
//     from somebody whose card is about to work, or keeps serving somebody who is never going to pay.
//     See [DunningIsOver].
//   - subscription.canceled becomes [payments.SubscriptionCancelled], its timing read from
//     cancelAtPeriodEnd and its date from effectiveCancelDate, then currentPeriodEnd, then the
//     signature's own timestamp.
//   - subscription.updated becomes [payments.SubscriptionPlanChanged] when a pendingPlan is present
//     and names a link, and [payments.UnknownEvent] otherwise. The event says only that SOMETHING
//     changed; without a pending plan it might be the payment method, the quantity or a cancellation
//     being withdrawn, and turning any of those into a plan change would put a fabricated entitlement
//     into a consumer's ledger.
//   - send.completed and send.failed become [payments.UnknownEvent]. These are the wallet rail: money
//     leaving the merchant's own wallet, not a buyer paying them. Mapping them to
//     [payments.PaymentSucceeded] or [payments.PaymentFailed] would record an inbound payment for
//     money that went the other way. The event is kept, with its type and its raw payload, so a
//     consumer that does run that rail can still see it.
//   - Anything else becomes [payments.UnknownEvent] with the raw payload.
//
// A payload that is not JSON, or that is missing the identifier its event needs, also becomes an
// [payments.UnknownEvent]: it authenticated, so it is a fact worth keeping, and there is nothing
// honest to turn it into.
//
// The context is unused: verification and mapping reach nothing. It is on the signature because the
// SPI puts it there, and because an adapter that later has to ask the gateway something must not
// change its shape to do it.
func (p *Provider) HandleWebhook(
	_ context.Context, webhook payments.InboundWebhook) (payments.Event, error) {
	if p.verifier == nil {
		return nil, &payments.WebhookVerificationError{
			Message: "AgentaOS webhook rejected: no webhook secret is configured, so nothing can be" +
				" verified.",
			Provider:   ProviderID,
			ReasonCode: "no_webhook_secret",
		}
	}
	signedAt, err := p.verifier.Verify(webhook)
	if err != nil {
		return nil, err
	}
	occurredAt := time.Unix(signedAt, 0).UTC()
	raw := webhook.BodyAsString()

	body, err := parseObject(raw)
	if err != nil {
		return unknownEvent("", "", signedAt, occurredAt, raw), nil
	}
	rawType := jsonString(body, "type")
	// The webhook body never passes through the SDK's HTTP layer, so it is not snake-cased the way a
	// REST response is and types.ts names its fields in camelCase. Aliasing both spellings is how this
	// survives being wrong about which; the aliases stop at the top level, so a merchant's own metadata
	// keys are left exactly as they were sent.
	data := withCamelAliases(jsonObject(body, "data"))

	switch EventTypeFromWire(rawType) {
	case EventCheckoutSessionCompleted:
		return checkoutCompleted(data, rawType, signedAt, occurredAt, raw), nil
	case EventSubscriptionCreated:
		return subscriptionCreated(data, rawType, signedAt, occurredAt, raw), nil
	case EventSubscriptionRenewed:
		return subscriptionRenewed(data, rawType, signedAt, occurredAt, raw), nil
	case EventSubscriptionPaymentFailed:
		return subscriptionPaymentFailed(data, rawType, signedAt, occurredAt, raw), nil
	case EventSubscriptionCanceled:
		return subscriptionCancelled(data, rawType, signedAt, occurredAt, raw), nil
	case EventSubscriptionUpdated:
		return subscriptionUpdated(data, rawType, signedAt, occurredAt, raw), nil
	case EventSendCompleted, EventSendFailed:
		return unknownEvent(rawType, jsonString(data, "transactionId"), signedAt, occurredAt, raw), nil
	default:
		return unknownEvent(rawType, "", signedAt, occurredAt, raw), nil
	}
}

// ---------------------------------------------------------------- subscriptions

// Reconcile is the gateway's current view of one subscription.
//
// Implemented by paging GET /api/v1/gateway/subscriptions until the id turns up, because there is no
// retrieve endpoint — the SDK's subscriptions resource has list, cancel, invoices and the plan-change
// pair, and nothing that fetches one subscription by id. A retrieve may well exist on the server;
// guessing its path here would mean a 404 at reconcile time on an integration that had passed every
// test.
//
// A subscription no page contains is a [payments.ProviderError] with code not_found.
//
// Provisional: packages/pay/src/resources/subscriptions.ts declares list, cancel, invoices,
// previewPlanChange and changePlan and no retrieve, so this pages the list; whether the server exposes
// GET /api/v1/gateway/subscriptions/{id} is unknown.
func (p *Provider) Reconcile(
	ctx context.Context, subscriptionRef string) (payments.SubscriptionSnapshot, error) {
	if err := requireRef(subscriptionRef, "subscriptionRef"); err != nil {
		return payments.SubscriptionSnapshot{}, err
	}
	pageSize := p.client.Config().PageSize
	offset := 0
	for range maxReconcilePages {
		page, err := p.client.ListSubscriptions(ctx, pageSize, offset)
		if err != nil {
			return payments.SubscriptionSnapshot{}, err
		}
		for _, subscription := range page.Items {
			if subscription.ID == subscriptionRef {
				return subscription.ToSnapshot(p.now()), nil
			}
		}
		if !page.HasMore || len(page.Items) == 0 {
			return payments.SubscriptionSnapshot{}, &payments.ProviderError{
				Message: "AgentaOS listed no subscription with id \"" + subscriptionRef +
					"\" for this organization.",
				Provider: ProviderID,
				Code:     "not_found",
			}
		}
		offset += len(page.Items)
	}
	return payments.SubscriptionSnapshot{}, &payments.ProviderError{
		Message: fmt.Sprintf(
			"AgentaOS still reported more subscriptions after %d pages while looking for %q; giving up"+
				" rather than paging indefinitely.", maxReconcilePages, subscriptionRef),
		Provider: ProviderID,
		Code:     "reconcile_exhausted",
	}
}

// CancelSubscription cancels a subscription, now or at the end of the paid period.
//
// The returned snapshot's EffectiveCancelDate is the date access is owed until. It carries no plan and
// no price: the cancel response states neither, and inventing them from a second request would report
// a plan that may have changed since.
func (p *Provider) CancelSubscription(
	ctx context.Context, subscriptionRef string, atPeriodEnd bool) (payments.SubscriptionSnapshot, error) {
	if err := requireRef(subscriptionRef, "subscriptionRef"); err != nil {
		return payments.SubscriptionSnapshot{}, err
	}
	result, err := p.client.CancelSubscription(ctx, subscriptionRef, atPeriodEnd)
	if err != nil {
		return payments.SubscriptionSnapshot{}, err
	}
	return result.ToSnapshot(subscriptionRef, p.now()), nil
}

// Refund always refuses: AgentaOS has no refund API.
func (p *Provider) Refund(
	_ context.Context, _ payments.RefundRequest) (payments.RefundReceipt, error) {
	return payments.RefundReceipt{}, &payments.UnsupportedCapabilityError{
		Provider:   ProviderID,
		Capability: payments.CapabilityRefund,
	}
}

// ---------------------------------------------------------------- event mapping

func checkoutCompleted(
	data map[string]any, rawType string, signedAt int64, occurredAt time.Time, raw string) payments.Event {
	sessionID := jsonString(data, "sessionId")
	if strings.TrimSpace(sessionID) == "" {
		return unknownEvent(rawType, "", signedAt, occurredAt, raw)
	}
	metadata := jsonStringMap(data, "metadata")
	return payments.CheckoutCompleted{
		EventHeader:       eventHeader(rawType, sessionID, signedAt, occurredAt, raw),
		CheckoutRef:       sessionID,
		MerchantReference: metadata[MerchantReferenceKey],
		// The amount is a STRING here, where the REST resources send a decimal number.
		Amount: moneyFromMajorUnits(jsonString(data, "amount"), jsonString(data, "currency")),
		// The on-chain transaction is the only payment handle a completed checkout carries, and a card
		// ("mor") settlement has none at all.
		PaymentRef: jsonString(data, "txHash"),
		Metadata:   metadata,
	}
}

func subscriptionCreated(
	data map[string]any, rawType string, signedAt int64, occurredAt time.Time, raw string) payments.Event {
	id := jsonString(data, "id")
	if strings.TrimSpace(id) == "" {
		return unknownEvent(rawType, "", signedAt, occurredAt, raw)
	}
	return payments.SubscriptionCreated{
		EventHeader:      eventHeader(rawType, id, signedAt, occurredAt, raw),
		SubscriptionRef:  id,
		Status:           SubscriptionStatusToSPI(jsonString(data, "status")),
		Plan:             webhookPlan(data),
		Amount:           webhookAmount(data),
		CurrentPeriodEnd: jsonTime(data, "currentPeriodEnd"),
		// No trial end is reported. currentPeriodEnd on a trialing subscription is very probably it,
		// but "very probably" is not what a licence gate should be told.
		CustomerRef: jsonString(data, "customerEmail"),
	}
}

func subscriptionRenewed(
	data map[string]any, rawType string, signedAt int64, occurredAt time.Time, raw string) payments.Event {
	id := jsonString(data, "id")
	currentPeriodEnd := jsonTime(data, "currentPeriodEnd")
	// The new expiry IS the event. Substituting a computed date would write a wrong one into a licence
	// gate, so a renewal that does not state it stays an unknown fact rather than a wrong one.
	if strings.TrimSpace(id) == "" || currentPeriodEnd.IsZero() {
		return unknownEvent(rawType, id, signedAt, occurredAt, raw)
	}
	return payments.SubscriptionRenewed{
		EventHeader:      eventHeader(rawType, id, signedAt, occurredAt, raw),
		SubscriptionRef:  id,
		Status:           SubscriptionStatusToSPI(jsonString(data, "status")),
		CurrentPeriodEnd: currentPeriodEnd,
		Plan:             webhookPlan(data),
		Amount:           webhookAmount(data),
	}
}

func subscriptionPaymentFailed(
	data map[string]any, rawType string, signedAt int64, occurredAt time.Time, raw string) payments.Event {
	id := jsonString(data, "id")
	if strings.TrimSpace(id) == "" {
		return unknownEvent(rawType, "", signedAt, occurredAt, raw)
	}
	status := jsonString(data, "status")
	header := eventHeader(rawType, id, signedAt, occurredAt, raw)
	if DunningIsOver(status) {
		return payments.DunningExhausted{
			EventHeader:     header,
			SubscriptionRef: id,
			Status:          SubscriptionStatusToSPI(status),
			Amount:          webhookAmount(data),
		}
	}
	return payments.PaymentFailed{
		EventHeader:        header,
		SubscriptionRef:    id,
		SubscriptionStatus: SubscriptionStatusToSPI(status),
		Amount:             webhookAmount(data),
	}
}

func subscriptionCancelled(
	data map[string]any, rawType string, signedAt int64, occurredAt time.Time, raw string) payments.Event {
	id := jsonString(data, "id")
	if strings.TrimSpace(id) == "" {
		return unknownEvent(rawType, "", signedAt, occurredAt, raw)
	}
	atPeriodEnd := jsonBool(data, "cancelAtPeriodEnd")
	effectiveAt := jsonTime(data, "effectiveCancelDate")
	if effectiveAt.IsZero() && atPeriodEnd {
		effectiveAt = jsonTime(data, "currentPeriodEnd")
	}
	if effectiveAt.IsZero() {
		effectiveAt = occurredAt
	}
	timing := payments.TimingImmediate
	if atPeriodEnd {
		timing = payments.TimingAtPeriodEnd
	}
	return payments.SubscriptionCancelled{
		EventHeader:     eventHeader(rawType, id, signedAt, occurredAt, raw),
		SubscriptionRef: id,
		Status:          SubscriptionStatusToSPI(jsonString(data, "status")),
		Timing:          timing,
		EffectiveAt:     effectiveAt,
	}
}

func subscriptionUpdated(
	data map[string]any, rawType string, signedAt int64, occurredAt time.Time, raw string) payments.Event {
	id := jsonString(data, "id")
	pending := withCamelAliases(jsonObject(data, "pendingPlan"))
	currentLink := jsonString(data, "linkId")
	newLink := jsonString(pending, "linkId")
	if strings.TrimSpace(id) == "" || currentLink == "" || newLink == "" {
		return unknownEvent(rawType, id, signedAt, occurredAt, raw)
	}
	effectiveAt := jsonTime(pending, "effectiveAt")
	if effectiveAt.IsZero() {
		effectiveAt = jsonTime(data, "currentPeriodEnd")
	}
	if effectiveAt.IsZero() {
		effectiveAt = occurredAt
	}
	return payments.SubscriptionPlanChanged{
		EventHeader:     eventHeader(rawType, id, signedAt, occurredAt, raw),
		SubscriptionRef: id,
		Status:          SubscriptionStatusToSPI(jsonString(data, "status")),
		PreviousPlan:    payments.Plan{Ref: currentLink, Name: jsonString(data, "planName")},
		NewPlan:         payments.Plan{Ref: newLink, Name: jsonString(pending, "planName")},
		// A pending plan is booked, not applied: the subscriber keeps what they paid for until the date
		// on it.
		Timing:      payments.TimingAtPeriodEnd,
		EffectiveAt: effectiveAt,
	}
}

func unknownEvent(
	rawType, resourceID string, signedAt int64, occurredAt time.Time, raw string) payments.UnknownEvent {
	return payments.UnknownEvent{
		EventHeader:       eventHeader(rawType, resourceID, signedAt, occurredAt, raw),
		ProviderEventType: rawType,
	}
}

func eventHeader(
	rawType, resourceID string, signedAt int64, occurredAt time.Time, raw string) payments.EventHeader {
	return payments.EventHeader{
		EventID:         EventID(rawType, resourceID, signedAt),
		Provider:        ProviderID,
		OccurredAt:      occurredAt,
		Acknowledgement: acknowledgement,
		RawPayload:      raw,
	}
}

// webhookPlan is the plan a subscription payload names, or nil when it names no link.
func webhookPlan(data map[string]any) *payments.Plan {
	return planFor(jsonString(data, "linkId"), jsonString(data, "planName"))
}

// webhookAmount is a subscription payload's per-cycle price, in the integer minor units those
// payloads use, omitted rather than guessed for a currency whose exponent AgentaOS never stated.
func webhookAmount(data map[string]any) *payments.Money {
	minor, present := jsonInteger(data, "amountMinor")
	return moneyFromMinorUnitsOrNil(minor, present, jsonString(data, "currency"))
}

func requireRef(value, name string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s must not be blank", ErrInvalidRequest, name)
	}
	return nil
}
