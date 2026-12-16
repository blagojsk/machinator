package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The destination tables a mark can name. rollup_marks.table_name is one of
// these, never validated against the list because nothing outside this file
// ever writes one.
const (
	tableSamples5m          = "samples_5m"
	tableSamples1h          = "samples_1h"
	tableDiskSamples5m      = "disk_samples_5m"
	tableDiskSamples1h      = "disk_samples_1h"
	tableContainerSamples5m = "container_samples_5m"
	tableContainerSamples1h = "container_samples_1h"

	tablePostgreSQLSamples5m = "postgresql_samples_5m"
	tablePostgreSQLSamples1h = "postgresql_samples_1h"
	tableNginxSamples5m      = "nginx_samples_5m"
	tableNginxSamples1h      = "nginx_samples_1h"
)

// rollupMarkUpsert advances one high-water mark to through. GREATEST is the
// guard against a mark ever moving backwards: the ticker only ever asks for a
// later through than the one before it, but a query that enforces that
// itself is one fewer thing a bug in the caller can get wrong.
const rollupMarkUpsert = `INSERT INTO rollup_marks (table_name, org_id, host_id, through) VALUES ($1, $2, $3, $4)
	ON CONFLICT (table_name, org_id, host_id) DO UPDATE SET through = GREATEST(rollup_marks.through, EXCLUDED.through)`

// sinceMark is the lower bound every rollup query applies: the mark for this
// table and host, or -infinity when there is none yet, which is what makes
// the very first run roll up everything the retention window has kept
// instead of nothing at all. It is a scalar subquery rather than a value this
// package reads first and threads through as a parameter, because Postgres
// evaluates an uncorrelated one once per statement, not once per row.
func sinceMark(table string) string {
	return `COALESCE((SELECT through FROM rollup_marks WHERE table_name = '` + table + `' AND org_id = $1 AND host_id = $2), '-infinity'::timestamptz)`
}

// rollupSamplesTo5m folds samples older than $3 and not yet rolled into
// samples_5m, one row per five-minute bucket. AVG needs no cast here: unlike
// samples' own byte counts, which are BIGINT, every column this reads is
// already DOUBLE PRECISION in samples, and float8 averages to float8.
var rollupSamplesTo5m = `INSERT INTO samples_5m (org_id, host_id, at,
		cpu_percent, mem_used, mem_total, swap_used, swap_total, disk_used, disk_total,
		load1, load5, load15, net_rx, net_tx,
		min_cpu_percent, max_cpu_percent, min_mem_used, max_mem_used, min_disk_used, max_disk_used)
	SELECT $1, $2, date_bin('5 minutes', at, TIMESTAMPTZ 'epoch'),
		AVG(cpu_percent),
		AVG(mem_used)::double precision, AVG(mem_total)::double precision,
		AVG(swap_used)::double precision, AVG(swap_total)::double precision,
		AVG(disk_used)::double precision, AVG(disk_total)::double precision,
		AVG(load1), AVG(load5), AVG(load15),
		AVG(net_rx)::double precision, AVG(net_tx)::double precision,
		MIN(cpu_percent), MAX(cpu_percent),
		MIN(mem_used)::double precision, MAX(mem_used)::double precision,
		MIN(disk_used)::double precision, MAX(disk_used)::double precision
	FROM samples
	WHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= ` + sinceMark(tableSamples5m) + `
	GROUP BY date_bin('5 minutes', at, TIMESTAMPTZ 'epoch')
	ON CONFLICT (org_id, host_id, at) DO UPDATE SET
		cpu_percent = EXCLUDED.cpu_percent, mem_used = EXCLUDED.mem_used, mem_total = EXCLUDED.mem_total,
		swap_used = EXCLUDED.swap_used, swap_total = EXCLUDED.swap_total,
		disk_used = EXCLUDED.disk_used, disk_total = EXCLUDED.disk_total,
		load1 = EXCLUDED.load1, load5 = EXCLUDED.load5, load15 = EXCLUDED.load15,
		net_rx = EXCLUDED.net_rx, net_tx = EXCLUDED.net_tx,
		min_cpu_percent = EXCLUDED.min_cpu_percent, max_cpu_percent = EXCLUDED.max_cpu_percent,
		min_mem_used = EXCLUDED.min_mem_used, max_mem_used = EXCLUDED.max_mem_used,
		min_disk_used = EXCLUDED.min_disk_used, max_disk_used = EXCLUDED.max_disk_used`

