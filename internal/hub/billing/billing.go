package billing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/payments"
)

// ErrNoProvider is what every call that needs a gateway answers when the hub
// was started hosted with no provider configured. It is a state a deployment
// may deliberately be in -- the mode can be run and looked at before an
// account exists -- so it is a value to test with errors.Is and not a panic.
var ErrNoProvider = errors.New("billing: no payments provider is configured")

// ErrUnknownSubscription is what applying an event answers when nothing in
// the hub claims it. The webhook endpoint acknowledges it anyway: a delivery
// for a subscription this hub does not know about is the provider's to stop
// sending, and refusing it would only make it arrive again for days.
var ErrUnknownSubscription = errors.New("billing: no organization holds that subscription")

// ErrCheckoutNeedsWebhookSecret is what StartCheckout answers when a provider
// was configured with an API key but no webhook secret. Such a provider still
// reconciles and cancels -- neither call takes an inbound signature -- but a
// checkout it opened would confirm through nothing: the reconcile sweep only
// polls a subscription that already carries a provider_ref, and a fresh
// checkout never gets one without the webhook that names it. Checkout stays
// refused until both credentials are set.
var ErrCheckoutNeedsWebhookSecret = errors.New("billing: needs a webhook secret before checkout can be offered")

// PublicURLSetting is the environment variable (and its flag) checkout's
// refusal names when the hub has not been told its own public address.
const PublicURLSetting = "MACHINATOR_HUB_PUBLIC_URL"

// ErrPublicURLRequired is what StartCheckout answers when PublicURLSetting is
// unset. The provider is told to call that address back with its webhook, and
// a checkout opened with nothing there would take a payment through a
// callback that can never be delivered.
var ErrPublicURLRequired = errors.New("billing: checkout needs " + PublicURLSetting + " set to the hub's own address")

// Transition is the one thing above this package acts on: whether applying an
// event or a snapshot moved an organization across the line between paying
// and not.
type Transition string

const (
	// TransitionNone is a change that left the organization where it was --
	// a renewal of a subscription that was already paying, a plan change, a
	// failed payment while dunning continues.
	TransitionNone Transition = ""
	// TransitionActivated is an organization that now pays and did not
	// before, whether that is its first subscription or a lapsed one revived.
	TransitionActivated Transition = "activated"
	// TransitionLapsed is an organization that paid and no longer does.
	TransitionLapsed Transition = "lapsed"
)

// Outcome is what one applied event or snapshot did, in the terms Service
// needs in order to write the event that records it.
type Outcome struct {
	OrgID      string
	PlanID     string
	Status     string
	Transition Transition
	// Message is the sentence the event carries, already naming the plan and
	// the status; it is empty when Transition is TransitionNone.
	Message string
}

// Billing is the hosted mode's payment side over one store and, where one is
// configured, one provider. It is safe for concurrent use: it holds no state
// of its own beyond that.
type Billing struct {
	st       *store.Store
	provider payments.Provider
	// checkoutReady is whether the provider was configured with a webhook
	// secret. Kept apart from provider itself because a provider is still
	// useful without one -- Reconcile and CancelSubscription take no inbound
	// signature -- while StartCheckout is not.
	checkoutReady bool
	// publicURL is this hub's own externally reachable address, from
	// [billing.PublicURLSetting]. It is what a checkout's CallbackURL is
	// built from, never from the request that opened the checkout: a proxy
	// or a browser's own origin cannot be trusted to state where the
	// provider should call back to.
	publicURL string
	log       *slog.Logger
	now       func() time.Time
}

// New builds the billing side. provider may be nil, which is a hosted hub
// with no gateway: the billing page then shows the plans and says checkout is
// not configured, and the webhook route answers 404 rather than pretending to
// verify anything.
//
// checkoutReady and publicURL gate StartCheckout alone; every other call
// needs only the provider. See [Billing.CheckoutReady].
func New(st *store.Store, provider payments.Provider, checkoutReady bool, publicURL string,
	logger *slog.Logger, now func() time.Time) *Billing {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if now == nil {
		now = time.Now
	}
	return &Billing{
		st: st, provider: provider, checkoutReady: checkoutReady, publicURL: publicURL, log: logger, now: now,
	}
}

// Configured reports whether there is a provider to reach at all.
func (b *Billing) Configured() bool { return b.provider != nil }

// CheckoutReady reports whether checkout may be offered: a provider is set up
// with the webhook secret its confirmation depends on. A provider with an API
// key alone still answers Configured but not this -- see
// [ErrCheckoutNeedsWebhookSecret].
func (b *Billing) CheckoutReady() bool { return b.provider != nil && b.checkoutReady }

