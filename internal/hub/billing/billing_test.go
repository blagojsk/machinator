package billing_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/payments"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// The provider is a fake rather than the AgentaOS adapter over httptest: what
// is under test here is the mapping from an SPI event to a subscription row
// and to an organization's doors, and building each case as a signed webhook
// body would test the adapter's own parser a second time. The adapter's
// verification and mapping have their own tests in internal/payments/agentaos,
// and internal/hub/api drives one real signed delivery end to end.

// fakeProvider is a payments.Provider whose every answer a test sets.
type fakeProvider struct {
	id string
	// event is what HandleWebhook returns; err is returned instead when set.
	event payments.Event
	err   error
	// checkoutErr is returned by StartCheckout alone, for the case where the
	// gateway refuses a checkout that has already been recorded here.
	checkoutErr error
	// snapshots is what Reconcile answers, keyed by subscription reference.
	snapshots map[string]payments.SubscriptionSnapshot
	// checkout is the redirect StartCheckout answers with, and intents
	// records what it was asked for.
	checkout string
	intents  []payments.PaymentIntent
	// cancelled records the references CancelSubscription was called with.
	cancelled []string
}

func (f *fakeProvider) ID() string { return f.id }

func (f *fakeProvider) Capabilities() []payments.Capability {
	return []payments.Capability{
		payments.CapabilityHostedCheckout,
		payments.CapabilityRecurringCheckout,
		payments.CapabilityWebhookSignature,
		payments.CapabilitySubscriptions,
		payments.CapabilityCancelAtPeriodEnd,
		payments.CapabilityReconcile,
	}
}

func (f *fakeProvider) StartCheckout(
	_ context.Context, intent payments.PaymentIntent) (payments.RedirectTarget, error) {
	if f.checkoutErr != nil {
		return payments.RedirectTarget{}, f.checkoutErr
	}
	if f.err != nil {
		return payments.RedirectTarget{}, f.err
	}
	f.intents = append(f.intents, intent)
	return payments.RedirectTo(f.checkout, "sess_1"), nil
}

func (f *fakeProvider) HandleWebhook(
	_ context.Context, _ payments.InboundWebhook) (payments.Event, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.event, nil
}

func (f *fakeProvider) Reconcile(
	_ context.Context, ref string) (payments.SubscriptionSnapshot, error) {
	snapshot, ok := f.snapshots[ref]
	if !ok {
		return payments.SubscriptionSnapshot{}, &payments.ProviderError{
			Message: "no such subscription", Provider: f.id, Code: "not_found"}
	}
	return snapshot, nil
}

func (f *fakeProvider) CancelSubscription(
	_ context.Context, ref string, _ bool) (payments.SubscriptionSnapshot, error) {
	f.cancelled = append(f.cancelled, ref)
	return f.snapshots[ref], nil
}

func (f *fakeProvider) Refund(
	_ context.Context, _ payments.RefundRequest) (payments.RefundReceipt, error) {
	return payments.RefundReceipt{}, &payments.UnsupportedCapabilityError{
		Provider: f.id, Capability: payments.CapabilityRefund}
}

// fixture is a store with one organization on the free plan, a fake provider,
// and the billing side over both.
type fixture struct {
	st       *store.Store
	orgID    string
	provider *fakeProvider
	billing  *billing.Billing
	now      time.Time
}

const (
	fixtureProvider  = "fake"
	fixtureCustomer  = "owner@example.com"
	fixturePublicURL = "https://hub.example"
	starterRef       = "link_starter"
	fleetRef         = "link_fleet"
)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, orgID, _ := storetest.OrgFixture(t)
	provider := &fakeProvider{id: fixtureProvider, checkout: "https://pay.example/sess_1",
		snapshots: map[string]payments.SubscriptionSnapshot{}}
	f := &fixture{st: st, orgID: orgID, provider: provider, now: time.Now().UTC().Truncate(time.Microsecond)}
	f.billing = billing.New(st, provider, true, fixturePublicURL, nil, func() time.Time { return f.now })

	// The seeded starter plan carries the PLACEHOLDER reference; a test that
	// sells it needs a link the provider's events can name back.
	plan, err := st.PlanByID(context.Background(), "starter")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	plan.ProviderPlanRef = starterRef
	if _, err := st.SetPlan(context.Background(), plan); err != nil {
		t.Fatalf("SetPlan: %v", err)
	}
	fleet, err := st.PlanByID(context.Background(), "fleet")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	fleet.ProviderPlanRef = fleetRef
	if _, err := st.SetPlan(context.Background(), fleet); err != nil {
		t.Fatalf("SetPlan: %v", err)
	}
	return f
}

// checkout starts one on starter, which is what leaves the attempt row every
// first subscription webhook finds itself by, and returns that attempt.
func (f *fixture) checkout(t *testing.T) model.CheckoutAttempt {
	t.Helper()
	return f.checkoutPlan(t, "starter")
}

// checkoutPlan is the same for a named plan.
func (f *fixture) checkoutPlan(t *testing.T, planID string) model.CheckoutAttempt {
	t.Helper()
	ctx := context.Background()
	org, err := f.st.OrganizationByID(ctx, f.orgID)
	if err != nil {
		t.Fatalf("OrganizationByID: %v", err)
	}
	plan, err := f.st.PlanByID(ctx, planID)
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	if _, err := f.billing.StartCheckout(ctx, org, plan, fixtureCustomer,
		"https://hub.example/settings/billing?checkout=success",
		"https://hub.example/settings/billing?checkout=cancelled"); err != nil {
		t.Fatalf("StartCheckout: %v", err)
	}
	attempt, err := f.st.Org(f.orgID).OpenCheckoutAttempt(ctx, "")
	if err != nil {
		t.Fatalf("OpenCheckoutAttempt: %v", err)
	}
	return attempt
}

// attempt is one checkout attempt by id, for the cases that assert how far it
// got.
func (f *fixture) attempt(t *testing.T, id string) model.CheckoutAttempt {
	t.Helper()
	attempt, err := f.st.Org(f.orgID).CheckoutAttemptByID(context.Background(), id)
	if err != nil {
		t.Fatalf("CheckoutAttemptByID: %v", err)
	}
	return attempt
}

