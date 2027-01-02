package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// statusPageDays is how many trailing days a public status page's bar
// covers. uptimeShortWindow and uptimeLongWindow are the two horizons its
// uptime percentages are computed over.
const (
	statusPageDays    = 90
	uptimeShortWindow = 30 * 24 * time.Hour
	uptimeLongWindow  = 90 * 24 * time.Hour
)

// ListStatusPages returns the organization's status pages, enabled and
// disabled alike -- the view an API token or the CLI manages them through.
func (s *Service) ListStatusPages(ctx context.Context, p model.Principal) ([]model.StatusPage, error) {
	return s.org(p).ListStatusPages(ctx)
}

// StatusPage returns the status page with this id in the principal's
// organization -- the dashboard editor's one read, scoped the same way
// DeleteStatusPage's own lookup already is. A page held by another
// organization is [store.ErrNotFound], the same as an id that names nothing
// at all.
func (s *Service) StatusPage(ctx context.Context, p model.Principal, id int64) (model.StatusPage, error) {
	return s.org(p).StatusPageByID(ctx, id)
}

// AddStatusPage creates a status page and records who created it. Creating a
// page changes what the hub serves publicly, so it is an action and it names
// its actor.
func (s *Service) AddStatusPage(ctx context.Context, p model.Principal, page model.StatusPage) (model.StatusPage, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.StatusPage{}, err
	}
	created, err := s.org(p).AddStatusPage(ctx, page)
	if err != nil {
		return model.StatusPage{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  created.Slug,
		Message:  fmt.Sprintf("status page %s (%s) added by %s", created.Slug, created.Title, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return created, nil
}

// UpdateStatusPage replaces a status page's fields and check list and
// records who changed it.
func (s *Service) UpdateStatusPage(ctx context.Context, p model.Principal, id int64, page model.StatusPage) (model.StatusPage, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.StatusPage{}, err
	}
	updated, err := s.org(p).UpdateStatusPage(ctx, id, page)
	if err != nil {
		return model.StatusPage{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  updated.Slug,
		Message:  fmt.Sprintf("status page %s updated by %s", updated.Slug, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return updated, nil
}

// DeleteStatusPage removes a status page and records who removed it. The
// page is read first so the event can name it: after the delete there is
// nothing left to ask.
func (s *Service) DeleteStatusPage(ctx context.Context, p model.Principal, id int64) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	page, err := org.StatusPageByID(ctx, id)
	if err != nil {
		return fmt.Errorf("status page %d: %w", id, err)
	}
	if err := org.DeleteStatusPage(ctx, id); err != nil {
		return err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  page.Slug,
		Message:  fmt.Sprintf("status page %s removed by %s", page.Slug, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return nil
}

// StatusPageDay is one day's health on a status page's bar: green when every
// probe that day succeeded, amber when at least half did, red when most
// failed, and grey when the check has no data for that day at all.
type StatusPageDay struct {
	Date   time.Time `json:"date"`
	Status string    `json:"status"` // "ok", "warn", "bad" or "unknown"
}

// StatusPageCheckRow is one check's row on a public status page.
type StatusPageCheckRow struct {
	Name string `json:"name"`
	// Up and Known together carry the check's current state: Known is false
	// for a check that has never run, in which case Up carries no meaning --
	// the same "not an error, simply nothing yet" shape LatestCheckResult
	// returns.
	Up        bool            `json:"up"`
	Known     bool            `json:"known"`
	Days      []StatusPageDay `json:"days"` // oldest first, statusPageDays entries
	Uptime30  float64         `json:"uptime_30d"`
	Uptime90  float64         `json:"uptime_90d"`
	LatencyMS int64           `json:"latency_ms"`
}

// StatusPageView is the public content of a status page: its own title and
// description, whether every check is currently up, and one row per check in
// the order the page lists them.
type StatusPageView struct {
	Title       string               `json:"title"`
	Description string               `json:"description"`
	Operational bool                 `json:"operational"`
	Failing     int                  `json:"failing"`
	Total       int                  `json:"total"`
	Checks      []StatusPageCheckRow `json:"checks"`
}

// StatusPageView assembles the public view of the status page named slug: its
// overall line and, for every check it lists, the check's current state, its
// statusPageDays-day bar and its 30- and 90-day uptime.
//
// slug carries no organization, so this is the one place a request crosses
// organizations with no principal at all: the page is found through
// Store.Across's StatusPageBySlugAcrossOrganizations, and every read after
// that -- the checks, their results, their summaries and their uptime --
// goes back through Store.Org(page.OrgID), the same scoped handle every
// other read in this package uses. The bypass is this one lookup, visible
// by its own name; nothing downstream of it is unscoped.
//
// An unknown slug and a disabled page both answer the same
// [store.ErrNotFound]-wrapping error -- what a page means to a visitor who
// should not be able to tell "never existed" from "turned off" apart.
func (s *Service) StatusPageView(ctx context.Context, slug string) (StatusPageView, error) {
	page, err := s.st.Across().StatusPageBySlugAcrossOrganizations(ctx, slug)
	if err != nil {
		return StatusPageView{}, err
	}
	if !page.Enabled {
		return StatusPageView{}, fmt.Errorf("status page %q: %w", slug, store.ErrNotFound)
	}
	org := s.st.Org(page.OrgID)

	now := s.now()
	view := StatusPageView{
		Title:       page.Title,
		Description: page.Description,
		Checks:      make([]StatusPageCheckRow, 0, len(page.Checks)),
	}
	for _, id := range page.Checks {
		c, err := org.CheckByID(ctx, id)
		if err != nil {
			return StatusPageView{}, err
		}
		row := StatusPageCheckRow{Name: c.Name}

		latest, ok, err := org.LatestCheckResult(ctx, id)
		if err != nil {
			return StatusPageView{}, err
		}
		if ok {
			row.Known = true
			row.Up = latest.OK
			row.LatencyMS = latest.LatencyMS
			if !latest.OK {
				view.Failing++
			}
		}
		view.Total++

		counts, err := org.DailyCheckSummary(ctx, id, statusPageDays)
		if err != nil {
			return StatusPageView{}, err
		}
		row.Days = statusPageDayBar(now, counts)

		if row.Uptime30, err = org.UptimePercent(ctx, id, now.Add(-uptimeShortWindow)); err != nil {
			return StatusPageView{}, err
		}
		if row.Uptime90, err = org.UptimePercent(ctx, id, now.Add(-uptimeLongWindow)); err != nil {
			return StatusPageView{}, err
		}
		view.Checks = append(view.Checks, row)
	}
	view.Operational = view.Failing == 0
	return view, nil
}

// statusPageDayBar turns a check's sparse per-day counts into a dense bar of
// statusPageDays entries ending on now's day, oldest first, so a day with no
// probes at all shows grey instead of being silently skipped -- the same gap
// [store.Store.DailyCheckSummary] itself leaves for the caller to interpret.
func statusPageDayBar(now time.Time, counts []store.DailyCount) []StatusPageDay {
	byDay := make(map[time.Time]store.DailyCount, len(counts))
	for _, c := range counts {
		byDay[c.Day] = c
	}
	start := startOfDayUTC(now).AddDate(0, 0, -(statusPageDays - 1))
	bar := make([]StatusPageDay, statusPageDays)
	for i := range bar {
		day := start.AddDate(0, 0, i)
		bar[i] = StatusPageDay{Date: day, Status: dayStatus(byDay[day])}
	}
	return bar
}

// dayStatus classifies one day's aggregate. A day absent from the map scans
// as the zero [store.DailyCount], whose Total of 0 is exactly "unknown" --
// the check simply was not probed that day.
func dayStatus(c store.DailyCount) string {
	switch {
	case c.Total == 0:
		return "unknown"
	case c.OK == c.Total:
		return "ok"
	case c.OK*2 >= c.Total:
		return "warn"
	default:
		return "bad"
	}
}

// startOfDayUTC truncates t to midnight UTC, the same boundary
// DailyCheckSummary's own date_trunc draws, so the bar this package builds
// lines up with the rows the store handed it.
func startOfDayUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
