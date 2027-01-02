package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAddRouteValidation(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	ch, err := org.AddChannel(ctx, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}

	valid := model.Route{ChannelID: ch.ID, MinSeverity: model.Warning}
	created, err := org.AddRoute(ctx, valid)
	if err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	if created.ID == 0 {
		t.Error("AddRoute returned no id")
	}

	t.Run("an unknown channel is refused", func(t *testing.T) {
		if _, err := org.AddRoute(ctx, model.Route{ChannelID: 999, MinSeverity: model.Warning}); err == nil {
			t.Error("AddRoute succeeded, want an error")
		}
	})

	t.Run("an unknown min_severity is refused", func(t *testing.T) {
		if _, err := org.AddRoute(ctx, model.Route{ChannelID: ch.ID, MinSeverity: "urgent"}); err == nil {
			t.Error("AddRoute succeeded, want an error")
		}
	})

	if got := count(t, s, `SELECT COUNT(*) FROM routes`); got != 1 {
		t.Errorf("%d routes stored, want only the valid one", got)
	}
}

func TestRouteLookups(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	ch, err := org.AddChannel(ctx, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	first, err := org.AddRoute(ctx, model.Route{ChannelID: ch.ID, Kind: "unit_failed", MinSeverity: model.Critical})
	if err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	second, err := org.AddRoute(ctx, model.Route{ChannelID: ch.ID, HostID: "h1", MinSeverity: model.Info})
	if err != nil {
		t.Fatalf("AddRoute: %v", err)
	}

	t.Run("the list is sorted by id, oldest first", func(t *testing.T) {
		got, err := org.ListRoutes(ctx)
		if err != nil {
			t.Fatalf("ListRoutes: %v", err)
		}
		if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
			t.Fatalf("ListRoutes = %+v, want %d then %d", got, first.ID, second.ID)
		}
		if got[0].Kind != "unit_failed" || got[1].HostID != "h1" {
			t.Errorf("ListRoutes = %+v, fields did not round-trip", got)
		}
	})

	t.Run("by id finds the route", func(t *testing.T) {
		got, err := org.RouteByID(ctx, first.ID)
		if err != nil {
			t.Fatalf("RouteByID: %v", err)
		}
		if got != first {
			t.Errorf("RouteByID = %+v, want %+v", got, first)
		}
	})

	t.Run("deleting a route leaves the channel and its other route alone", func(t *testing.T) {
		if err := org.DeleteRoute(ctx, first.ID); err != nil {
			t.Fatalf("DeleteRoute: %v", err)
		}
		if _, err := org.ChannelByID(ctx, ch.ID); err != nil {
			t.Errorf("channel was removed along with its route: %v", err)
		}
		if _, err := org.RouteByID(ctx, second.ID); err != nil {
			t.Errorf("the other route was removed too: %v", err)
		}
	})

	tests := []struct {
		name string
		call func() error
	}{
		{"an unknown id", func() error { _, err := org.RouteByID(ctx, 999); return err }},
		{"deleting an unknown id", func() error { return org.DeleteRoute(ctx, 999) }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is not found", func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("err = %v, want store.ErrNotFound", err)
			}
		})
	}
}

// TestRoutesAreScopedByOrganization checks the tenancy boundary at the store
// layer for routes: a route added in one organization is invisible to
// another, by id and in the list.
func TestRoutesAreScopedByOrganization(t *testing.T) {
	s, orgA := newStore(t)
	ctx := context.Background()
	orgBOrg, err := s.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := s.Org(orgBOrg.ID)

	chA, err := orgA.AddChannel(ctx, webhookChannel("a-ops"))
	if err != nil {
		t.Fatalf("AddChannel(org A): %v", err)
	}
	routeA, err := orgA.AddRoute(ctx, model.Route{ChannelID: chA.ID, MinSeverity: model.Warning})
	if err != nil {
		t.Fatalf("AddRoute(org A): %v", err)
	}

	if _, err := orgB.RouteByID(ctx, routeA.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RouteByID from org B: err = %v, want store.ErrNotFound", err)
	}
	routesB, err := orgB.ListRoutes(ctx)
	if err != nil {
		t.Fatalf("ListRoutes(org B): %v", err)
	}
	if len(routesB) != 0 {
		t.Errorf("org B's routes = %+v, want none", routesB)
	}
	if err := orgB.DeleteRoute(ctx, routeA.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteRoute from org B: err = %v, want store.ErrNotFound", err)
	}
	// A channel org B holds is invisible to org A's AddRoute the same way:
	// the channel lookup AddRoute does first is itself org-scoped.
	chB, err := orgB.AddChannel(ctx, webhookChannel("b-ops"))
	if err != nil {
		t.Fatalf("AddChannel(org B): %v", err)
	}
	if _, err := orgA.AddRoute(ctx, model.Route{ChannelID: chB.ID, MinSeverity: model.Warning}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("AddRoute(org A) on org B's channel: err = %v, want store.ErrNotFound", err)
	}
}
