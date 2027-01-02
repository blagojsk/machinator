package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/payments"
)

// The hosted mode's half of the service: sign-up, the billing page's read, the
// checkout a plan's button starts, the webhook the provider posts, and the
// sweep that asks the provider what is actually true.
//
// Everything here is inert on a self-hosted hub. [Service.Hosted] is false,
// the routes that reach these methods are never registered, and the one thing
// that is checked in both modes -- whether an organization has been disabled
// -- is a column nothing sets when nothing is billed.

// Hosted reports whether this hub was started as the paid product. The API,
// MCP and the dashboard each ask it rather than being told separately, so the
// three surfaces cannot disagree about which mode the hub is in.
func (s *Service) Hosted() bool { return s.hosted }

// BillingConfigured reports whether checkout may be offered: a payment
// provider was configured with everything it needs, the webhook secret its
// confirmation depends on included. A hosted hub without one, or with a
// provider but no secret, shows its plans and says checkout is unavailable,
// which is what lets the mode be run before an account exists.
func (s *Service) BillingConfigured() bool { return s.billing != nil && s.billing.CheckoutReady() }

// SignUp creates a user, an organization and the owner membership between
// them, and opens a session -- the same one [Service.SignIn] opens, so a
// visitor who has just signed up is signed in, or, on a hub that requires a
// second factor, held at the enrolment that precedes their first session.
//
// It refuses on a self-hosted hub. The route is not registered there, and a
// second check here is what makes that a property of the service rather than
// of one router.
func (s *Service) SignUp(ctx context.Context, up store.NewSignUp, ip, userAgent string) (SignInResult, error) {
	if !s.hosted {
		return SignInResult{}, fmt.Errorf("%w: this hub does not offer sign-up", ErrForbidden)
	}
	user, org, err := s.st.SignUp(ctx, up)
	if err != nil {
		return SignInResult{}, err
	}
	s.log.Info("hub: signed up", "org", org.Name, "email", user.Email)
	return s.afterPassword(ctx, user, ip, userAgent)
}

// PlanView is one plan as the billing page offers it: the plan itself, its
// price already rendered through [payments.Money], and whether it is the one
// the organization is on.
type PlanView struct {
	model.Plan
	Price   string
	Current bool
	// Upgrade is true for a plan a checkout can be started for: one that
	// ranks above the organization's own, still sold, with a payment link
	// behind it.
	Upgrade bool
}

// BillingView is what /settings/billing renders: the plan, what it allows
// against what is used, the subscription behind it, and the plans on offer.
type BillingView struct {
	Organization model.Organization
	Plan         model.Plan
	Price        string
	HostsUsed    int
	Subscription model.Subscription
	// HasSubscription is false for an organization that has never started a
	// checkout, where Subscription is the zero value.
	HasSubscription bool
	Plans           []PlanView
	// Configured is whether checkout may be offered: a provider is there to
	// send a buyer to, and it has the webhook secret its confirmation needs.
	Configured bool
	// HasProvider is whether a provider is configured at all, whether or not
	// checkout is ready. It is what tells the page apart a hub with no
	// provider from one with a provider still missing its webhook secret,
	// which need two different notices.
	HasProvider bool
}

// Billing is the billing page's read. Owners and admins only: the page names
// what an organization pays and offers to change it, which is not an
// operator's or a viewer's to see.
func (s *Service) Billing(ctx context.Context, v Viewer) (BillingView, error) {
	if err := requireBillingRole(v); err != nil {
		return BillingView{}, err
	}
	org, err := s.st.OrganizationByID(ctx, v.Current.ID)
	if err != nil {
		return BillingView{}, err
	}
	plan, err := s.st.PlanByID(ctx, org.PlanID)
	if err != nil {
		return BillingView{}, err
	}
	hosts, err := s.st.Org(org.ID).CountHosts(ctx)
	if err != nil {
		return BillingView{}, err
	}
	plans, err := s.st.ListPlans(ctx)
	if err != nil {
		return BillingView{}, err
	}
	view := BillingView{
		Organization: org,
		Plan:         plan,
		Price:        planPrice(plan),
		HostsUsed:    hosts,
		Configured:   s.BillingConfigured(),
		HasProvider:  s.billing != nil && s.billing.Configured(),
		Plans:        make([]PlanView, 0, len(plans)),
	}
	for _, p := range plans {
		if !p.Active && p.ID != plan.ID {
			continue
		}
		view.Plans = append(view.Plans, PlanView{
			Plan:    p,
			Price:   planPrice(p),
			Current: p.ID == plan.ID,
			Upgrade: p.Active && p.ProviderPlanRef != "" && p.PriceMinor > 0 && above(p, plan),
		})
	}
	sub, err := s.st.Org(org.ID).Subscription(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return BillingView{}, err
	default:
		view.Subscription, view.HasSubscription = sub, true
	}
	return view, nil
}