// subscription is the organization's row, which every case asserts on.
func (f *fixture) subscription(t *testing.T) model.Subscription {
	t.Helper()
	sub, err := f.st.Org(f.orgID).Subscription(context.Background())
	if err != nil {
		t.Fatalf("Subscription: %v", err)
	}
	return sub
}

// organization is the row the doors are on.
func (f *fixture) organization(t *testing.T) model.Organization {
	t.Helper()
	org, err := f.st.OrganizationByID(context.Background(), f.orgID)
	if err != nil {
		t.Fatalf("OrganizationByID: %v", err)
	}
	return org
}

// eventAt is when every event these tests build was observed, unless a case
// says otherwise. It is deliberately before the fixture's own clock: a
// subscription row remembers when what it says was observed and drops
// anything older, so a snapshot stamped "now" must not look stale beside an
// event stamped a moment later.
var eventAt = time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)

func header(id string) payments.EventHeader { return headerAt(id, eventAt) }

func headerAt(id string, at time.Time) payments.EventHeader {
	return payments.EventHeader{EventID: id, Provider: fixtureProvider, OccurredAt: at}
}

func TestStartCheckoutRecordsTheAttempt(t *testing.T) {
	f := newFixture(t)
	attempt := f.checkout(t)

	if attempt.PlanID != "starter" || attempt.Status != model.CheckoutAttemptOpen {
		t.Errorf("attempt = %+v, want starter/open", attempt)
	}
	if attempt.CheckoutRef != "sess_1" {
		t.Errorf("CheckoutRef = %q, want the handle the provider answered with", attempt.CheckoutRef)
	}
	if attempt.CustomerRef != fixtureCustomer {
		t.Errorf("CustomerRef = %q, want %q", attempt.CustomerRef, fixtureCustomer)
	}
	// Nothing about what the organization pays for has moved: a redirect is
	// not a payment, and the subscription row is written when one lands.
	if _, err := f.st.Org(f.orgID).Subscription(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Subscription() = %v, want ErrNotFound until something is paid", err)
	}
	if len(f.provider.intents) != 1 {
		t.Fatalf("intents = %d, want 1", len(f.provider.intents))
	}
	intent := f.provider.intents[0]
	if intent.PlanRef != starterRef {
		t.Errorf("PlanRef = %q, want %q", intent.PlanRef, starterRef)
	}
	if intent.MerchantReference != attempt.ID {
		t.Errorf("MerchantReference = %q, want the checkout attempt's own id %q", intent.MerchantReference, attempt.ID)
	}
	if got := intent.Metadata[billing.MetadataOrgKey]; got != f.orgID {
		t.Errorf("metadata[%s] = %q, want %q", billing.MetadataOrgKey, got, f.orgID)
	}
	if !intent.IsRecurring() {
		t.Error("intent is not recurring")
	}
	if org := f.organization(t); org.PlanID != "free" {
		t.Errorf("PlanID = %q, want free until the payment lands", org.PlanID)
	}
}

// TestEachCheckoutGetsItsOwnMerchantReference is the reason the reference is
// the attempt's id rather than the organization's: the AgentaOS adapter sends
// it as the idempotency key, so an organization that starts a second checkout
// -- an upgrade attempted twice, or a retry after abandoning the first --
// must not have the second request return the first attempt's session.
func TestEachCheckoutGetsItsOwnMerchantReference(t *testing.T) {
	f := newFixture(t)
	first := f.checkoutPlan(t, "starter")
	second := f.checkoutPlan(t, "fleet")

	if first.ID == second.ID {
		t.Fatalf("two checkout attempts share an id %q", first.ID)
	}
	if len(f.provider.intents) != 2 {
		t.Fatalf("intents = %d, want 2", len(f.provider.intents))
	}
	firstRef := f.provider.intents[0].MerchantReference
	secondRef := f.provider.intents[1].MerchantReference
	if firstRef != first.ID {
		t.Errorf("first MerchantReference = %q, want the attempt id %q", firstRef, first.ID)
	}
	if secondRef != second.ID {
		t.Errorf("second MerchantReference = %q, want the attempt id %q", secondRef, second.ID)
	}
	if firstRef == secondRef {
		t.Errorf("MerchantReference reused across checkouts: %q", firstRef)
	}
}

// TestStartCheckoutLeavesTheActiveSubscriptionAlone is the reason attempts are
// a table of their own: an upgrade that the gateway refuses, or that the buyer
// abandons, must leave the subscription being paid for exactly as it was --
// with its provider reference, so the sweep can still reconcile it.
func TestStartCheckoutLeavesTheActiveSubscriptionAlone(t *testing.T) {
	tests := []struct {
		name string
		// refuse is whether the provider refuses to start the checkout.
		refuse     bool
		wantStatus string
	}{
		{name: "the provider refuses the checkout", refuse: true, wantStatus: model.CheckoutAttemptFailed},
		{name: "the buyer abandons it", wantStatus: model.CheckoutAttemptOpen},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.checkout(t)
			ctx := context.Background()
			if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
				EventHeader:      header("evt_created"),
				SubscriptionRef:  "sub_1",
				Status:           payments.StatusActive,
				Plan:             &payments.Plan{Ref: starterRef},
				CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
				CustomerRef:      fixtureCustomer,
			}); err != nil {
				t.Fatalf("Apply(created): %v", err)
			}
			paying := f.subscription(t)

			if tc.refuse {
				f.provider.checkoutErr = errors.New("the gateway said no")
			}
			org, err := f.st.OrganizationByID(ctx, f.orgID)
			if err != nil {
				t.Fatalf("OrganizationByID: %v", err)
			}
			fleet, err := f.st.PlanByID(ctx, "fleet")
			if err != nil {
				t.Fatalf("PlanByID: %v", err)
			}
			_, err = f.billing.StartCheckout(ctx, org, fleet, fixtureCustomer, "https://x/ok", "https://x/no")
			if tc.refuse && err == nil {
				t.Fatal("StartCheckout succeeded although the provider refused")
			}
			if !tc.refuse && err != nil {
				t.Fatalf("StartCheckout: %v", err)
			}

			got := f.subscription(t)
			if got.ProviderRef != paying.ProviderRef || got.Status != paying.Status || got.PlanID != paying.PlanID {
				t.Errorf("subscription = %+v, want the paying one untouched at %+v", got, paying)
			}
			if org := f.organization(t); org.PlanID != "starter" || org.Disabled() {
				t.Errorf("organization = %+v, want it still on starter and open", org)
			}
			attempt, err := f.st.Org(f.orgID).OpenCheckoutAttempt(ctx, "")
			switch {
			case tc.wantStatus == model.CheckoutAttemptFailed:
				// A failed attempt is closed, so the open lookup skips it and
				// finds the completed checkout's predecessor: nothing.
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("OpenCheckoutAttempt = %+v, %v; want no attempt still open", attempt, err)
				}
			case err != nil:
				t.Fatalf("OpenCheckoutAttempt: %v", err)
			case attempt.PlanID != "fleet" || attempt.Status != tc.wantStatus:
				t.Errorf("attempt = %+v, want fleet/%s", attempt, tc.wantStatus)
			}
		})
	}
}

