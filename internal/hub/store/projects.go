package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

const projectColumns = `id, org_id, name, description, created_at`

const environmentColumns = `id, org_id, project_id, name, created_at`

const applicationColumns = `id, org_id, project_id, environment_id, name, kind, source, hosts, ` +
	`source_id, base_dir, watch_paths, registry_id, build_host_id, settings, created_at, updated_at, ` + previewOfColumn

// previewOfColumn reads the id of the application a row is a preview of, or the empty string for one that is not.
// It is a correlated subquery and not a join so that the same list serves a RETURNING clause.
const previewOfColumn = `COALESCE((SELECT pv.base_application_id FROM previews pv ` +
	`WHERE pv.application_id = applications.id), '')`

// The COUNT queries freeID rolls against. They are constants of this package
// and never anything a caller supplied: freeID interpolates nothing, but a
// table name reaching SQL from outside is the shape of mistake worth making
// impossible rather than unlikely.
const (
	countProject     = `SELECT COUNT(*) FROM projects WHERE id = $1`
	countEnvironment = `SELECT COUNT(*) FROM environments WHERE id = $1`
	countApplication = `SELECT COUNT(*) FROM applications WHERE id = $1`
	countTask        = `SELECT COUNT(*) FROM application_tasks WHERE id = $1`
	countVariable    = `SELECT COUNT(*) FROM variables WHERE id = $1`
)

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

// AddProject creates a project together with the environments every new
// project starts with -- production and staging -- in one transaction, so a
// project never exists without them and a failure leaves neither.
func (o *OrgStore) AddProject(ctx context.Context, name, description string) (model.Project, error) {
	name, err := requiredName(name, "project name")
	if err != nil {
		return model.Project{}, err
	}
	id, err := o.freeID(ctx, countProject)
	if err != nil {
		return model.Project{}, err
	}
	p := model.Project{
		ID: id, OrgID: o.orgID, Name: name,
		Description: strings.TrimSpace(description), CreatedAt: o.st.now(),
	}
	err = o.within(ctx, func(tx pgx.Tx) error {
		// The unique constraint on (org_id, name) is the guarantee. This read
		// exists only so that the common mistake reads as a sentence.
		var taken int
		const count = `SELECT COUNT(*) FROM projects WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, p.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("project %q already exists", p.Name))
		}
		const q = `INSERT INTO projects (id, org_id, name, description, created_at) VALUES ($1, $2, $3, $4, $5)`
		if _, err := tx.Exec(ctx, q, p.ID, p.OrgID, p.Name, p.Description, p.CreatedAt); err != nil {
			return err
		}
		for _, env := range model.DefaultEnvironments {
			envID, err := freeIDIn(ctx, tx, countEnvironment)
			if err != nil {
				return err
			}
			const insert = `INSERT INTO environments (id, org_id, project_id, name, created_at)
				VALUES ($1, $2, $3, $4, $5)`
			if _, err := tx.Exec(ctx, insert, envID, o.orgID, p.ID, env, p.CreatedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return model.Project{}, fmt.Errorf("store: add project %q: %w", name, err)
	}
	return p, nil
}

// freeIDIn is freeID inside a transaction already open. The default
// environments are created in the same transaction as their project, and the
// scoped transaction cannot see other organizations' rows -- which is why
// this rolls against the primary key it is about to insert into and lets the
// key itself be the guarantee if it loses the race.
func freeIDIn(ctx context.Context, tx pgx.Tx, countQuery string) (string, error) {
	for range 8 {
		candidate, err := randomHex(4)
		if err != nil {
			return "", err
		}
		var taken int
		if err := tx.QueryRow(ctx, countQuery, candidate).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return candidate, nil
		}
	}
	return "", errors.New("no free id")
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

// UpdateProject renames a project or changes its description, and returns
// what the row now holds.
func (o *OrgStore) UpdateProject(ctx context.Context, id, name, description string) (model.Project, error) {
	name, err := requiredName(name, "project name")
	if err != nil {
		return model.Project{}, err
	}
	var p model.Project
	const q = `UPDATE projects SET name = $3, description = $4
		WHERE org_id = $1 AND id = $2 RETURNING ` + projectColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		const renamed = `SELECT EXISTS (SELECT 1 FROM projects WHERE org_id = $1 AND id = $2 AND name <> $3)
			AND EXISTS (SELECT 1 FROM previews pv JOIN applications b ON b.id = pv.base_application_id
				WHERE pv.org_id = $1 AND b.project_id = $2 AND pv.status IN ('active', 'removing'))`
		var refused bool
		if err := tx.QueryRow(ctx, renamed, o.orgID, id, name).Scan(&refused); err != nil {
			return err
		}
		if refused {
			return ErrHasPreviews
		}
		var err error
		p, err = scanProject(tx.QueryRow(ctx, q, o.orgID, id, name, strings.TrimSpace(description)))
		return err
	})
	if notFound(err) {
		return model.Project{}, fmt.Errorf("store: update project %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Project{}, fmt.Errorf("store: update project %q: %w", id,
			nameTaken(err, "project %q already exists", name))
	}
	return p, nil
}

// DeleteProject removes a project and, through ON DELETE CASCADE, its
// environments and their applications. The tags on all three go with it:
// tags carry no foreign key, so nothing else would clear them.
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
		const idle = `DELETE FROM previews WHERE org_id = $1 AND status IN ('dismissed', 'expired') AND
			base_application_id IN (SELECT id FROM applications WHERE org_id = $1 AND project_id = $2)`
		if _, err := tx.Exec(ctx, idle, o.orgID, id); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM projects WHERE org_id = $1 AND id = $2`, o.orgID, id)
		if previewRefused(err) {
			return 0, ErrHasPreviews
		}
		return tag.RowsAffected(), err
	})
}

