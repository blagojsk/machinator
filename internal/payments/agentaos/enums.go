package agentaos

import (
	"strings"

	"github.com/blagojsk/machinator/v2/internal/payments"
)

// CheckoutStatus is where a checkout session got to.
//
// [CheckoutStatusUnknown] is not one of the four the SDK declares. It is here because a closed union
// in a TypeScript type is a statement about the client, not a promise from the server, and a status
// this adapter cannot name is a fact to carry rather than a failure to hand a caller reading a
// session.
type CheckoutStatus string

const (
	// CheckoutStatusOpen is created and waiting for the buyer.
	CheckoutStatusOpen CheckoutStatus = "open"
	// CheckoutStatusCompleted is paid.
	CheckoutStatusCompleted CheckoutStatus = "completed"
	// CheckoutStatusExpired means the session's window ran out before it was paid.
	CheckoutStatusExpired CheckoutStatus = "expired"
	// CheckoutStatusCancelled is cancelled, by the merchant or by AgentaOS.
	CheckoutStatusCancelled CheckoutStatus = "cancelled"
	// CheckoutStatusUnknown means AgentaOS reported a status this adapter does not model.
	CheckoutStatusUnknown CheckoutStatus = ""
)

// CheckoutStatusFromWire is the constant for a wire value, [CheckoutStatusUnknown] for anything
// unrecognised or absent.
func CheckoutStatusFromWire(value string) CheckoutStatus {
	switch CheckoutStatus(strings.ToLower(value)) {
	case CheckoutStatusOpen:
		return CheckoutStatusOpen
	case CheckoutStatusCompleted:
		return CheckoutStatusCompleted
	case CheckoutStatusExpired:
		return CheckoutStatusExpired
	case CheckoutStatusCancelled:
		return CheckoutStatusCancelled
	default:
		return CheckoutStatusUnknown
	}
}

// PaymentLinkStatus is whether a payment link still accepts buyers.
// [PaymentLinkStatusUnknown] carries anything else the server says.
type PaymentLinkStatus string

const (
	// PaymentLinkStatusActive is live; a buyer opening it can pay.
	PaymentLinkStatusActive PaymentLinkStatus = "active"
	// PaymentLinkStatusCancelled is withdrawn; the link no longer takes payments.
	PaymentLinkStatusCancelled PaymentLinkStatus = "cancelled"
	// PaymentLinkStatusUnknown means AgentaOS reported a status this adapter does not model.
	PaymentLinkStatusUnknown PaymentLinkStatus = ""
)

// PaymentLinkStatusFromWire is the constant for a wire value, [PaymentLinkStatusUnknown] for anything
// unrecognised or absent.
func PaymentLinkStatusFromWire(value string) PaymentLinkStatus {
	switch PaymentLinkStatus(strings.ToLower(value)) {
	case PaymentLinkStatusActive:
		return PaymentLinkStatusActive
	case PaymentLinkStatusCancelled:
		return PaymentLinkStatusCancelled
	default:
		return PaymentLinkStatusUnknown
	}
}

// SellerMode is how a sale settles: card and bank through AgentaOS as merchant of record, or on-chain
// to the merchant's own wallet.
//
// Read-only, always. It is derived by the server from the account or inherited from the payment link,
// and the SDK asserts it is absent from every request body — sending it is how a 2.0.0 client gets a
// 400.
type SellerMode string

const (
	// SellerModeMOR is merchant of record: AgentaOS takes the card or bank payment and settles to the
	// merchant.
	SellerModeMOR SellerMode = "mor"
	// SellerModeCrypto is on-chain: the buyer pays the merchant's wallet directly.
	SellerModeCrypto SellerMode = "crypto"
	// SellerModeUnknown means AgentaOS reported a mode this adapter does not model.
	SellerModeUnknown SellerMode = ""
)

// SellerModeFromWire is the constant for a wire value, [SellerModeUnknown] for anything unrecognised
// or absent.
func SellerModeFromWire(value string) SellerMode {
	switch SellerMode(strings.ToLower(value)) {
	case SellerModeMOR:
		return SellerModeMOR
	case SellerModeCrypto:
		return SellerModeCrypto
	default:
		return SellerModeUnknown
	}
}

