package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/blagojsk/machinator/internal/model"
)

// The refusals that keep a preview what it was created as. Both are enforced by the store so that every caller,
// the management CLI included, gets them.
var (
	// ErrIsPreview is the refusal of a write to an application a preview owns: it is changed through its base.
	ErrIsPreview = errors.New("a preview is changed through its base application")
	// ErrHasPreviews is the refusal of a rename that would orphan a live preview's stack.
	ErrHasPreviews = errors.New("the application still has previews")
	// ErrPreviewLimit is the refusal of a preview that would be one more than the application is allowed.
	ErrPreviewLimit = errors.New("the application already has its maximum number of previews")
	// ErrNameTaken is the refusal of a name that is already held where it has to be unique.
	ErrNameTaken = errors.New("the name is taken")
)

// nameTakenError carries the sentence a write answers with and matches ErrNameTaken.
type nameTakenError struct{ msg string }

func (e nameTakenError) Error() string        { return e.msg }
func (e nameTakenError) Is(target error) bool { return target == ErrNameTaken }

// nameTaken replaces err with sentence when err is a unique constraint on a name refusing the write. Such a
// constraint is named <table>_<columns>_name_key, or _slug_key; a collision on any other is not the caller's.
func nameTaken(err error, sentence string, name string) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" &&
		(strings.HasSuffix(pg.ConstraintName, "_name_key") || strings.HasSuffix(pg.ConstraintName, "_slug_key")) {
		return nameTakenError{msg: fmt.Sprintf(sentence, name)}
	}
	return err
}

const countPreview = `SELECT COUNT(*) FROM previews WHERE id = $1`

// deletePreviewsUnder deletes what a removal of applications would leave a preview pointing at: every preview of one
// of them or held by one of them, and the applications that held a preview of one of them, which may be in another
// environment, with their tags and variables. column is a column of applications, a literal of the callers, and the
// applications are those that hold id in it.
func deletePreviewsUnder(ctx context.Context, tx pgx.Tx, orgID, column, id string) error {
	under := `(SELECT id FROM applications WHERE org_id = $1 AND ` + column + ` = $2)`
	rows, err := tx.Query(ctx, `SELECT application_id FROM previews
		WHERE org_id = $1 AND application_id IS NOT NULL AND base_application_id IN `+under, orgID, id)
	if err != nil {
		return err
	}
	held, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM previews WHERE org_id = $1
		AND (base_application_id IN `+under+` OR application_id IN `+under+`)`, orgID, id); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM tags WHERE org_id = $1 AND kind = 'application' AND target_id = ANY ($2)`,
		`DELETE FROM variables WHERE org_id = $1 AND scope = 'application' AND scope_id = ANY ($2)`,
		`DELETE FROM applications WHERE org_id = $1 AND id = ANY ($2)`,
	} {
		if _, err := tx.Exec(ctx, q, orgID, held); err != nil {
			return err
		}
	}
	return nil
}

// previewColumns and previewFrom are every preview read's projection: the preview, its base application (for the
// project and the name), its own application (for the name) and the base's settings (for the age limit).
const previewColumns = `pv.id, pv.org_id, b.project_id, pv.base_application_id, COALESCE(pv.application_id, ''), ` +
	`COALESCE(a.name, ''), b.name, pv.kind, pv.repository, pv.number, pv.label, pv.ref, pv.commit_sha, pv.status, ` +
	`pv.removal_reason, pv.attempts, pv.last_error, pv.claimed_at, pv.downed_at, pv.deployed_at, pv.created_at, ` +
	`COALESCE(s.max_age_days, 14)`

const previewFrom = ` FROM previews pv JOIN applications b ON b.id = pv.base_application_id` +
	` LEFT JOIN applications a ON a.id = pv.application_id` +
	` LEFT JOIN preview_settings s ON s.application_id = pv.base_application_id`