// TestUpgradeReplacesTheSubscriptionOnlyWhenConfirmed walks the whole upgrade:
// the checkout is paid, the row an organization is billed on stays where it is
// until the provider names the subscription that replaced it, and the old one
// is then cancelled at the gateway.
func TestUpgradeReplacesTheSubscriptionOnlyWhenConfirmed(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}

	upgrade := f.checkoutPlan(t, "fleet")
	if _, err := f.billing.Apply(ctx, payments.CheckoutCompleted{
		EventHeader: header("evt_checkout"),
		CheckoutRef: upgrade.CheckoutRef,
		Metadata:    map[string]string{billing.MetadataOrgKey: f.orgID},
	}); err != nil {
		t.Fatalf("Apply(checkout completed): %v", err)
	}
	// Paid, and waiting: replacing the row now would leave sub_1 running with
	// nothing naming it.
	if got := f.attempt(t, upgrade.ID); got.Status != model.CheckoutAttemptPaid {
		t.Errorf("attempt status = %q, want %q", got.Status, model.CheckoutAttemptPaid)
	}
	if sub := f.subscription(t); sub.ProviderRef != "sub_1" || sub.PlanID != "starter" {
		t.Errorf("subscription = %+v, want sub_1 on starter until the new one is named", sub)
	}

	out, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created_2"),
		SubscriptionRef:  "sub_2",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: fleetRef},
		CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	})
	if err != nil {
		t.Fatalf("Apply(created, the upgrade): %v", err)
	}
	// It was paying before and it is paying now, so nothing crossed the line.
	if out.Transition != billing.TransitionNone {
		t.Errorf("Transition = %q, want none for an upgrade", out.Transition)
	}
	sub := f.subscription(t)
	if sub.ProviderRef != "sub_2" || sub.PlanID != "fleet" {
		t.Errorf("subscription = %+v, want sub_2 on fleet", sub)
	}
	if org := f.organization(t); org.PlanID != "fleet" {
		t.Errorf("organization PlanID = %q, want fleet", org.PlanID)
	}
	if got := f.attempt(t, upgrade.ID); got.Status != model.CheckoutAttemptCompleted {
		t.Errorf("attempt status = %q, want %q", got.Status, model.CheckoutAttemptCompleted)
	}
	if len(f.provider.cancelled) != 1 || f.provider.cancelled[0] != "sub_1" {
		t.Errorf("cancelled = %v, want the subscription the upgrade replaced", f.provider.cancelled)
	}
}

