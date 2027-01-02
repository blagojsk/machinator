package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The hosted mode's own rows: the plans a hosted hub sells, the subscription
// each organization holds, the checkouts that produce one, the provider
// deliveries already applied, the mode the hub last started in, and the
// sign-up that creates a customer in one transaction.
//
// Three of the five tables are outside tenancy on purpose and 015_hosted.sql
// says why. Everything here works on a self-hosted hub too -- the plans are
// seeded, the subscription table is empty, and nothing reads either, because
// the limit is only enforced where [Store.EnforcePlanLimits] is set and the
// routes only exist where the hub was started hosted.

// The two ways a sign-up collides with what the hub already holds. They are
// separate because the form says which field to correct, and one message for
// both would send a visitor to change the wrong one.
var (
	// ErrEmailTaken is a sign-up for an address that already has an account.
	ErrEmailTaken = errors.New("store: that email already has an account")
	// ErrOrganizationTaken is a sign-up naming an organization that exists.
	ErrOrganizationTaken = errors.New("store: that organization name is taken")
)

// ErrAmbiguousCustomer is what a provider-event binding by customer answers
// when more than one organization has a row open for that customer at once.
// Binding blind to the most recently created one would hand a subscription,
// and the plan and host limit that come with it, to whichever organization
// happened to check out last -- exactly the cross-tenant guess CLAUDE.md's
// tenancy rule forbids. The caller has nothing narrower to retry with; this
// is refused rather than resolved.
var ErrAmbiguousCustomer = errors.New("store: more than one organization has an open row for that customer")

// planColumns is the projection every plan read shares, in scanPlan's order.
const planColumns = `id, name, host_limit, price_minor, currency, provider_plan_ref, active, sort_order`

// subscriptionColumns is the same for subscriptions.
const subscriptionColumns = `org_id, plan_id, status, provider, provider_ref, customer_ref,
	current_period_end, cancel_at_period_end, observed_at, pending_plan_id, pending_at, updated_at`

// checkoutAttemptColumns is the same for checkout attempts, in
// scanCheckoutAttempt's order.
const checkoutAttemptColumns = `id, org_id, plan_id, provider, checkout_ref, customer_ref,
	status, created_at`

// openCheckoutStatuses are the attempts a subscription event may still bind
// to: one that has been redirected to and one whose payment has landed. A
// completed or failed attempt is history and claims nothing.
var openCheckoutStatuses = []string{model.CheckoutAttemptOpen, model.CheckoutAttemptPaid}

// NewSignUp is what the hosted mode's sign-up form collects: a person and the
// organization they are creating in the same breath.
type NewSignUp struct {
	Email            string
	Name             string
	Password         string
	OrganizationName string
}

// SignUp creates a user, an organization and an owner membership, or none of
// the three.
//
// One transaction because a half-finished sign-up is worse than a refused
// one: an organization with no owner is unreachable through the dashboard and
// invisible to everything but the operator's own page.
//
// The password is the visitor's own, unlike CreateUser's generated one, and it
// is hashed here the same way -- there is no path by which it is stored, and
// nothing returns it.
func (s *Store) SignUp(ctx context.Context, up NewSignUp) (model.User, model.Organization, error) {
	email := normalEmail(up.Email)
	if email == "" {
		return model.User{}, model.Organization{}, errors.New("store: email is required")
	}
	orgName, err := requiredName(up.OrganizationName, "organization name")
	if err != nil {
		return model.User{}, model.Organization{}, err
	}
	if up.Password == "" {
		return model.User{}, model.Organization{}, errors.New("store: password is required")
	}
	hash, err := hashPassword(up.Password)
	if err != nil {
		return model.User{}, model.Organization{}, err
	}
	userID, err := s.freeID(ctx, `SELECT COUNT(*) FROM users WHERE id = $1`)
	if err != nil {
		return model.User{}, model.Organization{}, err
	}
	orgID, err := s.freeID(ctx, `SELECT COUNT(*) FROM organizations WHERE id = $1`)
	if err != nil {
		return model.User{}, model.Organization{}, err
	}

	name := strings.TrimSpace(up.Name)
	created := s.now()
	user := model.User{ID: userID, Email: email, Name: name, Active: true, CreatedAt: created}
	org := model.Organization{ID: orgID, Name: orgName, CreatedAt: created, PlanID: defaultPlanID}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once Commit has succeeded

	// The unique constraints are the guarantee; these two reads exist so the
	// form can name the field to change instead of showing a constraint.
	var taken int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE email = $1`, email).Scan(&taken); err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	if taken > 0 {
		return model.User{}, model.Organization{}, ErrEmailTaken
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM organizations WHERE name = $1`, orgName).Scan(&taken); err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	if taken > 0 {
		return model.User{}, model.Organization{}, ErrOrganizationTaken
	}

	const insertOrg = `INSERT INTO organizations (id, name, created_at, plan_id) VALUES ($1, $2, $3, $4)`
	if _, err := tx.Exec(ctx, insertOrg, orgID, orgName, created, defaultPlanID); err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	const insertUser = `INSERT INTO users (id, email, name, password_hash, is_admin, active, created_at)
		VALUES ($1, $2, $3, $4, FALSE, TRUE, $5)`
	if _, err := tx.Exec(ctx, insertUser, userID, email, name, hash, created); err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	const insertMembership = `INSERT INTO memberships (org_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)`
	if _, err := tx.Exec(ctx, insertMembership, orgID, userID, string(model.RoleOwner), created); err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.User{}, model.Organization{}, fmt.Errorf("store: sign up: %w", err)
	}
	return user, org, nil
}