// scanPreview reads one row of previewColumns. The name is the application's, or what the name would be for a kept
// pull request preview that has none.
func scanPreview(sc scanner) (model.Preview, error) {
	var p model.Preview
	var appName, baseName, kind, status, reason string
	var number int64
	var deployed *time.Time
	var maxAge int
	err := sc.Scan(&p.ID, &p.OrgID, &p.ProjectID, &p.BaseApplicationID, &p.ApplicationID, &appName, &baseName,
		&kind, &p.Repository, &number, &p.Label, &p.Ref, &p.Commit, &status, &reason, &p.Attempts, &p.LastError,
		&p.ClaimedAt, &p.DownedAt, &deployed, &p.CreatedAt, &maxAge)
	if err != nil {
		return model.Preview{}, err
	}
	p.Kind, p.Status = model.PreviewKind(kind), model.PreviewStatus(status)
	p.RemovalReason = model.PreviewRemovalReason(reason)
	p.Number = int(number)
	p.DeployedAt = timeOf(deployed)
	p.Name = appName
	if p.Name == "" {
		p.Name, _ = model.PreviewName(baseName, p.Kind, p.Number, p.Label)
	}
	last := p.CreatedAt
	if !p.DeployedAt.IsZero() {
		last = p.DeployedAt
	}
	p.ExpiresAt = last.AddDate(0, 0, maxAge)
	return p, nil
}

// PreviewFilter narrows a list of previews; an empty field is no filter. The project, the environment and the
// application are the base application's.
type PreviewFilter struct {
	ProjectID         string
	EnvironmentID     string
	BaseApplicationID string
}

// previewsWhere reads previews through any querier, so a transaction reads what it wrote.
func previewsWhere(ctx context.Context, q querier, where string, args ...any) ([]model.Preview, error) {
	const order = ` ORDER BY pv.created_at, pv.id`
	rows, err := q.Query(ctx, `SELECT `+previewColumns+previewFrom+` WHERE `+where+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Preview, 0)
	for rows.Next() {
		p, err := scanPreview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// onePreview is previewsWhere for a query that matches at most one row.
func onePreview(ctx context.Context, q querier, where string, args ...any) (model.Preview, error) {
	rows, err := previewsWhere(ctx, q, where, args...)
	if err != nil {
		return model.Preview{}, err
	}
	if len(rows) == 0 {
		return model.Preview{}, pgx.ErrNoRows
	}
	return rows[0], nil
}

// Previews returns the organization's previews, oldest first, narrowed by the filter.
func (o *OrgStore) Previews(ctx context.Context, f PreviewFilter) ([]model.Preview, error) {
	var out []model.Preview
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = previewsWhere(ctx, tx, `pv.org_id = $1 AND ($2 = '' OR b.project_id = $2)`+
			` AND ($3 = '' OR b.environment_id = $3) AND ($4 = '' OR pv.base_application_id = $4)`,
			o.orgID, f.ProjectID, f.EnvironmentID, f.BaseApplicationID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list previews: %w", err)
	}
	return out, nil
}

// onePreviewOf reads the one preview a where clause names, as ErrNotFound when there is none.
func (o *OrgStore) onePreviewOf(ctx context.Context, subject, where string, args ...any) (model.Preview, error) {
	var p model.Preview
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		p, err = onePreview(ctx, tx, `pv.org_id = $1 AND `+where, append([]any{o.orgID}, args...)...)
		return err
	})
	if notFound(err) {
		return model.Preview{}, fmt.Errorf("store: preview %s: %w", subject, ErrNotFound)
	}
	if err != nil {
		return model.Preview{}, fmt.Errorf("store: preview %s: %w", subject, err)
	}
	return p, nil
}

// PreviewByID returns one preview.
func (o *OrgStore) PreviewByID(ctx context.Context, id string) (model.Preview, error) {
	return o.onePreviewOf(ctx, id, `pv.id = $2`, id)
}

// PreviewByApplication returns the preview whose own application this is.
func (o *OrgStore) PreviewByApplication(ctx context.Context, applicationID string) (model.Preview, error) {
	return o.onePreviewOf(ctx, applicationID, `pv.application_id = $2`, applicationID)
}

