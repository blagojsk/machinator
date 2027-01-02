package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// sample builds a measurement whose every field is derived from cpu, so one
// number in a test says what every column should come back as.
func sample(at time.Time, cpu float64) model.Sample {
	n := uint64(cpu)
	return model.Sample{
		At:         at,
		CPUPercent: cpu,
		MemUsed:    n * 100,
		MemTotal:   16 << 30,
		SwapUsed:   n * 10,
		SwapTotal:  2 << 30,
		DiskUsed:   n * 1000,
		DiskTotal:  100 << 30,
		Load1:      cpu / 10,
		Load5:      cpu / 20,
		Load15:     cpu / 40,
		NetRx:      n * 7,
		NetTx:      n * 9,
	}
}

func TestSamplesRaw(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// Written out of order, to prove the ordering is the query's and not the
	// insertion's.
	for _, offset := range []time.Duration{20 * time.Second, 0, 10 * time.Second} {
		if err := org.AddSample(ctx, id, sample(base.Add(offset), float64(offset/time.Second))); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}

	tests := []struct {
		name  string
		since time.Time
		want  []float64 // the cpu of each sample, oldest first
	}{
		{"everything", time.Time{}, []float64{0, 10, 20}},
		{"from the second on", base.Add(10 * time.Second), []float64{10, 20}},
		{"nothing that old", base.Add(time.Hour), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := org.Samples(ctx, id, tt.since, 0, model.TierRaw)
			if err != nil {
				t.Fatalf("Samples: %v", err)
			}
			if got == nil {
				t.Fatal("Samples returned nil, want an empty slice")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Samples returned %d samples, want %d", len(got), len(tt.want))
			}
			for i, want := range tt.want {
				if got[i].CPUPercent != want {
					t.Errorf("sample %d cpu = %v, want %v", i, got[i].CPUPercent, want)
				}
				if !got[i].At.Equal(base.Add(time.Duration(want) * time.Second)) {
					t.Errorf("sample %d at = %v", i, got[i].At)
				}
			}
		})
	}

	t.Run("every field survives the round trip", func(t *testing.T) {
		got, err := org.Samples(ctx, id, base, 0, model.TierRaw)
		if err != nil {
			t.Fatalf("Samples: %v", err)
		}
		// Mounts is not part of this comparison: Samples never populates it
		// (MountUsage and MountSeries are the per-mount reads), so both sides
		// carry the field's zero value and reflect.DeepEqual, unlike ==, can
		// still compare a struct that holds a slice.
		want := sample(base, 0)
		if !reflect.DeepEqual(got[0], want) {
			t.Errorf("sample = %+v, want %+v", got[0], want)
		}
	})
}

func TestSamplesStepped(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// base sits on a minute boundary, so with a step of a minute the first two
	// samples share a bucket and the third opens the next one.
	written := []struct {
		offset time.Duration
		cpu    float64
	}{
		{0, 10},
		{30 * time.Second, 20},
		{70 * time.Second, 40},
	}
	for _, w := range written {
		if err := org.AddSample(ctx, id, sample(base.Add(w.offset), w.cpu)); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}

	got, err := org.Samples(ctx, id, time.Time{}, time.Minute, model.TierRaw)
	if err != nil {
		t.Fatalf("Samples: %v", err)
	}
	want := []model.Sample{
		// The averages of cpu 10 and 20, stamped with the start of the bucket
		// rather than with either sample's own time.
		{At: base, CPUPercent: 15, MemUsed: 1500, MemTotal: 16 << 30, SwapUsed: 150,
			SwapTotal: 2 << 30, DiskUsed: 15000, DiskTotal: 100 << 30,
			Load1: 1.5, Load5: 0.75, Load15: 0.375, NetRx: 105, NetTx: 135},
		// A bucket holding one sample averages to that sample.
		{At: base.Add(time.Minute), CPUPercent: 40, MemUsed: 4000, MemTotal: 16 << 30,
			SwapUsed: 400, SwapTotal: 2 << 30, DiskUsed: 40000, DiskTotal: 100 << 30,
			Load1: 4, Load5: 2, Load15: 1, NetRx: 280, NetTx: 360},
	}
	if len(got) != len(want) {
		t.Fatalf("Samples returned %d buckets, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("bucket %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	tests := []struct {
		name  string
		step  time.Duration
		since time.Time
		want  int
	}{
		{"a step wider than the data is one bucket", time.Hour, time.Time{}, 1},
		{"a step of ten seconds separates every sample", 10 * time.Second, time.Time{}, 3},
		{"since still applies", time.Minute, base.Add(time.Minute), 1},
		{"nothing in the window is an empty slice", time.Minute, base.Add(time.Hour), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := org.Samples(ctx, id, tt.since, tt.step, model.TierRaw)
			if err != nil {
				t.Fatalf("Samples: %v", err)
			}
			if got == nil {
				t.Fatal("Samples returned nil, want an empty slice")
			}
			if len(got) != tt.want {
				t.Errorf("Samples returned %d buckets, want %d", len(got), tt.want)
			}
		})
	}
}

func TestAddSampleStampsWithTheClock(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	sm := sample(time.Time{}, 7)
	if err := org.AddSample(ctx, id, sm); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	got, err := org.Samples(ctx, id, time.Time{}, 0, model.TierRaw)
	if err != nil {
		t.Fatalf("Samples: %v", err)
	}
	if len(got) != 1 || !got[0].At.Equal(base) {
		t.Fatalf("Samples = %+v, want one sample at %v", got, base)
	}
}
