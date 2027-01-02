package store_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Hosted mode's own rows: the plans a hosted hub sells, the sign-up that
// creates a customer, the subscription an organization holds, the checkouts
// that produce one, the mode the hub last started in, and the two columns an
// organization gains. newStore's fixture organization starts on `free` with no
// subscription and no disabled_at, which is what every test below that does
// not say otherwise assumes.

func TestPlans(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	want := []model.Plan{
		{ID: "free", Name: "Free", HostLimit: 2, PriceMinor: 0, Currency: "EUR",
			ProviderPlanRef: "PLACEHOLDER", Active: true, SortOrder: 0},
		{ID: "starter", Name: "Starter", HostLimit: 10, PriceMinor: 900, Currency: "EUR",
			ProviderPlanRef: "PLACEHOLDER", Active: true, SortOrder: 1},
		{ID: "fleet", Name: "Fleet", HostLimit: 50, PriceMinor: 2900, Currency: "EUR",
			ProviderPlanRef: "PLACEHOLDER", Active: true, SortOrder: 2},
	}

	got, err := s.ListPlans(ctx)
	if err != nil {
		t.Fatalf("ListPlans: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("ListPlans = %+v, want %+v", got, want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("plan %d = %+v, want %+v", i, got[i], w)
		}
	}

	t.Run("PlanByID(free) matches", func(t *testing.T) {
		plan, err := s.PlanByID(ctx, "free")
		if err != nil {
			t.Fatalf("PlanByID: %v", err)
		}
		if plan != want[0] {
			t.Errorf("PlanByID(free) = %+v, want %+v", plan, want[0])
		}
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		if _, err := s.PlanByID(ctx, "enterprise"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("PlanByID(unknown) = %v, want store.ErrNotFound", err)
		}
	})
}

