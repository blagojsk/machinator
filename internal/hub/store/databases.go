package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The managed databases an earlier release made, which a host's answer and the discovery of stacks still name. Nothing
// writes them, and nothing reads the password sealed beside them but a key rotation.

const databaseColumns = `id, org_id, project_id, environment_id, host_id, name, engine, version,
	public_port, status, created_at`

// ListDatabases returns the organization's databases, sorted by name. An
// empty environmentID is every environment's.
func (o *OrgStore) ListDatabases(ctx context.Context, environmentID string) ([]model.Database, error) {
	databases := make([]model.Database, 0)
	const q = `SELECT ` + databaseColumns + ` FROM databases
		WHERE org_id = $1 AND ($2 = '' OR environment_id = $2) ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, environmentID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDatabase(rows)
			if err != nil {
				return err
			}
			databases = append(databases, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list databases: %w", err)
	}
	return databases, nil
}

// DatabasesOnHost returns the organization's managed databases running on
// one host, sorted by name. It is the database equivalent of
// [OrgStore.ApplicationsOnHost]: host_id is a plain column here rather than
// an array, so this is a narrower WHERE and not a join either.
func (o *OrgStore) DatabasesOnHost(ctx context.Context, hostID string) ([]model.Database, error) {
	databases := make([]model.Database, 0)
	const q = `SELECT ` + databaseColumns + ` FROM databases WHERE org_id = $1 AND host_id = $2 ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDatabase(rows)
			if err != nil {
				return err
			}
			databases = append(databases, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: databases on host %q: %w", hostID, err)
	}
	return databases, nil
}

// scanDatabase reads one row of databaseColumns.
func scanDatabase(sc scanner) (model.Database, error) {
	var d model.Database
	var engine, status string
	var publicPort *int
	err := sc.Scan(&d.ID, &d.OrgID, &d.ProjectID, &d.EnvironmentID, &d.HostID, &d.Name,
		&engine, &d.Version, &publicPort, &status, &d.CreatedAt)
	if err != nil {
		return model.Database{}, err
	}
	d.Engine = model.DatabaseEngine(engine)
	d.Status = model.DatabaseStatus(status)
	if publicPort != nil {
		d.PublicPort = *publicPort
	}
	return d, nil
}
