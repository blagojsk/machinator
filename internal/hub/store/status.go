package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// Status counts an organization's fleet in one round trip.
func (o *OrgStore) Status(ctx context.Context) (model.Status, error) {
	// Six scalar subqueries in one SELECT. Each is a counting query the indexes
	// already serve, and asking for them together keeps the dashboard's header
	// to a single statement.
	//
	// A check is down when its newest result is not ok. The subquery orders and
	// takes one row rather than joining on MAX(at), so two results written in
	// the same instant cannot both match; a check that has never run yields NULL,
	// and NULL IS FALSE is false, so it counts as neither up nor down.
	const q = `SELECT
		(SELECT COUNT(*) FROM hosts WHERE org_id = $1),
		(SELECT COUNT(*) FROM hosts WHERE org_id = $1 AND online),
		(SELECT COUNT(*) FROM units WHERE org_id = $1 AND active_state = 'failed'),
		(SELECT COUNT(*) FROM containers WHERE org_id = $1 AND state <> 'running'),
		(SELECT COUNT(*) FROM checks c WHERE c.org_id = $1 AND c.enabled AND
			(SELECT r.ok FROM check_results r WHERE r.org_id = $1 AND r.check_id = c.id
				ORDER BY r.at DESC, r.id DESC LIMIT 1) IS FALSE),
		(SELECT COUNT(*) FROM alerts WHERE org_id = $1 AND resolved_at IS NULL)`
	var st model.Status
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID).Scan(&st.Hosts, &st.HostsOnline,
			&st.UnitsFailed, &st.ContainersExited, &st.ChecksDown, &st.OpenAlerts)
	})
	if err != nil {
		return model.Status{}, fmt.Errorf("store: status: %w", err)
	}
	return st, nil
}

// PruneAcrossOrganizations deletes every tier of history older than its own
// cutoff -- raw samples, disk samples and container samples older than
// rawBefore; their 5-minute rollups older than fiveMinBefore; their hourly
// rollups older than hourlyBefore; check results and events older than
// rawBefore, unchanged from before the tiers existed -- and returns how many
// rows went in total. It is the whole of retention: nothing else in the hub
// deletes, and one ticker calls this -- across every organization at once,
// which is why it lives on AcrossStore rather than on a tenant's own handle.
//
// The seventeen history tables named here are the ones that grow without bound by
// age; sessions and snoozes are pruned below, each by its own clock. A
// host, a check or a token is deleted when someone says so, never by age, and
// rollup_marks needs no pruning of its own: it is one row per table per host,
// and ON DELETE CASCADE from hosts is what clears it when a host goes.
//
// Sessions are pruned in the same transaction, but by the store's own clock
// rather than by any of the three cutoffs: a session expires on its own
// schedule, not on a retention window, and this ticker is the only thing in
// the hub that deletes one. Snoozes that ended more than [model.SnoozeKeep]
// ago go the same way, by the store's clock: a snooze lasts up to 30 days, so
// it follows no retention window either.
func (a *AcrossStore) PruneAcrossOrganizations(ctx context.Context, rawBefore, fiveMinBefore, hourlyBefore time.Time) (int64, error) {
	const (
		pruneSamples            = `DELETE FROM samples WHERE at < $1`
		pruneDiskSamples        = `DELETE FROM disk_samples WHERE at < $1`
		pruneContainerSamples   = `DELETE FROM container_samples WHERE at < $1`
		pruneSamples5m          = `DELETE FROM samples_5m WHERE at < $1`
		pruneDiskSamples5m      = `DELETE FROM disk_samples_5m WHERE at < $1`
		pruneContainerSamples5m = `DELETE FROM container_samples_5m WHERE at < $1`
		pruneSamples1h          = `DELETE FROM samples_1h WHERE at < $1`
		pruneDiskSamples1h      = `DELETE FROM disk_samples_1h WHERE at < $1`
		pruneContainerSamples1h = `DELETE FROM container_samples_1h WHERE at < $1`
		prunePostgreSQL         = `DELETE FROM postgresql_samples WHERE at < $1`
		pruneNginx              = `DELETE FROM nginx_samples WHERE at < $1`
		prunePostgreSQL5m       = `DELETE FROM postgresql_samples_5m WHERE at < $1`
		pruneNginx5m            = `DELETE FROM nginx_samples_5m WHERE at < $1`
		prunePostgreSQL1h       = `DELETE FROM postgresql_samples_1h WHERE at < $1`
		pruneNginx1h            = `DELETE FROM nginx_samples_1h WHERE at < $1`
		pruneResults            = `DELETE FROM check_results WHERE at < $1`
		pruneEvents             = `DELETE FROM events WHERE at < $1`
		pruneSessions           = `DELETE FROM sessions WHERE expires_at < $1`
		pruneSnoozes            = `DELETE FROM snoozes WHERE until < $1`
	)
	rawCutoff := stored(rawBefore)
	fiveMinCutoff := stored(fiveMinBefore)
	hourlyCutoff := stored(hourlyBefore)
	var total int64
	// One transaction so a retention run is all or nothing; its statements
	// deleting months of rows are not something to leave half done.
	err := a.within(ctx, func(tx pgx.Tx) error {
		tiers := []struct {
			cutoff  time.Time
			queries []string
		}{
			{rawCutoff, []string{pruneSamples, pruneDiskSamples, pruneContainerSamples, prunePostgreSQL, pruneNginx,
				pruneResults, pruneEvents}},
			{fiveMinCutoff, []string{pruneSamples5m, pruneDiskSamples5m, pruneContainerSamples5m, prunePostgreSQL5m,
				pruneNginx5m}},
			{hourlyCutoff, []string{pruneSamples1h, pruneDiskSamples1h, pruneContainerSamples1h, prunePostgreSQL1h,
				pruneNginx1h}},
		}
		for _, tier := range tiers {
			for _, q := range tier.queries {
				tag, err := tx.Exec(ctx, q, tier.cutoff)
				if err != nil {
					return err
				}
				total += tag.RowsAffected()
			}
		}
		tag, err := tx.Exec(ctx, pruneSessions, a.st.now())
		if err != nil {
			return err
		}
		total += tag.RowsAffected()
		tag, err = tx.Exec(ctx, pruneSnoozes, stored(a.st.now().Add(-model.SnoozeKeep)))
		if err != nil {
			return err
		}
		total += tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("store: prune: %w", err)
	}
	return total, nil
}