// AddEnvironment adds an environment to a project.
func (o *OrgStore) AddEnvironment(ctx context.Context, projectID, name string) (model.Environment, error) {
	name, err := requiredName(name, "environment name")
	if err != nil {
		return model.Environment{}, err
	}
	id, err := o.freeID(ctx, countEnvironment)
	if err != nil {
		return model.Environment{}, err
	}
	env := model.Environment{ID: id, OrgID: o.orgID, ProjectID: projectID, Name: name, CreatedAt: o.st.now()}
	err = o.within(ctx, func(tx pgx.Tx) error {
		var taken int
		const count = `SELECT COUNT(*) FROM environments WHERE org_id = $1 AND project_id = $2 AND name = $3`
		if err := tx.QueryRow(ctx, count, o.orgID, projectID, name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("environment %q already exists in this project", name))
		}
		const q = `INSERT INTO environments (id, org_id, project_id, name, created_at) VALUES ($1, $2, $3, $4, $5)`
		_, err := tx.Exec(ctx, q, env.ID, env.OrgID, env.ProjectID, env.Name, env.CreatedAt)
		return err
	})
	if err != nil {
		return model.Environment{}, fmt.Errorf("store: add environment %q: %w", name, err)
	}
	return env, nil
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

// UpdateEnvironment renames an environment.
func (o *OrgStore) UpdateEnvironment(ctx context.Context, id, name string) (model.Environment, error) {
	name, err := requiredName(name, "environment name")
	if err != nil {
		return model.Environment{}, err
	}
	var env model.Environment
	const q = `UPDATE environments SET name = $3 WHERE org_id = $1 AND id = $2 RETURNING ` + environmentColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		const renamed = `SELECT EXISTS (SELECT 1 FROM environments WHERE org_id = $1 AND id = $2 AND name <> $3)
			AND EXISTS (SELECT 1 FROM previews pv JOIN applications a ON a.id = pv.application_id
				WHERE pv.org_id = $1 AND a.environment_id = $2 AND pv.status IN ('active', 'removing'))`
		var refused bool
		if err := tx.QueryRow(ctx, renamed, o.orgID, id, name).Scan(&refused); err != nil {
			return err
		}
		if refused {
			return ErrHasPreviews
		}
		var err error
		env, err = scanEnvironment(tx.QueryRow(ctx, q, o.orgID, id, name))
		return err
	})
	if notFound(err) {
		return model.Environment{}, fmt.Errorf("store: update environment %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Environment{}, fmt.Errorf("store: update environment %q: %w", id,
			nameTaken(err, "environment %q already exists in this project", name))
	}
	return env, nil
}

