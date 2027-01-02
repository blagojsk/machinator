package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Snoozes hold notifications, never events: an event is recorded and its
// alert opens and resolves as ever, and the notifier (internal/hub/alert)
// asks model.DecideSnooze whether this opening notifies. What lives here is
// everything after: adding, removing and listing snoozes, and deciding a held
// alert again whenever the answer may have changed -- a snooze added, a snooze
// removed, a snooze that ended.
//
// A held alert is the only state. Nothing is kept in memory, so a hub restart
// loses nothing: the next sweep finds whatever is due.

// AlertReleaser notifies about a held alert that has been let through. The
// alert notifier implements it; the service discovers it with a type
// assertion on the EventHandler it was given, the same seam ChannelTester
// uses, so the notifier stays downstream of the service. A handler without
// it still has the alert's held_by cleared; nobody is told.
type AlertReleaser interface {
	Release(ctx context.Context, orgID string, a store.Alert)
}

// SnoozeRequest is what adds a snooze: the same fields on the API, in the MCP
// tool and in `snooze add --remote`, so one method turns them into a snooze.
type SnoozeRequest struct {
	Level       string // org, host or subject
	Host        string // an id or a name; for host, and for subject except a check
	Subject     string // for subject: a unit, container or check name
	Mode        string // snooze (the default) or unsnooze
	Until       string // an RFC 3339 time; exactly one of Until and For
	For         string // a Go duration
	Reason      string
	MinSeverity string
}

// ListSnoozes returns the organization's snoozes, active ones first, each with
// the open alerts it currently holds. It needs no scope: it is a read.
func (s *Service) ListSnoozes(ctx context.Context, p model.Principal) ([]model.Snooze, error) {
	org := s.org(p)
	snoozes, err := org.ListSnoozes(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.fillHeld(ctx, org, snoozes); err != nil {
		return nil, err
	}
	return snoozes, nil
}

// fillHeld sets each snooze's Held to the open alerts whose held_by is it,
// leaving [] where there are none.
func (s *Service) fillHeld(ctx context.Context, org *store.OrgStore, snoozes []model.Snooze) error {
	held, err := org.HeldAlerts(ctx)
	if err != nil {
		return err
	}
	store.AttachHeld(snoozes, held)
	return nil
}

// AddSnooze stores a snooze and records who added it, then decides again every
// held alert it covers: an unsnooze added for a held, failing unit notifies at
// once. It needs the act scope, since it changes what the hub does.
func (s *Service) AddSnooze(ctx context.Context, p model.Principal, req SnoozeRequest) (model.Snooze, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Snooze{}, err
	}
	if !p.Has(model.ScopeAct) {
		return model.Snooze{}, fmt.Errorf("%w: adding a snooze needs the act scope", ErrForbidden)
	}
	now := s.now()
	until, err := req.EndsAt(now)
	if err != nil {
		return model.Snooze{}, err
	}
	sn := model.Snooze{
		Level:       model.SnoozeLevel(req.Level),
		Subject:     req.Subject,
		Mode:        model.SnoozeMode(req.Mode),
		Until:       until,
		Reason:      req.Reason,
		MinSeverity: model.Severity(req.MinSeverity),
		CreatedBy:   p.Actor(),
	}
	if sn.Mode == "" {
		sn.Mode = model.SnoozeOn
	}
	if req.Host != "" {
		host, err := s.ResolveHost(ctx, p, req.Host)
		if err != nil {
			return model.Snooze{}, err
		}
		sn.HostID = host.ID
	}
	org := s.org(p)
	created, err := org.AddSnooze(ctx, sn)
	if err != nil {
		return model.Snooze{}, err
	}
	s.action(ctx, p, created.ID, fmt.Sprintf("snooze %s (%s) added by %s until %s",
		created.ID, created.Describe(), p.Actor(), created.Until.Format(time.RFC3339)))

	// The snooze is stored and its action written: a failed read from here on
	// must not turn into an error the caller retries into a duplicate. The
	// sweep decides whatever this missed.
	held, err := org.HeldAlerts(ctx)
	if err != nil {
		s.log.Error("hub: read held alerts after adding a snooze", "snooze", created.ID, "error", err)
	}
	var covered []store.Alert
	for _, a := range held {
		if created.Covers(a.HostID, a.Subject) {
			covered = append(covered, a)
		}
	}
	s.decideAgain(ctx, p.OrgID, covered)

	one := []model.Snooze{created}
	if err := s.fillHeld(ctx, org, one); err != nil {
		s.log.Error("hub: read held alerts of a new snooze", "snooze", created.ID, "error", err)
	}
	return one[0], nil
}

