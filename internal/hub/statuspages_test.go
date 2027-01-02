package hub

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func addCheck(t *testing.T, f *fixture, name string) model.Check {
	t.Helper()
	c, err := f.AddCheck(context.Background(), f.principal("claude"), model.Check{
		Name: name, URL: "https://" + name + ".example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck(%q): %v", name, err)
	}
	return c
}

func TestStatusPageLifecycleEmitsActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	up := addCheck(t, f, "up")

	created, err := f.AddStatusPage(ctx, f.principal("claude"), model.StatusPage{
		Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{up.ID},
	})
	if err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	updated, err := f.UpdateStatusPage(ctx, f.principal("blagoj"), created.ID, model.StatusPage{
		Slug: "acme", Title: "Acme Status", Enabled: true, Checks: []int64{up.ID},
	})
	if err != nil {
		t.Fatalf("UpdateStatusPage: %v", err)
	}
	if updated.Title != "Acme Status" {
		t.Errorf("Title = %q, want %q", updated.Title, "Acme Status")
	}

	list, err := f.ListStatusPages(ctx, f.principal(""))
	if err != nil {
		t.Fatalf("ListStatusPages: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("ListStatusPages = %+v, want the one page", list)
	}

	if err := f.DeleteStatusPage(ctx, f.principal("blagoj"), created.ID); err != nil {
		t.Fatalf("DeleteStatusPage: %v", err)
	}

	events := f.events.take()
	// AddCheck itself emits one action; the three status page calls each emit
	// one more.
	if len(events) != 4 {
		t.Fatalf("emitted %d events, want 4: %+v", len(events), events)
	}
	for i, want := range []string{"claude", "claude", "blagoj", "blagoj"} {
		if events[i].Kind != model.EventAction || events[i].Actor != want {
			t.Errorf("event %d = %+v, want an action by %s", i, events[i], want)
		}
	}

	_, err = f.UpdateStatusPage(ctx, f.principal("blagoj"), created.ID, model.StatusPage{Slug: "acme", Title: "x"})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("updating a deleted page: err = %v, want store.ErrNotFound", err)
	}
	if err := f.DeleteStatusPage(ctx, f.principal("blagoj"), created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want store.ErrNotFound", err)
	}
}

func TestStatusPageViewUnknownOrDisabled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	if _, err := f.StatusPageView(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown slug: err = %v, want store.ErrNotFound", err)
	}

	if _, err := f.AddStatusPage(ctx, f.principal("claude"), model.StatusPage{Slug: "off", Title: "Off", Enabled: false}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}
	if _, err := f.StatusPageView(ctx, "off"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("disabled page: err = %v, want store.ErrNotFound", err)
	}
}

// TestStatusPageView seeds two checks across today and yesterday -- one
// healthy throughout, one that started healthy and then began failing -- and
// checks every piece of the public view built from them: the overall line,
// each row's current state and latency, the day bar's classification and its
// length, and both uptime windows.
func TestStatusPageView(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	up := addCheck(t, f, "up")
	down := addCheck(t, f, "down")

	yesterday := base.AddDate(0, 0, -1)
	results := []model.CheckResult{
		{CheckID: up.ID, At: yesterday, OK: true, LatencyMS: 10},
		{CheckID: up.ID, At: base, OK: true, LatencyMS: 12},
		{CheckID: down.ID, At: yesterday, OK: true, LatencyMS: 20},
		{CheckID: down.ID, At: yesterday.Add(time.Minute), OK: false},
		{CheckID: down.ID, At: base, OK: false},
	}
	for _, r := range results {
		if err := f.org.AddCheckResult(ctx, r); err != nil {
			t.Fatalf("AddCheckResult: %v", err)
		}
	}

	if _, err := f.AddStatusPage(ctx, f.principal("claude"), model.StatusPage{
		Slug: "acme", Title: "Acme", Description: "our uptime", Enabled: true, Checks: []int64{up.ID, down.ID},
	}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	view, err := f.StatusPageView(ctx, "acme")
	if err != nil {
		t.Fatalf("StatusPageView: %v", err)
	}
	if view.Title != "Acme" || view.Description != "our uptime" {
		t.Errorf("view = %+v, want Acme / our uptime", view)
	}
	if view.Total != 2 || view.Failing != 1 || view.Operational {
		t.Errorf("view = %+v, want 1 of 2 failing and not operational", view)
	}
	if len(view.Checks) != 2 {
		t.Fatalf("Checks = %+v, want 2 rows", view.Checks)
	}

	upRow, downRow := view.Checks[0], view.Checks[1]
	if upRow.Name != "up" || !upRow.Known || !upRow.Up || upRow.LatencyMS != 12 {
		t.Errorf("up row = %+v, want known, up, latency 12", upRow)
	}
	if downRow.Name != "down" || !downRow.Known || downRow.Up {
		t.Errorf("down row = %+v, want known and down", downRow)
	}

	for _, row := range view.Checks {
		if len(row.Days) != statusPageDays {
			t.Fatalf("%s: %d days, want %d", row.Name, len(row.Days), statusPageDays)
		}
		if !row.Days[statusPageDays-1].Date.Equal(startOfDayUTC(base)) {
			t.Errorf("%s: last day = %v, want today", row.Name, row.Days[statusPageDays-1].Date)
		}
		if row.Days[0].Status != "unknown" {
			t.Errorf("%s: day 90 back = %q, want unknown -- there is no data that far out", row.Name, row.Days[0].Status)
		}
	}

	if got := upRow.Days[statusPageDays-1].Status; got != "ok" {
		t.Errorf("up today = %q, want ok", got)
	}
	if got := upRow.Days[statusPageDays-2].Status; got != "ok" {
		t.Errorf("up yesterday = %q, want ok", got)
	}
	if got := downRow.Days[statusPageDays-1].Status; got != "bad" {
		t.Errorf("down today (0/1) = %q, want bad", got)
	}
	if got := downRow.Days[statusPageDays-2].Status; got != "warn" {
		t.Errorf("down yesterday (1/2) = %q, want warn", got)
	}

	if upRow.Uptime30 != 100 || upRow.Uptime90 != 100 {
		t.Errorf("up uptime = %v/%v, want 100/100", upRow.Uptime30, upRow.Uptime90)
	}
	// down: one ok out of three probes, in both the 30- and the 90-day window.
	const wantDownUptime = float64(1) / 3 * 100
	if diff := downRow.Uptime30 - wantDownUptime; diff > 0.01 || diff < -0.01 {
		t.Errorf("down uptime30 = %v, want %v", downRow.Uptime30, wantDownUptime)
	}
	if diff := downRow.Uptime90 - wantDownUptime; diff > 0.01 || diff < -0.01 {
		t.Errorf("down uptime90 = %v, want %v", downRow.Uptime90, wantDownUptime)
	}
}

func TestStatusPageViewCheckThatHasNeverRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	fresh := addCheck(t, f, "fresh")
	if _, err := f.AddStatusPage(ctx, f.principal("claude"), model.StatusPage{
		Slug: "acme", Title: "Acme", Enabled: true, Checks: []int64{fresh.ID},
	}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	view, err := f.StatusPageView(ctx, "acme")
	if err != nil {
		t.Fatalf("StatusPageView: %v", err)
	}
	if view.Total != 1 || view.Failing != 0 || !view.Operational {
		t.Errorf("view = %+v, want operational: a check that has never run is not counted as failing", view)
	}
	if len(view.Checks) != 1 || view.Checks[0].Known {
		t.Errorf("Checks = %+v, want one row that is not Known", view.Checks)
	}
}
