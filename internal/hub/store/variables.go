package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// deleteVariablesUnderProject removes the variables of a project, of its
// environments and of its applications. It runs inside the transaction that
// deletes the project, before the cascade takes the rows it reads from.
func deleteVariablesUnderProject(ctx context.Context, tx pgx.Tx, orgID, projectID string) error {
	const q = `DELETE FROM variables WHERE org_id = $1 AND (
		(scope = 'project' AND scope_id = $2)
		OR (scope = 'environment' AND scope_id IN (SELECT id FROM environments WHERE org_id = $1 AND project_id = $2))
		OR (scope = 'application' AND scope_id IN (SELECT id FROM applications WHERE org_id = $1 AND project_id = $2)))`
	_, err := tx.Exec(ctx, q, orgID, projectID)
	return err
}

// deleteVariablesUnderEnvironment is the same for one environment and its
// applications.
func deleteVariablesUnderEnvironment(ctx context.Context, tx pgx.Tx, orgID, environmentID string) error {
	const q = `DELETE FROM variables WHERE org_id = $1 AND (
		(scope = 'environment' AND scope_id = $2)
		OR (scope = 'application' AND scope_id IN (SELECT id FROM applications WHERE org_id = $1 AND environment_id = $2)))`
	_, err := tx.Exec(ctx, q, orgID, environmentID)
	return err
}