func TestApplyMovesTheOrganization(t *testing.T) {
	created := payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Microsecond),
		CustomerRef:      fixtureCustomer,
	}

	tests := []struct {
		name string
		// events are applied in order after a checkout has been started.
		events         []payments.Event
		wantTransition billing.Transition
		wantStatus     payments.SubscriptionStatus
		wantPlan       string
		wantDisabled   bool
	}{
		{
			name:           "subscription created activates",
			events:         []payments.Event{created},
			wantTransition: billing.TransitionActivated,
			wantStatus:     payments.StatusActive,
			wantPlan:       "starter",
		},
		{
			name: "checkout completed activates on its own",
			events: []payments.Event{payments.CheckoutCompleted{
				EventHeader:       header("evt_checkout"),
				CheckoutRef:       "sess_1",
				MerchantReference: "ignored",
				Metadata:          map[string]string{billing.MetadataOrgKey: "REPLACED"},
			}},
			wantTransition: billing.TransitionActivated,
			wantStatus:     payments.StatusActive,
			wantPlan:       "starter",
		},
		{
			name: "a failed payment while dunning continues changes nothing",
			events: []payments.Event{created, payments.PaymentFailed{
				EventHeader:        header("evt_failed"),
				SubscriptionRef:    "sub_1",
				SubscriptionStatus: payments.StatusPastDue,
			}},
			wantTransition: billing.TransitionNone,
			wantStatus:     payments.StatusPastDue,
			wantPlan:       "starter",
		},
		{
			name: "dunning exhausted lapses",
			events: []payments.Event{created, payments.DunningExhausted{
				EventHeader:     header("evt_dunning"),
				SubscriptionRef: "sub_1",
				Status:          payments.StatusExpired,
			}},
			wantTransition: billing.TransitionLapsed,
			wantStatus:     payments.StatusExpired,
			wantPlan:       "starter",
			wantDisabled:   true,
		},
		{
			name: "expiry lapses",
			events: []payments.Event{created, payments.SubscriptionExpired{
				EventHeader:     header("evt_expired"),
				SubscriptionRef: "sub_1",
				Status:          payments.StatusExpired,
			}},
			wantTransition: billing.TransitionLapsed,
			wantStatus:     payments.StatusExpired,
			wantPlan:       "starter",
			wantDisabled:   true,
		},
		{
			name: "a cancellation at period end keeps the fleet",
			events: []payments.Event{created, payments.SubscriptionCancelled{
				EventHeader:     header("evt_cancelled"),
				SubscriptionRef: "sub_1",
				Status:          payments.StatusActive,
				Timing:          payments.TimingAtPeriodEnd,
				EffectiveAt:     time.Now().Add(20 * 24 * time.Hour),
			}},
			wantTransition: billing.TransitionNone,
			wantStatus:     payments.StatusActive,
			wantPlan:       "starter",
		},
		{
			name: "an immediate cancellation lapses",
			events: []payments.Event{created, payments.SubscriptionCancelled{
				EventHeader:     header("evt_cancelled_now"),
				SubscriptionRef: "sub_1",
				Status:          payments.StatusCancelled,
				Timing:          payments.TimingImmediate,
				EffectiveAt:     time.Now(),
			}},
			wantTransition: billing.TransitionLapsed,
			wantStatus:     payments.StatusCancelled,
			wantPlan:       "starter",
			wantDisabled:   true,
		},
		{
			name: "a renewal after a lapse activates again",
			events: []payments.Event{
				created,
				payments.SubscriptionExpired{
					EventHeader: header("evt_expired"), SubscriptionRef: "sub_1", Status: payments.StatusExpired},
				payments.SubscriptionRenewed{
					EventHeader:      header("evt_renewed"),
					SubscriptionRef:  "sub_1",
					Status:           payments.StatusActive,
					CurrentPeriodEnd: time.Now().Add(30 * 24 * time.Hour),
				},
			},
			wantTransition: billing.TransitionActivated,
			wantStatus:     payments.StatusActive,
			wantPlan:       "starter",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.checkout(t)
			ctx := context.Background()
			var out billing.Outcome
			for _, event := range tc.events {
				// The organization id is only known once the fixture exists,
				// so a checkout event's metadata is filled in here.
				if checkout, ok := event.(payments.CheckoutCompleted); ok {
					checkout.Metadata = map[string]string{billing.MetadataOrgKey: f.orgID}
					event = checkout
				}
				var err error
				out, err = f.billing.Apply(ctx, event)
				if err != nil {
					t.Fatalf("Apply(%T): %v", event, err)
				}
			}
			if out.Transition != tc.wantTransition {
				t.Errorf("Transition = %q, want %q", out.Transition, tc.wantTransition)
			}
			sub := f.subscription(t)
			if sub.Status != string(tc.wantStatus) {
				t.Errorf("Status = %q, want %q", sub.Status, tc.wantStatus)
			}
			if sub.PlanID != tc.wantPlan {
				t.Errorf("PlanID = %q, want %q", sub.PlanID, tc.wantPlan)
			}
			org := f.organization(t)
			if org.Disabled() != tc.wantDisabled {
				t.Errorf("Disabled() = %v, want %v", org.Disabled(), tc.wantDisabled)
			}
			if !tc.wantDisabled && org.PlanID != tc.wantPlan {
				t.Errorf("organization PlanID = %q, want %q", org.PlanID, tc.wantPlan)
			}
		})
	}
}

func TestApplyRefusesAnUnknownSubscription(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	tests := []struct {
		name  string
		event payments.Event
	}{
		{
			name: "a renewal nothing claims",
			event: payments.SubscriptionRenewed{
				EventHeader: header("evt_1"), SubscriptionRef: "sub_elsewhere",
				CurrentPeriodEnd: time.Now().Add(time.Hour)},
		},
		{
			name:  "a checkout with no organization in its metadata",
			event: payments.CheckoutCompleted{EventHeader: header("evt_2"), CheckoutRef: "sess_9"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.billing.Apply(ctx, tc.event); !errors.Is(err, billing.ErrUnknownSubscription) {
				t.Errorf("Apply() error = %v, want ErrUnknownSubscription", err)
			}
		})
	}
}

// TestSubscriptionCreatedBindsByItsOwnAttemptID is the tenancy fix: one email
// opening a checkout in two organizations at once must not have the first
// subscription event resolve to whichever attempt happens to be newest. Where
// the provider echoes the checkout's own attempt id back as the merchant
// reference, that id -- not the customer -- is what the event binds by.
func TestSubscriptionCreatedBindsByItsOwnAttemptID(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	other, err := f.st.AddOrganization(ctx, "other-org")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	starterPlan, err := f.st.PlanByID(ctx, "starter")
	if err != nil {
		t.Fatalf("PlanByID(starter): %v", err)
	}
	fleetPlan, err := f.st.PlanByID(ctx, "fleet")
	if err != nil {
		t.Fatalf("PlanByID(fleet): %v", err)
	}

	// Both organizations check out under the identical customer email -- the
	// one thing a customer-only lookup would have to guess between.
	if _, err := f.billing.StartCheckout(ctx, f.organization(t), starterPlan, fixtureCustomer,
		"https://x/ok", "https://x/no"); err != nil {
		t.Fatalf("StartCheckout (mine): %v", err)
	}
	mine, err := f.st.Org(f.orgID).OpenCheckoutAttempt(ctx, "")
	if err != nil {
		t.Fatalf("OpenCheckoutAttempt (mine): %v", err)
	}
	if _, err := f.billing.StartCheckout(ctx, other, fleetPlan, fixtureCustomer,
		"https://x/ok", "https://x/no"); err != nil {
		t.Fatalf("StartCheckout (other): %v", err)
	}
	theirs, err := f.st.Org(other.ID).OpenCheckoutAttempt(ctx, "")
	if err != nil {
		t.Fatalf("OpenCheckoutAttempt (other): %v", err)
	}

	// theirs is the newer attempt, but the event names mine's organization
	// nowhere -- it names the OTHER attempt by id, which is what a naive
	// "newest wins" tie-break would have gotten backwards were it the other
	// way around. Binding by the id must land on "other", not on whichever
	// is newest.
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:       header("evt_created"),
		SubscriptionRef:   "sub_other",
		Status:            payments.StatusActive,
		Plan:              &payments.Plan{Ref: fleetRef},
		CurrentPeriodEnd:  f.now.Add(30 * 24 * time.Hour),
		CustomerRef:       fixtureCustomer,
		MerchantReference: theirs.ID,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}

	theirSub, err := f.st.Org(other.ID).Subscription(ctx)
	if err != nil {
		t.Fatalf("Subscription (other): %v", err)
	}
	if theirSub.ProviderRef != "sub_other" || theirSub.PlanID != "fleet" {
		t.Errorf("other organization's subscription = %+v, want bound to sub_other on fleet", theirSub)
	}
	if _, err := f.st.Org(f.orgID).Subscription(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("my organization's subscription = %v, want still none", err)
	}
	if got, err := f.st.Org(f.orgID).CheckoutAttemptByID(ctx, mine.ID); err != nil || got.Status != model.CheckoutAttemptOpen {
		t.Errorf("my attempt = %+v, %v; want still open and untouched", got, err)
	}
}