// defaultPlanID is what an organization is on until somebody pays: the plan
// 015_hosted.sql seeds and the column defaults to.
const defaultPlanID = "free"

// ListPlans returns every plan, in the order a billing page offers them:
// sort_order, then id for a tie.
func (s *Store) ListPlans(ctx context.Context) ([]model.Plan, error) {
	return listPlans(ctx, s.pool)
}

// listPlans is the read itself, so the billing transaction can take the same
// list without leaving its own transaction to get it.
func listPlans(ctx context.Context, q querier) ([]model.Plan, error) {
	rows, err := q.Query(ctx, `SELECT `+planColumns+` FROM plans ORDER BY sort_order, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list plans: %w", err)
	}
	defer rows.Close()
	plans := make([]model.Plan, 0)
	for rows.Next() {
		plan, err := scanPlan(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list plans: %w", err)
		}
		plans = append(plans, plan)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list plans: %w", err)
	}
	return plans, nil
}

// PlanByID returns one plan.
func (s *Store) PlanByID(ctx context.Context, id string) (model.Plan, error) {
	q := `SELECT ` + planColumns + ` FROM plans WHERE id = $1`
	plan, err := scanPlan(s.pool.QueryRow(ctx, q, id))
	if notFound(err) {
		return model.Plan{}, fmt.Errorf("store: plan %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Plan{}, fmt.Errorf("store: plan %q: %w", id, err)
	}
	return plan, nil
}

// SetPlan creates or replaces a plan wholesale -- the operator's own write,
// through `mach plan set`. There is no partial update: a plan is a short row
// and a half-applied price is worse than a retyped one.
func (s *Store) SetPlan(ctx context.Context, plan model.Plan) (model.Plan, error) {
	id, err := requiredName(plan.ID, "plan id")
	if err != nil {
		return model.Plan{}, err
	}
	plan.ID = id
	if plan.Name == "" {
		plan.Name = id
	}
	if plan.HostLimit < 0 {
		return model.Plan{}, fmt.Errorf("store: plan %q: host limit cannot be negative", id)
	}
	if plan.PriceMinor < 0 {
		return model.Plan{}, fmt.Errorf("store: plan %q: price cannot be negative", id)
	}
	const q = `INSERT INTO plans (` + planColumns + `) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, host_limit = EXCLUDED.host_limit,
			price_minor = EXCLUDED.price_minor, currency = EXCLUDED.currency,
			provider_plan_ref = EXCLUDED.provider_plan_ref, active = EXCLUDED.active,
			sort_order = EXCLUDED.sort_order`
	_, err = s.pool.Exec(ctx, q, plan.ID, plan.Name, plan.HostLimit, plan.PriceMinor,
		strings.ToUpper(plan.Currency), plan.ProviderPlanRef, plan.Active, plan.SortOrder)
	if err != nil {
		return model.Plan{}, fmt.Errorf("store: set plan %q: %w", id, err)
	}
	plan.Currency = strings.ToUpper(plan.Currency)
	return plan, nil
}

// SetOrganizationPlan moves an organization onto a plan without touching its
// subscription: the operator's override, and what a webhook applies once the
// provider has said which plan was paid for.
func (s *Store) SetOrganizationPlan(ctx context.Context, orgID, planID string) error {
	return setOrganizationPlan(ctx, s.pool, orgID, planID)
}

// setOrganizationPlan is the write itself, shared with the billing
// transaction.
func setOrganizationPlan(ctx context.Context, q execer, orgID, planID string) error {
	tag, err := q.Exec(ctx, `UPDATE organizations SET plan_id = $2 WHERE id = $1`, orgID, planID)
	if err != nil {
		return fmt.Errorf("store: set organization plan: %w", err)
	}
	return checkAffected(tag, fmt.Sprintf("store: organization %q", orgID))
}

// SetOrganizationDisabled closes or reopens an organization's doors. The zero
// time clears it, which is what a payment that succeeded after a lapse does.
func (s *Store) SetOrganizationDisabled(ctx context.Context, orgID string, at time.Time) error {
	return setOrganizationDisabled(ctx, s.pool, orgID, at)
}

// setOrganizationDisabled is the write itself, shared with the billing
// transaction.
func setOrganizationDisabled(ctx context.Context, q execer, orgID string, at time.Time) error {
	tag, err := q.Exec(ctx, `UPDATE organizations SET disabled_at = $2 WHERE id = $1`, orgID, nullTime(at))
	if err != nil {
		return fmt.Errorf("store: set organization disabled: %w", err)
	}
	return checkAffected(tag, fmt.Sprintf("store: organization %q", orgID))
}

// BillingTx is the store as one billing change sees it: the reads the change
// decides on and the writes it makes, all on one transaction.
//
// It exists because a webhook's idempotency claim and the transition that
// claim covers have to commit together. Claimed-then-failed is the worst of
// both: the provider retries, every retry is answered "already handled", and
// the transition is lost for good.
//
// It crosses organizations, like every other lookup that resolves one from
// something a caller presented -- a webhook names a subscription, and whose it
// is, is what the lookup is for. The two methods that hand one out say so in
// their names; the methods on the handle itself do not repeat it.
type BillingTx struct {
	st *Store
	tx pgx.Tx
}

// BillingTxAcrossOrganizations runs fn against one transaction, for the
// billing changes that carry no webhook to claim: the reconcile sweep and the
// cancellation an owner asks for.
func (a *AcrossStore) BillingTxAcrossOrganizations(ctx context.Context, fn func(*BillingTx) error) error {
	return a.within(ctx, func(tx pgx.Tx) error { return fn(&BillingTx{st: a.st, tx: tx}) })
}

// ClaimBillingEventAcrossOrganizations claims one provider delivery and runs
// fn in the same transaction, reporting whether this call is the one that
// claimed it.
//
// A second delivery of the same event -- a redelivery, a retry after a timeout
// the provider never saw the answer to -- answers false without running fn,
// and the caller does nothing but acknowledge it. An fn that fails takes the
// claim down with it, so the next retry is free to do the work.
//
// The claim is a write rather than a read followed by a write: the primary key
// is what makes two simultaneous deliveries of one event resolve to a single
// winner, where a SELECT-then-INSERT would let both through.
func (a *AcrossStore) ClaimBillingEventAcrossOrganizations(
	ctx context.Context, provider, eventID string, fn func(*BillingTx) error) (bool, error) {
	claimed := false
	const claim = `INSERT INTO billing_events (provider, event_id, handled_at) VALUES ($1, $2, $3)
		ON CONFLICT (provider, event_id) DO NOTHING`
	err := a.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, claim, provider, eventID, a.st.now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		claimed = true
		return fn(&BillingTx{st: a.st, tx: tx})
	})
	if err != nil {
		return false, fmt.Errorf("store: claim billing event %q: %w", eventID, err)
	}
	return claimed, nil
}

// BillingEventHandled reports whether a delivery has already been claimed and
// committed. Nothing in the hub branches on it -- the claim itself is the
// mechanism -- and it is here for the tests that assert a failed transition
// left no claim behind.
func (a *AcrossStore) BillingEventHandled(ctx context.Context, provider, eventID string) (bool, error) {
	var n int
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT COUNT(*) FROM billing_events WHERE provider = $1 AND event_id = $2`
		return tx.QueryRow(ctx, q, provider, eventID).Scan(&n)
	})
	if err != nil {
		return false, fmt.Errorf("store: billing event %q: %w", eventID, err)
	}
	return n > 0, nil
}

