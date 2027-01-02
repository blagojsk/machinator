package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// mounts builds a sample carrying two mounts, "/" and "/data", each at the
// given percent full of a fixed 100 GiB.
func mounts(at time.Time, rootPercent, dataPercent float64) model.Sample {
	sm := sample(at, 0)
	const total = 100 << 30
	sm.Mounts = []model.Mount{
		{Path: "/", FSType: "ext4", Total: total, Used: uint64(total * rootPercent / 100)},
		{Path: "/data", FSType: "xfs", Total: total, Used: uint64(total * dataPercent / 100)},
	}
	return sm
}

func TestAddSampleStoresMounts(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, mounts(base, 10, 50)); err != nil {
		t.Fatalf("AddSample: %v", err)
	}

	got, err := org.MountUsage(ctx, id, time.Time{})
	if err != nil {
		t.Fatalf("MountUsage: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("MountUsage = %+v, want 2 mounts", got)
	}
	// MountUsage's DISTINCT ON returns rows sorted by path.
	if got[0].Path != "/" || got[0].FSType != "ext4" || got[0].Used != 10<<30 {
		t.Errorf("mount 0 = %+v, want / at 10 GiB used", got[0])
	}
	if got[1].Path != "/data" || got[1].FSType != "xfs" || got[1].Used != 50<<30 {
		t.Errorf("mount 1 = %+v, want /data at 50 GiB used", got[1])
	}
}

func TestAddSampleWithNoMountsStoresNone(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, sample(base, 5)); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	got, err := org.MountUsage(ctx, id, time.Time{})
	if err != nil {
		t.Fatalf("MountUsage: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("MountUsage = %+v, want none", got)
	}
}

func TestHostByIDAttachesMounts(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, mounts(base, 20, 30)); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	h, err := org.HostByID(ctx, id)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if h.Latest == nil {
		t.Fatal("Latest is nil, want the sample just added")
	}
	if len(h.Latest.Mounts) != 2 {
		t.Fatalf("Latest.Mounts = %+v, want 2", h.Latest.Mounts)
	}
}

// TestMountUsageLatestPerPath drives two samples for the same host and
// checks that MountUsage returns the newer reading for each path, not a mix
// of the two.
func TestMountUsageLatestPerPath(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, mounts(base, 10, 40)); err != nil {
		t.Fatalf("AddSample (first): %v", err)
	}
	if err := org.AddSample(ctx, id, mounts(base.Add(time.Minute), 15, 45)); err != nil {
		t.Fatalf("AddSample (second): %v", err)
	}

	got, err := org.MountUsage(ctx, id, time.Time{})
	if err != nil {
		t.Fatalf("MountUsage: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("MountUsage = %+v, want 2 mounts", got)
	}
	if got[0].Used != 15<<30 {
		t.Errorf("/ used = %d, want the second sample's 15 GiB", got[0].Used)
	}
	if got[1].Used != 45<<30 {
		t.Errorf("/data used = %d, want the second sample's 45 GiB", got[1].Used)
	}
}

func TestMountUsageSince(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, mounts(base, 10, 40)); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	got, err := org.MountUsage(ctx, id, base.Add(time.Hour))
	if err != nil {
		t.Fatalf("MountUsage: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("MountUsage since a future instant = %+v, want none", got)
	}
}

