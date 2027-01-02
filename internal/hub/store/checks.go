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

// Check bounds. A probe every ten seconds is already more often than any
// service needs to be asked, and a timeout that outlives its interval would
// stack probes on top of each other until something gave way.
const (
	minCheckInterval = 10
	minCheckTimeout  = 1
)

const checkColumns = `id, org_id, name, url, interval_seconds, timeout_seconds, expect_status, enabled, application_id`

const checkResultColumns = `check_id, at, ok, status, latency_ms, error`

// AddCheck creates an HTTP probe and returns it with the id the database
// assigned. The bounds are enforced here rather than in the API handler so that
// a check created from the command line obeys the same ones.
func (o *OrgStore) AddCheck(ctx context.Context, c model.Check) (model.Check, error) {
	c.Name = strings.TrimSpace(c.Name)
	c.URL = strings.TrimSpace(c.URL)
	switch {
	case c.Name == "":
		return model.Check{}, model.Refused(errors.New("store: check name is required"))
	case c.URL == "":
		return model.Check{}, model.Refused(errors.New("store: check url is required"))
	case c.IntervalSeconds < minCheckInterval:
		return model.Check{}, model.Refused(fmt.Errorf("store: check interval must be at least %d seconds", minCheckInterval))
	case c.TimeoutSeconds < minCheckTimeout:
		return model.Check{}, model.Refused(fmt.Errorf("store: check timeout must be at least %d second", minCheckTimeout))
	case c.TimeoutSeconds >= c.IntervalSeconds:
		return model.Check{}, model.Refused(errors.New("store: check timeout must be shorter than its interval"))
	}
	c.OrgID = o.orgID
	err := o.within(ctx, func(tx pgx.Tx) error {
		// The unique constraint on (org_id, name) is the guarantee. This read
		// exists only so that the common mistake reads as a sentence instead
		// of as a constraint.
		var taken int
		const count = `SELECT COUNT(*) FROM checks WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, c.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("check %q already exists", c.Name))
		}
		const q = `INSERT INTO checks
			(org_id, name, url, interval_seconds, timeout_seconds, expect_status, enabled, application_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`
		return tx.QueryRow(ctx, q, o.orgID, c.Name, c.URL, c.IntervalSeconds,
			c.TimeoutSeconds, c.ExpectStatus, c.Enabled, nullString(c.ApplicationID)).Scan(&c.ID)
	})
	if err != nil {
		return model.Check{}, fmt.Errorf("store: add check %q: %w", c.Name, err)
	}
	return c, nil
}

// ListChecks returns the organization's checks, sorted by name.
func (o *OrgStore) ListChecks(ctx context.Context) ([]model.Check, error) {
	checks := make([]model.Check, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+checkColumns+` FROM checks WHERE org_id = $1 ORDER BY name`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCheck(rows)
			if err != nil {
				return err
			}
			checks = append(checks, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list checks: %w", err)
	}
	return checks, nil
}

// CheckByID returns the check with this id.
func (o *OrgStore) CheckByID(ctx context.Context, id int64) (model.Check, error) {
	var c model.Check
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + checkColumns + ` FROM checks WHERE org_id = $1 AND id = $2`
		var err error
		c, err = scanCheck(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Check{}, fmt.Errorf("store: check %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Check{}, fmt.Errorf("store: check %d: %w", id, err)
	}
	return c, nil
}

// CheckByName returns the check registered under this name. The API and MCP
// accept either an id or a name, which is why both lookups exist.
func (o *OrgStore) CheckByName(ctx context.Context, name string) (model.Check, error) {
	var c model.Check
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + checkColumns + ` FROM checks WHERE org_id = $1 AND name = $2`
		var err error
		c, err = scanCheck(tx.QueryRow(ctx, q, o.orgID, name))
		return err
	})
	if notFound(err) {
		return model.Check{}, fmt.Errorf("store: check %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.Check{}, fmt.Errorf("store: check %q: %w", name, err)
	}
	return c, nil
}

// BoundCheckStates answers, for every enabled check bound to an application, the application's id, whether the
// check has a result at all and whether its latest result failed: Down is true for a failure. A check with no result
// yet is not down, and says nothing.
func (o *OrgStore) BoundCheckStates(ctx context.Context) ([]BoundCheckState, error) {
	const q = `SELECT c.application_id, r.ok IS NOT NULL, COALESCE(NOT r.ok, false)
		FROM checks c
		LEFT JOIN LATERAL (SELECT ok FROM check_results
			WHERE org_id = c.org_id AND check_id = c.id ORDER BY at DESC, id DESC LIMIT 1) r ON true
		WHERE c.org_id = $1 AND c.enabled AND c.application_id IS NOT NULL
		ORDER BY c.application_id, c.id`
	states := make([]BoundCheckState, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s BoundCheckState
			if err := rows.Scan(&s.ApplicationID, &s.Reported, &s.Down); err != nil {
				return err
			}
			states = append(states, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: bound check states: %w", err)
	}
	return states, nil
}

// BoundCheckState is one enabled check bound to an application, whether it has a result and whether its latest
// result failed.
type BoundCheckState struct {
	ApplicationID string
	// Reported is false for a check that has never run.
	Reported bool
	Down     bool
}

// DeleteCheck removes a check and, through ON DELETE CASCADE, every result it
// recorded.
func (o *OrgStore) DeleteCheck(ctx context.Context, id int64) error {
	subject := fmt.Sprintf("store: delete check %d", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM checks WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// AddCheckResult records one probe. A result with no time is stamped from the
// store's clock.
func (o *OrgStore) AddCheckResult(ctx context.Context, r model.CheckResult) error {
	if r.At.IsZero() {
		r.At = o.st.now()
	}
	const q = `INSERT INTO check_results (org_id, ` + checkResultColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`
	err := o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, o.orgID, r.CheckID, stored(r.At), r.OK, r.Status, r.LatencyMS, r.Error)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: add result for check %d: %w", r.CheckID, err)
	}
	return nil
}

// CheckResults returns a check's probes from since onwards, oldest first --
// the order a chart of latency wants them in.
func (o *OrgStore) CheckResults(ctx context.Context, checkID int64, since time.Time) ([]model.CheckResult, error) {
	// The zero time is no lower bound, said as NULL; see Samples for why the
	// clause is switched off rather than widened.
	const q = `SELECT ` + checkResultColumns + ` FROM check_results
		WHERE org_id = $1 AND check_id = $2 AND ($3::timestamptz IS NULL OR at >= $3) ORDER BY at`
	results := make([]model.CheckResult, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, checkID, nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanCheckResult(rows)
			if err != nil {
				return err
			}
			results = append(results, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: results for check %d: %w", checkID, err)
	}
	return results, nil
}

// LatestCheckResult returns a check's newest probe. The boolean is false when
// the check has never run, which is not an error: a check created a second ago
// simply has no result yet.
func (o *OrgStore) LatestCheckResult(ctx context.Context, checkID int64) (model.CheckResult, bool, error) {
	// The id breaks ties in at, the way it does for events: two probes can share
	// an instant, and the newer one is the one the sequence numbered later.
	const q = `SELECT ` + checkResultColumns + ` FROM check_results
		WHERE org_id = $1 AND check_id = $2 ORDER BY at DESC, id DESC LIMIT 1`
	var r model.CheckResult
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		r, err = scanCheckResult(tx.QueryRow(ctx, q, o.orgID, checkID))
		return err
	})
	if notFound(err) {
		return model.CheckResult{}, false, nil
	}
	if err != nil {
		return model.CheckResult{}, false, fmt.Errorf("store: latest result for check %d: %w", checkID, err)
	}
	return r, true, nil
}

// ChecksAcrossOrganizations returns every check of every organization, sorted
// by name and each carrying its OrgID. It is what the hub's uptime scheduler
// reloads from, which runs across the whole hub rather than one organization
// at a time.
func (a *AcrossStore) ChecksAcrossOrganizations(ctx context.Context) ([]model.Check, error) {
	checks := make([]model.Check, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+checkColumns+` FROM checks ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCheck(rows)
			if err != nil {
				return err
			}
			checks = append(checks, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list checks: %w", err)
	}
	return checks, nil
}

// DailyCount is one day's aggregate of a check's probes: how many succeeded
// out of how many ran, on a day truncated to midnight UTC.
type DailyCount struct {
	Day   time.Time
	OK    int
	Total int
}

// DailyCheckSummary returns a check's probes bucketed by day for the most
// recent days calendar days, oldest first. A day with no probes at all is
// simply absent from the result -- the caller decides what an empty day
// means, the way CheckResults leaves "nothing in the window" as an empty
// slice rather than a run of zeros.
//
// The three-argument form of date_trunc fixes the day boundary at UTC
// regardless of the session's own time zone, which is what keeps a day here
// the same day o.st.now() and startOfDay compute in Go.
func (o *OrgStore) DailyCheckSummary(ctx context.Context, checkID int64, days int) ([]DailyCount, error) {
	if days < 1 {
		days = 1
	}
	since := startOfDay(o.st.now()).AddDate(0, 0, -(days - 1))
	const q = `SELECT date_trunc('day', at, 'UTC') AS day, COUNT(*) FILTER (WHERE ok) AS ok, COUNT(*) AS total
		FROM check_results WHERE org_id = $1 AND check_id = $2 AND at >= $3 GROUP BY day ORDER BY day`
	counts := make([]DailyCount, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, checkID, since)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c DailyCount
			var ok, total int64
			if err := rows.Scan(&c.Day, &ok, &total); err != nil {
				return err
			}
			c.OK, c.Total = int(ok), int(total)
			counts = append(counts, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: daily summary for check %d: %w", checkID, err)
	}
	return counts, nil
}

// UptimePercent returns the share of a check's probes since since that
// succeeded, from 0 to 100. A check with no probes at all in the window
// returns 100: nothing is recorded as down, which is what a check just added
// to a page should show rather than a false outage.
func (o *OrgStore) UptimePercent(ctx context.Context, checkID int64, since time.Time) (float64, error) {
	const q = `SELECT COUNT(*) FILTER (WHERE ok), COUNT(*) FROM check_results
		WHERE org_id = $1 AND check_id = $2 AND at >= $3`
	var ok, total int64
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, checkID, stored(since)).Scan(&ok, &total)
	})
	if err != nil {
		return 0, fmt.Errorf("store: uptime for check %d: %w", checkID, err)
	}
	if total == 0 {
		return 100, nil
	}
	return float64(ok) / float64(total) * 100, nil
}

// startOfDay truncates t to midnight UTC.
func startOfDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// scanCheck reads one row of checkColumns.
func scanCheck(sc scanner) (model.Check, error) {
	var c model.Check
	var application *string
	err := sc.Scan(&c.ID, &c.OrgID, &c.Name, &c.URL, &c.IntervalSeconds, &c.TimeoutSeconds, &c.ExpectStatus,
		&c.Enabled, &application)
	if err != nil {
		return model.Check{}, err
	}
	if application != nil {
		c.ApplicationID = *application
	}
	return c, nil
}

// scanCheckResult reads one row of checkResultColumns.
func scanCheckResult(sc scanner) (model.CheckResult, error) {
	var r model.CheckResult
	if err := sc.Scan(&r.CheckID, &r.At, &r.OK, &r.Status, &r.LatencyMS, &r.Error); err != nil {
		return model.CheckResult{}, err
	}
	return r, nil
}
