package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func check(name string) model.Check {
	return model.Check{
		Name:            name,
		URL:             "https://" + name + ".example.com/health",
		IntervalSeconds: 60,
		TimeoutSeconds:  5,
		ExpectStatus:    200,
		Enabled:         true,
	}
}

func TestAddCheckValidation(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	valid := check("api")
	created, err := org.AddCheck(ctx, valid)
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if created.ID == 0 {
		t.Error("AddCheck returned no id")
	}
	if created.OrgID != org.OrgID() {
		t.Errorf("AddCheck org = %q, want %q", created.OrgID, org.OrgID())
	}
	valid.ID = created.ID
	valid.OrgID = created.OrgID
	if created != valid {
		t.Errorf("AddCheck returned %+v, want %+v", created, valid)
	}

	// Each case takes the valid check and breaks one thing.
	tests := []struct {
		name  string
		spoil func(c *model.Check)
	}{
		{"no name", func(c *model.Check) { c.Name = "" }},
		{"a name already taken", func(c *model.Check) { c.Name = "api" }},
		{"no url", func(c *model.Check) { c.URL = " " }},
		{"an interval under ten seconds", func(c *model.Check) { c.IntervalSeconds = 9 }},
		{"no interval at all", func(c *model.Check) { c.IntervalSeconds = 0 }},
		{"a timeout under a second", func(c *model.Check) { c.TimeoutSeconds = 0 }},
		{"a timeout equal to the interval", func(c *model.Check) { c.TimeoutSeconds = 60 }},
		{"a timeout longer than the interval", func(c *model.Check) { c.TimeoutSeconds = 61 }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			c := check("other")
			tt.spoil(&c)
			if _, err := org.AddCheck(ctx, c); err == nil {
				t.Errorf("AddCheck(%+v) succeeded, want an error", c)
			}
		})
	}

	if got := count(t, s, `SELECT COUNT(*) FROM checks`); got != 1 {
		t.Errorf("%d checks stored, want only the valid one", got)
	}
}

func TestCheckLookups(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	api, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if _, err := org.AddCheck(ctx, check("blog")); err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	t.Run("the list is sorted by name", func(t *testing.T) {
		got, err := org.ListChecks(ctx)
		if err != nil {
			t.Fatalf("ListChecks: %v", err)
		}
		if len(got) != 2 || got[0].Name != "api" || got[1].Name != "blog" {
			t.Fatalf("ListChecks = %+v, want api then blog", got)
		}
	})

	t.Run("by id and by name find the same check", func(t *testing.T) {
		byID, err := org.CheckByID(ctx, api.ID)
		if err != nil {
			t.Fatalf("CheckByID: %v", err)
		}
		byName, err := org.CheckByName(ctx, "api")
		if err != nil {
			t.Fatalf("CheckByName: %v", err)
		}
		if byID != byName || byID != api {
			t.Errorf("CheckByID = %+v, CheckByName = %+v, want %+v", byID, byName, api)
		}
	})

	tests := []struct {
		name string
		call func() error
	}{
		{"an unknown id", func() error { _, err := org.CheckByID(ctx, 999); return err }},
		{"an unknown name", func() error { _, err := org.CheckByName(ctx, "nope"); return err }},
		{"deleting an unknown id", func() error { return org.DeleteCheck(ctx, 999) }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is not found", func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("err = %v, want store.ErrNotFound", err)
			}
		})
	}
}

