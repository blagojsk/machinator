package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// deploymentColumns is the projection a single deployment read uses. The
// commit_sha column scans into model.Deployment.Commit -- commit is a
// reserved word, the model is not.
const deploymentColumns = `id, org_id, application_id, host_id, number, kind, rollback_of,
	commit_sha, ref, image_set, log, status, actor, started_at, finished_at`

// deploymentListColumns is deploymentColumns with the log left out: a listing
// is many rows of build output nobody asked to see, so the column is an empty
// string in the same position rather than a value read off disk only to be
// discarded.
const deploymentListColumns = `id, org_id, application_id, host_id, number, kind, rollback_of,
	commit_sha, ref, image_set, '' AS log, status, actor, started_at, finished_at`

const countDeployment = `SELECT COUNT(*) FROM deployments WHERE id = $1`

// AddDeployments inserts one queued deployment per host id, every row sharing
// the next number for the application.
func (o *OrgStore) AddDeployments(ctx context.Context, d model.Deployment, hostIDs []string) ([]model.Deployment, error) {
	if !d.Kind.Valid() {
		return nil, fmt.Errorf("store: %q is not a deployment kind", d.Kind)
	}
	if len(hostIDs) == 0 {
		return nil, errors.New("store: a deployment needs at least one host")
	}
	created := o.st.now()
	var deployments []model.Deployment
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		deployments, err = insertDeployments(ctx, tx, o.orgID, d, hostIDs, created)
		return err
	})
	if notFound(err) {
		return nil, fmt.Errorf("store: add deployments for application %q: %w", d.ApplicationID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: add deployments for application %q: %w", d.ApplicationID, err)
	}
	return deployments, nil
}

// insertDeployments writes one queued row per host under one number, inside the caller's transaction.
func insertDeployments(ctx context.Context, tx pgx.Tx, orgID string, d model.Deployment, hostIDs []string,
	created time.Time) ([]model.Deployment, error) {
	imageSet, err := encodeImageSet(d.ImageSet)
	if err != nil {
		return nil, err
	}
	deployments := make([]model.Deployment, 0, len(hostIDs))
	// The lock is what makes two concurrent deploys of one application
	// take two numbers rather than one: the second transaction blocks
	// here until the first commits, instead of both reading the same MAX
	// and racing to insert it.
	const lock = `SELECT id FROM applications WHERE org_id = $1 AND id = $2 FOR UPDATE`
	var appID string
	if err := tx.QueryRow(ctx, lock, orgID, d.ApplicationID).Scan(&appID); err != nil {
		return nil, err
	}
	const numberQuery = `SELECT COALESCE(MAX(number), 0) + 1 FROM deployments WHERE org_id = $1 AND application_id = $2`
	var number int
	if err := tx.QueryRow(ctx, numberQuery, orgID, d.ApplicationID).Scan(&number); err != nil {
		return nil, err
	}
	const insert = `INSERT INTO deployments
		(id, org_id, application_id, host_id, number, kind, rollback_of, commit_sha, ref,
		 image_set, status, actor, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING ` + deploymentColumns
	for _, hostID := range hostIDs {
		id, err := freeIDIn(ctx, tx, countDeployment)
		if err != nil {
			return nil, err
		}
		row, err := scanDeployment(tx.QueryRow(ctx, insert, id, orgID, d.ApplicationID, hostID, number,
			string(d.Kind), nullString(d.RollbackOf), d.Commit, d.Ref, imageSet,
			string(model.DeploymentQueued), d.Actor, created))
		if err != nil {
			return nil, err
		}
		deployments = append(deployments, row)
	}
	return deployments, nil
}

// ListDeployments returns an application's deployments, newest first, without
// their logs.
func (o *OrgStore) ListDeployments(ctx context.Context, applicationID string, limit int) ([]model.Deployment, error) {
	switch {
	case limit <= 0:
		limit = 100
	case limit > 500:
		limit = 500
	}
	deployments := make([]model.Deployment, 0)
	const q = `SELECT ` + deploymentListColumns + ` FROM deployments
		WHERE org_id = $1 AND application_id = $2 ORDER BY number DESC, host_id LIMIT $3`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, applicationID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDeployment(rows)
			if err != nil {
				return err
			}
			deployments = append(deployments, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list deployments for application %q: %w", applicationID, err)
	}
	return deployments, nil
}

