package agentaos

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAListRefusesRatherThanUnderReportingAPriceItCannotScale(t *testing.T) {
	// Dropping the row, or the price, would leave a merchant reading a subscription list that is quietly
	// missing money. The whole call fails instead, naming the currency.
	tests := []struct {
		name string
		body string
	}{
		{
			name: "on the subscription itself",
			body: `{"items":[{"id":"sub_jpy","status":"active","currency":"JPY",` +
				`"unit_amount_minor":1999}],"total":1,"has_more":false}`,
		},
		{
			name: "on its pending plan change",
			body: `{"items":[{"id":"sub_jpy","status":"active","currency":"JPY",` +
				`"pending_plan_change":{"link_id":"pl_x","unit_amount_minor":999}}],` +
				`"total":1,"has_more":false}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGateway(t)
			g.stubOK(subsURI+"?limit=100&offset=0", test.body)

			_, err := g.client(t).ListSubscriptions(context.Background(), 100, 0)

			failure := providerError(t, err)
			if failure.Code != "unsupported_currency" {
				t.Errorf("code = %q, want unsupported_currency", failure.Code)
			}
			if !strings.Contains(failure.Error(), "JPY") {
				t.Errorf("message %q does not name the currency", failure.Error())
			}
		})
	}
}

func TestASubscriptionWithNoLinkNamesNoPlan(t *testing.T) {
	g := newGateway(t)
	g.stubOK(subsURI+"?limit=100&offset=0",
		`{"items":[{"id":"sub_1","status":"active"}],"total":1,"has_more":false}`)

	page, err := g.client(t).ListSubscriptions(context.Background(), 100, 0)
	if err != nil {
		t.Fatalf("ListSubscriptions: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("want one subscription, got %d", len(page.Items))
	}

	subscription := page.Items[0]
	if plan := subscription.Plan(); plan != nil {
		t.Errorf("Plan() = %+v, want none", plan)
	}
	if subscription.PendingPlanChange != nil {
		t.Errorf("pendingPlanChange = %+v, want none", subscription.PendingPlanChange)
	}
	if snapshot := subscription.ToSnapshot(observedAt); snapshot.Plan != nil {
		t.Errorf("the snapshot named a plan the gateway did not: %+v", snapshot.Plan)
	}
}

func TestAPendingPlanChangeWithNoLinkNamesNoPlan(t *testing.T) {
	change := PendingPlanChange{PlanName: "Starter"}

	if plan := change.AsPlan(); plan != nil {
		t.Errorf("AsPlan() = %+v, want none", plan)
	}
}

func TestListCustomersRefusesAPageSizeOutsideTheDocumentedRange(t *testing.T) {
	g := newGateway(t)

	_, err := g.client(t).ListCustomers(context.Background(), 0, 0)

	if !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("error = %v, want an ErrInvalidRequest", err)
	}
	if got := len(g.requests()); got != 0 {
		t.Errorf("%d requests were sent, want none", got)
	}
}
