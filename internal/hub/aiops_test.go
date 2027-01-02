package hub

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestFleetOverview checks every field fleet_overview promises: a host row
// with its current numbers and what is down on it, a failing check with its
// since falling back to the check result's own time (this fixture wires no
// alert notifier, so there is no open alert to prefer), and event counts
// that add up to everything emitted.
func TestFleetOverview(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")

	r := report()
	r.Sample.CPUPercent = 40
	r.Sample.MemUsed, r.Sample.MemTotal = 6<<30, 16<<30
	r.Sample.Mounts = []model.Mount{
		{Path: "/", FSType: "ext4", Total: 100 << 30, Used: 10 << 30},
		{Path: "/data", FSType: "xfs", Total: 100 << 30, Used: 95 << 30},
	}
	r.Units = []model.Unit{unit("nginx.service", "failed", "failed")}
	discovered := container("storefront-web", "running")
	discovered.ID = "d15c0ed"
	discovered.Labels = map[string]string{"com.docker.compose.project": "storefront"}
	r.Containers = []model.Container{container("worker", "exited"), discovered}
	f.ingest(t, host, r)
	f.events.take()

	check, err := f.AddCheck(ctx, f.principal("claude"), model.Check{
		Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	resultAt := f.clock.Now()
	if err := f.org.AddCheckResult(ctx, model.CheckResult{
		CheckID: check.ID, At: resultAt, OK: false, Status: 500, Error: "boom",
	}); err != nil {
		t.Fatalf("AddCheckResult: %v", err)
	}
	f.events.take()

	overview, err := f.FleetOverview(ctx, p)
	if err != nil {
		t.Fatalf("FleetOverview: %v", err)
	}

	if overview.Totals != (FleetTotals{Hosts: 1, Online: 1, Offline: 0}) {
		t.Errorf("totals = %+v, want a fleet of one online host", overview.Totals)
	}
	if len(overview.Hosts) != 1 {
		t.Fatalf("hosts = %+v, want 1", overview.Hosts)
	}
	row := overview.Hosts[0]
	if row.Status != "online" || row.CPUPercent != 40 || row.MemoryPercent != 37.5 || row.DiskMaxPercent != 95 {
		t.Errorf("host row = %+v, want online, cpu 40, mem 37.5, disk_max 95", row)
	}
	if row.UnitsFailed != 1 || row.ContainersDown != 1 {
		t.Errorf("host row = %+v, want 1 failed unit and 1 down container", row)
	}
	if row.Discovered != 1 {
		t.Errorf("host row = %+v, want 1 discovered application", row)
	}

	if len(overview.ChecksDown) != 1 {
		t.Fatalf("checks_down = %+v, want 1", overview.ChecksDown)
	}
	down := overview.ChecksDown[0]
	if down.ID != check.ID || down.Name != "site" || !down.Since.Equal(resultAt) {
		t.Errorf("checks_down[0] = %+v, want check %q since %v", down, "site", resultAt)
	}

	all, err := f.Events(ctx, p, store.EventFilter{})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if got := overview.Events.Critical + overview.Events.Warning + overview.Events.Info; got != len(all) {
		t.Errorf("event counts sum to %d, want %d (all recent events)", got, len(all))
	}
}

// TestIncidentSummaryRequiresSubject checks that neither a host nor a check
// named is a 400-mapped error, not a panic or a silent empty answer.
func TestIncidentSummaryRequiresSubject(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.IncidentSummary(ctx, f.principal(""), "", "", time.Time{}); !errors.Is(err, ErrIncidentSubjectRequired) {
		t.Fatalf("err = %v, want ErrIncidentSubjectRequired", err)
	}
}

// TestIncidentSummaryRejectsBothSubjects checks that naming both a host and
// a check is refused rather than silently answering about whichever this
// package happens to resolve first: a caller that meant one of the two
// subjects should learn the request was ambiguous, not get an answer about
// the wrong one.
func TestIncidentSummaryRejectsBothSubjects(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")
	check, err := f.AddCheck(ctx, f.principal("claude"), model.Check{
		Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if _, err := f.IncidentSummary(ctx, f.principal(""), host.Name, check.Name, time.Time{}); !errors.Is(err, ErrIncidentSubjectAmbiguous) {
		t.Fatalf("err = %v, want ErrIncidentSubjectAmbiguous", err)
	}
}

// TestIncidentSummaryCheck checks the check-subject shape: only the events
// naming it as their subject -- AddCheck's own action event about it
// included -- and every host-only field present but empty.
func TestIncidentSummaryCheck(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("")
	check, err := f.AddCheck(ctx, f.principal("claude"), model.Check{
		Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if err := f.Emit(ctx, f.orgID, model.Event{Kind: model.EventCheckDown, Subject: "site", Message: "down", Severity: model.Critical}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	// An event about a different subject must not leak into this summary.
	if err := f.Emit(ctx, f.orgID, model.Event{Kind: model.EventCheckDown, Subject: "other", Message: "down", Severity: model.Critical}); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	f.events.take()

	summary, err := f.IncidentSummary(ctx, p, "", "site", time.Time{})
	if err != nil {
		t.Fatalf("IncidentSummary: %v", err)
	}
	if summary.Subject.Kind != "check" || summary.Subject.Name != "site" {
		t.Errorf("subject = %+v, want kind check named site", summary.Subject)
	}
	// AddCheck's own action event names the check as its subject too, so
	// "site" carries two: its creation and the check_down above.
	if len(summary.Events) != 2 {
		t.Fatalf("events = %+v, want the two naming site", summary.Events)
	}
	for _, e := range summary.Events {
		if e.Subject != "site" {
			t.Errorf("event %+v does not belong to site", e)
		}
	}
	if summary.Metrics != nil {
		t.Errorf("metrics = %+v, want nil for a check subject", summary.Metrics)
	}
	if summary.FailedUnits == nil || len(summary.FailedUnits) != 0 {
		t.Errorf("failed_units = %+v, want an empty, non-nil slice", summary.FailedUnits)
	}
	if summary.ContainersDown == nil || len(summary.ContainersDown) != 0 {
		t.Errorf("containers_down = %+v, want an empty, non-nil slice", summary.ContainersDown)
	}
	if summary.Logs == nil || len(summary.Logs) != 0 {
		t.Errorf("logs = %+v, want an empty, non-nil slice", summary.Logs)
	}
	if summary.LogsAvailable {
		t.Error("logs_available = true, want false for a check subject")
	}
	if !check.Enabled {
		t.Fatal("sanity: the seeded check should be enabled")
	}
}

// TestIncidentSummaryHostOffline checks that a host that has never reported
// -- never online -- answers with no logs and never attempts a command.
func TestIncidentSummaryHostOffline(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	summary, err := f.IncidentSummary(ctx, f.principal(""), host.ID, "", time.Time{})
	if err != nil {
		t.Fatalf("IncidentSummary: %v", err)
	}
	if summary.Subject.Kind != "host" || summary.Subject.ID != host.ID {
		t.Errorf("subject = %+v, want kind host named %q", summary.Subject, host.Name)
	}
	if summary.LogsAvailable {
		t.Error("logs_available = true, want false for an offline host")
	}
	if summary.Logs == nil || len(summary.Logs) != 0 {
		t.Errorf("logs = %+v, want an empty, non-nil slice", summary.Logs)
	}
	if summary.Metrics == nil {
		t.Error("metrics = nil, want a metrics object for a host subject")
	}
}

// TestIncidentSummaryHostUnreachable checks the "never a 503" promise for a
// host that reports online but nobody is polling to answer a log command:
// the summary still comes back, with logs downgraded to unavailable rather
// than the command's own timeout error.
func TestIncidentSummaryHostUnreachable(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.LogsTimeout = 100 * time.Millisecond })
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	r := report()
	r.Units = []model.Unit{unit("nginx.service", "failed", "failed")}
	f.ingest(t, host, r)
	f.events.take()

	summary, err := f.IncidentSummary(ctx, f.principal(""), host.ID, "", time.Time{})
	if err != nil {
		t.Fatalf("IncidentSummary: %v", err)
	}
	if summary.LogsAvailable {
		t.Error("logs_available = true, want false when nobody answers the command")
	}
	if summary.Logs == nil || len(summary.Logs) != 0 {
		t.Errorf("logs = %+v, want an empty, non-nil slice", summary.Logs)
	}
}

// TestIncidentSummaryHostWithLogs checks the online, answered path: a failed
// unit's and a down container's trailing lines both come back, in that
// order, through a fake agent standing in for the real one.
func TestIncidentSummaryHostWithLogs(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.LogsTimeout = 2 * time.Second })
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	r := report()
	r.Units = []model.Unit{unit("nginx.service", "failed", "failed")}
	r.Containers = []model.Container{container("worker", "exited")}
	f.ingest(t, host, r)
	f.events.take()

	fakeAgent(t, f, host.ID, func(cmd model.Command) model.CommandResult {
		return model.CommandResult{ID: cmd.ID, OK: true, Output: string(cmd.Kind) + ": " + cmd.Target, FinishedAt: time.Now()}
	})

	summary, err := f.IncidentSummary(ctx, f.principal(""), host.ID, "", time.Time{})
	if err != nil {
		t.Fatalf("IncidentSummary: %v", err)
	}
	if !summary.LogsAvailable {
		t.Fatal("logs_available = false, want true when the agent answers")
	}
	if len(summary.Logs) != 2 {
		t.Fatalf("logs = %+v, want one entry for the unit and one for the container", summary.Logs)
	}
	if summary.Logs[0].Unit != "nginx.service" || len(summary.Logs[0].Lines) == 0 {
		t.Errorf("logs[0] = %+v, want nginx.service's lines", summary.Logs[0])
	}
	if summary.Logs[1].Container != "worker" || len(summary.Logs[1].Lines) == 0 {
		t.Errorf("logs[1] = %+v, want worker's lines", summary.Logs[1])
	}
}

// TestAnomaliesDetectsDeviation builds 24 hours of stable baseline history,
// rolls it up into samples_1h, then adds one far-off-normal raw sample inside
// the query window and checks that cpu_percent, and only cpu_percent, comes
// back as an anomaly for the host it belongs to.
func TestAnomaliesDetectsDeviation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")

	start := f.clock.Now()
	for i := range minBaselinePoints {
		at := start.Add(time.Duration(i) * time.Hour)
		cpu := 10 + float64(i%3) // 10, 11, 12, repeating: mean 11, non-zero stddev
		if err := f.org.AddSample(ctx, host.ID, model.Sample{At: at, CPUPercent: cpu}); err != nil {
			t.Fatalf("AddSample(%d): %v", i, err)
		}
	}

	// Past both rollup delays for every bucket above: the raw window closed
	// long enough ago to fold to samples_5m, which is itself old enough to
	// fold to samples_1h, in the one call below.
	f.clock.advance(time.Duration(minBaselinePoints)*time.Hour + rollup1hDelay + time.Hour)
	f.rollup(ctx)

	hourly, err := f.org.Samples(ctx, host.ID, time.Time{}, 0, model.Tier1h)
	if err != nil {
		t.Fatalf("Samples(tier1h): %v", err)
	}
	if len(hourly) != minBaselinePoints {
		t.Fatalf("samples_1h has %d rows, want %d -- the baseline did not roll up", len(hourly), minBaselinePoints)
	}

	// The current window: one raw sample, far above the baseline, well
	// inside the raw retention window relative to now.
	since := f.clock.Now().Add(-time.Hour)
	if err := f.org.AddSample(ctx, host.ID, model.Sample{At: f.clock.Now().Add(-30 * time.Minute), CPUPercent: 90}); err != nil {
		t.Fatalf("AddSample (current): %v", err)
	}

	found, err := f.Anomalies(ctx, p, "", since)
	if err != nil {
		t.Fatalf("Anomalies: %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("Anomalies = %+v, want exactly one (cpu_percent)", found)
	}
	got := found[0]
	if got.Host != host.Name || got.Metric != model.MetricCPUPercent {
		t.Errorf("anomaly = %+v, want host %q metric %q", got, host.Name, model.MetricCPUPercent)
	}
	if got.Current != 90 {
		t.Errorf("current = %v, want 90", got.Current)
	}
	if got.Z < anomalyZThreshold {
		t.Errorf("z = %v, want at least %v", got.Z, anomalyZThreshold)
	}

	// A host with no history at all contributes nothing rather than an error.
	other := f.addHost(t, "web-2")
	found, err = f.Anomalies(ctx, p, other.ID, since)
	if err != nil {
		t.Fatalf("Anomalies (no history): %v", err)
	}
	if len(found) != 0 {
		t.Errorf("Anomalies (no history) = %+v, want none", found)
	}
}
