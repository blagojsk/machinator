package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The two settings the policies in 002_organizations.sql read. They are set
// with SET LOCAL, so they live for one transaction: a pooled connection
// handed to the next borrower carries neither.
const (
	settingOrg    = "app.org_id"
	settingAcross = "app.across"
)

// OrgStore is the store as one organization sees it. Every tenant method
// lives here rather than on [Store], so a caller that has not said which
// organization it is acting for cannot reach a host, a token, a check, an
// event or an alert at all.
//
// Two layers hold the boundary and they are independent. Every query carries
// org_id in its WHERE clause, and every one of them runs in a transaction
// that has set app.org_id, which is what the row-level security policy on
// each table compares against. Either alone would be enough on a good day;
// the point of having both is the day someone forgets the first.
type OrgStore struct {
	st    *Store
	orgID string
}

// AcrossStore is the store with the tenant boundary deliberately lifted. It
// exists for the three callers that have no organization to act for: the
// hub's own tickers, which sweep every organization at once; the management
// CLI, which is the operator's tool and not a tenant's; and the two lookups
// that resolve a presented secret, which is how an organization is
// discovered in the first place.
//
// Every method is named …AcrossOrganizations, so the bypass is visible at the
// call site and not only here.
type AcrossStore struct {
	st *Store
}

// Org returns the handle for one organization. It is cheap and holds no
// state: an id that names no organization simply finds nothing.
func (s *Store) Org(orgID string) *OrgStore {
	return &OrgStore{st: s, orgID: orgID}
}

// Across returns the handle that crosses organizations.
func (s *Store) Across() *AcrossStore {
	return &AcrossStore{st: s}
}

// OrgID is the organization this handle is scoped to.
func (o *OrgStore) OrgID() string { return o.orgID }

// within runs fn in a transaction that carries this handle's organization in
// app.org_id.
func (o *OrgStore) within(ctx context.Context, fn func(pgx.Tx) error) error {
	return within(ctx, o.st, settingOrg, o.orgID, fn)
}

// within runs fn in a transaction that has switched the policies off.
func (a *AcrossStore) within(ctx context.Context, fn func(pgx.Tx) error) error {
	return within(ctx, a.st, settingAcross, "on", fn)
}

// affecting runs a write that has to match a row and turns "matched nothing"
// into ErrNotFound -- which, for a row another organization holds, is the
// whole of the answer a foreign resource gets.
func (o *OrgStore) affecting(ctx context.Context, subject string, fn func(pgx.Tx) (int64, error)) error {
	var affected int64
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		affected, err = fn(tx)
		return err
	})
	if err != nil {
		return fmt.Errorf("%s: %w", subject, err)
	}
	if affected == 0 {
		return fmt.Errorf("%s: %w", subject, ErrNotFound)
	}
	return nil
}