// PreviewForPullRequest returns a base application's pull request preview for a repository's pull request, by the
// repository the row was created from and whatever the application's source says by now.
func (o *OrgStore) PreviewForPullRequest(ctx context.Context, baseID, repository string,
	number int) (model.Preview, error) {
	return o.onePreviewOf(ctx, repository, `pv.base_application_id = $2 AND pv.kind = 'pull_request'`+
		` AND pv.repository = $3 AND pv.number = $4`, baseID, repository, int64(number))
}

// PullRequestPreviews returns every base application's pull request preview for one pull request.
func (o *OrgStore) PullRequestPreviews(ctx context.Context, repository string, number int) ([]model.Preview, error) {
	var out []model.Preview
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = previewsWhere(ctx, tx, `pv.org_id = $1 AND pv.kind = 'pull_request'`+
			` AND pv.repository = $2 AND pv.number = $3`, o.orgID, repository, int64(number))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: pull request previews: %w", err)
	}
	return out, nil
}

// PreviewsOnHost returns the live previews whose application runs on the host.
func (o *OrgStore) PreviewsOnHost(ctx context.Context, hostID string) ([]model.Preview, error) {
	var out []model.Preview
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = previewsWhere(ctx, tx, `pv.org_id = $1 AND pv.status IN ('active', 'removing') AND $2 = ANY(a.hosts)`,
			o.orgID, hostID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: previews on host: %w", err)
	}
	return out, nil
}

// CountLivePreviews returns how many of a base application's previews are active or removing.
func (o *OrgStore) CountLivePreviews(ctx context.Context, baseApplicationID string) (int, error) {
	var n int
	err := o.within(ctx, func(tx pgx.Tx) error {
		return countLive(ctx, tx, o.orgID, baseApplicationID, &n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count previews: %w", err)
	}
	return n, nil
}

func countLive(ctx context.Context, tx pgx.Tx, orgID, baseID string, n *int) error {
	return tx.QueryRow(ctx, `SELECT COUNT(*) FROM previews WHERE org_id = $1 AND base_application_id = $2`+
		` AND status IN ('active', 'removing')`, orgID, baseID).Scan(n)
}

const previewSettingsColumns = `application_id, enabled, host_id, max_count, max_age_days, cpus, memory, polled_at, ` +
	`poll_error, created_at, updated_at`

func scanPreviewSettings(sc scanner) (model.PreviewSettings, error) {
	var s model.PreviewSettings
	var memory int64
	var polled *time.Time
	err := sc.Scan(&s.ApplicationID, &s.Enabled, &s.HostID, &s.MaxCount, &s.MaxAgeDays, &s.CPUs, &memory, &polled,
		&s.PollError, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return model.PreviewSettings{}, err
	}
	s.Memory = uint64(memory)
	s.PolledAt = timeOf(polled)
	return s, nil
}

// PreviewSettings returns an application's preview settings, or the defaults, disabled, when it has no row.
func (o *OrgStore) PreviewSettings(ctx context.Context, applicationID string) (model.PreviewSettings, error) {
	s := model.DefaultPreviewSettings()
	s.ApplicationID = applicationID
	err := o.within(ctx, func(tx pgx.Tx) error {
		got, err := scanPreviewSettings(tx.QueryRow(ctx, `SELECT `+previewSettingsColumns+
			` FROM preview_settings WHERE org_id = $1 AND application_id = $2`, o.orgID, applicationID))
		if notFound(err) {
			return nil
		}
		s = got
		return err
	})
	if err != nil {
		return model.PreviewSettings{}, fmt.Errorf("store: preview settings of %q: %w", applicationID, err)
	}
	return s, nil
}

// AllPreviewSettings returns every settings row of the organization: the applications that were ever given any.
func (o *OrgStore) AllPreviewSettings(ctx context.Context) ([]model.PreviewSettings, error) {
	out := []model.PreviewSettings{}
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+previewSettingsColumns+` FROM preview_settings WHERE org_id = $1`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			one, err := scanPreviewSettings(rows)
			if err != nil {
				return err
			}
			out = append(out, one)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: preview settings: %w", err)
	}
	return out, nil
}

// SetPreviewSettings writes the settings of s.ApplicationID, creating the row on first use, and returns them as
// stored. The poll's own columns are not touched.
func (o *OrgStore) SetPreviewSettings(ctx context.Context, s model.PreviewSettings) (model.PreviewSettings, error) {
	if err := s.Validate(); err != nil {
		return model.PreviewSettings{}, fmt.Errorf("store: %w", err)
	}
	const q = `INSERT INTO preview_settings
		(org_id, application_id, enabled, host_id, max_count, max_age_days, cpus, memory, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)
		ON CONFLICT (application_id) DO UPDATE SET enabled = EXCLUDED.enabled, host_id = EXCLUDED.host_id,
			max_count = EXCLUDED.max_count, max_age_days = EXCLUDED.max_age_days, cpus = EXCLUDED.cpus,
			memory = EXCLUDED.memory, updated_at = EXCLUDED.updated_at
		RETURNING ` + previewSettingsColumns
	var out model.PreviewSettings
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = scanPreviewSettings(tx.QueryRow(ctx, q, o.orgID, s.ApplicationID, s.Enabled, s.HostID,
			s.MaxCount, s.MaxAgeDays, s.CPUs, int64(s.Memory), o.st.now()))
		return err
	})
	if err != nil {
		return model.PreviewSettings{}, fmt.Errorf("store: set preview settings of %q: %w", s.ApplicationID, err)
	}
	return out, nil
}

