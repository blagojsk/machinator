package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestAddSnooze(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	host := addHost(t, org, "web-1")
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	foreign := addHost(t, s.Org(other.ID), "web-1")
	if _, err := org.AddCheck(ctx, model.Check{
		Name: "api", URL: "http://example.test", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	until := base.Add(time.Hour)

	tests := []struct {
		name    string
		snooze  model.Snooze
		wantErr error
	}{
		{"an org snooze", model.Snooze{Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: until}, nil},
		{"a host snooze", model.Snooze{Level: model.SnoozeHost, HostID: host, Mode: model.SnoozeOn, Until: until}, nil},
		{"a unit's subject snooze", model.Snooze{
			Level: model.SnoozeSubject, HostID: host, Subject: "nginx.service", Mode: model.SnoozeOff, Until: until,
			Reason: "  upgrade ", MinSeverity: model.Critical,
		}, nil},
		{"a check's subject snooze has no host", model.Snooze{
			Level: model.SnoozeSubject, Subject: "api", Mode: model.SnoozeOn, Until: until,
		}, nil},
		{"a unit's subject snooze needs a host", model.Snooze{
			Level: model.SnoozeSubject, Subject: "nginx.service", Mode: model.SnoozeOn, Until: until,
		}, model.ErrInvalidSnooze},
		{"another organization's host", model.Snooze{
			Level: model.SnoozeHost, HostID: foreign, Mode: model.SnoozeOn, Until: until,
		}, store.ErrNotFound},
		{"a host level without a host", model.Snooze{Level: model.SnoozeHost, Mode: model.SnoozeOn, Until: until},
			model.ErrInvalidSnooze},
		{"an unknown level", model.Snooze{Level: "service", Mode: model.SnoozeOn, Until: until}, model.ErrInvalidSnooze},
		{"an unknown mode", model.Snooze{Level: model.SnoozeOrg, Mode: "mute", Until: until}, model.ErrInvalidSnooze},
		{"until in the past", model.Snooze{Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: base},
			model.ErrInvalidSnooze},
		{"until 30 days ahead", model.Snooze{
			Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: base.Add(model.MaxSnooze),
		}, nil},
		{"until past 30 days", model.Snooze{
			Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: base.Add(model.MaxSnooze + time.Second),
		}, model.ErrInvalidSnooze},
		{"an unknown floor", model.Snooze{
			Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: until, MinSeverity: "fatal",
		}, model.ErrInvalidSnooze},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.snooze.CreatedBy = "token:ops"
			got, err := org.AddSnooze(ctx, tt.snooze)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("AddSnooze error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("AddSnooze: %v", err)
			}
			if len(got.ID) != 8 || !got.CreatedAt.Equal(base) || !got.Active || got.Held == nil {
				t.Errorf("AddSnooze = %+v, want an 8 character id, created_at base, active, held []", got)
			}
			back, err := org.SnoozeByID(ctx, got.ID)
			if err != nil {
				t.Fatalf("SnoozeByID: %v", err)
			}
			if back.Level != tt.snooze.Level || back.HostID != tt.snooze.HostID || back.Mode != tt.snooze.Mode ||
				!back.Until.Equal(tt.snooze.Until) || back.MinSeverity != tt.snooze.MinSeverity ||
				back.CreatedBy != "token:ops" {
				t.Errorf("SnoozeByID = %+v, want what was added: %+v", back, tt.snooze)
			}
			if tt.snooze.Reason != "" && back.Reason != "upgrade" {
				t.Errorf("reason = %q, want it trimmed to upgrade", back.Reason)
			}
		})
	}
}