// StartCheckout opens a checkout for a plan and returns where to send the
// buyer's browser. The organization comes from the viewer, never from the
// form: a member of one organization cannot buy a plan for another.
func (s *Service) StartCheckout(ctx context.Context, v Viewer, planID, successURL, cancelURL string) (string, error) {
	if err := requireBillingRole(v); err != nil {
		return "", err
	}
	org, err := s.st.OrganizationByID(ctx, v.Current.ID)
	if err != nil {
		return "", err
	}
	plan, err := s.st.PlanByID(ctx, planID)
	if err != nil {
		return "", err
	}
	if !plan.Active {
		return "", fmt.Errorf("%w: plan %q is not on sale", ErrForbidden, plan.ID)
	}
	current, err := s.st.PlanByID(ctx, org.PlanID)
	if err != nil {
		return "", err
	}
	if !above(plan, current) {
		return "", fmt.Errorf("%w: %s is not above %s, and a checkout only ever buys a bigger plan",
			ErrNotAnUpgrade, plan.Name, current.Name)
	}
	// The provider is asked for last: what was asked for is refused for being
	// wrong before it is refused for being unavailable, so a hub with no
	// gateway still answers a bad plan the way a hub with one does.
	if s.billing == nil {
		return "", billing.ErrNoProvider
	}
	return s.billing.StartCheckout(ctx, org, plan, v.User.Email, successURL, cancelURL)
}

// above reports whether one plan ranks higher than another.
//
// sort_order is the operator's own ordering of the price list and decides
// first; price breaks a tie, for two tiers an operator gave the same place.
// Only a plan that ranks above the organization's own may be checked out: a
// checkout buys a second subscription, and buying one for a smaller plan
// would leave the organization paying for both. Moving down is a plan change
// on the subscription that exists, which the provider owns and which arrives
// here as SubscriptionPlanChanged.
func above(candidate, current model.Plan) bool {
	if candidate.SortOrder != current.SortOrder {
		return candidate.SortOrder > current.SortOrder
	}
	return candidate.PriceMinor > current.PriceMinor
}

// CancelSubscription asks the provider to stop billing at the end of the
// period already paid for. Access is not taken away here: the reconcile sweep
// is what notices when that period has actually ended.
func (s *Service) CancelSubscription(ctx context.Context, v Viewer) error {
	if err := requireBillingRole(v); err != nil {
		return err
	}
	if s.billing == nil {
		return billing.ErrNoProvider
	}
	out, err := s.billing.CancelAtPeriodEnd(ctx, v.Current.ID)
	if err != nil {
		return err
	}
	s.emitBilling(ctx, out)
	return nil
}

// HandleBillingWebhook verifies one provider delivery and applies it.
//
// name is the {provider} segment of the route and has to be the configured
// provider's own id: a hub answering for a provider it does not use would be
// verifying a signature against the wrong secret. A body that authenticates
// but names a subscription no organization holds is logged and accepted --
// see [billing.ErrUnknownSubscription].
func (s *Service) HandleBillingWebhook(
	ctx context.Context, name string, body []byte, requestURI string, headers map[string]string) error {
	if s.billing == nil || !s.billing.Configured() {
		return fmt.Errorf("%w: no payments provider", store.ErrNotFound)
	}
	if name != s.billing.ProviderID() {
		return fmt.Errorf("%w: this hub takes payments through %q", store.ErrNotFound, s.billing.ProviderID())
	}
	out, applied, err := s.billing.HandleWebhook(ctx, payments.NewInboundWebhook(
		http.MethodPost, body, requestURI, headers))
	var refused *payments.WebhookVerificationError
	switch {
	case errors.Is(err, billing.ErrUnknownSubscription):
		s.log.Warn("hub: billing webhook for an unknown subscription", "provider", name, "error", err)
		return nil
	case errors.As(err, &refused):
		s.log.Warn("hub: billing webhook refused", "provider", name, "reason", refused.ReasonCode)
		return ErrWebhookRefused
	case err != nil:
		return err
	}
	if applied {
		s.emitBilling(ctx, out)
	}
	return nil
}

// reconcile is the hosted mode's hourly sweep: the provider's own view of
// every subscription the hub holds a reference for, applied.
func (s *Service) reconcile(ctx context.Context) {
	if s.billing == nil || !s.billing.Configured() {
		return
	}
	outcomes, err := s.billing.ReconcileAll(ctx)
	if err != nil {
		s.log.Error("hub: reconcile subscriptions", "error", err)
		return
	}
	for _, out := range outcomes {
		s.emitBilling(ctx, out)
	}
}

// emitBilling writes the event a transition earns. Both kinds are events on
// the organization and carry no host, so alerting routes them the way it
// routes everything else the hub notices.
//
// Subject is deliberately empty rather than out.PlanID: alert.Notifier
// resolves a lapse by the exact (kind, host, subject) key its activation
// pairs with, and an organization that lapses on one plan and reactivates on
// another must still clear the alert the lapse opened. The plan the
// transition happened on is already in out.Message.
func (s *Service) emitBilling(ctx context.Context, out billing.Outcome) {
	switch out.Transition {
	case billing.TransitionActivated:
		s.emit(ctx, out.OrgID, model.Event{
			Kind:     model.EventSubscriptionActivated,
			Message:  out.Message,
			Severity: model.Info,
		})
	case billing.TransitionLapsed:
		s.emit(ctx, out.OrgID, model.Event{
			Kind:     model.EventSubscriptionLapsed,
			Message:  out.Message,
			Severity: model.Critical,
		})
	}
}

