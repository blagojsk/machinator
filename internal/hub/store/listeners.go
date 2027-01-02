package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// listeners holds a snapshot, not a history: the current listening TCP
// sockets and bound UDP sockets on a host, replaced whole on every report,
// exactly as units and containers are. Unlike processes, ingest does diff
// this snapshot against the last one -- a listener appearing or
// disappearing is worth the listener_opened and listener_closed events --
// which is why ReplaceListeners, unlike ReplaceProcesses, hands the previous
// snapshot back.

const listenerColumns = `proto, address, port, pid, command`

// insertListeners is listeners' bulk insert, in the same unnest shape every
// other snapshot table in this package uses.
const insertListeners = `INSERT INTO listeners (org_id, host_id, ` + listenerColumns + `)
	SELECT $1, $2, * FROM unnest($3::text[], $4::text[], $5::int[], $6::int[], $7::text[])`

// ReplaceListeners swaps a host's listener snapshot for a new one and
// returns the snapshot it replaced, so the caller can diff the two and turn
// each difference into an event -- exactly as ReplaceUnits and
// ReplaceContainers do for their own snapshots.
func (o *OrgStore) ReplaceListeners(ctx context.Context, hostID string, listeners []model.Listener) ([]model.Listener, error) {
	var previous []model.Listener
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		if previous, err = o.readListeners(ctx, tx, hostID); err != nil {
			return err
		}
		const clear = `DELETE FROM listeners WHERE org_id = $1 AND host_id = $2`
		if _, err := tx.Exec(ctx, clear, o.orgID, hostID); err != nil {
			return err
		}
		if len(listeners) == 0 {
			return nil
		}
		protos := make([]string, len(listeners))
		addresses := make([]string, len(listeners))
		ports := make([]int32, len(listeners))
		pids := make([]int32, len(listeners))
		commands := make([]string, len(listeners))
		for i, l := range listeners {
			protos[i] = l.Proto
			addresses[i] = l.Address
			ports[i] = int32(l.Port)
			pids[i] = int32(l.PID)
			commands[i] = l.Command
		}
		_, err = tx.Exec(ctx, insertListeners, o.orgID, hostID, protos, addresses, ports, pids, commands)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: replace listeners for host %q: %w", hostID, err)
	}
	return previous, nil
}

// Listeners returns a host's listening sockets, sorted by proto, address
// and port.
func (o *OrgStore) Listeners(ctx context.Context, hostID string) ([]model.Listener, error) {
	var listeners []model.Listener
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		listeners, err = o.readListeners(ctx, tx, hostID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: listeners for host %q: %w", hostID, err)
	}
	return listeners, nil
}

// readListeners is the one listener query, run on whichever scoped
// transaction its caller opened.
func (o *OrgStore) readListeners(ctx context.Context, q querier, hostID string) ([]model.Listener, error) {
	query := `SELECT ` + listenerColumns + ` FROM listeners WHERE org_id = $1 AND host_id = $2
		ORDER BY proto, address, port`
	rows, err := q.Query(ctx, query, o.orgID, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	listeners := make([]model.Listener, 0)
	for rows.Next() {
		l, err := scanListener(rows)
		if err != nil {
			return nil, err
		}
		listeners = append(listeners, l)
	}
	return listeners, rows.Err()
}

// scanListener reads one row of listenerColumns.
func scanListener(sc scanner) (model.Listener, error) {
	var l model.Listener
	var port, pid int32
	if err := sc.Scan(&l.Proto, &l.Address, &port, &pid, &l.Command); err != nil {
		return model.Listener{}, err
	}
	l.Port = int(port)
	l.PID = int(pid)
	return l, nil
}
