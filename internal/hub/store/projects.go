package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const projectColumns = `id, org_id, name, description, created_at`

const environmentColumns = `id, org_id, project_id, name, created_at`

const applicationColumns = `id, org_id, project_id, environment_id, name, kind, source, hosts, ` +
	`source_id, base_dir, watch_paths, registry_id, build_host_id, settings, created_at, updated_at, ` + previewOfColumn

// previewOfColumn reads the id of the application a row is a preview of, or the empty string for one that is not.
// It is a correlated subquery and not a join so that the same list serves a RETURNING clause.
const previewOfColumn = `COALESCE((SELECT pv.base_application_id FROM previews pv ` +
	`WHERE pv.application_id = applications.id), '')`

// freeID rolls four random bytes until countQuery -- a COUNT(*) of the rows
// holding that id -- comes back zero, asking across organizations.
//
// Across, not scoped: these ids are their tables' primary keys, so an id
// another organization already holds is an id this one cannot have, and a
// scoped read would not see it. [Store.freeID] is the same idea for the
// tables above tenancy, which have no policy to see past.
func (o *OrgStore) freeID(ctx context.Context, countQuery string) (string, error) {
	var id string
	err := o.st.Across().within(ctx, func(tx pgx.Tx) error {
		for range 8 {
			candidate, err := randomHex(4)
			if err != nil {
				return err
			}
			var taken int
			if err := tx.QueryRow(ctx, countQuery, candidate).Scan(&taken); err != nil {
				return err
			}
			if taken == 0 {
				id = candidate
				return nil
			}
		}
		return errors.New("no free id")
	})
	if err != nil {
		return "", fmt.Errorf("store: allocate id: %w", err)
	}
	return id, nil
}

// ListProjects returns the organization's projects, sorted by name.
func (o *OrgStore) ListProjects(ctx context.Context) ([]model.Project, error) {
	projects := make([]model.Project, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + projectColumns + ` FROM projects WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanProject(rows)
			if err != nil {
				return err
			}
			projects = append(projects, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list projects: %w", err)
	}
	return projects, nil
}

// ProjectByID returns one project.
func (o *OrgStore) ProjectByID(ctx context.Context, id string) (model.Project, error) {
	return o.oneProject(ctx, `id`, id)
}

// ProjectByName returns the project registered under this name. The API, MCP
// and the CLI all accept either, which is why both lookups exist.
func (o *OrgStore) ProjectByName(ctx context.Context, name string) (model.Project, error) {
	return o.oneProject(ctx, `name`, name)
}

// oneProject reads a project by whichever unique column names it. column is a
// literal from the two callers above and never anything a caller supplied.
func (o *OrgStore) oneProject(ctx context.Context, column, value string) (model.Project, error) {
	var p model.Project
	q := `SELECT ` + projectColumns + ` FROM projects WHERE org_id = $1 AND ` + column + ` = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		p, err = scanProject(tx.QueryRow(ctx, q, o.orgID, value))
		return err
	})
	if notFound(err) {
		return model.Project{}, fmt.Errorf("store: project %q: %w", value, ErrNotFound)
	}
	if err != nil {
		return model.Project{}, fmt.Errorf("store: project %q: %w", value, err)
	}
	return p, nil
}

