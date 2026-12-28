package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// units and containers hold a snapshot, not a history: the current state of
// every unit and container on a host, replaced whole on every report. What
// changed between two snapshots is an event, and events are the history.

const unitColumns = `name, description, load_state, active_state, sub_state`

const containerColumns = `id, name, image, state, status, created, labels, health, exit_code, restart_policy`

// The snapshot is inserted as one statement over parallel arrays rather than
// with COPY. A host reports hundreds of units and they differ only in their
// values, so the whole snapshot should travel in one round trip -- but COPY
// FROM is refused outright by PostgreSQL on a table with row-level security,
// and every table here has it. unnest over one array per column is the same
// single round trip in an INSERT the policies can check.
const insertUnits = `INSERT INTO units (org_id, host_id, name, description, load_state, active_state, sub_state)
	SELECT $1, $2, * FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[])`

// labels travels as a text[] of JSON-encoded objects, one per container, and
// is cast to jsonb per row here rather than as a jsonb[] array parameter --
// there is no Go value pgx encodes as one, and a text[] cast elementwise is
// the same single round trip without needing it.
const insertContainers = `INSERT INTO containers
		(org_id, host_id, id, name, image, state, status, created, labels, health, exit_code, restart_policy)
	SELECT $1, $2, u.id, u.name, u.image, u.state, u.status, u.created, u.labels::jsonb, u.health, u.exit_code,
		u.restart_policy
	FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::timestamptz[], $9::text[],
		$10::text[], $11::int[], $12::text[])
		AS u(id, name, image, state, status, created, labels, health, exit_code, restart_policy)`

// ReplaceUnits swaps a host's unit snapshot for a new one and returns the
// snapshot it replaced, so the caller can diff the two and turn each difference
// into an event. Both halves happen in one transaction: a reader never sees the
// gap where the old snapshot is gone and the new one is not yet there, and a
// failure half way leaves the old snapshot intact.
func (o *OrgStore) ReplaceUnits(ctx context.Context, hostID string, units []model.Unit) ([]model.Unit, error) {
	var previous []model.Unit
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		if previous, err = o.readUnits(ctx, tx, hostID, ""); err != nil {
			return err
		}
		const clear = `DELETE FROM units WHERE org_id = $1 AND host_id = $2`
		if _, err := tx.Exec(ctx, clear, o.orgID, hostID); err != nil {
			return err
		}
		if len(units) == 0 {
			return nil
		}
		names := make([]string, len(units))
		descriptions := make([]string, len(units))
		loadStates := make([]string, len(units))
		activeStates := make([]string, len(units))
		subStates := make([]string, len(units))
		for i, u := range units {
			names[i] = u.Name
			descriptions[i] = u.Description
			loadStates[i] = u.LoadState
			activeStates[i] = u.ActiveState
			subStates[i] = u.SubState
		}
		// The primary key (host_id, name) still holds -- a report naming the
		// same unit twice is malformed and says so.
		_, err = tx.Exec(ctx, insertUnits, o.orgID, hostID,
			names, descriptions, loadStates, activeStates, subStates)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: replace units for host %q: %w", hostID, err)
	}
	return previous, nil
}

// Units returns a host's units, sorted by name. An empty activeState returns
// them all; "failed" is the one every caller asks for.
func (o *OrgStore) Units(ctx context.Context, hostID, activeState string) ([]model.Unit, error) {
	var units []model.Unit
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		units, err = o.readUnits(ctx, tx, hostID, activeState)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: units for host %q: %w", hostID, err)
	}
	return units, nil
}

