package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fiveMinuteBucket is base floored to the five-minute boundary it falls in.
// Go's Truncate and PostgreSQL's date_bin(..., epoch) agree on where that
// boundary sits: the two origins, Go's zero time and the Unix epoch, are a
// whole number of days apart, and a day divides evenly into both five minutes
// and an hour.
var fiveMinuteBucket = base.Truncate(5 * time.Minute)

// hourBucket is the same idea at hourly width.
var hourBucket = base.Truncate(time.Hour)

func TestRollupToFiveMinutesSamples(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	// Three samples inside the same five-minute bucket: 10, 20, 30 for cpu,
	// which by the sample() helper's own rule makes mem_used 1000/2000/3000
	// and disk_used 10000/20000/30000 -- so one cpu value is enough to check
	// every averaged column at once.
	for _, offset := range []time.Duration{0, time.Minute, 2 * time.Minute} {
		cpu := 10 + 10*float64(offset/time.Minute)
		if err := org.AddSample(ctx, id, sample(fiveMinuteBucket.Add(offset), cpu)); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}

	through := fiveMinuteBucket.Add(5 * time.Minute)
	n, err := org.RollupToFiveMinutes(ctx, id, through)
	if err != nil {
		t.Fatalf("RollupToFiveMinutes: %v", err)
	}
	if n == 0 {
		t.Fatal("RollupToFiveMinutes reported 0 rows written, want at least the samples_5m bucket")
	}

	got, err := org.Samples(ctx, id, time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("Samples(tier5m): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Samples(tier5m) = %+v, want exactly one bucket", got)
	}
	if !got[0].At.Equal(fiveMinuteBucket) {
		t.Errorf("bucket at = %v, want %v", got[0].At, fiveMinuteBucket)
	}
	if got[0].CPUPercent != 20 {
		t.Errorf("bucket cpu average = %v, want 20", got[0].CPUPercent)
	}
	if got[0].MemUsed != 2000 || got[0].DiskUsed != 20000 {
		t.Errorf("bucket mem_used/disk_used = %d/%d, want 2000/20000", got[0].MemUsed, got[0].DiskUsed)
	}

	// The read path never selects min/max -- they exist for a future chart --
	// so they are checked straight against the table, the way the schema
	// test checks things no store method exposes.
	const extremes = `SELECT COUNT(*) FROM samples_5m
		WHERE org_id = $1 AND host_id = $2 AND at = $3
		AND min_cpu_percent = 10 AND max_cpu_percent = 30
		AND min_mem_used = 1000 AND max_mem_used = 3000
		AND min_disk_used = 10000 AND max_disk_used = 30000`
	if got := count(t, s, extremes, org.OrgID(), id, store.Stored(fiveMinuteBucket)); got != 1 {
		t.Errorf("samples_5m extremes row count = %d, want 1", got)
	}
}

