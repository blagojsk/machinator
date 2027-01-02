package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// slugPattern is what a status page's slug may look like: lowercase letters,
// digits and hyphens, with no leading, trailing or doubled hyphen -- the
// shape that reads cleanly in a URL and never needs escaping.
var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

const statusPageColumns = `id, org_id, slug, title, description, enabled, created_at`

// AddStatusPage creates a public status page and its ordered list of checks
// in this organization, and returns it with the id the database assigned.
func (o *OrgStore) AddStatusPage(ctx context.Context, p model.StatusPage) (model.StatusPage, error) {
	p.Slug = strings.TrimSpace(p.Slug)
	p.Title = strings.TrimSpace(p.Title)
	if err := validateStatusPage(p); err != nil {
		return model.StatusPage{}, err
	}
	if err := o.slugAvailable(ctx, p.Slug, 0); err != nil {
		return model.StatusPage{}, fmt.Errorf("store: add status page %q: %w", p.Slug, err)
	}

	var id int64
	err := o.within(ctx, func(tx pgx.Tx) error {
		if err := checksExist(ctx, tx, o.orgID, p.Checks); err != nil {
			return err
		}
		const q = `INSERT INTO status_pages (org_id, slug, title, description, enabled, created_at)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`
		if err := tx.QueryRow(ctx, q, o.orgID, p.Slug, p.Title, p.Description, p.Enabled, o.st.now()).Scan(&id); err != nil {
			return err
		}
		return insertStatusPageChecks(ctx, tx, o.orgID, id, p.Checks)
	})
	if err != nil {
		err = nameTaken(err, "status page %q already exists", p.Slug)
		return model.StatusPage{}, fmt.Errorf("store: add status page %q: %w", p.Slug, err)
	}
	return o.StatusPageByID(ctx, id)
}

// UpdateStatusPage replaces a status page's fields and its check list
// wholesale. There is no partial update: a page has few enough fields that
// "replace everything" and "change one thing" cost a caller the same request
// body, and a partial form would mean guessing whether an omitted Checks
// meant "leave it" or "clear it".
func (o *OrgStore) UpdateStatusPage(ctx context.Context, id int64, p model.StatusPage) (model.StatusPage, error) {
	p.Slug = strings.TrimSpace(p.Slug)
	p.Title = strings.TrimSpace(p.Title)
	if err := validateStatusPage(p); err != nil {
		return model.StatusPage{}, err
	}

	// Existence first, and as its own step: slugAvailable excludes id from
	// its own count, which for an id that names no row in this organization
	// excludes nothing and would otherwise report someone else's matching
	// slug as "already taken" instead of the 404 an unknown id deserves.
	var exists int
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM status_pages WHERE org_id = $1 AND id = $2`, o.orgID, id).Scan(&exists)
	})
	if err != nil {
		return model.StatusPage{}, fmt.Errorf("store: update status page %d: %w", id, err)
	}
	if exists == 0 {
		return model.StatusPage{}, fmt.Errorf("store: update status page %d: %w", id, ErrNotFound)
	}
	if err := o.slugAvailable(ctx, p.Slug, id); err != nil {
		return model.StatusPage{}, fmt.Errorf("store: update status page %d: %w", id, err)
	}

	err = o.within(ctx, func(tx pgx.Tx) error {
		const q = `UPDATE status_pages SET slug = $1, title = $2, description = $3, enabled = $4
			WHERE org_id = $5 AND id = $6`
		tag, err := tx.Exec(ctx, q, p.Slug, p.Title, p.Description, p.Enabled, o.orgID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err := checksExist(ctx, tx, o.orgID, p.Checks); err != nil {
			return err
		}
		return replaceStatusPageChecks(ctx, tx, o.orgID, id, p.Checks)
	})
	if err != nil {
		err = nameTaken(err, "status page %q already exists", p.Slug)
		return model.StatusPage{}, fmt.Errorf("store: update status page %d: %w", id, err)
	}
	return o.StatusPageByID(ctx, id)
}

// ListStatusPages returns the organization's status pages, enabled and
// disabled alike -- the admin list a caller with the act scope manages --
// sorted by slug.
func (o *OrgStore) ListStatusPages(ctx context.Context) ([]model.StatusPage, error) {
	pages := make([]model.StatusPage, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+statusPageColumns+` FROM status_pages WHERE org_id = $1 ORDER BY slug`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanStatusPage(rows)
			if err != nil {
				return err
			}
			pages = append(pages, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range pages {
			ids, err := statusPageCheckIDs(ctx, tx, o.orgID, pages[i].ID)
			if err != nil {
				return err
			}
			pages[i].Checks = ids
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: list status pages: %w", err)
	}
	return pages, nil
}

// StatusPageByID returns the status page with this id in this organization,
// its checks in position order.
func (o *OrgStore) StatusPageByID(ctx context.Context, id int64) (model.StatusPage, error) {
	var p model.StatusPage
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + statusPageColumns + ` FROM status_pages WHERE org_id = $1 AND id = $2`
		var err error
		p, err = scanStatusPage(tx.QueryRow(ctx, q, o.orgID, id))
		if err != nil {
			return err
		}
		p.Checks, err = statusPageCheckIDs(ctx, tx, o.orgID, p.ID)
		return err
	})
	if notFound(err) {
		return model.StatusPage{}, fmt.Errorf("store: status page %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.StatusPage{}, fmt.Errorf("store: status page %d: %w", id, err)
	}
	return p, nil
}

// DeleteStatusPage removes a status page and, through ON DELETE CASCADE, its
// check list.
func (o *OrgStore) DeleteStatusPage(ctx context.Context, id int64) error {
	subject := fmt.Sprintf("store: delete status page %d", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM status_pages WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// slugAvailable checks that slug names no status page other than excludeID,
// across every organization: /status/{slug} carries no organization
// segment, so the slug namespace is the whole hub's, not one tenant's.
// excludeID is 0 for a new page, which excludes nothing.
func (o *OrgStore) slugAvailable(ctx context.Context, slug string, excludeID int64) error {
	var taken int
	err := o.st.Across().within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT COUNT(*) FROM status_pages WHERE slug = $1 AND id <> $2`
		return tx.QueryRow(ctx, q, slug, excludeID).Scan(&taken)
	})
	if err != nil {
		return fmt.Errorf("check slug %q: %w", slug, err)
	}
	if taken > 0 {
		return model.Refused(fmt.Errorf("status page %q already exists", slug))
	}
	return nil
}