// SetPreviewPoll records what the last poll that covered an application's settings found: when, and why it failed,
// or the empty string.
func (o *OrgStore) SetPreviewPoll(ctx context.Context, applicationID string, at time.Time, pollError string) error {
	return o.affecting(ctx, "store: preview poll", func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `UPDATE preview_settings SET polled_at = $3, poll_error = $4
			WHERE org_id = $1 AND application_id = $2`, o.orgID, applicationID, stored(at), pollError)
		return tag.RowsAffected(), err
	})
}

// NewPreview is what CreatePreview writes: the preview's application, ready but for its id, and the preview's own
// identity and limit.
type NewPreview struct {
	// Application is the preview's application: its name, project, environment, kind, source, hosts, git source,
	// base directory, registry and settings.
	Application       model.Application
	BaseApplicationID string
	Kind              model.PreviewKind
	// Repository is "owner/name" for a pull request preview and "" for a branch preview.
	Repository string
	Number     int
	Label      string
	Ref        string
	Commit     string
	// MaxCount is the most live previews the base application may hold, this one counted.
	MaxCount int
	// Revive says that a dismissed or expired row of the same key is to be made active again with this application.
	Revive bool
}

// CreatePreview writes a preview and its application in one transaction and returns the preview and whether it
// created or revived one. A row it writes records that a deploy is owed, in claimed_at. A row that already exists is
// returned as it is, with false, and nothing is written: two callers creating one pull request's preview leave one
// row, because the base application's row is locked for the whole of the check and the write. A name the
// environment already holds is ErrNameTaken, and a count at the limit is ErrPreviewLimit.
func (o *OrgStore) CreatePreview(ctx context.Context, n NewPreview) (model.Preview, bool, error) {
	app, err := o.newApplication(ctx, n.Application)
	if err != nil {
		return model.Preview{}, false, err
	}
	id, err := o.freeID(ctx, countPreview)
	if err != nil {
		return model.Preview{}, false, err
	}
	var out model.Preview
	var created bool
	err = o.within(ctx, func(tx pgx.Tx) error {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM applications WHERE org_id = $1 AND id = $2 FOR UPDATE`,
			o.orgID, n.BaseApplicationID).Scan(&locked); err != nil {
			return err
		}
		const key = `pv.org_id = $1 AND pv.base_application_id = $2 AND pv.kind = $3 AND pv.repository = $4` +
			` AND pv.number = $5 AND pv.label = $6`
		args := []any{o.orgID, n.BaseApplicationID, string(n.Kind), n.Repository, int64(n.Number), n.Label}
		existing, err := onePreview(ctx, tx, key, args...)
		switch {
		case err == nil:
			idle := existing.Status == model.PreviewDismissed || existing.Status == model.PreviewExpired
			if !idle || !n.Revive {
				out = existing
				return nil
			}
		case !notFound(err):
			return err
		}
		var live int
		if err := countLive(ctx, tx, o.orgID, n.BaseApplicationID, &live); err != nil {
			return err
		}
		if live >= n.MaxCount {
			return ErrPreviewLimit
		}
		if err := insertApplication(ctx, tx, app); err != nil {
			var taken nameTakenError
			if errors.As(err, &taken) {
				return taken
			}
			return err
		}
		now := o.st.now()
		if existing.ID != "" {
			_, err = tx.Exec(ctx, `UPDATE previews SET application_id = $3, status = 'active', removal_reason = '',
				ref = $4, commit_sha = $5, attempts = 0, last_error = '', claimed_at = $6, downed_at = NULL,
				deployed_at = NULL, created_at = $6, updated_at = $6 WHERE org_id = $1 AND id = $2`,
				o.orgID, existing.ID, app.ID, n.Ref, n.Commit, now)
			id = existing.ID
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO previews (org_id, id, base_application_id, application_id, kind,
				repository, number, label, ref, commit_sha, status, claimed_at, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'active', $11, $11, $11)`,
				o.orgID, id, n.BaseApplicationID, app.ID, string(n.Kind), n.Repository, int64(n.Number), n.Label,
				n.Ref, n.Commit, now)
		}
		if err != nil {
			return err
		}
		created = true
		out, err = onePreview(ctx, tx, `pv.org_id = $1 AND pv.id = $2`, o.orgID, id)
		return err
	})
	if notFound(err) {
		return model.Preview{}, false, fmt.Errorf("store: base application %q: %w", n.BaseApplicationID, ErrNotFound)
	}
	if err != nil {
		return model.Preview{}, false, fmt.Errorf("store: create preview: %w", err)
	}
	return out, created, nil
}