// TestRollupToFiveMinutesDiskSamples checks that a mount's own rollup
// carries the average and the extremes of used, grouped by path -- two
// mounts in the same bucket are two rows, not one row averaging both.
func TestRollupToFiveMinutesDiskSamples(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	for _, offset := range []time.Duration{0, time.Minute} {
		sm := sample(fiveMinuteBucket.Add(offset), 0)
		pct := 10 + 10*float64(offset/time.Minute) // 10, then 20
		sm.Mounts = []model.Mount{
			{Path: "/", FSType: "ext4", Total: 100, Used: uint64(pct)},
			{Path: "/data", FSType: "xfs", Total: 200, Used: uint64(pct) * 2},
		}
		if err := org.AddSample(ctx, id, sm); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}

	if _, err := org.RollupToFiveMinutes(ctx, id, fiveMinuteBucket.Add(5*time.Minute)); err != nil {
		t.Fatalf("RollupToFiveMinutes: %v", err)
	}

	got, err := org.MountSeries(ctx, id, "/data", time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("MountSeries(tier5m): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("MountSeries(tier5m) = %+v, want one bucket", got)
	}
	if got[0].Used != 30 { // (20 + 40) / 2
		t.Errorf("/data average used = %d, want 30", got[0].Used)
	}

	const extremes = `SELECT COUNT(*) FROM disk_samples_5m
		WHERE org_id = $1 AND host_id = $2 AND path = $3 AND min_used = 20 AND max_used = 40`
	if got := count(t, s, extremes, org.OrgID(), id, "/data"); got != 1 {
		t.Errorf("disk_samples_5m extremes row count = %d, want 1", got)
	}

	rootRows := count(t, s, `SELECT COUNT(*) FROM disk_samples_5m WHERE org_id = $1 AND host_id = $2 AND path = $3`,
		org.OrgID(), id, "/")
	if rootRows != 1 {
		t.Errorf("disk_samples_5m rows for /: %d, want 1 (one row per path, not one averaging both)", rootRows)
	}
}

// TestRollupToFiveMinutesContainerSamples checks the average columns, the
// peak restart count, and that container identity survives into the bucket.
func TestRollupToFiveMinutesContainerSamples(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	samples := []model.ContainerSample{
		{ContainerID: "c1", Name: "web", At: fiveMinuteBucket, CPUPercent: 10, MemUsed: 100, Restarts: 1},
		{ContainerID: "c1", Name: "web", At: fiveMinuteBucket.Add(time.Minute), CPUPercent: 20, MemUsed: 200, Restarts: 3},
	}
	for _, cs := range samples {
		if err := org.AddContainerSamples(ctx, id, []model.ContainerSample{cs}); err != nil {
			t.Fatalf("AddContainerSamples: %v", err)
		}
	}

	if _, err := org.RollupToFiveMinutes(ctx, id, fiveMinuteBucket.Add(5*time.Minute)); err != nil {
		t.Fatalf("RollupToFiveMinutes: %v", err)
	}

	got, err := org.ContainerSeries(ctx, id, "web", time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("ContainerSeries(tier5m): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ContainerSeries(tier5m) = %+v, want one bucket", got)
	}
	if got[0].CPUPercent != 15 {
		t.Errorf("cpu average = %v, want 15", got[0].CPUPercent)
	}
	if got[0].Restarts != 3 {
		t.Errorf("restarts = %d, want the peak of 1 and 3", got[0].Restarts)
	}

	// By id too: container_id survives into the bucket even though the read
	// above matched by name.
	got, err = org.ContainerSeries(ctx, id, "c1", time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("ContainerSeries(tier5m, by id): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ContainerSeries(tier5m, by id) = %+v, want one bucket", got)
	}

	const extremes = `SELECT COUNT(*) FROM container_samples_5m
		WHERE org_id = $1 AND host_id = $2 AND container_id = $3 AND min_cpu_percent = 10 AND max_cpu_percent = 20`
	if got := count(t, s, extremes, org.OrgID(), id, "c1"); got != 1 {
		t.Errorf("container_samples_5m extremes row count = %d, want 1", got)
	}
}

// TestRollupToHourly runs the second stage on top of the first: three
// five-minute buckets across one hour fold into a single hourly one, whose
// average is the average of the three buckets' averages and whose extremes
// are the smallest min and the largest max among them, not an average of
// those either.
func TestRollupToHourly(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	for _, offset := range []time.Duration{0, 5 * time.Minute, 10 * time.Minute} {
		cpu := 10 + 10*float64(offset/(5*time.Minute)) // 10, 20, 30
		if err := org.AddSample(ctx, id, sample(hourBucket.Add(offset), cpu)); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}
	if _, err := org.RollupToFiveMinutes(ctx, id, hourBucket.Add(15*time.Minute)); err != nil {
		t.Fatalf("RollupToFiveMinutes: %v", err)
	}
	if _, err := org.RollupToHourly(ctx, id, hourBucket.Add(time.Hour)); err != nil {
		t.Fatalf("RollupToHourly: %v", err)
	}

	got, err := org.Samples(ctx, id, time.Time{}, 0, model.Tier1h)
	if err != nil {
		t.Fatalf("Samples(tier1h): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Samples(tier1h) = %+v, want exactly one bucket", got)
	}
	if !got[0].At.Equal(hourBucket) {
		t.Errorf("bucket at = %v, want %v", got[0].At, hourBucket)
	}
	if got[0].CPUPercent != 20 {
		t.Errorf("hourly cpu average = %v, want 20 (the average of 10, 20 and 30)", got[0].CPUPercent)
	}
}

// TestRollupIsIdempotent asks for the same through twice. The mark the first
// run leaves behind excludes everything before it, so the second run's
// INSERT ... SELECT finds no source rows at all and touches nothing --
// ON CONFLICT DO UPDATE is there for a caller who passes a through the mark
// has not already reached, not for this repeated-call shape, and this test
// is what confirms the ordinary case never needs it.
func TestRollupIsIdempotent(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, sample(fiveMinuteBucket, 10)); err != nil {
		t.Fatalf("AddSample: %v", err)
	}
	through := fiveMinuteBucket.Add(5 * time.Minute)
	if _, err := org.RollupToFiveMinutes(ctx, id, through); err != nil {
		t.Fatalf("RollupToFiveMinutes (first): %v", err)
	}
	if _, err := org.RollupToFiveMinutes(ctx, id, through); err != nil {
		t.Fatalf("RollupToFiveMinutes (second): %v", err)
	}

	rows := count(t, s, `SELECT COUNT(*) FROM samples_5m WHERE org_id = $1 AND host_id = $2`, org.OrgID(), id)
	if rows != 1 {
		t.Errorf("samples_5m holds %d rows after two identical runs, want 1", rows)
	}
	got, err := org.Samples(ctx, id, time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("Samples(tier5m): %v", err)
	}
	if len(got) != 1 || got[0].CPUPercent != 10 {
		t.Errorf("Samples(tier5m) = %+v, want one bucket at cpu 10", got)
	}
}