// rollupSamples5mTo1h is rollupSamplesTo5m's second stage: samples_5m's own
// averages are averaged again, and its mins and maxes are folded with MIN and
// MAX rather than averaged, so an hour's min is the smallest of its twelve
// five-minute mins and not the average of them.
var rollupSamples5mTo1h = `INSERT INTO samples_1h (org_id, host_id, at,
		cpu_percent, mem_used, mem_total, swap_used, swap_total, disk_used, disk_total,
		load1, load5, load15, net_rx, net_tx,
		min_cpu_percent, max_cpu_percent, min_mem_used, max_mem_used, min_disk_used, max_disk_used)
	SELECT $1, $2, date_bin('1 hour', at, TIMESTAMPTZ 'epoch'),
		AVG(cpu_percent), AVG(mem_used), AVG(mem_total), AVG(swap_used), AVG(swap_total),
		AVG(disk_used), AVG(disk_total), AVG(load1), AVG(load5), AVG(load15), AVG(net_rx), AVG(net_tx),
		MIN(min_cpu_percent), MAX(max_cpu_percent),
		MIN(min_mem_used), MAX(max_mem_used),
		MIN(min_disk_used), MAX(max_disk_used)
	FROM samples_5m
	WHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= ` + sinceMark(tableSamples1h) + `
	GROUP BY date_bin('1 hour', at, TIMESTAMPTZ 'epoch')
	ON CONFLICT (org_id, host_id, at) DO UPDATE SET
		cpu_percent = EXCLUDED.cpu_percent, mem_used = EXCLUDED.mem_used, mem_total = EXCLUDED.mem_total,
		swap_used = EXCLUDED.swap_used, swap_total = EXCLUDED.swap_total,
		disk_used = EXCLUDED.disk_used, disk_total = EXCLUDED.disk_total,
		load1 = EXCLUDED.load1, load5 = EXCLUDED.load5, load15 = EXCLUDED.load15,
		net_rx = EXCLUDED.net_rx, net_tx = EXCLUDED.net_tx,
		min_cpu_percent = EXCLUDED.min_cpu_percent, max_cpu_percent = EXCLUDED.max_cpu_percent,
		min_mem_used = EXCLUDED.min_mem_used, max_mem_used = EXCLUDED.max_mem_used,
		min_disk_used = EXCLUDED.min_disk_used, max_disk_used = EXCLUDED.max_disk_used`

// rollupDiskSamplesTo5m is rollupSamplesTo5m for one host's mounts, grouped by
// path as well as by bucket: two mounts in the same five minutes are two rows.
var rollupDiskSamplesTo5m = `INSERT INTO disk_samples_5m (org_id, host_id, path, at, total, used, min_used, max_used)
	SELECT $1, $2, path, date_bin('5 minutes', at, TIMESTAMPTZ 'epoch'),
		AVG(total)::double precision, AVG(used)::double precision,
		MIN(used)::double precision, MAX(used)::double precision
	FROM disk_samples
	WHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= ` + sinceMark(tableDiskSamples5m) + `
	GROUP BY path, date_bin('5 minutes', at, TIMESTAMPTZ 'epoch')
	ON CONFLICT (org_id, host_id, path, at) DO UPDATE SET
		total = EXCLUDED.total, used = EXCLUDED.used, min_used = EXCLUDED.min_used, max_used = EXCLUDED.max_used`

