package alert

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// snoozeAt is one snooze of a scenario, written ago before base so two of
// them have the created_at order the case is about.
type snoozeAt struct {
	ago time.Duration
	sn  model.Snooze
}

// snoozeFixture is a store whose clock is frozen at base, one host, a webhook
// channel that records every notification, and a notifier on the same clock.
type snoozeFixture struct {
	s      *store.Store
	orgID  string
	org    *store.OrgStore
	hostID string
	rec    *recorder
	n      *Notifier
}

func newSnoozeFixture(t *testing.T) *snoozeFixture {
	t.Helper()
	s, orgID, org := storetest.OrgFixture(t)
	s.Clock = func() time.Time { return base }
	rec := newRecorder()
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	addWebhookChannel(t, org, srv.URL, model.Info)
	if _, err := org.AddCheck(context.Background(), model.Check{
		Name: "api", URL: "http://api.test", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	return &snoozeFixture{s: s, orgID: orgID, org: org, hostID: addHost(t, org, "web-1"), rec: rec, n: newNotifier(t, s)}
}

// snooze stores sn as if added ago before base, until an hour after base.
func (f *snoozeFixture) snooze(t *testing.T, ago time.Duration, sn model.Snooze) model.Snooze {
	t.Helper()
	f.s.Clock = func() time.Time { return base.Add(-ago) }
	defer func() { f.s.Clock = func() time.Time { return base } }()
	if sn.Mode == "" {
		sn.Mode = model.SnoozeOn
	}
	if sn.Until.IsZero() {
		sn.Until = base.Add(time.Hour)
	}
	created, err := f.org.AddSnooze(context.Background(), sn)
	if err != nil {
		t.Fatalf("AddSnooze(%+v): %v", sn, err)
	}
	return created
}

func (f *snoozeFixture) alert(t *testing.T, key string) store.Alert {
	t.Helper()
	open, err := f.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	for _, a := range open {
		if a.Key == key {
			return a
		}
	}
	t.Fatalf("no open alert %q in %+v", key, open)
	return store.Alert{}
}

func TestASnoozeHoldsAnOpening(t *testing.T) {
	// The unit's event, the host's own offline event and a check's event, each with the severity it carries.
	unitFailed := func(host string) model.Event {
		return model.Event{Kind: model.EventUnitFailed, HostID: host, Subject: "shop.service",
			Message: "exit code 1", Severity: model.Critical, At: base}
	}
	checkDown := func(severity model.Severity) func(string) model.Event {
		return func(string) model.Event {
			return model.Event{Kind: model.EventCheckDown, Subject: "api", Message: "503", Severity: severity, At: base}
		}
	}
	tests := []struct {
		name      string
		snoozes   func(host string) []snoozeAt
		event     func(host string) model.Event
		wantPosts int
	}{
		{"no snooze", func(string) []snoozeAt { return nil }, unitFailed, 1},
		{"an org snooze", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeOrg}}}
		}, unitFailed, 0},
		{"a host snooze", func(h string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h}}}
		}, unitFailed, 0},
		{"a subject snooze for the unit", func(h string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeSubject, HostID: h, Subject: "shop.service"}}}
		}, unitFailed, 0},
		{"a subject snooze for another unit", func(h string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeSubject, HostID: h, Subject: "nginx.service"}}}
		}, unitFailed, 1},
		{"a host snooze of another host", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: "OTHER"}}}
		}, unitFailed, 1},
		{"an unsnooze for the unit under a host snooze made before it", func(h string) []snoozeAt {
			return []snoozeAt{
				{2 * time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h}},
				{time.Minute, model.Snooze{Level: model.SnoozeSubject, HostID: h, Subject: "shop.service", Mode: model.SnoozeOff}},
			}
		}, unitFailed, 1},
		{"an unsnooze for the unit under a host snooze made after it", func(h string) []snoozeAt {
			return []snoozeAt{
				{2 * time.Minute, model.Snooze{Level: model.SnoozeSubject, HostID: h, Subject: "shop.service", Mode: model.SnoozeOff}},
				{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h}},
			}
		}, unitFailed, 1},
		{"a host unsnooze under an org snooze", func(h string) []snoozeAt {
			return []snoozeAt{
				{2 * time.Minute, model.Snooze{Level: model.SnoozeOrg}},
				{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h, Mode: model.SnoozeOff}},
			}
		}, unitFailed, 1},
		{"two snoozes at one level, the later one an unsnooze", func(h string) []snoozeAt {
			return []snoozeAt{
				{2 * time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h}},
				{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h, Mode: model.SnoozeOff}},
			}
		}, unitFailed, 1},
		{"two snoozes at one level, the later one a snooze", func(h string) []snoozeAt {
			return []snoozeAt{
				{2 * time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h, Mode: model.SnoozeOff}},
				{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h}},
			}
		}, unitFailed, 0},
		{"a severity floor the event reaches", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeOrg, MinSeverity: model.Critical}}}
		}, checkDown(model.Critical), 1},
		{"a severity floor the event stays under", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeOrg, MinSeverity: model.Critical}}}
		}, checkDown(model.Warning), 0},
		{"a check under an org snooze", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeOrg}}}
		}, checkDown(model.Critical), 0},
		{"a host snooze never covers a check", func(h string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: h}}}
		}, checkDown(model.Critical), 1},
		{"a check's own subject snooze", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeSubject, Subject: "api"}}}
		}, checkDown(model.Critical), 0},
		{"an org snooze never holds a request for a person", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeOrg}}}
		}, func(string) model.Event {
			return model.Event{Kind: model.EventRunbookPending, Subject: "rollout", Message: "waiting", Severity: model.Warning, At: base}
		}, 1},
		{"an org snooze never holds a lapsed subscription", func(string) []snoozeAt {
			return []snoozeAt{{time.Minute, model.Snooze{Level: model.SnoozeOrg}}}
		}, func(string) model.Event {
			return model.Event{Kind: model.EventSubscriptionLapsed, Message: "lapsed", Severity: model.Critical, At: base}
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSnoozeFixture(t)
			var made []model.Snooze
			for _, sa := range tt.snoozes(f.hostID) {
				if sa.sn.HostID == "OTHER" {
					sa.sn.HostID = addHost(t, f.org, "web-2")
				}
				made = append(made, f.snooze(t, sa.ago, sa.sn))
			}
			e := tt.event(f.hostID)
			if err := f.n.Handle(context.Background(), f.orgID, e); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if got := f.rec.count(); got != tt.wantPosts {
				t.Fatalf("notifications = %d, want %d", got, tt.wantPosts)
			}
			a := f.alert(t, alertKey(e.Kind, e.HostID, e.Subject))
			if a.Severity != e.Severity || a.Message != e.Message {
				t.Errorf("alert severity/message = %q/%q, want %q/%q kept for a later release", a.Severity, a.Message, e.Severity, e.Message)
			}
			if held := a.HeldBy != ""; held != (tt.wantPosts == 0) {
				t.Errorf("held_by = %q with %d notifications, want held only when nothing was sent", a.HeldBy, tt.wantPosts)
			}
			if tt.wantPosts == 0 && !a.LastNotified.IsZero() {
				t.Errorf("last_notified = %v for an alert nobody heard", a.LastNotified)
			}
			if a.HeldBy != "" {
				found := false
				for _, sn := range made {
					found = found || sn.ID == a.HeldBy
				}
				if !found {
					t.Errorf("held_by = %q, want one of the snoozes added", a.HeldBy)
				}
			}
		})
	}
}

