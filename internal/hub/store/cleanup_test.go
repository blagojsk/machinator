package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// sameCleanupSchedule compares two schedules field by field: Kinds is a
// slice, which the == a plain struct comparison would otherwise want
// cannot use.
func sameCleanupSchedule(a, b model.CleanupSchedule) bool {
	if a.ID != b.ID || a.OrgID != b.OrgID || a.HostID != b.HostID || a.EveryHours != b.EveryHours ||
		a.WhenDiskOver != b.WhenDiskOver || a.Enabled != b.Enabled || !a.LastRun.Equal(b.LastRun) {
		return false
	}
	if len(a.Kinds) != len(b.Kinds) {
		return false
	}
	for i := range a.Kinds {
		if a.Kinds[i] != b.Kinds[i] {
			return false
		}
	}
	return true
}

func TestAddCleanupScheduleValidation(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	hostID := addHost(t, org, "web-1")

	valid := model.CleanupSchedule{HostID: hostID, Kinds: []model.PruneKind{model.PruneImages, model.PruneVolumes}, EveryHours: 24, Enabled: true}
	created, err := org.AddCleanupSchedule(ctx, valid)
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	if created.ID == 0 {
		t.Error("AddCleanupSchedule returned no id")
	}
	if created.OrgID != org.OrgID() {
		t.Errorf("OrgID = %q, want %q", created.OrgID, org.OrgID())
	}
	if len(created.Kinds) != 2 || created.Kinds[0] != model.PruneImages || created.Kinds[1] != model.PruneVolumes {
		t.Errorf("Kinds = %v, want [images volumes]", created.Kinds)
	}

	tests := []struct {
		name  string
		spoil func(s *model.CleanupSchedule)
	}{
		{"no kinds", func(s *model.CleanupSchedule) { s.Kinds = nil }},
		{"an unknown kind", func(s *model.CleanupSchedule) { s.Kinds = []model.PruneKind{"snapshots"} }},
		{"all combined with another kind", func(s *model.CleanupSchedule) { s.Kinds = []model.PruneKind{model.PruneAll, model.PruneImages} }},
		{"every_hours zero", func(s *model.CleanupSchedule) { s.EveryHours = 0 }},
		{"every_hours negative", func(s *model.CleanupSchedule) { s.EveryHours = -1 }},
		{"when_disk_over over 100", func(s *model.CleanupSchedule) { s.WhenDiskOver = 101 }},
		{"when_disk_over negative", func(s *model.CleanupSchedule) { s.WhenDiskOver = -1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			s := valid
			tt.spoil(&s)
			if _, err := org.AddCleanupSchedule(ctx, s); err == nil {
				t.Errorf("AddCleanupSchedule(%+v) succeeded, want an error", s)
			}
		})
	}
}

func TestAddCleanupScheduleAll(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	hostID := addHost(t, org, "web-1")

	created, err := org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: hostID, Kinds: []model.PruneKind{model.PruneAll}, EveryHours: 24, WhenDiskOver: 85, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	if len(created.Kinds) != 1 || created.Kinds[0] != model.PruneAll {
		t.Errorf("Kinds = %v, want [all]", created.Kinds)
	}
	if created.WhenDiskOver != 85 {
		t.Errorf("WhenDiskOver = %d, want 85", created.WhenDiskOver)
	}
	if !created.LastRun.IsZero() {
		t.Errorf("LastRun = %v, want the zero time for a schedule that has never run", created.LastRun)
	}
}

