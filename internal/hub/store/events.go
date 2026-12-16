package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// Event limits. A caller that asks for nothing gets a screenful; a caller that
// asks for everything gets a page, because an event log grows without bound and
// an unbounded query is how one becomes a memory problem.
const (
	defaultEventLimit = 100
	maxEventLimit     = 1000
)

const eventColumns = `id, at, host_id, kind, subject, message, severity, actor`

// EventFilter narrows a read of the event log. The zero value means "the newest
// events, whatever they are about".
type EventFilter struct {
	HostID  string    // "" for every host
	Kind    string    // "" for every kind
	Subject string    // "" for every subject; incident_summary and RestoreOutcomeSince set it
	Since   time.Time // the zero time for no lower bound
	Limit   int       // zero or less for 100; more than 1000 is capped
}

// AddEvent records something that happened and returns it with the id the
// database assigned. An event with no time is stamped from the store's clock,
// and one with no severity counts as informational.
func (o *OrgStore) AddEvent(ctx context.Context, e model.Event) (model.Event, error) {
	e = o.prepareEvent(e)
	err := o.within(ctx, func(tx pgx.Tx) error { return o.insertEvent(ctx, tx, &e) })
	if err != nil {
		return model.Event{}, fmt.Errorf("store: add event %q: %w", e.Kind, err)
	}
	return e, nil
}

// prepareEvent stamps a time and a severity on an event that has none.
func (o *OrgStore) prepareEvent(e model.Event) model.Event {
	if e.At.IsZero() {
		e.At = o.st.now()
	} else {
		// Normalise to what the row will hold, so the returned event equals the
		// one a later read produces.
		e.At = stored(e.At)
	}
	if e.Severity == "" {
		e.Severity = model.Info
	}
	return e
}

// insertEvent writes a prepared event in tx and sets the id the database assigned. RETURNING is how the id comes
// back: PostgreSQL has no last-insert-id to ask for afterwards, and another connection's insert would be racing it.
func (o *OrgStore) insertEvent(ctx context.Context, tx pgx.Tx, e *model.Event) error {
	const q = `INSERT INTO events (org_id, at, host_id, kind, subject, message, severity, actor)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`
	return tx.QueryRow(ctx, q, o.orgID, e.At, nullString(e.HostID),
		e.Kind, e.Subject, e.Message, string(e.Severity), e.Actor).Scan(&e.ID)
}

// Events returns the organization's event log, newest first.
func (o *OrgStore) Events(ctx context.Context, f EventFilter) ([]model.Event, error) {
	query := `SELECT ` + eventColumns + ` FROM events WHERE org_id = $1`
	args := []any{o.orgID}
	// PostgreSQL numbers its placeholders, and the number is the argument's
	// position: len(args) right after the append, which is what lets each
	// optional clause below append the same way with no special case for the
	// first condition.
	if f.HostID != "" {
		args = append(args, f.HostID)
		query += fmt.Sprintf(` AND host_id = $%d`, len(args))
	}
	if f.Kind != "" {
		args = append(args, f.Kind)
		query += fmt.Sprintf(` AND kind = $%d`, len(args))
	}
	if f.Subject != "" {
		args = append(args, f.Subject)
		query += fmt.Sprintf(` AND subject = $%d`, len(args))
	}
	if !f.Since.IsZero() {
		args = append(args, stored(f.Since))
		query += fmt.Sprintf(` AND at >= $%d`, len(args))
	}
	// The id breaks ties in at. Two events written in the same instant are
	// ordinary -- one report can fail three units at once -- and without the
	// tie-break their order would be whatever the index felt like.
	args = append(args, eventLimit(f.Limit))
	query += fmt.Sprintf(` ORDER BY at DESC, id DESC LIMIT $%d`, len(args))

	events := make([]model.Event, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanEvent(rows)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: events: %w", err)
	}
	return events, nil
}

// EventSeverityCounts is how many events of each severity landed at or after
// since -- an aggregate in the database rather than Events' own capped row
// list, since fleet_overview promises counts for the whole last hour and an
// organization producing more than Events' cap in it would otherwise be
// undercounted.
func (o *OrgStore) EventSeverityCounts(ctx context.Context, since time.Time) (map[model.Severity]int, error) {
	const q = `SELECT severity, COUNT(*) FROM events WHERE org_id = $1 AND at >= $2 GROUP BY severity`
	counts := make(map[model.Severity]int, 3)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, stored(since))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var severity string
			var n int
			if err := rows.Scan(&severity, &n); err != nil {
				return err
			}
			counts[model.Severity(severity)] = n
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: event severity counts: %w", err)
	}
	return counts, nil
}