// TestRollupResumesFromTheMark checks the high-water mark itself: a second
// run whose through has not moved rolls up nothing new, and a run whose
// through has moved past a later sample picks up only that sample, leaving
// the first bucket's row exactly as the first run left it -- which is what
// makes a restart safe. It stands in for "a new Service on the same store":
// nothing here is in memory, so the mark surviving is the store's property
// and not the (stateless) hub.Service's.
func TestRollupResumesFromTheMark(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	if err := org.AddSample(ctx, id, sample(fiveMinuteBucket, 10)); err != nil {
		t.Fatalf("AddSample (first bucket): %v", err)
	}
	firstThrough := fiveMinuteBucket.Add(5 * time.Minute)
	if _, err := org.RollupToFiveMinutes(ctx, id, firstThrough); err != nil {
		t.Fatalf("RollupToFiveMinutes (first): %v", err)
	}

	// A run with the same through again -- the mark says there is nothing
	// new before it -- touches nothing.
	n, err := org.RollupToFiveMinutes(ctx, id, firstThrough)
	if err != nil {
		t.Fatalf("RollupToFiveMinutes (same through): %v", err)
	}
	if n != 0 {
		t.Errorf("RollupToFiveMinutes with an unmoved through wrote %d rows, want 0", n)
	}

	// Time (and the mark) moves on: a second bucket's sample arrives, and
	// only it is rolled up.
	secondBucket := fiveMinuteBucket.Add(5 * time.Minute)
	if err := org.AddSample(ctx, id, sample(secondBucket, 50)); err != nil {
		t.Fatalf("AddSample (second bucket): %v", err)
	}
	secondThrough := secondBucket.Add(5 * time.Minute)
	n, err = org.RollupToFiveMinutes(ctx, id, secondThrough)
	if err != nil {
		t.Fatalf("RollupToFiveMinutes (second): %v", err)
	}
	if n == 0 {
		t.Fatal("RollupToFiveMinutes wrote 0 rows for the new bucket, want at least one")
	}

	got, err := org.Samples(ctx, id, time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("Samples(tier5m): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Samples(tier5m) = %+v, want two buckets", got)
	}
	if got[0].CPUPercent != 10 {
		t.Errorf("first bucket cpu = %v, want 10 (untouched by the second run)", got[0].CPUPercent)
	}
	if got[1].CPUPercent != 50 {
		t.Errorf("second bucket cpu = %v, want 50", got[1].CPUPercent)
	}

	rows := count(t, s, `SELECT COUNT(*) FROM samples_5m WHERE org_id = $1 AND host_id = $2`, org.OrgID(), id)
	if rows != 2 {
		t.Errorf("samples_5m holds %d rows, want 2", rows)
	}
}