// Organization is the organization this change is about.
func (b *BillingTx) Organization(ctx context.Context, orgID string) (model.Organization, error) {
	return organizationByID(ctx, b.tx, orgID)
}

// Plans is every plan, which is how a provider's plan reference becomes one
// of the hub's own.
func (b *BillingTx) Plans(ctx context.Context) ([]model.Plan, error) {
	return listPlans(ctx, b.tx)
}

// Subscription is one organization's row, locked FOR UPDATE for the rest of
// this transaction, or ErrNotFound when it holds none.
func (b *BillingTx) Subscription(ctx context.Context, orgID string) (model.Subscription, error) {
	return subscriptionOf(ctx, b.tx, orgID, true)
}

// SetSubscription replaces one organization's row.
func (b *BillingTx) SetSubscription(ctx context.Context, sub model.Subscription) error {
	if sub.UpdatedAt.IsZero() {
		sub.UpdatedAt = b.st.now()
	}
	return setSubscription(ctx, b.tx, sub)
}

// SubscriptionByProviderRef finds the row a provider's subscription id names,
// locked FOR UPDATE for the rest of this transaction.
func (b *BillingTx) SubscriptionByProviderRef(
	ctx context.Context, provider, providerRef string) (model.Subscription, error) {
	return subscriptionByProviderRef(ctx, b.tx, provider, providerRef, true)
}