// rollupDiskSamples5mTo1h is rollupSamples5mTo1h for one host's mounts.
var rollupDiskSamples5mTo1h = `INSERT INTO disk_samples_1h (org_id, host_id, path, at, total, used, min_used, max_used)
	SELECT $1, $2, path, date_bin('1 hour', at, TIMESTAMPTZ 'epoch'),
		AVG(total), AVG(used), MIN(min_used), MAX(max_used)
	FROM disk_samples_5m
	WHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= ` + sinceMark(tableDiskSamples1h) + `
	GROUP BY path, date_bin('1 hour', at, TIMESTAMPTZ 'epoch')
	ON CONFLICT (org_id, host_id, path, at) DO UPDATE SET
		total = EXCLUDED.total, used = EXCLUDED.used, min_used = EXCLUDED.min_used, max_used = EXCLUDED.max_used`

// rollupContainerSamplesTo5m is rollupSamplesTo5m for one host's containers,
// grouped by container_id as well as by bucket. name takes whichever value
// MAX happens to pick among the bucket's rows -- a container's name does not
// change while it runs, so any row's is the same answer.
var rollupContainerSamplesTo5m = `INSERT INTO container_samples_5m (org_id, host_id, container_id, name, at,
		cpu_percent, mem_used, mem_limit, net_rx, net_tx, restarts,
		min_cpu_percent, max_cpu_percent, min_mem_used, max_mem_used)
	SELECT $1, $2, container_id, MAX(name), date_bin('5 minutes', at, TIMESTAMPTZ 'epoch'),
		AVG(cpu_percent), AVG(mem_used)::double precision, AVG(mem_limit)::double precision,
		AVG(net_rx)::double precision, AVG(net_tx)::double precision, MAX(restarts),
		MIN(cpu_percent), MAX(cpu_percent), MIN(mem_used)::double precision, MAX(mem_used)::double precision
	FROM container_samples
	WHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= ` + sinceMark(tableContainerSamples5m) + `
	GROUP BY container_id, date_bin('5 minutes', at, TIMESTAMPTZ 'epoch')
	ON CONFLICT (org_id, host_id, container_id, at) DO UPDATE SET
		name = EXCLUDED.name, cpu_percent = EXCLUDED.cpu_percent, mem_used = EXCLUDED.mem_used,
		mem_limit = EXCLUDED.mem_limit, net_rx = EXCLUDED.net_rx, net_tx = EXCLUDED.net_tx,
		restarts = EXCLUDED.restarts, min_cpu_percent = EXCLUDED.min_cpu_percent,
		max_cpu_percent = EXCLUDED.max_cpu_percent, min_mem_used = EXCLUDED.min_mem_used,
		max_mem_used = EXCLUDED.max_mem_used`

// rollupContainerSamples5mTo1h is rollupSamples5mTo1h for one host's
// containers.
var rollupContainerSamples5mTo1h = `INSERT INTO container_samples_1h (org_id, host_id, container_id, name, at,
		cpu_percent, mem_used, mem_limit, net_rx, net_tx, restarts,
		min_cpu_percent, max_cpu_percent, min_mem_used, max_mem_used)
	SELECT $1, $2, container_id, MAX(name), date_bin('1 hour', at, TIMESTAMPTZ 'epoch'),
		AVG(cpu_percent), AVG(mem_used), AVG(mem_limit),
		AVG(net_rx), AVG(net_tx), MAX(restarts),
		MIN(min_cpu_percent), MAX(max_cpu_percent), MIN(min_mem_used), MAX(max_mem_used)
	FROM container_samples_5m
	WHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= ` + sinceMark(tableContainerSamples1h) + `
	GROUP BY container_id, date_bin('1 hour', at, TIMESTAMPTZ 'epoch')
	ON CONFLICT (org_id, host_id, container_id, at) DO UPDATE SET
		name = EXCLUDED.name, cpu_percent = EXCLUDED.cpu_percent, mem_used = EXCLUDED.mem_used,
		mem_limit = EXCLUDED.mem_limit, net_rx = EXCLUDED.net_rx, net_tx = EXCLUDED.net_tx,
		restarts = EXCLUDED.restarts, min_cpu_percent = EXCLUDED.min_cpu_percent,
		max_cpu_percent = EXCLUDED.max_cpu_percent, min_mem_used = EXCLUDED.min_mem_used,
		max_mem_used = EXCLUDED.max_mem_used`