// UnitsOnHosts returns the units of several hosts in one read, keyed by host id and sorted by name. A host that is not
// the organization's, or has none, is absent.
func (o *OrgStore) UnitsOnHosts(ctx context.Context, hostIDs []string) (map[string][]model.Unit, error) {
	out := make(map[string][]model.Unit)
	if len(hostIDs) == 0 {
		return out, nil
	}
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT host_id, `+unitColumns+` FROM units
			WHERE org_id = $1 AND host_id = ANY($2) ORDER BY host_id, name`, o.orgID, hostIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hostID string
			var u model.Unit
			if err := rows.Scan(&hostID, &u.Name, &u.Description, &u.LoadState, &u.ActiveState, &u.SubState); err != nil {
				return err
			}
			out[hostID] = append(out[hostID], u)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: units on hosts: %w", err)
	}
	return out, nil
}

// readUnits is the one unit query, run on whichever scoped transaction its
// caller opened.
func (o *OrgStore) readUnits(ctx context.Context, q querier, hostID, activeState string) ([]model.Unit, error) {
	query := `SELECT ` + unitColumns + ` FROM units WHERE org_id = $1 AND host_id = $2`
	args := []any{o.orgID, hostID}
	if activeState != "" {
		args = append(args, activeState)
		query += fmt.Sprintf(` AND active_state = $%d`, len(args))
	}
	query += ` ORDER BY name`
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	units := make([]model.Unit, 0)
	for rows.Next() {
		var u model.Unit
		if err := rows.Scan(&u.Name, &u.Description, &u.LoadState, &u.ActiveState, &u.SubState); err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, rows.Err()
}

// ReplaceContainers swaps a host's container snapshot for a new one and returns
// the snapshot it replaced, exactly as ReplaceUnits does for units.
func (o *OrgStore) ReplaceContainers(ctx context.Context, hostID string, cs []model.Container) ([]model.Container, error) {
	var previous []model.Container
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		if previous, err = o.readContainers(ctx, tx, hostID, ""); err != nil {
			return err
		}
		const clear = `DELETE FROM containers WHERE org_id = $1 AND host_id = $2`
		if _, err := tx.Exec(ctx, clear, o.orgID, hostID); err != nil {
			return err
		}
		if len(cs) == 0 {
			return nil
		}
		ids := make([]string, len(cs))
		names := make([]string, len(cs))
		images := make([]string, len(cs))
		states := make([]string, len(cs))
		statuses := make([]string, len(cs))
		// A pointer per element, because a container Docker has not said the
		// creation time of writes NULL rather than year 1.
		created := make([]*time.Time, len(cs))
		labels := make([]string, len(cs))
		healths := make([]string, len(cs))
		exitCodes := make([]*int, len(cs))
		policies := make([]*string, len(cs))
		for i, c := range cs {
			healths[i] = c.Health
			exitCodes[i] = c.ExitCode
			if c.RestartPolicy != "" {
				policies[i] = &cs[i].RestartPolicy
			}
			ids[i] = c.ID
			names[i] = c.Name
			images[i] = c.Image
			states[i] = c.State
			statuses[i] = c.Status
			if !c.Created.IsZero() {
				at := stored(c.Created)
				created[i] = &at
			}
			encoded, err := encodeLabels(c.Labels)
			if err != nil {
				return err
			}
			labels[i] = string(encoded)
		}
		_, err = tx.Exec(ctx, insertContainers, o.orgID, hostID,
			ids, names, images, states, statuses, created, labels, healths, exitCodes, policies)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: replace containers for host %q: %w", hostID, err)
	}
	return previous, nil
}

// Containers returns a host's containers, sorted by name. An empty state
// returns them all.
func (o *OrgStore) Containers(ctx context.Context, hostID, state string) ([]model.Container, error) {
	var cs []model.Container
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		cs, err = o.readContainers(ctx, tx, hostID, state)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: containers for host %q: %w", hostID, err)
	}
	return cs, nil
}

// ContainersOnHosts returns the containers of several hosts in one read, keyed by host id and sorted by name. A host
// that is not the organization's, or has none, is absent.
func (o *OrgStore) ContainersOnHosts(ctx context.Context, hostIDs []string) (map[string][]model.Container, error) {
	out := make(map[string][]model.Container)
	if len(hostIDs) == 0 {
		return out, nil
	}
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT host_id, `+containerColumns+` FROM containers
			WHERE org_id = $1 AND host_id = ANY($2) ORDER BY host_id, name`, o.orgID, hostIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hostID string
			var c model.Container
			var created *time.Time
			var labels []byte
			var policy *string
			if err := rows.Scan(&hostID, &c.ID, &c.Name, &c.Image, &c.State, &c.Status, &created, &labels,
				&c.Health, &c.ExitCode, &policy); err != nil {
				return err
			}
			c.Created = timeOf(created)
			if policy != nil {
				c.RestartPolicy = *policy
			}
			if c.Labels, err = decodeLabels(labels); err != nil {
				return fmt.Errorf("decode labels: %w", err)
			}
			out[hostID] = append(out[hostID], c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: containers on hosts: %w", err)
	}
	return out, nil
}

// readContainers is the one container query, run on whichever scoped
// transaction its caller opened.
func (o *OrgStore) readContainers(ctx context.Context, q querier, hostID, state string) ([]model.Container, error) {
	query := `SELECT ` + containerColumns + ` FROM containers WHERE org_id = $1 AND host_id = $2`
	args := []any{o.orgID, hostID}
	if state != "" {
		args = append(args, state)
		query += fmt.Sprintf(` AND state = $%d`, len(args))
	}
	query += ` ORDER BY name`
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cs := make([]model.Container, 0)
	for rows.Next() {
		var c model.Container
		// Docker reports when a container was created; a snapshot taken before
		// it said so leaves the column NULL.
		var created *time.Time
		var labels []byte
		var policy *string
		if err := rows.Scan(&c.ID, &c.Name, &c.Image, &c.State, &c.Status, &created, &labels, &c.Health, &c.ExitCode,
			&policy); err != nil {
			return nil, err
		}
		if policy != nil {
			c.RestartPolicy = *policy
		}
		c.Created = timeOf(created)
		decoded, err := decodeLabels(labels)
		if err != nil {
			return nil, fmt.Errorf("decode labels: %w", err)
		}
		c.Labels = decoded
		cs = append(cs, c)
	}
	return cs, rows.Err()
}

// encodeLabels turns a container's labels into the JSON the labels column
// holds. A nil map is the empty object, never SQL NULL: the column is NOT
// NULL and a reader is promised an object, the same rule encodeSource and
// encodeSettings follow for applications.
func encodeLabels(labels map[string]string) ([]byte, error) {
	if labels == nil {
		labels = map[string]string{}
	}
	body, err := json.Marshal(labels)
	if err != nil {
		return nil, fmt.Errorf("store: encode labels: %w", err)
	}
	return body, nil
}

// decodeLabels reads the labels column back into a map, empty rather than
// nil when the column carried none.
func decodeLabels(raw []byte) (map[string]string, error) {
	labels := map[string]string{}
	if len(raw) == 0 {
		return labels, nil
	}
	if err := json.Unmarshal(raw, &labels); err != nil {
		return nil, err
	}
	return labels, nil
}
