package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// containerSample builds a measurement whose every field is derived from
// cpu, exactly as the sample helper does for a host sample.
func containerSample(id, name string, at time.Time, cpu float64) model.ContainerSample {
	n := uint64(cpu)
	return model.ContainerSample{
		ContainerID: id,
		Name:        name,
		At:          at,
		CPUPercent:  cpu,
		MemUsed:     n * 1024,
		MemLimit:    512 << 20,
		NetRx:       n * 7,
		NetTx:       n * 9,
		Restarts:    int(n) / 10,
	}
}

func TestAddContainerSamplesEmptyIsNoop(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddContainerSamples(ctx, id, nil); err != nil {
		t.Fatalf("AddContainerSamples(nil): %v", err)
	}
	got, err := org.LatestContainerSamples(ctx, id)
	if err != nil {
		t.Fatalf("LatestContainerSamples: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("LatestContainerSamples = %+v, want none", got)
	}
}

func TestLatestContainerSamples(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// Two containers, two reports each: LatestContainerSamples must return
	// one row per container_id and it must be the newer of the two.
	if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{
		containerSample("c1", "web", base, 10),
		containerSample("c2", "worker", base, 20),
	}); err != nil {
		t.Fatalf("AddContainerSamples (first): %v", err)
	}
	if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{
		containerSample("c1", "web", base.Add(time.Minute), 15),
		containerSample("c2", "worker", base.Add(time.Minute), 25),
	}); err != nil {
		t.Fatalf("AddContainerSamples (second): %v", err)
	}

	got, err := org.LatestContainerSamples(ctx, id)
	if err != nil {
		t.Fatalf("LatestContainerSamples: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("LatestContainerSamples = %+v, want 2", got)
	}
	byID := make(map[string]model.ContainerSample, len(got))
	for _, cs := range got {
		byID[cs.ContainerID] = cs
	}
	if cs, ok := byID["c1"]; !ok || cs.CPUPercent != 15 || cs.Name != "web" {
		t.Errorf("c1 = %+v, ok=%v, want the newer reading", cs, ok)
	}
	if cs, ok := byID["c2"]; !ok || cs.CPUPercent != 25 || cs.Name != "worker" {
		t.Errorf("c2 = %+v, ok=%v, want the newer reading", cs, ok)
	}
}

func TestContainerSeriesByIDOrName(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// A redeploy: the same name, a new container id, later in time.
	if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{
		containerSample("old-id", "web", base, 10),
	}); err != nil {
		t.Fatalf("AddContainerSamples (first): %v", err)
	}
	if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{
		containerSample("new-id", "web", base.Add(time.Minute), 20),
	}); err != nil {
		t.Fatalf("AddContainerSamples (second): %v", err)
	}

	t.Run("by name spans the redeploy", func(t *testing.T) {
		got, err := org.ContainerSeries(ctx, id, "web", time.Time{}, 0, model.TierRaw)
		if err != nil {
			t.Fatalf("ContainerSeries: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("ContainerSeries(name) = %+v, want 2 points across both ids", got)
		}
	})

	t.Run("by id sees only its own samples", func(t *testing.T) {
		got, err := org.ContainerSeries(ctx, id, "old-id", time.Time{}, 0, model.TierRaw)
		if err != nil {
			t.Fatalf("ContainerSeries: %v", err)
		}
		if len(got) != 1 || got[0].CPUPercent != 10 {
			t.Fatalf("ContainerSeries(old-id) = %+v, want the one sample at cpu 10", got)
		}
	})

	t.Run("an unknown name returns nothing", func(t *testing.T) {
		got, err := org.ContainerSeries(ctx, id, "does-not-exist", time.Time{}, 0, model.TierRaw)
		if err != nil {
			t.Fatalf("ContainerSeries: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("ContainerSeries(unknown) = %+v, want none", got)
		}
	})
}

func TestContainerSeriesBucketed(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	written := []struct {
		offset   time.Duration
		cpu      float64
		restarts int
	}{
		{0, 10, 1},
		{30 * time.Second, 20, 2},
		{70 * time.Second, 40, 5},
	}
	for _, w := range written {
		cs := containerSample("c1", "web", base.Add(w.offset), w.cpu)
		cs.Restarts = w.restarts
		if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{cs}); err != nil {
			t.Fatalf("AddContainerSamples: %v", err)
		}
	}

	got, err := org.ContainerSeries(ctx, id, "web", time.Time{}, time.Minute, model.TierRaw)
	if err != nil {
		t.Fatalf("ContainerSeries: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ContainerSeries (bucketed) = %+v, want 2 buckets", got)
	}
	if got[0].CPUPercent != 15 {
		t.Errorf("bucket 0 cpu = %v, want 15 (average of 10 and 20)", got[0].CPUPercent)
	}
	if got[0].Restarts != 2 {
		t.Errorf("bucket 0 restarts = %d, want 2 (the max of 1 and 2)", got[0].Restarts)
	}
	if got[1].CPUPercent != 40 {
		t.Errorf("bucket 1 cpu = %v, want 40", got[1].CPUPercent)
	}
	if got[1].Restarts != 5 {
		t.Errorf("bucket 1 restarts = %d, want 5", got[1].Restarts)
	}
}

func TestPruneCoversContainerSamples(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{
		containerSample("c1", "web", base, 10),
	}); err != nil {
		t.Fatalf("AddContainerSamples: %v", err)
	}
	if n, err := s.Across().PruneAcrossOrganizations(ctx, base.Add(24*time.Hour), base.Add(24*time.Hour), base.Add(24*time.Hour)); err != nil {
		t.Fatalf("PruneAcrossOrganizations: %v", err)
	} else if n == 0 {
		t.Fatal("PruneAcrossOrganizations reported 0 rows deleted, want at least the container sample")
	}
	got, err := org.LatestContainerSamples(ctx, id)
	if err != nil {
		t.Fatalf("LatestContainerSamples: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("LatestContainerSamples after pruning = %+v, want none", got)
	}
}

// TestAddSampleStampsWithTheClock's container-sample equivalent: a sample
// with no At uses the store's clock, not the zero time.
func TestAddContainerSamplesStampsWithTheClock(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	cs := containerSample("c1", "web", time.Time{}, 10)
	if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{cs}); err != nil {
		t.Fatalf("AddContainerSamples: %v", err)
	}
	got, err := org.LatestContainerSamples(ctx, id)
	if err != nil {
		t.Fatalf("LatestContainerSamples: %v", err)
	}
	if len(got) != 1 || !got[0].At.Equal(base) {
		t.Fatalf("LatestContainerSamples = %+v, want one sample at %v", got, base)
	}
}
