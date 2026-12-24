package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// An application's scheduled tasks. The row is what may be run: the hub
// reads the argv out of here and never out of a request, so a caller only
// ever chooses which of these to run.

const taskColumns = `id, org_id, application_id, name, service, argv, schedule, enabled, ` +
	`last_run_at, last_status, last_output, created_at`

// AddApplicationTask stores one task of an application. It validates the
// whole task first: a schedule nothing can parse or an argv that could not be
// a command is refused here rather than discovered by the sweep at three in
// the morning.
func (o *OrgStore) AddApplicationTask(ctx context.Context, t model.ApplicationTask) (model.ApplicationTask, error) {
	if err := t.Validate(); err != nil {
		return model.ApplicationTask{}, fmt.Errorf("store: %w", err)
	}
	id, err := o.freeID(ctx, countTask)
	if err != nil {
		return model.ApplicationTask{}, err
	}
	t.ID, t.OrgID = id, o.orgID
	t.CreatedAt = o.st.now()
	err = o.within(ctx, func(tx pgx.Tx) error {
		var taken int
		const count = `SELECT COUNT(*) FROM application_tasks WHERE org_id = $1 AND application_id = $2 AND name = $3`
		if err := tx.QueryRow(ctx, count, o.orgID, t.ApplicationID, t.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("task %q already exists on this application", t.Name))
		}
		const q = `INSERT INTO application_tasks
			(id, org_id, application_id, name, service, argv, schedule, enabled, last_status, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', $9)`
		_, err := tx.Exec(ctx, q, t.ID, t.OrgID, t.ApplicationID, t.Name, t.Service,
			t.Argv, t.Schedule, t.Enabled, t.CreatedAt)
		return err
	})
	if err != nil {
		return model.ApplicationTask{}, fmt.Errorf("store: add task %q: %w", t.Name, err)
	}
	return t, nil
}

// ListApplicationTasks returns one application's tasks, sorted by name.
func (o *OrgStore) ListApplicationTasks(ctx context.Context, applicationID string) ([]model.ApplicationTask, error) {
	tasks := make([]model.ApplicationTask, 0)
	const q = `SELECT ` + taskColumns + ` FROM application_tasks
		WHERE org_id = $1 AND application_id = $2 ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, applicationID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTask(rows)
			if err != nil {
				return err
			}
			tasks = append(tasks, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list tasks: %w", err)
	}
	return tasks, nil
}

// ListAllApplicationTasks returns every task in the organization, sorted by
// application and then by name. It is what the projects page reads once for
// a whole fleet, instead of asking each application in turn.
func (o *OrgStore) ListAllApplicationTasks(ctx context.Context) ([]model.ApplicationTask, error) {
	tasks := make([]model.ApplicationTask, 0)
	const q = `SELECT ` + taskColumns + ` FROM application_tasks
		WHERE org_id = $1 ORDER BY application_id, name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTask(rows)
			if err != nil {
				return err
			}
			tasks = append(tasks, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list tasks: %w", err)
	}
	return tasks, nil
}

// ApplicationTaskByID returns one task.
func (o *OrgStore) ApplicationTaskByID(ctx context.Context, id string) (model.ApplicationTask, error) {
	var t model.ApplicationTask
	const q = `SELECT ` + taskColumns + ` FROM application_tasks WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = scanTask(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.ApplicationTask{}, fmt.Errorf("store: task %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.ApplicationTask{}, fmt.Errorf("store: task %q: %w", id, err)
	}
	return t, nil
}

// DeleteApplicationTask removes one task.
func (o *OrgStore) DeleteApplicationTask(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete task %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `DELETE FROM application_tasks WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// ClaimApplicationTask moves a task's last_run_at forward to now and returns
// the row, but only while its last run is still the one the caller read.
//
// It is a compare-and-swap and not a plain update on purpose: the sweep that
// finds a task due runs it on a goroutine of its own, and two hubs -- or one
// hub and the next minute's sweep -- must not both start a task that is
// taking longer than its own interval. seenLastRun is the zero time for a
// task that has never run, which matches only a row whose last_run_at is
// still null.
func (o *OrgStore) ClaimApplicationTask(ctx context.Context, id string, seenLastRun, now time.Time) (model.ApplicationTask, error) {
	var seen *time.Time
	if !seenLastRun.IsZero() {
		seen = &seenLastRun
	}
	var claimed model.ApplicationTask
	const q = `UPDATE application_tasks SET last_run_at = $4
		WHERE org_id = $1 AND id = $2 AND enabled AND last_run_at IS NOT DISTINCT FROM $3
		RETURNING ` + taskColumns
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		claimed, err = scanTask(tx.QueryRow(ctx, q, o.orgID, id, seen, now))
		return err
	})
	if notFound(err) {
		return model.ApplicationTask{}, fmt.Errorf("store: claim task %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.ApplicationTask{}, fmt.Errorf("store: claim task %q: %w", id, err)
	}
	return claimed, nil
}

// FinishApplicationTask records how a run ended and what it printed. A task deleted while it was
// running matches nothing, which is not an error worth returning: the run
// still happened and its event still says so.
func (o *OrgStore) FinishApplicationTask(ctx context.Context, id string, status model.TaskStatus, output string) error {
	return o.within(ctx, func(tx pgx.Tx) error {
		const q = `UPDATE application_tasks SET last_status = $3, last_output = $4 WHERE org_id = $1 AND id = $2`
		_, err := tx.Exec(ctx, q, o.orgID, id, string(status), output)
		if err != nil {
			return fmt.Errorf("store: finish task %q: %w", id, err)
		}
		return nil
	})
}

// EnabledApplicationTasksAcrossOrganizations returns every enabled task of
// every organization. It is how the hub's sweep finds what is due, the same
// shape the cleanup scheduler's own read has.
func (a *AcrossStore) EnabledApplicationTasksAcrossOrganizations(ctx context.Context) ([]model.ApplicationTask, error) {
	tasks := make([]model.ApplicationTask, 0)
	const q = `SELECT ` + taskColumns + ` FROM application_tasks WHERE enabled ORDER BY created_at`
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTask(rows)
			if err != nil {
				return err
			}
			tasks = append(tasks, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: enabled tasks: %w", err)
	}
	return tasks, nil
}

// scanTask reads one row of taskColumns. last_run_at is null until a task has
// run, which the model carries as the zero time.
func scanTask(sc scanner) (model.ApplicationTask, error) {
	var t model.ApplicationTask
	var lastRun *time.Time
	var status string
	err := sc.Scan(&t.ID, &t.OrgID, &t.ApplicationID, &t.Name, &t.Service, &t.Argv,
		&t.Schedule, &t.Enabled, &lastRun, &status, &t.LastOutput, &t.CreatedAt)
	if err != nil {
		return model.ApplicationTask{}, err
	}
	if lastRun != nil {
		t.LastRunAt = *lastRun
	}
	t.LastStatus = model.TaskStatus(status)
	if t.Argv == nil {
		t.Argv = []string{}
	}
	return t, nil
}