// engineRange is one column a rollup keeps the extremes of: where its low and high come from in the source.
type engineRange struct {
	low, high, fromLow, fromHigh string
	nullable                     bool // a bucket with no value has none, not a zero
}

// engineRollupQuery builds the INSERT ... SELECT ... ON CONFLICT that folds one engine's samples from src into dest,
// grouped by target as well as by bucket. Everything is taken over the present samples only, with FILTER, so an
// outage shorter than a bucket does not drag an average toward zero; a bucket with none present is one row with
// present false and zeros, and one longer than a bucket is still a row that says so. avg names the averaged columns,
// flag the boolean one folded with bool_or, ranges the minima and maxima.
func engineRollupQuery(dest, src, bin string, avg, avgNullable []string, flag string, ranges []engineRange) string {
	columns := []string{"org_id", "host_id", "target_id", "at", "present"}
	selects := []string{"$1", "$2", "target_id", "date_bin('" + bin + "', at, TIMESTAMPTZ 'epoch')", "bool_or(present)"}
	updates := []string{"present = EXCLUDED.present"}
	add := func(column, expression string) {
		columns = append(columns, column)
		selects = append(selects, expression)
		updates = append(updates, column+" = EXCLUDED."+column)
	}
	for _, c := range avg {
		add(c, "COALESCE(AVG("+c+") FILTER (WHERE present), 0)::double precision")
	}
	for _, c := range avgNullable {
		add(c, "AVG("+c+") FILTER (WHERE present)::double precision")
	}
	if flag != "" {
		add(flag, "COALESCE(bool_or("+flag+") FILTER (WHERE present), false)")
	}
	for _, r := range ranges {
		if r.nullable {
			add(r.low, "MIN("+r.fromLow+") FILTER (WHERE present)::double precision")
			add(r.high, "MAX("+r.fromHigh+") FILTER (WHERE present)::double precision")
			continue
		}
		add(r.low, "COALESCE(MIN("+r.fromLow+") FILTER (WHERE present), 0)::double precision")
		add(r.high, "COALESCE(MAX("+r.fromHigh+") FILTER (WHERE present), 0)::double precision")
	}
	return "INSERT INTO " + dest + " (" + strings.Join(columns, ", ") + ")\n\tSELECT " + strings.Join(selects, ", ") +
		"\n\tFROM " + src + "\n\tWHERE org_id = $1 AND host_id = $2 AND at < $3 AND at >= " + sinceMark(dest) +
		"\n\tGROUP BY target_id, date_bin('" + bin + "', at, TIMESTAMPTZ 'epoch')" +
		"\n\tON CONFLICT (org_id, host_id, target_id, at) DO UPDATE SET " + strings.Join(updates, ", ")
}

var (
	postgreSQLAvg = []string{"connections_used", "connections_max", "database_bytes", "xact_commit", "xact_rollback",
		"replication_lag_seconds", "longest_query_seconds"}
	postgreSQLAvgNullable = []string{"cache_hit_ratio"}
	nginxAvg              = []string{"active_connections", "accepted", "handled", "requests", "reading", "writing", "waiting"}

	postgreSQLRawRanges = []engineRange{
		{"min_connections_used", "max_connections_used", "connections_used", "connections_used", false},
		{"min_cache_hit_ratio", "max_cache_hit_ratio", "cache_hit_ratio", "cache_hit_ratio", true},
	}
	postgreSQLRollupRanges = []engineRange{
		{"min_connections_used", "max_connections_used", "min_connections_used", "max_connections_used", false},
		{"min_cache_hit_ratio", "max_cache_hit_ratio", "min_cache_hit_ratio", "max_cache_hit_ratio", true},
	}
	nginxRawRanges = []engineRange{
		{"min_active_connections", "max_active_connections", "active_connections", "active_connections", false}}
	nginxRollupRanges = []engineRange{
		{"min_active_connections", "max_active_connections", "min_active_connections", "max_active_connections", false}}

	rollupPostgreSQLTo5m = engineRollupQuery(tablePostgreSQLSamples5m, "postgresql_samples", "5 minutes",
		postgreSQLAvg, postgreSQLAvgNullable, "is_replica", postgreSQLRawRanges)
	rollupPostgreSQL5mTo1h = engineRollupQuery(tablePostgreSQLSamples1h, tablePostgreSQLSamples5m, "1 hour",
		postgreSQLAvg, postgreSQLAvgNullable, "is_replica", postgreSQLRollupRanges)
	rollupNginxTo5m   = engineRollupQuery(tableNginxSamples5m, "nginx_samples", "5 minutes", nginxAvg, nil, "", nginxRawRanges)
	rollupNginx5mTo1h = engineRollupQuery(tableNginxSamples1h, tableNginxSamples5m, "1 hour", nginxAvg, nil, "",
		nginxRollupRanges)
)

