package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// processes holds a snapshot, not a history: the current top processes by
// CPU and by memory on a host, replaced whole on every report, exactly as
// units and containers are. There is no diff here and no event: a process
// inventory is not a state machine, only a picture of what is running now.

const processColumns = `pid, ppid, "user", command, cpu_percent, rss, started_at`

// insertProcesses is processes' bulk insert, in the single-round-trip shape
// ReplaceUnits and ReplaceContainers already use: unnest over one array per
// column, because COPY FROM is refused outright on a table with row-level
// security.
const insertProcesses = `INSERT INTO processes (org_id, host_id, ` + processColumns + `)
	SELECT $1, $2, * FROM unnest($3::int[], $4::int[], $5::text[], $6::text[], $7::double precision[], $8::bigint[], $9::timestamptz[])`

// ReplaceProcesses swaps a host's process snapshot for a new one. Unlike
// ReplaceUnits and ReplaceContainers it has nothing to return: nobody diffs
// a process inventory against the last one, so there is no previous
// snapshot a caller would ever ask for.
func (o *OrgStore) ReplaceProcesses(ctx context.Context, hostID string, procs []model.Process) error {
	err := o.within(ctx, func(tx pgx.Tx) error {
		const clear = `DELETE FROM processes WHERE org_id = $1 AND host_id = $2`
		if _, err := tx.Exec(ctx, clear, o.orgID, hostID); err != nil {
			return err
		}
		if len(procs) == 0 {
			return nil
		}
		pids := make([]int32, len(procs))
		ppids := make([]int32, len(procs))
		users := make([]string, len(procs))
		commands := make([]string, len(procs))
		cpus := make([]float64, len(procs))
		rss := make([]int64, len(procs))
		started := make([]*time.Time, len(procs))
		for i, p := range procs {
			pids[i] = int32(p.PID)
			ppids[i] = int32(p.PPID)
			users[i] = p.User
			commands[i] = p.Command
			cpus[i] = p.CPUPercent
			rss[i] = int64(p.RSS)
			if !p.StartedAt.IsZero() {
				at := stored(p.StartedAt)
				started[i] = &at
			}
		}
		_, err := tx.Exec(ctx, insertProcesses, o.orgID, hostID, pids, ppids, users, commands, cpus, rss, started)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: replace processes for host %q: %w", hostID, err)
	}
	return nil
}

// Processes returns a host's process inventory, highest CPU first and, for
// two tied at the same percent, highest resident memory first.
func (o *OrgStore) Processes(ctx context.Context, hostID string) ([]model.Process, error) {
	const q = `SELECT ` + processColumns + ` FROM processes WHERE org_id = $1 AND host_id = $2
		ORDER BY cpu_percent DESC, rss DESC`
	procs := make([]model.Process, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanProcess(rows)
			if err != nil {
				return err
			}
			procs = append(procs, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: processes for host %q: %w", hostID, err)
	}
	return procs, nil
}

// scanProcess reads one row of processColumns.
func scanProcess(sc scanner) (model.Process, error) {
	var p model.Process
	var pid, ppid int32
	var rss int64
	var startedAt *time.Time
	if err := sc.Scan(&pid, &ppid, &p.User, &p.Command, &p.CPUPercent, &rss, &startedAt); err != nil {
		return model.Process{}, err
	}
	p.PID = int(pid)
	p.PPID = int(ppid)
	p.RSS = uint64(rss)
	p.StartedAt = timeOf(startedAt)
	return p, nil
}
