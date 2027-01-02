// Package billing is the hosted mode's payment side: which provider the hub
// talks to, and what one of that provider's events does to an organization's
// subscription row.
//
// It sits between [hub.Service] and [payments.Provider] so that neither has to
// know the other. Service asks for a checkout, hands over a verified webhook or
// runs the reconcile sweep, and gets back an [Outcome] saying what changed;
// nothing above this package holds a provider, and nothing in this package
// writes an event -- events leave through Service's one sink, so alerting sees
// them the way it sees every other state change.
//
// It depends on internal/payments and internal/hub/store and nothing else of
// the hub's own, which is what keeps it out of a cycle with the service that
// owns it.
package billing

import (
	"fmt"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/payments"
	"github.com/blagojsk/machinator/v2/internal/payments/agentaos"
)

// ProviderAgentaOS is the one value MACHINATOR_HUB_PAYMENTS_PROVIDER takes.
// It is spelled here rather than read from the adapter so that an empty
// configuration can be compared against it without building anything.
const ProviderAgentaOS = "agentaos"

// MetadataOrgKey is the metadata key a checkout carries the organization in,
// and the only thing that ties a completed checkout back to a customer of
// this hub.
const MetadataOrgKey = "org_id"

// minorUnitExponent is how a plan's integer price becomes a [payments.Money].
//
// Two is right for EUR and USD, which are the only currencies the adapter
// states an exponent for, and this refuses anything else rather than scaling
// it by a guess -- the same refusal internal/payments/agentaos makes in
// amounts.go, for the same reason: a price wrong by a factor of a hundred is
// not a rounding error.
const minorUnitExponent = 2

// exponentKnownCurrencies are the currencies a plan may be priced in.
var exponentKnownCurrencies = []string{"EUR", "USD"}

// Config is the provider half of a hosted hub's configuration, as the CLI
// reads it from flags and environment.
//
// An empty Provider is a hosted hub with no payment provider: the mode can be
// run and looked at, and the billing page says checkout is not configured
// instead of offering a button that cannot work.
type Config struct {
	Provider      string // "agentaos", or empty for no provider
	Key           string
	WebhookSecret string
	BaseURL       string // empty means the adapter's own production URL
}

// Configured reports whether a provider was named.
func (c Config) Configured() bool { return strings.TrimSpace(c.Provider) != "" }

// CheckoutReady reports whether both credentials checkout needs are set: a
// provider, and the webhook secret its confirmation depends on. A provider
// named with an API key alone still answers Configured -- it can reconcile
// and cancel -- but checkout stays refused until the secret is set too; see
// [Billing.CheckoutReady].
func (c Config) CheckoutReady() bool {
	return c.Configured() && strings.TrimSpace(c.WebhookSecret) != ""
}

// NewProvider builds the provider Config names, or nil when it names none.
//
// The only provider is AgentaOS, and an unknown name is refused rather than
// defaulted: a hub started with a typo in the variable would otherwise take
// payments through something nobody chose.
func NewProvider(c Config) (payments.Provider, error) {
	name := strings.TrimSpace(strings.ToLower(c.Provider))
	if name == "" {
		return nil, nil
	}
	if name != ProviderAgentaOS {
		return nil, fmt.Errorf("billing: unknown payments provider %q: the only one is %q",
			c.Provider, ProviderAgentaOS)
	}
	if strings.TrimSpace(c.Key) == "" {
		return nil, fmt.Errorf("billing: provider %q needs an API key", name)
	}
	config, err := newAgentaOSConfig(c)
	if err != nil {
		return nil, fmt.Errorf("billing: %w", err)
	}
	provider, err := agentaos.NewProvider(config)
	if err != nil {
		return nil, fmt.Errorf("billing: %w", err)
	}
	return provider, nil
}

// newAgentaOSConfig is the adapter's configuration from ours: its own base URL
// unless one was given, and the webhook secret only when there is one -- an
// adapter built without a secret refuses every webhook, which is the right
// answer for a hub that has not been given one.
func newAgentaOSConfig(c Config) (agentaos.Config, error) {
	var config agentaos.Config
	var err error
	if url := strings.TrimSpace(c.BaseURL); url != "" {
		config, err = agentaos.NewConfigAt(url, c.Key)
	} else {
		config, err = agentaos.NewConfig(c.Key)
	}
	if err != nil {
		return agentaos.Config{}, err
	}
	if secret := strings.TrimSpace(c.WebhookSecret); secret != "" {
		config = config.WithWebhookSecret(secret)
	}
	return config, nil
}

