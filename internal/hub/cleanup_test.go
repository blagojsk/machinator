package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// TestDueCleanup drives dueCleanup directly, against a fixed now, covering
// the three ways a schedule becomes due and the floor that bounds all of
// them.
func TestDueCleanup(t *testing.T) {
	now := base
	tests := []struct {
		name    string
		sched   model.CleanupSchedule
		percent float64
		want    bool
	}{
		{
			name:  "disabled is never due",
			sched: model.CleanupSchedule{Enabled: false, EveryHours: 24},
			want:  false,
		},
		{
			name:  "never run is due immediately",
			sched: model.CleanupSchedule{Enabled: true, EveryHours: 24},
			want:  true,
		},
		{
			name:  "due by time once every_hours has elapsed",
			sched: model.CleanupSchedule{Enabled: true, EveryHours: 2, LastRun: now.Add(-3 * time.Hour)},
			want:  true,
		},
		{
			name:    "not yet due by time and under the disk threshold",
			sched:   model.CleanupSchedule{Enabled: true, EveryHours: 24, WhenDiskOver: 80, LastRun: now.Add(-2 * time.Hour)},
			percent: 50,
			want:    false,
		},
		{
			name:    "due by disk well before every_hours elapses",
			sched:   model.CleanupSchedule{Enabled: true, EveryHours: 24, WhenDiskOver: 80, LastRun: now.Add(-2 * time.Hour)},
			percent: 90,
			want:    true,
		},
		{
			name:    "when_disk_over unset never triggers on disk alone",
			sched:   model.CleanupSchedule{Enabled: true, EveryHours: 24, LastRun: now.Add(-2 * time.Hour)},
			percent: 99,
			want:    false,
		},
		{
			name:    "the hourly floor blocks a disk trigger moments after the last run",
			sched:   model.CleanupSchedule{Enabled: true, EveryHours: 24, WhenDiskOver: 80, LastRun: now.Add(-5 * time.Minute)},
			percent: 95,
			want:    false,
		},
		{
			name:    "exactly an hour since the last run clears the floor",
			sched:   model.CleanupSchedule{Enabled: true, EveryHours: 24, WhenDiskOver: 80, LastRun: now.Add(-time.Hour)},
			percent: 95,
			want:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dueCleanup(now, tt.sched, tt.percent); got != tt.want {
				t.Errorf("dueCleanup(%+v, %v) = %v, want %v", tt.sched, tt.percent, got, tt.want)
			}
		})
	}
}

// TestAddAndListCleanupSchedule checks that adding a schedule persists it,
// scoped to its host, and leaves an action event naming the actor.
func TestAddAndListCleanupSchedule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	created, err := f.AddCleanupSchedule(ctx, f.principal("claude"), host, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages, model.PruneVolumes}, EveryHours: 24, WhenDiskOver: 85, Enabled: true,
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

	events := f.events.take()
	if len(events) != 1 {
		t.Fatalf("emitted %+v, want one action event", events)
	}
	if events[0].Kind != model.EventAction || events[0].Actor != "claude" || events[0].HostID != host.ID {
		t.Errorf("event = %+v, want an action on %s by claude", events[0], host.ID)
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

	sched, err := f.AddCleanupSchedule(ctx, f.principal("claude"), web, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneAll}, EveryHours: 24, Enabled: true,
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

// TestRunCleanup drives a docker_prune command through the broker with a
// fake agent, checking the target the agent was handed, the result
// returned, and the cleanup_ran event it leaves naming the actor.
func TestRunCleanup(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	var ran model.Command
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "images: 100 bytes reclaimed", FinishedAt: base}
	})

	res, err := f.RunCleanup(ctx, f.principal("claude"), host, []model.PruneKind{model.PruneImages})
	if err != nil {
		t.Fatalf("RunCleanup: %v", err)
	}
	if !res.OK || res.Output != "images: 100 bytes reclaimed" {
		t.Errorf("result = %+v, want the agent's answer", res)
	}
	if ran.Kind != model.DockerPrune || ran.Target != "images" {
		t.Errorf("the agent was handed %+v, want a docker_prune of images", ran)
	}

	events := f.events.take()
	if len(events) != 1 {
		t.Fatalf("emitted %+v, want one cleanup_ran event", events)
	}
	if events[0].Kind != model.EventCleanupRan || events[0].Actor != "claude" || events[0].Severity != model.Info {
		t.Errorf("event = %+v, want an info cleanup_ran by claude", events[0])
	}
}