// SetPreviewCommit moves an active preview's commit from one value to another and reports whether it did: of two
// callers seeing one new commit, one moves it and the other does not. The move records, in the same statement, that
// a deploy of the new commit is owed.
func (o *OrgStore) SetPreviewCommit(ctx context.Context, id, from, to string) (bool, error) {
	var moved bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE previews SET commit_sha = $4, claimed_at = $5, updated_at = $5
			WHERE org_id = $1 AND id = $2 AND commit_sha = $3 AND status = 'active'`, o.orgID, id, from, to, o.st.now())
		moved = tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: preview commit: %w", err)
	}
	return moved, nil
}

// MarkPreviewRemoving moves an active preview to removing for a reason and reports whether it moved; a preview that
// is in any other state is left alone.
func (o *OrgStore) MarkPreviewRemoving(ctx context.Context, id string,
	reason model.PreviewRemovalReason) (bool, error) {
	n, err := o.markRemoving(ctx, `id = $2`, id, reason)
	return n > 0, err
}

// MarkPreviewsRemoving does MarkPreviewRemoving for every active preview of a base application and says how many.
func (o *OrgStore) MarkPreviewsRemoving(ctx context.Context, baseApplicationID string,
	reason model.PreviewRemovalReason) (int, error) {
	return o.markRemoving(ctx, `base_application_id = $2`, baseApplicationID, reason)
}

func (o *OrgStore) markRemoving(ctx context.Context, where, arg string,
	reason model.PreviewRemovalReason) (int, error) {
	var n int64
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE previews SET status = 'removing', removal_reason = $3, attempts = 0,
			last_error = '', claimed_at = NULL, downed_at = NULL, updated_at = $4
			WHERE org_id = $1 AND `+where+` AND status = 'active'`, o.orgID, arg, string(reason), o.st.now())
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("store: mark previews removing: %w", err)
	}
	return int(n), nil
}

