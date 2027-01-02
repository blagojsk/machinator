package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const alertColumns = `id, key, kind, host_id, subject, opened_at, resolved_at, last_notified, severity, message, held_by`

// Alert is one raised condition, open until the matching recovery resolves it or a person closes it.
//
// ID names the row, and is what a caller closes an alert by.
// Key is what makes an alert the same alert -- the caller builds it as
// "kind|hostID|subject", so nginx.service failing twice on the same host is one
// alert that was never resolved, not two.
type Alert struct {
	ID           int64
	Key          string
	Kind         string
	HostID       string // "" for an alert that belongs to no host, such as a check
	Subject      string // unit, container or check name
	OpenedAt     time.Time
	ResolvedAt   *time.Time // nil while the alert is open
	LastNotified time.Time
	// Severity and Message are the opening event's own, kept on the alert so a
	// held one can notify weeks later, after retention has pruned the event.
	// They are empty on an alert opened before they existed.
	Severity model.Severity
	Message  string
	// HeldBy is the id of the snooze that held this alert's opening
	// notification, and "" when it notified. It has no foreign key: a snooze
	// that is gone counts as ended.
	HeldBy string
}

// OpenAlert raises an alert and reports whether it created one. A key that
// already has an open alert is left alone and created is false, which is how
// the second and the hundredth "unit failed" event stay silent while the first
// notifies.
func (o *OrgStore) OpenAlert(ctx context.Context, a Alert) (bool, error) {
	if a.Key == "" {
		return false, errors.New("store: alert key is required")
	}
	if a.OpenedAt.IsZero() {
		a.OpenedAt = o.st.now()
	}
	// The partial unique index -- unique on (org_id, key) among the rows where
	// resolved_at IS NULL -- is what "one open alert per key" means, so the
	// conflict clause names it by repeating its WHERE. Doing it in one statement
	// is what makes the check and the insert atomic; a read followed by an
	// insert would leave room for two notifications about the same outage.
	const q = `INSERT INTO alerts (org_id, key, kind, host_id, subject, opened_at, last_notified,
			severity, message, held_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (org_id, key) WHERE resolved_at IS NULL DO NOTHING`
	var created bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, o.orgID, a.Key, a.Kind, nullString(a.HostID),
			a.Subject, stored(a.OpenedAt), nullTime(a.LastNotified), string(a.Severity), a.Message,
			nullString(a.HeldBy))
		created = tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: open alert %q: %w", a.Key, err)
	}
	return created, nil
}

// ResolveAlert closes the open alert with this key and reports whether there
// was one. A recovery for something that was never raised is not an error --
// it is the ordinary case after a hub restart.
func (o *OrgStore) ResolveAlert(ctx context.Context, key string, at time.Time) (bool, error) {
	if at.IsZero() {
		at = o.st.now()
	}
	const q = `UPDATE alerts SET resolved_at = $1 WHERE org_id = $2 AND key = $3 AND resolved_at IS NULL`
	var resolved bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, stored(at), o.orgID, key)
		resolved = tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: resolve alert %q: %w", key, err)
	}
	return resolved, nil
}

// ResolveAlertHeld is ResolveAlert that also says whether the alert it closed
// was held by a snooze at that moment: a resolution is silent if and only if
// it was. The state is read by the same statement that closes the alert, so
// a release racing the resolution cannot be read twice.
func (o *OrgStore) ResolveAlertHeld(ctx context.Context, key string, at time.Time) (existed, held bool, err error) {
	if at.IsZero() {
		at = o.st.now()
	}
	const q = `UPDATE alerts SET resolved_at = $1 WHERE org_id = $2 AND key = $3 AND resolved_at IS NULL
		RETURNING held_by`
	err = o.within(ctx, func(tx pgx.Tx) error {
		var heldBy *string
		err := tx.QueryRow(ctx, q, stored(at), o.orgID, key).Scan(&heldBy)
		if notFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		existed, held = true, heldBy != nil
		return nil
	})
	if err != nil {
		return false, false, fmt.Errorf("store: resolve alert %q: %w", key, err)
	}
	return existed, held, nil
}