// LatestDeploymentsPerApplication returns the newest perApplication
// deployments of every application in the organization, without their logs.
// The projects page reads it once for a whole fleet rather than asking each
// application in turn.
//
// The ranking is per application rather than a plain "most recent N over the
// organization": one application deploying all afternoon would otherwise
// fill that N by itself and every other card on the page would read as never
// deployed.
func (o *OrgStore) LatestDeploymentsPerApplication(ctx context.Context, perApplication int) ([]model.Deployment, error) {
	switch {
	case perApplication <= 0:
		perApplication = 5
	case perApplication > 50:
		perApplication = 50
	}
	deployments := make([]model.Deployment, 0)
	const q = `SELECT id, org_id, application_id, host_id, number, kind, rollback_of,
			commit_sha, ref, image_set, log, status, actor, started_at, finished_at
		FROM (
			SELECT ` + deploymentListColumns + `,
				ROW_NUMBER() OVER (PARTITION BY application_id ORDER BY number DESC, host_id) AS rank
			FROM deployments WHERE org_id = $1
		) ranked
		WHERE rank <= $2
		ORDER BY application_id, number DESC, host_id`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, perApplication)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDeployment(rows)
			if err != nil {
				return err
			}
			deployments = append(deployments, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: latest deployments per application: %w", err)
	}
	return deployments, nil
}

// DeploymentByID returns one deployment, its log included.
func (o *OrgStore) DeploymentByID(ctx context.Context, id string) (model.Deployment, error) {
	var d model.Deployment
	const q = `SELECT ` + deploymentColumns + ` FROM deployments WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDeployment(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Deployment{}, fmt.Errorf("store: deployment %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Deployment{}, fmt.Errorf("store: deployment %q: %w", id, err)
	}
	return d, nil
}

// ClaimDeployment moves one queued deployment to running and stamps its start.
// A deployment that is not queued any more is ErrNotFound: somebody else has
// already taken it, which is exactly what the claim is for.
func (o *OrgStore) ClaimDeployment(ctx context.Context, id string) (model.Deployment, error) {
	var d model.Deployment
	const q = `UPDATE deployments SET status = 'running', started_at = $3
		WHERE org_id = $1 AND id = $2 AND status = 'queued' RETURNING ` + deploymentColumns
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDeployment(tx.QueryRow(ctx, q, o.orgID, id, o.st.now()))
		return err
	})
	if notFound(err) {
		return model.Deployment{}, fmt.Errorf("store: claim deployment %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Deployment{}, fmt.Errorf("store: claim deployment %q: %w", id, err)
	}
	return d, nil
}

// FinishDeployment records how a deployment ended. status must be succeeded or
// failed.
func (o *OrgStore) FinishDeployment(ctx context.Context, id string, status model.DeploymentStatus, log, commit string, imageSet map[string]string) (model.Deployment, error) {
	if status != model.DeploymentSucceeded && status != model.DeploymentFailed {
		return model.Deployment{}, fmt.Errorf("store: %q is not how a deployment finishes", status)
	}
	set, err := nullImageSet(imageSet)
	if err != nil {
		return model.Deployment{}, err
	}
	var d model.Deployment
	// A rollback's row is created carrying the image set it is going back
	// to, and a step that fails before it learns a new commit or a new image
	// set must not blank out what a claim, or the row's own creation, already
	// put there -- so an empty commit or an empty image set here falls back
	// to the column's current value instead of overwriting it.
	const q = `UPDATE deployments SET status = $3, log = $4,
			commit_sha = COALESCE(NULLIF($5, ''), commit_sha),
			image_set = COALESCE($6, image_set),
			finished_at = $7
		WHERE org_id = $1 AND id = $2 AND status <> 'succeeded' AND status <> 'failed'
		RETURNING ` + deploymentColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDeployment(tx.QueryRow(ctx, q, o.orgID, id, string(status), log, commit, set, o.st.now()))
		return err
	})
	if notFound(err) {
		return model.Deployment{}, fmt.Errorf("store: finish deployment %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Deployment{}, fmt.Errorf("store: finish deployment %q: %w", id, err)
	}
	return d, nil
}

// QueuedDeploymentsAcrossOrganizations returns every queued deployment of
// every organization, oldest first. It is how the hub's dispatcher finds work
// that a request never handed it: a deploy queued by the management CLI, or
// one left behind by a hub that restarted.
func (a *AcrossStore) QueuedDeploymentsAcrossOrganizations(ctx context.Context) ([]model.Deployment, error) {
	deployments := make([]model.Deployment, 0)
	const q = `SELECT ` + deploymentListColumns + ` FROM deployments WHERE status = 'queued' ORDER BY created_at LIMIT 200`
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDeployment(rows)
			if err != nil {
				return err
			}
			deployments = append(deployments, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: queued deployments: %w", err)
	}
	return deployments, nil
}

// RunningDeploymentsAcrossOrganizations returns every deployment of every
// organization that has been running since before startedBefore. Only one
// thing produces such a row: a hub that stopped while a deployment was in
// flight, whose goroutine waiting for the result went with it. The
// dispatcher reads them so nothing is left running for ever.
func (a *AcrossStore) RunningDeploymentsAcrossOrganizations(ctx context.Context, startedBefore time.Time) ([]model.Deployment, error) {
	deployments := make([]model.Deployment, 0)
	const q = `SELECT ` + deploymentListColumns + ` FROM deployments
		WHERE status = 'running' AND started_at < $1 ORDER BY started_at LIMIT 200`
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, stored(startedBefore))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDeployment(rows)
			if err != nil {
				return err
			}
			deployments = append(deployments, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: running deployments: %w", err)
	}
	return deployments, nil
}

// ApplicationAcrossOrganizations returns one application by id, whatever
// organization holds it. The webhook path carries no organization at all --
// only the application id in its own URL -- so this is how it discovers which
// organization to verify a signature and deploy in, and everything after it is
// scoped again.
func (a *AcrossStore) ApplicationAcrossOrganizations(ctx context.Context, id string) (model.Application, error) {
	var app model.Application
	const q = `SELECT ` + applicationColumns + ` FROM applications WHERE id = $1`
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		app, err = scanApplication(tx.QueryRow(ctx, q, id))
		return err
	})
	if notFound(err) {
		return model.Application{}, fmt.Errorf("store: application %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Application{}, fmt.Errorf("store: application %q: %w", id, err)
	}
	return app, nil
}

// SetHookSecret rolls a new webhook secret for one application, seals it under
// the organization's key and returns it: the one moment it is ever shown.
// Calling it again replaces the secret, which is what rotating one is.
func (o *OrgStore) SetHookSecret(ctx context.Context, applicationID string) (string, error) {
	secret, err := randomHex(16)
	if err != nil {
		return "", err
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, secret)
	if err != nil {
		return "", err
	}
	subject := fmt.Sprintf("store: set hook secret for application %q", applicationID)
	err = o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE applications SET hook_secret = $3, updated_at = $4 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, applicationID, sealed, o.st.now())
		return tag.RowsAffected(), err
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// HookSecret returns one application's webhook secret in clear. It and
// ResolveVariables are the only reads in this package that return a secret;
// the hook's signature is an HMAC keyed by it, which no hash could check.
// An application with no hook is ErrNotFound.
func (o *OrgStore) HookSecret(ctx context.Context, applicationID string) (string, error) {
	var sealed []byte
	const q = `SELECT hook_secret FROM applications WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, applicationID).Scan(&sealed)
	})
	if notFound(err) {
		return "", fmt.Errorf("store: hook secret for application %q: %w", applicationID, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("store: hook secret for application %q: %w", applicationID, err)
	}
	if sealed == nil {
		return "", fmt.Errorf("store: hook secret for application %q: %w", applicationID, ErrNotFound)
	}
	value, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return "", fmt.Errorf("store: hook secret for application %q: %w", applicationID, err)
	}
	return value, nil
}