// ProviderID is the configured provider's identifier, or "" when there is
// none. The webhook route compares its {provider} segment against it.
func (b *Billing) ProviderID() string {
	if b.provider == nil {
		return ""
	}
	return b.provider.ID()
}

// StartCheckout opens a hosted checkout for one organization on one plan and
// returns where to send the buyer.
//
// What is written before the redirect is a checkout ATTEMPT and never the
// organization's subscription. The record is needed -- the adapter's
// subscription payloads carry no metadata of ours, only a customer, so a
// checkout that recorded nothing would leave the resulting subscription with
// no way home -- but putting it in the subscription row is what would let a
// failed call or an abandoned upgrade take down the subscription somebody is
// still paying for: its provider reference cleared, its status INCOMPLETE, and
// nothing at the gateway agreeing with either. The attempt is promoted into
// that row only when the provider has confirmed what the checkout produced.
func (b *Billing) StartCheckout(
	ctx context.Context, org model.Organization, plan model.Plan, customerEmail, successURL, cancelURL string,
) (string, error) {
	if b.provider == nil {
		return "", ErrNoProvider
	}
	if !b.checkoutReady {
		return "", ErrCheckoutNeedsWebhookSecret
	}
	if plan.ProviderPlanRef == "" {
		return "", fmt.Errorf("billing: plan %q has no payment link to sell it through", plan.ID)
	}
	callbackURL, err := b.callbackURL()
	if err != nil {
		return "", err
	}
	scoped := b.st.Org(org.ID)
	attempt, err := scoped.AddCheckoutAttempt(ctx, model.CheckoutAttempt{
		PlanID:      plan.ID,
		Provider:    b.provider.ID(),
		CustomerRef: customerEmail,
	})
	if err != nil {
		return "", err
	}
	target, err := b.provider.StartCheckout(ctx, checkoutIntent(subscriptionRequest{
		AttemptID:     attempt.ID,
		OrgID:         org.ID,
		PlanRef:       plan.ProviderPlanRef,
		Description:   fmt.Sprintf("machinator %s for %s", plan.Name, org.Name),
		CustomerEmail: customerEmail,
		SuccessURL:    successURL,
		CancelURL:     cancelURL,
		CallbackURL:   callbackURL,
	}))
	if err != nil {
		// Marked, not deleted: a call that failed may still have created
		// something at the gateway, and the row is what an operator reads
		// when it did.
		if mark := scoped.SetCheckoutAttemptStatus(
			ctx, attempt.ID, model.CheckoutAttemptFailed); mark != nil {
			b.log.Error("billing: mark a checkout attempt failed", "attempt", attempt.ID, "error", mark)
		}
		return "", err
	}
	if err := scoped.SetCheckoutAttemptRef(ctx, attempt.ID, target.CheckoutRef); err != nil {
		// The buyer is already on their way to a checkout that exists, so
		// this is logged rather than returned: the attempt still binds by
		// customer, which is the path a provider that echoes no handle takes
		// anyway.
		b.log.Error("billing: record the checkout handle", "attempt", attempt.ID, "error", err)
	}
	return target.RedirectURL, nil
}

// callbackURL is the absolute address this hub's own webhook route answers
// at, which is what the adapter passes the provider as the session's webhook
// URL: /api/billing/webhook/{provider}, exactly as api.go mounts it.
//
// It is refused rather than sent empty or relative: the provider calls it
// from outside this hub's network, on its own schedule, and a checkout that
// took money with nothing to confirm it landed would never activate --
// reconcile only polls a subscription that already carries a provider_ref,
// and a fresh checkout never gets one without the webhook that names it.
func (b *Billing) callbackURL() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(b.publicURL), "/")
	if base == "" {
		return "", ErrPublicURLRequired
	}
	return base + "/api/billing/webhook/" + b.provider.ID(), nil
}

// CancelAtPeriodEnd asks the provider to end an organization's subscription
// when the period it has paid for runs out, and records what it answered.
//
// Access is not taken away here: the snapshot's own dates are, and the
// organization goes on working until the reconcile sweep sees that the period
// has ended. Cancelling immediately would take back time somebody paid for.
func (b *Billing) CancelAtPeriodEnd(ctx context.Context, orgID string) (Outcome, error) {
	if b.provider == nil {
		return Outcome{}, ErrNoProvider
	}
	sub, err := b.st.Org(orgID).Subscription(ctx)
	if err != nil {
		return Outcome{}, err
	}
	if sub.ProviderRef == "" {
		return Outcome{}, fmt.Errorf("billing: %s has no subscription to cancel", orgID)
	}
	snapshot, err := b.provider.CancelSubscription(ctx, sub.ProviderRef, true)
	if err != nil {
		return Outcome{}, err
	}
	return b.write(ctx, func(tx *store.BillingTx) (applied, error) {
		return b.applySnapshot(ctx, tx, orgID, snapshot)
	})
}