// LinkType is whether a payment link charges once or establishes a subscription.
//
// This is the field that makes AgentaOS's subscriptions work the way they do: there is no API that
// creates a subscription, so a [LinkTypeSubscription] link is the only thing that can, and it does so
// when a buyer pays it.
type LinkType string

const (
	// LinkTypeOneTime is one charge, and the link stays open for the next buyer.
	LinkTypeOneTime LinkType = "one_time"
	// LinkTypeSubscription means paying it starts a subscription on the link's [BillingInterval].
	LinkTypeSubscription LinkType = "subscription"
	// LinkTypeNone is absent or unrecognised — this enum has no UNKNOWN member on the wire, so an
	// unreadable value is simply no link type at all.
	LinkTypeNone LinkType = ""
)

// LinkTypeFromWire is the constant for a wire value, [LinkTypeNone] when absent or unrecognised.
func LinkTypeFromWire(value string) LinkType {
	switch LinkType(strings.ToLower(value)) {
	case LinkTypeOneTime:
		return LinkTypeOneTime
	case LinkTypeSubscription:
		return LinkTypeSubscription
	default:
		return LinkTypeNone
	}
}

// BillingInterval is how often a subscription link bills. AgentaOS offers these two and nothing else.
//
// That is why a [payments.Recurrence] cannot be turned into a subscription here on its own: a cadence
// that is not exactly one month or exactly one year has nowhere to go, and quietly rounding it would
// bill somebody on a schedule they did not agree to.
type BillingInterval string

const (
	// BillingMonth is every month.
	BillingMonth BillingInterval = "month"
	// BillingYear is every year.
	BillingYear BillingInterval = "year"
	// BillingNone is absent or unrecognised.
	BillingNone BillingInterval = ""
)

// BillingIntervalFromWire is the constant for a wire value, [BillingNone] when absent or unrecognised.
func BillingIntervalFromWire(value string) BillingInterval {
	switch BillingInterval(strings.ToLower(value)) {
	case BillingMonth:
		return BillingMonth
	case BillingYear:
		return BillingYear
	default:
		return BillingNone
	}
}

// BillingIntervalFor is the interval a [payments.Recurrence] asks for, or [BillingNone] when AgentaOS
// cannot express it.
//
// Only a period of exactly one month or one year maps. Everything else — a fortnight, a quarter, two
// years — answers BillingNone, and the caller refuses by name rather than substituting the nearest.
func BillingIntervalFor(recurrence *payments.Recurrence) BillingInterval {
	if recurrence == nil || recurrence.PeriodLength != 1 {
		return BillingNone
	}
	switch recurrence.Unit {
	case payments.PeriodMonth:
		return BillingMonth
	case payments.PeriodYear:
		return BillingYear
	default:
		return BillingNone
	}
}

// CheckoutFieldType is the input control a [CheckoutField] renders as on the hosted page.
type CheckoutFieldType string

const (
	// CheckoutFieldText is a free-text box.
	CheckoutFieldText CheckoutFieldType = "text"
	// CheckoutFieldEmail is an email address, validated by the hosted page.
	CheckoutFieldEmail CheckoutFieldType = "email"
	// CheckoutFieldTel is a telephone number.
	CheckoutFieldTel CheckoutFieldType = "tel"
	// CheckoutFieldSelect is a choice from [CheckoutField.Options].
	CheckoutFieldSelect CheckoutFieldType = "select"
	// CheckoutFieldNone is absent or unrecognised.
	CheckoutFieldNone CheckoutFieldType = ""
)

// CheckoutFieldTypeFromWire is the constant for a wire value, [CheckoutFieldNone] when absent or
// unrecognised.
func CheckoutFieldTypeFromWire(value string) CheckoutFieldType {
	switch CheckoutFieldType(strings.ToLower(value)) {
	case CheckoutFieldText:
		return CheckoutFieldText
	case CheckoutFieldEmail:
		return CheckoutFieldEmail
	case CheckoutFieldTel:
		return CheckoutFieldTel
	case CheckoutFieldSelect:
		return CheckoutFieldSelect
	default:
		return CheckoutFieldNone
	}
}