// DeleteProject removes a project and, through ON DELETE CASCADE, its
// environments and their applications. The tags on all three go with it:
// tags carry no foreign key, so nothing else would clear them. A preview holds
// nothing back: see deletePreviewsUnder.
func (o *OrgStore) DeleteProject(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete project %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const orphaned = `DELETE FROM tags WHERE org_id = $1 AND (
			(kind = 'project' AND target_id = $2)
			OR (kind = 'environment' AND target_id IN (SELECT id FROM environments WHERE org_id = $1 AND project_id = $2))
			OR (kind = 'application' AND target_id IN (SELECT id FROM applications WHERE org_id = $1 AND project_id = $2)))`
		if _, err := tx.Exec(ctx, orphaned, o.orgID, id); err != nil {
			return 0, err
		}
		if err := deleteVariablesUnderProject(ctx, tx, o.orgID, id); err != nil {
			return 0, err
		}
		if err := deletePreviewsUnder(ctx, tx, o.orgID, "project_id", id); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM projects WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// ListEnvironments returns a project's environments, sorted by name. An empty
// projectID returns the organization's environments across every project,
// which is what the dashboard's one page read wants.
func (o *OrgStore) ListEnvironments(ctx context.Context, projectID string) ([]model.Environment, error) {
	envs := make([]model.Environment, 0)
	const q = `SELECT ` + environmentColumns + ` FROM environments
		WHERE org_id = $1 AND ($2 = '' OR project_id = $2) ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, projectID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			env, err := scanEnvironment(rows)
			if err != nil {
				return err
			}
			envs = append(envs, env)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list environments: %w", err)
	}
	return envs, nil
}

// EnvironmentByID returns one environment.
func (o *OrgStore) EnvironmentByID(ctx context.Context, id string) (model.Environment, error) {
	var env model.Environment
	const q = `SELECT ` + environmentColumns + ` FROM environments WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		env, err = scanEnvironment(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Environment{}, fmt.Errorf("store: environment %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Environment{}, fmt.Errorf("store: environment %q: %w", id, err)
	}
	return env, nil
}

// EnvironmentByName returns the environment of that name inside one project.
// A name is unique per project and not per organization, so both are needed.
func (o *OrgStore) EnvironmentByName(ctx context.Context, projectID, name string) (model.Environment, error) {
	var env model.Environment
	const q = `SELECT ` + environmentColumns + ` FROM environments
		WHERE org_id = $1 AND project_id = $2 AND name = $3`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		env, err = scanEnvironment(tx.QueryRow(ctx, q, o.orgID, projectID, name))
		return err
	})
	if notFound(err) {
		return model.Environment{}, fmt.Errorf("store: environment %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.Environment{}, fmt.Errorf("store: environment %q: %w", name, err)
	}
	return env, nil
}

// DeleteEnvironment removes an environment and its applications. A project's
// last environment may go: production and staging are a starting point, not a
// floor. See deletePreviewsUnder for the previews.
func (o *OrgStore) DeleteEnvironment(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete environment %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const orphaned = `DELETE FROM tags WHERE org_id = $1 AND (
			(kind = 'environment' AND target_id = $2)
			OR (kind = 'application' AND target_id IN (SELECT id FROM applications WHERE org_id = $1 AND environment_id = $2)))`
		if _, err := tx.Exec(ctx, orphaned, o.orgID, id); err != nil {
			return 0, err
		}
		if err := deleteVariablesUnderEnvironment(ctx, tx, o.orgID, id); err != nil {
			return 0, err
		}
		if err := deletePreviewsUnder(ctx, tx, o.orgID, "environment_id", id); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM environments WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// ApplicationFilter narrows a list of applications. An empty field is no
// filter, and every field combines with the rest.
type ApplicationFilter struct {
	ProjectID     string
	EnvironmentID string
	HostID        string // an application whose hosts array contains this id
}

// ListApplications returns the organization's applications, sorted by name.
func (o *OrgStore) ListApplications(ctx context.Context, f ApplicationFilter) ([]model.Application, error) {
	apps := make([]model.Application, 0)
	// Each clause is switched off by its own empty parameter rather than
	// built into the SQL, so this is one prepared statement whatever the
	// filter is.
	const q = `SELECT ` + applicationColumns + ` FROM applications
		WHERE org_id = $1
		  AND ($2 = '' OR project_id = $2)
		  AND ($3 = '' OR environment_id = $3)
		  AND ($4 = '' OR $4 = ANY(hosts))
		ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, f.ProjectID, f.EnvironmentID, f.HostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanApplication(rows)
			if err != nil {
				return err
			}
			apps = append(apps, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list applications: %w", err)
	}
	return apps, nil
}

// ApplicationsOnHost returns every application that names this host. It is
// the whole of what a host knows about applications: the relation lives on
// the application, so this is a read of that column and not a join.
func (o *OrgStore) ApplicationsOnHost(ctx context.Context, hostID string) ([]model.Application, error) {
	return o.ListApplications(ctx, ApplicationFilter{HostID: hostID})
}

// ApplicationByID returns one application.
func (o *OrgStore) ApplicationByID(ctx context.Context, id string) (model.Application, error) {
	var a model.Application
	const q = `SELECT ` + applicationColumns + ` FROM applications WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		a, err = scanApplication(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Application{}, fmt.Errorf("store: application %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Application{}, fmt.Errorf("store: application %q: %w", id, err)
	}
	return a, nil
}

// ApplicationByName returns the application of that name inside one
// environment.
func (o *OrgStore) ApplicationByName(ctx context.Context, environmentID, name string) (model.Application, error) {
	var a model.Application
	const q = `SELECT ` + applicationColumns + ` FROM applications
		WHERE org_id = $1 AND environment_id = $2 AND name = $3`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		a, err = scanApplication(tx.QueryRow(ctx, q, o.orgID, environmentID, name))
		return err
	})
	if notFound(err) {
		return model.Application{}, fmt.Errorf("store: application %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.Application{}, fmt.Errorf("store: application %q: %w", name, err)
	}
	return a, nil
}

// DeleteApplication removes an application, its tags and its own variables. See deletePreviewsUnder for the previews.
func (o *OrgStore) DeleteApplication(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete application %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		if err := deletePreviewsUnder(ctx, tx, o.orgID, "id", id); err != nil {
			return 0, err
		}
		const orphaned = `DELETE FROM tags WHERE org_id = $1 AND kind = 'application' AND target_id = $2`
		if _, err := tx.Exec(ctx, orphaned, o.orgID, id); err != nil {
			return 0, err
		}
		const vars = `DELETE FROM variables WHERE org_id = $1 AND scope = 'application' AND scope_id = $2`
		if _, err := tx.Exec(ctx, vars, o.orgID, id); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM applications WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SetTag attaches tag to a target. Setting one that is already there is not
// an error: a tag exists or it does not, and asking twice leaves it existing.
func (o *OrgStore) SetTag(ctx context.Context, kind model.TagKind, targetID, tag string) error {
	tag, err := requiredName(tag, "tag")
	if err != nil {
		return err
	}
	if !kind.Valid() {
		return fmt.Errorf("store: %q is not a tag kind", kind)
	}
	const q = `INSERT INTO tags (org_id, kind, target_id, tag) VALUES ($1, $2, $3, $4)
		ON CONFLICT (org_id, kind, target_id, tag) DO NOTHING`
	err = o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, o.orgID, string(kind), targetID, tag)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: set tag %q: %w", tag, err)
	}
	return nil
}

// UnsetTag removes a tag from a target. A tag that was not there is
// ErrNotFound, which is what a DELETE naming one row means everywhere else in
// this package.
func (o *OrgStore) UnsetTag(ctx context.Context, kind model.TagKind, targetID, tag string) error {
	subject := fmt.Sprintf("store: unset tag %q", tag)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `DELETE FROM tags WHERE org_id = $1 AND kind = $2 AND target_id = $3 AND tag = $4`
		res, err := tx.Exec(ctx, q, o.orgID, string(kind), targetID, tag)
		return res.RowsAffected(), err
	})
}