// StatusPageBySlugAcrossOrganizations returns the status page at this slug,
// whichever organization holds it, with its checks in position order. It is
// the one legitimate cross-organization read in this package: the public
// path at /status/{slug} carries no credential and no organization to scope
// by, so it is how a visitor's slug is resolved to the organization whose
// checks, summaries and uptime the handler then reads through
// Store.Org(page.OrgID) -- a scoped handle, even for the bypass.
func (a *AcrossStore) StatusPageBySlugAcrossOrganizations(ctx context.Context, slug string) (model.StatusPage, error) {
	var p model.StatusPage
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + statusPageColumns + ` FROM status_pages WHERE slug = $1`
		var err error
		p, err = scanStatusPage(tx.QueryRow(ctx, q, slug))
		if err != nil {
			return err
		}
		p.Checks, err = statusPageCheckIDs(ctx, tx, p.OrgID, p.ID)
		return err
	})
	if notFound(err) {
		return model.StatusPage{}, fmt.Errorf("store: status page %q: %w", slug, ErrNotFound)
	}
	if err != nil {
		return model.StatusPage{}, fmt.Errorf("store: status page %q: %w", slug, err)
	}
	return p, nil
}

// StatusPagesAcrossOrganizations returns every status page of every
// organization, sorted by slug. It is the management CLI's `status-page
// list`: the operator reads the database, not one tenant's pages.
func (a *AcrossStore) StatusPagesAcrossOrganizations(ctx context.Context) ([]model.StatusPage, error) {
	pages := make([]model.StatusPage, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+statusPageColumns+` FROM status_pages ORDER BY slug`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanStatusPage(rows)
			if err != nil {
				return err
			}
			pages = append(pages, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range pages {
			ids, err := statusPageCheckIDs(ctx, tx, pages[i].OrgID, pages[i].ID)
			if err != nil {
				return err
			}
			pages[i].Checks = ids
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: list status pages: %w", err)
	}
	return pages, nil
}

// StatusPageAcrossOrganizations finds a status page by id in whichever
// organization holds it, so the operator's `status-page remove` can then act
// through that organization's own handle. A status page's id is the table's
// own primary key, so unlike a host or a check there is never more than one
// to find.
func (a *AcrossStore) StatusPageAcrossOrganizations(ctx context.Context, id int64) (model.StatusPage, error) {
	var p model.StatusPage
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + statusPageColumns + ` FROM status_pages WHERE id = $1`
		var err error
		p, err = scanStatusPage(tx.QueryRow(ctx, q, id))
		if err != nil {
			return err
		}
		p.Checks, err = statusPageCheckIDs(ctx, tx, p.OrgID, p.ID)
		return err
	})
	if notFound(err) {
		return model.StatusPage{}, fmt.Errorf("store: status page %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.StatusPage{}, fmt.Errorf("store: status page %d: %w", id, err)
	}
	return p, nil
}

// validateStatusPage checks the fields every write of a status page has to
// clear, on the already-trimmed values its caller normalises first.
func validateStatusPage(p model.StatusPage) error {
	switch {
	case p.Slug == "":
		return model.Refused(errors.New("store: status page slug is required"))
	case !slugPattern.MatchString(p.Slug):
		return model.Refused(errors.New("store: status page slug must be lowercase letters, digits and hyphens"))
	case p.Title == "":
		return model.Refused(errors.New("store: status page title is required"))
	}
	return nil
}

// checksExist validates that every id in ids names a real check in this
// organization and that no id repeats. Checking here, in Go, is what turns "a
// check that does not exist" or "a check belonging to another organization"
// into a message the caller's mistake deserves instead of an opaque foreign
// key failure, and what keeps a page from listing the same check twice,
// which the primary key on status_page_checks would refuse anyway but only
// after the first half of the list had already been written.
func checksExist(ctx context.Context, tx pgx.Tx, orgID string, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return model.Refused(fmt.Errorf("store: check %d is listed twice", id))
		}
		seen[id] = true
	}
	var found int
	const q = `SELECT COUNT(*) FROM checks WHERE org_id = $1 AND id = ANY($2)`
	if err := tx.QueryRow(ctx, q, orgID, ids).Scan(&found); err != nil {
		return fmt.Errorf("store: verify checks: %w", err)
	}
	if found != len(ids) {
		return model.Refused(errors.New("store: one or more checks do not exist"))
	}
	return nil
}