// UnboundSubscriptionByCustomer finds the row a completed checkout wrote and
// no subscription event has named yet, locked FOR UPDATE for the rest of
// this transaction.
func (b *BillingTx) UnboundSubscriptionByCustomer(
	ctx context.Context, provider, customerRef string) (model.Subscription, error) {
	return unboundSubscriptionByCustomer(ctx, b.tx, provider, customerRef, true)
}

// OpenCheckoutAttempt is an organization's own attempt, by the provider's
// checkout handle where there is one and otherwise the most recent still open.
func (b *BillingTx) OpenCheckoutAttempt(
	ctx context.Context, orgID, checkoutRef string) (model.CheckoutAttempt, error) {
	return openCheckoutAttempt(ctx, b.tx, orgID, checkoutRef)
}

// OpenCheckoutAttemptByCustomer is the attempt a provider's first
// subscription event binds to: the most recent one still open for that
// provider and customer.
func (b *BillingTx) OpenCheckoutAttemptByCustomer(
	ctx context.Context, provider, customerRef string) (model.CheckoutAttempt, error) {
	return openCheckoutAttemptByCustomer(ctx, b.tx, provider, customerRef)
}

// CheckoutAttemptByID finds one checkout attempt by its own id, regardless of
// which organization opened it.
//
// The id is what makes this correlation exact where the customer alone is
// not: it names one row, so a provider that echoes it back on a subscription
// event (as [payments.SubscriptionCreated.MerchantReference]) ties that event
// to the organization which opened this specific checkout, never to whichever
// organization's attempt for the same customer happens to be newest.
func (b *BillingTx) CheckoutAttemptByID(ctx context.Context, id string) (model.CheckoutAttempt, error) {
	return checkoutAttemptByID(ctx, b.tx, id)
}

// SetCheckoutAttemptStatus moves an attempt to its next state.
func (b *BillingTx) SetCheckoutAttemptStatus(ctx context.Context, id, status string) error {
	return setCheckoutAttemptStatus(ctx, b.tx, id, status)
}

// SetOrganizationPlan moves an organization onto a plan.
func (b *BillingTx) SetOrganizationPlan(ctx context.Context, orgID, planID string) error {
	return setOrganizationPlan(ctx, b.tx, orgID, planID)
}

// SetOrganizationDisabled closes or reopens an organization's doors.
func (b *BillingTx) SetOrganizationDisabled(ctx context.Context, orgID string, at time.Time) error {
	return setOrganizationDisabled(ctx, b.tx, orgID, at)
}

