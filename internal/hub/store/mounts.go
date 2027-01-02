package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// mountsAt returns the per-mount usage recorded alongside the sample taken
// at exactly at. AddSample writes a sample and its mounts in one
// transaction with the same timestamp, which is what makes this join safe
// without a foreign key back to samples. It runs on the transaction its
// caller already opened, exactly as latestSample's own read does.
func (o *OrgStore) mountsAt(ctx context.Context, q querier, hostID string, at time.Time) ([]model.Mount, error) {
	const query = `SELECT path, fstype, total, used FROM disk_samples
		WHERE org_id = $1 AND host_id = $2 AND at = $3 ORDER BY path`
	rows, err := q.Query(ctx, query, o.orgID, hostID, stored(at))
	if err != nil {
		return nil, fmt.Errorf("store: mounts for host %q: %w", hostID, err)
	}
	defer rows.Close()
	mounts := make([]model.Mount, 0)
	for rows.Next() {
		var m model.Mount
		if err := rows.Scan(&m.Path, &m.FSType, &m.Total, &m.Used); err != nil {
			return nil, fmt.Errorf("store: mounts for host %q: %w", hostID, err)
		}
		mounts = append(mounts, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: mounts for host %q: %w", hostID, err)
	}
	return mounts, nil
}

// MountUsage returns one row per mount path a host has reported since,
// whichever of that path's samples is newest. A mount that has not
// reported since the window given is left out, rather than shown with a
// stale reading from before it was removed; the zero time (no lower bound)
// is what a caller wanting "whatever is current, regardless of age" passes.
func (o *OrgStore) MountUsage(ctx context.Context, hostID string, since time.Time) ([]model.Mount, error) {
	// DISTINCT ON keeps the first row of each path group as PostgreSQL scans
	// them in the ORDER BY below, which is why path leads that ordering: it
	// is both the grouping key and, read left to right, the sort a caller
	// wants back.
	const q = `SELECT DISTINCT ON (path) path, fstype, total, used
		FROM disk_samples
		WHERE org_id = $1 AND host_id = $2 AND ($3::timestamptz IS NULL OR at >= $3)
		ORDER BY path, at DESC`
	mounts := make([]model.Mount, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID, nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m model.Mount
			if err := rows.Scan(&m.Path, &m.FSType, &m.Total, &m.Used); err != nil {
				return err
			}
			mounts = append(mounts, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: mount usage for host %q: %w", hostID, err)
	}
	return mounts, nil
}

// diskSamplesTable is samplesTable for a mount's own rollups.
func diskSamplesTable(tier model.Tier) (table string, nativeStep time.Duration) {
	switch tier {
	case model.Tier5m:
		return "disk_samples_5m", 5 * time.Minute
	case model.Tier1h:
		return "disk_samples_1h", time.Hour
	default:
		return "disk_samples", 0
	}
}

// MountSeries returns one mount's usage from since onwards, oldest first, out
// of the tier the caller has already chosen, exactly as Samples does for a
// whole host: unbucketed when step is zero or less on the raw tier, averaged
// into buckets of step otherwise -- floored at the tier's own bucket width, a
// rollup being never readable finer than the average it already is.
func (o *OrgStore) MountSeries(ctx context.Context, hostID, path string, since time.Time, step time.Duration, tier model.Tier) ([]model.MountSample, error) {
	table, native := diskSamplesTable(tier)
	if step < native {
		step = native
	}
	if step > 0 {
		return o.bucketedMountSeries(ctx, table, hostID, path, since, step)
	}
	q := `SELECT at, total, used FROM ` + table + `
		WHERE org_id = $1 AND host_id = $2 AND path = $3 AND ($4::timestamptz IS NULL OR at >= $4)
		ORDER BY at`
	out := make([]model.MountSample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID, path, nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m model.MountSample
			if err := rows.Scan(&m.At, &m.Total, &m.Used); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: mount series for host %q path %q: %w", hostID, path, err)
	}
	return out, nil
}

// DiskMaxPercentSeries returns, for every instant a host was sampled in the
// given tier, the highest percentage any one mount was full at that instant
// -- root included. No table stores a host-wide disk percentage directly:
// disk_samples and its rollups hold one row per discovered mount, and
// samples and its own rollups separately hold the root filesystem's own
// disk_used and disk_total, exactly the two halves diskMaxPercent combines
// for a host's latest sample. This unions both series before taking the
// max, so a host with no mount discovered -- or none named "/" -- still
// contributes its root usage, the way the live figure always has. total = 0
// is a row neither table can ever hold for a filesystem that was sampled at
// all, so no divide-by-zero guard is needed beyond excluding it.
func (o *OrgStore) DiskMaxPercentSeries(ctx context.Context, hostID string, since time.Time, tier model.Tier) ([]float64, error) {
	mountTable, _ := diskSamplesTable(tier)
	rootTable, _ := samplesTable(tier)
	q := `SELECT MAX(pct) FROM (
			SELECT at, used::double precision / total * 100 AS pct FROM ` + mountTable + `
				WHERE org_id = $1 AND host_id = $2 AND total > 0 AND ($3::timestamptz IS NULL OR at >= $3)
			UNION ALL
			SELECT at, disk_used::double precision / disk_total * 100 AS pct FROM ` + rootTable + `
				WHERE org_id = $1 AND host_id = $2 AND disk_total > 0 AND ($3::timestamptz IS NULL OR at >= $3)
		) series GROUP BY at ORDER BY at`
	values := make([]float64, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID, nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v float64
			if err := rows.Scan(&v); err != nil {
				return err
			}
			values = append(values, v)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: disk max percent series for host %q: %w", hostID, err)
	}
	return values, nil
}

// bucketedMountSeries averages total and used over buckets of step, exactly
// as bucketedSamples does for a whole host's samples. table is disk_samples
// or one of its rollups, whichever MountSeries has already picked.
func (o *OrgStore) bucketedMountSeries(ctx context.Context, table, hostID, path string, since time.Time, step time.Duration) ([]model.MountSample, error) {
	q := `SELECT date_bin(make_interval(secs => $4), at, TIMESTAMPTZ 'epoch') AS bucket,
		AVG(total)::double precision, AVG(used)::double precision
		FROM ` + table + ` WHERE org_id = $1 AND host_id = $2 AND path = $3 AND ($5::timestamptz IS NULL OR at >= $5)
		GROUP BY bucket ORDER BY bucket`
	out := make([]model.MountSample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID, path, step.Seconds(), nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var bucket time.Time
			var total, used float64
			if err := rows.Scan(&bucket, &total, &used); err != nil {
				return err
			}
			out = append(out, model.MountSample{At: bucket, Total: rounded(total), Used: rounded(used)})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: mount series for host %q path %q: %w", hostID, path, err)
	}
	return out, nil
}