func TestSnoozeListingAndOrganizations(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	theirs := s.Org(other.ID)

	add := func(o *store.OrgStore, at time.Time, until time.Time) model.Snooze {
		t.Helper()
		s.Clock = func() time.Time { return at }
		defer func() { s.Clock = func() time.Time { return base } }()
		got, err := o.AddSnooze(ctx, model.Snooze{Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: until})
		if err != nil {
			t.Fatalf("AddSnooze: %v", err)
		}
		return got
	}
	// An ended snooze has to be written while its until was still ahead.
	ended := add(org, base.Add(-2*time.Hour), base.Add(-time.Minute))
	old := add(org, base.Add(-3*time.Hour), base.Add(-time.Hour))
	older := add(org, base.Add(-2*time.Hour), base.Add(time.Hour))
	newer := add(org, base.Add(-time.Hour), base.Add(2*time.Hour))
	foreign := add(theirs, base, base.Add(time.Hour))

	t.Run("active snoozes come first, newest first, then the ended", func(t *testing.T) {
		got, err := org.ListSnoozes(ctx)
		if err != nil {
			t.Fatalf("ListSnoozes: %v", err)
		}
		var ids []string
		for _, sn := range got {
			ids = append(ids, sn.ID)
		}
		want := []string{newer.ID, older.ID, ended.ID, old.ID}
		if len(got) != 4 || !got[0].Active || !got[1].Active || got[2].Active || got[3].Active {
			t.Fatalf("ListSnoozes ids = %v active = %v, want two active then two ended", ids, got)
		}
		if got[0].ID != want[0] || got[1].ID != want[1] {
			t.Errorf("ListSnoozes ids = %v, want the active ones %v first", ids, want[:2])
		}
	})

	t.Run("ActiveSnoozes leaves the ended out", func(t *testing.T) {
		got, err := org.ActiveSnoozes(ctx, base)
		if err != nil {
			t.Fatalf("ActiveSnoozes: %v", err)
		}
		if len(got) != 2 {
			t.Errorf("ActiveSnoozes = %d snoozes, want 2", len(got))
		}
		later, err := org.ActiveSnoozes(ctx, base.Add(90*time.Minute))
		if err != nil {
			t.Fatalf("ActiveSnoozes: %v", err)
		}
		if len(later) != 1 || later[0].ID != newer.ID {
			t.Errorf("ActiveSnoozes an hour and a half on = %+v, want only the newer one", later)
		}
	})

	t.Run("another organization's snooze is not found", func(t *testing.T) {
		if _, err := org.RemoveSnooze(ctx, foreign.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RemoveSnooze(foreign) error = %v, want ErrNotFound", err)
		}
		if _, err := org.SnoozeByID(ctx, foreign.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SnoozeByID(foreign) error = %v, want ErrNotFound", err)
		}
		if got := count(t, s, `SELECT COUNT(*) FROM snoozes WHERE id = $1`, foreign.ID); got != 1 {
			t.Errorf("the foreign snooze rows = %d, want it untouched", got)
		}
	})

	t.Run("removing returns what was removed", func(t *testing.T) {
		got, err := org.RemoveSnooze(ctx, newer.ID)
		if err != nil {
			t.Fatalf("RemoveSnooze: %v", err)
		}
		if got.ID != newer.ID || got.Level != model.SnoozeOrg {
			t.Errorf("RemoveSnooze = %+v, want the newer snooze", got)
		}
		if _, err := org.RemoveSnooze(ctx, newer.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RemoveSnooze again error = %v, want ErrNotFound", err)
		}
	})
}

func TestRemovingAHostRemovesItsSnoozes(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	host := addHost(t, org, "web-1")
	if _, err := org.AddSnooze(ctx, model.Snooze{
		Level: model.SnoozeHost, HostID: host, Mode: model.SnoozeOn, Until: base.Add(time.Hour),
	}); err != nil {
		t.Fatalf("AddSnooze: %v", err)
	}
	if err := org.RemoveHost(ctx, host); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	if got := count(t, s, `SELECT COUNT(*) FROM snoozes`); got != 0 {
		t.Errorf("%d snoozes left after the host went, want 0", got)
	}
}