// TestRollupCrossOrganization checks that rolling up two organizations
// never mixes their hosts into each other's rollup rows -- the same
// tenancy boundary the schema test checks for every table, exercised
// through the write path this file adds.
func TestRollupCrossOrganization(t *testing.T) {
	s := storetest.Open(t)
	s.Clock = func() time.Time { return base }
	ctx := context.Background()

	a, err := s.AddOrganization(ctx, "a")
	if err != nil {
		t.Fatalf("AddOrganization(a): %v", err)
	}
	b, err := s.AddOrganization(ctx, "b")
	if err != nil {
		t.Fatalf("AddOrganization(b): %v", err)
	}
	orgA, orgB := s.Org(a.ID), s.Org(b.ID)

	hostA := addHost(t, orgA, "a-1")
	hostB := addHost(t, orgB, "b-1")
	if err := orgA.AddSample(ctx, hostA, sample(fiveMinuteBucket, 10)); err != nil {
		t.Fatalf("AddSample(a): %v", err)
	}
	if err := orgB.AddSample(ctx, hostB, sample(fiveMinuteBucket, 90)); err != nil {
		t.Fatalf("AddSample(b): %v", err)
	}

	through := fiveMinuteBucket.Add(5 * time.Minute)
	if _, err := orgA.RollupToFiveMinutes(ctx, hostA, through); err != nil {
		t.Fatalf("RollupToFiveMinutes(a): %v", err)
	}
	if _, err := orgB.RollupToFiveMinutes(ctx, hostB, through); err != nil {
		t.Fatalf("RollupToFiveMinutes(b): %v", err)
	}

	// Read straight from the table with the fixture's superuser connection,
	// which sits outside row-level security -- this is the question "did the
	// write ever put the wrong org_id on a row", which a policy-scoped read
	// could only ever answer "no" to by construction.
	ownA := count(t, s, `SELECT COUNT(*) FROM samples_5m WHERE org_id = $1 AND host_id = $2`, a.ID, hostA)
	if ownA != 1 {
		t.Errorf("org a's own rollup rows = %d, want 1", ownA)
	}
	crossA := count(t, s, `SELECT COUNT(*) FROM samples_5m WHERE org_id = $1 AND host_id = $2`, a.ID, hostB)
	if crossA != 0 {
		t.Errorf("org a's rollup rows naming org b's host = %d, want 0", crossA)
	}
	crossB := count(t, s, `SELECT COUNT(*) FROM samples_5m WHERE org_id = $1 AND host_id = $2`, b.ID, hostA)
	if crossB != 0 {
		t.Errorf("org b's rollup rows naming org a's host = %d, want 0", crossB)
	}

	// And through the org-scoped read, which is what a tenant actually uses:
	// org A's own handle sees only its own 20-cpu average, never org B's 90.
	got, err := orgA.Samples(ctx, hostA, time.Time{}, 0, model.Tier5m)
	if err != nil {
		t.Fatalf("Samples(tier5m) for org a: %v", err)
	}
	if len(got) != 1 || got[0].CPUPercent != 10 {
		t.Errorf("org a's rollup read = %+v, want one bucket at cpu 10", got)
	}
}

// TestRollupOfAHostWithNoSamplesIsANoop checks that a host with nothing to
// roll up, which is every host between the moment it is added and its first
// report, does not fail the sweep.
func TestRollupOfAHostWithNoSamplesIsANoop(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	n, err := org.RollupToFiveMinutes(ctx, id, base)
	if err != nil {
		t.Fatalf("RollupToFiveMinutes: %v", err)
	}
	if n != 0 {
		t.Errorf("RollupToFiveMinutes on an empty host wrote %d rows, want 0", n)
	}
}

