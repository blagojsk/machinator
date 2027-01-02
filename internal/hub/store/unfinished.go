package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Unfinished is what an earlier release left under way. A HostID is "" when there is no single host to name or the
// hub no longer has it.
type Unfinished struct {
	Servers     []UnfinishedServer
	Deployments []UnfinishedDeployment
	Backups     []UnfinishedBackup
	Runs        []UnfinishedRun
}

// UnfinishedServer is a cloud server that was being created or deleted, which is its Status.
type UnfinishedServer struct {
	OrgID, HostID, Name, Status, Provider string
}

// UnfinishedDeployment is one deployment of an application. Hosts is how many it had not ended on, and Status is
// running when it had started on any of those, and queued otherwise.
type UnfinishedDeployment struct {
	OrgID, HostID, Application, Kind string
	Number, Hosts                    int
	Status                           string
}

// UnfinishedBackup is a backup of a managed database that was running.
type UnfinishedBackup struct {
	OrgID, HostID, Database string
}

// UnfinishedRun is a run of a runbook: running, approved or pending_approval.
type UnfinishedRun struct {
	OrgID, ID, Runbook, Status string
}

// FailUnfinishedWorkAcrossOrganizations marks failed whatever an earlier release left under way, in every
// organization, and returns it. reason goes into the log of a deployment and of a backup. No run waits for an
// approval after it, so the alerts that say one does are resolved with them.
func (a *AcrossStore) FailUnfinishedWorkAcrossOrganizations(ctx context.Context, reason string) (Unfinished, error) {
	var left Unfinished
	err := a.within(ctx, func(tx pgx.Tx) error {
		now := a.st.now()
		var err error
		// A deployment for several hosts is a row for each, which share its number. Neither it nor a database has a
		// foreign key to its host, and an event does.
		if left.Deployments, err = collect[UnfinishedDeployment](ctx, tx, `WITH left_over AS (
				SELECT id, status FROM deployments WHERE status IN ('queued', 'running') FOR UPDATE),
			failed AS (
				UPDATE deployments d SET status = 'failed', finished_at = $1, log = log || $2 || E'\n'
				FROM left_over WHERE d.id = left_over.id
				RETURNING d.org_id, d.application_id, d.host_id, d.kind, d.number, left_over.status)
			SELECT f.org_id, CASE WHEN count(*) = 1 THEN COALESCE(min(h.id), '') ELSE '' END, a.name, f.kind, f.number, count(*),
				CASE WHEN bool_or(f.status = 'running') THEN 'running' ELSE 'queued' END
			FROM failed f JOIN applications a ON a.id = f.application_id LEFT JOIN hosts h ON h.id = f.host_id
			GROUP BY f.org_id, a.id, a.name, f.kind, f.number ORDER BY f.org_id, a.name, a.id, f.number`,
			now, reason); err != nil {
			return err
		}
		if left.Backups, err = collect[UnfinishedBackup](ctx, tx, `WITH failed AS (
				UPDATE backups SET status = 'failed', finished_at = $1, log = log || $2 || E'\n' WHERE status = 'running'
				RETURNING id, org_id, database_id)
			SELECT f.org_id, COALESCE(h.id, ''), d.name
			FROM failed f JOIN databases d ON d.id = f.database_id LEFT JOIN hosts h ON h.id = d.host_id
			ORDER BY f.org_id, d.name, f.id`, now, reason); err != nil {
			return err
		}
		if left.Runs, err = collect[UnfinishedRun](ctx, tx, `WITH left_over AS (
				SELECT id, CASE WHEN status = 'pending_approval' AND approved_by <> '' THEN 'approved' ELSE status END
					AS status
				FROM runbook_runs WHERE status IN ('pending_approval', 'running') FOR UPDATE),
			failed AS (
				UPDATE runbook_runs r SET status = 'failed', finished_at = $1
				FROM left_over WHERE r.id = left_over.id
				RETURNING r.org_id, r.id, r.runbook_id, left_over.status)
			SELECT f.org_id, f.id, b.name, f.status FROM failed f JOIN runbooks b ON b.id = f.runbook_id
			ORDER BY f.org_id, b.name, f.id`, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE alerts SET resolved_at = $1
			WHERE kind = 'runbook_pending' AND resolved_at IS NULL`, now); err != nil {
			return err
		}
		left.Servers, err = collect[UnfinishedServer](ctx, tx, `WITH left_over AS (
				SELECT id, status FROM cloud_servers WHERE status IN ('creating', 'deleting') FOR UPDATE)
			UPDATE cloud_servers c SET status = 'failed' FROM left_over WHERE c.id = left_over.id
			RETURNING c.org_id, COALESCE(c.host_id, ''), c.name, left_over.status, c.provider`)
		return err
	})
	if err != nil {
		return Unfinished{}, fmt.Errorf("store: fail unfinished work: %w", err)
	}
	return left, nil
}

// collect runs a query and reads its rows into T's fields, in their order.
func collect[T any](ctx context.Context, tx pgx.Tx, query string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}