// TagFilter narrows a tag listing. An empty field is no filter.
type TagFilter struct {
	Kind     model.TagKind
	TargetID string
	Tag      string
}

// Tags returns the organization's tags, sorted by tag and then by target.
func (o *OrgStore) Tags(ctx context.Context, f TagFilter) ([]model.Tag, error) {
	tags := make([]model.Tag, 0)
	const q = `SELECT kind, target_id, tag FROM tags
		WHERE org_id = $1 AND ($2 = '' OR kind = $2) AND ($3 = '' OR target_id = $3) AND ($4 = '' OR tag = $4)
		ORDER BY tag, kind, target_id`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, string(f.Kind), f.TargetID, f.Tag)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t model.Tag
			var kind string
			if err := rows.Scan(&kind, &t.TargetID, &t.Tag); err != nil {
				return err
			}
			t.Kind = model.TagKind(kind)
			tags = append(tags, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list tags: %w", err)
	}
	return tags, nil
}

// scanProject reads one row of projectColumns.
func scanProject(sc scanner) (model.Project, error) {
	var p model.Project
	if err := sc.Scan(&p.ID, &p.OrgID, &p.Name, &p.Description, &p.CreatedAt); err != nil {
		return model.Project{}, err
	}
	return p, nil
}

// scanEnvironment reads one row of environmentColumns.
func scanEnvironment(sc scanner) (model.Environment, error) {
	var e model.Environment
	if err := sc.Scan(&e.ID, &e.OrgID, &e.ProjectID, &e.Name, &e.CreatedAt); err != nil {
		return model.Environment{}, err
	}
	return e, nil
}

// scanApplication reads one row of applicationColumns. The source column
// arrives as bytes and the hosts array as a []string, both of which the model
// wants in its own shape.
func scanApplication(sc scanner) (model.Application, error) {
	var a model.Application
	var kind string
	var source, settings []byte
	var sourceID, registryID, buildHostID *string
	err := sc.Scan(&a.ID, &a.OrgID, &a.ProjectID, &a.EnvironmentID, &a.Name,
		&kind, &source, &a.Hosts, &sourceID, &a.BaseDir, &a.WatchPaths,
		&registryID, &buildHostID, &settings, &a.CreatedAt, &a.UpdatedAt, &a.PreviewOf)
	if err != nil {
		return model.Application{}, err
	}
	a.Kind = model.ApplicationKind(kind)
	a.SourceID = stringOf(sourceID)
	a.RegistryID = stringOf(registryID)
	a.BuildHostID = stringOf(buildHostID)
	a.Source = model.Source{}
	if len(source) > 0 {
		if err := json.Unmarshal(source, &a.Source); err != nil {
			return model.Application{}, fmt.Errorf("decode source: %w", err)
		}
	}
	if len(settings) > 0 {
		if err := json.Unmarshal(settings, &a.Settings); err != nil {
			return model.Application{}, fmt.Errorf("decode settings: %w", err)
		}
	}
	if a.Hosts == nil {
		a.Hosts = []string{}
	}
	if a.WatchPaths == nil {
		a.WatchPaths = []string{}
	}
	return a, nil
}