// within is the one place a scoped transaction is opened. Every tenant read
// and write in this package goes through it.
func within(ctx context.Context, s *Store, setting, value string, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once Commit has succeeded
	// set_config with its third argument true is SET LOCAL, said as a
	// function so the value can be a parameter. SET LOCAL itself takes a
	// literal, which would mean interpolating an organization id into SQL --
	// which this package does nowhere.
	if _, err := tx.Exec(ctx, `SELECT set_config($1, $2, true)`, setting, value); err != nil {
		return fmt.Errorf("store: scope transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// DefaultOrgID is the organization 002_organizations.sql moves v0.1's rows
// into, and the one no migration ever changes: a hub upgraded from before
// organizations existed has exactly one, and this is the id that names it.
const DefaultOrgID = "00000000"

// organizationColumns is the projection every organization read shares.
// plan_id and disabled_at arrive with 015_hosted.sql: on a self-hosted hub
// they read `free` and NULL on every row and nothing looks at them.
const organizationColumns = `id, name, created_at, plan_id, disabled_at`

// AddOrganization creates a tenant. Organizations are above tenancy -- they
// are what everything else is scoped by -- so they are managed on Store
// itself and carry no policy of their own.
func (s *Store) AddOrganization(ctx context.Context, name string) (model.Organization, error) {
	name, err := requiredName(name, "organization name")
	if err != nil {
		return model.Organization{}, err
	}
	var taken int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM organizations WHERE name = $1`, name).Scan(&taken); err != nil {
		return model.Organization{}, fmt.Errorf("store: add organization %q: %w", name, err)
	}
	if taken > 0 {
		return model.Organization{}, fmt.Errorf("store: organization %q already exists", name)
	}
	id, err := s.freeID(ctx, `SELECT COUNT(*) FROM organizations WHERE id = $1`)
	if err != nil {
		return model.Organization{}, fmt.Errorf("store: add organization %q: %w", name, err)
	}
	created := s.now()
	const q = `INSERT INTO organizations (id, name, created_at, plan_id) VALUES ($1, $2, $3, $4)`
	if _, err := s.pool.Exec(ctx, q, id, name, created, defaultPlanID); err != nil {
		return model.Organization{}, fmt.Errorf("store: add organization %q: %w", name, err)
	}
	return model.Organization{ID: id, Name: name, CreatedAt: created, PlanID: defaultPlanID}, nil
}

// ListOrganizations returns every organization, sorted by name.
func (s *Store) ListOrganizations(ctx context.Context) ([]model.Organization, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+organizationColumns+` FROM organizations ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list organizations: %w", err)
	}
	defer rows.Close()
	orgs := make([]model.Organization, 0)
	for rows.Next() {
		org, err := scanOrganization(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list organizations: %w", err)
		}
		orgs = append(orgs, org)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list organizations: %w", err)
	}
	return orgs, nil
}

// OrganizationByID returns one organization.
func (s *Store) OrganizationByID(ctx context.Context, id string) (model.Organization, error) {
	return organizationByID(ctx, s.pool, id)
}

// organizationByID is the read itself, so a caller already inside a
// transaction reads the same row through the same query.
func organizationByID(ctx context.Context, q execer, id string) (model.Organization, error) {
	sql := `SELECT ` + organizationColumns + ` FROM organizations WHERE id = $1`
	org, err := scanOrganization(q.QueryRow(ctx, sql, id))
	if notFound(err) {
		return model.Organization{}, fmt.Errorf("store: organization %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Organization{}, fmt.Errorf("store: organization %q: %w", id, err)
	}
	return org, nil
}

// OrganizationByName returns the organization registered under this name.
// The management CLI takes a name where everything else takes an id.
func (s *Store) OrganizationByName(ctx context.Context, name string) (model.Organization, error) {
	q := `SELECT ` + organizationColumns + ` FROM organizations WHERE name = $1`
	org, err := scanOrganization(s.pool.QueryRow(ctx, q, name))
	if notFound(err) {
		return model.Organization{}, fmt.Errorf("store: organization %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.Organization{}, fmt.Errorf("store: organization %q: %w", name, err)
	}
	return org, nil
}

// HostCountsAcrossOrganizations counts the hosts of every organization,
// keyed by organization id. It is what the platform operator's page shows,
// and the one number it shows about an organization it is not a member of.
func (a *AcrossStore) HostCountsAcrossOrganizations(ctx context.Context) (map[string]int, error) {
	counts := make(map[string]int)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT org_id, COUNT(*) FROM hosts GROUP BY org_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			counts[id] = n
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: host counts: %w", err)
	}
	return counts, nil
}

// scanOrganization reads one row of organizationColumns.
func scanOrganization(sc scanner) (model.Organization, error) {
	var org model.Organization
	var disabledAt *time.Time
	if err := sc.Scan(&org.ID, &org.Name, &org.CreatedAt, &org.PlanID, &disabledAt); err != nil {
		return model.Organization{}, err
	}
	org.DisabledAt = timeOf(disabledAt)
	return org, nil
}

// freeID rolls four random bytes until countQuery -- a COUNT(*) of the rows
// holding that id -- comes back zero. Four bytes are ample for the number of
// organizations or hosts a hub holds; the loop is what makes "ample" into
// "certain".
func (s *Store) freeID(ctx context.Context, countQuery string) (string, error) {
	for range 8 {
		id, err := randomHex(4)
		if err != nil {
			return "", err
		}
		var taken int
		if err := s.pool.QueryRow(ctx, countQuery, id).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return id, nil
		}
	}
	return "", fmt.Errorf("store: could not allocate a free id")
}

// expired reports whether an instant has passed, by the store's own clock.
func (s *Store) expired(t time.Time) bool {
	return t.Before(s.now())
}
