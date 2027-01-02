package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The hosted mode's own service behaviour that neither the store nor the
// billing package can answer for: which plans an organization may buy.

// billingViewer is an owner of one organization, which is who the billing
// page and the checkout are for.
func billingViewer(t *testing.T, st *store.Store, orgID string) Viewer {
	t.Helper()
	org, err := st.OrganizationByID(context.Background(), orgID)
	if err != nil {
		t.Fatalf("OrganizationByID: %v", err)
	}
	return Viewer{
		User:          model.User{ID: "u1", Email: "owner@example.com"},
		Organizations: []model.Organization{org},
		Current:       org,
		Role:          model.RoleOwner,
	}
}

// sellable gives every seeded plan a payment link, since a plan without one
// is not on offer whatever else is true of it.
func sellable(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	plans, err := st.ListPlans(ctx)
	if err != nil {
		t.Fatalf("ListPlans: %v", err)
	}
	for _, plan := range plans {
		plan.ProviderPlanRef = "link_" + plan.ID
		if _, err := st.SetPlan(ctx, plan); err != nil {
			t.Fatalf("SetPlan(%s): %v", plan.ID, err)
		}
	}
}

// TestOnlyAHigherPlanIsOnOffer is the rule a checkout buys under: a checkout
// creates a second subscription, so selling one for the same plan or a smaller
// one would leave the organization paying twice. Moving down is a plan change
// on the subscription that exists, and the provider owns that.
func TestOnlyAHigherPlanIsOnOffer(t *testing.T) {
	tests := []struct {
		name string
		// on is the plan the organization sits on.
		on string
		// offered is every plan the billing page draws a button for.
		offered []string
	}{
		{name: "free is offered both", on: "free", offered: []string{"starter", "fleet"}},
		{name: "starter is offered fleet", on: "starter", offered: []string{"fleet"}},
		{name: "fleet is offered nothing", on: "fleet"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, orgID, _ := storetest.OrgFixture(t)
			sellable(t, st)
			ctx := context.Background()
			if err := st.SetOrganizationPlan(ctx, orgID, tc.on); err != nil {
				t.Fatalf("SetOrganizationPlan: %v", err)
			}
			svc := New(st, Config{Hosted: true}, nil)
			viewer := billingViewer(t, st, orgID)

			view, err := svc.Billing(ctx, viewer)
			if err != nil {
				t.Fatalf("Billing: %v", err)
			}
			var offered []string
			for _, p := range view.Plans {
				if p.Upgrade {
					offered = append(offered, p.ID)
				}
			}
			if len(offered) != len(tc.offered) {
				t.Fatalf("offered %v, want %v", offered, tc.offered)
			}
			for i, want := range tc.offered {
				if offered[i] != want {
					t.Errorf("offered[%d] = %q, want %q", i, offered[i], want)
				}
			}

			// And the service refuses what the page does not draw, whether or
			// not a provider is configured: a form posted by hand is the same
			// request as a button.
			for _, plan := range []string{"free", "starter", "fleet"} {
				wantRefusal := true
				for _, up := range tc.offered {
					if up == plan {
						wantRefusal = false
					}
				}
				_, err := svc.StartCheckout(ctx, viewer, plan, "https://x/ok", "https://x/no")
				switch {
				case wantRefusal && !errors.Is(err, ErrNotAnUpgrade):
					t.Errorf("StartCheckout(%s) from %s = %v, want ErrNotAnUpgrade", plan, tc.on, err)
				case !wantRefusal && errors.Is(err, ErrNotAnUpgrade):
					t.Errorf("StartCheckout(%s) from %s was refused as not an upgrade", plan, tc.on)
				}
			}
		})
	}
}

// TestSubscriptionLapseAndReactivationOnADifferentPlanClearTheAlert is
// emitBilling's own fix: the notifier pairs an opening event and its
// resolution by the exact (kind, host, subject) key, and a lapse on one plan
// followed by a reactivation on another must still land on the SAME key, or
// the critical alert the lapse opened is left open forever.
func TestSubscriptionLapseAndReactivationOnADifferentPlanClearTheAlert(t *testing.T) {
	st, orgID, _ := storetest.OrgFixture(t)
	notifier, err := alert.New(st, alert.Config{})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	svc := New(st, Config{Hosted: true}, notifier)
	ctx := context.Background()

	svc.emitBilling(ctx, billing.Outcome{
		OrgID: orgID, PlanID: "starter", Transition: billing.TransitionLapsed,
		Message: "subscription lapsed on plan starter (EXPIRED); the organization is disabled",
	})
	open, err := st.Org(orgID).OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("OpenAlerts after lapse = %d, want 1", len(open))
	}

	svc.emitBilling(ctx, billing.Outcome{
		OrgID: orgID, PlanID: "fleet", Transition: billing.TransitionActivated,
		Message: "subscription active on plan fleet (ACTIVE)",
	})
	open, err = st.Org(orgID).OpenAlerts(ctx)
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	if len(open) != 0 {
		t.Errorf("OpenAlerts after reactivating on a different plan = %+v, want none open", open)
	}
}

// TestPlansRankBySortOrderThenPrice is what "higher" means: the operator's own
// ordering of the price list decides, and price only breaks a tie between two
// tiers given the same place.
func TestPlansRankBySortOrderThenPrice(t *testing.T) {
	tests := []struct {
		name               string
		candidate, current model.Plan
		want               bool
	}{
		{
			name:      "a later sort order is higher",
			candidate: model.Plan{SortOrder: 2, PriceMinor: 100},
			current:   model.Plan{SortOrder: 1, PriceMinor: 900},
			want:      true,
		},
		{
			name:      "an earlier one is not",
			candidate: model.Plan{SortOrder: 0, PriceMinor: 9900},
			current:   model.Plan{SortOrder: 1, PriceMinor: 900},
		},
		{
			name:      "price breaks a tie",
			candidate: model.Plan{SortOrder: 1, PriceMinor: 2900},
			current:   model.Plan{SortOrder: 1, PriceMinor: 900},
			want:      true,
		},
		{
			name:      "the same plan is not above itself",
			candidate: model.Plan{SortOrder: 1, PriceMinor: 900},
			current:   model.Plan{SortOrder: 1, PriceMinor: 900},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := above(tc.candidate, tc.current); got != tc.want {
				t.Errorf("above() = %v, want %v", got, tc.want)
			}
		})
	}
}