// TestSubscriptionCreatedRefusesAnAmbiguousCustomer is the fallback path's own
// guard: where the provider echoes no merchant reference at all and more than
// one organization has an open checkout for the same customer, applyCreated
// must refuse -- leaving both attempts for the reconcile sweep -- rather than
// bind to whichever happens to be newest.
func TestSubscriptionCreatedRefusesAnAmbiguousCustomer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	other, err := f.st.AddOrganization(ctx, "other-org")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	starterPlan, err := f.st.PlanByID(ctx, "starter")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	if _, err := f.billing.StartCheckout(ctx, f.organization(t), starterPlan, fixtureCustomer,
		"https://x/ok", "https://x/no"); err != nil {
		t.Fatalf("StartCheckout (mine): %v", err)
	}
	if _, err := f.billing.StartCheckout(ctx, other, starterPlan, fixtureCustomer,
		"https://x/ok", "https://x/no"); err != nil {
		t.Fatalf("StartCheckout (other): %v", err)
	}

	_, err = f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	})
	if !errors.Is(err, billing.ErrUnknownSubscription) {
		t.Fatalf("Apply() error = %v, want ErrUnknownSubscription", err)
	}

	for _, orgID := range []string{f.orgID, other.ID} {
		attempt, err := f.st.Org(orgID).OpenCheckoutAttempt(ctx, "")
		if err != nil {
			t.Errorf("OpenCheckoutAttempt(%s): %v", orgID, err)
			continue
		}
		if attempt.Status != model.CheckoutAttemptOpen {
			t.Errorf("attempt for %s = %+v, want still open", orgID, attempt)
		}
	}
}