// CountHosts is how many hosts this organization holds, which is the number a
// plan's limit is compared against.
func (o *OrgStore) CountHosts(ctx context.Context) (int, error) {
	var n int
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM hosts WHERE org_id = $1`, o.orgID).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count hosts: %w", err)
	}
	return n, nil
}

// Plan is the plan this organization is on, joined through its plan_id.
func (o *OrgStore) Plan(ctx context.Context) (model.Plan, error) {
	q := `SELECT ` + columnsOf("p", planColumns) + ` FROM organizations o JOIN plans p ON p.id = o.plan_id
		WHERE o.id = $1`
	plan, err := scanPlan(o.st.pool.QueryRow(ctx, q, o.orgID))
	if notFound(err) {
		return model.Plan{}, fmt.Errorf("store: plan of organization %q: %w", o.orgID, ErrNotFound)
	}
	if err != nil {
		return model.Plan{}, fmt.Errorf("store: plan of organization %q: %w", o.orgID, err)
	}
	return plan, nil
}

// Subscription is this organization's current standing with the provider, or
// ErrNotFound while it has never bought anything.
func (o *OrgStore) Subscription(ctx context.Context) (model.Subscription, error) {
	var sub model.Subscription
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		sub, err = subscriptionOf(ctx, tx, o.orgID, false)
		return err
	})
	if err != nil {
		return model.Subscription{}, err
	}
	return sub, nil
}

// subscriptionOf is the read itself, shared with the billing transaction.
//
// forUpdate locks the row with SELECT ... FOR UPDATE, for the one caller that
// compares the row it reads against the one it is about to write: without the
// lock, two concurrent transactions can both read the same observed_at, both
// pass the staleness check, and the older fact can commit last and overwrite
// the newer state.
func subscriptionOf(ctx context.Context, q execer, orgID string, forUpdate bool) (model.Subscription, error) {
	sql := `SELECT ` + subscriptionColumns + ` FROM subscriptions WHERE org_id = $1`
	if forUpdate {
		sql += ` FOR UPDATE`
	}
	sub, err := scanSubscription(q.QueryRow(ctx, sql, orgID))
	if notFound(err) {
		return model.Subscription{}, fmt.Errorf("store: subscription of %q: %w", orgID, ErrNotFound)
	}
	if err != nil {
		return model.Subscription{}, fmt.Errorf("store: subscription of %q: %w", orgID, err)
	}
	return sub, nil
}

// SetSubscription writes this organization's subscription, replacing whatever
// row it had. There is one row per organization, so this is an upsert on
// org_id and never an append.
func (o *OrgStore) SetSubscription(ctx context.Context, sub model.Subscription) error {
	sub.OrgID = o.orgID
	if sub.UpdatedAt.IsZero() {
		sub.UpdatedAt = o.st.now()
	}
	return o.within(ctx, func(tx pgx.Tx) error { return setSubscription(ctx, tx, sub) })
}

// setSubscription is the write itself, shared with the billing transaction.
func setSubscription(ctx context.Context, q execer, sub model.Subscription) error {
	const sql = `INSERT INTO subscriptions (` + subscriptionColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (org_id) DO UPDATE SET plan_id = EXCLUDED.plan_id, status = EXCLUDED.status,
			provider = EXCLUDED.provider, provider_ref = EXCLUDED.provider_ref,
			customer_ref = EXCLUDED.customer_ref, current_period_end = EXCLUDED.current_period_end,
			cancel_at_period_end = EXCLUDED.cancel_at_period_end, observed_at = EXCLUDED.observed_at,
			pending_plan_id = EXCLUDED.pending_plan_id, pending_at = EXCLUDED.pending_at,
			updated_at = EXCLUDED.updated_at`
	_, err := q.Exec(ctx, sql, sub.OrgID, sub.PlanID, sub.Status, sub.Provider, sub.ProviderRef,
		sub.CustomerRef, nullTime(sub.CurrentPeriodEnd), sub.CancelAtPeriodEnd, nullTime(sub.ObservedAt),
		nullString(sub.PendingPlanID), nullTime(sub.PendingAt), stored(sub.UpdatedAt))
	if err != nil {
		return fmt.Errorf("store: set subscription of %q: %w", sub.OrgID, err)
	}
	return nil
}

// SubscriptionsAcrossOrganizations returns every subscription that names a
// provider reference, which is the list the hosted reconcile ticker sweeps.
// It crosses organizations because it is one ticker over the whole hub, the
// same way offline detection and retention do.
func (a *AcrossStore) SubscriptionsAcrossOrganizations(ctx context.Context) ([]model.Subscription, error) {
	subs := make([]model.Subscription, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		q := `SELECT ` + subscriptionColumns + ` FROM subscriptions WHERE provider_ref <> '' ORDER BY org_id`
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sub, err := scanSubscription(rows)
			if err != nil {
				return err
			}
			subs = append(subs, sub)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list subscriptions: %w", err)
	}
	return subs, nil
}

// SubscriptionByProviderRefAcrossOrganizations finds the organization a
// provider's subscription belongs to. It crosses organizations for the same
// reason HostByToken does: a webhook names a subscription, and the
// organization is what the lookup is for.
func (a *AcrossStore) SubscriptionByProviderRefAcrossOrganizations(
	ctx context.Context, provider, providerRef string) (model.Subscription, error) {
	var sub model.Subscription
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		sub, err = subscriptionByProviderRef(ctx, tx, provider, providerRef, false)
		return err
	})
	if err != nil {
		return model.Subscription{}, err
	}
	return sub, nil
}