// HandleWebhook verifies an inbound delivery, claims it, and applies it -- the
// claim and everything it moves in one transaction.
//
// Verification is the provider's, and it happens before anything is parsed.
// Idempotency is the store's: the event id is claimed with an insert, and a
// redelivery loses that race and changes nothing -- which is what keeps a
// renewal from moving a period end twice. The claim commits with the writes it
// covers or not at all: a claim that outlived a failed transition would have
// every later retry answered "already handled" and the transition lost for
// good.
//
// The returned bool says whether this delivery was the one that did the work;
// a duplicate answers false with no outcome and no error, because there is
// nothing wrong with it.
func (b *Billing) HandleWebhook(
	ctx context.Context, webhook payments.InboundWebhook) (Outcome, bool, error) {
	if b.provider == nil {
		return Outcome{}, false, ErrNoProvider
	}
	event, err := b.provider.HandleWebhook(ctx, webhook)
	if err != nil {
		return Outcome{}, false, err
	}
	header := event.Header()
	var res applied
	claimed, err := b.st.Across().ClaimBillingEventAcrossOrganizations(ctx, header.Provider, header.EventID,
		func(tx *store.BillingTx) error {
			var err error
			res, err = b.apply(ctx, tx, event)
			return err
		})
	if err != nil {
		return Outcome{}, false, err
	}
	if !claimed {
		b.log.Info("billing: webhook already handled", "provider", header.Provider, "event", header.EventID)
		return Outcome{}, false, nil
	}
	b.settle(ctx, res)
	return res.out, true, nil
}

// Apply turns one verified provider event into the organization's new
// standing, writes it, and reports what moved. It opens a transaction of its
// own; the webhook path applies inside the one that claims the event id.
func (b *Billing) Apply(ctx context.Context, event payments.Event) (Outcome, error) {
	return b.write(ctx, func(tx *store.BillingTx) (applied, error) { return b.apply(ctx, tx, event) })
}

// applied is one transaction's worth of change: the outcome the caller acts
// on, and the subscription an upgrade replaced, which is stopped at the
// provider once the transaction has committed.
type applied struct {
	out Outcome
	// superseded is the provider reference of a subscription nothing points
	// at any more. Empty when nothing was replaced.
	superseded string
}

// write runs one billing change in a transaction of its own and then settles
// what it left for the provider.
func (b *Billing) write(ctx context.Context, fn func(*store.BillingTx) (applied, error)) (Outcome, error) {
	var res applied
	err := b.st.Across().BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
		var err error
		res, err = fn(tx)
		return err
	})
	if err != nil {
		return Outcome{}, err
	}
	b.settle(ctx, res)
	return res.out, nil
}

// settle stops billing for the subscription an upgrade replaced.
//
// It runs after the transaction has committed and never inside it: a gateway
// call in an open transaction holds one for the length of somebody else's HTTP
// request. A cancellation that fails is logged rather than retried -- the row
// naming that subscription is already gone, so the sweep will never ask about
// it again, and two live subscriptions for one customer is a thing an operator
// reads in the provider's own dashboard.
func (b *Billing) settle(ctx context.Context, res applied) {
	if res.superseded == "" || b.provider == nil {
		return
	}
	if !payments.Supports(b.provider, payments.CapabilitySubscriptions) {
		b.log.Warn("billing: a replaced subscription is still billing",
			"subscription", res.superseded, "reason", "the provider cannot cancel")
		return
	}
	// Immediately, not at period end: the customer is now paying for the
	// subscription that replaced this one, and leaving it running to the end
	// of its period would charge them for both.
	if _, err := b.provider.CancelSubscription(ctx, res.superseded, false); err != nil {
		b.log.Error("billing: cancel the subscription an upgrade replaced",
			"subscription", res.superseded, "error", err)
	}
}