// DeleteIdlePreviews deletes the dismissed and expired rows of a base application, which hold no application.
func (o *OrgStore) DeleteIdlePreviews(ctx context.Context, baseApplicationID string) error {
	err := o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM previews WHERE org_id = $1 AND base_application_id = $2
			AND status IN ('dismissed', 'expired')`, o.orgID, baseApplicationID)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: delete idle previews: %w", err)
	}
	return nil
}

// DeleteIdlePreview deletes one dismissed or expired row, and reports whether it was one.
func (o *OrgStore) DeleteIdlePreview(ctx context.Context, id string) (bool, error) {
	var n int64
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM previews WHERE org_id = $1 AND id = $2
			AND status IN ('dismissed', 'expired')`, o.orgID, id)
		n = tag.RowsAffected()
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: delete idle preview: %w", err)
	}
	return n > 0, nil
}

// TouchPreviewDeployed records a successful deploy of a preview's application and clears the error a failed one or
// an address that was taken left.
func (o *OrgStore) TouchPreviewDeployed(ctx context.Context, applicationID string, at time.Time) error {
	return o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE previews SET deployed_at = $3, last_error = '', updated_at = $3
			WHERE org_id = $1 AND application_id = $2`, o.orgID, applicationID, stored(at))
		return err
	})
}

// SetPreviewError records why a preview has no address or could not be brought up.
func (o *OrgStore) SetPreviewError(ctx context.Context, applicationID, text string) error {
	return o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE previews SET last_error = $3, updated_at = $4
			WHERE org_id = $1 AND application_id = $2`, o.orgID, applicationID, text, o.st.now())
		return err
	})
}

// SetPreviewNotQueued records the sweep's PreviewNotQueued error, and only while the deploy is still owed: a queue
// that cleared the record first has cleared the error with it, and writing it afterwards would leave a stale one.
func (o *OrgStore) SetPreviewNotQueued(ctx context.Context, applicationID, text string) error {
	return o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE previews SET last_error = $3, updated_at = $4
			WHERE org_id = $1 AND application_id = $2 AND status = 'active' AND claimed_at IS NOT NULL`,
			o.orgID, applicationID, text, o.st.now())
		return err
	})
}

// RemovingPreviewByApplication returns the removing preview whose own application this is, or ErrNotFound.
func (o *OrgStore) RemovingPreviewByApplication(ctx context.Context, applicationID string) (model.Preview, error) {
	return o.onePreviewOf(ctx, applicationID, `pv.application_id = $2 AND pv.status = 'removing'`, applicationID)
}

// SetPreviewDowned records that the host answered the removal command at the given time.
func (o *OrgStore) SetPreviewDowned(ctx context.Context, id string, at time.Time) error {
	return o.affecting(ctx, "store: preview downed", func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `UPDATE previews SET downed_at = $3, claimed_at = NULL, last_error = '', updated_at = $3
			WHERE org_id = $1 AND id = $2 AND status = 'removing'`, o.orgID, id, stored(at))
		return tag.RowsAffected(), err
	})
}

// FailPreviewRemoval records a removal that did not end: the attempt is counted, the error kept, the claim and the
// answer cleared. It returns the attempts so far.
func (o *OrgStore) FailPreviewRemoval(ctx context.Context, id, text string) (int, error) {
	var attempts int
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `UPDATE previews SET attempts = attempts + 1, last_error = $3, claimed_at = NULL,
			downed_at = NULL, updated_at = $4 WHERE org_id = $1 AND id = $2 AND status = 'removing'
			RETURNING attempts`, o.orgID, id, text, o.st.now()).Scan(&attempts)
	})
	if notFound(err) {
		return 0, fmt.Errorf("store: preview %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("store: fail preview removal: %w", err)
	}
	return attempts, nil
}

// ReleasePreviewClaim clears a removal's claim so the next sweep takes it at once.
func (o *OrgStore) ReleasePreviewClaim(ctx context.Context, id string) error {
	return o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE previews SET claimed_at = NULL WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return err
	})
}

// FinishPreviewRemoval deletes a removing preview's application with its tags and variables, and in the same
// transaction either deletes the row or, for a pull request preview removed as dismissed or expired, keeps it under
// that status with no application. It returns the preview as it was.
func (o *OrgStore) FinishPreviewRemoval(ctx context.Context, id string) (model.Preview, error) {
	var was model.Preview
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		was, err = onePreview(ctx, tx, `pv.org_id = $1 AND pv.id = $2 AND pv.status = 'removing'`, o.orgID, id)
		if err != nil {
			return err
		}
		keep := ""
		if was.Kind == model.PreviewPullRequest {
			switch was.RemovalReason {
			case model.RemovalDismissed:
				keep = string(model.PreviewDismissed)
			case model.RemovalExpired:
				keep = string(model.PreviewExpired)
			}
		}
		if keep != "" {
			_, err = tx.Exec(ctx, `UPDATE previews SET application_id = NULL, status = $3, attempts = 0,
				last_error = '', claimed_at = NULL, downed_at = NULL, updated_at = $4 WHERE org_id = $1 AND id = $2`,
				o.orgID, id, keep, o.st.now())
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM previews WHERE org_id = $1 AND id = $2`, o.orgID, id)
		}
		if err != nil {
			return err
		}
		if was.ApplicationID == "" {
			return nil
		}
		for _, q := range []string{
			`DELETE FROM tags WHERE org_id = $1 AND kind = 'application' AND target_id = $2`,
			`DELETE FROM variables WHERE org_id = $1 AND scope = 'application' AND scope_id = $2`,
			`DELETE FROM applications WHERE org_id = $1 AND id = $2`,
		} {
			if _, err := tx.Exec(ctx, q, o.orgID, was.ApplicationID); err != nil {
				return err
			}
		}
		return nil
	})
	if notFound(err) {
		return model.Preview{}, fmt.Errorf("store: removing preview %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Preview{}, fmt.Errorf("store: finish preview removal: %w", err)
	}
	return was, nil
}