// TestRunCleanupReportsAFailure checks that a docker_prune command the
// agent could not fully run leaves a cleanup_failed event instead, with no
// actor when the caller passes none.
func TestRunCleanupReportsAFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: false, Error: "prune failed for volumes"}
	})

	res, err := f.RunCleanup(ctx, f.principal(""), host, []model.PruneKind{model.PruneVolumes})
	if err != nil {
		t.Fatalf("RunCleanup: %v", err)
	}
	if res.OK {
		t.Errorf("result = %+v, want a failure", res)
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventCleanupFailed || events[0].Severity != model.Warning {
		t.Errorf("emitted %+v, want one warning cleanup_failed event", events)
	}
	if events[0].Actor != "" {
		t.Errorf("actor = %q, want none for an anonymous principal", events[0].Actor)
	}
}

// TestRunDueCleanups drives the ticker's own sweep against a real store: a
// schedule due by time runs and moves its last_run forward, a schedule not
// yet due does not, and a schedule on an offline host is left alone
// entirely so it is retried once the host is back.
func TestRunDueCleanups(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	due := f.online(t, "web-due")
	notDue := f.online(t, "web-not-due")
	offline := f.addHost(t, "web-offline") // never reported: Online is false

	dueSched, err := f.AddCleanupSchedule(ctx, f.principal(""), due, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule(due): %v", err)
	}
	notDueSched, err := f.AddCleanupSchedule(ctx, f.principal(""), notDue, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule(notDue): %v", err)
	}
	if err := f.org.SetCleanupLastRun(ctx, notDueSched.ID, base.Add(-time.Hour)); err != nil {
		t.Fatalf("SetCleanupLastRun: %v", err)
	}
	if _, err := f.AddCleanupSchedule(ctx, f.principal(""), offline, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCleanupSchedule(offline): %v", err)
	}
	f.events.take()

	var ran model.Command
	fakeAgent(t, f, due.ID, func(cmd model.Command) model.CommandResult {
		ran = cmd
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "images: 100 bytes reclaimed", FinishedAt: base}
	})
	// No fake agent for notDue or offline: WaitCommands is never called for
	// either, so nothing is there to answer, which is itself the assertion.

	f.runDueCleanups(ctx)

	if ran.Kind != model.DockerPrune || ran.Target != "images" {
		t.Errorf("the due host's agent was handed %+v, want a docker_prune of images", ran)
	}
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventCleanupRan || events[0].HostID != due.ID {
		t.Fatalf("emitted %+v, want exactly one cleanup_ran for the due host", events)
	}
	if events[0].Actor != "" {
		t.Errorf("actor = %q, want none for a schedule the scheduler ran on its own", events[0].Actor)
	}

	gotDue, err := f.org.CleanupScheduleByID(ctx, due.ID, dueSched.ID)
	if err != nil {
		t.Fatalf("CleanupScheduleByID(due): %v", err)
	}
	if !gotDue.LastRun.Equal(base) {
		t.Errorf("due schedule LastRun = %v, want %v", gotDue.LastRun, base)
	}

	gotNotDue, err := f.org.CleanupScheduleByID(ctx, notDue.ID, notDueSched.ID)
	if err != nil {
		t.Fatalf("CleanupScheduleByID(notDue): %v", err)
	}
	if !gotNotDue.LastRun.Equal(base.Add(-time.Hour)) {
		t.Errorf("not-due schedule LastRun moved to %v, want it untouched", gotNotDue.LastRun)
	}
}

// TestRunDueCleanupsByDisk checks that a schedule with when_disk_over set
// runs once the host's root filesystem crosses it, even though every_hours
// has not elapsed, and that the hourly floor still applies.
func TestRunDueCleanupsByDisk(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")
	f.ingest(t, host, withDisk(report(), 92))
	f.events.take() // disk_high, not what this test is about

	sched, err := f.AddCleanupSchedule(ctx, f.principal(""), host, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, WhenDiskOver: 85, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	// A last run two hours ago clears the hourly floor but is nowhere near
	// every_hours: only the disk crossing can make this due.
	if err := f.org.SetCleanupLastRun(ctx, sched.ID, base.Add(-2*time.Hour)); err != nil {
		t.Fatalf("SetCleanupLastRun: %v", err)
	}
	f.events.take()

	host, err = f.ResolveHost(ctx, f.principal(""), host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: true, Output: "images: 100 bytes reclaimed", FinishedAt: base}
	})

	f.runDueCleanups(ctx)

	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventCleanupRan {
		t.Fatalf("emitted %+v, want one cleanup_ran triggered by the disk threshold", events)
	}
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

// TestRunCleanupInvalidKinds checks that RunCleanup refuses kinds that do
// not add up to a valid target before ever touching the broker.
func TestRunCleanupInvalidKinds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")

	_, err := f.RunCleanup(ctx, f.principal("claude"), host, nil)
	if err == nil {
		t.Fatal("RunCleanup(nil kinds) succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "prune kind") {
		t.Errorf("err = %v, want it to mention a prune kind", err)
	}
}
