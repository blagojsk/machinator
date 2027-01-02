package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const snoozeColumns = `id, level, host_id, subject, mode, until, reason, min_severity, created_by, created_at`

const countSnooze = `SELECT COUNT(*) FROM snoozes WHERE id = $1`

// AddSnooze stores a snooze and returns it with the id and created_at the
// store assigned. It validates what a snooze can say on its own
// ([model.Snooze.Validate]) and then what only the organization can: a host
// must be one of its hosts, and a subject snooze with no host must name one of
// its checks, since a unit or a container is only ever on a host. Both are
// checked here and not in the caller because the management CLI writes
// through here too.
func (o *OrgStore) AddSnooze(ctx context.Context, s model.Snooze) (model.Snooze, error) {
	now := o.st.now()
	s.Subject = strings.TrimSpace(s.Subject)
	s.Reason = strings.TrimSpace(s.Reason)
	if err := s.Validate(now); err != nil {
		return model.Snooze{}, fmt.Errorf("store: %w", err)
	}
	id, err := o.freeID(ctx, countSnooze)
	if err != nil {
		return model.Snooze{}, fmt.Errorf("store: add snooze: %w", err)
	}
	s.ID, s.CreatedAt = id, now
	s.Until = stored(s.Until)
	err = o.within(ctx, func(tx pgx.Tx) error {
		if s.HostID != "" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM hosts WHERE org_id = $1 AND id = $2`,
				o.orgID, s.HostID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("host %q: %w", s.HostID, ErrNotFound)
			}
		}
		if s.Level == model.SnoozeSubject && s.HostID == "" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM checks WHERE org_id = $1 AND name = $2`,
				o.orgID, s.Subject).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("%w: a subject snooze without a host names a check, and %q is not one",
					model.ErrInvalidSnooze, s.Subject)
			}
		}
		const q = `INSERT INTO snoozes (` + snoozeColumns + `, org_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`
		_, err := tx.Exec(ctx, q, s.ID, string(s.Level), nullString(s.HostID), nullString(s.Subject),
			string(s.Mode), s.Until, nullString(s.Reason), nullString(string(s.MinSeverity)),
			s.CreatedBy, s.CreatedAt, o.orgID)
		return err
	})
	if err != nil {
		return model.Snooze{}, fmt.Errorf("store: add snooze: %w", err)
	}
	s.Active = s.Until.After(now)
	s.Held = []model.HeldAlert{}
	return s, nil
}

// SnoozeByID returns the snooze with this id in this organization. A snooze
// another organization holds is not found.
func (o *OrgStore) SnoozeByID(ctx context.Context, id string) (model.Snooze, error) {
	var s model.Snooze
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + snoozeColumns + ` FROM snoozes WHERE org_id = $1 AND id = $2`
		var err error
		s, err = scanSnooze(tx.QueryRow(ctx, q, o.orgID, id), o.st.now())
		return err
	})
	if notFound(err) {
		return model.Snooze{}, fmt.Errorf("store: snooze %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Snooze{}, fmt.Errorf("store: snooze %q: %w", id, err)
	}
	return s, nil
}

// RemoveSnooze deletes a snooze and returns what it was, so the caller can
// name it: after the delete there is nothing left to ask. A snooze another
// organization holds is not found.
func (o *OrgStore) RemoveSnooze(ctx context.Context, id string) (model.Snooze, error) {
	var s model.Snooze
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `DELETE FROM snoozes WHERE org_id = $1 AND id = $2 RETURNING ` + snoozeColumns
		var err error
		s, err = scanSnooze(tx.QueryRow(ctx, q, o.orgID, id), o.st.now())
		return err
	})
	if notFound(err) {
		return model.Snooze{}, fmt.Errorf("store: snooze %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Snooze{}, fmt.Errorf("store: remove snooze %q: %w", id, err)
	}
	return s, nil
}

// ListSnoozes returns the organization's snoozes, active ones first, each
// group newest first. Held is left empty: which alerts a snooze holds is
// [OrgStore.HeldAlerts]'s to say.
func (o *OrgStore) ListSnoozes(ctx context.Context) ([]model.Snooze, error) {
	now := o.st.now()
	const q = `SELECT ` + snoozeColumns + ` FROM snoozes WHERE org_id = $1
		ORDER BY until > $2 DESC, created_at DESC, id`
	return o.readSnoozes(ctx, now, q, o.orgID, stored(now))
}

