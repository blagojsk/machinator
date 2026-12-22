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

// Runbooks and their runs. The plan is a row with its steps as JSONB; a run
// is a row that carries who asked, who allowed it, and what each step it
// executed had to say.
//
// pending_approval is the queue as well as the state: ApproveRunbookRun only
// records the approval, and ClaimRunbookRun is what moves a run to running --
// so the hub that owns the command channel is always the one that executes,
// whether the approval came through it or through the management CLI.

const runbookColumns = `id, org_id, name, description, steps, created_by, created_at, updated_at`

const runbookRunColumns = `id, org_id, runbook_id, status, requested_by, approved_by,
	current_step, results, created_at, started_at, finished_at`

const countRunbook = `SELECT COUNT(*) FROM runbooks WHERE id = $1`

const countRunbookRun = `SELECT COUNT(*) FROM runbook_runs WHERE id = $1`

// ErrRunbookInFlight is returned when a plan is changed or removed while a
// run of it is still waiting for a person or being carried out.
//
// **What a person approved is what runs.** A run names its plan rather than
// carrying a copy of it, so a plan edited between the request and the last
// step would change what a person allowed -- and a plan deleted out from
// under a waiting run would take the run, and the alert that says somebody
// has to look at it, with it. Freezing the plan while a run of it is
// outstanding is what makes both impossible; decide the run first, and the
// plan is editable again.
var ErrRunbookInFlight = errors.New("a run of this runbook is waiting or in flight")

// outstandingRuns counts the runs of one runbook that have not been decided
// and finished: those waiting for a person, and those a hub is carrying out.
const outstandingRuns = `SELECT COUNT(*) FROM runbook_runs
	WHERE org_id = $1 AND runbook_id = $2 AND status IN ('pending_approval', 'running')`

// refuseInFlight is update's and delete's shared guard, run inside their own
// transaction so a run claimed between the check and the write cannot slip
// past it.
func refuseInFlight(ctx context.Context, tx pgx.Tx, orgID, runbookID string) error {
	var n int
	if err := tx.QueryRow(ctx, outstandingRuns, orgID, runbookID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrRunbookInFlight
	}
	return nil
}