// insertStatusPageChecks writes a page's ordered check list. Position is the
// slice index, which is what lets Checks round-trip through the API in the
// order a caller sent it.
func insertStatusPageChecks(ctx context.Context, tx pgx.Tx, orgID string, pageID int64, checkIDs []int64) error {
	const q = `INSERT INTO status_page_checks (org_id, page_id, check_id, position) VALUES ($1, $2, $3, $4)`
	for i, id := range checkIDs {
		if _, err := tx.Exec(ctx, q, orgID, pageID, id, i); err != nil {
			return fmt.Errorf("store: add check %d to status page %d: %w", id, pageID, err)
		}
	}
	return nil
}

// replaceStatusPageChecks is insertStatusPageChecks after clearing whatever
// the page listed before.
func replaceStatusPageChecks(ctx context.Context, tx pgx.Tx, orgID string, pageID int64, checkIDs []int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM status_page_checks WHERE org_id = $1 AND page_id = $2`, orgID, pageID); err != nil {
		return fmt.Errorf("store: clear checks for status page %d: %w", pageID, err)
	}
	return insertStatusPageChecks(ctx, tx, orgID, pageID, checkIDs)
}

// statusPageCheckIDs returns a page's check ids in position order. It takes
// the transaction its caller is already scoped by, rather than opening its
// own, so it can be called for one organization's page or -- from
// AcrossStore, passing the page's own OrgID -- for a page found across all
// of them.
func statusPageCheckIDs(ctx context.Context, tx pgx.Tx, orgID string, pageID int64) ([]int64, error) {
	const q = `SELECT check_id FROM status_page_checks WHERE org_id = $1 AND page_id = $2 ORDER BY position`
	rows, err := tx.Query(ctx, q, orgID, pageID)
	if err != nil {
		return nil, fmt.Errorf("store: checks for status page %d: %w", pageID, err)
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: checks for status page %d: %w", pageID, err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: checks for status page %d: %w", pageID, err)
	}
	return ids, nil
}

// scanStatusPage reads one row of statusPageColumns. Its Checks field is
// left for the caller to fill in with statusPageCheckIDs: every exported
// lookup in this file wants it, but scanning is the one step a list and a
// single row share.
func scanStatusPage(sc scanner) (model.StatusPage, error) {
	var p model.StatusPage
	if err := sc.Scan(&p.ID, &p.OrgID, &p.Slug, &p.Title, &p.Description, &p.Enabled, &p.CreatedAt); err != nil {
		return model.StatusPage{}, err
	}
	return p, nil
}