// ActiveSnoozes returns the organization's snoozes whose until is after now,
// which is the set precedence is decided from.
func (o *OrgStore) ActiveSnoozes(ctx context.Context, now time.Time) ([]model.Snooze, error) {
	const q = `SELECT ` + snoozeColumns + ` FROM snoozes WHERE org_id = $1 AND until > $2
		ORDER BY created_at DESC, id`
	return o.readSnoozes(ctx, now, q, o.orgID, stored(now))
}

func (o *OrgStore) readSnoozes(ctx context.Context, now time.Time, q string, args ...any) ([]model.Snooze, error) {
	snoozes := make([]model.Snooze, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanSnooze(rows, now)
			if err != nil {
				return err
			}
			snoozes = append(snoozes, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list snoozes: %w", err)
	}
	return snoozes, nil
}

// AttachHeld sets each snooze's Held to the alerts whose held_by is its id,
// oldest first as alerts arrive, and leaves [] on a snooze that holds none, so
// a caller never meets a null.
func AttachHeld(snoozes []model.Snooze, held []Alert) {
	byID := make(map[string]*model.Snooze, len(snoozes))
	for i := range snoozes {
		snoozes[i].Held = []model.HeldAlert{}
		byID[snoozes[i].ID] = &snoozes[i]
	}
	for _, a := range held {
		if sn, ok := byID[a.HeldBy]; ok {
			sn.Held = append(sn.Held, model.HeldAlert{
				Kind: a.Kind, HostID: a.HostID, Subject: a.Subject, Severity: a.Severity, OpenedAt: a.OpenedAt,
			})
		}
	}
}

// OrgAlert is an open alert the release sweep found, with the organization it
// belongs to.
type OrgAlert struct {
	OrgID string
	Alert Alert
}

// HeldAlertsAcrossOrganizations returns every open alert of every
// organization that is held by some snooze, ended, gone or still running, so
// the caller can decide each one again against the snoozes active now: a
// snooze that ended or was removed or pruned (held_by has no foreign key) has
// let its alerts go, and an unsnooze written behind the hub's back has changed
// what decides. It is the one snooze read that crosses organizations, because
// it serves one ticker; the caller decides each alert again through that
// alert's own organization.
func (a *AcrossStore) HeldAlertsAcrossOrganizations(ctx context.Context) ([]OrgAlert, error) {
	const q = `SELECT a.org_id, ` + alertColumnsQualified + `
		FROM alerts a
		WHERE a.resolved_at IS NULL AND a.held_by IS NOT NULL
		ORDER BY a.org_id, a.opened_at, a.id`
	var found []OrgAlert
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r OrgAlert
			var hostID *string
			var resolved, notified *time.Time
			var severity string
			var heldBy *string
			al := &r.Alert
			err := rows.Scan(&r.OrgID, &al.ID, &al.Key, &al.Kind, &hostID, &al.Subject, &al.OpenedAt, &resolved,
				&notified, &severity, &al.Message, &heldBy)
			if err != nil {
				return err
			}
			al.HostID, al.ResolvedAt, al.LastNotified = stringOf(hostID), resolved, timeOf(notified)
			al.Severity, al.HeldBy = model.Severity(severity), stringOf(heldBy)
			found = append(found, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: held alerts: %w", err)
	}
	return found, nil
}

// alertColumnsQualified is alertColumns with every column named through the
// alerts alias a, for a query that joins another table.
const alertColumnsQualified = `a.id, a.key, a.kind, a.host_id, a.subject, a.opened_at, a.resolved_at, a.last_notified,
		a.severity, a.message, a.held_by`

// scanSnooze reads one row of snoozeColumns. Active is derived from now and
// Held is an empty list, so no caller meets a null.
func scanSnooze(sc scanner, now time.Time) (model.Snooze, error) {
	var s model.Snooze
	var level, mode string
	var hostID, subject, reason, minSeverity *string
	if err := sc.Scan(&s.ID, &level, &hostID, &subject, &mode, &s.Until, &reason, &minSeverity,
		&s.CreatedBy, &s.CreatedAt); err != nil {
		return model.Snooze{}, err
	}
	s.Level, s.Mode = model.SnoozeLevel(level), model.SnoozeMode(mode)
	s.HostID, s.Subject, s.Reason = stringOf(hostID), stringOf(subject), stringOf(reason)
	s.MinSeverity = model.Severity(stringOf(minSeverity))
	s.Active = s.Until.After(now)
	s.Held = []model.HeldAlert{}
	return s, nil
}