func TestHeldAlertsAcrossOrganizations(t *testing.T) {
	s, orgA := newStore(t)
	ctx := context.Background()
	b, err := s.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := s.Org(b.ID)

	// Each snooze is written while its until is still ahead, then the clock moves on.
	hold := func(o *store.OrgStore, key string, until time.Time) string {
		t.Helper()
		sn, err := o.AddSnooze(ctx, model.Snooze{Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: until})
		if err != nil {
			t.Fatalf("AddSnooze: %v", err)
		}
		if _, err := o.OpenAlert(ctx, store.Alert{
			Key: key, Kind: model.EventCheckDown, Subject: key, Severity: model.Critical, Message: "down", HeldBy: sn.ID,
		}); err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
		return sn.ID
	}
	hold(orgA, "a-ended", base.Add(time.Minute))
	hold(orgB, "b-ended", base.Add(2*time.Minute))
	hold(orgA, "a-running", base.Add(time.Hour))
	gone := hold(orgB, "b-removed", base.Add(time.Hour))
	if _, err := orgB.RemoveSnooze(ctx, gone); err != nil {
		t.Fatalf("RemoveSnooze: %v", err)
	}
	if _, err := orgA.OpenAlert(ctx, store.Alert{Key: "a-plain", Kind: model.EventCheckDown, Subject: "a-plain"}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	// A resolved alert is never released.
	hold(orgA, "a-resolved", base.Add(time.Minute))
	if _, err := orgA.ResolveAlert(ctx, "a-resolved", base); err != nil {
		t.Fatalf("ResolveAlert: %v", err)
	}

	got, err := s.Across().HeldAlertsAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("HeldAlertsAcrossOrganizations: %v", err)
	}
	orgOf := map[string]string{}
	for _, r := range got {
		orgOf[r.Alert.Key] = r.OrgID
	}
	// The running holder is returned too: the sweep decides it again, and decideAgain keeps an unchanged hold.
	want := map[string]string{"a-ended": orgA.OrgID(), "b-ended": b.ID, "a-running": orgA.OrgID(), "b-removed": b.ID}
	if len(orgOf) != len(want) {
		t.Fatalf("held = %v, want %v", orgOf, want)
	}
	for k, o := range want {
		if orgOf[k] != o {
			t.Errorf("held[%s] org = %q, want %q (all: %v)", k, orgOf[k], o, orgOf)
		}
	}
	for _, r := range got {
		if r.Alert.Severity != model.Critical || r.Alert.Message != "down" || r.Alert.HeldBy == "" {
			t.Errorf("held %s = %+v, want severity, message and held_by carried", r.Alert.Key, r.Alert)
		}
	}
}

func TestPruneDeletesSnoozesThatEndedLongAgo(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	// Each snooze is written while its until is ahead; the clock then moves to the day it is pruned.
	add := func(until time.Time) string {
		t.Helper()
		sn, err := org.AddSnooze(ctx, model.Snooze{Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: until})
		if err != nil {
			t.Fatalf("AddSnooze: %v", err)
		}
		return sn.ID
	}
	day := 24 * time.Hour
	old := add(base.Add(time.Hour))
	recent := add(base.Add(2 * time.Hour))
	running := add(base.Add(10 * day))
	s.Clock = func() time.Time { return base.Add(time.Hour + model.SnoozeKeep + time.Minute) }
	// Only the first has been over for more than a week; the second ended an hour later.
	if _, err := s.Across().PruneAcrossOrganizations(ctx, base, base, base); err != nil {
		t.Fatalf("PruneAcrossOrganizations: %v", err)
	}
	for id, want := range map[string]bool{old: false, recent: true, running: true} {
		_, err := org.SnoozeByID(ctx, id)
		if kept := err == nil; kept != want {
			t.Errorf("snooze %s kept = %v (%v), want %v", id, kept, err, want)
		}
	}
}
