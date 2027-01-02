package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAddStatusPageValidation(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	c1, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	c2, err := org.AddCheck(ctx, check("blog"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	valid := model.StatusPage{Slug: "public-status", Title: "Public Status", Enabled: true, Checks: []int64{c1.ID, c2.ID}}
	created, err := org.AddStatusPage(ctx, valid)
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}
	if created.ID == 0 {
		t.Error("AddStatusPage returned no id")
	}
	if created.OrgID != org.OrgID() {
		t.Errorf("AddStatusPage org = %q, want %q", created.OrgID, org.OrgID())
	}
	if len(created.Checks) != 2 || created.Checks[0] != c1.ID || created.Checks[1] != c2.ID {
		t.Errorf("AddStatusPage returned checks %v, want [%d %d] in order", created.Checks, c1.ID, c2.ID)
	}
	if created.CreatedAt.IsZero() {
		t.Error("AddStatusPage returned a zero CreatedAt")
	}

	tests := []struct {
		name  string
		spoil func(p *model.StatusPage)
	}{
		{"no slug", func(p *model.StatusPage) { p.Slug = "" }},
		{"a slug already taken", func(p *model.StatusPage) { p.Slug = "public-status" }},
		{"an uppercase slug", func(p *model.StatusPage) { p.Slug = "Other" }},
		{"a slug with an underscore", func(p *model.StatusPage) { p.Slug = "other_page" }},
		{"a leading hyphen", func(p *model.StatusPage) { p.Slug = "-other" }},
		{"a trailing hyphen", func(p *model.StatusPage) { p.Slug = "other-" }},
		{"a doubled hyphen", func(p *model.StatusPage) { p.Slug = "ot--her" }},
		{"no title", func(p *model.StatusPage) { p.Title = "" }},
		{"a check that does not exist", func(p *model.StatusPage) { p.Checks = []int64{999} }},
		{"the same check listed twice", func(p *model.StatusPage) { p.Checks = []int64{c1.ID, c1.ID} }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			p := model.StatusPage{Slug: "other", Title: "Other", Enabled: true}
			tt.spoil(&p)
			if _, err := org.AddStatusPage(ctx, p); err == nil {
				t.Errorf("AddStatusPage(%+v) succeeded, want an error", p)
			}
		})
	}

	if got := count(t, s, `SELECT COUNT(*) FROM status_pages`); got != 1 {
		t.Errorf("%d status pages stored, want only the valid one", got)
	}
}

func TestAddStatusPageWithNoChecks(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	created, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "empty", Title: "Empty", Enabled: true})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}
	if len(created.Checks) != 0 {
		t.Errorf("Checks = %v, want none", created.Checks)
	}
}

// TestAddStatusPageRefusesAnotherOrganizationsCheck covers the rule step 3
// exists for: a page may only list checks in its own organization, so a
// check id belonging to another organization is refused the same way an
// unknown one is.
func TestAddStatusPageRefusesAnotherOrganizationsCheck(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	other, err := st.AddOrganization(context.Background(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	foreign, err := st.Org(other.ID).AddCheck(context.Background(), check("foreign"))
	if err != nil {
		t.Fatalf("AddCheck (other organization): %v", err)
	}

	_, err = org.AddStatusPage(context.Background(), model.StatusPage{
		Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{foreign.ID},
	})
	if err == nil {
		t.Fatal("AddStatusPage with another organization's check succeeded, want an error")
	}
}

func TestStatusPageLookups(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	c, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	acme, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{c.ID}})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}
	if _, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "beta", Title: "Beta", Enabled: false}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	t.Run("the list is sorted by slug, enabled and disabled alike", func(t *testing.T) {
		got, err := org.ListStatusPages(ctx)
		if err != nil {
			t.Fatalf("ListStatusPages: %v", err)
		}
		if len(got) != 2 || got[0].Slug != "acme" || got[1].Slug != "beta" {
			t.Fatalf("ListStatusPages = %+v, want acme then beta", got)
		}
	})

	t.Run("by id finds the page", func(t *testing.T) {
		byID, err := org.StatusPageByID(ctx, acme.ID)
		if err != nil {
			t.Fatalf("StatusPageByID: %v", err)
		}
		if byID.Slug != "acme" || byID.ID != acme.ID {
			t.Errorf("StatusPageByID = %+v, want acme (%d)", byID, acme.ID)
		}
	})

	t.Run("StatusPageByID returns a disabled page too", func(t *testing.T) {
		// Deciding what a disabled page means to a visitor is the public
		// path's job; the lookup itself does not filter.
		beta, err := org.ListStatusPages(ctx)
		if err != nil {
			t.Fatalf("ListStatusPages: %v", err)
		}
		got, err := org.StatusPageByID(ctx, beta[1].ID)
		if err != nil {
			t.Fatalf("StatusPageByID: %v", err)
		}
		if got.Enabled {
			t.Error("beta should still read back disabled")
		}
	})

	tests := []struct {
		name string
		call func() error
	}{
		{"an unknown id", func() error { _, err := org.StatusPageByID(ctx, 999); return err }},
		{"deleting an unknown id", func() error { return org.DeleteStatusPage(ctx, 999) }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is not found", func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("err = %v, want store.ErrNotFound", err)
			}
		})
	}
}

