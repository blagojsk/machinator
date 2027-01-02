package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAlertLifecycle(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	alert := store.Alert{
		Key:     "unit_failed|" + id + "|nginx.service",
		Kind:    model.EventUnitFailed,
		HostID:  id,
		Subject: "nginx.service",
	}

	t.Run("the first event opens an alert", func(t *testing.T) {
		created, err := org.OpenAlert(ctx, alert)
		if err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		if !created {
			t.Error("OpenAlert created nothing on an empty table")
		}
	})

	t.Run("a repeat while it is open is silent", func(t *testing.T) {
		created, err := org.OpenAlert(ctx, alert)
		if err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		if created {
			t.Error("OpenAlert opened a second alert for the same key")
		}
		if got := count(t, s, `SELECT COUNT(*) FROM alerts`); got != 1 {
			t.Errorf("%d alert rows, want 1", got)
		}
	})

	t.Run("an open alert reads back", func(t *testing.T) {
		open, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		if len(open) != 1 {
			t.Fatalf("OpenAlerts = %+v, want one", open)
		}
		got := open[0]
		if got.Key != alert.Key || got.Kind != alert.Kind || got.HostID != id || got.Subject != alert.Subject {
			t.Errorf("OpenAlerts[0] = %+v, want %+v", got, alert)
		}
		if !got.OpenedAt.Equal(base) {
			t.Errorf("opened_at = %v, want the clock's %v", got.OpenedAt, base)
		}
		if got.ResolvedAt != nil {
			t.Errorf("resolved_at = %v, want nil while it is open", got.ResolvedAt)
		}
		if !got.LastNotified.IsZero() {
			t.Errorf("last_notified = %v, want the zero time", got.LastNotified)
		}
	})

	t.Run("notifying records when", func(t *testing.T) {
		notified := base.Add(time.Minute)
		if err := org.TouchAlert(ctx, alert.Key, notified); err != nil {
			t.Fatalf("TouchAlert: %v", err)
		}
		open, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		if !open[0].LastNotified.Equal(notified) {
			t.Errorf("last_notified = %v, want %v", open[0].LastNotified, notified)
		}
	})

	resolved := base.Add(2 * time.Minute)
	t.Run("the recovery resolves it", func(t *testing.T) {
		existed, err := org.ResolveAlert(ctx, alert.Key, resolved)
		if err != nil {
			t.Fatalf("ResolveAlert: %v", err)
		}
		if !existed {
			t.Error("ResolveAlert found nothing to resolve")
		}
		open, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		if len(open) != 0 {
			t.Errorf("OpenAlerts = %+v, want none", open)
		}
	})

	t.Run("resolving twice finds nothing", func(t *testing.T) {
		existed, err := org.ResolveAlert(ctx, alert.Key, resolved)
		if err != nil {
			t.Fatalf("ResolveAlert: %v", err)
		}
		if existed {
			t.Error("ResolveAlert resolved an alert that was already closed")
		}
	})

	t.Run("touching a closed alert is not found", func(t *testing.T) {
		err := org.TouchAlert(ctx, alert.Key, base)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("the same key can be raised again afterwards", func(t *testing.T) {
		created, err := org.OpenAlert(ctx, alert)
		if err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		if !created {
			t.Error("OpenAlert refused a key whose previous alert was resolved")
		}
		// The resolved row stays: what was raised and when it cleared is history.
		if got := count(t, s, `SELECT COUNT(*) FROM alerts`); got != 2 {
			t.Errorf("%d alert rows, want 2", got)
		}
	})
}

func TestOpenAlerts(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()

	t.Run("an empty table is an empty slice", func(t *testing.T) {
		open, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		if open == nil {
			t.Fatal("OpenAlerts returned nil, want an empty slice")
		}
		if len(open) != 0 {
			t.Errorf("OpenAlerts = %+v, want none", open)
		}
	})

	t.Run("an alert with no host is allowed", func(t *testing.T) {
		// A check belongs to the hub, not to a machine, so host_id is NULL.
		created, err := org.OpenAlert(ctx, store.Alert{
			Key:      "check_down||api",
			Kind:     model.EventCheckDown,
			Subject:  "api",
			OpenedAt: base,
		})
		if err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		if !created {
			t.Fatal("OpenAlert created nothing")
		}
		open, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		if len(open) != 1 || open[0].HostID != "" {
			t.Errorf("OpenAlerts = %+v, want one alert with no host", open)
		}
	})

	t.Run("an alert needs a key", func(t *testing.T) {
		if _, err := org.OpenAlert(ctx, store.Alert{Kind: model.EventCheckDown}); err == nil {
			t.Error("OpenAlert accepted an alert with no key")
		}
	})
}

func TestAlertHolds(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")
	open := func(key, heldBy string) {
		t.Helper()
		created, err := org.OpenAlert(ctx, store.Alert{
			Key: key, Kind: model.EventUnitFailed, HostID: id, Subject: key,
			Severity: model.Critical, Message: "exit code 1", HeldBy: heldBy,
		})
		if err != nil || !created {
			t.Fatalf("OpenAlert(%s) = %v, %v, want created", key, created, err)
		}
	}
	open("held", "aaaaaaaa")
	open("heard", "")

	t.Run("an alert keeps its severity, message and hold", func(t *testing.T) {
		held, err := org.HeldAlerts(ctx)
		if err != nil {
			t.Fatalf("HeldAlerts: %v", err)
		}
		if len(held) != 1 {
			t.Fatalf("HeldAlerts = %+v, want only the held alert", held)
		}
		got := held[0]
		if got.Key != "held" || got.Severity != model.Critical || got.Message != "exit code 1" || got.HeldBy != "aaaaaaaa" {
			t.Errorf("HeldAlerts[0] = %+v, want severity, message and held_by stored", got)
		}
	})

	t.Run("a release is a compare and swap", func(t *testing.T) {
		if ok, err := org.ReleaseAlert(ctx, "held", "bbbbbbbb", base); err != nil || ok {
			t.Fatalf("ReleaseAlert from the wrong snooze = %v, %v, want false", ok, err)
		}
		if ok, err := org.ReleaseAlert(ctx, "heard", "aaaaaaaa", base); err != nil || ok {
			t.Fatalf("ReleaseAlert of an alert nothing holds = %v, %v, want false", ok, err)
		}
		if ok, err := org.MoveAlertHold(ctx, "held", "aaaaaaaa", "cccccccc"); err != nil || !ok {
			t.Fatalf("MoveAlertHold = %v, %v, want true", ok, err)
		}
		if ok, err := org.MoveAlertHold(ctx, "held", "aaaaaaaa", "dddddddd"); err != nil || ok {
			t.Fatalf("MoveAlertHold from a stale snooze = %v, %v, want false", ok, err)
		}
		released := base.Add(time.Hour)
		if ok, err := org.ReleaseAlert(ctx, "held", "cccccccc", released); err != nil || !ok {
			t.Fatalf("ReleaseAlert = %v, %v, want true", ok, err)
		}
		if ok, err := org.ReleaseAlert(ctx, "held", "cccccccc", released); err != nil || ok {
			t.Fatalf("a second ReleaseAlert = %v, %v, want false: the first one notified", ok, err)
		}
		if held, err := org.HeldAlerts(ctx); err != nil || len(held) != 0 {
			t.Fatalf("HeldAlerts after the release = %+v, %v, want none", held, err)
		}
		all, err := org.OpenAlerts(ctx)
		if err != nil {
			t.Fatalf("OpenAlerts: %v", err)
		}
		for _, a := range all {
			if a.Key == "held" && !a.LastNotified.Equal(released) {
				t.Errorf("last_notified = %v, want %v", a.LastNotified, released)
			}
		}
	})

	t.Run("a resolution says whether the alert was held", func(t *testing.T) {
		open("held-again", "aaaaaaaa")
		tests := []struct {
			key         string
			wantExisted bool
			wantHeld    bool
		}{
			{"held-again", true, true},
			{"heard", true, false},
			{"never-opened", false, false},
		}
		for _, tt := range tests {
			existed, held, err := org.ResolveAlertHeld(ctx, tt.key, base)
			if err != nil {
				t.Fatalf("ResolveAlertHeld(%s): %v", tt.key, err)
			}
			if existed != tt.wantExisted || held != tt.wantHeld {
				t.Errorf("ResolveAlertHeld(%s) = %v, %v, want %v, %v", tt.key, existed, held, tt.wantExisted, tt.wantHeld)
			}
		}
		if held, err := org.HeldAlerts(ctx); err != nil || len(held) != 0 {
			t.Errorf("HeldAlerts after resolving = %+v, %v, want none: a resolved alert is not held", held, err)
		}
	})
}

func TestAlertOpen(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	host := addHost(t, org, "web-1")
	other := addHost(t, org, "web-2")
	alert := store.Alert{
		Key: "stack_degraded|" + host + "|shop", Kind: model.EventStackDegraded, HostID: host, Subject: "shop",
	}

	elsewhere, err := s.AddOrganization(ctx, "elsewhere")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}

	ask := func(o *store.OrgStore, kind, hostID, subject string) bool {
		t.Helper()
		open, err := o.AlertOpen(ctx, kind, hostID, subject)
		if err != nil {
			t.Fatalf("AlertOpen: %v", err)
		}
		return open
	}
	tests := []struct {
		name string
		do   func()
		want bool
	}{
		{"no alert", func() {}, false},
		{"after OpenAlert", func() {
			if _, err := org.OpenAlert(ctx, alert); err != nil {
				t.Fatalf("OpenAlert: %v", err)
			}
		}, true},
		{"after ResolveAlert", func() {
			if _, err := org.ResolveAlert(ctx, alert.Key, base); err != nil {
				t.Fatalf("ResolveAlert: %v", err)
			}
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.do()
			if got := ask(org, model.EventStackDegraded, host, "shop"); got != tt.want {
				t.Errorf("AlertOpen = %v, want %v", got, tt.want)
			}
		})
	}

	if _, err := org.OpenAlert(ctx, alert); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	for _, tt := range []struct {
		name                  string
		o                     *store.OrgStore
		kind, hostID, subject string
	}{
		{"another subject", org, model.EventStackDegraded, host, "blog"},
		{"another host", org, model.EventStackDegraded, other, "shop"},
		{"another kind", org, model.EventContainerExited, host, "shop"},
		{"another organization", s.Org(elsewhere.ID), model.EventStackDegraded, host, "shop"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if ask(tt.o, tt.kind, tt.hostID, tt.subject) {
				t.Error("AlertOpen = true, want false")
			}
		})
	}
}