// RollupToFiveMinutes folds one host's raw samples, disk samples and
// container samples older than through, and not already rolled, into their
// 5-minute tables, and returns how many destination rows were written.
//
// through is the caller's to align: the hub's ticker passes the start of the
// oldest five-minute bucket still open, floored to a bucket boundary, which
// is what keeps a bucket from being rolled up twice with two different
// partial sets of rows -- once before it closed and once after.
func (o *OrgStore) RollupToFiveMinutes(ctx context.Context, hostID string, through time.Time) (int64, error) {
	n, err := o.rollup(ctx, hostID, through, []rollupStage{
		{rollupSamplesTo5m, tableSamples5m},
		{rollupDiskSamplesTo5m, tableDiskSamples5m},
		{rollupContainerSamplesTo5m, tableContainerSamples5m},
		{rollupPostgreSQLTo5m, tablePostgreSQLSamples5m},
		{rollupNginxTo5m, tableNginxSamples5m},
	})
	if err != nil {
		return 0, fmt.Errorf("store: roll up host %q to 5 minutes: %w", hostID, err)
	}
	return n, nil
}

// RollupToHourly folds one host's 5-minute rollups older than through, and
// not already rolled, into their hourly tables. through is bucket-aligned to
// the hour by the same rule RollupToFiveMinutes' caller applies to its own.
func (o *OrgStore) RollupToHourly(ctx context.Context, hostID string, through time.Time) (int64, error) {
	n, err := o.rollup(ctx, hostID, through, []rollupStage{
		{rollupSamples5mTo1h, tableSamples1h},
		{rollupDiskSamples5mTo1h, tableDiskSamples1h},
		{rollupContainerSamples5mTo1h, tableContainerSamples1h},
		{rollupPostgreSQL5mTo1h, tablePostgreSQLSamples1h},
		{rollupNginx5mTo1h, tableNginxSamples1h},
	})
	if err != nil {
		return 0, fmt.Errorf("store: roll up host %q to hourly: %w", hostID, err)
	}
	return n, nil
}

// rollupStage is one INSERT ... SELECT ... ON CONFLICT and the mark it
// advances when it succeeds.
type rollupStage struct {
	query string
	table string
}

// rollup runs every stage for hostID in one transaction: the three tables a
// host's data lives in roll up together, or a failure on one leaves the
// others' marks exactly where they were, so a retry never sees one table
// ahead of its siblings.
func (o *OrgStore) rollup(ctx context.Context, hostID string, through time.Time, stages []rollupStage) (int64, error) {
	var total int64
	err := o.within(ctx, func(tx pgx.Tx) error {
		for _, s := range stages {
			tag, err := tx.Exec(ctx, s.query, o.orgID, hostID, stored(through))
			if err != nil {
				return fmt.Errorf("%s: %w", s.table, err)
			}
			if _, err := tx.Exec(ctx, rollupMarkUpsert, s.table, o.orgID, hostID, stored(through)); err != nil {
				return fmt.Errorf("%s: mark: %w", s.table, err)
			}
			total += tag.RowsAffected()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