// PlanMoney is a plan's price at the provider boundary: the integer minor
// units the store keeps, undone into the decimal string and currency
// [payments.Money] holds.
//
// It is a function rather than a method on model.Plan because the conversion
// belongs where the currency's exponent is known, which is here and in the
// adapter, and nowhere in between.
func PlanMoney(priceMinor int, currency string) (payments.Money, error) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	known := false
	for _, c := range exponentKnownCurrencies {
		if c == code {
			known = true
		}
	}
	if !known {
		return payments.Money{}, fmt.Errorf(
			"billing: no minor-unit exponent is stated for %q, so its price cannot be scaled", currency)
	}
	return payments.MoneyFromMinorUnits(int64(priceMinor), minorUnitExponent, code)
}

// checkoutIntent is the recurring intent a plan's button asks for.
//
// The merchant reference is the checkout attempt's own id, because the
// AgentaOS adapter sends it as the idempotency key: an organization's second
// checkout, on the same or a different plan, must not collide with its first
// and get back the session that sold the earlier plan. The organization still
// travels in the metadata, which is what the completed-checkout webhook hands
// back to [Billing.Apply].
//
// The plan's provider reference is the PlanRef, because the adapter creates a
// subscription only by selling a payment link that already exists; a bare
// recurrence would be refused by name.
//
// CallbackURL travels beside SuccessURL and CancelURL as this hub's own
// webhook route -- never one of theirs, which land the buyer's browser but
// carry no signature the provider stands behind -- so the adapter passes it
// as the session's webhook URL, and the confirmation that promotes the
// attempt arrives at a place this hub actually verifies.
func checkoutIntent(sub subscriptionRequest) payments.PaymentIntent {
	recurrence := payments.Monthly()
	return payments.PaymentIntent{
		MerchantReference: sub.AttemptID,
		PlanRef:           sub.PlanRef,
		Recurrence:        &recurrence,
		Description:       sub.Description,
		SuccessURL:        sub.SuccessURL,
		CancelURL:         sub.CancelURL,
		CallbackURL:       sub.CallbackURL,
		Customer:          &payments.Customer{Reference: sub.OrgID, Email: sub.CustomerEmail},
		Metadata:          map[string]string{MetadataOrgKey: sub.OrgID},
	}
}

// subscriptionRequest is what [Billing.StartCheckout] needs in order to open
// one: which checkout attempt, which organization, which plan's link, who is
// paying, where the buyer's browser lands afterwards, and where the provider
// calls back.
type subscriptionRequest struct {
	AttemptID     string
	OrgID         string
	PlanRef       string
	Description   string
	CustomerEmail string
	SuccessURL    string
	CancelURL     string
	CallbackURL   string
}

// paying reports whether a subscription status is one that owes the customer
// their fleet.
//
// PAST_DUE is deliberately on this side of the line: the provider is still
// retrying the card, and cutting a customer off during dunning would take
// away a service they are about to have paid for. DunningExhausted is what
// ends it, and it arrives with its own status.
func paying(status string) bool {
	switch payments.SubscriptionStatus(status) {
	case payments.StatusActive, payments.StatusTrialing, payments.StatusPastDue:
		return true
	}
	return false
}

// lapsedByPeriodEnd reports whether a scheduled cancellation has arrived: the
// subscriber cancelled, the paid period they were owed has ended, and nothing
// renewed it.
func lapsedByPeriodEnd(sub payments.SubscriptionSnapshot, now time.Time) bool {
	if !sub.CancelAtPeriodEnd {
		return false
	}
	end, known := sub.ActiveUntil()
	return known && !end.After(now)
}

// planFor matches a provider plan reference back to one of the hub's plans.
// A reference nothing matches leaves the subscription on the plan it already
// names: the provider knows what was sold, and this hub knows what it sells,
// and where the two disagree the local record is not overwritten on a guess.
func planFor(plans []model.Plan, ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	for _, p := range plans {
		if p.ProviderPlanRef != "" && p.ProviderPlanRef == ref {
			return p.ID, true
		}
	}
	return "", false
}