// DeleteEnvironment removes an environment and its applications. A project's
// last environment may go: production and staging are a starting point, not a
// floor.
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
		const idle = `DELETE FROM previews WHERE org_id = $1 AND status IN ('dismissed', 'expired') AND
			base_application_id IN (SELECT id FROM applications WHERE org_id = $1 AND environment_id = $2)`
		if _, err := tx.Exec(ctx, idle, o.orgID, id); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM environments WHERE org_id = $1 AND id = $2`, o.orgID, id)
		if previewRefused(err) {
			return 0, ErrHasPreviews
		}
		return tag.RowsAffected(), err
	})
}

// AddApplication creates an application in one environment. Hosts are host
// ids: whoever calls has already resolved whatever a person typed.
func (o *OrgStore) AddApplication(ctx context.Context, a model.Application) (model.Application, error) {
	a, err := o.newApplication(ctx, a)
	if err != nil {
		return model.Application{}, err
	}
	err = o.within(ctx, func(tx pgx.Tx) error { return insertApplication(ctx, tx, a) })
	if err != nil {
		return model.Application{}, fmt.Errorf("store: add application %q: %w", a.Name, err)
	}
	return a, nil
}

// newApplication checks a and completes it with an id, the organization and the times, ready for insertApplication.
func (o *OrgStore) newApplication(ctx context.Context, a model.Application) (model.Application, error) {
	name, err := requiredName(a.Name, "application name")
	if err != nil {
		return model.Application{}, err
	}
	a.Name = name
	if !a.Kind.Valid() {
		return model.Application{}, model.Refused(fmt.Errorf("store: %q is not an application kind", a.Kind))
	}
	if _, err := encodeSource(a.Source); err != nil {
		return model.Application{}, err
	}
	if err := a.Settings.Validate(); err != nil {
		return model.Application{}, fmt.Errorf("store: %w", err)
	}
	id, err := o.freeID(ctx, countApplication)
	if err != nil {
		return model.Application{}, err
	}
	a.ID, a.OrgID = id, o.orgID
	a.CreatedAt = o.st.now()
	a.UpdatedAt = a.CreatedAt
	// The record this returns is the one the API encodes, and a nil map or a
	// nil slice would be JSON null where a client is promised an object and a
	// list. scanApplication does the same for a row read back.
	if a.Hosts == nil {
		a.Hosts = []string{}
	}
	if a.Source == nil {
		a.Source = model.Source{}
	}
	if a.WatchPaths == nil {
		a.WatchPaths = []string{}
	}
	return a, nil
}

// refusePreviewApplication is ErrIsPreview for an application a preview owns.
func refusePreviewApplication(ctx context.Context, tx pgx.Tx, orgID, applicationID string) error {
	isPreview, err := isPreviewApplication(ctx, tx, orgID, applicationID)
	if err != nil {
		return err
	}
	if isPreview {
		return ErrIsPreview
	}
	return nil
}

// insertApplication writes one application row, refusing a name its environment already holds. The caller has
// validated and completed a.
func insertApplication(ctx context.Context, tx pgx.Tx, a model.Application) error {
	source, err := encodeSource(a.Source)
	if err != nil {
		return err
	}
	settings, err := encodeSettings(a.Settings)
	if err != nil {
		return err
	}
	var taken int
	const count = `SELECT COUNT(*) FROM applications WHERE org_id = $1 AND environment_id = $2 AND name = $3`
	if err := tx.QueryRow(ctx, count, a.OrgID, a.EnvironmentID, a.Name).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		return nameTakenError{msg: fmt.Sprintf("application %q already exists in this environment", a.Name)}
	}
	const q = `INSERT INTO applications
		(id, org_id, project_id, environment_id, name, kind, source, hosts,
		 source_id, base_dir, watch_paths, registry_id, build_host_id, settings,
		 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`
	_, err = tx.Exec(ctx, q, a.ID, a.OrgID, a.ProjectID, a.EnvironmentID, a.Name,
		string(a.Kind), source, a.Hosts,
		nullString(a.SourceID), a.BaseDir, a.WatchPaths,
		nullString(a.RegistryID), nullString(a.BuildHostID), settings, a.CreatedAt, a.UpdatedAt)
	return err
}

// ApplicationFilter narrows a list of applications. An empty field is no
// filter, and every field combines with the rest.
type ApplicationFilter struct {
	ProjectID     string
	EnvironmentID string
	HostID        string // an application whose hosts array contains this id
	SourceID      string // an application cloned with this git source
	RegistryID    string // an application whose images are reached with this registry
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
		  AND ($5 = '' OR source_id = $5)
		  AND ($6 = '' OR registry_id = $6)
		ORDER BY name`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID,
			f.ProjectID, f.EnvironmentID, f.HostID, f.SourceID, f.RegistryID)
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

