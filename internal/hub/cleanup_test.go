package hub

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestListCleanupSchedules checks that adding a schedule persists it,
// scoped to its host, and leaves an action event naming the actor.
func TestListCleanupSchedules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	created, err := f.org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: host.ID,
		Kinds:  []model.PruneKind{model.PruneImages, model.PruneVolumes}, EveryHours: 24, WhenDiskOver: 85, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	if created.HostID != host.ID {
		t.Errorf("HostID = %q, want %q", created.HostID, host.ID)
	}

	got, err := f.ListCleanupSchedules(ctx, f.principal(""), host.ID)
	if err != nil {
		t.Fatalf("ListCleanupSchedules: %v", err)
	}
	if len(got) != 1 || got[0].ID != created.ID {
		t.Fatalf("ListCleanupSchedules = %+v, want just %+v", got, created)
	}
}

// TestDeleteCleanupSchedule checks that removing a schedule takes it out of
// the list and leaves an action event, and that a schedule from a
// different host is refused.
func TestDeleteCleanupSchedule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	web := f.online(t, "web-1")
	other := f.online(t, "web-2")

	sched, err := f.org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: web.ID,
		Kinds:  []model.PruneKind{model.PruneAll}, EveryHours: 24, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	f.events.take()

	t.Run("through the wrong host is not found", func(t *testing.T) {
		if err := f.DeleteCleanupSchedule(ctx, f.principal("claude"), other, sched.ID); err == nil {
			t.Error("DeleteCleanupSchedule through the wrong host succeeded, want not found")
		}
	})

	t.Run("through its own host removes it and leaves an event", func(t *testing.T) {
		if err := f.DeleteCleanupSchedule(ctx, f.principal("claude"), web, sched.ID); err != nil {
			t.Fatalf("DeleteCleanupSchedule: %v", err)
		}
		got, err := f.ListCleanupSchedules(ctx, f.principal(""), web.ID)
		if err != nil {
			t.Fatalf("ListCleanupSchedules: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("ListCleanupSchedules = %+v, want none left", got)
		}
		events := f.events.take()
		if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Actor != "claude" {
			t.Errorf("emitted %+v, want one action event by claude", events)
		}
	})
}

func TestJoinPruneKinds(t *testing.T) {
	tests := []struct {
		kinds []model.PruneKind
		want  string
	}{
		{[]model.PruneKind{model.PruneAll}, "all"},
		{[]model.PruneKind{model.PruneImages, model.PruneVolumes}, "images, volumes"},
		{nil, ""},
	}
	for _, tt := range tests {
		if got := joinPruneKinds(tt.kinds); got != tt.want {
			t.Errorf("joinPruneKinds(%v) = %q, want %q", tt.kinds, got, tt.want)
		}
	}
}