func TestASnoozeThatHasEndedHoldsNothing(t *testing.T) {
	f := newSnoozeFixture(t)
	f.snooze(t, time.Minute, model.Snooze{Level: model.SnoozeOrg, Until: base.Add(time.Minute)})
	later, err := New(f.s, Config{Clock: func() time.Time { return base.Add(2 * time.Minute) }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	e := model.Event{Kind: model.EventUnitFailed, HostID: f.hostID, Subject: "shop.service", Severity: model.Critical, At: base}
	if err := later.Handle(context.Background(), f.orgID, e); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := f.rec.count(); got != 1 {
		t.Errorf("notifications = %d, want 1: the snooze ended a minute ago", got)
	}
}

func TestAnotherOrganizationsSnoozeHoldsNothing(t *testing.T) {
	f := newSnoozeFixture(t)
	other, err := f.s.AddOrganization(context.Background(), "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := f.s.Org(other.ID).AddSnooze(context.Background(), model.Snooze{
		Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: base.Add(time.Hour),
	}); err != nil {
		t.Fatalf("AddSnooze: %v", err)
	}
	e := model.Event{Kind: model.EventUnitFailed, HostID: f.hostID, Subject: "shop.service", Severity: model.Critical, At: base}
	if err := f.n.Handle(context.Background(), f.orgID, e); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := f.rec.count(); got != 1 {
		t.Errorf("notifications = %d, want 1: the snooze is the other organization's", got)
	}
}

func TestAResolutionFollowsWhatTheOpeningDid(t *testing.T) {
	failed := func(host string) model.Event {
		return model.Event{Kind: model.EventUnitFailed, HostID: host, Subject: "shop.service",
			Message: "exit code 1", Severity: model.Critical, At: base}
	}
	recovered := func(host string) model.Event {
		return model.Event{Kind: model.EventUnitRecovered, HostID: host, Subject: "shop.service",
			Message: "active", Severity: model.Info, At: base.Add(time.Minute)}
	}

	t.Run("a held alert resolves silently", func(t *testing.T) {
		f := newSnoozeFixture(t)
		f.snooze(t, time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: f.hostID})
		ctx := context.Background()
		if err := f.n.Handle(ctx, f.orgID, failed(f.hostID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if err := f.n.Handle(ctx, f.orgID, recovered(f.hostID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := f.rec.count(); got != 0 {
			t.Errorf("notifications = %d, want none: nobody heard it open", got)
		}
		if open, _ := f.org.OpenAlerts(ctx); len(open) != 0 {
			t.Errorf("open alerts = %+v, want it resolved all the same", open)
		}
	})

	t.Run("a held alert resolves silently even once the snooze is gone", func(t *testing.T) {
		f := newSnoozeFixture(t)
		sn := f.snooze(t, time.Minute, model.Snooze{Level: model.SnoozeHost, HostID: f.hostID})
		ctx := context.Background()
		if err := f.n.Handle(ctx, f.orgID, failed(f.hostID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if _, err := f.org.RemoveSnooze(ctx, sn.ID); err != nil {
			t.Fatalf("RemoveSnooze: %v", err)
		}
		if err := f.n.Handle(ctx, f.orgID, recovered(f.hostID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := f.rec.count(); got != 0 {
			t.Errorf("notifications = %d, want none: the alert's held_by decides, not the snoozes now", got)
		}
	})

	t.Run("a notified alert resolves loudly during a snooze", func(t *testing.T) {
		f := newSnoozeFixture(t)
		ctx := context.Background()
		if err := f.n.Handle(ctx, f.orgID, failed(f.hostID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		f.snooze(t, time.Minute, model.Snooze{Level: model.SnoozeOrg})
		if err := f.n.Handle(ctx, f.orgID, recovered(f.hostID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if got := f.rec.count(); got != 2 {
			t.Fatalf("notifications = %d, want 2: the all-clear of an alert that notified", got)
		}
		if !f.rec.last(t).Resolved {
			t.Error("the last notification is not the resolution")
		}
	})

	t.Run("a request for a person is resolved loudly under an org snooze", func(t *testing.T) {
		f := newSnoozeFixture(t)
		f.snooze(t, time.Minute, model.Snooze{Level: model.SnoozeOrg})
		ctx := context.Background()
		for _, kind := range []string{model.EventRunbookPending, model.EventRunbookDecided} {
			e := model.Event{Kind: kind, Subject: "rollout", Message: "x", Severity: model.Warning, At: base}
			if err := f.n.Handle(ctx, f.orgID, e); err != nil {
				t.Fatalf("Handle(%s): %v", kind, err)
			}
		}
		if got := f.rec.count(); got != 2 {
			t.Errorf("notifications = %d, want 2: neither the request nor its decision is held", got)
		}
	})
}

func TestReleaseBuildsTheNotificationFromTheAlert(t *testing.T) {
	f := newSnoozeFixture(t)
	opened := base.Add(-20 * 24 * time.Hour)
	// The event that opened this alert was pruned long ago: only the alert itself remains.
	a := store.Alert{
		Key: alertKey(model.EventUnitFailed, f.hostID, "shop.service"), Kind: model.EventUnitFailed,
		HostID: f.hostID, Subject: "shop.service", OpenedAt: opened, Severity: model.Critical, Message: "exit code 1",
	}
	f.n.Release(context.Background(), f.orgID, a)
	if got := f.rec.count(); got != 1 {
		t.Fatalf("notifications = %d, want 1", got)
	}
	p := f.rec.last(t)
	if !p.Released || p.Resolved {
		t.Errorf("released = %v, resolved = %v, want released only", p.Released, p.Resolved)
	}
	if want := "[CRITICAL] web-1: unit shop.service failed — exit code 1"; p.Text != want {
		t.Errorf("Text = %q, want %q", p.Text, want)
	}
	if p.Severity != model.Critical || p.Host != "web-1" || !p.Event.At.Equal(opened) || p.Event.Kind != model.EventUnitFailed {
		t.Errorf("payload = %+v, want the alert's severity, host, opened_at and kind", p)
	}
}