// subscriptionByProviderRef is the read itself, shared with the billing
// transaction. forUpdate is subscriptionOf's own lock, for the same reason.
func subscriptionByProviderRef(
	ctx context.Context, q execer, provider, providerRef string, forUpdate bool) (model.Subscription, error) {
	if strings.TrimSpace(providerRef) == "" {
		return model.Subscription{}, fmt.Errorf("store: subscription by reference: %w", ErrNotFound)
	}
	sql := `SELECT ` + subscriptionColumns + ` FROM subscriptions WHERE provider = $1 AND provider_ref = $2`
	if forUpdate {
		sql += ` FOR UPDATE`
	}
	sub, err := scanSubscription(q.QueryRow(ctx, sql, provider, providerRef))
	if notFound(err) {
		return model.Subscription{}, fmt.Errorf("store: subscription %q: %w", providerRef, ErrNotFound)
	}
	if err != nil {
		return model.Subscription{}, fmt.Errorf("store: subscription %q: %w", providerRef, err)
	}
	return sub, nil
}

// UnboundSubscriptionByCustomerAcrossOrganizations finds the organization
// whose checkout is waiting for its first subscription webhook: a row with no
// provider reference yet, opened for this customer.
//
// It exists because the adapter's subscription payloads carry no metadata of
// ours -- only a customer -- so the first event a new subscription produces
// has no other way home. The most recently updated row wins where one
// customer has two checkouts open, and the caller logs when that happens.
func (a *AcrossStore) UnboundSubscriptionByCustomerAcrossOrganizations(
	ctx context.Context, provider, customerRef string) (model.Subscription, error) {
	var sub model.Subscription
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		sub, err = unboundSubscriptionByCustomer(ctx, tx, provider, customerRef, false)
		return err
	})
	if err != nil {
		return model.Subscription{}, err
	}
	return sub, nil
}

// unboundSubscriptionByCustomer is the read itself, shared with the billing
// transaction. forUpdate is subscriptionOf's own lock, for the same reason.
func unboundSubscriptionByCustomer(
	ctx context.Context, q execer, provider, customerRef string, forUpdate bool) (model.Subscription, error) {
	if strings.TrimSpace(customerRef) == "" {
		return model.Subscription{}, fmt.Errorf("store: subscription by customer: %w", ErrNotFound)
	}
	sql := `SELECT ` + subscriptionColumns + ` FROM subscriptions
		WHERE provider = $1 AND provider_ref = '' AND lower(customer_ref) = lower($2)
		ORDER BY updated_at DESC LIMIT 1`
	if forUpdate {
		sql += ` FOR UPDATE`
	}
	sub, err := scanSubscription(q.QueryRow(ctx, sql, provider, customerRef))
	if notFound(err) {
		return model.Subscription{}, fmt.Errorf("store: subscription for %q: %w", customerRef, ErrNotFound)
	}
	if err != nil {
		return model.Subscription{}, fmt.Errorf("store: subscription for %q: %w", customerRef, err)
	}
	return sub, nil
}

// AddCheckoutAttempt records that this organization is being sent to a
// provider's hosted checkout, and returns the row with the id it was given.
//
// It is written before the redirect because the provider's first subscription
// event carries no metadata of ours -- only a customer -- and this row is what
// it finds its way home by. It is deliberately not the subscription row: a
// checkout that is never finished must leave whatever the organization is
// already paying for exactly as it was.
func (o *OrgStore) AddCheckoutAttempt(
	ctx context.Context, attempt model.CheckoutAttempt) (model.CheckoutAttempt, error) {
	if attempt.PlanID == "" {
		return model.CheckoutAttempt{}, errors.New("store: a checkout attempt needs a plan")
	}
	if attempt.Provider == "" {
		return model.CheckoutAttempt{}, errors.New("store: a checkout attempt needs a provider")
	}
	id, err := o.st.freeID(ctx, `SELECT COUNT(*) FROM checkout_attempts WHERE id = $1`)
	if err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: add checkout attempt: %w", err)
	}
	attempt.ID = id
	attempt.OrgID = o.orgID
	attempt.Status = model.CheckoutAttemptOpen
	attempt.CreatedAt = o.st.now()
	const q = `INSERT INTO checkout_attempts (` + checkoutAttemptColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	err = o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, attempt.ID, attempt.OrgID, attempt.PlanID, attempt.Provider,
			attempt.CheckoutRef, attempt.CustomerRef, attempt.Status, attempt.CreatedAt)
		return err
	})
	if err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: add checkout attempt: %w", err)
	}
	return attempt, nil
}