func TestHandleWebhookIsIdempotent(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	f.provider.event = payments.SubscriptionCreated{
		EventHeader:      header("evt_once"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: time.Now().Add(30 * 24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	}
	webhook := payments.PostWebhook([]byte(`{}`), "/api/billing/webhook/fake", nil)

	out, applied, err := f.billing.HandleWebhook(ctx, webhook)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if !applied || out.Transition != billing.TransitionActivated {
		t.Fatalf("first delivery: applied = %v, transition = %q, want true/activated", applied, out.Transition)
	}
	first := f.subscription(t)

	// The same event id again: the row is untouched and the caller is told
	// there was nothing to do, which is what keeps a redelivered renewal from
	// moving a period end twice.
	f.now = f.now.Add(time.Hour)
	f.provider.event = payments.SubscriptionRenewed{
		EventHeader:      header("evt_once"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		CurrentPeriodEnd: time.Now().Add(90 * 24 * time.Hour),
	}
	out, applied, err = f.billing.HandleWebhook(ctx, webhook)
	if err != nil {
		t.Fatalf("HandleWebhook (redelivery): %v", err)
	}
	if applied {
		t.Error("applied = true for a redelivered event id, want false")
	}
	if out.Transition != billing.TransitionNone {
		t.Errorf("Transition = %q, want none", out.Transition)
	}
	if got := f.subscription(t); !got.CurrentPeriodEnd.Equal(first.CurrentPeriodEnd) {
		t.Errorf("CurrentPeriodEnd = %v, want it unmoved at %v", got.CurrentPeriodEnd, first.CurrentPeriodEnd)
	}
}

func TestHandleWebhookRefusesAnUnverifiedBody(t *testing.T) {
	f := newFixture(t)
	f.provider.err = &payments.WebhookVerificationError{
		Message: "signature does not match", Provider: fixtureProvider, ReasonCode: "signature_mismatch"}

	_, applied, err := f.billing.HandleWebhook(
		context.Background(), payments.PostWebhook([]byte(`{}`), "/api/billing/webhook/fake", nil))
	var refused *payments.WebhookVerificationError
	if !errors.As(err, &refused) {
		t.Fatalf("HandleWebhook error = %v, want a WebhookVerificationError", err)
	}
	if applied {
		t.Error("applied = true for a body that did not verify")
	}
	// Nothing has been read, let alone acted on: verification happens before
	// the payload is parsed, so there is no subscription row to have moved.
	if _, err := f.st.Org(f.orgID).Subscription(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Subscription() error = %v, want ErrNotFound", err)
	}
}

func TestReconcileLapsesAPassedCancellation(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: f.now.Add(24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// The provider still calls it active, and the period it was cancelled at
	// the end of has passed. No event says that; the sweep is what notices.
	f.provider.snapshots["sub_1"] = payments.SubscriptionSnapshot{
		SubscriptionRef:   "sub_1",
		Status:            payments.StatusActive,
		CurrentPeriodEnd:  f.now.Add(-time.Hour),
		CancelAtPeriodEnd: true,
		ObservedAt:        f.now,
	}
	outcomes, err := f.billing.ReconcileAll(ctx)
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if len(outcomes) != 1 || outcomes[0].Transition != billing.TransitionLapsed {
		t.Fatalf("outcomes = %+v, want one lapse", outcomes)
	}
	if org := f.organization(t); !org.Disabled() {
		t.Error("the organization is still enabled after its paid period ended")
	}

	// And again: a sweep that lapsed an organization once must not keep
	// reporting it, or every hour would raise the same alert.
	outcomes, err = f.billing.ReconcileAll(ctx)
	if err != nil {
		t.Fatalf("ReconcileAll (second): %v", err)
	}
	if len(outcomes) != 0 {
		t.Errorf("outcomes = %+v, want none the second time", outcomes)
	}
}

// TestReconcileUnknownStatusLeavesEntitlementAlone is the payment SPI's own
// definition of StatusUnknown: a status the adapter does not recognize means
// leave the row's own state alone, never revoke access on the strength of a
// status this hub cannot interpret.
func TestReconcileUnknownStatusLeavesEntitlementAlone(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	periodEnd := f.now.Add(24 * time.Hour)
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: periodEnd,
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	extended := periodEnd.Add(24 * time.Hour)
	f.provider.snapshots["sub_1"] = payments.SubscriptionSnapshot{
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusUnknown,
		CurrentPeriodEnd: extended,
		ObservedAt:       f.now.Add(time.Minute),
	}
	// ReconcileAll reports only what crossed the line between paying and not;
	// an organization that was active and stays active is not in the list,
	// the same way a second sweep over an already-lapsed one is not.
	outcomes, err := f.billing.ReconcileAll(ctx)
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if len(outcomes) != 0 {
		t.Fatalf("outcomes = %+v, want none: an unknown status must not read as a transition", outcomes)
	}
	if org := f.organization(t); org.Disabled() {
		t.Error("the organization was disabled by a status reconcile could not interpret")
	}
	got := f.subscription(t)
	if got.Status != string(payments.StatusActive) {
		t.Errorf("Status = %q, want the stored ACTIVE left alone rather than overwritten with UNKNOWN", got.Status)
	}
	// Everything else the snapshot did name is still a fact worth recording.
	if !got.CurrentPeriodEnd.Equal(extended) {
		t.Errorf("CurrentPeriodEnd = %v, want %v", got.CurrentPeriodEnd, extended)
	}
}

// TestCancelAtPeriodEndKeepsTheFleetUntilItEnds is what an owner's cancel
// button does: the provider is asked to stop billing, the flag and the date it
// answers with are written down, and nothing is taken away -- the customer has
// paid for the time that is left.
func TestCancelAtPeriodEndKeepsTheFleetUntilItEnds(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	periodEnd := f.now.Add(20 * 24 * time.Hour)
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: periodEnd,
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}
	f.provider.snapshots["sub_1"] = payments.SubscriptionSnapshot{
		SubscriptionRef:   "sub_1",
		Status:            payments.StatusActive,
		CurrentPeriodEnd:  periodEnd,
		CancelAtPeriodEnd: true,
		ObservedAt:        f.now,
	}

	out, err := f.billing.CancelAtPeriodEnd(ctx, f.orgID)
	if err != nil {
		t.Fatalf("CancelAtPeriodEnd: %v", err)
	}
	if out.Transition != billing.TransitionNone {
		t.Errorf("Transition = %q, want none: the period has not ended", out.Transition)
	}
	if f.provider.cancelled[len(f.provider.cancelled)-1] != "sub_1" {
		t.Errorf("cancelled = %v, want sub_1", f.provider.cancelled)
	}
	sub := f.subscription(t)
	if !sub.CancelAtPeriodEnd || sub.ProviderRef != "sub_1" || !sub.CurrentPeriodEnd.Equal(periodEnd) {
		t.Errorf("subscription = %+v, want sub_1 cancelling at %v", sub, periodEnd)
	}
	if org := f.organization(t); org.Disabled() || org.PlanID != "starter" {
		t.Errorf("organization = %+v, want it open and still on starter", org)
	}
}

// TestWebhookClaimAndEffectsCommitTogether is the other half of idempotency:
// an event whose effects failed must not be recorded as handled, or every
// retry the provider sends would be answered "already handled" and the
// transition lost for good.
func TestWebhookClaimAndEffectsCommitTogether(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	webhook := payments.PostWebhook([]byte(`{}`), "/api/billing/webhook/fake", nil)

	// A renewal for a subscription no organization holds: verified, claimed,
	// and then refused by Apply.
	f.provider.event = payments.SubscriptionRenewed{
		EventHeader:      header("evt_lost"),
		SubscriptionRef:  "sub_elsewhere",
		Status:           payments.StatusActive,
		CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
	}
	if _, _, err := f.billing.HandleWebhook(ctx, webhook); !errors.Is(err, billing.ErrUnknownSubscription) {
		t.Fatalf("HandleWebhook error = %v, want ErrUnknownSubscription", err)
	}
	handled, err := f.st.Across().BillingEventHandled(ctx, fixtureProvider, "evt_lost")
	if err != nil {
		t.Fatalf("BillingEventHandled: %v", err)
	}
	if handled {
		t.Fatal("the event is recorded as handled although applying it failed")
	}

	// The provider retries, this time against a hub that can place it, and
	// the delivery does its work.
	f.checkout(t)
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_elsewhere",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: f.now.Add(24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}
	renewedTo := f.now.Add(60 * 24 * time.Hour)
	f.provider.event = payments.SubscriptionRenewed{
		EventHeader:      header("evt_lost"),
		SubscriptionRef:  "sub_elsewhere",
		Status:           payments.StatusActive,
		CurrentPeriodEnd: renewedTo,
	}
	if _, applied, err := f.billing.HandleWebhook(ctx, webhook); err != nil || !applied {
		t.Fatalf("HandleWebhook (retry) = applied %v, %v; want it to do the work", applied, err)
	}
	if got := f.subscription(t); !got.CurrentPeriodEnd.Equal(renewedTo) {
		t.Errorf("CurrentPeriodEnd = %v, want the retry's %v", got.CurrentPeriodEnd, renewedTo)
	}
}

// TestStaleFactsAreIgnored is what unordered delivery costs: a renewal
// followed by the expiry that came before it must leave the organization
// paying, and the same is true of a reconcile sweep answering with a view
// older than the webhook that overtook it.
func TestStaleFactsAreIgnored(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	renewedTo := f.now.Add(30 * 24 * time.Hour)
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      headerAt("evt_created", eventAt),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: f.now,
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}
	if _, err := f.billing.Apply(ctx, payments.SubscriptionRenewed{
		EventHeader:      headerAt("evt_renewed", eventAt.Add(time.Minute)),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		CurrentPeriodEnd: renewedTo,
	}); err != nil {
		t.Fatalf("Apply(renewed): %v", err)
	}

	// The expiry happened before the renewal and arrives after it.
	out, err := f.billing.Apply(ctx, payments.SubscriptionExpired{
		EventHeader:     headerAt("evt_expired", eventAt.Add(30*time.Second)),
		SubscriptionRef: "sub_1",
		Status:          payments.StatusExpired,
	})
	if err != nil {
		t.Fatalf("Apply(expired, late): %v", err)
	}
	if out.Transition != billing.TransitionNone {
		t.Errorf("Transition = %q, want none for a fact older than the row", out.Transition)
	}
	sub := f.subscription(t)
	if sub.Status != string(payments.StatusActive) || !sub.CurrentPeriodEnd.Equal(renewedTo) {
		t.Errorf("subscription = %+v, want it still active until %v", sub, renewedTo)
	}
	if org := f.organization(t); org.Disabled() {
		t.Error("the organization was disabled by an expiry that predates its renewal")
	}

	t.Run("a reconcile answering with an older view changes nothing", func(t *testing.T) {
		f.provider.snapshots["sub_1"] = payments.SubscriptionSnapshot{
			SubscriptionRef:  "sub_1",
			Status:           payments.StatusExpired,
			CurrentPeriodEnd: f.now,
			ObservedAt:       eventAt,
		}
		outcomes, err := f.billing.ReconcileAll(ctx)
		if err != nil {
			t.Fatalf("ReconcileAll: %v", err)
		}
		if len(outcomes) != 0 {
			t.Errorf("outcomes = %+v, want none", outcomes)
		}
		if got := f.subscription(t); got.Status != string(payments.StatusActive) {
			t.Errorf("Status = %q, want it still ACTIVE", got.Status)
		}
	})
}

// TestPlanChangeAtPeriodEndIsDeferred is the other half of "a subscriber keeps
// what they paid for": a downgrade the provider timed for the end of the
// period is written down and applied when that date arrives, not when the
// event does.
func TestPlanChangeAtPeriodEndIsDeferred(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	periodEnd := f.now.Add(10 * 24 * time.Hour)
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: fleetRef},
		CurrentPeriodEnd: periodEnd,
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}

	if _, err := f.billing.Apply(ctx, payments.SubscriptionPlanChanged{
		EventHeader:     header("evt_downgrade"),
		SubscriptionRef: "sub_1",
		Status:          payments.StatusActive,
		PreviousPlan:    payments.Plan{Ref: fleetRef},
		NewPlan:         payments.Plan{Ref: starterRef},
		Timing:          payments.TimingAtPeriodEnd,
		EffectiveAt:     periodEnd,
	}); err != nil {
		t.Fatalf("Apply(plan changed): %v", err)
	}
	sub := f.subscription(t)
	if sub.PlanID != "fleet" {
		t.Errorf("PlanID = %q, want fleet until the period ends", sub.PlanID)
	}
	if sub.PendingPlanID != "starter" || !sub.PendingAt.Equal(periodEnd) {
		t.Errorf("pending = %q at %v, want starter at %v", sub.PendingPlanID, sub.PendingAt, periodEnd)
	}
	if org := f.organization(t); org.PlanID != "fleet" {
		t.Errorf("organization PlanID = %q, want fleet: the hosts are paid for", org.PlanID)
	}

	t.Run("the sweep applies it once the date has passed", func(t *testing.T) {
		f.now = periodEnd.Add(time.Minute)
		f.provider.snapshots["sub_1"] = payments.SubscriptionSnapshot{
			SubscriptionRef:  "sub_1",
			Status:           payments.StatusActive,
			CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
			ObservedAt:       f.now,
		}
		if _, err := f.billing.ReconcileAll(ctx); err != nil {
			t.Fatalf("ReconcileAll: %v", err)
		}
		sub := f.subscription(t)
		if sub.PlanID != "starter" || sub.PendingPlanID != "" {
			t.Errorf("subscription = %+v, want starter with nothing pending", sub)
		}
		if org := f.organization(t); org.PlanID != "starter" {
			t.Errorf("organization PlanID = %q, want starter", org.PlanID)
		}
	})
}