// EndsAt is the instant a request ends at: Until as given, or For from now.
// Exactly one is required; how far ahead it may be is the model's to bound.
func (req SnoozeRequest) EndsAt(now time.Time) (time.Time, error) {
	switch {
	case req.Until != "" && req.For != "":
		return time.Time{}, fmt.Errorf("%w: give until or for, not both", model.ErrInvalidSnooze)
	case req.Until != "":
		t, err := time.Parse(time.RFC3339, req.Until)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: until %q is not an RFC 3339 time", model.ErrInvalidSnooze, req.Until)
		}
		return t, nil
	case req.For != "":
		d, err := time.ParseDuration(req.For)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: for %q is not a duration", model.ErrInvalidSnooze, req.For)
		}
		return now.Add(d), nil
	}
	return time.Time{}, fmt.Errorf("%w: give until or for", model.ErrInvalidSnooze)
}

// RemoveSnooze deletes a snooze, records who did, and decides again the alerts
// it held. It answers with the snooze as it was removed, its held list being
// what it held at that moment. It needs the act scope.
func (s *Service) RemoveSnooze(ctx context.Context, p model.Principal, id string) (model.Snooze, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Snooze{}, err
	}
	if !p.Has(model.ScopeAct) {
		return model.Snooze{}, fmt.Errorf("%w: removing a snooze needs the act scope", ErrForbidden)
	}
	org := s.org(p)
	one := make([]model.Snooze, 1)
	var err error
	if one[0], err = org.SnoozeByID(ctx, id); err != nil {
		return model.Snooze{}, err
	}
	// What it held is a courtesy to the caller: failing to read it is no
	// reason to leave the snooze in place.
	if err := s.fillHeld(ctx, org, one); err != nil {
		s.log.Error("hub: read held alerts of a snooze being removed", "snooze", id, "error", err)
	}
	removed, err := org.RemoveSnooze(ctx, id)
	if err != nil {
		return model.Snooze{}, err
	}
	removed.Held = one[0].Held
	s.action(ctx, p, removed.ID, fmt.Sprintf("snooze %s (%s) removed by %s",
		removed.ID, removed.Describe(), p.Actor()))

	// Removed and recorded: a failed read now is the sweep's to make good.
	held, err := org.HeldAlerts(ctx)
	if err != nil {
		s.log.Error("hub: read held alerts after removing a snooze", "snooze", removed.ID, "error", err)
	}
	var released []store.Alert
	for _, a := range held {
		if a.HeldBy == removed.ID {
			released = append(released, a)
		}
	}
	s.decideAgain(ctx, p.OrgID, released)
	return removed, nil
}

// releaseEndedSnoozes is the one-minute ticker's sweep: every open held alert,
// in any organization, is decided again through its own organization. Those
// whose snooze has ended or is gone are let through; those a snooze still
// holds are left alone by decideAgain unless what decides has changed, which
// is how an unsnooze written straight to the database, or one added between
// an opening's read of the snoozes and its write of the alert, takes effect.
func (s *Service) releaseEndedSnoozes(ctx context.Context) {
	found, err := s.st.Across().HeldAlertsAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: find held alerts", "error", err)
		return
	}
	byOrg := make(map[string][]store.Alert)
	var order []string
	for _, r := range found {
		if _, seen := byOrg[r.OrgID]; !seen {
			order = append(order, r.OrgID)
		}
		byOrg[r.OrgID] = append(byOrg[r.OrgID], r.Alert)
	}
	for _, orgID := range order {
		s.decideAgain(ctx, orgID, byOrg[orgID])
	}
}

// decideAgain decides each held alert once more against the snoozes active
// now. An alert that is now let through notifies once and has its held_by
// cleared; one that is still held has held_by moved to the snooze that now
// decides. Both writes are compare-and-swaps on the held_by the alert was read
// with, so a request and the ticker deciding the same alert notify once
// between them. An alert that resolved in the meantime is not open any more,
// and the swap finds nothing to change.
func (s *Service) decideAgain(ctx context.Context, orgID string, alerts []store.Alert) {
	if len(alerts) == 0 {
		return
	}
	org := s.st.Org(orgID)
	now := s.now()
	snoozes, err := org.ActiveSnoozes(ctx, now)
	if err != nil {
		s.log.Error("hub: read snoozes to decide held alerts", "error", err)
		return
	}
	releaser, _ := s.handler.(AlertReleaser)
	for _, a := range alerts {
		decider := model.DecideSnooze(snoozes, a.HostID, a.Subject, now)
		if decider != nil && decider.Holds(a.Severity) {
			if decider.ID == a.HeldBy {
				continue
			}
			if _, err := org.MoveAlertHold(ctx, a.Key, a.HeldBy, decider.ID); err != nil {
				s.log.Error("hub: move the hold of an alert", "key", a.Key, "error", err)
			}
			continue
		}
		released, err := org.ReleaseAlert(ctx, a.Key, a.HeldBy, now)
		if err != nil {
			s.log.Error("hub: release an alert", "key", a.Key, "error", err)
			continue
		}
		if released && releaser != nil {
			releaser.Release(ctx, orgID, a)
		}
	}
}