// RemovingPreviewsAcrossOrganizations returns every removing preview of every organization.
func (a *AcrossStore) RemovingPreviewsAcrossOrganizations(ctx context.Context) ([]model.Preview, error) {
	return a.previews(ctx, `pv.status = 'removing'`)
}

// ExpiredPreviewsAcrossOrganizations returns the active previews whose last deploy, or creation before one, is older
// than their application's age limit as of now.
func (a *AcrossStore) ExpiredPreviewsAcrossOrganizations(ctx context.Context, now time.Time) ([]model.Preview, error) {
	return a.previews(ctx, `pv.status = 'active' AND COALESCE(pv.deployed_at, pv.created_at)`+
		` + (COALESCE(s.max_age_days, 14) * INTERVAL '1 day') < $1`, stored(now))
}

func (a *AcrossStore) previews(ctx context.Context, where string, args ...any) ([]model.Preview, error) {
	var out []model.Preview
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = previewsWhere(ctx, tx, where, args...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: previews across organizations: %w", err)
	}
	return out, nil
}

// ClaimPreviewRemoval takes a removing preview for one sweep by writing now to its claim, and reports whether it
// did: a claim written after olderThan is another sweep's and is left, one before it, or none, is taken.
func (a *AcrossStore) ClaimPreviewRemoval(ctx context.Context, id string, now, olderThan time.Time) (bool, error) {
	var taken bool
	err := a.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE previews SET claimed_at = $2 WHERE id = $1 AND status = 'removing'
			AND (claimed_at IS NULL OR claimed_at < $3)`, id, stored(now), stored(olderThan))
		taken = tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: claim preview removal: %w", err)
	}
	return taken, nil
}

// OwedPreviewDeploysAcrossOrganizations returns the active previews whose deploy has been owed since before
// olderThan.
func (a *AcrossStore) OwedPreviewDeploysAcrossOrganizations(ctx context.Context, olderThan time.Time) ([]model.Preview,
	error) {
	return a.previews(ctx, `pv.status = 'active' AND pv.claimed_at < $1`, stored(olderThan))
}

// PreviewNotQueued is what a preview's last_error says when the deploy it is owed could not be queued; queueing it
// clears an error that starts with it.
const PreviewNotQueued = "the deploy could not be queued"

// QueueOwedPreviewDeploy inserts the deployment rows of the deploy an active preview is owed and clears the record
// that it is owed and the sweep's PreviewNotQueued error, in one transaction, and reports whether it did. The row's
// lock is the exclusion: of several callers, one finds the record and the others find none. The ref is the row's
// commit, else its branch. A failure rolls the transaction back and leaves the deploy owed.
func (o *OrgStore) QueueOwedPreviewDeploy(ctx context.Context, id, actor string) ([]model.Deployment, bool, error) {
	var rows []model.Deployment
	var queued bool
	now := o.st.now()
	err := o.within(ctx, func(tx pgx.Tx) error {
		var applicationID, commit, ref string
		err := tx.QueryRow(ctx, `SELECT COALESCE(application_id, ''), commit_sha, ref FROM previews
			WHERE org_id = $1 AND id = $2 AND status = 'active' AND claimed_at IS NOT NULL FOR UPDATE`,
			o.orgID, id).Scan(&applicationID, &commit, &ref)
		if notFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		app, err := scanApplication(tx.QueryRow(ctx,
			`SELECT `+applicationColumns+` FROM applications WHERE org_id = $1 AND id = $2`, o.orgID, applicationID))
		if err != nil {
			return err
		}
		if len(app.Hosts) == 0 {
			return ErrNoHosts
		}
		if commit != "" {
			ref = commit
		}
		rows, err = insertDeployments(ctx, tx, o.orgID,
			model.Deployment{ApplicationID: app.ID, Kind: model.DeployKind, Ref: ref, Actor: actor}, app.Hosts, now)
		if err != nil {
			return err
		}
		queued = true
		_, err = tx.Exec(ctx, `UPDATE previews SET claimed_at = NULL,
			last_error = CASE WHEN starts_with(last_error, $3) THEN '' ELSE last_error END
			WHERE org_id = $1 AND id = $2`, o.orgID, id, PreviewNotQueued)
		return err
	})
	if err != nil {
		return nil, false, fmt.Errorf("store: queue the deploy owed to preview %q: %w", id, err)
	}
	return rows, queued, nil
}

// OrgPreviewSettings is a preview's settings with the organization that holds them.
type OrgPreviewSettings struct {
	OrgID string
	model.PreviewSettings
}

// PolledPreviewSettingsAcrossOrganizations returns the enabled preview settings of every organization.
func (a *AcrossStore) PolledPreviewSettingsAcrossOrganizations(ctx context.Context) ([]OrgPreviewSettings, error) {
	var out []OrgPreviewSettings
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT org_id, `+previewSettingsColumns+
			` FROM preview_settings WHERE enabled ORDER BY org_id, application_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s OrgPreviewSettings
			var memory int64
			var polled *time.Time
			if err := rows.Scan(&s.OrgID, &s.ApplicationID, &s.Enabled, &s.HostID, &s.MaxCount, &s.MaxAgeDays,
				&s.CPUs, &memory, &polled, &s.PollError, &s.CreatedAt, &s.UpdatedAt); err != nil {
				return err
			}
			s.Memory, s.PolledAt = uint64(memory), timeOf(polled)
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: polled preview settings: %w", err)
	}
	return out, nil
}

// isPreviewApplication reports whether a previews row names the application as its own.
func isPreviewApplication(ctx context.Context, tx pgx.Tx, orgID, applicationID string) (bool, error) {
	var yes bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM previews WHERE org_id = $1 AND application_id = $2)`,
		orgID, applicationID).Scan(&yes)
	return yes, err
}

// PreviewHost reports whether a host is one previews are tied to: enabled preview settings name it, or a preview that
// is active or removing has its application on it. A tunnel is refused on such a host.
func (o *OrgStore) PreviewHost(ctx context.Context, hostID string) (bool, error) {
	var yes bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM preview_settings
				WHERE org_id = $1 AND enabled AND host_id = $2)
			OR EXISTS (SELECT 1 FROM previews pv JOIN applications a ON a.id = pv.application_id
				WHERE pv.org_id = $1 AND pv.status IN ('active', 'removing') AND $2 = ANY(a.hosts))`,
			o.orgID, hostID).Scan(&yes)
	})
	if err != nil {
		return false, fmt.Errorf("store: preview host: %w", err)
	}
	return yes, nil
}