// TestCloseAlertRow covers an alert closed by its id and a close that is taken back.
func TestCloseAlertRow(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	host := addHost(t, org, "web-1")
	open := func(key string) store.Alert {
		t.Helper()
		a := store.Alert{Key: key, Kind: model.EventRuleFired, HostID: host, Subject: key, HeldBy: "snz"}
		if _, err := org.OpenAlert(ctx, a); err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		alerts, err := org.OpenAlertsOnHost(ctx, host)
		if err != nil {
			t.Fatalf("OpenAlertsOnHost: %v", err)
		}
		return alerts[len(alerts)-1]
	}
	rule, err := org.AddAlertRule(ctx, model.AlertRule{Name: "cpu", Metric: model.MetricCPUPercent,
		Op: model.OpGreaterThan, Threshold: 90, Severity: model.Critical, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	fired := func() bool {
		t.Helper()
		st, _, err := org.AlertRuleState(ctx, rule.ID, host)
		if err != nil {
			t.Fatal(err)
		}
		return st.Fired
	}
	elsewhere, err := s.AddOrganization(ctx, "elsewhere")
	if err != nil {
		t.Fatal(err)
	}

	a := open("cpu")
	if err := org.SetAlertRuleState(ctx, rule.ID, host, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if _, closed, err := s.Org(elsewhere.ID).CloseAlert(ctx, a.ID, "", time.Now()); closed || err != nil {
		t.Errorf("another organization closed it: %v, %v", closed, err)
	}
	if _, err := s.Org(elsewhere.ID).AlertByID(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another organization reads it: %v", err)
	}
	got, closed, err := org.CloseAlert(ctx, a.ID, rule.ID, time.Now())
	if err != nil || !closed || got.ResolvedAt == nil || got.HeldBy != "snz" || got.ID != a.ID {
		t.Fatalf("CloseAlert = %+v, %v, %v; want it closed", got, closed, err)
	}
	if fired() {
		t.Error("the rule still counts as fired")
	}
	if _, closed, err := org.CloseAlert(ctx, a.ID, rule.ID, time.Now()); closed || err != nil {
		t.Errorf("a second close = %v, %v; want nothing closed", closed, err)
	}

	if ok, err := org.ReopenAlert(ctx, got, rule.ID); !ok || err != nil {
		t.Fatalf("ReopenAlert = %v, %v", ok, err)
	}
	if !fired() {
		t.Error("the rule does not count as fired after the reopen")
	}
	if ok, err := org.ReopenAlert(ctx, got, rule.ID); ok || err != nil {
		t.Errorf("reopening an open alert = %v, %v; want nothing done", ok, err)
	}

	if _, _, err := org.CloseAlert(ctx, a.ID, rule.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	newer := open("cpu")
	if ok, err := org.ReopenAlert(ctx, got, rule.ID); ok || err != nil {
		t.Errorf("reopening under a newer alert = %v, %v; want nothing done", ok, err)
	}
	if fired() {
		t.Error("a reopen that did nothing set the rule's state")
	}
	alerts, err := org.OpenAlertsOnHost(ctx, host)
	if err != nil || len(alerts) != 1 || alerts[0].ID != newer.ID {
		t.Errorf("open = %+v, %v; want the newer alert alone", alerts, err)
	}
}