// SetCheckoutAttemptRef records the handle the provider answered
// StartCheckout with, which is what a completed checkout is matched by.
func (o *OrgStore) SetCheckoutAttemptRef(ctx context.Context, id, checkoutRef string) error {
	return o.affecting(ctx, fmt.Sprintf("store: checkout attempt %q", id), func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE checkout_attempts SET checkout_ref = $3 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, checkoutRef)
		return tag.RowsAffected(), err
	})
}

// SetCheckoutAttemptStatus moves an attempt to its next state.
func (o *OrgStore) SetCheckoutAttemptStatus(ctx context.Context, id, status string) error {
	return o.affecting(ctx, fmt.Sprintf("store: checkout attempt %q", id), func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE checkout_attempts SET status = $3 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, status)
		return tag.RowsAffected(), err
	})
}

// OpenCheckoutAttempt is this organization's attempt that could still become
// a subscription: the one the provider named where it named one, and
// otherwise the most recent still open.
func (o *OrgStore) OpenCheckoutAttempt(ctx context.Context, checkoutRef string) (model.CheckoutAttempt, error) {
	var attempt model.CheckoutAttempt
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		attempt, err = openCheckoutAttempt(ctx, tx, o.orgID, checkoutRef)
		return err
	})
	if err != nil {
		return model.CheckoutAttempt{}, err
	}
	return attempt, nil
}

// CheckoutAttemptByID returns one of this organization's attempts.
func (o *OrgStore) CheckoutAttemptByID(ctx context.Context, id string) (model.CheckoutAttempt, error) {
	var attempt model.CheckoutAttempt
	err := o.within(ctx, func(tx pgx.Tx) error {
		q := `SELECT ` + checkoutAttemptColumns + ` FROM checkout_attempts WHERE org_id = $1 AND id = $2`
		var err error
		attempt, err = scanCheckoutAttempt(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt %q: %w", id, err)
	}
	return attempt, nil
}

// setCheckoutAttemptStatus is the write itself, shared with the billing
// transaction, which knows an attempt's id but not whose it is until it has
// read the row.
func setCheckoutAttemptStatus(ctx context.Context, q execer, id, status string) error {
	const sql = `UPDATE checkout_attempts SET status = $2 WHERE id = $1`
	tag, err := q.Exec(ctx, sql, id, status)
	if err != nil {
		return fmt.Errorf("store: set checkout attempt %q: %w", id, err)
	}
	return checkAffected(tag, fmt.Sprintf("store: checkout attempt %q", id))
}

// openCheckoutAttempt is an organization's own attempt: the one the provider
// named, and otherwise the most recent that could still become a subscription.
//
// The handle is a preference rather than a filter because it is not always
// there -- a provider that echoes none, or a checkout whose handle failed to
// write after the buyer had already been sent to it -- and an organization
// with one open attempt should not lose it to a missing string.
func openCheckoutAttempt(
	ctx context.Context, q execer, orgID, checkoutRef string) (model.CheckoutAttempt, error) {
	sql := `SELECT ` + checkoutAttemptColumns + ` FROM checkout_attempts
		WHERE org_id = $1 AND status = ANY($2)
		ORDER BY (checkout_ref = $3) DESC, created_at DESC LIMIT 1`
	attempt, err := scanCheckoutAttempt(q.QueryRow(ctx, sql, orgID, openCheckoutStatuses, checkoutRef))
	if notFound(err) {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt of %q: %w", orgID, ErrNotFound)
	}
	if err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt of %q: %w", orgID, err)
	}
	return attempt, nil
}

// openCheckoutAttemptByCustomer is the attempt a provider's first
// subscription event binds to.
//
// The most recently created row wins where one customer has two checkouts
// open in the SAME organization, which is the same tie-break the unbound
// subscription lookup makes and for the same reason: the provider tells us
// nothing else to choose by. Across organizations there is no tie to break --
// one email checking out in two organizations at once would otherwise hand
// whichever one is newest the other's subscription, so that case is refused
// with ErrAmbiguousCustomer instead of guessed at.
func openCheckoutAttemptByCustomer(
	ctx context.Context, q execer, provider, customerRef string) (model.CheckoutAttempt, error) {
	if strings.TrimSpace(customerRef) == "" {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt by customer: %w", ErrNotFound)
	}
	const orgCountSQL = `SELECT COUNT(DISTINCT org_id) FROM checkout_attempts
		WHERE provider = $1 AND lower(customer_ref) = lower($2) AND status = ANY($3)`
	var orgCount int
	if err := q.QueryRow(ctx, orgCountSQL, provider, customerRef, openCheckoutStatuses).Scan(&orgCount); err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt for %q: %w", customerRef, err)
	}
	if orgCount > 1 {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt for %q: %w", customerRef, ErrAmbiguousCustomer)
	}
	sql := `SELECT ` + checkoutAttemptColumns + ` FROM checkout_attempts
		WHERE provider = $1 AND lower(customer_ref) = lower($2) AND status = ANY($3)
		ORDER BY created_at DESC LIMIT 1`
	attempt, err := scanCheckoutAttempt(q.QueryRow(ctx, sql, provider, customerRef, openCheckoutStatuses))
	if notFound(err) {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt for %q: %w", customerRef, ErrNotFound)
	}
	if err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt for %q: %w", customerRef, err)
	}
	return attempt, nil
}