// TestPlanChangeLandsWithoutTheProvider is the same date arriving on a hub
// whose gateway is unreachable: a scheduled change is a date passing, not a
// fact the provider has to be asked for.
func TestPlanChangeLandsWithoutTheProvider(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	periodEnd := f.now.Add(10 * 24 * time.Hour)
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: fleetRef},
		CurrentPeriodEnd: periodEnd,
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}
	if _, err := f.billing.Apply(ctx, payments.SubscriptionPlanChanged{
		EventHeader:     header("evt_downgrade"),
		SubscriptionRef: "sub_1",
		Status:          payments.StatusActive,
		PreviousPlan:    payments.Plan{Ref: fleetRef},
		NewPlan:         payments.Plan{Ref: starterRef},
		Timing:          payments.TimingAtPeriodEnd,
		EffectiveAt:     periodEnd,
	}); err != nil {
		t.Fatalf("Apply(plan changed): %v", err)
	}

	// No snapshot for sub_1, so the fake answers the sweep with an error.
	f.now = periodEnd.Add(time.Minute)
	if _, err := f.billing.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if sub := f.subscription(t); sub.PlanID != "starter" || sub.PendingPlanID != "" {
		t.Errorf("subscription = %+v, want starter with nothing pending", sub)
	}
}

func TestNewProvider(t *testing.T) {
	tests := []struct {
		name    string
		config  billing.Config
		wantID  string
		wantErr bool
	}{
		{name: "no provider", config: billing.Config{}},
		{
			name:   "agentaos",
			config: billing.Config{Provider: "agentaos", Key: "sk_test_abc", WebhookSecret: "whsec_abc"},
			wantID: "agentaos",
		},
		{name: "unknown", config: billing.Config{Provider: "stripe", Key: "sk"}, wantErr: true},
		{name: "no key", config: billing.Config{Provider: "agentaos"}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider, err := billing.NewProvider(tc.config)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NewProvider() error = nil, want one")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewProvider() = %v", err)
			}
			switch {
			case tc.wantID == "" && provider != nil:
				t.Errorf("NewProvider() = %v, want nil", provider)
			case tc.wantID != "" && (provider == nil || provider.ID() != tc.wantID):
				t.Errorf("NewProvider() id = %v, want %q", provider, tc.wantID)
			}
		})
	}
}