// AddRunbook stores one plan. It validates the whole runbook first: a step
// naming an operation that does not exist is refused here rather than
// discovered halfway through a run.
func (o *OrgStore) AddRunbook(ctx context.Context, r model.Runbook) (model.Runbook, error) {
	if err := r.Validate(); err != nil {
		return model.Runbook{}, fmt.Errorf("store: %w", err)
	}
	steps, err := encodeSteps(r.Steps)
	if err != nil {
		return model.Runbook{}, err
	}
	id, err := o.freeID(ctx, countRunbook)
	if err != nil {
		return model.Runbook{}, err
	}
	r.ID, r.OrgID = id, o.orgID
	r.CreatedAt = o.st.now()
	r.UpdatedAt = r.CreatedAt
	err = o.within(ctx, func(tx pgx.Tx) error {
		const q = `INSERT INTO runbooks (id, org_id, name, description, steps, created_by, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
		_, err := tx.Exec(ctx, q, r.ID, r.OrgID, r.Name, r.Description, steps, r.CreatedBy, r.CreatedAt, r.UpdatedAt)
		return err
	})
	if err != nil {
		return model.Runbook{}, fmt.Errorf("store: add runbook %q: %w", r.Name,
			nameTaken(err, "runbook %q already exists", r.Name))
	}
	return r, nil
}

// UpdateRunbook replaces one runbook's name, description and steps whole.
func (o *OrgStore) UpdateRunbook(ctx context.Context, r model.Runbook) (model.Runbook, error) {
	if err := r.Validate(); err != nil {
		return model.Runbook{}, fmt.Errorf("store: %w", err)
	}
	steps, err := encodeSteps(r.Steps)
	if err != nil {
		return model.Runbook{}, err
	}
	var updated model.Runbook
	const q = `UPDATE runbooks SET name = $3, description = $4, steps = $5, updated_at = $6
		WHERE org_id = $1 AND id = $2 RETURNING ` + runbookColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		if err := refuseInFlight(ctx, tx, o.orgID, r.ID); err != nil {
			return err
		}
		var err error
		updated, err = scanRunbook(tx.QueryRow(ctx, q, o.orgID, r.ID, r.Name, r.Description, steps, o.st.now()))
		return err
	})
	if notFound(err) {
		return model.Runbook{}, fmt.Errorf("store: runbook %q: %w", r.ID, ErrNotFound)
	}
	if err != nil {
		return model.Runbook{}, fmt.Errorf("store: update runbook %q: %w", r.ID,
			nameTaken(err, "runbook %q already exists", r.Name))
	}
	return updated, nil
}

// ListRunbooks returns the organization's runbooks, sorted by name.
func (o *OrgStore) ListRunbooks(ctx context.Context) ([]model.Runbook, error) {
	runbooks := make([]model.Runbook, 0)
	const q = `SELECT ` + runbookColumns + ` FROM runbooks WHERE org_id = $1 ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRunbook(rows)
			if err != nil {
				return err
			}
			runbooks = append(runbooks, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list runbooks: %w", err)
	}
	return runbooks, nil
}

// RunbookByID returns one runbook. A runbook another organization holds is
// ErrNotFound, exactly as everything else scoped this way is.
func (o *OrgStore) RunbookByID(ctx context.Context, id string) (model.Runbook, error) {
	return o.runbookBy(ctx, `id`, id)
}

// RunbookByName returns one runbook by the name it was created with, which is
// unique inside one organization.
func (o *OrgStore) RunbookByName(ctx context.Context, name string) (model.Runbook, error) {
	return o.runbookBy(ctx, `name`, name)
}

func (o *OrgStore) runbookBy(ctx context.Context, column, value string) (model.Runbook, error) {
	var r model.Runbook
	// column is one of two literals this file chooses between, never a
	// caller's string: nothing outside this package can reach it.
	q := `SELECT ` + runbookColumns + ` FROM runbooks WHERE org_id = $1 AND ` + column + ` = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		r, err = scanRunbook(tx.QueryRow(ctx, q, o.orgID, value))
		return err
	})
	if notFound(err) {
		return model.Runbook{}, fmt.Errorf("store: runbook %q: %w", value, ErrNotFound)
	}
	if err != nil {
		return model.Runbook{}, fmt.Errorf("store: runbook %q: %w", value, err)
	}
	return r, nil
}

// DeleteRunbook removes one runbook and, with it, the record of its runs. A
// runbook with a run still waiting or in flight is ErrRunbookInFlight: see
// ErrRunbookInFlight for why the plan is frozen until every run of it has
// been decided.
func (o *OrgStore) DeleteRunbook(ctx context.Context, id string) error {
	return o.affecting(ctx, fmt.Sprintf("store: delete runbook %q", id), func(tx pgx.Tx) (int64, error) {
		if err := refuseInFlight(ctx, tx, o.orgID, id); err != nil {
			return 0, err
		}
		const q = `DELETE FROM runbooks WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// AddRunbookRun records one asked-for run. Every run starts pending_approval:
// a run nobody has to allow is approved by the same call that asked for it,
// which is what approvedBy carries.
func (o *OrgStore) AddRunbookRun(ctx context.Context, runbookID, requestedBy, approvedBy string) (model.RunbookRun, error) {
	id, err := o.freeID(ctx, countRunbookRun)
	if err != nil {
		return model.RunbookRun{}, err
	}
	var run model.RunbookRun
	const q = `INSERT INTO runbook_runs
		(id, org_id, runbook_id, status, requested_by, approved_by, current_step, results, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, 0, '[]'::jsonb, $7) RETURNING ` + runbookRunColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		var err error
		run, err = scanRunbookRun(tx.QueryRow(ctx, q, id, o.orgID, runbookID,
			string(model.RunPendingApproval), requestedBy, approvedBy, o.st.now()))
		return err
	})
	if err != nil {
		return model.RunbookRun{}, fmt.Errorf("store: add run of runbook %q: %w", runbookID, err)
	}
	return run, nil
}

// ListRunbookRuns returns runs, newest first. runbookID empty is every run in
// the organization, which is what the dashboard's history and
// GET /api/runbook-runs both read.
func (o *OrgStore) ListRunbookRuns(ctx context.Context, runbookID string, limit int) ([]model.RunbookRun, error) {
	switch {
	case limit <= 0:
		limit = 100
	case limit > 500:
		limit = 500
	}
	runs := make([]model.RunbookRun, 0)
	const q = `SELECT ` + runbookRunColumns + ` FROM runbook_runs
		WHERE org_id = $1 AND ($2 = '' OR runbook_id = $2) ORDER BY created_at DESC, id LIMIT $3`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, runbookID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			run, err := scanRunbookRun(rows)
			if err != nil {
				return err
			}
			runs = append(runs, run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list runbook runs: %w", err)
	}
	return runs, nil
}

// RunbookRunByID returns one run.
func (o *OrgStore) RunbookRunByID(ctx context.Context, id string) (model.RunbookRun, error) {
	var run model.RunbookRun
	const q = `SELECT ` + runbookRunColumns + ` FROM runbook_runs WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		run, err = scanRunbookRun(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.RunbookRun{}, fmt.Errorf("store: runbook run %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.RunbookRun{}, fmt.Errorf("store: runbook run %q: %w", id, err)
	}
	return run, nil
}

// ListPendingRunbookRuns returns every run still waiting for a person,
// oldest first. The dashboard reads it on its own rather than filtering the
// recent history it also shows: a run nobody has decided is exactly the one a
// page of newest runs would eventually push off the end.
func (o *OrgStore) ListPendingRunbookRuns(ctx context.Context) ([]model.RunbookRun, error) {
	runs := make([]model.RunbookRun, 0)
	const q = `SELECT ` + runbookRunColumns + ` FROM runbook_runs
		WHERE org_id = $1 AND status = 'pending_approval' AND approved_by = ''
		ORDER BY created_at, id LIMIT 200`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			run, err := scanRunbookRun(rows)
			if err != nil {
				return err
			}
			runs = append(runs, run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list pending runbook runs: %w", err)
	}
	return runs, nil
}

// CountPendingRunbookRuns is how many runs are waiting for a person. The
// dashboard's nav badge reads it on every page, which is why it is a count
// and not a listing.
func (o *OrgStore) CountPendingRunbookRuns(ctx context.Context) (int, error) {
	var n int
	const q = `SELECT COUNT(*) FROM runbook_runs
		WHERE org_id = $1 AND status = 'pending_approval' AND approved_by = ''`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count pending runbook runs: %w", err)
	}
	return n, nil
}

// ApproveRunbookRun records who allowed a run. A run that is not waiting for
// approval any more -- already approved, already rejected, already running --
// is ErrNotFound, which is what keeps two approvals from being two runs.
func (o *OrgStore) ApproveRunbookRun(ctx context.Context, id, approvedBy string) (model.RunbookRun, error) {
	const q = `UPDATE runbook_runs SET approved_by = $3
		WHERE org_id = $1 AND id = $2 AND status = 'pending_approval' AND approved_by = ''
		RETURNING ` + runbookRunColumns
	return o.updateRun(ctx, "approve", id, q, approvedBy)
}

// RejectRunbookRun ends a run nobody allowed. It is only ever a run still
// waiting: a run already approved is on its way to a host.
func (o *OrgStore) RejectRunbookRun(ctx context.Context, id, rejectedBy string) (model.RunbookRun, error) {
	const q = `UPDATE runbook_runs SET status = 'rejected', approved_by = $3, finished_at = $4
		WHERE org_id = $1 AND id = $2 AND status = 'pending_approval' AND approved_by = ''
		RETURNING ` + runbookRunColumns
	return o.updateRun(ctx, "reject", id, q, rejectedBy, o.st.now())
}

// ClaimRunbookRun moves one approved run to running and stamps its start. A
// run another hub -- or another sweep of this one -- has already taken is
// ErrNotFound, which is the whole point of claiming it.
func (o *OrgStore) ClaimRunbookRun(ctx context.Context, id string) (model.RunbookRun, error) {
	const q = `UPDATE runbook_runs SET status = 'running', started_at = $3
		WHERE org_id = $1 AND id = $2 AND status = 'pending_approval' AND approved_by <> ''
		RETURNING ` + runbookRunColumns
	return o.updateRun(ctx, "claim", id, q, o.st.now())
}

// AppendRunbookRunResult adds one executed step's result and moves the run's
// current step forward. The append is done in SQL rather than by reading the
// column and writing it back, so a result is never lost to a read the
// database has already moved past.
func (o *OrgStore) AppendRunbookRunResult(ctx context.Context, id string, result model.RunbookStepResult) (model.RunbookRun, error) {
	encoded, err := json.Marshal(result)
	if err != nil {
		return model.RunbookRun{}, fmt.Errorf("store: encode step result: %w", err)
	}
	const q = `UPDATE runbook_runs SET results = results || $3::jsonb, current_step = current_step + 1
		WHERE org_id = $1 AND id = $2 AND status = 'running' RETURNING ` + runbookRunColumns
	return o.updateRun(ctx, "append result to", id, q, encoded)
}

// FinishRunbookRun records how a run ended. status must be succeeded or
// failed; a run that has already ended is ErrNotFound, so the startup sweep
// and a run's own goroutine can both reach one without either overwriting the
// other's outcome.
func (o *OrgStore) FinishRunbookRun(ctx context.Context, id string, status model.RunStatus) (model.RunbookRun, error) {
	if status != model.RunSucceeded && status != model.RunFailed {
		return model.RunbookRun{}, fmt.Errorf("store: %q is not how a run finishes", status)
	}
	const q = `UPDATE runbook_runs SET status = $3, finished_at = $4
		WHERE org_id = $1 AND id = $2 AND status = 'running' RETURNING ` + runbookRunColumns
	return o.updateRun(ctx, "finish", id, q, string(status), o.st.now())
}

// updateRun runs one of the guarded updates above and turns "matched nothing"
// into ErrNotFound. Every one of them is a compare-and-swap on the status, so
// there is one place that says what a lost race looks like.
func (o *OrgStore) updateRun(ctx context.Context, what, id, q string, args ...any) (model.RunbookRun, error) {
	var run model.RunbookRun
	params := append([]any{o.orgID, id}, args...)
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		run, err = scanRunbookRun(tx.QueryRow(ctx, q, params...))
		return err
	})
	if notFound(err) {
		return model.RunbookRun{}, fmt.Errorf("store: %s runbook run %q: %w", what, id, ErrNotFound)
	}
	if err != nil {
		return model.RunbookRun{}, fmt.Errorf("store: %s runbook run %q: %w", what, id, err)
	}
	return run, nil
}

// ApprovedRunbookRunsAcrossOrganizations returns every run a person has
// allowed that no hub has claimed yet, oldest first. It is how the hub's
// dispatcher finds a run approved from the management CLI, and one an
// approval left behind while the hub was down.
func (a *AcrossStore) ApprovedRunbookRunsAcrossOrganizations(ctx context.Context) ([]model.RunbookRun, error) {
	const q = `SELECT ` + runbookRunColumns + ` FROM runbook_runs
		WHERE status = 'pending_approval' AND approved_by <> '' ORDER BY created_at LIMIT 200`
	return a.runsAcross(ctx, "approved runbook runs", q)
}

// RunningRunbookRunsAcrossOrganizations returns a batch of the runs left
// running, oldest first. Only one thing produces such a row: a hub that
// stopped mid-run, whose goroutine went with it. The startup sweep reads
// them so nothing is left running for ever, and calls this again until it
// comes back empty -- the batch is bounded and the sweep is not.
func (a *AcrossStore) RunningRunbookRunsAcrossOrganizations(ctx context.Context) ([]model.RunbookRun, error) {
	const q = `SELECT ` + runbookRunColumns + ` FROM runbook_runs
		WHERE status = 'running' ORDER BY started_at LIMIT 200`
	return a.runsAcross(ctx, "running runbook runs", q)
}

func (a *AcrossStore) runsAcross(ctx context.Context, what, q string) ([]model.RunbookRun, error) {
	runs := make([]model.RunbookRun, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			run, err := scanRunbookRun(rows)
			if err != nil {
				return err
			}
			runs = append(runs, run)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", what, err)
	}
	return runs, nil
}

// encodeSteps turns a plan's steps into the JSON array the column holds.
func encodeSteps(steps []model.RunbookStep) ([]byte, error) {
	if steps == nil {
		steps = []model.RunbookStep{}
	}
	body, err := json.Marshal(steps)
	if err != nil {
		return nil, fmt.Errorf("store: encode runbook steps: %w", err)
	}
	return body, nil
}

// decodeSteps is encodeSteps' inverse, and never returns nil: a runbook's
// steps are encoded as [] when there are none, never as null.
func decodeSteps(raw []byte) ([]model.RunbookStep, error) {
	steps := []model.RunbookStep{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &steps); err != nil {
			return nil, fmt.Errorf("store: decode runbook steps: %w", err)
		}
	}
	return steps, nil
}

// decodeResults reads a run's results, and never returns nil for the same
// reason decodeSteps does not.
func decodeResults(raw []byte) ([]model.RunbookStepResult, error) {
	results := []model.RunbookStepResult{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &results); err != nil {
			return nil, fmt.Errorf("store: decode runbook run results: %w", err)
		}
	}
	return results, nil
}

func scanRunbook(sc scanner) (model.Runbook, error) {
	var r model.Runbook
	var steps []byte
	if err := sc.Scan(&r.ID, &r.OrgID, &r.Name, &r.Description, &steps, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return model.Runbook{}, err
	}
	decoded, err := decodeSteps(steps)
	if err != nil {
		return model.Runbook{}, err
	}
	r.Steps = decoded
	return r, nil
}

func scanRunbookRun(sc scanner) (model.RunbookRun, error) {
	var run model.RunbookRun
	var status string
	var results []byte
	var startedAt, finishedAt *time.Time
	err := sc.Scan(&run.ID, &run.OrgID, &run.RunbookID, &status, &run.RequestedBy, &run.ApprovedBy,
		&run.CurrentStep, &results, &run.CreatedAt, &startedAt, &finishedAt)
	if err != nil {
		return model.RunbookRun{}, err
	}
	run.Status = model.RunStatus(status)
	run.StartedAt = timeOf(startedAt)
	run.FinishedAt = timeOf(finishedAt)
	decoded, err := decodeResults(results)
	if err != nil {
		return model.RunbookRun{}, err
	}
	run.Results = decoded
	return run, nil
}
