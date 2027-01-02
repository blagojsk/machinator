package hub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestIncidentSummaryApplications(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("claude")
	app, host := f.healthApplication(t)
	empty := f.addHost(t, "empty-1")
	f.ingest(t, empty, report())

	own := container("storefront-web", "running")
	own.ID = "o1"
	own.Labels = map[string]string{composeProjectLabel: "shop-production-storefront-" + app.ID}
	foreign := container("zeta-web", "running")
	foreign.ID = "f1"
	foreign.Health = model.HealthUnhealthy
	foreign.Labels = map[string]string{composeProjectLabel: "zeta"}
	alpha := container("alpha-web", "running")
	alpha.ID = "f2"
	alpha.Labels = map[string]string{composeProjectLabel: "alpha"}
	r := report()
	r.Containers = []model.Container{own, foreign, alpha}
	f.ingest(t, host, r)
	f.events.take()

	t.Run("a host answers its applications and its discovered ones, sorted by name", func(t *testing.T) {
		summary, err := f.IncidentSummary(ctx, p, host.ID, "", time.Time{})
		if err != nil {
			t.Fatalf("IncidentSummary: %v", err)
		}
		if summary.Applications == nil {
			t.Fatal("applications is absent for a host")
		}
		want := []IncidentApplication{
			{Name: "alpha", Environment: "", Health: model.ApplicationHealthy},
			{Name: "storefront", Environment: "production", Health: model.ApplicationHealthy},
			{Name: "zeta", Environment: "", Health: model.ApplicationDegraded},
		}
		got := *summary.Applications
		if len(got) != len(want) {
			t.Fatalf("applications = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("applications[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})
	t.Run("a host with none answers [] and not null", func(t *testing.T) {
		summary, err := f.IncidentSummary(ctx, p, empty.ID, "", time.Time{})
		if err != nil {
			t.Fatalf("IncidentSummary: %v", err)
		}
		if raw := marshalKey(t, summary, "applications"); raw != "[]" {
			t.Errorf("applications = %s, want []", raw)
		}
	})
	t.Run("a check's summary has no applications key", func(t *testing.T) {
		if _, err := f.AddCheck(ctx, p, model.Check{
			Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
		}); err != nil {
			t.Fatalf("AddCheck: %v", err)
		}
		summary, err := f.IncidentSummary(ctx, p, "", "site", time.Time{})
		if err != nil {
			t.Fatalf("IncidentSummary: %v", err)
		}
		if raw := marshalKey(t, summary, "applications"); raw != "" {
			t.Errorf("applications = %s, want the key absent", raw)
		}
	})
}

// TestIncidentSummaryApplicationsWithoutPolling: a host that is not polling still answers its applications,
// from the snapshot, and never asks the host for anything.
func TestIncidentSummaryApplicationsWithoutPolling(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.OfflineAfter = time.Minute })
	_, host := f.healthApplication(t)
	f.ingest(t, host, report())
	f.clock.advance(time.Hour)
	f.checkOffline(context.Background())
	summary, err := f.IncidentSummary(context.Background(), f.principal("claude"), host.ID, "", time.Time{})
	if err != nil {
		t.Fatalf("IncidentSummary: %v", err)
	}
	if summary.LogsAvailable {
		t.Fatal("logs_available = true, want false: the host is not polling")
	}
	if summary.Applications == nil || len(*summary.Applications) != 1 ||
		(*summary.Applications)[0].Health != model.ApplicationUnknown {
		t.Errorf("applications = %v, want the one application, unknown while its host is offline", summary.Applications)
	}
}

func marshalKey(t *testing.T, v any, key string) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	return string(m[key])
}

// healthApplication is an application an earlier release deployed to a new host that has reported, and the host.
func (f *fixture) healthApplication(t *testing.T) (model.Application, model.Host) {
	t.Helper()
	ctx := context.Background()
	p := f.principal("claude")
	host := f.addHost(t, "web-1")
	f.ingest(t, host, report())
	shop := f.earlier(t, host).One
	storetest.Exec(t, f.st, `UPDATE applications SET hosts = '{}' WHERE project_id <> $1`, shop.Project)
	app, err := f.ResolveApplication(ctx, p, shop.Environment, shop.Application)
	if err != nil {
		t.Fatalf("ResolveApplication: %v", err)
	}
	f.events.take()
	return app, host
}