func TestCheckResults(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	api, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	blog, err := org.AddCheck(ctx, check("blog"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	t.Run("a check that has never run has no latest result", func(t *testing.T) {
		_, found, err := org.LatestCheckResult(ctx, api.ID)
		if err != nil {
			t.Fatalf("LatestCheckResult: %v", err)
		}
		if found {
			t.Error("found a result for a check that has not run")
		}
	})

	written := []model.CheckResult{
		{CheckID: api.ID, At: base, OK: true, Status: 200, LatencyMS: 12},
		{CheckID: api.ID, At: base.Add(time.Minute), OK: false, Status: 0, LatencyMS: 5000, Error: "timeout"},
		{CheckID: blog.ID, At: base.Add(2 * time.Minute), OK: true, Status: 200, LatencyMS: 20},
	}
	for _, r := range written {
		if err := org.AddCheckResult(ctx, r); err != nil {
			t.Fatalf("AddCheckResult: %v", err)
		}
	}

	t.Run("results come back oldest first", func(t *testing.T) {
		got, err := org.CheckResults(ctx, api.ID, time.Time{})
		if err != nil {
			t.Fatalf("CheckResults: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("CheckResults returned %d results, want 2", len(got))
		}
		if got[0] != written[0] || got[1] != written[1] {
			t.Errorf("CheckResults = %+v, want %+v", got, written[:2])
		}
	})

	t.Run("since narrows the window", func(t *testing.T) {
		got, err := org.CheckResults(ctx, api.ID, base.Add(time.Minute))
		if err != nil {
			t.Fatalf("CheckResults: %v", err)
		}
		if len(got) != 1 || got[0].Error != "timeout" {
			t.Errorf("CheckResults = %+v, want just the failure", got)
		}
	})

	t.Run("a check with no results in the window returns an empty slice", func(t *testing.T) {
		got, err := org.CheckResults(ctx, api.ID, base.Add(time.Hour))
		if err != nil {
			t.Fatalf("CheckResults: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Errorf("CheckResults = %+v, want an empty slice", got)
		}
	})

	t.Run("the latest result is the newest one", func(t *testing.T) {
		got, found, err := org.LatestCheckResult(ctx, api.ID)
		if err != nil {
			t.Fatalf("LatestCheckResult: %v", err)
		}
		if !found || got != written[1] {
			t.Errorf("LatestCheckResult = %+v, %v, want %+v", got, found, written[1])
		}
	})

	t.Run("deleting a check takes its results with it", func(t *testing.T) {
		if err := org.DeleteCheck(ctx, api.ID); err != nil {
			t.Fatalf("DeleteCheck: %v", err)
		}
		if got := count(t, s, `SELECT COUNT(*) FROM check_results WHERE check_id = $1`, api.ID); got != 0 {
			t.Errorf("%d results left, want 0", got)
		}
		if got := count(t, s, `SELECT COUNT(*) FROM check_results WHERE check_id = $1`, blog.ID); got != 1 {
			t.Errorf("the other check lost %d results", 1-got)
		}
	})
}

func TestDailyCheckSummary(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	api, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	// base is a minute past 15:04 UTC. Today's probe lands on the day
	// DailyCheckSummary calls "today"; yesterday's and the day before that
	// exercise the boundary date_trunc draws at UTC midnight.
	today := base
	yesterday := base.AddDate(0, 0, -1)
	twoDaysAgo := base.AddDate(0, 0, -2)
	results := []model.CheckResult{
		{CheckID: api.ID, At: twoDaysAgo, OK: true},
		{CheckID: api.ID, At: yesterday, OK: true},
		{CheckID: api.ID, At: yesterday.Add(time.Minute), OK: false},
		{CheckID: api.ID, At: yesterday.Add(2 * time.Minute), OK: false},
		{CheckID: api.ID, At: today, OK: false},
	}
	for _, r := range results {
		if err := org.AddCheckResult(ctx, r); err != nil {
			t.Fatalf("AddCheckResult: %v", err)
		}
	}

	t.Run("three days back covers every probe, oldest first", func(t *testing.T) {
		got, err := org.DailyCheckSummary(ctx, api.ID, 3)
		if err != nil {
			t.Fatalf("DailyCheckSummary: %v", err)
		}
		want := []store.DailyCount{
			{Day: startOfDayUTC(twoDaysAgo), OK: 1, Total: 1},
			{Day: startOfDayUTC(yesterday), OK: 1, Total: 3},
			{Day: startOfDayUTC(today), OK: 0, Total: 1},
		}
		if len(got) != len(want) {
			t.Fatalf("DailyCheckSummary = %+v, want %+v", got, want)
		}
		for i := range want {
			if !got[i].Day.Equal(want[i].Day) || got[i].OK != want[i].OK || got[i].Total != want[i].Total {
				t.Errorf("day %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("one day back sees only today", func(t *testing.T) {
		got, err := org.DailyCheckSummary(ctx, api.ID, 1)
		if err != nil {
			t.Fatalf("DailyCheckSummary: %v", err)
		}
		if len(got) != 1 || got[0].OK != 0 || got[0].Total != 1 {
			t.Errorf("DailyCheckSummary(1) = %+v, want one day, 0/1", got)
		}
	})

	t.Run("a day with no probes at all is absent, not a zero row", func(t *testing.T) {
		blog, err := org.AddCheck(ctx, check("blog"))
		if err != nil {
			t.Fatalf("AddCheck: %v", err)
		}
		got, err := org.DailyCheckSummary(ctx, blog.ID, 5)
		if err != nil {
			t.Fatalf("DailyCheckSummary: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("DailyCheckSummary for a check with no results = %+v, want none", got)
		}
	})

	t.Run("days below one floors at one", func(t *testing.T) {
		got, err := org.DailyCheckSummary(ctx, api.ID, 0)
		if err != nil {
			t.Fatalf("DailyCheckSummary: %v", err)
		}
		if len(got) != 1 {
			t.Errorf("DailyCheckSummary(0) = %+v, want the same as DailyCheckSummary(1)", got)
		}
	})
}

// startOfDayUTC truncates t to midnight UTC, the way DailyCheckSummary's own
// date_trunc does, so a test can build the Day it expects back without
// reaching into the store package for the unexported helper of the same
// name.
func startOfDayUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func TestUptimePercent(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	api, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	t.Run("no probes at all reads as fully up", func(t *testing.T) {
		got, err := org.UptimePercent(ctx, api.ID, base.AddDate(0, 0, -30))
		if err != nil {
			t.Fatalf("UptimePercent: %v", err)
		}
		if got != 100 {
			t.Errorf("UptimePercent with no probes = %v, want 100", got)
		}
	})

	results := []model.CheckResult{
		{CheckID: api.ID, At: base.AddDate(0, 0, -2), OK: true},
		{CheckID: api.ID, At: base.AddDate(0, 0, -1), OK: true},
		{CheckID: api.ID, At: base.AddDate(0, 0, -1).Add(time.Minute), OK: false},
		{CheckID: api.ID, At: base, OK: true},
	}
	for _, r := range results {
		if err := org.AddCheckResult(ctx, r); err != nil {
			t.Fatalf("AddCheckResult: %v", err)
		}
	}

	t.Run("three ok out of four since the window opened", func(t *testing.T) {
		got, err := org.UptimePercent(ctx, api.ID, base.AddDate(0, 0, -30))
		if err != nil {
			t.Fatalf("UptimePercent: %v", err)
		}
		if got != 75 {
			t.Errorf("UptimePercent = %v, want 75", got)
		}
	})

	t.Run("since narrows out the one failure", func(t *testing.T) {
		got, err := org.UptimePercent(ctx, api.ID, base)
		if err != nil {
			t.Fatalf("UptimePercent: %v", err)
		}
		if got != 100 {
			t.Errorf("UptimePercent = %v, want 100", got)
		}
	})
}

func TestAddCheckResultStampsWithTheClock(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	api, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if err := org.AddCheckResult(ctx, model.CheckResult{CheckID: api.ID, OK: true, Status: 200}); err != nil {
		t.Fatalf("AddCheckResult: %v", err)
	}
	got, found, err := org.LatestCheckResult(ctx, api.ID)
	if err != nil {
		t.Fatalf("LatestCheckResult: %v", err)
	}
	if !found || !got.At.Equal(base) {
		t.Errorf("result at %v, want %v", got.At, base)
	}
}