// ReleaseAlert lets the open alert with this key notify: it clears held_by and
// sets last_notified, but only while held_by is still from, and reports
// whether it did. The condition is what makes it a compare-and-swap, so the
// ticker and a request deciding the same alert notify once between them.
func (o *OrgStore) ReleaseAlert(ctx context.Context, key, from string, notifiedAt time.Time) (bool, error) {
	if notifiedAt.IsZero() {
		notifiedAt = o.st.now()
	}
	const q = `UPDATE alerts SET held_by = NULL, last_notified = $1
		WHERE org_id = $2 AND key = $3 AND resolved_at IS NULL AND held_by = $4`
	var released bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, stored(notifiedAt), o.orgID, key, from)
		released = tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: release alert %q: %w", key, err)
	}
	return released, nil
}

// MoveAlertHold hands the open alert with this key from the snooze from to the
// snooze to, and reports whether it did: a snooze that still holds it after
// another ended or was removed. It is a compare-and-swap on from, like
// [OrgStore.ReleaseAlert].
func (o *OrgStore) MoveAlertHold(ctx context.Context, key, from, to string) (bool, error) {
	const q = `UPDATE alerts SET held_by = $1
		WHERE org_id = $2 AND key = $3 AND resolved_at IS NULL AND held_by = $4`
	var moved bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, to, o.orgID, key, from)
		moved = tag.RowsAffected() > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("store: move hold of alert %q: %w", key, err)
	}
	return moved, nil
}

// HeldAlerts returns the organization's open alerts a snooze holds, oldest
// first.
func (o *OrgStore) HeldAlerts(ctx context.Context) ([]Alert, error) {
	const q = `SELECT ` + alertColumns + ` FROM alerts
		WHERE org_id = $1 AND resolved_at IS NULL AND held_by IS NOT NULL ORDER BY opened_at, id`
	alerts := make([]Alert, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAlert(rows)
			if err != nil {
				return err
			}
			alerts = append(alerts, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: held alerts: %w", err)
	}
	return alerts, nil
}

// AlertOpen reports whether an unresolved alert of this kind exists for the host and subject. It reads the alert's
// own columns, so the key's format stays with whoever builds it.
func (o *OrgStore) AlertOpen(ctx context.Context, kind, hostID, subject string) (bool, error) {
	const q = `SELECT EXISTS (SELECT 1 FROM alerts
		WHERE org_id = $1 AND kind = $2 AND host_id IS NOT DISTINCT FROM $3 AND subject = $4 AND resolved_at IS NULL)`
	var open bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, kind, nullString(hostID), subject).Scan(&open)
	})
	if err != nil {
		return false, fmt.Errorf("store: alert open %s|%s|%s: %w", kind, hostID, subject, err)
	}
	return open, nil
}

// AlertByID returns one of the organization's alerts, open or resolved, or ErrNotFound.
func (o *OrgStore) AlertByID(ctx context.Context, id int64) (Alert, error) {
	var a Alert
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		a, err = scanAlert(tx.QueryRow(ctx, `SELECT `+alertColumns+` FROM alerts WHERE org_id = $1 AND id = $2`, o.orgID, id))
		return err
	})
	if notFound(err) {
		return Alert{}, fmt.Errorf("store: alert %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Alert{}, fmt.Errorf("store: alert %d: %w", id, err)
	}
	return a, nil
}

// CloseAlert resolves the open alert with this id and returns it as it now stands, held_by as it was at that moment;
// closed is false when it was not open. A rule's alert names its rule, whose fired state on the alert's host goes in
// the same transaction: with it the rule would wait for the breach to end before it fires again.
func (o *OrgStore) CloseAlert(ctx context.Context, id int64, ruleID string, at time.Time) (a Alert, closed bool, err error) {
	if at.IsZero() {
		at = o.st.now()
	}
	const q = `UPDATE alerts SET resolved_at = $1 WHERE org_id = $2 AND id = $3 AND resolved_at IS NULL
		RETURNING ` + alertColumns
	err = o.within(ctx, func(tx pgx.Tx) error {
		row, err := scanAlert(tx.QueryRow(ctx, q, stored(at), o.orgID, id))
		if notFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if ruleID != "" {
			const q = `DELETE FROM alert_rule_state WHERE org_id = $1 AND rule_id = $2 AND host_id = $3`
			if _, err := tx.Exec(ctx, q, o.orgID, ruleID, nullString(row.HostID)); err != nil {
				return err
			}
		}
		a, closed = row, true
		return nil
	})
	if err != nil {
		return Alert{}, false, fmt.Errorf("store: close alert %d: %w", id, err)
	}
	return a, closed, nil
}