// OrganizationView is what the get_organization tool answers: who the caller
// is acting for, what their plan allows, how much of it they are using, and
// whether the organization is open.
//
// It is present in both modes. A self-hosted hub answers with the `free` plan
// it was seeded with, a host limit of 0 -- unlimited, since nothing enforces
// it there -- and "none" for a subscription that does not exist, so the tool
// catalogue does not vary by how the hub was started.
type OrganizationView struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	PlanID             string `json:"plan_id"`
	HostLimit          int    `json:"host_limit"`
	HostsUsed          int    `json:"hosts_used"`
	SubscriptionStatus string `json:"subscription_status"`
	Disabled           bool   `json:"disabled"`
}

// Organization is the caller's own organization, as the MCP tool returns it.
func (s *Service) Organization(ctx context.Context, p model.Principal) (OrganizationView, error) {
	org, err := s.st.OrganizationByID(ctx, p.OrgID)
	if err != nil {
		return OrganizationView{}, err
	}
	hosts, err := s.st.Org(org.ID).CountHosts(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	view := OrganizationView{
		ID: org.ID, Name: org.Name, PlanID: org.PlanID,
		HostsUsed: hosts, SubscriptionStatus: "none", Disabled: org.Disabled(),
	}
	if !s.hosted {
		// A limit nothing enforces is not a limit, and reporting one would
		// have an AI operator refuse to add a host a self-hosted hub would
		// take without comment.
		return view, nil
	}
	plan, err := s.st.PlanByID(ctx, org.PlanID)
	if err != nil {
		return OrganizationView{}, err
	}
	view.HostLimit = plan.HostLimit
	sub, err := s.st.Org(org.ID).Subscription(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return OrganizationView{}, err
	default:
		view.SubscriptionStatus = sub.Status
	}
	return view, nil
}

// SetOrganizationPlan is the operator's override: it moves an organization
// onto a plan without a payment, and records the action against whoever ran
// it. The management CLI is the only caller, which is why it takes an actor
// rather than a principal -- there is no signed-in anybody at a prompt.
func (s *Service) SetOrganizationPlan(ctx context.Context, orgID, planID, actor string) error {
	if _, err := s.st.PlanByID(ctx, planID); err != nil {
		return err
	}
	if err := s.st.SetOrganizationPlan(ctx, orgID, planID); err != nil {
		return err
	}
	return s.Emit(ctx, orgID, model.Event{
		Kind:     model.EventAction,
		Subject:  planID,
		Message:  fmt.Sprintf("plan set to %s", planID),
		Severity: model.Info,
		Actor:    actor,
	})
}

// CanBill reports whether this viewer may reach the billing page. The
// dashboard's nav asks it so that a link is drawn only where it leads
// somewhere; the page itself asks the same question again, because a nav that
// draws no link is not a gate.
func (v Viewer) CanBill() bool { return requireBillingRole(v) == nil }

// EnableOrganization clears a disabled organization's disabled_at by hand and
// records the action. Paying again does this on its own; this is the
// operator's override, for the customer whose payment is coming by other
// means.
func (s *Service) EnableOrganization(ctx context.Context, orgID, actor string) error {
	if err := s.st.SetOrganizationDisabled(ctx, orgID, time.Time{}); err != nil {
		return err
	}
	return s.Emit(ctx, orgID, model.Event{
		Kind:     model.EventAction,
		Message:  "organization enabled",
		Severity: model.Info,
		Actor:    actor,
	})
}

// requireBillingRole is the billing page's gate: an owner or an admin, and
// nobody else. It is ErrForbidden rather than ErrNotFound because the page
// exists and the viewer knows it does -- unlike a resource in another
// organization, there is nothing here to keep secret by pretending otherwise.
func requireBillingRole(v Viewer) error {
	switch v.Role {
	case model.RoleOwner, model.RoleAdmin:
		return nil
	}
	return fmt.Errorf("%w: billing is for owners and admins", ErrForbidden)
}

// planPrice renders a plan's price through the payment SPI's own money type,
// which is where the currency's exponent is known. A price in a currency the
// adapter states no exponent for renders as its minor units and the code, so
// an operator sees that something needs correcting rather than a number that
// is wrong by a factor of a hundred.
func planPrice(plan model.Plan) string {
	if plan.PriceMinor == 0 {
		return "free"
	}
	money, err := billing.PlanMoney(plan.PriceMinor, plan.Currency)
	if err != nil {
		return fmt.Sprintf("%d %s (minor units)", plan.PriceMinor, strings.ToUpper(plan.Currency))
	}
	return money.String()
}

// hostedTicker is how often the reconcile sweep runs. An hour: a subscription
// state that is one hour stale costs nothing, and a provider asked more often
// than that is a rate limit waiting to happen.
const hostedTicker = time.Hour