func TestMountSeries(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	for _, offset := range []time.Duration{0, 10 * time.Second, 20 * time.Second} {
		pct := float64(offset/time.Second) / 2
		if err := org.AddSample(ctx, id, mounts(base.Add(offset), pct, pct)); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}

	t.Run("raw", func(t *testing.T) {
		got, err := org.MountSeries(ctx, id, "/data", time.Time{}, 0, model.TierRaw)
		if err != nil {
			t.Fatalf("MountSeries: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("MountSeries = %+v, want 3 points", got)
		}
		if !got[0].At.Equal(base) || got[0].Used != 0 {
			t.Errorf("point 0 = %+v, want at %v used 0", got[0], base)
		}
		if got[2].Used != 10<<30 {
			t.Errorf("point 2 used = %d, want 10 GiB (20s offset -> 10%%)", got[2].Used)
		}
	})

	t.Run("a mount that does not exist returns nothing", func(t *testing.T) {
		got, err := org.MountSeries(ctx, id, "/nope", time.Time{}, 0, model.TierRaw)
		if err != nil {
			t.Fatalf("MountSeries: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("MountSeries = %+v, want none", got)
		}
	})

	t.Run("bucketed", func(t *testing.T) {
		got, err := org.MountSeries(ctx, id, "/data", time.Time{}, time.Hour, model.TierRaw)
		if err != nil {
			t.Fatalf("MountSeries: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("MountSeries (bucketed) = %+v, want 1 bucket", got)
		}
		// (0 + 5 + 10) / 3 = 5% of 100 GiB.
		if want := uint64(5 << 30); got[0].Used != want {
			t.Errorf("bucketed used = %d, want %d", got[0].Used, want)
		}
	})
}

// TestDiskMaxPercentSeriesIncludesRoot proves the series takes the higher of
// a discovered mount and the root filesystem's own disk_used/disk_total off
// the sample row, the same two halves diskMaxPercent combines for a host's
// latest sample -- not just whichever mount discovery happened to find.
func TestDiskMaxPercentSeriesIncludesRoot(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// A mount was discovered ("/data" at 30%), but the root filesystem
	// itself, read off the sample's own columns rather than a mount row, is
	// fuller still.
	sm := mounts(base, 20, 30)
	sm.DiskTotal = 100 << 30
	sm.DiskUsed = 90 << 30
	if err := org.AddSample(ctx, id, sm); err != nil {
		t.Fatalf("AddSample: %v", err)
	}

	got, err := org.DiskMaxPercentSeries(ctx, id, time.Time{}, model.TierRaw)
	if err != nil {
		t.Fatalf("DiskMaxPercentSeries: %v", err)
	}
	if len(got) != 1 || got[0] != 90 {
		t.Fatalf("DiskMaxPercentSeries = %v, want [90] from the root sample, higher than either discovered mount", got)
	}
}

// TestDiskMaxPercentSeriesRootOnlyWhenNoMountsDiscovered proves a host with
// no mount discovered at all -- disk_samples holds nothing for it -- still
// contributes its root usage, rather than being skipped by anomalies and
// reported as zero by incident_summary.
func TestDiskMaxPercentSeriesRootOnlyWhenNoMountsDiscovered(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	sm := sample(base, 0)
	sm.DiskTotal = 100 << 30
	sm.DiskUsed = 65 << 30
	if err := org.AddSample(ctx, id, sm); err != nil {
		t.Fatalf("AddSample: %v", err)
	}

	got, err := org.DiskMaxPercentSeries(ctx, id, time.Time{}, model.TierRaw)
	if err != nil {
		t.Fatalf("DiskMaxPercentSeries: %v", err)
	}
	if len(got) != 1 || got[0] != 65 {
		t.Fatalf("DiskMaxPercentSeries = %v, want [65] from the root sample alone (mount discovery found nothing)", got)
	}
}

func TestPruneCoversDiskSamples(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, mounts(base, 10, 10)); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	if n, err := s.Across().PruneAcrossOrganizations(ctx, base.Add(24*time.Hour), base.Add(24*time.Hour), base.Add(24*time.Hour)); err != nil {
		t.Fatalf("PruneAcrossOrganizations: %v", err)
	} else if n == 0 {
		t.Fatal("PruneAcrossOrganizations reported 0 rows deleted, want at least the sample and its mounts")
	}
	got, err := org.MountUsage(ctx, id, time.Time{})
	if err != nil {
		t.Fatalf("MountUsage: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("MountUsage after pruning = %+v, want none", got)
	}
}