// TestStatusPageBySlugAcrossOrganizations covers the one legitimate
// cross-organization read: the public path resolves a slug to whichever
// organization holds it, with no principal and no scoping of its own.
func TestStatusPageBySlugAcrossOrganizations(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	ctx := context.Background()
	c, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	created, err := org.AddStatusPage(ctx, model.StatusPage{
		Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{c.ID},
	})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	got, err := st.Across().StatusPageBySlugAcrossOrganizations(ctx, "acme")
	if err != nil {
		t.Fatalf("StatusPageBySlugAcrossOrganizations: %v", err)
	}
	if got.ID != created.ID || got.OrgID != org.OrgID() || len(got.Checks) != 1 || got.Checks[0] != c.ID {
		t.Errorf("StatusPageBySlugAcrossOrganizations = %+v, want %+v", got, created)
	}

	if _, err := st.Across().StatusPageBySlugAcrossOrganizations(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown slug: err = %v, want store.ErrNotFound", err)
	}
}

// TestCrossOrganizationStatusPages is the tenant boundary from the store's
// side: org A cannot see, update or delete org B's page through its own
// handle, and the cross-organization lookups a management CLI and the
// public path use still find it.
func TestCrossOrganizationStatusPages(t *testing.T) {
	st, aID, a := storetest.OrgFixture(t)
	ctx := context.Background()
	b, err := st.AddOrganization(ctx, "b")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	bOrg := st.Org(b.ID)
	page, err := bOrg.AddStatusPage(ctx, model.StatusPage{Slug: "b-status", Title: "B Status", Enabled: true})
	if err != nil {
		t.Fatalf("AddStatusPage (org b): %v", err)
	}

	if _, err := a.StatusPageByID(ctx, page.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("org %s reading org b's page: err = %v, want store.ErrNotFound", aID, err)
	}
	if _, err := a.UpdateStatusPage(ctx, page.ID, model.StatusPage{Slug: "b-status", Title: "Renamed"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("org %s updating org b's page: err = %v, want store.ErrNotFound", aID, err)
	}
	if err := a.DeleteStatusPage(ctx, page.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("org %s deleting org b's page: err = %v, want store.ErrNotFound", aID, err)
	}

	// The page is untouched, and both cross-organization lookups still find
	// it -- the boundary holds through the org-scoped handle without taking
	// anything away from the deliberate exceptions above it.
	still, err := bOrg.StatusPageByID(ctx, page.ID)
	if err != nil || still.Title != "B Status" {
		t.Errorf("org b's own handle: got %+v, %v, want the page unchanged", still, err)
	}
	if _, err := st.Across().StatusPageBySlugAcrossOrganizations(ctx, "b-status"); err != nil {
		t.Errorf("StatusPageBySlugAcrossOrganizations: %v", err)
	}
	if _, err := st.Across().StatusPageAcrossOrganizations(ctx, page.ID); err != nil {
		t.Errorf("StatusPageAcrossOrganizations: %v", err)
	}
}

func TestUpdateStatusPage(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	c1, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	c2, err := org.AddCheck(ctx, check("blog"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	page, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{c1.ID}})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}
	other, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "other", Title: "Other", Enabled: true})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	t.Run("replaces every field and the check list wholesale", func(t *testing.T) {
		updated, err := org.UpdateStatusPage(ctx, page.ID, model.StatusPage{
			Slug: "acme-status", Title: "Acme Status", Description: "our uptime", Enabled: false,
			Checks: []int64{c2.ID, c1.ID},
		})
		if err != nil {
			t.Fatalf("UpdateStatusPage: %v", err)
		}
		if updated.Slug != "acme-status" || updated.Title != "Acme Status" ||
			updated.Description != "our uptime" || updated.Enabled {
			t.Errorf("UpdateStatusPage = %+v, want the new fields", updated)
		}
		if len(updated.Checks) != 2 || updated.Checks[0] != c2.ID || updated.Checks[1] != c1.ID {
			t.Errorf("Checks = %v, want [%d %d] in the new order", updated.Checks, c2.ID, c1.ID)
		}
	})

	t.Run("a slug already used by another page is refused", func(t *testing.T) {
		if _, err := org.UpdateStatusPage(ctx, page.ID, model.StatusPage{Slug: "other", Title: "Acme Status"}); err == nil {
			t.Error("UpdateStatusPage succeeded, want an error")
		}
	})

	t.Run("a page may keep its own slug", func(t *testing.T) {
		if _, err := org.UpdateStatusPage(ctx, other.ID, model.StatusPage{Slug: "other", Title: "Other"}); err != nil {
			t.Errorf("UpdateStatusPage: %v", err)
		}
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		_, err := org.UpdateStatusPage(ctx, 999, model.StatusPage{Slug: "x", Title: "X"})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("an unknown id is not found even when the slug it was sent is taken", func(t *testing.T) {
		// The slug-uniqueness check excludes id from its own count; for an id
		// that names no row that excludes nothing, and used to report
		// "already exists" instead of the 404 an unknown id deserves.
		_, err := org.UpdateStatusPage(ctx, 999, model.StatusPage{Slug: "other", Title: "X"})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("a check belonging to another organization is refused", func(t *testing.T) {
		otherOrg, err := s.AddOrganization(ctx, "foreign")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		foreign, err := s.Org(otherOrg.ID).AddCheck(ctx, check("foreign"))
		if err != nil {
			t.Fatalf("AddCheck (other organization): %v", err)
		}
		if _, err := org.UpdateStatusPage(ctx, page.ID, model.StatusPage{
			Slug: "acme-status", Title: "Acme Status", Checks: []int64{foreign.ID},
		}); err == nil {
			t.Error("UpdateStatusPage with another organization's check succeeded, want an error")
		}
	})
}

func TestDeleteStatusPageCascadesItsChecks(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	c, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	page, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{c.ID}})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	if err := org.DeleteStatusPage(ctx, page.ID); err != nil {
		t.Fatalf("DeleteStatusPage: %v", err)
	}
	if got := count(t, s, `SELECT COUNT(*) FROM status_page_checks WHERE page_id = $1`, page.ID); got != 0 {
		t.Errorf("%d status_page_checks rows left, want 0", got)
	}
	// The check itself outlives the page that listed it.
	if got := count(t, s, `SELECT COUNT(*) FROM checks WHERE id = $1`, c.ID); got != 1 {
		t.Errorf("deleting the page removed the check it listed")
	}
}

func TestDeleteCheckRemovesItFromEveryStatusPage(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	c, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	page, err := org.AddStatusPage(ctx, model.StatusPage{Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{c.ID}})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	if err := org.DeleteCheck(ctx, c.ID); err != nil {
		t.Fatalf("DeleteCheck: %v", err)
	}
	got, err := org.StatusPageByID(ctx, page.ID)
	if err != nil {
		t.Fatalf("StatusPageByID: %v", err)
	}
	if len(got.Checks) != 0 {
		t.Errorf("Checks = %v, want none once the check they named is gone", got.Checks)
	}
}