// encodeImageSet turns a deployment's image set into the JSON the column
// holds. A nil map is the empty object, never SQL NULL: the column is NOT
// NULL and a reader is promised an object.
func encodeImageSet(m map[string]string) ([]byte, error) {
	if m == nil {
		m = map[string]string{}
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("store: encode image set: %w", err)
	}
	return body, nil
}

// nullImageSet is encodeImageSet for FinishDeployment's update, where an empty
// map means "leave the column as it is" rather than "clear it". SQL NULL is
// what COALESCE reads as nothing new, so an empty or nil map becomes that
// instead of the encoded empty object encodeImageSet would produce.
func nullImageSet(m map[string]string) (any, error) {
	if len(m) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("store: encode image set: %w", err)
	}
	return body, nil
}

// decodeImageSet is encodeImageSet's inverse, and never returns nil: a
// deployment's ImageSet is encoded as {} when it is empty, never as null.
func decodeImageSet(raw []byte) (map[string]string, error) {
	m := map[string]string{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("store: decode image set: %w", err)
		}
	}
	return m, nil
}

// scanDeployment reads one row of deploymentColumns or deploymentListColumns
// -- the two share a shape, so one scan serves both.
func scanDeployment(sc scanner) (model.Deployment, error) {
	var d model.Deployment
	var kind, status string
	var rollbackOf *string
	var imageSet []byte
	var startedAt, finishedAt *time.Time
	err := sc.Scan(&d.ID, &d.OrgID, &d.ApplicationID, &d.HostID, &d.Number, &kind, &rollbackOf,
		&d.Commit, &d.Ref, &imageSet, &d.Log, &status, &d.Actor, &startedAt, &finishedAt)
	if err != nil {
		return model.Deployment{}, err
	}
	d.Kind = model.DeploymentKind(kind)
	d.RollbackOf = stringOf(rollbackOf)
	d.Status = model.DeploymentStatus(status)
	d.StartedAt = timeOf(startedAt)
	d.FinishedAt = timeOf(finishedAt)
	set, err := decodeImageSet(imageSet)
	if err != nil {
		return model.Deployment{}, err
	}
	d.ImageSet = set
	return d, nil
}
