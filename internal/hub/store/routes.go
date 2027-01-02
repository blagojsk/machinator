package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const routeColumns = `id, org_id, channel_id, kind, host_id, min_severity`

// AddRoute creates a route from a channel to the events it matches and
// returns it with the id the database assigned. The channel is looked up
// first, scoped to this organization, so a route can never point at a
// channel that does not exist or that belongs to another organization.
func (o *OrgStore) AddRoute(ctx context.Context, r model.Route) (model.Route, error) {
	if r.MinSeverity != model.Info && r.MinSeverity != model.Warning && r.MinSeverity != model.Critical {
		return model.Route{}, model.Refused(fmt.Errorf("store: unknown min_severity %q", r.MinSeverity))
	}
	if _, err := o.ChannelByID(ctx, r.ChannelID); err != nil {
		return model.Route{}, fmt.Errorf("store: add route: channel %d: %w", r.ChannelID, err)
	}
	r.OrgID = o.orgID
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `INSERT INTO routes (org_id, channel_id, kind, host_id, min_severity)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`
		return tx.QueryRow(ctx, q, o.orgID, r.ChannelID, r.Kind, r.HostID, string(r.MinSeverity)).Scan(&r.ID)
	})
	if err != nil {
		return model.Route{}, fmt.Errorf("store: add route: %w", err)
	}
	return r, nil
}

// ListRoutes returns the organization's routes, sorted by id -- the order
// they were created in, which is the order `route list` and the API present
// them.
func (o *OrgStore) ListRoutes(ctx context.Context) ([]model.Route, error) {
	routes := make([]model.Route, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+routeColumns+` FROM routes WHERE org_id = $1 ORDER BY id`, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRoute(rows)
			if err != nil {
				return err
			}
			routes = append(routes, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list routes: %w", err)
	}
	return routes, nil
}

// RouteByID returns the route with this id.
func (o *OrgStore) RouteByID(ctx context.Context, id int64) (model.Route, error) {
	var r model.Route
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + routeColumns + ` FROM routes WHERE org_id = $1 AND id = $2`
		var err error
		r, err = scanRoute(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Route{}, fmt.Errorf("store: route %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Route{}, fmt.Errorf("store: route %d: %w", id, err)
	}
	return r, nil
}

// DeleteRoute removes a route. The channel it pointed at, and any other
// route on that channel, is untouched.
func (o *OrgStore) DeleteRoute(ctx context.Context, id int64) error {
	subject := fmt.Sprintf("store: delete route %d", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM routes WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// RoutesAcrossOrganizations returns every route of every organization,
// sorted by id. It is what the management CLI's `route list` reads: the
// operator sees the whole hub, not one tenant's routes.
func (a *AcrossStore) RoutesAcrossOrganizations(ctx context.Context) ([]model.Route, error) {
	routes := make([]model.Route, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+routeColumns+` FROM routes ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRoute(rows)
			if err != nil {
				return err
			}
			routes = append(routes, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list routes: %w", err)
	}
	return routes, nil
}

// RouteAcrossOrganizations finds a route by id in whichever organization
// holds it, so the operator's `route remove` can act through that
// organization's own handle.
func (a *AcrossStore) RouteAcrossOrganizations(ctx context.Context, id int64) (model.Route, error) {
	var r model.Route
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + routeColumns + ` FROM routes WHERE id = $1`
		var err error
		r, err = scanRoute(tx.QueryRow(ctx, q, id))
		return err
	})
	if notFound(err) {
		return model.Route{}, fmt.Errorf("store: route %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Route{}, fmt.Errorf("store: route %d: %w", id, err)
	}
	return r, nil
}

// scanRoute reads one row of routeColumns.
func scanRoute(sc scanner) (model.Route, error) {
	var r model.Route
	var minSeverity string
	if err := sc.Scan(&r.ID, &r.OrgID, &r.ChannelID, &r.Kind, &r.HostID, &minSeverity); err != nil {
		return model.Route{}, err
	}
	r.MinSeverity = model.Severity(minSeverity)
	return r, nil
}
