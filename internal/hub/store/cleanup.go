package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

const cleanupColumns = `id, org_id, host_id, kinds, every_hours, when_disk_over, enabled, last_run`

// AddCleanupSchedule creates a Docker cleanup schedule for a host and
// returns it with the id the database assigned. The bounds are enforced
// here rather than in the API handler so that a schedule created from the
// CLI obeys the same ones.
func (o *OrgStore) AddCleanupSchedule(ctx context.Context, sched model.CleanupSchedule) (model.CleanupSchedule, error) {
	// PruneTarget's own validation -- at least one kind, every one of them
	// known, "all" never combined with another -- is exactly what a schedule's
	// Kinds needs too, so it is reused here for the check alone; the string it
	// builds is Command.Target's shape, not this column's.
	if _, err := model.PruneTarget(sched.Kinds); err != nil {
		return model.CleanupSchedule{}, fmt.Errorf("store: %w", err)
	}
	if sched.EveryHours < 1 {
		return model.CleanupSchedule{}, model.Refused(errors.New("store: cleanup schedule every_hours must be at least 1"))
	}
	if sched.WhenDiskOver < 0 || sched.WhenDiskOver > 100 {
		return model.CleanupSchedule{}, model.Refused(
			errors.New("store: cleanup schedule when_disk_over must be between 0 and 100"))
	}
	sched.OrgID = o.orgID
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `INSERT INTO cleanup_schedules (org_id, host_id, kinds, every_hours, when_disk_over, enabled)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`
		return tx.QueryRow(ctx, q, o.orgID, sched.HostID, kindStrings(sched.Kinds), sched.EveryHours,
			nullDiskOver(sched.WhenDiskOver), sched.Enabled).Scan(&sched.ID)
	})
	if err != nil {
		return model.CleanupSchedule{}, fmt.Errorf("store: add cleanup schedule for host %q: %w", sched.HostID, err)
	}
	return sched, nil
}

// ListCleanupSchedules returns a host's cleanup schedules, oldest first.
func (o *OrgStore) ListCleanupSchedules(ctx context.Context, hostID string) ([]model.CleanupSchedule, error) {
	schedules := make([]model.CleanupSchedule, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + cleanupColumns + ` FROM cleanup_schedules WHERE org_id = $1 AND host_id = $2 ORDER BY id`
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanCleanupSchedule(rows)
			if err != nil {
				return err
			}
			schedules = append(schedules, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: cleanup schedules for host %q: %w", hostID, err)
	}
	return schedules, nil
}

// CleanupScheduleByID returns one schedule, scoped to a host the way the
// API's own DELETE is: a schedule id that belongs to a different host in
// the same organization is ErrNotFound too, exactly as one in a different
// organization would be.
func (o *OrgStore) CleanupScheduleByID(ctx context.Context, hostID string, id int64) (model.CleanupSchedule, error) {
	var s model.CleanupSchedule
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + cleanupColumns + ` FROM cleanup_schedules WHERE org_id = $1 AND host_id = $2 AND id = $3`
		var err error
		s, err = scanCleanupSchedule(tx.QueryRow(ctx, q, o.orgID, hostID, id))
		return err
	})
	if notFound(err) {
		return model.CleanupSchedule{}, fmt.Errorf("store: cleanup schedule %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.CleanupSchedule{}, fmt.Errorf("store: cleanup schedule %d: %w", id, err)
	}
	return s, nil
}

// DeleteCleanupSchedule removes one of a host's cleanup schedules.
func (o *OrgStore) DeleteCleanupSchedule(ctx context.Context, hostID string, id int64) error {
	subject := fmt.Sprintf("store: delete cleanup schedule %d", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `DELETE FROM cleanup_schedules WHERE org_id = $1 AND host_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, o.orgID, hostID, id)
		return tag.RowsAffected(), err
	})
}

// SetCleanupLastRun records when a schedule last ran, so the scheduler's
// next sweep measures every_hours and the hourly floor from this moment
// rather than from whenever it was created.
func (o *OrgStore) SetCleanupLastRun(ctx context.Context, id int64, at time.Time) error {
	subject := fmt.Sprintf("store: set cleanup schedule %d last run", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE cleanup_schedules SET last_run = $1 WHERE org_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, stored(at), o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// CleanupSchedulesAcrossOrganizations returns every enabled cleanup schedule
// of every organization, each carrying its OrgID and HostID. It is what the
// hub's cleanup ticker reloads from each sweep, the same shape
// ChecksAcrossOrganizations gives the uptime scheduler.
func (a *AcrossStore) CleanupSchedulesAcrossOrganizations(ctx context.Context) ([]model.CleanupSchedule, error) {
	schedules := make([]model.CleanupSchedule, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + cleanupColumns + ` FROM cleanup_schedules WHERE enabled ORDER BY id`
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanCleanupSchedule(rows)
			if err != nil {
				return err
			}
			schedules = append(schedules, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: cleanup schedules: %w", err)
	}
	return schedules, nil
}

// scanCleanupSchedule reads one row of cleanupColumns.
func scanCleanupSchedule(sc scanner) (model.CleanupSchedule, error) {
	var s model.CleanupSchedule
	var kinds []string
	var whenDiskOver *int
	var lastRun *time.Time
	err := sc.Scan(&s.ID, &s.OrgID, &s.HostID, &kinds, &s.EveryHours, &whenDiskOver, &s.Enabled, &lastRun)
	if err != nil {
		return model.CleanupSchedule{}, err
	}
	s.Kinds = pruneKindsFrom(kinds)
	if whenDiskOver != nil {
		s.WhenDiskOver = *whenDiskOver
	}
	s.LastRun = timeOf(lastRun)
	return s, nil
}

// kindStrings is how Kinds reaches the text[] column, the same idea
// scopeStrings is for a token's scopes: an array PostgreSQL can still query
// directly, rather than a join table for values this few.
func kindStrings(kinds []model.PruneKind) []string {
	out := make([]string, len(kinds))
	for i, k := range kinds {
		out[i] = string(k)
	}
	return out
}

// pruneKindsFrom is kindStrings' inverse, and never returns nil: a
// schedule's Kinds is encoded as [] when it is empty, never as null, though
// AddCleanupSchedule never lets it be.
func pruneKindsFrom(kinds []string) []model.PruneKind {
	out := make([]model.PruneKind, 0, len(kinds))
	for _, k := range kinds {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, model.PruneKind(k))
		}
	}
	return out
}

// nullDiskOver encodes WhenDiskOver's 0-means-unset sentinel as SQL NULL,
// the way nullTime encodes the zero time and nullString encodes "".
func nullDiskOver(percent int) any {
	if percent == 0 {
		return nil
	}
	return percent
}
