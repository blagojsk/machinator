package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// UnfinishedServer is a cloud server that an earlier release left being created or deleted. HostID is "" when it had
// no host yet, and Status is what it was left as.
type UnfinishedServer struct {
	OrgID, HostID, Name, Status, Provider string
}

// FailUnfinishedWorkAcrossOrganizations marks failed whatever an earlier release left under way, in every
// organization, and returns the cloud servers among it. reason goes into the log of a deployment and of a backup. No
// run waits for an approval after it, so the alerts that say one does are resolved with them.
func (a *AcrossStore) FailUnfinishedWorkAcrossOrganizations(ctx context.Context, reason string) (
	[]UnfinishedServer, error) {
	var servers []UnfinishedServer
	err := a.within(ctx, func(tx pgx.Tx) error {
		now := a.st.now()
		for _, q := range []string{
			`UPDATE deployments SET status = 'failed', finished_at = $1, log = log || $2 || E'\n'
				WHERE status IN ('queued', 'running')`,
			`UPDATE backups SET status = 'failed', finished_at = $1, log = log || $2 || E'\n' WHERE status = 'running'`,
		} {
			if _, err := tx.Exec(ctx, q, now, reason); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`UPDATE runbook_runs SET status = 'failed', finished_at = $1 WHERE status IN ('pending_approval', 'running')`,
			`UPDATE alerts SET resolved_at = $1 WHERE kind = 'runbook_pending' AND resolved_at IS NULL`,
		} {
			if _, err := tx.Exec(ctx, q, now); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `WITH left_over AS (
				SELECT id, status FROM cloud_servers WHERE status IN ('creating', 'deleting') FOR UPDATE)
			UPDATE cloud_servers c SET status = 'failed' FROM left_over WHERE c.id = left_over.id
			RETURNING c.org_id, COALESCE(c.host_id, ''), c.name, left_over.status, c.provider`)
		if err != nil {
			return err
		}
		servers, err = pgx.CollectRows(rows, pgx.RowToStructByPos[UnfinishedServer])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: fail unfinished work: %w", err)
	}
	return servers, nil
}