// apply is what one verified event does inside a transaction.
//
// Every event that does not name a subscription this hub knows about answers
// ErrUnknownSubscription, which the endpoint above logs and acknowledges: a
// hub shares a gateway account with nothing else today, but a delivery for
// something else is the provider's problem and not a reason to fail a request
// it will only send again.
func (b *Billing) apply(ctx context.Context, tx *store.BillingTx, event payments.Event) (applied, error) {
	observed := event.Header().OccurredAt
	switch e := event.(type) {
	case payments.CheckoutCompleted:
		return b.applyCheckout(ctx, tx, e)
	case payments.SubscriptionCreated:
		return b.applyCreated(ctx, tx, e)
	case payments.SubscriptionRenewed:
		return b.update(ctx, tx, e.SubscriptionRef, observed, func(sub *model.Subscription, plans []model.Plan) {
			sub.Status = statusOr(e.Status, payments.StatusActive)
			sub.CurrentPeriodEnd = e.CurrentPeriodEnd
			sub.CancelAtPeriodEnd = false
			applyPlan(sub, plans, e.Plan)
		})
	case payments.PaymentSucceeded:
		return b.update(ctx, tx, e.SubscriptionRef, observed, func(sub *model.Subscription, _ []model.Plan) {
			sub.Status = string(payments.StatusActive)
		})
	case payments.PaymentFailed:
		return b.update(ctx, tx, e.SubscriptionRef, observed, func(sub *model.Subscription, _ []model.Plan) {
			sub.Status = statusOr(e.SubscriptionStatus, payments.StatusPastDue)
		})
	case payments.DunningExhausted:
		return b.update(ctx, tx, e.SubscriptionRef, observed, func(sub *model.Subscription, _ []model.Plan) {
			sub.Status = statusOr(e.Status, payments.StatusExpired)
		})
	case payments.SubscriptionExpired:
		return b.update(ctx, tx, e.SubscriptionRef, observed, func(sub *model.Subscription, _ []model.Plan) {
			sub.Status = statusOr(e.Status, payments.StatusExpired)
		})
	case payments.SubscriptionCancelled:
		return b.applyCancelled(ctx, tx, e)
	case payments.SubscriptionPlanChanged:
		return b.applyPlanChange(ctx, tx, e)
	default:
		// A trial notice, a chargeback, a wallet transfer, an event type the
		// SPI has no variant for: verified facts this hub has no row to move.
		// They are acknowledged and logged, never guessed at.
		b.log.Info("billing: event not acted on", "provider", event.Header().Provider,
			"event", event.Header().EventID, "type", fmt.Sprintf("%T", event))
		return applied{}, nil
	}
}

// applyCheckout is the one event that carries the organization itself.
//
// A completed checkout is money received, so it activates on its own rather
// than waiting for the subscription event that should follow it: whether the
// adapter's five undocumented subscription webhooks are really sent is one of
// the questions the change verify-agentaos-adapter exists to answer, and a
// customer who has paid
// should not be waiting on the answer.
//
// The exception is an organization that already holds a subscription the
// provider has named. That is an upgrade, and replacing the row now would
// leave the subscription it is still being billed for with nothing pointing at
// it -- unreconcilable, and impossible to cancel. The attempt is marked paid
// and the promotion waits for the event that names the new subscription, which
// is also what cancels the old one.
func (b *Billing) applyCheckout(
	ctx context.Context, tx *store.BillingTx, e payments.CheckoutCompleted) (applied, error) {
	orgID := e.MetadataCopy()[MetadataOrgKey]
	if orgID == "" {
		return applied{}, fmt.Errorf("%w: checkout %q carried no %s",
			ErrUnknownSubscription, e.CheckoutRef, MetadataOrgKey)
	}
	attempt, err := tx.OpenCheckoutAttempt(ctx, orgID, e.CheckoutRef)
	if errors.Is(err, store.ErrNotFound) {
		return applied{}, fmt.Errorf("%w: %s started no checkout", ErrUnknownSubscription, orgID)
	}
	if err != nil {
		return applied{}, err
	}
	current, err := tx.Subscription(ctx, orgID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return applied{}, err
	case current.ProviderRef != "":
		b.log.Info("billing: checkout paid; the subscription it replaces waits for its own event",
			"org", orgID, "checkout", e.CheckoutRef, "replacing", current.ProviderRef)
		return applied{}, tx.SetCheckoutAttemptStatus(ctx, attempt.ID, model.CheckoutAttemptPaid)
	}
	return b.promoteAttempt(ctx, tx, attempt, e.OccurredAt, func(sub *model.Subscription, _ []model.Plan) {
		sub.Status = string(payments.StatusActive)
	})
}