// CountInvitationEmailsSince is how many invitation emails the organization's action events record as sent at or
// after since: the events whose message begins "invited " and ends "; email sent".
func (o *OrgStore) CountInvitationEmailsSince(ctx context.Context, since time.Time) (int, error) {
	const q = `SELECT COUNT(*) FROM events WHERE org_id = $1 AND kind = $2 AND at >= $3
		AND left(message, 8) = 'invited ' AND right(message, 12) = '; email sent'`
	var n int
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, model.EventAction, stored(since)).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count invitation emails: %w", err)
	}
	return n, nil
}

// EventsForIncident returns every event naming hostID or subject at or after
// f.Since, newest first, with no cap: incident_summary promises every event
// in its window, unlike Events, which every other caller of it -- the
// dashboard and GET /api/events among them -- asks of a screenful.
func (o *OrgStore) EventsForIncident(ctx context.Context, f EventFilter) ([]model.Event, error) {
	query := `SELECT ` + eventColumns + ` FROM events WHERE org_id = $1`
	args := []any{o.orgID}
	if f.HostID != "" {
		args = append(args, f.HostID)
		query += fmt.Sprintf(` AND host_id = $%d`, len(args))
	}
	if f.Subject != "" {
		args = append(args, f.Subject)
		query += fmt.Sprintf(` AND subject = $%d`, len(args))
	}
	if !f.Since.IsZero() {
		args = append(args, stored(f.Since))
		query += fmt.Sprintf(` AND at >= $%d`, len(args))
	}
	query += ` ORDER BY at DESC, id DESC`

	events := make([]model.Event, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanEvent(rows)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: events for incident: %w", err)
	}
	return events, nil
}

// EventCursor names one event by its place in the export's order, `at` and
// then `id`. Exporting after a cursor reads the events that sort strictly
// later, so a run of events sharing one instant is read through however it is
// cut. The zero value names no event and bounds nothing.
type EventCursor struct {
	At time.Time
	ID int64
}

// IsZero reports whether the cursor bounds nothing.
func (c EventCursor) IsZero() bool {
	return c.At.IsZero() && c.ID == 0
}

// EventsForExport streams the organization's events at or after since,
// oldest first, calling fn once per row, and only those that sort after
// cursor when it is not the zero value. It is the audit trail export's
// shape: a caller writes each row to a response or a file as it arrives
// rather than holding the whole log in memory, and unlike Events it applies
// no limit -- an export names what it wants by since, not by count.
func (o *OrgStore) EventsForExport(
	ctx context.Context, since time.Time, cursor EventCursor, fn func(model.Event) error) error {
	query := `SELECT ` + eventColumns + ` FROM events WHERE org_id = $1`
	args := []any{o.orgID}
	if !since.IsZero() {
		args = append(args, stored(since))
		query += fmt.Sprintf(` AND at >= $%d`, len(args))
	}
	if !cursor.IsZero() {
		args = append(args, stored(cursor.At), cursor.ID)
		query += fmt.Sprintf(` AND (at, id) > ($%d, $%d)`, len(args)-1, len(args))
	}
	query += ` ORDER BY at ASC, id ASC`
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanEvent(rows)
			if err != nil {
				return err
			}
			if err := fn(e); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("store: export events: %w", err)
	}
	return nil
}

// eventLimit applies the default and the cap.
func eventLimit(n int) int {
	if n <= 0 {
		return defaultEventLimit
	}
	if n > maxEventLimit {
		return maxEventLimit
	}
	return n
}

// scanEvent reads one row of eventColumns.
func scanEvent(sc scanner) (model.Event, error) {
	var e model.Event
	// host_id is NULL for an event that belongs to no host, and model.Event
	// spells that as the empty string.
	var hostID *string
	var severity string
	if err := sc.Scan(&e.ID, &e.At, &hostID, &e.Kind, &e.Subject, &e.Message, &severity, &e.Actor); err != nil {
		return model.Event{}, err
	}
	e.HostID = stringOf(hostID)
	e.Severity = model.Severity(severity)
	return e, nil
}