// UpdateApplication rewrites an application's name, kind, source and hosts.
// It is a replacement rather than a patch: an application is small enough to
// send whole, and a partial update would have to invent a way to say "leave
// the hosts alone" that differs from "no hosts".
//
// It does not write settings. Those have their own call and their own
// endpoint, so a PUT written before settings existed -- or by anything that
// simply does not send them -- cannot erase what an application's containers
// are limited to.
func (o *OrgStore) UpdateApplication(ctx context.Context, a model.Application) (model.Application, error) {
	name, err := requiredName(a.Name, "application name")
	if err != nil {
		return model.Application{}, err
	}
	a.Name = name
	if !a.Kind.Valid() {
		return model.Application{}, model.Refused(fmt.Errorf("store: %q is not an application kind", a.Kind))
	}
	source, err := encodeSource(a.Source)
	if err != nil {
		return model.Application{}, err
	}
	if a.Hosts == nil {
		a.Hosts = []string{}
	}
	if a.WatchPaths == nil {
		a.WatchPaths = []string{}
	}
	var updated model.Application
	const q = `UPDATE applications SET name = $3, kind = $4, source = $5, hosts = $6,
		source_id = $7, base_dir = $8, watch_paths = $9, registry_id = $10,
		build_host_id = $11, updated_at = $12
		WHERE org_id = $1 AND id = $2 RETURNING ` + applicationColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		if err := refusePreviewApplication(ctx, tx, o.orgID, a.ID); err != nil {
			return err
		}
		var err error
		updated, err = scanApplication(tx.QueryRow(ctx, q, o.orgID, a.ID, a.Name,
			string(a.Kind), source, a.Hosts,
			nullString(a.SourceID), a.BaseDir, a.WatchPaths,
			nullString(a.RegistryID), nullString(a.BuildHostID), o.st.now()))
		return err
	})
	if notFound(err) {
		return model.Application{}, fmt.Errorf("store: update application %q: %w", a.ID, ErrNotFound)
	}
	if err != nil {
		return model.Application{}, fmt.Errorf("store: update application %q: %w", a.ID,
			nameTaken(err, "application %q already exists in this environment", a.Name))
	}
	return updated, nil
}

// DeleteApplication removes an application, its tags and its own variables.
func (o *OrgStore) DeleteApplication(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete application %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		if err := refusePreviewApplication(ctx, tx, o.orgID, id); err != nil {
			return 0, err
		}
		const idle = `DELETE FROM previews WHERE org_id = $1 AND base_application_id = $2
			AND status IN ('dismissed', 'expired')`
		if _, err := tx.Exec(ctx, idle, o.orgID, id); err != nil {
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
		if previewRefused(err) {
			return 0, ErrHasPreviews
		}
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

// encodeSource turns an application's source into the JSON the column holds.
// A nil source is the empty object, never SQL NULL: the column is NOT NULL
// and a reader is promised an object.
func encodeSource(s model.Source) ([]byte, error) {
	if s == nil {
		s = model.Source{}
	}
	body, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("store: encode source: %w", err)
	}
	return body, nil
}

// encodeSettings is encodeSource's twin for the settings column: nil is an
// empty object, so the column is never null and a read never has to know the
// difference between "no settings" and "no column".
func encodeSettings(s model.RuntimeSettings) ([]byte, error) {
	body, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("store: encode settings: %w", err)
	}
	return body, nil
}

// SetApplicationSettings replaces an application's runtime settings whole and
// returns the application as it now reads. Wholesale, like every other write
// on an application: a partial one would need a way to say "leave the ports
// alone" that differs from "no ports".
func (o *OrgStore) SetApplicationSettings(ctx context.Context, id string,
	s model.RuntimeSettings) (model.Application, error) {
	if err := s.Validate(); err != nil {
		return model.Application{}, fmt.Errorf("store: %w", err)
	}
	settings, err := encodeSettings(s)
	if err != nil {
		return model.Application{}, err
	}
	var updated model.Application
	const q = `UPDATE applications SET settings = $3, updated_at = $4
		WHERE org_id = $1 AND id = $2 RETURNING ` + applicationColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		if err := refusePreviewApplication(ctx, tx, o.orgID, id); err != nil {
			return err
		}
		var err error
		updated, err = scanApplication(tx.QueryRow(ctx, q, o.orgID, id, settings, o.st.now()))
		return err
	})
	if notFound(err) {
		return model.Application{}, fmt.Errorf("store: settings of application %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Application{}, fmt.Errorf("store: settings of application %q: %w", id, err)
	}
	return updated, nil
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