// applyCreated binds a new provider subscription to the checkout that started
// it: by its own reference where a previous event already recorded one, by
// the exact checkout attempt where the provider echoed its id back, by the
// customer a completed checkout wrote the row for, and otherwise by the
// single checkout attempt open for that customer.
//
// The attempt id is preferred over the customer wherever the provider gives
// it: the customer is an email, and the same person can open a checkout in
// more than one organization, but an attempt id names exactly one row and
// therefore exactly one organization. Falling back to the customer only when
// no id was echoed is what keeps two organizations checking out under one
// email from ever being resolved by a guess -- see
// [Billing.applyByCustomer].
func (b *Billing) applyCreated(
	ctx context.Context, tx *store.BillingTx, e payments.SubscriptionCreated) (applied, error) {
	bind := func(sub *model.Subscription, plans []model.Plan) {
		sub.ProviderRef = e.SubscriptionRef
		sub.Status = statusOr(e.Status, payments.StatusActive)
		sub.CurrentPeriodEnd = e.CurrentPeriodEnd
		if e.CustomerRef != "" {
			sub.CustomerRef = e.CustomerRef
		}
		applyPlan(sub, plans, e.Plan)
	}
	sub, err := tx.SubscriptionByProviderRef(ctx, b.ProviderID(), e.SubscriptionRef)
	if errors.Is(err, store.ErrNotFound) {
		if ref := strings.TrimSpace(e.MerchantReference); ref != "" {
			attempt, aerr := tx.CheckoutAttemptByID(ctx, ref)
			switch {
			case aerr == nil:
				return b.applyByAttempt(ctx, tx, attempt, e.OccurredAt, bind)
			case !errors.Is(aerr, store.ErrNotFound):
				return applied{}, aerr
			}
			// A reference this hub never sent falls through to the customer
			// below, rather than failing outright: never guessed at further,
			// only tried a second way.
		}
		return b.applyByCustomer(ctx, tx, e, bind)
	}
	if err != nil {
		return applied{}, err
	}
	if b.ignoreStale(sub, e.OccurredAt) {
		return applied{}, nil
	}
	return b.commit(ctx, tx, sub, e.OccurredAt, bind)
}

// applyByAttempt binds a subscription event to the exact checkout attempt
// that produced it, once the provider's merchant reference has named one.
//
// An organization already holding an unbound subscription -- one a completed
// checkout wrote and no subscription event has named yet -- is bound onto
// that row, preserving whatever it already carries. Any other standing,
// including one already bound to a different subscription, is replaced
// wholesale through promoteAttempt: an organization mid-upgrade has its old
// subscription superseded, never merged into.
func (b *Billing) applyByAttempt(ctx context.Context, tx *store.BillingTx, attempt model.CheckoutAttempt,
	observed time.Time, bind func(*model.Subscription, []model.Plan)) (applied, error) {
	sub, err := tx.Subscription(ctx, attempt.OrgID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return b.promoteAttempt(ctx, tx, attempt, observed, bind)
	case err != nil:
		return applied{}, err
	case sub.ProviderRef == "":
		if b.ignoreStale(sub, observed) {
			return applied{}, nil
		}
		return b.commit(ctx, tx, sub, observed, bind)
	default:
		return b.promoteAttempt(ctx, tx, attempt, observed, bind)
	}
}

// applyByCustomer is the fallback [Billing.applyCreated] takes when the
// provider echoed no merchant reference: bind by the customer a completed
// checkout wrote the row for, and otherwise by the single checkout attempt
// open for that customer.
//
// Where more than one organization has an open attempt for the same
// customer, [store.ErrAmbiguousCustomer] is what OpenCheckoutAttemptByCustomer
// answers, and this refuses rather than guessing which one the event is for:
// it is logged, both attempts are left open, and the reconcile sweep or a
// second event carrying an attempt id is what settles it. Nothing here picks
// a winner.
func (b *Billing) applyByCustomer(ctx context.Context, tx *store.BillingTx,
	e payments.SubscriptionCreated, bind func(*model.Subscription, []model.Plan)) (applied, error) {
	sub, err := tx.UnboundSubscriptionByCustomer(ctx, b.ProviderID(), e.CustomerRef)
	if errors.Is(err, store.ErrNotFound) {
		attempt, aerr := tx.OpenCheckoutAttemptByCustomer(ctx, b.ProviderID(), e.CustomerRef)
		switch {
		case errors.Is(aerr, store.ErrAmbiguousCustomer):
			b.log.Warn("billing: more than one organization has an open checkout for this customer; "+
				"leaving both for reconcile", "provider", b.ProviderID(), "customer", e.CustomerRef,
				"subscription", e.SubscriptionRef)
			return applied{}, fmt.Errorf("%w: subscription %q for customer %q matches more than one organization",
				ErrUnknownSubscription, e.SubscriptionRef, e.CustomerRef)
		case errors.Is(aerr, store.ErrNotFound):
			return applied{}, fmt.Errorf("%w: subscription %q for customer %q",
				ErrUnknownSubscription, e.SubscriptionRef, e.CustomerRef)
		case aerr != nil:
			return applied{}, aerr
		}
		return b.promoteAttempt(ctx, tx, attempt, e.OccurredAt, bind)
	}
	if err != nil {
		return applied{}, err
	}
	if b.ignoreStale(sub, e.OccurredAt) {
		return applied{}, nil
	}
	return b.commit(ctx, tx, sub, e.OccurredAt, bind)
}

