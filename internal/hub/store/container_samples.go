package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// containerSampleColumns is the projection every container_samples read
// shares, in the order scanContainerSample expects.
const containerSampleColumns = `container_id, name, at, cpu_percent, mem_used, mem_limit, net_rx, net_tx, restarts`

// insertContainerSamples is container_samples' bulk insert, in the shape
// AddContainerSamples' arrays feed it: org_id and host_id are the report's,
// and unnest fans them out over one row per container. unnest, not CopyFrom
// -- COPY FROM is refused outright by PostgreSQL on a table with row-level
// security, and container_samples has it.
const insertContainerSamples = `INSERT INTO container_samples (org_id, host_id, ` + containerSampleColumns + `)
	SELECT $1, $2, * FROM unnest($3::text[], $4::text[], $5::timestamptz[], $6::double precision[],
		$7::bigint[], $8::bigint[], $9::bigint[], $10::bigint[], $11::int[])`

// AddContainerSamples appends one measurement per running container to a
// host's history, in one statement: a host with dozens of containers writes
// dozens of rows every interval, and this is the same single-round-trip
// insert ReplaceUnits and ReplaceContainers use for their own snapshots.
func (o *OrgStore) AddContainerSamples(ctx context.Context, hostID string, samples []model.ContainerSample) error {
	if len(samples) == 0 {
		return nil
	}
	now := o.st.now()
	ids := make([]string, len(samples))
	names := make([]string, len(samples))
	ats := make([]time.Time, len(samples))
	cpus := make([]float64, len(samples))
	memUsed := make([]int64, len(samples))
	memLimit := make([]int64, len(samples))
	netRx := make([]int64, len(samples))
	netTx := make([]int64, len(samples))
	restarts := make([]int32, len(samples))
	for i, cs := range samples {
		at := cs.At
		if at.IsZero() {
			at = now
		}
		ids[i] = cs.ContainerID
		names[i] = cs.Name
		ats[i] = stored(at)
		cpus[i] = cs.CPUPercent
		memUsed[i] = int64(cs.MemUsed)
		memLimit[i] = int64(cs.MemLimit)
		netRx[i] = int64(cs.NetRx)
		netTx[i] = int64(cs.NetTx)
		restarts[i] = int32(cs.Restarts)
	}
	err := o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertContainerSamples, o.orgID, hostID,
			ids, names, ats, cpus, memUsed, memLimit, netRx, netTx, restarts)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: add container samples for host %q: %w", hostID, err)
	}
	return nil
}

// LatestContainerSamples returns every container's most recent sample for a
// host, one row per container_id.
func (o *OrgStore) LatestContainerSamples(ctx context.Context, hostID string) ([]model.ContainerSample, error) {
	const q = `SELECT DISTINCT ON (container_id) ` + containerSampleColumns + `
		FROM container_samples WHERE org_id = $1 AND host_id = $2 ORDER BY container_id, at DESC`
	out := make([]model.ContainerSample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cs, err := scanContainerSample(rows)
			if err != nil {
				return err
			}
			out = append(out, cs)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: latest container samples for host %q: %w", hostID, err)
	}
	return out, nil
}

// containerSamplesTable is samplesTable for a container's own rollups.
func containerSamplesTable(tier model.Tier) (table string, nativeStep time.Duration) {
	switch tier {
	case model.Tier5m:
		return "container_samples_5m", 5 * time.Minute
	case model.Tier1h:
		return "container_samples_1h", time.Hour
	default:
		return "container_samples", 0
	}
}

// ContainerSeries returns one container's samples from since onwards,
// oldest first, matched by container id or name -- a redeploy gives a
// container a new id under the same name, and a caller asking by name wants
// its history to survive that the way the containers table already does --
// out of the tier the caller has already chosen, floored at that tier's own
// bucket width exactly as MountSeries and Samples are.
func (o *OrgStore) ContainerSeries(ctx context.Context, hostID, containerNameOrID string, since time.Time, step time.Duration, tier model.Tier) ([]model.ContainerSample, error) {
	table, native := containerSamplesTable(tier)
	if step < native {
		step = native
	}
	if step > 0 {
		return o.bucketedContainerSeries(ctx, table, hostID, containerNameOrID, since, step)
	}
	q := `SELECT ` + containerSampleColumns + ` FROM ` + table + `
		WHERE org_id = $1 AND host_id = $2 AND (container_id = $3 OR name = $3) AND ($4::timestamptz IS NULL OR at >= $4)
		ORDER BY at`
	out := make([]model.ContainerSample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID, containerNameOrID, nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cs, err := scanContainerSample(rows)
			if err != nil {
				return err
			}
			out = append(out, cs)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: container series for host %q container %q: %w", hostID, containerNameOrID, err)
	}
	return out, nil
}

// bucketedContainerSeries averages every metric over buckets of step and
// takes the highest restart count in each -- a monotonically increasing
// counter is summarised by its peak, never by an average of it. ContainerID
// and Name are left blank on a bucketed row, exactly as a bucketed host
// sample carries no identity field either. table is container_samples or one
// of its rollups, whichever ContainerSeries has already picked.
func (o *OrgStore) bucketedContainerSeries(ctx context.Context, table, hostID, containerNameOrID string, since time.Time, step time.Duration) ([]model.ContainerSample, error) {
	q := `SELECT date_bin(make_interval(secs => $4), at, TIMESTAMPTZ 'epoch') AS bucket,
		AVG(cpu_percent),
		AVG(mem_used)::double precision, AVG(mem_limit)::double precision,
		AVG(net_rx)::double precision, AVG(net_tx)::double precision,
		MAX(restarts)
		FROM ` + table + `
		WHERE org_id = $1 AND host_id = $2 AND (container_id = $3 OR name = $3) AND ($5::timestamptz IS NULL OR at >= $5)
		GROUP BY bucket ORDER BY bucket`
	out := make([]model.ContainerSample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID, containerNameOrID, step.Seconds(), nullTime(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var bucket time.Time
			var cpu, memUsed, memLimit, netRx, netTx float64
			var restarts int
			if err := rows.Scan(&bucket, &cpu, &memUsed, &memLimit, &netRx, &netTx, &restarts); err != nil {
				return err
			}
			out = append(out, model.ContainerSample{
				At:         bucket,
				CPUPercent: cpu,
				MemUsed:    rounded(memUsed),
				MemLimit:   rounded(memLimit),
				NetRx:      rounded(netRx),
				NetTx:      rounded(netTx),
				Restarts:   restarts,
			})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: container series for host %q container %q: %w", hostID, containerNameOrID, err)
	}
	return out, nil
}

// scanContainerSample reads one row of containerSampleColumns.
func scanContainerSample(sc scanner) (model.ContainerSample, error) {
	var cs model.ContainerSample
	err := sc.Scan(&cs.ContainerID, &cs.Name, &cs.At, &cs.CPUPercent,
		&cs.MemUsed, &cs.MemLimit, &cs.NetRx, &cs.NetTx, &cs.Restarts)
	if err != nil {
		return model.ContainerSample{}, err
	}
	return cs, nil
}