func TestRollupEngineSamples(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	pg, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	ng, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindNginx, Name: "web"})
	second := fiveMinuteBucket.Add(5 * time.Minute)
	samples := []model.EngineSample{
		pgSample(pg.ID, fiveMinuteBucket, 2), pgSample(pg.ID, fiveMinuteBucket.Add(time.Minute), 4),
		absent(pg.ID, model.EngineKindPostgreSQL, fiveMinuteBucket.Add(2*time.Minute)),
		pgSample(pg.ID, second, 10),
		nginxSample(ng.ID, fiveMinuteBucket, 3),
		absent(ng.ID, model.EngineKindNginx, second),
		absent(ng.ID, model.EngineKindNginx, second.Add(time.Minute)),
	}
	if _, err := f.org.AddEngineSamples(ctx, f.hostID, samples); err != nil {
		t.Fatal(err)
	}

	t.Run("raw samples roll into four 5-minute rows", func(t *testing.T) {
		n, err := f.org.RollupToFiveMinutes(ctx, f.hostID, fiveMinuteBucket.Add(10*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if got := count(t, f.st, `SELECT COUNT(*) FROM postgresql_samples_5m`) +
			count(t, f.st, `SELECT COUNT(*) FROM nginx_samples_5m`); got != 4 {
			t.Fatalf("rolled %d rows (the call reported %d), want 4", got, n)
		}
		rows, err := f.org.EngineSamples(ctx, pg.ID, time.Time{}, 0, model.Tier5m)
		if err != nil || len(rows) != 2 {
			t.Fatalf("5-minute series = %d, %v", len(rows), err)
		}
		first := rows[0].PostgreSQL
		if !rows[0].Present || first.ConnectionsUsed != 3 || first.MinConnectionsUsed != 2 ||
			first.MaxConnectionsUsed != 4 || first.ConnectionsMax != 100 {
			t.Errorf("the bucket of one absent and two present samples = %+v", rows[0])
		}
		if rows[1].PostgreSQL.ConnectionsUsed != 10 {
			t.Errorf("second bucket = %+v", rows[1].PostgreSQL)
		}
	})

	t.Run("a bucket of absent samples is one row with present false", func(t *testing.T) {
		rows, err := f.org.EngineSamples(ctx, ng.ID, time.Time{}, 0, model.Tier5m)
		if err != nil || len(rows) != 2 {
			t.Fatalf("nginx series = %d, %v", len(rows), err)
		}
		if !rows[0].Present || rows[0].Nginx.ActiveConnections != 3 {
			t.Errorf("present bucket = %+v", rows[0])
		}
		if rows[1].Present || rows[1].Nginx != nil {
			t.Errorf("absent bucket = %+v, want present false and no numbers", rows[1])
		}
	})

	t.Run("a second run from the mark writes nothing", func(t *testing.T) {
		n, err := f.org.RollupToFiveMinutes(ctx, f.hostID, fiveMinuteBucket.Add(10*time.Minute))
		if err != nil || n != 0 {
			t.Errorf("second run wrote %d rows, %v; want 0", n, err)
		}
	})

	t.Run("hourly rows average the present buckets alone", func(t *testing.T) {
		if _, err := f.org.RollupToHourly(ctx, f.hostID, hourBucket.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		rows, err := f.org.EngineSamples(ctx, pg.ID, time.Time{}, 0, model.Tier1h)
		if err != nil || len(rows) != 1 {
			t.Fatalf("hourly series = %d, %v", len(rows), err)
		}
		hour := rows[0].PostgreSQL
		if hour.ConnectionsUsed != 7 || hour.MinConnectionsUsed != 2 || hour.MaxConnectionsUsed != 10 {
			t.Errorf("hour = %+v, want average 6.5 rounded, min 2, max 10", hour)
		}
		nrows, _ := f.org.EngineSamples(ctx, ng.ID, time.Time{}, 0, model.Tier1h)
		if len(nrows) != 1 || !nrows[0].Present || nrows[0].Nginx.ActiveConnections != 3 {
			t.Errorf("an absent bucket dragged the hourly average: %+v", nrows)
		}
	})
}