// promoteAttempt turns a checkout attempt into the organization's
// subscription. It is the one place that row is replaced wholesale, and the
// attempt is closed in the same transaction so a second event cannot promote
// it twice.
func (b *Billing) promoteAttempt(ctx context.Context, tx *store.BillingTx, attempt model.CheckoutAttempt,
	observed time.Time, fn func(*model.Subscription, []model.Plan)) (applied, error) {
	res, err := b.commit(ctx, tx, model.Subscription{
		OrgID:       attempt.OrgID,
		PlanID:      attempt.PlanID,
		Status:      string(payments.StatusIncomplete),
		Provider:    attempt.Provider,
		CustomerRef: attempt.CustomerRef,
	}, observed, fn)
	if err != nil {
		return applied{}, err
	}
	if err := tx.SetCheckoutAttemptStatus(ctx, attempt.ID, model.CheckoutAttemptCompleted); err != nil {
		return applied{}, err
	}
	return res, nil
}

// applyCancelled records a cancellation. One that takes effect at the end of
// the period is a flag and a date and nothing else: the customer keeps what
// they paid for, and the reconcile sweep is what notices when that time is up.
func (b *Billing) applyCancelled(
	ctx context.Context, tx *store.BillingTx, e payments.SubscriptionCancelled) (applied, error) {
	return b.update(ctx, tx, e.SubscriptionRef, e.OccurredAt, func(sub *model.Subscription, _ []model.Plan) {
		if e.EndsAtPeriodEnd() && e.EffectiveAt.After(b.now()) {
			sub.CancelAtPeriodEnd = true
			sub.CurrentPeriodEnd = e.EffectiveAt
			return
		}
		// Immediate: the subscription is over now, and the flag that means
		// "ending later" would say the opposite.
		sub.CancelAtPeriodEnd = false
		sub.Status = statusOr(e.Status, payments.StatusCancelled)
	})
}

// applyPlanChange moves a subscription onto its new plan, or writes down when
// it will move.
//
// A change the provider timed for the end of the paid period is not applied
// now. A downgrade normally is one, and applying it the moment the event
// arrives would take away hosts the subscriber has paid to keep until the
// period ends -- the same reasoning that keeps a cancellation at period end
// from closing an organization on the day it was clicked.
func (b *Billing) applyPlanChange(
	ctx context.Context, tx *store.BillingTx, e payments.SubscriptionPlanChanged) (applied, error) {
	return b.update(ctx, tx, e.SubscriptionRef, e.OccurredAt, func(sub *model.Subscription, plans []model.Plan) {
		sub.Status = statusOr(e.Status, payments.SubscriptionStatus(sub.Status))
		if e.Timing != payments.TimingAtPeriodEnd {
			applyPlan(sub, plans, &e.NewPlan)
			return
		}
		if id, ok := planFor(plans, e.NewPlan.Ref); ok {
			sub.PendingPlanID, sub.PendingAt = id, e.EffectiveAt
		}
	})
}

// ReconcileAll asks the provider about every subscription the hub has a
// reference for and applies what it answers.
//
// This is the answer to webhooks not being a complete history: a delivery that
// never arrived, one that arrived out of order, a cancellation whose period
// end has quietly passed, a plan change whose date has come. It returns one
// outcome per organization that moved, and logs -- rather than returns -- the
// ones that failed, so one unreachable subscription does not stop the sweep.
func (b *Billing) ReconcileAll(ctx context.Context) ([]Outcome, error) {
	if b.provider == nil {
		return nil, ErrNoProvider
	}
	subs, err := b.st.Across().SubscriptionsAcrossOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	ask := payments.Supports(b.provider, payments.CapabilityReconcile)
	outcomes := make([]Outcome, 0)
	for _, sub := range subs {
		out, err := b.reconcileOne(ctx, sub, ask)
		if err != nil {
			b.log.Error("billing: reconcile", "org", sub.OrgID, "subscription", sub.ProviderRef, "error", err)
			continue
		}
		if out.Transition != TransitionNone {
			outcomes = append(outcomes, out)
		}
	}
	return outcomes, nil
}