// TestConfigCheckoutReady is the rule NewProvider's own key check does not
// cover: a provider with an API key and no webhook secret still builds --
// Reconcile and CancelSubscription take no inbound signature -- but must not
// read as ready to sell a checkout through, since a checkout it opened would
// confirm through nothing.
func TestConfigCheckoutReady(t *testing.T) {
	tests := []struct {
		name   string
		config billing.Config
		want   bool
	}{
		{name: "no provider", config: billing.Config{}},
		{name: "key alone", config: billing.Config{Provider: "agentaos", Key: "sk_test_abc"}},
		{
			name:   "key and webhook secret",
			config: billing.Config{Provider: "agentaos", Key: "sk_test_abc", WebhookSecret: "whsec_abc"},
			want:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.config.CheckoutReady(); got != tc.want {
				t.Errorf("CheckoutReady() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestStartCheckoutNeedsAWebhookSecret is the fix at the point it bites: a
// provider built with a key but no secret must refuse a checkout by name
// rather than open one nothing will ever confirm.
func TestStartCheckoutNeedsAWebhookSecret(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	notReady := billing.New(f.st, f.provider, false, fixturePublicURL, nil, func() time.Time { return f.now })
	plan, err := f.st.PlanByID(ctx, "starter")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	_, err = notReady.StartCheckout(ctx, f.organization(t), plan, fixtureCustomer, "https://x/ok", "https://x/no")
	if !errors.Is(err, billing.ErrCheckoutNeedsWebhookSecret) {
		t.Fatalf("StartCheckout() error = %v, want ErrCheckoutNeedsWebhookSecret", err)
	}
	if _, err := f.st.Org(f.orgID).OpenCheckoutAttempt(ctx, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("OpenCheckoutAttempt = %v, want none written for a refused checkout", err)
	}
}

// TestStartCheckoutNeedsAPublicURL is CallbackURL's own refusal: without the
// hub's own public address there is nowhere absolute to send the provider's
// webhook, and a checkout opened anyway would take a payment through a
// callback that can never be delivered.
func TestStartCheckoutNeedsAPublicURL(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	noPublicURL := billing.New(f.st, f.provider, true, "", nil, func() time.Time { return f.now })
	plan, err := f.st.PlanByID(ctx, "starter")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	_, err = noPublicURL.StartCheckout(ctx, f.organization(t), plan, fixtureCustomer, "https://x/ok", "https://x/no")
	if !errors.Is(err, billing.ErrPublicURLRequired) {
		t.Fatalf("StartCheckout() error = %v, want ErrPublicURLRequired", err)
	}
	if _, err := f.st.Org(f.orgID).OpenCheckoutAttempt(ctx, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("OpenCheckoutAttempt = %v, want none written for a refused checkout", err)
	}
}

// TestStartCheckoutSetsTheCallbackURL is what a ready checkout actually sends:
// the hub's own public address plus the webhook route it is mounted at,
// beside the success and cancel URLs, so the adapter passes it as the
// session's own webhook URL.
func TestStartCheckoutSetsTheCallbackURL(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	if len(f.provider.intents) != 1 {
		t.Fatalf("intents = %d, want 1", len(f.provider.intents))
	}
	want := fixturePublicURL + "/api/billing/webhook/" + fixtureProvider
	if got := f.provider.intents[0].CallbackURL; got != want {
		t.Errorf("CallbackURL = %q, want %q", got, want)
	}
}

func TestPlanMoney(t *testing.T) {
	tests := []struct {
		name     string
		minor    int
		currency string
		want     string
		wantErr  bool
	}{
		{name: "euros", minor: 900, currency: "EUR", want: "9.00 EUR"},
		{name: "dollars", minor: 2900, currency: "usd", want: "29.00 USD"},
		{name: "free", minor: 0, currency: "EUR", want: "0.00 EUR"},
		{name: "an exponent nobody has stated", minor: 900, currency: "JPY", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			money, err := billing.PlanMoney(tc.minor, tc.currency)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("PlanMoney() error = nil, want one")
				}
				return
			}
			if err != nil {
				t.Fatalf("PlanMoney() = %v", err)
			}
			if money.String() != tc.want {
				t.Errorf("PlanMoney() = %q, want %q", money.String(), tc.want)
			}
		})
	}
}

// TestPlanChangeMovesTheHostLimit is the case a transition would miss: a
// subscription that stays active and changes plan has to move the
// organization's limit with it, or an upgrade buys nothing until it lapses.
func TestPlanChangeMovesTheHostLimit(t *testing.T) {
	f := newFixture(t)
	f.checkout(t)
	ctx := context.Background()
	if _, err := f.billing.Apply(ctx, payments.SubscriptionCreated{
		EventHeader:      header("evt_created"),
		SubscriptionRef:  "sub_1",
		Status:           payments.StatusActive,
		Plan:             &payments.Plan{Ref: starterRef},
		CurrentPeriodEnd: f.now.Add(30 * 24 * time.Hour),
		CustomerRef:      fixtureCustomer,
	}); err != nil {
		t.Fatalf("Apply(created): %v", err)
	}

	out, err := f.billing.Apply(ctx, payments.SubscriptionPlanChanged{
		EventHeader:     header("evt_changed"),
		SubscriptionRef: "sub_1",
		Status:          payments.StatusActive,
		PreviousPlan:    payments.Plan{Ref: starterRef},
		NewPlan:         payments.Plan{Ref: fleetRef},
		Timing:          payments.TimingImmediate,
		EffectiveAt:     f.now,
	})
	if err != nil {
		t.Fatalf("Apply(plan changed): %v", err)
	}
	if out.Transition != billing.TransitionNone {
		t.Errorf("Transition = %q, want none: it was paying before and after", out.Transition)
	}
	sub := f.subscription(t)
	if sub.PlanID != "fleet" {
		t.Errorf("subscription PlanID = %q, want fleet", sub.PlanID)
	}
	// Immediate, so nothing is left waiting for a date.
	if sub.PendingPlanID != "" || !sub.PendingAt.IsZero() {
		t.Errorf("pending = %q at %v, want nothing", sub.PendingPlanID, sub.PendingAt)
	}
	if org := f.organization(t); org.PlanID != "fleet" {
		t.Errorf("organization PlanID = %q, want fleet", org.PlanID)
	}
}