// SetHubHosted records the mode the hub is running in, written at startup.
//
// The management commands open the database directly rather than asking a
// running hub, so without this a `mach host add` typed without
// MACHINATOR_HUB_HOSTED in its environment would add a host the hub itself
// would have refused.
func (s *Store) SetHubHosted(ctx context.Context, hosted bool) error {
	const q = `INSERT INTO hub_settings (id, hosted, updated_at) VALUES (TRUE, $1, $2)
		ON CONFLICT (id) DO UPDATE SET hosted = EXCLUDED.hosted, updated_at = EXCLUDED.updated_at`
	if _, err := s.pool.Exec(ctx, q, hosted, s.now()); err != nil {
		return fmt.Errorf("store: set hub mode: %w", err)
	}
	return nil
}

// HubHosted is the mode the last hub to start recorded, and false for a
// database no hub has started against yet.
func (s *Store) HubHosted(ctx context.Context) (bool, error) {
	var hosted bool
	err := s.pool.QueryRow(ctx, `SELECT hosted FROM hub_settings WHERE id`).Scan(&hosted)
	if notFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: hub mode: %w", err)
	}
	return hosted, nil
}

// scanPlan reads one row of planColumns.
func scanPlan(sc scanner) (model.Plan, error) {
	var p model.Plan
	if err := sc.Scan(&p.ID, &p.Name, &p.HostLimit, &p.PriceMinor, &p.Currency,
		&p.ProviderPlanRef, &p.Active, &p.SortOrder); err != nil {
		return model.Plan{}, err
	}
	return p, nil
}

// scanSubscription reads one row of subscriptionColumns.
func scanSubscription(sc scanner) (model.Subscription, error) {
	var s model.Subscription
	var periodEnd, observedAt, pendingAt *time.Time
	var pendingPlan *string
	if err := sc.Scan(&s.OrgID, &s.PlanID, &s.Status, &s.Provider, &s.ProviderRef,
		&s.CustomerRef, &periodEnd, &s.CancelAtPeriodEnd, &observedAt, &pendingPlan,
		&pendingAt, &s.UpdatedAt); err != nil {
		return model.Subscription{}, err
	}
	s.CurrentPeriodEnd = timeOf(periodEnd)
	s.ObservedAt = timeOf(observedAt)
	s.PendingPlanID = stringOf(pendingPlan)
	s.PendingAt = timeOf(pendingAt)
	return s, nil
}

// checkoutAttemptByID is the read itself, shared with the billing
// transaction. Unlike openCheckoutAttempt and openCheckoutAttemptByCustomer,
// it is not filtered to the open statuses: a caller that already has the
// exact id -- echoed back by the provider -- is not choosing among several
// candidates, so an attempt already completed or paid is still the right
// answer and not one to hide.
func checkoutAttemptByID(ctx context.Context, q execer, id string) (model.CheckoutAttempt, error) {
	if strings.TrimSpace(id) == "" {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt: %w", ErrNotFound)
	}
	sql := `SELECT ` + checkoutAttemptColumns + ` FROM checkout_attempts WHERE id = $1`
	attempt, err := scanCheckoutAttempt(q.QueryRow(ctx, sql, id))
	if notFound(err) {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.CheckoutAttempt{}, fmt.Errorf("store: checkout attempt %q: %w", id, err)
	}
	return attempt, nil
}

// scanCheckoutAttempt reads one row of checkoutAttemptColumns.
func scanCheckoutAttempt(sc scanner) (model.CheckoutAttempt, error) {
	var a model.CheckoutAttempt
	if err := sc.Scan(&a.ID, &a.OrgID, &a.PlanID, &a.Provider, &a.CheckoutRef,
		&a.CustomerRef, &a.Status, &a.CreatedAt); err != nil {
		return model.CheckoutAttempt{}, err
	}
	return a, nil
}