func TestCleanupScheduleLookupsAndDelete(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	web := addHost(t, org, "web-1")
	worker := addHost(t, org, "worker-1")

	onWeb, err := org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: web, Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	if _, err := org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: worker, Kinds: []model.PruneKind{model.PruneVolumes}, EveryHours: 12, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}

	t.Run("ListCleanupSchedules is scoped to the host asked for", func(t *testing.T) {
		got, err := org.ListCleanupSchedules(ctx, web)
		if err != nil {
			t.Fatalf("ListCleanupSchedules: %v", err)
		}
		if len(got) != 1 || got[0].ID != onWeb.ID {
			t.Errorf("ListCleanupSchedules(%q) = %+v, want just %+v", web, got, onWeb)
		}
	})

	t.Run("CleanupScheduleByID refuses a schedule from a different host", func(t *testing.T) {
		if _, err := org.CleanupScheduleByID(ctx, worker, onWeb.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("CleanupScheduleByID finds it through its own host", func(t *testing.T) {
		got, err := org.CleanupScheduleByID(ctx, web, onWeb.ID)
		if err != nil {
			t.Fatalf("CleanupScheduleByID: %v", err)
		}
		if !sameCleanupSchedule(got, onWeb) {
			t.Errorf("CleanupScheduleByID = %+v, want %+v", got, onWeb)
		}
	})

	t.Run("DeleteCleanupSchedule through the wrong host is not found", func(t *testing.T) {
		if err := org.DeleteCleanupSchedule(ctx, worker, onWeb.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("DeleteCleanupSchedule removes it", func(t *testing.T) {
		if err := org.DeleteCleanupSchedule(ctx, web, onWeb.ID); err != nil {
			t.Fatalf("DeleteCleanupSchedule: %v", err)
		}
		got, err := org.ListCleanupSchedules(ctx, web)
		if err != nil {
			t.Fatalf("ListCleanupSchedules: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("ListCleanupSchedules(%q) = %+v, want none left", web, got)
		}
	})

	t.Run("deleting an unknown id is not found", func(t *testing.T) {
		if err := org.DeleteCleanupSchedule(ctx, web, 999); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})
}

func TestSetCleanupLastRun(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	hostID := addHost(t, org, "web-1")
	sched, err := org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: hostID, Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}

	ranAt := base.Add(time.Hour)
	if err := org.SetCleanupLastRun(ctx, sched.ID, ranAt); err != nil {
		t.Fatalf("SetCleanupLastRun: %v", err)
	}
	got, err := org.CleanupScheduleByID(ctx, hostID, sched.ID)
	if err != nil {
		t.Fatalf("CleanupScheduleByID: %v", err)
	}
	if !got.LastRun.Equal(ranAt) {
		t.Errorf("LastRun = %v, want %v", got.LastRun, ranAt)
	}

	if err := org.SetCleanupLastRun(ctx, 999, ranAt); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetCleanupLastRun(999): err = %v, want store.ErrNotFound", err)
	}
}

func TestCleanupSchedulesAcrossOrganizations(t *testing.T) {
	s, orgAID, orgA := storetest.OrgFixture(t)
	hostA := addHost(t, orgA, "web-1")
	if _, err := orgA.AddCleanupSchedule(context.Background(), model.CleanupSchedule{
		HostID: hostA, Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	// A disabled schedule never shows up in the ticker's own sweep.
	if _, err := orgA.AddCleanupSchedule(context.Background(), model.CleanupSchedule{
		HostID: hostA, Kinds: []model.PruneKind{model.PruneVolumes}, EveryHours: 24, Enabled: false,
	}); err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}

	orgB, err := s.AddOrganization(context.Background(), "org-b")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgBStore := s.Org(orgB.ID)
	hostB := addHost(t, orgBStore, "web-2")
	if _, err := orgBStore.AddCleanupSchedule(context.Background(), model.CleanupSchedule{
		HostID: hostB, Kinds: []model.PruneKind{model.PruneAll}, EveryHours: 6, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}

	got, err := s.Across().CleanupSchedulesAcrossOrganizations(context.Background())
	if err != nil {
		t.Fatalf("CleanupSchedulesAcrossOrganizations: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d schedules, want 2 (the disabled one excluded): %+v", len(got), got)
	}
	orgs := map[string]bool{got[0].OrgID: true, got[1].OrgID: true}
	if !orgs[orgAID] || !orgs[orgB.ID] {
		t.Errorf("orgs seen = %v, want both %q and %q", orgs, orgAID, orgB.ID)
	}
}