// EventType is one of the webhook events AgentaOS sends.
//
// Eight of them, of which the published README documents three. The five subscription.* constants
// exist only in the SDK's types.ts, which is a statement about what the client is prepared to receive
// rather than a promise about what the server sends — each carries its own Provisional line so that
// "we never see subscription webhooks" is diagnosed as a possibly-wrong assumption rather than as a
// bug in the handling.
//
// Note the wire spelling subscription.canceled: one l, the American form, which is Stripe's and
// therefore AgentaOS's. This SPI spells the same concept CANCELLED elsewhere; both spellings are
// correct in their own vocabulary and neither is a typo to tidy up.
type EventType string

const (
	// EventCheckoutSessionCompleted means a buyer finished a hosted checkout and it is paid.
	EventCheckoutSessionCompleted EventType = "checkout.session.completed"

	// EventSendCompleted means an outbound wallet transfer landed on chain. Not a payment to this
	// merchant.
	EventSendCompleted EventType = "send.completed"

	// EventSendFailed means an outbound wallet transfer failed. Not a payment to this merchant.
	EventSendFailed EventType = "send.failed"

	// EventSubscriptionCreated means a subscription now exists, because a buyer paid a subscription
	// payment link.
	//
	// Provisional: Declared in packages/pay/src/types.ts's WebhookEvent union;
	// packages/pay/README.md's webhook table documents only checkout.session.completed,
	// send.completed and send.failed.
	EventSubscriptionCreated EventType = "subscription.created"

	// EventSubscriptionRenewed means a subscription rolled into a new paid period.
	//
	// Provisional: Declared in packages/pay/src/types.ts's WebhookEvent union;
	// packages/pay/README.md's webhook table documents only checkout.session.completed,
	// send.completed and send.failed.
	EventSubscriptionRenewed EventType = "subscription.renewed"

	// EventSubscriptionPaymentFailed means a renewal charge did not go through.
	//
	// Provisional: Declared in packages/pay/src/types.ts's WebhookEvent union;
	// packages/pay/README.md's webhook table documents only checkout.session.completed,
	// send.completed and send.failed.
	EventSubscriptionPaymentFailed EventType = "subscription.payment_failed"

	// EventSubscriptionUpdated means something about a subscription changed; what, the payload does
	// not say directly.
	//
	// Provisional: Declared in packages/pay/src/types.ts's WebhookEvent union;
	// packages/pay/README.md's webhook table documents only checkout.session.completed,
	// send.completed and send.failed.
	EventSubscriptionUpdated EventType = "subscription.updated"

	// EventSubscriptionCanceled means a subscription was cancelled — note the single-l wire spelling.
	//
	// Provisional: Declared in packages/pay/src/types.ts's WebhookEvent union;
	// packages/pay/README.md's webhook table documents only checkout.session.completed,
	// send.completed and send.failed.
	EventSubscriptionCanceled EventType = "subscription.canceled"

	// EventUnknown means AgentaOS sent a type this adapter does not model.
	EventUnknown EventType = ""
)

// EventTypeFromWire is the constant for a wire value, [EventUnknown] for anything unrecognised or
// absent.
func EventTypeFromWire(value string) EventType {
	switch EventType(value) {
	case EventCheckoutSessionCompleted:
		return EventCheckoutSessionCompleted
	case EventSendCompleted:
		return EventSendCompleted
	case EventSendFailed:
		return EventSendFailed
	case EventSubscriptionCreated:
		return EventSubscriptionCreated
	case EventSubscriptionRenewed:
		return EventSubscriptionRenewed
	case EventSubscriptionPaymentFailed:
		return EventSubscriptionPaymentFailed
	case EventSubscriptionUpdated:
		return EventSubscriptionUpdated
	case EventSubscriptionCanceled:
		return EventSubscriptionCanceled
	default:
		return EventUnknown
	}
}