// reconcileOne applies the provider's own view of one subscription.
//
// A provider that cannot be asked -- unreachable, or without the capability at
// all -- still leaves a scheduled plan change whose date has passed to land:
// that one is a date arriving and not a fact the gateway holds.
func (b *Billing) reconcileOne(ctx context.Context, sub model.Subscription, ask bool) (Outcome, error) {
	if ask {
		snapshot, err := b.provider.Reconcile(ctx, sub.ProviderRef)
		if err == nil {
			return b.write(ctx, func(tx *store.BillingTx) (applied, error) {
				return b.applySnapshot(ctx, tx, sub.OrgID, snapshot)
			})
		}
		b.log.Error("billing: ask the provider", "org", sub.OrgID, "subscription", sub.ProviderRef, "error", err)
	}
	return b.applyDuePlan(ctx, sub)
}

// applyDuePlan lands a scheduled plan change whose date has passed, for a
// subscription the provider could not be asked about. It writes nothing when
// none is waiting.
func (b *Billing) applyDuePlan(ctx context.Context, sub model.Subscription) (Outcome, error) {
	if sub.PendingPlanID == "" || sub.PendingAt.After(b.now()) {
		return Outcome{}, nil
	}
	return b.write(ctx, func(tx *store.BillingTx) (applied, error) {
		current, err := tx.Subscription(ctx, sub.OrgID)
		if err != nil {
			return applied{}, err
		}
		// commit is what applies a pending plan whose time has come, so the
		// change itself is the empty one.
		return b.commit(ctx, tx, current, time.Time{}, func(*model.Subscription, []model.Plan) {})
	})
}

// applySnapshot writes the provider's own current view over the row.
//
// A cancellation that has reached its period end is a lapse here and nowhere
// else: no event says "the date you were told about has arrived", so the
// sweep is what turns a scheduled cancellation into a closed organization.
func (b *Billing) applySnapshot(
	ctx context.Context, tx *store.BillingTx, orgID string,
	snapshot payments.SubscriptionSnapshot) (applied, error) {
	sub, err := tx.Subscription(ctx, orgID)
	if errors.Is(err, store.ErrNotFound) {
		return applied{}, fmt.Errorf("%w: %s holds none", ErrUnknownSubscription, orgID)
	}
	if err != nil {
		return applied{}, err
	}
	if b.ignoreStale(sub, snapshot.ObservedAt) {
		return applied{}, nil
	}
	return b.commit(ctx, tx, sub, snapshot.ObservedAt, func(sub *model.Subscription, plans []model.Plan) {
		// Only when the provider named one: an answer that names none must
		// not unbind a row, which would both lose the subscription and read
		// as an upgrade replacing it.
		if snapshot.SubscriptionRef != "" {
			sub.ProviderRef = snapshot.SubscriptionRef
		}
		// The SPI's own definition of StatusUnknown is "leave its own state
		// alone": a status the adapter does not recognize is not evidence the
		// organization stopped paying, and writing it over an active status
		// would disable one reconcile has nothing bad to say about.
		if snapshot.Status != payments.StatusUnknown {
			sub.Status = string(snapshot.Status)
		}
		sub.CancelAtPeriodEnd = snapshot.CancelAtPeriodEnd
		if end, known := snapshot.ActiveUntil(); known {
			sub.CurrentPeriodEnd = end
		}
		if snapshot.CustomerRef != "" {
			sub.CustomerRef = snapshot.CustomerRef
		}
		applyPlan(sub, plans, snapshot.Plan)
		if lapsedByPeriodEnd(snapshot, b.now()) && paying(sub.Status) {
			sub.Status = string(payments.StatusExpired)
		}
	})
}

// update finds the subscription a provider reference names and commits the
// change fn makes to it.
func (b *Billing) update(ctx context.Context, tx *store.BillingTx, providerRef string,
	observed time.Time, fn func(*model.Subscription, []model.Plan)) (applied, error) {
	sub, err := tx.SubscriptionByProviderRef(ctx, b.ProviderID(), providerRef)
	if errors.Is(err, store.ErrNotFound) {
		return applied{}, fmt.Errorf("%w: subscription %q", ErrUnknownSubscription, providerRef)
	}
	if err != nil {
		return applied{}, err
	}
	if b.ignoreStale(sub, observed) {
		return applied{}, nil
	}
	return b.commit(ctx, tx, sub, observed, fn)
}