func TestSetPlan(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	created, err := s.SetPlan(ctx, model.Plan{
		ID: "enterprise", Name: "Enterprise", HostLimit: 100, PriceMinor: 9900,
		Currency: "eur", ProviderPlanRef: "PLACEHOLDER", Active: true, SortOrder: 3,
	})
	if err != nil {
		t.Fatalf("SetPlan (create): %v", err)
	}
	if created.Currency != "EUR" {
		t.Errorf("currency = %q, want it upper-cased", created.Currency)
	}
	got, err := s.PlanByID(ctx, "enterprise")
	if err != nil {
		t.Fatalf("PlanByID: %v", err)
	}
	if got != created {
		t.Errorf("PlanByID after create = %+v, want %+v", got, created)
	}

	t.Run("replacing changes the row in place", func(t *testing.T) {
		replaced, err := s.SetPlan(ctx, model.Plan{
			ID: "enterprise", Name: "Enterprise", HostLimit: 200, PriceMinor: 19900,
			Currency: "EUR", ProviderPlanRef: "provref-1", Active: true, SortOrder: 3,
		})
		if err != nil {
			t.Fatalf("SetPlan (replace): %v", err)
		}
		got, err := s.PlanByID(ctx, "enterprise")
		if err != nil {
			t.Fatalf("PlanByID: %v", err)
		}
		if got != replaced {
			t.Errorf("PlanByID after replace = %+v, want %+v", got, replaced)
		}
		if got.HostLimit != 200 || got.PriceMinor != 19900 || got.ProviderPlanRef != "provref-1" {
			t.Errorf("plan after replace = %+v, want host limit 200, price 19900, ref provref-1", got)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM plans WHERE id = $1`, "enterprise"); n != 1 {
			t.Errorf("%d rows for enterprise, want the one replaced in place", n)
		}
	})

	tests := []struct {
		name string
		plan model.Plan
	}{
		{"a negative host limit", model.Plan{ID: "bad", HostLimit: -1}},
		{"a negative price", model.Plan{ID: "bad", PriceMinor: -1}},
		{"an empty id", model.Plan{ID: " "}},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			if _, err := s.SetPlan(ctx, tt.plan); err == nil {
				t.Errorf("SetPlan(%+v) succeeded, want an error", tt.plan)
			}
		})
	}
}

func TestSignUp(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	user, org, err := s.SignUp(ctx, store.NewSignUp{
		Email: "you@example.com", Name: "You", Password: "s3cret-pass", OrganizationName: "acme",
	})
	if err != nil {
		t.Fatalf("SignUp: %v", err)
	}

	t.Run("the user exists", func(t *testing.T) {
		found, err := s.UserByEmail(ctx, "you@example.com")
		if err != nil {
			t.Fatalf("UserByEmail: %v", err)
		}
		if found != user {
			t.Errorf("UserByEmail = %+v, want %+v", found, user)
		}
	})

	t.Run("the organization exists, on the free plan and open", func(t *testing.T) {
		found, err := s.OrganizationByName(ctx, "acme")
		if err != nil {
			t.Fatalf("OrganizationByName: %v", err)
		}
		if found != org {
			t.Errorf("OrganizationByName = %+v, want %+v", found, org)
		}
		if found.PlanID != "free" {
			t.Errorf("plan_id = %q, want %q", found.PlanID, "free")
		}
		if found.Disabled() {
			t.Error("a new organization is disabled")
		}
	})

	t.Run("the user is its owner", func(t *testing.T) {
		memberships, err := s.MembershipsForUser(ctx, user.ID)
		if err != nil {
			t.Fatalf("MembershipsForUser: %v", err)
		}
		if len(memberships) != 1 {
			t.Fatalf("MembershipsForUser = %+v, want one membership", memberships)
		}
		if memberships[0].Role != model.RoleOwner {
			t.Errorf("role = %q, want %q", memberships[0].Role, model.RoleOwner)
		}
		if memberships[0].Organization != org {
			t.Errorf("membership organization = %+v, want %+v", memberships[0].Organization, org)
		}
	})

	t.Run("the password given authenticates, and a wrong one does not", func(t *testing.T) {
		if _, err := s.AuthenticateUser(ctx, "you@example.com", "s3cret-pass"); err != nil {
			t.Errorf("AuthenticateUser(right password): %v", err)
		}
		if _, err := s.AuthenticateUser(ctx, "you@example.com", "wrong-pass"); err == nil {
			t.Error("AuthenticateUser accepted a password that was never set")
		}
	})

	t.Run("a second sign-up with the same email is refused and leaves nothing behind", func(t *testing.T) {
		_, _, err := s.SignUp(ctx, store.NewSignUp{
			Email: "you@example.com", Password: "another-pass", OrganizationName: "second-org",
		})
		if !errors.Is(err, store.ErrEmailTaken) {
			t.Fatalf("SignUp (email taken) = %v, want store.ErrEmailTaken", err)
		}
		if _, err := s.OrganizationByName(ctx, "second-org"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("OrganizationByName(second-org) = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("a second sign-up with the same organization name is refused and leaves nothing behind", func(t *testing.T) {
		_, _, err := s.SignUp(ctx, store.NewSignUp{
			Email: "other@example.com", Password: "another-pass", OrganizationName: "acme",
		})
		if !errors.Is(err, store.ErrOrganizationTaken) {
			t.Fatalf("SignUp (organization taken) = %v, want store.ErrOrganizationTaken", err)
		}
		if _, err := s.UserByEmail(ctx, "other@example.com"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("UserByEmail(other@example.com) = %v, want store.ErrNotFound", err)
		}
	})
}

func TestHostLimit(t *testing.T) {
	ctx := context.Background()

	t.Run("with limits off, an organization on free adds a third host without complaint", func(t *testing.T) {
		_, org := newStore(t)
		for _, name := range []string{"web-1", "web-2", "web-3"} {
			if _, _, err := org.AddHost(ctx, name); err != nil {
				t.Fatalf("AddHost(%q): %v", name, err)
			}
		}
	})

	t.Run("with limits on, the third host on free is refused", func(t *testing.T) {
		s, org := newStore(t)
		s.EnforcePlanLimits = true

		if _, _, err := org.AddHost(ctx, "web-1"); err != nil {
			t.Fatalf("AddHost(web-1): %v", err)
		}
		if _, _, err := org.AddHost(ctx, "web-2"); err != nil {
			t.Fatalf("AddHost(web-2): %v", err)
		}
		_, _, err := org.AddHost(ctx, "web-3")
		if !errors.Is(err, model.ErrPlanLimit) {
			t.Fatalf("AddHost(web-3) = %v, want model.ErrPlanLimit", err)
		}
		var limitErr *model.PlanLimitError
		if !errors.As(err, &limitErr) {
			t.Fatalf("AddHost(web-3) = %v, want a *model.PlanLimitError", err)
		}
		if limitErr.Plan != "free" || limitErr.HostLimit != 2 {
			t.Errorf("PlanLimitError = %+v, want plan free and limit 2", limitErr)
		}
		if n, err := org.CountHosts(ctx); err != nil || n != 2 {
			t.Errorf("CountHosts = %d, %v, want 2, <nil>", n, err)
		}

		t.Run("moving the organization onto fleet lets the third host through", func(t *testing.T) {
			if err := s.SetOrganizationPlan(ctx, org.OrgID(), "fleet"); err != nil {
				t.Fatalf("SetOrganizationPlan: %v", err)
			}
			if _, _, err := org.AddHost(ctx, "web-3"); err != nil {
				t.Errorf("AddHost(web-3) on fleet: %v", err)
			}
		})
	})

	t.Run("an SSH host counts against the same limit as an agent host", func(t *testing.T) {
		s, org := newStore(t)
		s.EnforcePlanLimits = true

		if _, _, err := org.AddHost(ctx, "web-1"); err != nil {
			t.Fatalf("AddHost(web-1): %v", err)
		}
		if _, err := org.AddSSHHost(ctx, "gw-1", "deploy", "10.0.0.5", 22, "/keys/gw-1"); err != nil {
			t.Fatalf("AddSSHHost(gw-1): %v", err)
		}
		if _, err := org.AddSSHHost(ctx, "gw-2", "deploy", "10.0.0.6", 22, "/keys/gw-2"); !errors.Is(err, model.ErrPlanLimit) {
			t.Fatalf("AddSSHHost(gw-2) = %v, want model.ErrPlanLimit", err)
		}
		if n, err := org.CountHosts(ctx); err != nil || n != 2 {
			t.Errorf("CountHosts = %d, %v, want 2", n, err)
		}
	})

	// Read committed would let both of these read the same count, both find
	// room and both insert. The organization's row is locked before the count
	// is taken, which is what makes the second one wait and be refused.
	t.Run("two adds racing at the limit resolve to one host and one refusal", func(t *testing.T) {
		s, org := newStore(t)
		s.EnforcePlanLimits = true
		if _, _, err := org.AddHost(ctx, "web-1"); err != nil {
			t.Fatalf("AddHost(web-1): %v", err)
		}

		racers := []string{"race-a", "race-b", "race-c", "race-d"}
		start := make(chan struct{})
		ready := make(chan struct{}, len(racers))
		errs := make(chan error, len(racers))
		for _, name := range racers {
			go func() {
				// One read first, so the pool has a connection per goroutine
				// before the race begins: a TCP handshake in the middle of it
				// would stagger these enough that they never overlap, and the
				// test would pass whether or not anything serialises them.
				if _, err := org.CountHosts(ctx); err != nil {
					errs <- err
					ready <- struct{}{}
					return
				}
				ready <- struct{}{}
				<-start
				_, _, err := org.AddHost(ctx, name)
				errs <- err
			}()
		}
		for range racers {
			<-ready
		}
		close(start)

		added, refused := 0, 0
		for range racers {
			switch err := <-errs; {
			case err == nil:
				added++
			case errors.Is(err, model.ErrPlanLimit):
				refused++
			default:
				t.Errorf("AddHost = %v, want nil or model.ErrPlanLimit", err)
			}
		}
		if added != 1 || refused != len(racers)-1 {
			t.Errorf("%d added and %d refused, want one and %d", added, refused, len(racers)-1)
		}
		if n, err := org.CountHosts(ctx); err != nil || n != 2 {
			t.Errorf("CountHosts = %d, %v; want the plan's 2", n, err)
		}
	})
}

func TestClaimBillingEvent(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	across := s.Across()

	claimed, err := across.ClaimBillingEventAcrossOrganizations(ctx, "agentaos", "evt_1",
		func(tx *store.BillingTx) error {
			return tx.SetSubscription(ctx, model.Subscription{
				OrgID: org.OrgID(), PlanID: "starter", Status: "ACTIVE", Provider: "agentaos",
				ProviderRef: "sub_1",
			})
		})
	if err != nil {
		t.Fatalf("ClaimBillingEventAcrossOrganizations: %v", err)
	}
	if !claimed {
		t.Error("the first delivery of an event was not claimed")
	}
	if sub, err := org.Subscription(ctx); err != nil || sub.ProviderRef != "sub_1" {
		t.Errorf("Subscription = %+v, %v; want the row the claim's own transaction wrote", sub, err)
	}

	t.Run("a redelivery of the same event is not claimed again", func(t *testing.T) {
		ran := false
		claimed, err := across.ClaimBillingEventAcrossOrganizations(ctx, "agentaos", "evt_1",
			func(*store.BillingTx) error {
				ran = true
				return nil
			})
		if err != nil {
			t.Fatalf("ClaimBillingEventAcrossOrganizations: %v", err)
		}
		if claimed || ran {
			t.Errorf("a redelivery was claimed = %v and ran = %v, want neither", claimed, ran)
		}
	})

	t.Run("a different event id is claimed", func(t *testing.T) {
		claimed, err := across.ClaimBillingEventAcrossOrganizations(ctx, "agentaos", "evt_2",
			func(*store.BillingTx) error { return nil })
		if err != nil {
			t.Fatalf("ClaimBillingEventAcrossOrganizations: %v", err)
		}
		if !claimed {
			t.Error("a different event id was not claimed")
		}
	})

	// The whole reason the claim and the writes share a transaction: a
	// transition that failed must leave no claim behind, or the provider's
	// retries would each be answered "already handled" and the change lost.
	t.Run("a failed transition releases the claim and undoes its writes", func(t *testing.T) {
		boom := errors.New("boom")
		_, err := across.ClaimBillingEventAcrossOrganizations(ctx, "agentaos", "evt_3",
			func(tx *store.BillingTx) error {
				if err := tx.SetOrganizationDisabled(ctx, org.OrgID(), base); err != nil {
					return err
				}
				return boom
			})
		if !errors.Is(err, boom) {
			t.Fatalf("ClaimBillingEventAcrossOrganizations error = %v, want boom", err)
		}
		handled, err := across.BillingEventHandled(ctx, "agentaos", "evt_3")
		if err != nil {
			t.Fatalf("BillingEventHandled: %v", err)
		}
		if handled {
			t.Error("the event is recorded as handled although applying it failed")
		}
		organization, err := s.OrganizationByID(ctx, org.OrgID())
		if err != nil {
			t.Fatalf("OrganizationByID: %v", err)
		}
		if organization.Disabled() {
			t.Error("the failed transition's write survived its own rollback")
		}

		// And the retry the provider sends next does the work.
		claimed, err := across.ClaimBillingEventAcrossOrganizations(ctx, "agentaos", "evt_3",
			func(*store.BillingTx) error { return nil })
		if err != nil {
			t.Fatalf("ClaimBillingEventAcrossOrganizations (retry): %v", err)
		}
		if !claimed {
			t.Error("the retry of a released event was not claimed")
		}
	})
}

func TestCheckoutAttempts(t *testing.T) {
	ctx := context.Background()

	t.Run("an attempt round-trips and starts open", func(t *testing.T) {
		_, org := newStore(t)
		attempt, err := org.AddCheckoutAttempt(ctx, model.CheckoutAttempt{
			PlanID: "starter", Provider: "agentaos", CustomerRef: "owner@example.com",
		})
		if err != nil {
			t.Fatalf("AddCheckoutAttempt: %v", err)
		}
		if attempt.ID == "" || attempt.Status != model.CheckoutAttemptOpen {
			t.Fatalf("AddCheckoutAttempt = %+v, want an id and status open", attempt)
		}
		if err := org.SetCheckoutAttemptRef(ctx, attempt.ID, "sess_1"); err != nil {
			t.Fatalf("SetCheckoutAttemptRef: %v", err)
		}
		got, err := org.CheckoutAttemptByID(ctx, attempt.ID)
		if err != nil {
			t.Fatalf("CheckoutAttemptByID: %v", err)
		}
		if got.OrgID != org.OrgID() || got.PlanID != "starter" || got.CheckoutRef != "sess_1" ||
			got.CustomerRef != "owner@example.com" || !got.CreatedAt.Equal(base) {
			t.Errorf("CheckoutAttemptByID = %+v, want the row that was written", got)
		}
	})

	t.Run("an attempt needs a plan and a provider", func(t *testing.T) {
		_, org := newStore(t)
		for _, attempt := range []model.CheckoutAttempt{
			{Provider: "agentaos"},
			{PlanID: "starter"},
		} {
			if _, err := org.AddCheckoutAttempt(ctx, attempt); err == nil {
				t.Errorf("AddCheckoutAttempt(%+v) succeeded, want a refusal", attempt)
			}
		}
	})

	t.Run("only an open or paid attempt is found by customer", func(t *testing.T) {
		s, org := newStore(t)
		attempt, err := org.AddCheckoutAttempt(ctx, model.CheckoutAttempt{
			PlanID: "starter", Provider: "agentaos", CustomerRef: "Owner@Example.com",
		})
		if err != nil {
			t.Fatalf("AddCheckoutAttempt: %v", err)
		}
		// The lookup is the billing transaction's, because that is the only
		// caller: a webhook knows a customer and has yet to learn whose it is.
		found := func(t *testing.T) (model.CheckoutAttempt, error) {
			t.Helper()
			var got model.CheckoutAttempt
			var lookup error
			if err := s.Across().BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
				got, lookup = tx.OpenCheckoutAttemptByCustomer(ctx, "agentaos", "owner@example.com")
				return nil
			}); err != nil {
				t.Fatalf("BillingTxAcrossOrganizations: %v", err)
			}
			return got, lookup
		}
		got, err := found(t)
		if err != nil || got.ID != attempt.ID {
			t.Fatalf("OpenCheckoutAttemptByCustomer = %+v, %v; want the open attempt", got, err)
		}
		if err := org.SetCheckoutAttemptStatus(ctx, attempt.ID, model.CheckoutAttemptCompleted); err != nil {
			t.Fatalf("SetCheckoutAttemptStatus: %v", err)
		}
		if _, err := found(t); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("OpenCheckoutAttemptByCustomer (completed) = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("another organization's attempt is not this one's", func(t *testing.T) {
		s, org := newStore(t)
		attempt, err := org.AddCheckoutAttempt(ctx, model.CheckoutAttempt{
			PlanID: "starter", Provider: "agentaos", CustomerRef: "owner@example.com",
		})
		if err != nil {
			t.Fatalf("AddCheckoutAttempt: %v", err)
		}
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		if _, err := s.Org(other.ID).CheckoutAttemptByID(ctx, attempt.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("CheckoutAttemptByID across organizations = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("two organizations open for the same customer refuse the by-customer lookup", func(t *testing.T) {
		// This is the tenancy bug: one email opening a checkout in two
		// organizations at once used to resolve to whichever attempt was
		// newest, handing a subscription and its plan to the wrong
		// organization. The lookup a provider's first subscription event
		// binds by must refuse instead of guessing.
		s, org := newStore(t)
		mine, err := org.AddCheckoutAttempt(ctx, model.CheckoutAttempt{
			PlanID: "starter", Provider: "agentaos", CustomerRef: "shared@example.com",
		})
		if err != nil {
			t.Fatalf("AddCheckoutAttempt: %v", err)
		}
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		theirs, err := s.Org(other.ID).AddCheckoutAttempt(ctx, model.CheckoutAttempt{
			PlanID: "fleet", Provider: "agentaos", CustomerRef: "shared@example.com",
		})
		if err != nil {
			t.Fatalf("AddCheckoutAttempt (other): %v", err)
		}
		var lookup error
		if err := s.Across().BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
			_, lookup = tx.OpenCheckoutAttemptByCustomer(ctx, "agentaos", "shared@example.com")
			return nil
		}); err != nil {
			t.Fatalf("BillingTxAcrossOrganizations: %v", err)
		}
		if !errors.Is(lookup, store.ErrAmbiguousCustomer) {
			t.Fatalf("OpenCheckoutAttemptByCustomer = %v, want store.ErrAmbiguousCustomer", lookup)
		}
		// Refused, not resolved: both attempts are left exactly as they were.
		for _, want := range []model.CheckoutAttempt{mine, theirs} {
			got, err := s.Org(want.OrgID).CheckoutAttemptByID(ctx, want.ID)
			if err != nil {
				t.Fatalf("CheckoutAttemptByID(%s): %v", want.ID, err)
			}
			if got.Status != model.CheckoutAttemptOpen {
				t.Errorf("attempt %s status = %q, want still open", want.ID, got.Status)
			}
		}
	})

	t.Run("CheckoutAttemptByID crosses organizations by the id alone", func(t *testing.T) {
		// Unlike the customer, an attempt id names one row: the billing
		// transaction's own lookup is what a provider's merchant reference
		// binds by, and it needs no organization to already be known.
		s, org := newStore(t)
		attempt, err := org.AddCheckoutAttempt(ctx, model.CheckoutAttempt{
			PlanID: "starter", Provider: "agentaos", CustomerRef: "owner@example.com",
		})
		if err != nil {
			t.Fatalf("AddCheckoutAttempt: %v", err)
		}
		var got model.CheckoutAttempt
		var lookup error
		if err := s.Across().BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
			got, lookup = tx.CheckoutAttemptByID(ctx, attempt.ID)
			return nil
		}); err != nil {
			t.Fatalf("BillingTxAcrossOrganizations: %v", err)
		}
		if lookup != nil || got.OrgID != org.OrgID() || got.ID != attempt.ID {
			t.Fatalf("CheckoutAttemptByID = %+v, %v; want %+v", got, lookup, attempt)
		}
		if err := s.Across().BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
			_, err := tx.CheckoutAttemptByID(ctx, "no-such-attempt")
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("CheckoutAttemptByID(unknown) = %v, want store.ErrNotFound", err)
			}
			return nil
		}); err != nil {
			t.Fatalf("BillingTxAcrossOrganizations: %v", err)
		}
	})
}

func TestHubSettings(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	hosted, err := s.HubHosted(ctx)
	if err != nil {
		t.Fatalf("HubHosted: %v", err)
	}
	if hosted {
		t.Error("a database no hub has started against reports itself hosted")
	}

	for _, want := range []bool{true, false, true} {
		if err := s.SetHubHosted(ctx, want); err != nil {
			t.Fatalf("SetHubHosted(%v): %v", want, err)
		}
		got, err := s.HubHosted(ctx)
		if err != nil {
			t.Fatalf("HubHosted: %v", err)
		}
		if got != want {
			t.Errorf("HubHosted = %v, want %v", got, want)
		}
	}
	if n := count(t, s, `SELECT COUNT(*) FROM hub_settings`); n != 1 {
		t.Errorf("%d rows in hub_settings, want the one that is replaced in place", n)
	}
}

func TestSubscriptions(t *testing.T) {
	ctx := context.Background()

	t.Run("SetSubscription then Subscription round-trips every field", func(t *testing.T) {
		_, org := newStore(t)
		periodEnd := base.Add(30 * 24 * time.Hour)
		sub := model.Subscription{
			PlanID: "starter", Status: "ACTIVE", Provider: "agentaos",
			ProviderRef: "sub_123", CustomerRef: "cus_123",
			CurrentPeriodEnd: periodEnd, CancelAtPeriodEnd: true,
			ObservedAt: base, PendingPlanID: "fleet", PendingAt: periodEnd,
		}
		if err := org.SetSubscription(ctx, sub); err != nil {
			t.Fatalf("SetSubscription: %v", err)
		}
		got, err := org.Subscription(ctx)
		if err != nil {
			t.Fatalf("Subscription: %v", err)
		}
		if got.OrgID != org.OrgID() || got.PlanID != sub.PlanID || got.Status != sub.Status ||
			got.Provider != sub.Provider || got.ProviderRef != sub.ProviderRef ||
			got.CustomerRef != sub.CustomerRef || got.CancelAtPeriodEnd != sub.CancelAtPeriodEnd {
			t.Errorf("Subscription = %+v, want the fields written for %q", got, org.OrgID())
		}
		if !got.CurrentPeriodEnd.Equal(periodEnd) {
			t.Errorf("current_period_end = %v, want %v", got.CurrentPeriodEnd, periodEnd)
		}
		if !got.UpdatedAt.Equal(base) {
			t.Errorf("updated_at = %v, want the clock's %v", got.UpdatedAt, base)
		}
		if !got.ObservedAt.Equal(base) {
			t.Errorf("observed_at = %v, want %v", got.ObservedAt, base)
		}
		if got.PendingPlanID != "fleet" || !got.PendingAt.Equal(periodEnd) {
			t.Errorf("pending plan = %q at %v, want fleet at %v", got.PendingPlanID, got.PendingAt, periodEnd)
		}

		t.Run("a row with neither reads them back empty", func(t *testing.T) {
			bare := model.Subscription{PlanID: "free", Status: "EXPIRED", Provider: "agentaos"}
			if err := org.SetSubscription(ctx, bare); err != nil {
				t.Fatalf("SetSubscription: %v", err)
			}
			got, err := org.Subscription(ctx)
			if err != nil {
				t.Fatalf("Subscription: %v", err)
			}
			if !got.ObservedAt.IsZero() || got.PendingPlanID != "" || !got.PendingAt.IsZero() {
				t.Errorf("Subscription = %+v, want no observation and no pending plan", got)
			}
		})
	})

	t.Run("a second SetSubscription replaces the row rather than adding one", func(t *testing.T) {
		s, org := newStore(t)
		first := model.Subscription{PlanID: "starter", Status: "ACTIVE", Provider: "agentaos", ProviderRef: "sub_1"}
		if err := org.SetSubscription(ctx, first); err != nil {
			t.Fatalf("SetSubscription (first): %v", err)
		}
		second := model.Subscription{PlanID: "fleet", Status: "PAST_DUE", Provider: "agentaos", ProviderRef: "sub_1"}
		if err := org.SetSubscription(ctx, second); err != nil {
			t.Fatalf("SetSubscription (second): %v", err)
		}
		got, err := org.Subscription(ctx)
		if err != nil {
			t.Fatalf("Subscription: %v", err)
		}
		if got.PlanID != "fleet" || got.Status != "PAST_DUE" {
			t.Errorf("Subscription after replace = %+v, want plan fleet, status PAST_DUE", got)
		}
		if n := count(t, s, `SELECT COUNT(*) FROM subscriptions WHERE org_id = $1`, org.OrgID()); n != 1 {
			t.Errorf("%d subscription rows for one organization, want 1", n)
		}
	})

	t.Run("an organization with none is not found", func(t *testing.T) {
		_, org := newStore(t)
		if _, err := org.Subscription(ctx); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Subscription (none) = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("SubscriptionsAcrossOrganizations returns only rows with a provider_ref", func(t *testing.T) {
		s, org := newStore(t)
		if err := org.SetSubscription(ctx, model.Subscription{
			PlanID: "starter", Status: "ACTIVE", Provider: "agentaos", ProviderRef: "sub_bound",
		}); err != nil {
			t.Fatalf("SetSubscription (bound): %v", err)
		}
		unbound, err := s.AddOrganization(ctx, "unbound")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		if err := s.Org(unbound.ID).SetSubscription(ctx, model.Subscription{
			PlanID: "starter", Status: "INCOMPLETE", Provider: "agentaos", CustomerRef: "cus_unbound",
		}); err != nil {
			t.Fatalf("SetSubscription (unbound): %v", err)
		}

		subs, err := s.Across().SubscriptionsAcrossOrganizations(ctx)
		if err != nil {
			t.Fatalf("SubscriptionsAcrossOrganizations: %v", err)
		}
		if len(subs) != 1 || subs[0].ProviderRef != "sub_bound" {
			t.Errorf("SubscriptionsAcrossOrganizations = %+v, want only the bound row", subs)
		}
	})

	t.Run("SubscriptionByProviderRefAcrossOrganizations finds one by its reference", func(t *testing.T) {
		s, org := newStore(t)
		if err := org.SetSubscription(ctx, model.Subscription{
			PlanID: "starter", Status: "ACTIVE", Provider: "agentaos", ProviderRef: "sub_findme",
		}); err != nil {
			t.Fatalf("SetSubscription: %v", err)
		}
		got, err := s.Across().SubscriptionByProviderRefAcrossOrganizations(ctx, "agentaos", "sub_findme")
		if err != nil {
			t.Fatalf("SubscriptionByProviderRefAcrossOrganizations: %v", err)
		}
		if got.OrgID != org.OrgID() {
			t.Errorf("org_id = %q, want %q", got.OrgID, org.OrgID())
		}

		_, err = s.Across().SubscriptionByProviderRefAcrossOrganizations(ctx, "agentaos", "sub_unknown")
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SubscriptionByProviderRefAcrossOrganizations(unknown) = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("UnboundSubscriptionByCustomerAcrossOrganizations finds an unbound row by customer", func(t *testing.T) {
		s, org := newStore(t)
		if err := org.SetSubscription(ctx, model.Subscription{
			PlanID: "starter", Status: "INCOMPLETE", Provider: "agentaos", CustomerRef: "Cus_Waiting",
		}); err != nil {
			t.Fatalf("SetSubscription (unbound): %v", err)
		}
		got, err := s.Across().UnboundSubscriptionByCustomerAcrossOrganizations(ctx, "agentaos", "cus_waiting")
		if err != nil {
			t.Fatalf("UnboundSubscriptionByCustomerAcrossOrganizations: %v", err)
		}
		if got.OrgID != org.OrgID() {
			t.Errorf("org_id = %q, want %q", got.OrgID, org.OrgID())
		}

		bound, err := s.AddOrganization(ctx, "bound")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		if err := s.Org(bound.ID).SetSubscription(ctx, model.Subscription{
			PlanID: "starter", Status: "ACTIVE", Provider: "agentaos",
			ProviderRef: "sub_already", CustomerRef: "cus_bound",
		}); err != nil {
			t.Fatalf("SetSubscription (bound): %v", err)
		}
		_, err = s.Across().UnboundSubscriptionByCustomerAcrossOrganizations(ctx, "agentaos", "cus_bound")
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("UnboundSubscriptionByCustomerAcrossOrganizations (already bound) = %v, want store.ErrNotFound", err)
		}
	})
}

// TestBillingTxSubscriptionLocksTheRow is the mechanism the stale-fact check
// relies on: two transactions racing to apply a fact to one subscription
// must not both read it before either writes, or the older fact can commit
// last and overwrite the newer state. BillingTx.Subscription takes the row
// with SELECT ... FOR UPDATE, so a second transaction's read of the same row
// blocks until the first has committed.
func TestBillingTxSubscriptionLocksTheRow(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	if err := org.SetSubscription(ctx, model.Subscription{
		PlanID: "starter", Status: "ACTIVE", Provider: "agentaos", ProviderRef: "sub_lock",
	}); err != nil {
		t.Fatalf("SetSubscription: %v", err)
	}

	across := s.Across()
	holding := make(chan struct{})
	release := make(chan struct{})
	var released atomic.Bool
	var sawReleased atomic.Bool

	first := make(chan error, 1)
	go func() {
		first <- across.BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
			if _, err := tx.Subscription(ctx, org.OrgID()); err != nil {
				return err
			}
			close(holding)
			<-release
			return nil
		})
	}()

	<-holding
	second := make(chan error, 1)
	go func() {
		second <- across.BillingTxAcrossOrganizations(ctx, func(tx *store.BillingTx) error {
			_, err := tx.Subscription(ctx, org.OrgID())
			sawReleased.Store(released.Load())
			return err
		})
	}()

	// Long enough that a second transaction not blocked on the row's lock
	// would have finished its read well before this goroutine lets the first
	// one commit.
	time.Sleep(200 * time.Millisecond)
	released.Store(true)
	close(release)

	if err := <-first; err != nil {
		t.Fatalf("first transaction: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("second transaction: %v", err)
	}
	if !sawReleased.Load() {
		t.Error("the second transaction's Subscription read returned before the first committed: the row is not locked")
	}
}

// TestSubscriptionsCrossOrganizationIsolation is the scoped-handle half of
// tenancy: schema_test.go already asserts the row-level security policy
// generically, and this is what OrgStore.Subscription adds on top of it.
func TestSubscriptionsCrossOrganizationIsolation(t *testing.T) {
	s, orgA := newStore(t)
	ctx := context.Background()

	b, err := s.AddOrganization(ctx, "org-b")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := s.Org(b.ID)

	if err := orgA.SetSubscription(ctx, model.Subscription{
		PlanID: "starter", Status: "ACTIVE", Provider: "agentaos", ProviderRef: "sub_a",
	}); err != nil {
		t.Fatalf("SetSubscription (a): %v", err)
	}
	if err := orgB.SetSubscription(ctx, model.Subscription{
		PlanID: "fleet", Status: "TRIALING", Provider: "agentaos", ProviderRef: "sub_b",
	}); err != nil {
		t.Fatalf("SetSubscription (b): %v", err)
	}

	t.Run("each organization reads its own row and never the other's", func(t *testing.T) {
		gotA, err := orgA.Subscription(ctx)
		if err != nil {
			t.Fatalf("Subscription (a): %v", err)
		}
		if gotA.ProviderRef != "sub_a" {
			t.Errorf("a's subscription = %+v, want provider_ref sub_a", gotA)
		}
		gotB, err := orgB.Subscription(ctx)
		if err != nil {
			t.Fatalf("Subscription (b): %v", err)
		}
		if gotB.ProviderRef != "sub_b" {
			t.Errorf("b's subscription = %+v, want provider_ref sub_b", gotB)
		}
	})

	t.Run("writing through a does not change b's row", func(t *testing.T) {
		if err := orgA.SetSubscription(ctx, model.Subscription{
			PlanID: "fleet", Status: "CANCELLED", Provider: "agentaos", ProviderRef: "sub_a2",
		}); err != nil {
			t.Fatalf("SetSubscription (a, again): %v", err)
		}
		gotB, err := orgB.Subscription(ctx)
		if err != nil {
			t.Fatalf("Subscription (b): %v", err)
		}
		if gotB.ProviderRef != "sub_b" || gotB.Status != "TRIALING" {
			t.Errorf("b's subscription = %+v after writing through a, want it untouched", gotB)
		}
	})

	t.Run("an organization that exists but has no row is not found through its own handle", func(t *testing.T) {
		c, err := s.AddOrganization(ctx, "org-c")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		if _, err := s.Org(c.ID).Subscription(ctx); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Subscription (no row) = %v, want store.ErrNotFound", err)
		}
	})
}

func TestSetOrganizationDisabledAndPlan(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	t.Run("SetOrganizationDisabled sets and then clears disabled_at", func(t *testing.T) {
		disabledAt := base.Add(time.Hour)
		if err := s.SetOrganizationDisabled(ctx, org.OrgID(), disabledAt); err != nil {
			t.Fatalf("SetOrganizationDisabled: %v", err)
		}
		got, err := s.OrganizationByID(ctx, org.OrgID())
		if err != nil {
			t.Fatalf("OrganizationByID: %v", err)
		}
		if !got.Disabled() || !got.DisabledAt.Equal(disabledAt) {
			t.Errorf("organization = %+v, want disabled at %v", got, disabledAt)
		}

		if err := s.SetOrganizationDisabled(ctx, org.OrgID(), time.Time{}); err != nil {
			t.Fatalf("SetOrganizationDisabled (clear): %v", err)
		}
		got, err = s.OrganizationByID(ctx, org.OrgID())
		if err != nil {
			t.Fatalf("OrganizationByID: %v", err)
		}
		if got.Disabled() {
			t.Errorf("organization = %+v, want it open once disabled_at is cleared", got)
		}
	})

	t.Run("SetOrganizationDisabled on an unknown organization is not found", func(t *testing.T) {
		if err := s.SetOrganizationDisabled(ctx, "deadbeef", base); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SetOrganizationDisabled(unknown) = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("SetOrganizationPlan moves the organization onto a plan", func(t *testing.T) {
		if err := s.SetOrganizationPlan(ctx, org.OrgID(), "fleet"); err != nil {
			t.Fatalf("SetOrganizationPlan: %v", err)
		}
		got, err := s.OrganizationByID(ctx, org.OrgID())
		if err != nil {
			t.Fatalf("OrganizationByID: %v", err)
		}
		if got.PlanID != "fleet" {
			t.Errorf("plan_id = %q, want %q", got.PlanID, "fleet")
		}
	})

	t.Run("SetOrganizationPlan on an unknown organization is not found", func(t *testing.T) {
		if err := s.SetOrganizationPlan(ctx, "deadbeef", "fleet"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SetOrganizationPlan(unknown) = %v, want store.ErrNotFound", err)
		}
	})
}