// ReopenAlert takes back a CloseAlert and reports whether it did: not when another alert is open under the key by now.
// A rule's fired state comes back with it, so that the rule still clears the alert.
func (o *OrgStore) ReopenAlert(ctx context.Context, a Alert, ruleID string) (bool, error) {
	const q = `UPDATE alerts SET resolved_at = NULL WHERE org_id = $1 AND id = $2 AND resolved_at IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM alerts n WHERE n.org_id = $1 AND n.key = $3 AND n.resolved_at IS NULL)`
	var reopened bool
	err := o.within(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, o.orgID, a.ID, a.Key)
		if err != nil {
			return err
		}
		if reopened = tag.RowsAffected() > 0; !reopened || ruleID == "" {
			return nil
		}
		const state = `INSERT INTO alert_rule_state (org_id, rule_id, host_id, breached_since, fired)
			VALUES ($1, $2, $3, $4, true) ON CONFLICT (rule_id, host_id) DO UPDATE SET fired = true`
		_, err = tx.Exec(ctx, state, o.orgID, ruleID, nullString(a.HostID), stored(a.OpenedAt))
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "alerts_one_open_per_key" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: reopen alert %d: %w", a.ID, err)
	}
	return reopened, nil
}

// OpenAlertsOnHost is OpenAlerts for the alerts of one host.
func (o *OrgStore) OpenAlertsOnHost(ctx context.Context, hostID string) ([]Alert, error) {
	return o.openAlerts(ctx, ` AND host_id = $2`, hostID)
}

// OpenAlerts returns the organization's alerts that have not been resolved,
// oldest first.
func (o *OrgStore) OpenAlerts(ctx context.Context) ([]Alert, error) {
	return o.openAlerts(ctx, "")
}

func (o *OrgStore) openAlerts(ctx context.Context, where string, args ...any) ([]Alert, error) {
	q := `SELECT ` + alertColumns + ` FROM alerts
		WHERE org_id = $1 AND resolved_at IS NULL` + where + ` ORDER BY opened_at, id`
	alerts := make([]Alert, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, append([]any{o.orgID}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAlert(rows)
			if err != nil {
				return err
			}
			alerts = append(alerts, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: open alerts: %w", err)
	}
	return alerts, nil
}

// TouchAlert records that the open alert with this key was notified about.
func (o *OrgStore) TouchAlert(ctx context.Context, key string, notifiedAt time.Time) error {
	subject := fmt.Sprintf("store: touch alert %q", key)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE alerts SET last_notified = $1 WHERE org_id = $2 AND key = $3 AND resolved_at IS NULL`
		tag, err := tx.Exec(ctx, q, nullTime(notifiedAt), o.orgID, key)
		return tag.RowsAffected(), err
	})
}

// scanAlert reads one row of alertColumns.
func scanAlert(sc scanner) (Alert, error) {
	var a Alert
	var hostID *string
	// An alert that is open has no resolved_at, and one nobody has been told
	// about yet has no last_notified: both are NULL columns.
	var resolved, notified *time.Time
	var severity string
	var heldBy *string
	err := sc.Scan(&a.ID, &a.Key, &a.Kind, &hostID, &a.Subject, &a.OpenedAt, &resolved, &notified,
		&severity, &a.Message, &heldBy)
	if err != nil {
		return Alert{}, err
	}
	a.Severity = model.Severity(severity)
	a.HeldBy = stringOf(heldBy)
	a.HostID = stringOf(hostID)
	a.LastNotified = timeOf(notified)
	// ResolvedAt is a pointer in the struct too, because "not resolved" is a
	// state a caller tests for rather than a time it formats.
	a.ResolvedAt = resolved
	return a, nil
}