// ignoreStale reports whether a fact was observed before the one the row
// already holds, and says so in the log.
//
// Delivery is unordered and the hourly sweep races it, so "a renewal, and then
// the expiry that came before it" is an ordinary afternoon. The newest
// observation wins and the older one changes nothing; the endpoint still
// acknowledges the delivery, because there is nothing wrong with it.
func (b *Billing) ignoreStale(sub model.Subscription, observed time.Time) bool {
	if observed.IsZero() || sub.ObservedAt.IsZero() || !observed.Before(sub.ObservedAt) {
		return false
	}
	b.log.Info("billing: ignoring a fact older than the row it would change",
		"org", sub.OrgID, "observed", observed, "stored", sub.ObservedAt)
	return true
}

// commit applies fn to a subscription row, writes it, moves the organization's
// plan and its disabled_at to match, and reports the transition.
//
// It is the one place any of that happens: every handler above decides only
// what the subscription now says, and what that means for access is decided
// here, once. next is the row to write before fn has touched it -- the stored
// one for an update, a fresh one built from a checkout attempt for a
// promotion -- while what the organization was standing on beforehand is read
// here, so a promotion cannot report an activation for an organization that
// was already paying.
func (b *Billing) commit(ctx context.Context, tx *store.BillingTx, next model.Subscription,
	observed time.Time, fn func(*model.Subscription, []model.Plan)) (applied, error) {
	org, err := tx.Organization(ctx, next.OrgID)
	if err != nil {
		return applied{}, err
	}
	plans, err := tx.Plans(ctx)
	if err != nil {
		return applied{}, err
	}
	stored, err := tx.Subscription(ctx, next.OrgID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		stored = model.Subscription{}
	case err != nil:
		return applied{}, err
	}
	was := paying(stored.Status) && !org.Disabled()

	fn(&next, plans)
	// A plan change the provider scheduled for the end of the period lands
	// here, on the first change of any kind after its date: no event says
	// "the date you were told about has arrived".
	if next.PendingPlanID != "" && !next.PendingAt.After(b.now()) {
		next.PlanID = next.PendingPlanID
		next.PendingPlanID, next.PendingAt = "", time.Time{}
	}
	next.UpdatedAt = b.now()
	if !observed.IsZero() {
		next.ObservedAt = observed
	}
	if next.Provider == "" {
		next.Provider = b.ProviderID()
	}
	if err := tx.SetSubscription(ctx, next); err != nil {
		return applied{}, err
	}

	now := paying(next.Status)
	// The plan follows the money, on every applied change and not only on a
	// transition: an organization that moves from starter to fleet while its
	// subscription is running gets fleet's host limit at once. A lapsed one
	// keeps the plan it had, so paying again needs no second decision.
	if now && org.PlanID != next.PlanID {
		if err := tx.SetOrganizationPlan(ctx, next.OrgID, next.PlanID); err != nil {
			return applied{}, err
		}
	}
	res := applied{out: Outcome{OrgID: next.OrgID, PlanID: next.PlanID, Status: next.Status}}
	// A subscription that replaced one the provider had named leaves that one
	// running with nothing pointing at it; settle stops it once this
	// transaction has committed.
	if stored.ProviderRef != "" && stored.ProviderRef != next.ProviderRef {
		res.superseded = stored.ProviderRef
	}
	switch {
	case now && !was:
		if org.Disabled() {
			if err := tx.SetOrganizationDisabled(ctx, next.OrgID, time.Time{}); err != nil {
				return applied{}, err
			}
		}
		res.out.Transition = TransitionActivated
		res.out.Message = fmt.Sprintf("subscription active on plan %s (%s)", next.PlanID, next.Status)
	case was && !now:
		if err := tx.SetOrganizationDisabled(ctx, next.OrgID, b.now()); err != nil {
			return applied{}, err
		}
		res.out.Transition = TransitionLapsed
		res.out.Message = fmt.Sprintf("subscription lapsed on plan %s (%s); the organization is disabled",
			next.PlanID, next.Status)
	}
	return res, nil
}

// statusOr is the status an event carried, or a fallback where it carried
// none. An event with no status at all is the adapter telling us it could not
// read one; the fallback is what the event type itself means.
func statusOr(status, fallback payments.SubscriptionStatus) string {
	if status == "" {
		return string(fallback)
	}
	return string(status)
}

// applyPlan moves a subscription onto the plan a provider named, when the
// hub sells one under that reference.
func applyPlan(sub *model.Subscription, plans []model.Plan, plan *payments.Plan) {
	if plan == nil {
		return
	}
	if id, ok := planFor(plans, plan.Ref); ok {
		sub.PlanID = id
	}
}
