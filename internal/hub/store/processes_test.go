package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

func process(pid int, cpuPercent float64, rss uint64) model.Process {
	return model.Process{
		PID:        pid,
		PPID:       1,
		User:       "root",
		Command:    "nginx: master process",
		CPUPercent: cpuPercent,
		RSS:        rss,
		StartedAt:  base.Add(-time.Hour),
	}
}

func TestReplaceProcesses(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	t.Run("nothing to replace has nothing to return", func(t *testing.T) {
		if err := org.ReplaceProcesses(ctx, id, nil); err != nil {
			t.Fatalf("ReplaceProcesses: %v", err)
		}
		got, err := org.Processes(ctx, id)
		if err != nil {
			t.Fatalf("Processes: %v", err)
		}
		if got == nil {
			t.Fatal("Processes returned nil, want an empty slice")
		}
		if len(got) != 0 {
			t.Errorf("Processes = %+v, want none", got)
		}
	})

	t.Run("a second snapshot replaces the first whole", func(t *testing.T) {
		if err := org.ReplaceProcesses(ctx, id, []model.Process{process(100, 5, 1024), process(200, 90, 4096)}); err != nil {
			t.Fatalf("ReplaceProcesses: %v", err)
		}
		if err := org.ReplaceProcesses(ctx, id, []model.Process{process(300, 10, 2048)}); err != nil {
			t.Fatalf("ReplaceProcesses: %v", err)
		}
		got, err := org.Processes(ctx, id)
		if err != nil {
			t.Fatalf("Processes: %v", err)
		}
		if len(got) != 1 || got[0].PID != 300 {
			t.Fatalf("Processes = %+v, want only pid 300", got)
		}
	})

	t.Run("ordered by CPU percent, highest first", func(t *testing.T) {
		if err := org.ReplaceProcesses(ctx, id, []model.Process{
			process(1, 5, 1024),
			process(2, 90, 512),
			process(3, 40, 2048),
		}); err != nil {
			t.Fatalf("ReplaceProcesses: %v", err)
		}
		got, err := org.Processes(ctx, id)
		if err != nil {
			t.Fatalf("Processes: %v", err)
		}
		if len(got) != 3 || got[0].PID != 2 || got[1].PID != 3 || got[2].PID != 1 {
			t.Fatalf("Processes = %+v, want pid 2, 3, 1 in that order", got)
		}
	})
}

// TestReplaceProcessesRoundTrip checks that every field, including the
// nullable StartedAt, survives a write and a read unchanged.
func TestReplaceProcessesRoundTrip(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	p := model.Process{PID: 42, PPID: 1, User: "www-data", Command: "nginx: worker process", CPUPercent: 12.5, RSS: 8 << 20, StartedAt: base.Add(-30 * time.Minute)}
	if err := org.ReplaceProcesses(ctx, id, []model.Process{p}); err != nil {
		t.Fatalf("ReplaceProcesses: %v", err)
	}
	got, err := org.Processes(ctx, id)
	if err != nil {
		t.Fatalf("Processes: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Processes = %+v, want one", got)
	}
	if got[0] != p {
		t.Errorf("Processes[0] = %+v, want %+v", got[0], p)
	}
}

// TestReplaceProcessesNoStartedAt checks that a process whose StartedAt
// could not be determined round-trips as the zero time rather than as some
// stored sentinel.
func TestReplaceProcessesNoStartedAt(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	p := process(1, 1, 1024)
	p.StartedAt = time.Time{}
	if err := org.ReplaceProcesses(ctx, id, []model.Process{p}); err != nil {
		t.Fatalf("ReplaceProcesses: %v", err)
	}
	got, err := org.Processes(ctx, id)
	if err != nil {
		t.Fatalf("Processes: %v", err)
	}
	if len(got) != 1 || !got[0].StartedAt.IsZero() {
		t.Fatalf("Processes = %+v, want StartedAt zero", got)
	}
}
